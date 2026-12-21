# Connectors host

`connectors` is the Bun service that holds the engine's connections to
third-party platforms and local apps. Each connection is an **adapter**. The
**host** is the always-on part around them: it reads whether each adapter is
linked and enabled, runs the adapter only while it should run, and answers the
request subjects adapters serve even while they are down.

It ships with two adapters, `twitch` (see [The Twitch adapter](./twitch/adapter.md#the-twitch-adapter))
and `obs` (see [The OBS adapter](./obs/adapter.md#the-obs-adapter)), and runs in every packaged engine (`build/config/services.json`), where the
orchestrator checks its `/health` before reporting the engine ready.

```
           setting.integration.*.updated
api ──────────────────────────────────────▶ settings watcher ──▶ supervisor ──▶ adapter start/stop
                                                  │                    │
                                       db-proxy ◀─┘ (link readers)     ▼
caller ── request (e.g. platform.gateway.api.execute) ──▶ served subjects ──▶ adapter handler, or an "unavailable" reply
```

Code lives in `connectors/src/host/`; `server.ts` only wires it to the shared
runtime (see [Runtime](../../libraries/runtime.md)). The host also serves the
[platform gateway](../../contracts/platform-gateway.md) (`connectors/src/gateway/`), the
engine's platform-neutral way to post, announce and pin, which fans each
request out to the platform adapters' egress handlers, and the
[chat command dispatcher](./chat/chat-commands.md#chat-command-dispatcher), which runs chat commands
for every platform.

## Features and contracts

| Page | What it covers |
| --- | --- |
| [The Twitch adapter](./twitch/adapter.md) | Chat egress and the chat feed |
| [Twitch channel controls](./twitch/channel-controls.md) | The Twitch API commands and what modules reach through `ctx.twitch` |
| [The OBS adapter](./obs/adapter.md) | The one OBS connection |
| [OBS control](./obs/index.md) | `ctx.obs` and the `engine.obs.execute` request and reply |
| [Chat command dispatcher](./chat/chat-commands.md) | Running chat commands for every platform |
| [Chat moderation](./chat/moderation.md) | Bot-style chat filters on every platform |
| [Companion gateway](./companion/gateway.md) | Finding a route to an endpoint on the streamer's network |
| [Local endpoints and the companion bridge](./companion/local-endpoints.md) | How the engine reaches a module's local endpoints |
| [Adding a platform integration](./adding-a-platform.md) | Mapping a platform's subscriptions to events |

| Contract | Page |
| --- | --- |
| Posting, announcing and pinning on any platform | [Platform gateway](../../contracts/platform-gateway.md) |
| Module requests to local endpoints | [Companion module requests](../../contracts/companion-module-requests.md) |
| Platform events it publishes | [Streaming platform events](../../contracts/cloudevents/platform-events.md) |
| Twitch commands it carries out | [Twitch API commands](../../contracts/cloudevents/twitch-api-commands.md) |
| Which events it subscribes to | [Event rules](../../contracts/event-rules.md) |

## Linked and enabled

An adapter decides whether it should run from a **link state**,
`{connected, enabled}`, which a **link reader** builds from stored records:
engine settings and the installed modules, read through db-proxy. Every adapter
id (`ADAPTER_IDS` in `host/adapter-ids.ts`) must have a reader in
`linkReaders()` (`host/link-readers.ts`); a missing one stops startup.

Adapter ids are separate from integration ids. An integration
(`@woofx3/common/integrations/integration-settings`) is an account the api
stores a credential for; an adapter is anything the host runs, and a local
adapter needs no integration.

For Twitch:

| Setting | Meaning |
|---|---|
| `twitch_token` holds a value | connected |
| `integration.twitch.enabled` is `"true"` or `"false"` | enabled is that value |
| `integration.twitch.enabled` is missing | enabled follows connected (logged once at info) |
| `integration.twitch.enabled` is anything else | enabled follows connected (logged once per value at warn) |

The api writes both rows when Twitch is linked or unlinked, then publishes
`setting.integration.enabled.updated` and `setting.integration.token.updated`
(see [Twitch channel controls](./twitch/channel-controls.md)).

OBS has no integration and no enabled setting. What makes OBS wanted is a
module that controls it, so its reader (`adapters/obs/link.ts`) reads the
installed modules:

| Records | Meaning |
|---|---|
| An installed module's manifest lists the `obs.control` permission | connected |
| One such module's stored state is not `disabled` | enabled |
| `WOOFX3_OBS_HOST` holds a value | connected and enabled, whatever is installed; no modules are read |
| A module's stored manifest is not readable JSON with a string list of permissions | that module is left out (logged once at warn) |

With no such module and no `WOOFX3_OBS_HOST`, the `obs` adapter stays stopped
and dials nothing.

### When links are read

The settings watcher reads every link when the host starts, re-reads the
adapters an event names when either settings event arrives, re-reads an
adapter when an event its reader lists arrives (OBS: `db.module.installed`
and `db.module.deleted`, which db-proxy publishes when an install or removal
finishes), and reads every link again on the backstop interval
(`WOOFX3_CONNECTORS_RECONCILE_INTERVAL_MS`) in case an event was missed.
Switching a module on or off publishes no event, so OBS follows that change on
the next backstop pass. A reader's events count as a settings change for the
adapter: they unpark it and skip a pending retry's wait. Reads run one pass at a time; events that arrive
during a pass merge into the next one, so an older read never overrides a newer
one. A read that fails, or takes longer than
`WOOFX3_CONNECTORS_DB_PROXY_TIMEOUT_MS`, keeps the adapter on its last link
state and logs a warning.

## Adapter states

The supervisor reconciles each adapter's desired state with what is running.
Transitions for one adapter never overlap, so an adapter is never started twice
or stopped in the middle of a start.

| State | Meaning |
|---|---|
| `stopped` | Not desired, or not yet started. |
| `starting` | `start` is running. |
| `connected` | `start` resolved; the adapter is running. |
| `degraded` | A start failed or the running adapter reported a fault. It is retried at `retryAt`. |
| `parked` | It failed too often; it stays down until a settings event names it. |
| `stopping` | `stop` and the closing of its bus subscriptions are running. |

- **Start and stop.** A link state the adapter wants starts it; one it does not
  want aborts a start in progress or stops it. Giving up the start, `stop` and
  the close of its subscriptions share one `WOOFX3_CONNECTORS_STOP_DEADLINE_MS`,
  counted from the abort or the stop; past it the adapter is marked `stopped`
  anyway and an error is logged. Turning an adapter off also clears its failure
  history and backoff.
- **Retries.** Retries use capped exponential backoff with full jitter
  (`createBackoff` from the shared runtime), from
  `WOOFX3_CONNECTORS_BACKOFF_BASE_MS` up to `WOOFX3_CONNECTORS_BACKOFF_MAX_MS`.
  The backoff resets once the adapter connects. A settings event for the
  adapter skips a pending retry wait.
- **Parking.** `WOOFX3_CONNECTORS_PARK_AFTER_FAILURES` failures within
  `WOOFX3_CONNECTORS_PARK_WINDOW_MS` park the adapter. Only a settings event
  that names it (linking, relinking, enabling) unparks it; the backstop pass
  does not.
- **Faults.** A running adapter that loses its connection calls
  `reportFault(reason)`. The host stops it and retries it like a failed start.
  A fault reported by an earlier run is ignored.
- **A throwing `desired`.** The adapter is treated as not desired and an error
  is logged.

## Served subjects

An adapter lists the request/reply subjects it answers in its manifest's
`serves`. The host, not the adapter, subscribes to each of them once, for the
life of the process, so a caller always gets exactly one reply. A manifest
whose `subscribes` covers one of its own served subjects is refused at startup.

| Adapter state | Reply |
|---|---|
| `connected` | The adapter's `handle`. |
| `stopped`, `parked` | `unavailableReply` at once. |
| `starting`, `degraded`, `stopping` | Held until the adapter connects (then `handle`), settles `stopped` or `parked` (then `unavailableReply` at once), or the subject's budget runs out (then `unavailableReply` with reason `starting`). |

`unavailableReply` gets the reason and the adapter's last link state, so a reply
can tell "nothing is linked" apart from "linked but turned off". A `handle` that
throws counts against the adapter (`servedErrors`) and gets the
`unavailableReply` for `stopped`.

Each served subject declares its own `budgetMs`, set below the timeout its
callers use, so a held request is answered before the caller gives up. There is
no host-wide budget.

### Subjects that answer in every state

A served subject can set `availability: "always"` (the default is
`"whenRunning"`, the table above). The host then calls its `handle` whatever the
adapter's state, without holding the request, so a request is never lost while
the adapter is stopped, parked or restarting. A `handle` that throws still
counts as a served error and gets `unavailableReply` with reason `stopped`,
whatever the adapter's real state: the reasons describe the adapter's lifecycle,
and there is none for a failed handler.

State such a subject must keep lives in the adapter module's host state. A
registry entry loads an `AdapterModule`:

```ts
{
  hostState(): S,            // optional; runs once at host startup
  create(hostState: S): Adapter,
}
```

The host keeps the host state for the life of the process and passes it to
`create` and to every `handle` as `ctx.hostState`. It survives adapter stops
and restarts, so anything written while the adapter was down is there when it
starts again. A module without `hostState` gets `undefined`.

### Serving a subject from host code

Every request the host answers goes through one helper,
`HostRequests.serveRequest(scope, spec)` in `host/host-requests.ts`:

```ts
await requests.serveRequest<Req, Rep>(scope, {
  subject: "some.subject",
  budgetMs: 4_500,               // below the callers' timeout
  replyMode: "cloudevent",       // or "raw"
  replyType: "some.subject.result",
  parse: (raw) => /* parsed(value) or parseFailed("why") */,
  handle: async (req, { deadline, signal, arrivedAt }) => /* reply */,
  errorReply: (code, message) => /* reply for "invalid", "internal" or "expired" */,
});
```

- A message without a reply inbox is counted as `noInbox`, logged and never
  handled, so a stray publish has no effect.
- A request that does not parse gets `errorReply("invalid", ...)`. A parser or
  handler that throws gets `errorReply("internal", ...)` and is logged.
- The deadline is arrival plus `budgetMs`, and `signal` aborts at it. Arrival is
  when the message comes off the bus, so time spent queued behind busy handlers
  counts. A request still queued at its deadline gets `errorReply("expired", ...)`
  without being handled; served subjects answer it as unavailable with reason
  `starting`.
- In `raw` mode the reply bytes go out unchanged. In `cloudevent` mode the reply
  is the `data` of a CloudEvent with a fresh `id`, the `replyType`, source
  `connectors` and the current `time`.
- Each subject keeps `received`, `replied`, `invalid`, `internal`, `expired`
  and `noInbox` counts, shown in `/health`. Serving a subject twice is an error.

## The scoped bus

The host owns the one bus connection. Each adapter run gets a `ScopedBus` that
allows only the subjects in its manifest (`publishes`, `subscribes`,
`requests`; NATS `*` and `>` wildcards work) and refuses anything else with an
error naming the adapter and the subject. The host's own subscriptions use a
separate `host` scope.

Each subscription runs at most `WOOFX3_CONNECTORS_ADAPTER_CONCURRENCY` handlers
at once and queues up to `WOOFX3_CONNECTORS_ADAPTER_QUEUE_CAP` more; messages
beyond that are dropped, counted, and logged once per overload. A handler that
throws is logged and counted and does not end the subscription. When an adapter
stops, every subscription it made is closed and its running handlers are
awaited.

## The companion gateway

The host builds one [companion gateway](./companion/gateway.md) before the
supervisor and stops it after every adapter has stopped. It holds the claims
every adapter manifest makes (`localEndpoints`), checked at startup, and hands
each adapter a handle scoped to its own claims as `ctx.companion`. On the
host's bus scope it subscribes to `db.module_setting.updated` for route
changes, answers `engine.relay_config.set` as the one writer of
`relay.config`, requests `engine.companion_credential.get` from the api,
which asks the dashboard for the bridge credential the gateway caches, and
answers module code's requests to its own endpoints on
`engine.companion_module.request` (see
[Companion gateway → Module requests](./companion/gateway.md#module-requests)).

### The stream session

Every event is stamped with the current stream session, which is held per
process. The host, not each adapter run, subscribes to `session.started` for
the life of the process, so an adapter that starts after a session change
still stamps the current session.

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `WOOFX3_CONNECTORS_PORT` | required; the orchestrator resolves it (see [Service ports](../../operations/deployment.md#service-ports)) | Loopback port of `/health`. Worktree slots use their base port + 6. |
| `WOOFX3_CONNECTORS_RECONCILE_INTERVAL_MS` | `60000` | Backstop: every link is read this often. |
| `WOOFX3_CONNECTORS_BACKOFF_BASE_MS` | `1000` | First retry ceiling. |
| `WOOFX3_CONNECTORS_BACKOFF_MAX_MS` | `300000` | Retry ceiling cap. |
| `WOOFX3_CONNECTORS_PARK_AFTER_FAILURES` | `5` | Failures that park an adapter... |
| `WOOFX3_CONNECTORS_PARK_WINDOW_MS` | `600000` | ...within this window. |
| `WOOFX3_CONNECTORS_STOP_DEADLINE_MS` | `10000` | How long one adapter's stop may take, abort and bus close included. |
| `WOOFX3_CONNECTORS_DB_PROXY_TIMEOUT_MS` | `2000` | Every db-proxy call (the startup ping, each health ping, each link read) is aborted after this. Must be below the runtime's 5 s health check interval. |
| `WOOFX3_CONNECTORS_DB_PROXY_HEALTH_FAILURES` | `3` | Failed db-proxy pings in a row before the runtime's health check fails and reconnects every service. |
| `WOOFX3_CONNECTORS_ADAPTER_CONCURRENCY` | `16` | Handlers one subscription runs at once. |
| `WOOFX3_CONNECTORS_ADAPTER_QUEUE_CAP` | `256` | Messages one subscription queues behind them. |
| `WOOFX3_CONNECTORS_SHUTDOWN_DEADLINE_MS` | `15000` | Whole-process shutdown before exit code 1. Must exceed the db-proxy timeout plus the chat drain plus the larger of the stop deadline and the longest served budget, the platform gateway's included. |

The platform gateway's own settings (`WOOFX3_CONNECTORS_GATEWAY_*`) are listed
in [Platform gateway contract](../../contracts/platform-gateway.md#configuration-and-health).

The companion gateway reads:

| Variable | Default | Meaning |
|---|---|---|
| `WOOFX3_HOSTING` | unset | How the engine is run: `local`, `self` or `managed`. On `local` every endpoint is dialed directly. Any other value stops connectors at startup. |
| `WOOFX3_COMPANION_MAX_BRIDGE_OPENS` | `8` | Bridge opens in flight at once, 1 to 16 (the relay's own limit). |
| `WOOFX3_COMPANION_TICKET_TIMEOUT_MS` | `5000` | One ticket exchange with the relay. Added to the bridge credential request (6000), it must stay below the 15000 ms module session open; startup refuses one that does not. |
| `WOOFX3_MODULE_LOCAL_DIRECT` | `false` | `true` lets module requests on a `self` engine dial their endpoint's address directly. |

The Twitch adapter reads:

| Variable | Default | Meaning |
|---|---|---|
| `WOOFX3_TWITCH_CHANNEL_NAME` | none | The channel to watch; without it, the account that linked Twitch. |
| `WOOFX3_TWITCH_CLIENT_ID`, `WOOFX3_TWITCH_CLIENT_SECRET` | none | The engine's own Twitch app, which refreshes the token itself. Used only when both are set. |
| `WOOFX3_TWITCH_REDIRECT_URL` | `http://localhost` | That app's redirect URL. |
| `WOOFX3_TWITCH_MEMBERSHIP_ENRICHMENT_ENABLED` | `true` | Look up follower status and subscription tier for chatters. |
| `WOOFX3_TWITCH_MEMBERSHIP_TTL_MS` | `600000` | How long a looked-up answer is kept. |
| `WOOFX3_TWITCH_MEMBERSHIP_DEADLINE_MS` | `250` | How long a chat message waits on a lookup before it is published without it. |
| `WOOFX3_TWITCH_TRANSPORT` | `direct` | Where EventSub notifications come from. `direct` holds the engine's own EventSub WebSocket to Twitch; `proxy` dials the PlatformProxy, which holds the subscriptions and delivers stamped events (it needs the two settings below); the rest (chat, chat notices, hype train and ad breaks) still comes over the engine's own EventSub WebSocket, which drops a chat notice's new sub, resub or gift sub, since the proxy delivers those from Twitch's own subscription events. Both splits are derived from the [event rules](../../contracts/event-rules.md). Any other value stops startup. |
| `WOOFX3_TWITCH_PROXY_URL` | unset | The proxy's engine socket (`ws://` or `wss://`). Set together with the token or not at all. |
| `WOOFX3_TWITCH_PROXY_TOKEN` | unset | This engine's bearer token for the proxy, `<engineId>.<secret>`. Never logged. |
| `WOOFX3_TWITCH_SEND_QUEUE_CAP` | `100` | How many platform gateway chat writes may wait behind the one being sent; one more is refused as rate limited. |
| `WOOFX3_TWITCH_SELF_SENT_CAPACITY` | `256` | How many of the engine's own chat lines are remembered while their echo is awaited. |
| `WOOFX3_TWITCH_SELF_SENT_TTL_MS` | `30000` | How long one of the engine's own lines waits for its echo before it is forgotten. |

The chat command dispatcher reads:

| Variable | Default | Meaning |
|---|---|---|
| `WOOFX3_CONNECTORS_DISPATCHER_AUTH_CACHE_CAPACITY` | `2048` | Permission decisions remembered, per viewer, login, trust and command. |
| `WOOFX3_CONNECTORS_DISPATCHER_AUTH_CACHE_TTL_MS` | `5000` | How stale a remembered decision may be after a grant changes. |
| `WOOFX3_CONNECTORS_DISPATCHER_GROUP_LAST_SEEN_CAPACITY` | `4096` | Viewers whose last written group membership is remembered; a forgotten viewer is rewritten on their next line. |
| `WOOFX3_CONNECTORS_DISPATCHER_GROUP_CATALOG_TTL_MS` | `300000` | How long the built-in group catalog is used before it is read again. |
| `WOOFX3_CONNECTORS_DISPATCHER_RELOAD_DEBOUNCE_MS` | `250` | How long a command event waits for more before the commands reload. |
| `WOOFX3_CONNECTORS_DISPATCHER_RELOAD_BACKSTOP_MS` | `300000` | How often the commands reload with no event. |
| `WOOFX3_CONNECTORS_DISPATCHER_DRAIN_MS` | `2000` | How long shutdown waits for chat lines still being handled before abandoning them. |
| `WOOFX3_CONNECTORS_DISPATCHER_TWITCH_API_TIMEOUT_MS` | `10000` | How long a built-in Twitch command waits for the Twitch adapter's answer. Must exceed the adapter's 9000 ms served budget, or slow calls are reported as unknown. |

The OBS adapter reads, for whatever the OBS module's settings leave empty:

| Variable | Default | Meaning |
|---|---|---|
| `WOOFX3_OBS_HOST` | `127.0.0.1` | Host running OBS. Set to any value, it also runs the adapter with no OBS module installed. |
| `WOOFX3_OBS_PORT` | `4455` | OBS WebSocket server port, 1 to 65535. |
| `WOOFX3_OBS_RPC_TOKEN` | none | OBS WebSocket server password. |

and these tunables:

| Variable | Default | Meaning |
|---|---|---|
| `WOOFX3_OBS_BACKOFF_INITIAL_MS` | `1000` | First retry ceiling after OBS could not be reached. |
| `WOOFX3_OBS_BACKOFF_MAX_MS` | `30000` | Retry ceiling cap; at least the initial value. |
| `WOOFX3_OBS_CONNECT_TIMEOUT_MS` | `3000` | One WebSocket connect and sign-in. Below the open timeout. |
| `WOOFX3_OBS_OPEN_TIMEOUT_MS` | `15000` | One attempt, from dialing to a session ready for requests. Through the companion it must exceed the bridge credential request (6000) plus `WOOFX3_COMPANION_TICKET_TIMEOUT_MS` plus the upgrade; startup refuses one that does not exceed the first two. |
| `WOOFX3_OBS_COMMAND_TIMEOUT_MS` | `3500` | One command or listing in OBS before the session is recycled. Below the 4500 ms reply budget of `engine.obs.execute` and `engine.obs_options.get`. |

The host also reads the bus settings (`WOOFX3_MESSAGEBUS_URL`, `_JWT`, `_NKEY`,
`_TOKEN`), `WOOFX3_DATABASE_PROXY_URL` and `WOOFX3_DB_PROXY_TOKEN`, the
service token db-proxy requires (it must pass the shared secret rule). Every
db-proxy call connectors makes carries it, the adapters' included. Invalid
values stop the process at startup with every bad key named.

## Health

`GET http://127.0.0.1:<WOOFX3_CONNECTORS_PORT>/health` answers `200` while the
bus is connected, the reconcile loop is running (its last pass is at most
two backstop intervals old) and db-proxy answers its link reads (fewer than two
passes in a row got no link back), and `503` otherwise. The runtime also pings
db-proxy on its own health check, at most the db-proxy timeout each time, and
restarts the host once `WOOFX3_CONNECTORS_DB_PROXY_HEALTH_FAILURES` pings in a
row have failed. An adapter's state never
makes it fail: a parked adapter is reported, and restarting the host would not
fix what parked it.

```json
{
  "status": "ok",
  "bus": { "connected": true },
  "loop": { "alive": true, "lastPassAt": "2026-10-21T12:00:00.000Z" },
  "dbProxy": { "reachable": true, "failedPasses": 0 },
  "adapters": [
    {
      "id": "twitch",
      "state": "parked",
      "reason": "could not connect",
      "since": null,
      "retryAt": null,
      "changedAt": "2026-10-21T11:58:00.000Z",
      "link": { "connected": true, "enabled": true },
      "counts": { "starts": 5, "failures": 5, "faults": 0, "servedErrors": 0, "stopTimeouts": 0 },
      "bus": { "refusals": 0, "subscriptions": {} },
      "detail": { "broadcasterId": null, "eventSub": null }
    }
  ],
  "companion": {
    "hosting": null,
    "endpoints": [
      { "moduleId": "woofx3_obs", "endpointId": "obs", "owner": "obs", "route": "direct", "address": "127.0.0.1:4455", "lastFailure": null }
    ],
    "bridgeOpens": { "inUse": 0, "limit": 8, "refused": 0 },
    "modules": {
      "sessions": {
        "sessions": [],
        "opening": 0,
        "limit": 32,
        "opens": 0,
        "openFailures": {},
        "closes": { "idle": 0, "route_change": 0, "remote": 0, "stopped": 0 },
        "frames": { "oversized": 0, "binary": 0, "unmatched": 0 }
      },
      "requests": { "send": {}, "request": {} }
    }
  },
  "counters": {
    "chat": {
      "commands": { "storedCommands": 12, "builtins": 6, "lastReloadAt": 1792670400000, "reloadFailures": 0 },
      "lines": { "refused": 0, "from_engine": 4, "no_command": 310, "denied": 1, "cooling_down": 2, "failed": 0, "ran": 9 },
      "replies": { "delivered": 10, "failed": 1 },
      "bus": { "refusals": 0, "subscriptions": {} }
    },
    "hostRequests": { "platform.gateway.api.execute": { "received": 3, "replied": 3, "invalid": 0, "internal": 0, "expired": 0, "noInbox": 0 } },
    "hostBus": { "refusals": 0, "subscriptions": {} },
    "gateway": {
      "outcomes": { "twitch": { "chat.send": { "delivered": 12, "unavailable": 1 } } },
      "idempotency": { "replayed": 0, "coalesced": 0, "mismatched": 0, "held": 13 }
    }
  }
}
```

`counters.chat` is the chat dispatcher: how many stored and built-in commands
are loaded, when the table last loaded (clock milliseconds) and how many
reloads failed, how each chat line ended, how many replies the platform gateway
delivered and how many it did not (no answer, an unreadable answer or a refusal;
the reason is in the log), and the dispatcher's own bus scope. A reply that
fails never makes `/health` fail.

`detail` is whatever the adapter's optional `detail()` returns, for facts worth
seeing at a glance, and `null` when it has none or it throws (the throw is logged
once). The host replaces the value of any key whose name contains `password`,
`token`, `ticket` or `credential` (any case, at any depth) with `"[redacted]"`.
Adapters must still keep secrets out of `detail()`.

`companion` lists every endpoint an adapter claims, from startup, with where
its latest route resolution went and its latest failure, and under `modules`
the sessions held for module requests and the requests answered; see
[Companion gateway → Health](./companion/gateway.md#health). It is redacted
the same way.

Any other path or method answers `404` with
`{"error": {"code": "not_found", "message": "..."}}`.

## Shutdown

SIGTERM, SIGINT and SIGBREAK (Windows) start one graceful shutdown through the
shared `installShutdown`: the health server closes, and the watcher stops once
any read in flight ends (at most the db-proxy timeout). Then the chat
dispatcher stops reading lines and waits at most
`WOOFX3_CONNECTORS_DISPATCHER_DRAIN_MS` for those still being handled; the
gateway and the adapters still answer meanwhile, so those lines get their
replies. Then, together, every adapter is stopped in parallel under its stop
deadline and the host's subscriptions close; held requests are answered as
their adapters stop, and the close waits at most the larger of the stop
deadline and the longest served budget. Lines still running at the end of their
wait are abandoned and logged. The host refuses to start when the shutdown
deadline does not cover all three steps. A second signal, or
`WOOFX3_CONNECTORS_SHUTDOWN_DEADLINE_MS`
elapsing, exits with code 1.
