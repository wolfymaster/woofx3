# Deploying the engine

The production image (`Dockerfile.production`) runs the whole engine in one
container: every service under the orchestrator, behind one public port.

## One public port

Only the **edge** listens beyond loopback. It is Caddy, started by the
orchestrator as the `edge` service, configured by `build/config/Caddyfile.edge`,
and it listens on `$PORT` (default `8080`):

| Path | Goes to |
|---|---|
| `/api`, `/api/*` | the api (capnweb HTTP batch and WebSocket) |
| `/health`, `/ready` | the api |
| `/logs/*` | the api (the log stream and export) |
| everything else | sceneManager (overlays, the `/events` SSE stream, assets, the upload relay) |

Responses are proxied unbuffered, so SSE events and capnweb frames arrive as
they are written, and WebSocket upgrades pass straight through.

The split lives in the engine, not in front of it, because some hosts give a
service a single port and a single domain (Railway does). It works the same for
a bring-your-own engine: point one tunnel or reverse proxy at `$PORT` and both
apps are reachable at one origin.

A release archive (not the image) ships `Caddyfile.edge` but not Caddy. The
orchestrator skips a `binary` service whose file is not installed, so an archive
runs its services directly and is reached on their own ports (see
[Service ports](#service-ports)). Unless `WOOFX3_SCENE_MANAGER_URL` is set,
sceneManager's URL is `http://127.0.0.1:<its port>`, which is how the desktop
app's bundled engine is reached; an engine served at another address sets
`WOOFX3_SCENE_MANAGER_URL`. Before tagging, the release
workflow starts the Linux archive with only the settings the desktop app passes
(`.github/scripts/release-local-start-check.sh`) and requires it to report
ready, so every other required setting has to come from the packaged file or
the orchestrator's generated secrets.

## Everything else stays on loopback

db-proxy holds every credential the engine keeps, NATS trusts anyone holding its
one shared token (see [Message bus hardening](#message-bus-hardening)), and hosts
such as Railway put every service in a project on one private network. So every
other listener binds `127.0.0.1` by default, and db-proxy also checks each caller
(see [The db proxy](#the-db-proxy)):

| Service | Setting | Default |
|---|---|---|
| db-proxy | `WOOFX3_DATABASE_PROXY_HOST` | `127.0.0.1` |
| NATS (client and WebSocket) | `WOOFX3_MESSAGEBUS_HOST` | `127.0.0.1` |
| api | `WOOFX3_API_HOST` | `127.0.0.1` |
| sceneManager | `WOOFX3_SCENE_MANAGER_HOST` | `127.0.0.1` |
| barkloader | — | always `127.0.0.1` |

Set a host to `0.0.0.0` only where services run in separate network namespaces
and must reach each other, as `docker-compose.dev.yml` does. That file publishes
the ports it exposes to the host on `127.0.0.1` only: Docker publishes on every
host interface otherwise, past the host's firewall. A blank host setting counts
as unset and keeps the default.

## Service ports

`PORT` is the one fixed port: the edge's public listener, `8080` when unset.
Every other port is internal and is decided by the orchestrator at boot,
before it starts any service:

| Port | Key | Variable |
|---|---|---|
| api | `apiPort` | `WOOFX3_API_PORT` |
| barkloader | `barkloaderPort` | `WOOFX3_BARKLOADER_PORT` |
| db-proxy | `databaseProxyPort` | `WOOFX3_DATABASE_PROXY_PORT` |
| NATS TCP listener | `messagebusServerListeningPort` | `WOOFX3_MESSAGEBUS_SERVER_LISTENING_PORT` |
| NATS WebSocket listener | `messagebusWebSocketPort` | `WOOFX3_MESSAGEBUS_WEBSOCKET_PORT` |
| sceneManager (the browser source) | `sceneManagerPort` | `WOOFX3_SCENE_MANAGER_PORT` |
| connectors | `connectorsPort` | `WOOFX3_CONNECTORS_PORT` |

- **Pinned.** A port set in the environment, `.env` or `.woofx3.json` is used
  as is. Two keys pinning one port, or a pinned port and a configured URL for
  the same service whose ports disagree, stop the orchestrator at startup
  naming both keys.
- **Dynamic.** Any port not pinned is a free loopback port picked for this
  run. The shipped `.woofx3.json` pins none, so an image or archive engine
  picks all of them.
- **Saved.** The browser source port is the exception: users copy it into
  OBS, so when it is not pinned it is picked on the first boot, saved in
  `data/ports.json` under the data directory (the working directory when
  `WOOFX3_DATA_DIR` is unset), and reused on every later boot.

Every service, the edge included, gets the resolved `WOOFX3_*_PORT` variables
and, unless configured, the URLs derived from them: `WOOFX3_BARKLOADER_URL`,
`WOOFX3_BARKLOADER_WS_URL`, `WOOFX3_DATABASE_PROXY_URL`,
`WOOFX3_MESSAGEBUS_URL` and `WOOFX3_SCENE_MANAGER_URL`, each on
`127.0.0.1`. `WOOFX3_API_URL` is never derived: it may be the engine's public
address. The health endpoints in `services.json` and the edge's
`Caddyfile.edge` read the same variables and have no fallback port, so a
missing one stops the orchestrator naming it. A parent process reads the
resolved ports from the `ports` field of the `ready` event (see
[Supervision by a parent process](#supervision-by-a-parent-process)).

**Conflicts.** Before any service starts, the orchestrator binds and releases
every pinned and saved port on `127.0.0.1`. One that cannot be bound is never
swapped for another silently:

- With a supervisor attached (`WOOFX3_SUPERVISOR_STATUS=stdout-jsonl` and
  `--exit-on-stdin-eof`), the boot holds on it: the orchestrator reports
  `needs_decision` and waits, with no time limit, for a `retry` or
  `change_port` command on stdin (see
  [Supervision by a parent process](#supervision-by-a-parent-process)).
  Closing stdin still stops it while it holds.
- Otherwise it reports an `error` event carrying the same diagnosis, logs it,
  and exits non-zero.

The diagnosis names the service, the port, the operating system's error and
error number, where the port came from (`env`, `dotenv`, `file`, `persisted`, or
`dynamic` for a picked port), the key that chooses another, and, when it can be found, the
process holding it, or that the port lies in a Windows excluded port range.
Finding the owner is best effort, bounded at 3 seconds: when the lookup
fails or is not allowed to see the process, the diagnosis goes out without
it.

A picked port is released after picking, so something else may bind it before
the services start. Just before building the services' environment the
orchestrator checks every picked port again and replaces one that was taken
with another free port, its variables and URLs included, up to 3 times; after
that the boot fails with the diagnosis, as above, since there is nothing for a
supervisor to decide about a port nobody chose.

## Message bus hardening

The embedded NATS server (`services/nats`) is locked down by default: it
requires a token from every client, refuses WebSocket upgrades from other web
pages, and listens on loopback. Each setting is a `.woofx3.json` key or its
`WOOFX3_*` variable:

| Key | Variable | Default | Effect |
|---|---|---|---|
| `messagebusToken` | `WOOFX3_MESSAGEBUS_TOKEN` | generated by the orchestrator | Every client must present this token, on the TCP and the WebSocket listener. Required: see below. |
| `messagebusAllowUnauthenticated` | `WOOFX3_MESSAGEBUS_ALLOW_UNAUTHENTICATED` | `false` | `true` lets the server start without a token, accepting anyone who can reach it. Only `true` or `false` is accepted. |
| `messagebusWebSocketSameOrigin` | `WOOFX3_MESSAGEBUS_WEBSOCKET_SAME_ORIGIN` | `true` | Rejects a WebSocket upgrade whose `Origin` names a different host and port than the one it was sent to. `false` turns the check off. |
| `messagebusWebSocketAllowedOrigins` | `WOOFX3_MESSAGEBUS_WEBSOCKET_ALLOWED_ORIGINS` | none | A comma-separated list of origins (`http://127.0.0.1:5173,https://app.example`): only upgrades from these are accepted. Needs the same-origin check off. |
| `messagebusTcpDisabled` | `WOOFX3_MESSAGEBUS_TCP_DISABLED` | `false` | `true` turns off the plain TCP listener, leaving only the WebSocket one. |
| `messagebusServerListeningPort` | `WOOFX3_MESSAGEBUS_SERVER_LISTENING_PORT` | resolved by the orchestrator | The TCP listener's port (see [Service ports](#service-ports)). Required when the server runs on its own; not needed when the TCP listener is disabled. |
| `messagebusWebSocketPort` | `WOOFX3_MESSAGEBUS_WEBSOCKET_PORT` | resolved by the orchestrator | The WebSocket listener's port. Required when the server runs on its own. |

Keys are spelt `messagebusWebSocket…`, like `messagebusWebSocketPort`, and
variables `WOOFX3_MESSAGEBUS_WEBSOCKET_…`, like `WOOFX3_MESSAGEBUS_WEBSOCKET_PORT`.
The server also reads `messagebusWebsocket…` and `WOOFX3_MESSAGEBUS_WEB_SOCKET_…`
as the same settings.

The server refuses to start, naming the problem, rather than run with less
protection or on another port than was asked for. It refuses:

- no token, unless the opt-out is `true`, and a token that fails the
  [secret rule](#engine-secrets);
- a boolean, port or opt-out value it cannot parse, or a port of `0`;
- the TCP and WebSocket listeners on one port while TCP is on;
- an allowed origin that is not `http(s)://host[:port]` with nothing after
  it, and an allowed-origins list while the same-origin check is on;
- a `messagebus…` key or `WOOFX3_MESSAGEBUS_…` variable the engine does not
  know, so a misspelt setting cannot leave its hardening silently off.

**The token.** Run under the orchestrator, the engine needs no token
configured: the orchestrator resolves `messagebusToken` with the other
[engine secrets](#engine-secrets), generating it on first run, and hands it to
every service, the bus included. The same key and variable configure the
server and every client:

| Client | Used by | Reads |
|---|---|---|
| Go, `shared/clients/golang/nats` | db, workflow | `WOOFX3_MESSAGEBUS_TOKEN` (`Config.Token`) |
| TypeScript, `shared/clients/typescript/nats` | api, connectors, sceneManager | `woofx3MessagebusToken` (also `messagebusToken` in api and sceneManager) |
| Rust, `barkloader/app/src/services/nats.rs` | barkloader | `WOOFX3_MESSAGEBUS_TOKEN`, then `messagebusToken` |

Services run without the orchestrator (one at a time, under process-compose,
or as separate containers) must all be given the same token, of at least 32
bytes: `docker-compose.dev.yml` sets a development value on every service, and
`scripts/worktree.sh` writes a random one into a new worktree's `.woofx3.json`.
The `nats` CLI in `infra/docker` needs it too, for example
`nats --server nats://<token>@127.0.0.1:<TCP port>`. `reward/` and `streamlabs/`
connect to an external NATS service, not the engine's, and do not read it.

**Running without a token.** `WOOFX3_MESSAGEBUS_ALLOW_UNAUTHENTICATED=true`
starts the server with no authentication, and it logs a warning saying so at
startup. Anything that can reach the bus can then read every engine message
and request the Twitch token, so keep it to throwaway loopback setups such as
a test run.

**The TCP listener.** The engine's own services all connect over WebSocket
(`WOOFX3_MESSAGEBUS_URL`, `ws://127.0.0.1:<WebSocket port>`). The TCP listener is still used by
`docker-compose.dev.yml`, whose services connect to `nats://messagebus:4222`,
and by the `nats` CLI, so it stays on unless a deployment turns it off.

**Origins.** A web page can open a WebSocket to any address, including
the bus's WebSocket port on `127.0.0.1` of the machine running the browser, and the browser always
sends the page's `Origin` with it. The same-origin check refuses those
upgrades. An upgrade with no `Origin` header is always accepted, and that is
what the engine's clients send: the Go client (nats.go), the TypeScript client
under Bun (`wsconnect`) and the Rust client (async-nats) send none, which their
tests pin. No browser code connects to the bus, the UI included, so the check
breaks no engine client. To admit a browser tool on another origin, turn the
check off and list that origin in `messagebusWebSocketAllowedOrigins`. The
`Origin` header is enforced only by browsers; a native program can send any
value, so this protects against web pages, not local processes, which the token
is for.

## Configuration

Configure a deployment with `WOOFX3_*` variables. They override the image's
baked `/app/.woofx3.json`, and a blank value never overrides a non-blank one, so
the file only supplies defaults. See [Runtime](../libraries/runtime.md) for how keys map to
variable names.

To read the config from somewhere other than the working directory and its
parents, set `WOOFX3_ROOT` (the directory holding `.woofx3.json` and `.env`) or
`WOOFX3_CONFIG` (the config file itself). Unset, every service searches upward
from its working directory. See
[Finding the config](../libraries/runtime.md#finding-the-config).

To keep the engine's state out of its install directory (a release unpacked
under Program Files on Windows cannot write there), set `WOOFX3_DATA_DIR` to an
absolute path. The relative database, module storage, module and upload paths, caches and every
log file then live under it. Unset, it has no effect on any path. See
[The data directory](../libraries/runtime.md#the-data-directory).

## Engine secrets

These secrets keep the engine's services honest with each other and with
browsers, and keep secret module settings sealed at rest:

| Setting | Signs or authenticates |
|---------|------------------------|
| `barkloaderKey` / `WOOFX3_BARKLOADER_KEY` | Requests between the api, barkloader and the other services; upload grants; media proxy URLs. |
| `sceneManagerTokenSecret` / `WOOFX3_SCENE_MANAGER_TOKEN_SECRET` | Overlay session and scene editor tokens. |
| `messagebusToken` / `WOOFX3_MESSAGEBUS_TOKEN` | Every connection to the message bus (see [Message bus hardening](#message-bus-hardening)). |
| `dbProxyToken` / `WOOFX3_DB_PROXY_TOKEN` | Every service's requests to db-proxy (see [The db proxy](#the-db-proxy)). |
| `secretsKey` / `WOOFX3_SECRETS_KEY` | Neither: it is the AES-256 key db-proxy seals `secret` module settings with (see [Secret settings](../services/api/module-settings.md#secret-settings)). |

None ships in `.woofx3.json`. Before it starts any service, the orchestrator
resolves each one from the first of these that holds a usable value:

1. the variable, from the environment or `.env`;
2. the key in `.woofx3.json`;
3. the file the orchestrator wrote on an earlier run: `data/secrets/<name>`
   under the [data directory](../libraries/runtime.md#the-data-directory), or under the
   working directory when `WOOFX3_DATA_DIR` is unset (`barkloader-key`,
   `scene-manager-token-secret`, `messagebus-token`, `db-proxy-token`,
   `secrets-key`). It sits beside the database, so it lives on
   the production image's `/app/data` volume and is copied along with the
   rest of `data/` when a data directory is first set;
4. a new random 32-byte value written to that file with mode `0600` in a
   `0700` directory: hex-encoded for the tokens, standard base64 for
   `secretsKey`.

Every service it starts then gets the resolved values in its environment, over
whatever it inherited. So a fresh install needs no secrets configured, and the
values stay the same across restarts as long as `data/` persists.

A usable `secretsKey` is standard base64 that decodes to exactly 32 bytes.
Any other usable secret is at least 32 bytes once trimmed and is not a well-known
placeholder (`CHANGE_ME`, `changeme`, `change-me`, `secret`, `password`,
`placeholder`, `todo`, `xxx`, `test`, in any case). The orchestrator logs a
warning naming the setting and passes over a value that fails the rule, so an
install still configured with the old `CHANGE_ME` template replaces it on
upgrade instead of failing to start. Replacing `sceneManagerTokenSecret` signs
out open overlays and editors once; they reconnect with a fresh session.

To supply your own, set the variables to random values of at least 32 bytes,
for example `openssl rand -hex 32`. Do this for a container without a
volume at `/app/data`, or the secrets change every time it is recreated. Services run
without the orchestrator (in development, or one at a time) do not generate
anything: sceneManager, the api, barkloader and the message bus refuse to
start, naming the setting, unless they are given a usable value, and db-proxy
and every service that calls it do the same for `dbProxyToken`.

## The db proxy

db-proxy answers only requests that carry the engine's service token as
`Authorization: Bearer <dbProxyToken>` and name an allowed host. The api,
barkloader, connectors, sceneManager and the workflow engine all send
the token on every call. A request without it, or with the wrong one, gets a
Twirp `unauthenticated` error (HTTP 401). The token is the same for every
service; there is no per-service list of allowed calls.

The Host check stands against DNS rebinding: a web page that points its own
domain at `127.0.0.1` still sends that domain as its Host, so it gets a Twirp
`permission_denied` error (HTTP 403) before the token is considered. Loopback
names (`localhost`, `127.0.0.1`, `::1`) are always allowed. Add the names other
containers use to reach db-proxy, comma-separated, to
`WOOFX3_DATABASE_PROXY_ALLOWED_HOSTS` (`docker-compose.dev.yml` sets `db`).

The HTTP server also bounds how long it waits on a client and how much it reads:

| Setting | Default |
|---|---|
| `WOOFX3_DATABASE_PROXY_READ_HEADER_TIMEOUT` | `5s` |
| `WOOFX3_DATABASE_PROXY_READ_TIMEOUT` | `30s` |
| `WOOFX3_DATABASE_PROXY_WRITE_TIMEOUT` | `60s` |
| `WOOFX3_DATABASE_PROXY_IDLE_TIMEOUT` | `120s` |
| `WOOFX3_DATABASE_PROXY_MAX_BODY_BYTES` | `8388608` (8 MiB) |

Timeouts are Go durations (`45s`, `2m`). A request body declared larger than
the cap is refused with HTTP 413. A value that does not parse, or is not
positive, stops db-proxy at startup.

## Host and Origin checks

The api and sceneManager refuse requests by their `Host` and `Origin` headers.
Both checks are on by default; nothing has to be set for an engine on your own
machine to be protected from other web pages and from DNS rebinding.

| Setting | What it does |
|---|---|
| `WOOFX3_ALLOWED_HOSTS` | A request whose `Host` is not listed is answered `421 Misdirected Request`. This stops DNS rebinding: a page on a hostile name that resolves to the engine still sends its own name as the Host. |
| `WOOFX3_ALLOWED_ORIGINS` | A request that sends an `Origin` not listed is answered `403`, WebSocket upgrades and CORS preflights included. A request with no `Origin` is allowed. CORS echoes the request's origin with `Vary: Origin`. |
| `WOOFX3_SCENE_MANAGER_ALLOWED_ORIGINS` (`sceneManagerAllowedOrigins` in `.woofx3.json`) | sceneManager's own origin list, checked the same way. When it is not blank, sceneManager uses it instead of `WOOFX3_ALLOWED_ORIGINS`; the api never reads it. |
| `WOOFX3_UI_URL` | The origins of the dashboards the engine is used from, added to the default Origin list. `uiUrl` in `.woofx3.json`. |

When a setting is unset or blank, a default list applies:

- **Origins**: `http://localhost:*`, `http://127.0.0.1:*`, `tauri://localhost`
  and `http://tauri.localhost` (local dev servers on any port, and the desktop
  app's webview), plus the origin of each URL the service is configured to be
  reached at: the api adds `WOOFX3_API_URL` and `WOOFX3_SCENE_MANAGER_URL`,
  sceneManager adds `WOOFX3_SCENE_MANAGER_URL`. Both add the origins in
  `WOOFX3_UI_URL`, and sceneManager also adds `null`, for widget frames (see
  below).
- **Hosts**: only on a service reachable over loopback alone, meaning it binds
  a loopback address and `WOOFX3_BEHIND_EDGE` is not `true`. Then `localhost`,
  `127.0.0.1` and `[::1]` on any port, plus the hosts of the same configured
  URLs. A service that binds another interface, or sits behind the edge, does
  not check Host by default: the Host it sees is whatever the proxy in front of
  it sends (behind the edge Worker, the hosting provider's own domain), which
  only the operator knows. List it in `WOOFX3_ALLOWED_HOSTS` to turn the check
  on.

`WOOFX3_BEHIND_EDGE` (`true` or `false`, anything else stops the service)
tells the services that the edge forwards to them. They bind loopback either
way and cannot see the edge, which is public whether or not `PORT` is set, so
the production image sets it to `true`; set it yourself only when you put your
own proxy in front of services that bind loopback. Both services log the Host
and Origin lists they resolved at startup (`*` for an unchecked list).

Set a list to `*` to turn that check off: every Host, or every Origin with
CORS `Access-Control-Allow-Origin: *`. `*` must be the only entry.

A dashboard that calls the engine from a browser on any other origin must be
allowed. That includes the hosted dashboard and its PR previews, for managed
engines and for a local engine opened from the hosted dashboard, and a dev
dashboard served from a custom name. Name it in `WOOFX3_UI_URL` to add it to
the defaults: the dashboard holds the api's live WebSocket and opens the scene
editor's WebSocket on sceneManager, and both are refused from an origin not
allowed. The dashboard's server-side calls (the registration handshake,
webhooks) send no `Origin` and need nothing.

`WOOFX3_UI_URL` is a comma-separated list of `scheme://host[:port]` or
`scheme://*.domain[:port]` entries, matched like the origins below. Managed
engines are given it by the service that provisions them: the hosted
dashboard's origin, and for a preview engine also every subdomain of the
preview domain, since one preview engine is shared by the previews of every
pull request on its release. Unset or blank, it adds nothing, which is what an
engine on your own machine used from a local or desktop dashboard needs. A
malformed entry stops both services at startup, and so do `*` and `null`,
which are not dashboards: turning the check off is `WOOFX3_ALLOWED_ORIGINS`'s
job. An explicit `WOOFX3_ALLOWED_ORIGINS` replaces the whole default list,
`WOOFX3_UI_URL` included, so list the dashboard there too when you set it.

Each is a comma-separated list, read by both services except sceneManager's
own list, and an explicit list replaces its default rather than adding to it.
A malformed entry stops the service at startup, naming the setting it came
from, and so does a value that is not a list at all, such as `true`. The api
also refuses to start when its origin list contains `null`: nothing that calls
the api sends it, and a listed `null` would admit every sandboxed page.

sceneManager's own list replaces the shared one (and the defaults); it does
not add to it, so repeat the shared origins in it. Each setting is looked up
on its own (the environment, then `.env`, then `.woofx3.json`), and then the
own list wins whatever its source: a `sceneManagerAllowedOrigins` in
`.woofx3.json` takes precedence over a `WOOFX3_ALLOWED_ORIGINS` set in the
environment.

Matching rules:

- **Hosts** are `name` or `name:port`, case-insensitive; IPv6 literals are
  bracketed (`[::1]`, `[::1]:8080`). A bare name matches on any port; with a
  port, only that port. A browser leaves the default port out of `Host`, so
  `name:80` and `name:443` also match a `Host` with no port. List every name the services are reached by, internal
  ones included: barkloader posts job results to the api at `WOOFX3_API_URL`,
  and health checks usually use `127.0.0.1`. Behind the edge, the Host is the
  one the edge was reached by, since Caddy passes it through.
- **Origins** are `scheme://host[:port]`, compared as web origins, so
  `https://app.example` and `https://app.example:443` are the same entry.
  `scheme://host:*` matches that scheme and host on any port (for example
  `http://localhost:*` for local dev servers). A scheme the URL standard gives
  no origin to, such as `tauri://localhost` from the desktop app's webview on
  macOS and Linux, is compared as `scheme://host[:port]`, case-insensitively;
  on Windows the webview sends `http://tauri.localhost`. The literal `null` matches the
  opaque origin sandboxed frames send, and nothing else matches it.
  `scheme://*.domain[:port]` matches every subdomain of `domain`, at any
  depth, on that scheme and port, but not `domain` itself. Its domain needs
  two or more labels (`https://*.example` is refused), and a `*` anywhere
  else in an origin is refused.

A browser sends no `Origin` on a top-level navigation or a same-origin `GET`,
which is why an absent Origin is allowed; OBS, the CLI and peer services send
none either. What an overlay sends to sceneManager:

- An **OBS browser source** loads `/scene/{id}` as a navigation (no Origin), and
  its same-origin `GET`s, the `/events` SSE stream included, send none. Its
  `POST`s (delivery acknowledgements, widget status, session refresh) send the
  page's own origin: sceneManager's public origin, as OBS reaches it. The
  default covers it when that is `WOOFX3_SCENE_MANAGER_URL` or a loopback
  address; an explicit list must include it.
- **Widget frames** are sandboxed with an opaque origin. What they load from
  sceneManager can arrive with `Origin: null`: the widget host shim
  (`/assets/widget-host-shim.js`), the module's files (`/assets/modules/...`)
  and the asset library (`/assets/user/...`), media through the media proxy,
  and the font stylesheet (`/fonts/css`) and the font files (`/fonts/files/...`)
  it names. CORS-mode loads always send it, and Firefox sends it even for a
  sandboxed frame's plain `<script src>`, so a no-cors load is treated the
  same. A frame
  document itself is a navigation and sends none. sceneManager's default
  list allows `null`; an explicit list must include it when widgets load
  anything from sceneManager. The api has no such caller and refuses `null`,
  so list it in `WOOFX3_SCENE_MANAGER_ALLOWED_ORIGINS` (with the rest of
  sceneManager's origins), never in `WOOFX3_ALLOWED_ORIGINS`.

  An admitted `null` is admitted only on those paths and on the overlay page
  itself (`/scene/{id}?token=...`), whose navigation some browsers send with
  `Origin: null` and which its token authorizes. Every other route, the
  overlay page's session and event routes, frame documents, uploads, the
  editor WebSocket and `/health` included, answers `Origin: null` with `403`. An admitted `null` cannot tell one sandboxed page from another,
  though, and apart from the media proxy those paths take no token: any
  sandboxed page, on any site,
  opened in a browser that can reach sceneManager's Host can read a module's
  files, an asset library file or a cached font file, if it knows the path.
  The asset library is the one piece of user data among them. Keep the Host
  check on, and keep sceneManager on loopback or behind the edge, where that
  browser is the streamer's own.
- The **scene editor** WebSocket sends the dashboard's origin.

A desktop engine on loopback needs none of this: the defaults are what it
would list. A managed engine behind the edge only needs the hosted dashboard
(`https://dashboard.example` stands in for it), since its own public origin is
already a default:

```bash
# both services
WOOFX3_UI_URL=https://dashboard.example
```

To check Host as well, or to replace the defaults, list everything
explicitly: the dashboard next to the engine's own public origin, and the
names its Host can carry, health checks included:

```bash
# both services
WOOFX3_ALLOWED_HOSTS=eng-0a1b2c3d.up.railway.app,127.0.0.1
WOOFX3_ALLOWED_ORIGINS=https://dashboard.example,https://streamer.example
# sceneManager: the same origins, plus null for widget frames
WOOFX3_SCENE_MANAGER_ALLOWED_ORIGINS=https://dashboard.example,https://streamer.example,null
```

## Client registration

A dashboard or desktop shell becomes a client of the engine by calling
`registerClient` over `/api`, which returns the client id and secret it
authenticates with from then on. That response is the only place the secret
appears: the db proxy stores only its SHA-256 hash, so a client that loses its
secret registers again.

A secret stored in plain text, issued before secrets were hashed, is hashed and
its plain text cleared when the db proxy starts, before it serves. Rolling back
to a release from before hashing therefore refuses every existing client; see
"Rollback compatibility" in `docs/operations/releases.md`.

On SQLite, clearing a secret leaves its bytes in the file's free pages, so the
db proxy then rewrites the database file with `VACUUM`. It records that the
rewrite is owed in the same transaction that clears a secret, and forgets it
only once the `VACUUM` succeeds: a start that fails or is stopped during the
rewrite leaves it owed, and the next start does it. The rewrite runs once,
before the db proxy serves, and on a large database it can take a while; the
db proxy logs when it starts and ends it. Until then the api's `/ready`
answers 503, and the orchestrator reports the api unhealthy after its health
timeout but keeps it running and reports it healthy once it is ready.

On Postgres the old row versions stay on disk until the server's (auto)vacuum
reclaims them. On either, a backup taken before the upgrade still holds the
plain text; replace or destroy it as you would any copy of a credential.

A client a browser obtained by pairing (see `docs/services/api/pairing.md`) is
bound to the web origin it paired from. `authenticate` refuses its
credentials from any other origin, or from a request with no `Origin`, with
the same refusal as wrong credentials. A registered client has no such
binding.

The binding stops the secret being used from another web page, because a
browser always sends the page's real `Origin`. It is not a defence against a
stolen secret: any client outside a browser, on any machine that can reach
the engine, can send the paired origin. Treat a paired secret like any other
client secret, and delete the client if it is exposed. A reverse proxy in
front of the engine must pass `Origin` through; one that drops it locks every
paired client out.

Who may register is set by `WOOFX3_REGISTRATION_MODE`:

| Mode | Who may register |
|---|---|
| `open` | Anyone who reaches the engine. |
| `token` | Only a caller presenting the registration token. |
| `first` | Anyone while the engine has no registered client (trust on first use). After that, only a caller presenting the token, or nobody when there is none. |

Unset, the mode follows from the token: `token` when one is configured, `first`
when not. Managed engines are given `WOOFX3_REGISTRATION_TOKEN` by maintenance
and no mode, so they require it. An engine given neither belongs to the first
client that registers, normally the dashboard's one-time handshake. To register
another client later, see
[The self-hosted token file](#the-self-hosted-token-file); on an engine that is
not self-hosted, set `WOOFX3_REGISTRATION_TOKEN` or
`WOOFX3_REGISTRATION_TOKEN_FILE` and present it.

`open` is never a default, and it is only allowed on an engine reachable over
loopback alone: the api refuses to start in `open` mode when it binds a
non-loopback address or `WOOFX3_BEHIND_EDGE` is `true` (it sits behind the edge).

The token comes from one of:

- `WOOFX3_REGISTRATION_TOKEN`, the token itself.
- `WOOFX3_REGISTRATION_TOKEN_FILE`, a path. If the file exists its trimmed
  contents are the token (an empty file stops the api). If not, the api
  generates a 256-bit token, writes it there with mode `0600` (creating the
  directory `0700`), and uses it. The file is written under a temporary name
  and hard-linked into place, so a reader never sees it half-written. A parent
  process such as a desktop shell reads the same file to register. On Windows
  the mode bits do not apply and the file takes its directory's permissions, so
  put it in a directory only the user can read, such as one under
  `%LOCALAPPDATA%`.

Setting both is a startup error, as are `open` with a token and `token`
without one. A token file is read again at every registration, so replacing its
contents takes effect at once. While it is missing, empty or unreadable the api
refuses any registration that needs the token; it only generates one when it
starts.

#### The self-hosted token file

An engine with `WOOFX3_HOSTING=self` and neither variable above keeps a token
in `data/secrets/registration-token` under the data directory
(`WOOFX3_DATA_DIR`), or under the working directory when that is unset. In the
production image this is `/app/data/secrets/registration-token`, on the
`/app/data` volume. A token file of its own does not change the mode: it stays
`first` unless `WOOFX3_REGISTRATION_MODE` says otherwise. The api logs the path
at startup, never the token. If the file cannot be created or read at startup,
the api logs a warning with the path and the reason and starts with no token:
the first client can still register, and no later one. Fix the file and restart.
In `token` mode, or for a file named by `WOOFX3_REGISTRATION_TOKEN_FILE`, the
api stops instead. The image does not set `WOOFX3_HOSTING`, so set it
to `self` on the container.

- **First sign-in:** connect the dashboard to the new engine. The first client
  needs no token.
- **Adding another tool:** read the token on the server and give it to the tool
  as its registration token. Under Docker:
  `docker exec <container> cat /app/data/secrets/registration-token`.
- **Replacing the token:** write a new long random value to the file, keeping it
  readable by the engine's user (UID 65532 in the image). The old token stops
  working at once. Clients already registered keep working, because they use
  their own credentials.

The `woofx3` command-line tool can also show the token with
`woofx3 engine token show` and replace it with
`woofx3 engine token rotate --file <path>`.

A client may register a `callbackUrl`, where the engine POSTs every event with
the client's callback token. It must be `https`, or plain `http` to a loopback
address, with no user name, password or fragment; anything else is refused with
`RegistrationRefused`. A stored callback URL that does not meet the rule (one
registered before it existed) is skipped, with a warning naming the client,
until the client registers again. The engine never follows a redirect from a
callback URL, gives each POST 5 seconds including its response, and reads at
most 64 KiB of a response.

`first` decides by asking the db proxy whether any client exists, on every
registration, so the lock survives restarts; removing every client opens
registration again. Registrations are handled one at a time in this mode, so two
callers racing on a new engine cannot both be first.

A client then calls `authenticate` with its id and secret. The api asks the db
proxy to check them and reuses a successful check for
`WOOFX3_AUTH_CACHE_TTL_MS` milliseconds (default `60000`), keyed on the id and
a hash of the secret, so neither a wrong secret nor an earlier success changes
the answer for another secret. Failed checks are never reused. Deleting a
client drops its cached checks at once.

`WOOFX3_PLATFORM_GATEWAY_TIMEOUT_MS` (default `12000`) is how long
`sendToPlatforms` waits for the platform gateway's reply; it cannot be set below
`12000`, the gateway's caller window (see [Platform gateway](../contracts/platform-gateway.md)).

### Refusals

capnweb sends a rejected call's error name and message, but the receiving side
rebuilds any name it does not know as a plain `Error`. So each refusal is
carried in its message, which starts with a marker that a guard from
`@woofx3/api/rpc` recognises:

| Call | Message starts with | Guard |
|---|---|---|
| `registerClient` | `RegistrationRefused: ` | `isRegistrationRefused` |
| `authenticate` | `AuthenticationRefused: ` | `isAuthenticationRefused` |

The marker is for code, not people: `refusalReason(err)` returns the sentence
after it, to show to a user, or null when the error is not a refusal.

An authentication refusal means db-proxy does not know the client id and
secret (`AuthenticationRefused: Invalid client credentials`). Retrying the same
credentials cannot succeed, so a client stops and asks for new ones instead of
backing off. When the api cannot reach db-proxy, or db-proxy answers with
anything but a verdict, `authenticate` rejects with an error named
`AuthUnavailable` on the engine side and no refusal marker, which a client
retries.

### Deleting a client

`deleteClient(clientId)`, which any authenticated client may call (an
[API key](../services/api/api-keys.md) only with the scope `clients:admin`), removes the
client and ends every session it already holds:

- each of its WebSockets is closed with code `4401` (`CLIENT_REVOKED_CLOSE_CODE`
  in `@woofx3/api/rpc`) and reason `client revoked`, after the reply to the
  `deleteClient` call is sent, so a client that deletes itself still gets its
  answer;
- any call that starts on one of its sessions afterwards, including one in an
  HTTP batch, which has no socket to close, is refused with
  `AuthenticationRefused: client revoked`; a call already running when the
  client is deleted finishes;
- its trusted credentials are forgotten, so authenticating with them again is
  refused;
- a session that was still authenticating when the client was deleted is
  refused rather than admitted;
- its event-stream, stream-event and trigger-change subscriptions end, from
  every session it made, including one it already disposed and one on a
  socket that stays open for another client;
- events stop going to its callback URL at once, and it is no longer offered
  as a client that can answer a request, whatever happens to the refresh of
  the callback list that follows.

A delete that db-proxy reports as failed still ends the client's open
sessions and callbacks, because the engine cannot tell whether it committed.
The client authenticates again, and the refresh that follows lists its
callback URL again.

A socket that also carries a live session of another client stays open for
that session; only the deleted client's sessions on it end.

## Barkloader processing callbacks

barkloader reports asynchronous asset jobs (thumbnails) by POSTing to the api's
`/webhooks/barkloader/processing`, sending the engine secret
(`WOOFX3_BARKLOADER_KEY`) as `Authorization: Bearer <key>`.

The callback URL arrives in the processing request, so barkloader accepts one
only on the api's origin (scheme, host and port; default ports are the same
origin written or not) and answers `400` to any other. It resolves the api's
URL the way the api does: `WOOFX3_API_URL` when set, otherwise
`http://127.0.0.1:<WOOFX3_API_PORT>`, and it refuses to start when neither
is set.
When that URL is on loopback, `localhost`, `127.0.0.1` and `::1` all name it,
but only on its port. A `WOOFX3_API_URL` that is not an http(s) URL stops
barkloader at startup. If the api is reached at an address other than its
default, set `WOOFX3_API_URL` for barkloader to the same value the api uses.

The api checks that header only when `WOOFX3_BARKLOADER_WEBHOOK_AUTH=required`;
unset (or `off`) it accepts every callback. A callback without the right token
is then answered `401` and not recorded. Because the check is opt-in,
barkloader and the api can be updated in either order: turn it on once the
running barkloader sends the header.

## Startup

The orchestrator migrates the database before any service opens it:
`services.json` declares `migrate` (the bundled `migrate -cmd up`) as a
run-once step that db-proxy depends on, so db-proxy starts only once the step
has exited with status 0. The image's entrypoint, the release archives'
`start.sh` and `start.bat`, and a desktop shell that runs the orchestrator
itself all go through it. Migrations are tracked in the database's
`migrations` table, so a database that is already up to date makes the step a
no-op. A failed migration, or a `migrate` that cannot be started, stops every
service and exits the orchestrator, and so the container, non-zero: a deploy fails instead of booting services
against a half-migrated schema.

The image runs as UID 65532 and keeps its state in `/app/data`. A host that
mounts a root-owned volume there must start the container as root (Railway:
`RAILWAY_RUN_UID=0`); the entrypoint then hands `/app/data` to 65532 and drops
privileges before the orchestrator starts.

The orchestrator starts each service once the services it depends on are up.
The api declares `GET /ready` as its health endpoint in `services.json`, so the
edge starts once the api reports ready, or after 30 seconds if it has not by
then; a timeout is logged as a warning and never stops the engine. A service's
`health_timeout` in `services.json` raises that limit for it. The probe goes to
`127.0.0.1` on the api's resolved port (see [Service ports](#service-ports)).

## Module storage

Module storage (`ctx.storage`) is an embedded SQLite file owned by db-proxy,
separate from the system database. It is the one piece of engine state that
lives on the engine's own disk, so it is the piece that decides how an engine
survives a redeploy or a move to another host.

| Key (`.woofx3.json` / variable) | Required | Meaning |
|---|---|---|
| `storagePath` / `WOOFX3_STORAGE_PATH` | yes | The SQLite file, e.g. `/app/data/module-storage.db`. |
| `storageReplicaUrl` / `WOOFX3_STORAGE_REPLICA_URL` | no | Litestream replica URL. Unset is local mode. |
| `storageReplicaAccessKeyId` / `WOOFX3_STORAGE_REPLICA_ACCESS_KEY_ID` | no | S3 access key for the replica. |
| `storageReplicaSecretAccessKey` / `WOOFX3_STORAGE_REPLICA_SECRET_ACCESS_KEY` | no | S3 secret key for the replica. |

Set the credentials as variables on the host, never in the baked
`.woofx3.json`. When they are unset, the replica client falls back to the
standard AWS sources (`AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, instance
roles).

### Local mode

With no replica URL, db-proxy opens the file and serves. SQLite's automatic
checkpointing keeps the write-ahead log bounded, every commit is synced to disk
before it is acknowledged, and the file on disk is the only copy: back up
`/app/data` the way you back up anything else on that machine.

### Replicated mode

With a replica URL, db-proxy embeds [Litestream](https://litestream.io) and
streams every commit to S3-compatible object storage (S3, R2, B2, MinIO, or a
`file://` directory):

```
s3://<bucket>/engines/<engine-id>/storage?endpoint=https://<account>.r2.cloudflarestorage.com&region=auto
```

- **Restore before serving.** When the storage file is missing, db-proxy
  restores it from the replica before it listens at all. A replica with no
  backup yet (a new engine) starts an empty file. A restore that fails, for
  any other reason, leaves db-proxy not serving and retrying; it never starts
  with an empty store in place of the real one. `GET /ready` stays `503`
  throughout, because db-proxy does not answer until storage is open.
- **Durability.** A graceful shutdown flushes everything to the replica
  before db-proxy exits. A crash can lose up to about one second of writes,
  Litestream's sync interval.
- **Moving between modes** needs no tooling. Local to replicated: start with a
  replica URL; Litestream uploads the existing file as its first snapshot.
  Replicated to local: start once with the URL on a host with no file, so it
  restores, then remove the URL.
- **Sharing the asset bucket.** The replica can live in the same bucket as
  barkloader's assets (`S3_BUCKET`) under a prefix of its own, such as
  `module-storage`. Barkloader keeps to its `user/`, `modules/` and
  `archives/` prefixes, so the two never overlap; any cleanup added to
  barkloader must stay inside those prefixes, or it can delete the replica.

**One writer per replica path.** Two engines writing the same bucket path can
leave a replica that cannot be restored. Give every engine its own path, and
never run two containers of one engine at once. Railway does not overlap
deploys of a service that has a volume attached; without a volume, that
guarantee is gone and an engine would need a lease before opening storage.

**Keep the volume.** Replication makes a volume optional, but with one a
redeploy reopens the local file instead of restoring it, which is faster and
does not depend on the bucket being reachable at boot. Without one, every boot
restores from the bucket (seconds at per-streamer sizes, growing with the
database).

### Shutdown

On SIGTERM the orchestrator stops the services in reverse dependency order and
kills whatever is still running after 25 seconds. A service is signalled only
once every service that depends on it has exited, so the services stop in
waves: first those nothing depends on (the edge, wooflow, twitch,
woofwoofwoof), then the api and sceneManager, then barkloader, and last
db-proxy and the message bus.

1. The waves before the last share the first 8 seconds. This is when the
   workflow engine lets runs in flight finish, and records the ones it has to
   abandon as failed (see
   [Stopping the Engine](../services/workflow/execution.md#stopping-the-engine)). db-proxy
   and the message bus are still up, so those outcomes can be written and
   announced. A wave still running when the 8 seconds are up no longer holds
   back the next.
2. db-proxy and the message bus are signalled once everything else has exited,
   or the 8 seconds are up. db-proxy stops serving, then closes module storage,
   which makes the final flush to the replica (bounded at 10 seconds).

A run-once step (the migration) is never signalled: cut off partway, a
migration can leave a half-applied schema. One still running when the engine
stops has the whole 25 seconds to finish and is killed only then. Its
migrations do not run in a transaction, because the SQLite migrations that
rebuild tables must turn foreign key enforcement off, which cannot change
inside one.

The host must allow at least 25 seconds between SIGTERM and SIGKILL; on
Railway, set `RAILWAY_DEPLOYMENT_DRAINING_SECONDS` to 30 or more.

### Supervision by a parent process

A program that starts the orchestrator itself, such as a desktop shell, can ask
it for machine-readable status. Both switches are off by default, and then the
orchestrator behaves exactly as above: services share its stdout and stderr, and
only a signal stops it.

- `WOOFX3_SUPERVISOR_STATUS=stdout-jsonl` writes status as JSON lines on stdout.
  Stdout then carries nothing else: the orchestrator logs to its log file only,
  and each service's stdout and stderr are appended to `<service>.output.log`
  in the log directory (`<data dir>/logs` under
  [`WOOFX3_DATA_DIR`](../libraries/runtime.md#the-data-directory), else `logs/` next to the
  orchestrator).
- `--status-file <path>` writes the same lines to a file, truncated at start.
  Alone, it changes nothing else.
- `--exit-on-stdin-eof` stops the services and exits, as on SIGTERM, when the
  orchestrator's stdin closes. A parent that keeps the write end of a pipe open
  is then covered even when it is killed outright. The services get the null
  device as stdin. Together with `stdout-jsonl`, stdin also carries the
  supervisor's commands, one JSON object per line:
  - `{"command":"retry"}` checks the held port again: if it is free the boot
    goes on, otherwise a fresh `needs_decision` is reported.
  - `{"command":"change_port"}` is accepted only while holding on the saved
    browser source port: it picks a free port, saves it, reports
    `port_changed` and goes on.

  A line that is not a valid command, `change_port` on a pinned port, or any
  command while no decision is pending is ignored with a warning in the log.

Each line is one event, with an RFC 3339 `time`:

```json
{"event":"service","time":"2026-10-17T12:00:00.1Z","name":"api","status":"starting","pid":4242}
{"event":"service","time":"2026-10-17T12:00:03.2Z","name":"api","status":"healthy","pid":4242}
{"event":"ready","time":"2026-10-17T12:00:04.0Z","ports":{"api":41001,"barkloader":41002,"dbProxy":41003,"messagebusTcp":41004,"messagebusWebSocket":41005,"sceneManager":41006,"connectors":41007}}
{"event":"service","time":"2026-10-17T12:05:00.0Z","name":"api","status":"stopped","pid":4242,"message":"exit status 0"}
{"event":"stopped","time":"2026-10-17T12:05:01.0Z"}
```

- `service` — a service moved to `starting`, `healthy`, `unhealthy` or
  `stopped` (with how it exited in `message`), or was `skipped` because its
  prebuilt binary is not installed. A run-once step (`migrate`) is `starting`
  while it runs and `completed` once it exits with status 0; any other exit is
  reported `stopped`, followed by an `error` naming it. A step that cannot be
  started at all gets the `error` alone.
- `ready` — every service is healthy, and every run-once step completed, at
  once; sent once per run. Its `ports` holds the port each service was
  resolved to (see [Service ports](#service-ports)), under the names `api`,
  `barkloader`, `dbProxy`, `messagebusTcp`, `messagebusWebSocket`,
  `sceneManager` and `connectors`. A service with
  a `health_endpoint` in `services.json` is healthy when a `GET` of it answers
  `200`; one without is healthy as soon as its process has started, whether or
  not it has finished starting up. A service whose check times out is
  `unhealthy` but is still checked, and turns `healthy` when its check passes.

  In the shipped `services.json`, `ready` therefore means:

  - the api's `GET /ready` answered `200`: db-proxy is reachable, the database
    is fully migrated, and barkloader has reported ready over the message bus
    (see [Readiness and version](#readiness-and-version) below);
  - sceneManager's `GET /health` answered `200`: its HTTP server is listening
    (on `WOOFX3_SCENE_MANAGER_PORT`);
  - `migrate` exited with status 0: the database is migrated;
  - connectors' `GET /health` answered `200`: its bus connection is up and
    its reconcile loop is running (on `WOOFX3_CONNECTORS_PORT`). A stopped or parked Twitch adapter does not fail it;
  - the message bus, wooflow and the edge each have a
    running process. None of them serves an HTTP health route, so nothing more
    is known about them, beyond the bus working for barkloader.

  Both checks go to `127.0.0.1`, so a deployment that sets
  `WOOFX3_ALLOWED_HOSTS` must list it.
- `needs_decision` — the boot is held on a pinned or saved port that cannot
  be bound (see [Service ports](#service-ports)). It carries the diagnosis
  fields `service`, `port`, `error`, `errorCode` (left out when there is no
  OS error number), `source`, `key`, `process` (`{"name","pid"}` or `null`)
  and `reserved`, and `commands`: `["retry"]`, or `["retry","change_port"]`
  for the saved browser source port.
- `port_changed` — after `change_port`: `service`, `oldPort` and `newPort`.
- `conflict_cleared` — every held port is settled and the boot continues.
- `error` — a service could not be started or a run-once step failed (`name`
  set), or the orchestrator could not start at all or stopped because a step
  failed (no `name`; it exits non-zero after this line, with no `stopped`).
  An `error` about a port that cannot be bound carries the same diagnosis
  fields as `needs_decision`.
- `stopped` — every service has been stopped, and its own `stopped` event
  written, and the orchestrator is exiting. A service that cannot be reaped
  within 5 seconds of being killed may be missing its event.

Consumers must ignore event types, service statuses and fields they do not
know; new ones may be added.

### Windows

Windows has no SIGTERM, so the orchestrator stops services differently there.
The stop order and the 25 seconds are the same.

- **Stopping a service.** Each service starts in a console process group of its
  own. To ask one to stop, the orchestrator sends it `CTRL_BREAK_EVENT`, and
  kills it if it has not exited when the grace period is up. Go services and
  Caddy receive the event as `os.Interrupt`, Bun services as `SIGBREAK`, and
  barkloader through its ctrl-break handler. All of them treat it as a graceful
  shutdown. A run-once step is never sent it.
- **The orchestrator needs a console.** A console control event can only be
  sent through a console that the sender shares with the target. A parent that
  starts the orchestrator without a visible window should use
  `CREATE_NO_WINDOW`, which gives it a hidden console. It should not use
  `DETACHED_PROCESS`, which gives it none. Without a console, every stop
  request fails, and each service is killed straight away (with a warning in
  the log). db-proxy then gets no final flush.
- **Services never outlive the orchestrator.** The orchestrator puts itself in
  a job object that kills every process in it when the orchestrator exits, and
  the services inherit that job. Ending the orchestrator from Task Manager, or
  with `TerminateProcess`, therefore ends the services too, but with no graceful
  stop. For a graceful stop, a parent should use `--exit-on-stdin-eof` and close
  the pipe.
- **Stopping the orchestrator.** Ctrl+C or Ctrl+Break in its console stops it as
  SIGTERM does on Linux. Ctrl+C reaches only the orchestrator, which then stops
  the services in order. Closing the console window, logging off or shutting
  down also stops it. However, Windows ends the process about 5 seconds after
  those events, which is well short of the grace period. The job then kills
  whatever is still running.

On Linux and macOS, nothing of this applies: services are stopped with SIGTERM,
and there is no job. Services outlive an orchestrator killed with SIGKILL.
(`--exit-on-stdin-eof` covers the death of the orchestrator's parent, not of the
orchestrator itself.)

## Readiness and version

`GET /ready` (served by the api, reachable through the edge) answers `200`
only once the engine can be depended on, and `503` until then:

```json
{
  "ready": true,
  "version": "v0.1.0",
  "migrations": { "applied": "0042_workflow_run_history", "latest": "0042_workflow_run_history", "pending": 0 },
  "services": { "dbProxy": true, "barkloader": true }
}
```

- `services.dbProxy` — db-proxy answered its `CommonService.MigrationStatus` RPC.
- `migrations` — how much of the chain this release ships the database has
  applied; ready needs `pending: 0`. All three fields are `null` while db-proxy
  cannot be asked.
- `services.barkloader` — barkloader's last `service.heartbeat.reported` said ready, less than
  30 seconds ago (it reports ready once its bundled modules are installed).
- `version` — the release tag the package was built with (`version` in its
  `.woofx3.json`, or `WOOFX3_VERSION` where the engine runs), or `dev` for an
  unversioned build. `getEngineInfo` returns it too.

`GET /health` stays a liveness check: it answers `200` as soon as the api
process does, whatever its dependencies are doing. It is public, so its body
holds only descriptive facts that are safe for anyone to read:

```json
{
  "status": "ok",
  "name": "eng-0a1b2c3d",
  "region": "iad",
  "version": "v0.1.0",
  "startedAt": "2026-10-01T12:00:00.000Z",
  "uptimeSeconds": 3725,
  "live": false,
  "capabilities": {
    "schema": 1,
    "enabled": ["clients.pairing"]
  }
}
```

- `name` — `WOOFX3_ENGINE_NAME`, which the provisioner sets to the engine's
  `eng-<id8>` service name; `null` when unset, as on a local engine.
- `region` — `WOOFX3_ENGINE_REGION`, which the provisioner sets to the region
  it placed the engine in, in that host's own region code (e.g. `iad`);
  `null` when unset, as on a local engine.
- `version` — the same release `/ready` reports.
- `startedAt` — when the api process started. A deploy starts a new process,
  so this is the last deploy or the last restart, whichever came later.
- `uptimeSeconds` — whole seconds since then, from a monotonic clock.
- `live` — whether the streamer is live now, from the engine's own stream
  session; `null` until the engine has read its session after a start, which
  means unknown, not offline. Operators use it to leave a live engine alone
  when upgrading a fleet.
- `capabilities` — the feature ids this build supports, sorted: the same list
  `getEngineCapabilities` returns (see
  [capabilities.md](../services/api/capabilities.md)), readable without a
  registered client. `schema` is `ENGINE_CAPABILITIES_SCHEMA`. The example
  is a self-hosted engine: it includes the hosting ids for `WOOFX3_HOSTING`,
  as below.

`WOOFX3_HOSTING` declares how the engine is run: `managed`, `self` or `local`.
Both the api and connectors read it, so set it where both read their
configuration. `getEngineInfo()` reports it as `hosting`, and `local` adds the
`engine.localMode` capability. Unset, `getEngineInfo()` has no `hosting` field
and no hosting capability is listed; any other value stops the api and
connectors at startup.

For connectors it decides how local endpoints such as OBS are reached (see
[Companion gateway → Routes](../services/connectors/companion/gateway.md#routes)):

| Value | Who runs the engine | Local endpoints |
|---|---|---|
| `local` | the desktop app, on the streamer's own PC | always dialed directly; a relay configuration that routes an endpoint through the companion is ignored and logged once |
| `self` | its owner, on infrastructure they operate | through the companion's bridge when the dashboard routes the endpoint there, otherwise directly |
| `managed` | the woofx3 cloud | the same as `self` |
| unset | not declared | the same as `self` |

Development worktrees (`scripts/worktree.sh`) write `local`.

Module code can also reach its own declared endpoints through connectors (see
[Companion gateway → Module requests](../services/connectors/companion/gateway.md#module-requests)).
Because module code sends whatever frames it likes, a direct dial for it is
stricter than for the OBS adapter:

| Value | Module requests to their own endpoints |
|---|---|
| `local` | dialed directly, to an address on the streamer's network |
| `self` | through the companion's bridge when the dashboard routes the endpoint there; directly only when `WOOFX3_MODULE_LOCAL_DIRECT=true` |
| `managed`, unset | through the companion's bridge only |

`WOOFX3_MODULE_LOCAL_DIRECT` is `false` unless set to `true`; any other value
stops connectors at startup. Turn it on only for a self-hosted engine on the
streamer's own network: on a VPS it would let module code reach the
provider's network. It is the same posture as barkloader's
`WOOFX3_MODULE_HTTP_ALLOW_PRIVATE`, and the two are set separately.

Readiness is deliberately strict about the message bus. barkloader reports
ready once its bundled modules are installed, and it can only report anything
while it holds a bus connection, so an engine whose bus never comes up stays
`503` and a deploy gated on `/ready` fails. That is the intended answer: with
no bus nothing publishes or receives events, and an engine that serves HTTP
while delivering no alerts is worse than one that plainly failed to start.
Services wait a minute for the bus before giving up on it, so a boot race is
not what this reports.

None of this needs a registered client. A freshly provisioned engine reports
ready before anyone registers with it, which is what lets the dashboard
register at all.

## The Twitch link

An engine exists before its streamer connects Twitch. connectors runs its
Twitch adapter only while Twitch is linked (a `twitch_token` is stored) and
enabled (`integration.twitch.enabled`, which the api writes on link and
unlink), and stays up and healthy without it. With no account linked, the chat command
dispatcher inside connectors still runs, but no chat lines arrive and any
reply is reported as unavailable. Neither needs
`WOOFX3_TWITCH_CHANNEL_NAME`; without one, the channel is whoever links the
account. Twitch api requests answered while no account is linked report that
Twitch is not linked (`not_linked`), and while Twitch is linked but turned off
or not running, `integration_unavailable`.

Linking, relinking and unlinking in the UI write the token to engine settings
and publish `setting.integration.token.updated`. That starts, reloads or stops
the Twitch adapter, with no restart
(see [Connectors host](../services/connectors/index.md)).

## OBS

connectors holds the engine's OBS connection (its `obs` adapter). Set `WOOFX3_OBS_HOST`, `WOOFX3_OBS_PORT` and
`WOOFX3_OBS_RPC_TOKEN`, when an engine needs them at all, where connectors
reads its configuration; the OBS module's own settings take precedence over
them. connectors connects to OBS only while a module that controls OBS is
installed and active, or while `WOOFX3_OBS_HOST` is set; an engine with
neither never dials OBS. With connectors stopped, OBS control fails: `ctx.obs` reports that nothing answered, and the OBS
module's page shows the status as unanswered. Overlays still recover after a
sceneManager restart when connectors starts later, because sceneManager keeps
asking for the refresh until connectors accepts it (see
[Local endpoints → Overlay recovery](../services/connectors/companion/local-endpoints.md#overlay-recovery)).

connectors also holds the companion relay configuration and the bridge
credential, which the api asks the dashboard for on its behalf. While
connectors is stopped, the dashboard's `setRelayConfig` fails and the
dashboard retries it; the api waits `WOOFX3_COMPANION_REQUEST_TIMEOUT_MS`
(default `5000`) for connectors to store it. See
[Local endpoints → The relay configuration](../services/connectors/companion/local-endpoints.md#the-relay-configuration-relay-config).
