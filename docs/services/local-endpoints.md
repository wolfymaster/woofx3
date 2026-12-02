# Local endpoints and the companion bridge

A module that controls something on the streamer's own network (OBS today;
lights and VTube Studio later) declares it in its manifest's `local[]` (see
[Module format → Local endpoints](../barkloader/modules.md#local-endpoints-local)).
The module states facts only: what it reaches and which of its settings hold
the address. The engine decides how to reach it.

A local engine on the streamer's PC dials the address straight away. A cloud
engine cannot reach `127.0.0.1` on the streamer's PC, so the woofx3 companion,
a tray app on that PC, dials out to a relay, and the engine reaches the
endpoint through it: the **bridge**.

```
OBS ◀─ws 127.0.0.1:4455─ companion ══(outbound wss)══ relay ◀══wss /bridge/…══ companion gateway ◀─ connectors (obs adapter)
```

An engine the dashboard never sent a relay configuration dials every endpoint
directly.

## The companion gateway

The connectors host's [companion gateway](./companion-gateway.md) is the only
part of the engine that finds a route to a local endpoint or holds a
connection to one. Its `obs` adapter holds OBS's (`woofx3_obs/obs`), and the
gateway holds the sessions module code uses through `ctx.local` for its own
unclaimed websocket endpoints (see
[Companion gateway → Module requests](./companion-gateway.md#module-requests)).
On every connect attempt the gateway reads the module's stored manifest,
settings and secrets and the relay configuration afresh, builds the direct
address (for OBS, each empty setting falls back to connectors' own
`WOOFX3_OBS_*` configuration; module code gets no fallback), and picks the
route; see
[Companion gateway → Routes](./companion-gateway.md#routes) for the table.

Once the ticket is in hand, any failure to open OBS through the bridge other
than OBS refusing the password is also `relay`: the relay refusing the upgrade
(502, 503), the companion refusing the endpoint (4403), or the companion not
reaching OBS. The attempt then waits out the OBS connection's usual backoff,
and `getObsStatus` reports `failure: "relay"` with `route: "companion"` and
the bridge's host, so the dashboard can tell "your companion is offline" from
"OBS is closed". A relay answering 429, or the gateway's own cap on bridge
opens, reads the same way to the streamer and is retried on the same backoff.

The relay closes a bridge with 4401 once it is 12 hours old, and with 1012
when the companion's connection goes. Neither is tied to the engine
credential's five-minute life: a bridge outlives it, since each re-dial
interrupts OBS on a live stream. See
[What the relay does with a bridge](#what-the-relay-does-with-a-bridge). Either
close is an ordinary disconnect: OBS's connection reconnects through its usual
backoff, and the new attempt gets a fresh credential (the api renews it a
minute before it expires) and a fresh ticket.

The endpoint's own password (OBS's) is read from the module's settings on
both routes. Its protocol authentication runs end to end, between
connectors and OBS: the relay and the companion carry the challenge
response, never the password.

## The relay configuration (`relay.config`)

The dashboard (Convex) decides which endpoints go through the companion and
tells the engine with `setRelayConfig`:

```json
{
  "bridgeOrigin": "https://c-abcdefghijkl.woofx3.tv",
  "endpoints": [{ "moduleId": "woofx3_obs", "endpointId": "obs" }]
}
```

The api checks it (an `https:` origin with no path, query or credentials; at
most 50 endpoints; manifest ids and endpoint ids of the right shape) and
forwards it, with the engine client id of the dashboard that sent it, to the
connectors host's companion gateway on NATS `engine.companion.relay_config.set`
(request `{ "config": <configuration> | null }`, reply `{ "status": "stored" }`
or `{ "status": "failed", "error": "…" }`). The companion gateway is the one
writer of engine setting `relay.config`: it checks the configuration again,
stores it, and replies once it is stored. `setRelayConfig(null)` deletes the
setting the same way.

`setRelayConfig` fails when the gateway does not store the configuration: it
refused it, the write failed, or nothing answered within
`WOOFX3_COMPANION_REQUEST_TIMEOUT_MS` (5 seconds by default, and above the
4.5 seconds the gateway answers within). That is the case while connectors is down. The
dashboard's syncEngine retries, and the gateway's next credential renewal
applies the dashboard's configuration anyway (see below), so a missed call
heals.

The gateway writes `relay.config` from two places, `setRelayConfig` and a
dashboard answer that replaces or clears it, so all writes run behind one lock.
A `setRelayConfig` call also invalidates any renewal already under way: its
answer, which was for the old configuration, is neither written nor cached,
and the renewal starts over. After each write the gateway tells its route
watch in-process, which reconnects an endpoint only when the change moves it
to another route: onto or off the bridge, or to another bridge host. Nothing
is published on the bus.

The configuration survives a restart, so the engine knows from its own
database to use the bridge.

## The bridge credential

The credential that opens the bridge lasts five minutes and is never pushed or
stored. The companion gateway caches it until a minute before it expires.
When it needs a new one, it asks the api on NATS
`engine.companion.dashboard_credential` (request `{ "clientId": "…" }`, the
client id stored with the configuration; 6 second timeout, longer than the
api's own 5 second wait for the dashboard). The api asks the dashboard with the
`relay.credential.requested` request (the same URL, Bearer token and envelope
as every callback, answered in the response body):

```json
{
  "relay": {
    "bridgeOrigin": "https://c-abcdefghijkl.woofx3.tv",
    "endpoints": [{ "moduleId": "woofx3_obs", "endpointId": "obs" }],
    "credential": "wfxr1.<kid>.<claims>.<signature>",
    "expiresAt": 1700000300000
  }
}
```

It checks the answer and replies
`{ "status": "answered", "clientId": "…", "answer": <the dashboard's answer> }`,
or `{ "status": "failed", "error": "…" }` when no dashboard answered usably.
The api keeps nothing between requests.

The answer is authoritative. `{ "relay": null }` clears `relay.config`; an
answer naming another bridge or other endpoints replaces the stored
configuration. So an engine that was down when the dashboard sent
`setRelayConfig(null)` stops dialing the bridge the next time it asks for a
credential. A `setRelayConfig` call drops the cached credential, which may be
for another bridge.

The dashboard asked is the one whose engine client id was stored with the
configuration. If that client is no longer registered (the dashboard
registered again), the api asks a registered dashboard instead and names it in
the reply, and the gateway stores that client id.

Only the api talks to the dashboard. connectors never holds the dashboard's
address or credentials, as for the Twitch token (`platform.gateway.token.get`).

## The ticket exchange

obs-websocket-js opens its own WebSocket from a URL and sets the subprotocol
itself, so it cannot send an `Authorization` header. The bridge is therefore
opened in two steps:

1. `POST https://<bridge host>/bridge/<moduleId>/<endpointId>` with
   `Authorization: Bearer <credential>` returns
   `{ "ticket": "<43 base64url characters>", "expiresInMs": 30000 }`.
2. The connection opens `wss://<bridge host>/bridge/<moduleId>/<endpointId>?ticket=<ticket>`.

A ticket is single-use (spent on first presentation, even when that upgrade is
refused), bound to the host, module and endpoint, and lives 30 seconds, so a
ticket in a log is harmless where a five-minute credential would not be. The
companion gateway fetches a fresh one on every connect attempt and never
reuses one.
`getObsStatus` reports the bridge's host as the address, never the path or
the ticket.

The relay passes WebSocket subprotocols end to end: the companion offers OBS
whatever the obs adapter offered, and the relay answers the upgrade with OBS's
choice. Under Bun, connectors imports obs-websocket-js's msgpack build, so it
offers `obswebsocket.msgpack` and the bridge carries binary messages.

## What the relay does with a bridge

The relay is a Cloudflare Worker with one Durable Object per engine instance,
which holds the companion's one outbound socket and every bridge the engine
opens, and moves messages between them. The engine never talks to the
companion directly, so these are the relay's behaviours that an engine, or the
gateway acting for it, can observe. The relay's own design is in the
maintenance repository's `worker/README.md`.

### Bridge hostname and path

The engine dials the `bridgeOrigin` from `relay.config`, a hostname of the form
`c-<12 base32 characters>.<domain>`. It serves only
`/bridge/<moduleId>/<endpointId>`; any other path, a hostname whose route is
not live, or a plain `GET` without an upgrade is 404. The ids in the path name
an endpoint, never an address: the companion decides what to dial.

### What the engine sees

The ticket request (`POST`) answers:

| Status | Body | Meaning |
| --- | --- | --- |
| 200 | `{ ticket, expiresInMs }` | A ticket for this host, module and endpoint |
| 401 | `unauthorized` | The credential is invalid, expired, or for another instance or host |
| 429 | `too_many_tickets` | 16 tickets are outstanding for the instance |
| 503 | `companion_offline` | No companion is connected |
| 503 | `relay_unavailable` | The relay has no signing keys configured |

The upgrade (`GET ?ticket=`) answers:

| Status | Body | Meaning |
| --- | --- | --- |
| 101 | | Open. The `Sec-WebSocket-Protocol` header is the subprotocol OBS chose |
| 401 | `unauthorized` | The ticket is unknown, spent, expired or for another target |
| 400 | `bad_protocols` | The offered subprotocols are malformed, or more than 8 |
| 503 | `companion_offline` | No companion is connected |
| 502 | `companion_refused` | The companion would not open the endpoint: disabled, not installed, not a `websocket` endpoint, unreachable, or OBS chose none of the subprotocols the engine offered |
| 502 | `companion_timeout` | The companion did not answer within 5 seconds |
| 502 | `companion_disconnected` | The companion went away while the bridge was opening |
| 502 | `companion_overflow` | The companion sent more than 1 MiB before the stream opened |
| 502 | `protocol_mismatch` | The subprotocol OBS chose is not one the engine offered, or OBS chose none and the engine offered some |

The gateway sees only the ticket request. Any refusal there is `relay`, except
429, which is `busy`. A 401 gets one retry with a fresh credential (see
[Companion gateway → Routes](./companion-gateway.md#routes)). A refused upgrade
reaches the connection that dialled it, which the obs adapter reports as
`relay`; it is not retried on the spot, since the ticket is already spent, and
the next attempt starts again from a fresh ticket.

### Messages and closes once open

- A bridge carries text and binary messages in order, unparsed. A message over
  1 MiB closes that bridge with 1009 and leaves the others open: there is no
  flow control, so the relay bounds one message instead. A text message that
  is not valid UTF-8 closes it with 1007.
- Messages OBS sends before the relay has finished opening the bridge are held,
  up to 1 MiB, and delivered first.
- The companion's close for a stream (it could not reach OBS, the endpoint was
  turned off or its address changed, or it refused the endpoint with 4403) is
  forwarded to the engine with its code and reason. A close code the protocol
  reserves for local use arrives as 1011.
- The engine closing its socket ends the stream at the companion with the same
  code.

| Close code | Cause |
| --- | --- |
| 1012 | The companion's connection went, or it reconnected |
| 4401 | The bridge is 12 hours old |
| 4403 | The companion refused the endpoint |
| 1009 | A message over 1 MiB, or the companion's 4 MiB queue for the stream is full |

All of them are ordinary disconnects. The gateway's dial, with its fresh
credential and ticket, is the same on every one.

### Which companion

An instance has one companion at a time. The dashboard mints relay credentials
only for the current one, and the relay refuses an older one even while the
current one is offline. A newer companion takes over the instance's socket and
every open bridge closes with 1012, so after a companion is replaced the next
dial reaches the new one without the engine doing anything.

## Overlay recovery

After sceneManager restarts, the browser sources in OBS that show its overlays
hold connections to a process that is gone. They are recovered by
pressing "refresh cache of current page" on those browser sources, found by
their URL (the overlay port and a `/scene/` path), once per start. A refresh
cuts off whatever an overlay is playing, so it is tied to the start and never
to a reconnect.

The refresh is a request on the bus, not a call made when OBS connects:

```
sceneManager ──engine.obs.browser_source.refresh {overlayPort, bootId}──▶ connectors host (obs adapter)
             ◀──{status: "accepted", bootId} | {status: "invalid", error}──┘
```

- After its HTTP server listens, sceneManager sends the request with the port
  it listens on and a `bootId` that names this start. It repeats the request
  until a reply accepts it, so it is not lost when connectors starts later
  or restarts. Only shutdown ends the retrying. A missing
  responder, a timeout or an invalid reply each wait and retry, with a doubling,
  jittered delay capped at a maximum.
- The connectors host answers the subject for as long as it runs, whatever
  the obs adapter is doing, and keeps the request in the adapter's host state,
  which outlives the adapter's runs. A request that arrives while the adapter is
  stopped or restarting is accepted and waits for its next run.
- The adapter refreshes at once when an OBS session is open and otherwise on
  the next session. Each `bootId` refreshes at most once: a repeated request
  for one waiting, being refreshed or already consumed is accepted and changes
  nothing (the last 16 consumed ids are remembered), and a reconnect or an
  adapter restart with no new request refreshes nothing. A request that arrives
  during a refresh runs once more after it.
- Without a message bus sceneManager cannot ask, and logs that once at warn.

| Setting | Default | Meaning |
|---|---|---|
| `WOOFX3_SCENE_MANAGER_OBS_REFRESH_REQUEST_TIMEOUT_MS` | `2000` | How long one request waits for a reply. |
| `WOOFX3_SCENE_MANAGER_OBS_REFRESH_RETRY_BASE_MS` | `1000` | The first retry's delay ceiling; it doubles. |
| `WOOFX3_SCENE_MANAGER_OBS_REFRESH_RETRY_MAX_MS` | `30000` | The ceiling the delay stops growing at. |

The client-side reconnect loop in the overlay page remains the fallback for
everything this cannot cover: OBS not running, OBS started after the overlays,
or a scene open in a plain browser tab.

## Why the companion decides the address

A bridge request names only `(moduleId, endpointId)`. The engine never tells
the companion an address. The companion dials only an address it discovered
itself or the streamer confirmed in its own window, and only for an enabled
endpoint of a module installed on its instance. Module settings can be written
by any instance member, a compromised engine or a malicious module's defaults,
so if the companion dialed what the settings say, `192.168.1.1:80` would give a
cloud engine a pipe to the streamer's router. See
[Engine integrity → Reach into the streamer's network](./engine-integrity.md#reach-into-the-streamer-s-network).
