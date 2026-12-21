# The OBS adapter

What the `obs` adapter in the [connectors host](../index.md) holds and answers. How module code reaches OBS is in [OBS control](./index.md).

`connectors/src/adapters/obs/` holds the engine's one obs-websocket
connection (see [OBS control](./index.md)). It claims the OBS module's
endpoint, `woofx3_obs/obs`, and asks the host's
[companion gateway](../index.md#the-companion-gateway) for a route on every connect
attempt.

- **When it runs.** While a module that controls OBS is installed and active,
  or `WOOFX3_OBS_HOST` is set (see [Linked and enabled](./../index.md#linked-and-enabled)).
  Installing such a module starts the adapter and removing it stops it, with
  no restart. While it runs, OBS being closed is not a reason to stop: the
  connection retries in the background with the shared capped, full-jitter
  backoff (`createBackoff` from `@woofx3/runtime`), from
  `WOOFX3_OBS_BACKOFF_INITIAL_MS` up to `WOOFX3_OBS_BACKOFF_MAX_MS`.
- **Start.** Each start builds a fresh OBS service over `ctx.companion`,
  registers it with `ctx.companion.onRouteChange(woofx3_obs/obs)`, and starts
  connecting. A change to the `woofx3_obs` module's settings, or a relay
  configuration change that moves OBS to another route, reaches the service
  through the gateway's route watch (see [the companion gateway](../companion/gateway.md))
  and reconnects at once. Start resolves without waiting for OBS, so the adapter is `connected` while its
  loop runs, and a request while OBS is closed reaches the handler and is
  answered `OBS is not connected (retrying)` at once. The host's start signal
  stays live for the whole run; when it aborts, the connection stops dialing
  as a stop does.
- **Stop.** Closes the OBS session, cancels any pending retry and ends the
  open deadline and OBS connect timer of an attempt in flight, abandoning a
  route resolution in flight, and a session that opens after the stop is
  closed at once. The service also removes its route-change listener.
- **Manifest.** Publishes, subscribes to and requests nothing (the companion gateway
  asks the api for bridge credentials), claims `woofx3_obs/obs`, and serves:

| Subject | Budget | While the adapter is not running |
|---|---|---|
| `engine.obs.execute` | 4_500 ms, below barkloader `ctx.obs`'s 5_000 | `{ok: false, error: "OBS is turned off in this engine"}`, or `"OBS is starting"` |
| `engine.obs_options.get` | 4_500 ms | `{error: ...}` with the same messages |
| `engine.obs_status.get` | 2_500 ms, below the api's 3_000 | `{state: "stopped", failure: null, address: null}` |
| `engine.browser_source.refresh` | 1_500 ms, below sceneManager's 2_000 request timeout | answered in every state (below) |

- **Overlay refresh.** `engine.browser_source.refresh` has availability
  `always`. The adapter module's host state is a refresh latch: the newest
  request and the last 16 boot ids already refreshed. A valid request is
  latched and accepted at once, whatever the adapter is doing, even while no
  OBS module is installed; the running adapter, or the next one to start,
  refreshes on the current or next OBS session, once per boot id. See
  [Local endpoints → Overlay recovery](../companion/local-endpoints.md#overlay-recovery).
- **`/health` detail.** `state`, `failure`, `route` and `address`, as in
  `engine.obs_status.get`; never the password or a bridge ticket.
