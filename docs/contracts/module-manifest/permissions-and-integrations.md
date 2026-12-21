# Module manifest: permissions, OAuth and local endpoints

The manifest entries for privileged host functions, OAuth providers and the local-network endpoints a module reaches.

### Permissions (`permissions[]`)

Most of what a module function can reach needs no declaration. A few host
functions act on the channel or its chatters, and a module calls those only
if its manifest asks for them by permission id:

```json
"permissions": ["twitch.moderation", "twitch.channel"]
```

| Permission | Opens |
|---|---|
| `twitch.moderation` | `ctx.twitch.timeout`: time a chatter out |
| `twitch.channel` | `ctx.twitch.updateStream`: change the stream title, category or tags |
| `net:<host>` | `ctx.http` to `https://<host>` on port 443, e.g. `net:api.spotify.com` |

The ids are fixed by the engine (`barkloader/lib_sandbox/src/permissions.rs`),
except `net:`, which names a host: an exact lowercase DNS name with no IP
address, port or wildcard. Declaring a host does not declare its subdomains,
so a module that calls `api.spotify.com` and `accounts.spotify.com` lists both.

An unknown id or one listed twice fails the install. At runtime barkloader
reads the permissions from the installed manifest, and a call to a function
whose permission the invoking module did not declare throws before anything is
sent, with `code` `permission_denied`. Permissions are declared by the module
and enforced by the engine, and shown on the module install page (woofx3-ui
feat/module-permissions-review).

#### Declaring the hosts a module uses

`hosts` lists the hosts the module expects to use: exact lowercase DNS names,
with no scheme, port, path or wildcard, each listed once.

```json
"hosts": ["i.scdn.co"]
```

A host here is granted to `ctx.http` like the matching `net:<host>` permission
and shown for approval with the permissions. It also opens the host to the
module's widget frames, which are otherwise limited to the engine's own
origins: a frame may load images, media and fonts from it (album art from
`i.scdn.co`). Scripts, styles and connections (`connect-src`) stay closed.

#### Where `ctx.http` may connect

Module code reaches only the destinations its module was granted
(`barkloader/lib_sandbox/src/net.rs`):

- a `net:<host>` permission or a `hosts` entry, over `https` on port 443;
- the origin (scheme, host and port) of a URL the streamer entered in a
  [`url` setting](./resources-and-settings.md#module-level-settings-settings). Module code cannot write a
  `url` setting (`ctx.module.setSetting` refuses it), and a manifest cannot
  give one a default.

Every redirect is checked like the first request. By default a request to
anything else throws with `code` `permission_denied` before it is sent (see
the settings below).

Two engine settings shape this, and are read once at startup; any value other
than the ones listed stops barkloader from starting:

| Setting | Values | Effect |
|---|---|---|
| `WOOFX3_MODULE_HTTP` | `enforce` (default), `log` | What happens to a destination the module was not granted. `log` writes a warning and sends the request anyway: a migration opt-in for finding modules written before host permissions, logged as a warning at startup |
| `WOOFX3_MODULE_HTTP_ALLOW_PRIVATE` | `false` (default), `true` | Whether module code may reach loopback, private, link-local (cloud metadata), multicast and other non-routable addresses, as an IP literal or as any address a host name resolves to. Only for a self-hosted engine whose modules talk to its own network. When `false` these addresses are refused in both modes |

Requests that carry credentials ([`ctx.oauth.request`](#oauth-integrations-oauth)
and its token refreshes) always enforce the grant rule, even under
`WOOFX3_MODULE_HTTP=log`, and are never followed across a redirect to another
origin. On any other request, a redirect to another origin (scheme, host or
port) drops the `Authorization`, `Proxy-Authorization` and `Cookie` headers
before the next hop, as browsers do.

#### Time and size limits on `ctx.http`

A request is abandoned, with a `deadline_exceeded` error, when the invocation
that made it runs out of time or after 25 seconds, whichever comes first;
opening the connection has its own 5 second limit. The 25 seconds cover
redirects and reading the response. A response body over 4 MiB fails with
`response_too_large`, checked against `Content-Length` first and then as the
body arrives, so a module cannot download more than that in one request. More
than 5 redirects fails with `too_many_redirects`. `ctx.oauth.request` and its
token refreshes follow the same limits. An operator can change them at
startup; any value that is not a whole number above zero, or a time above
30 seconds (the longest an invocation may take), stops barkloader from starting:

| Setting | Default | Effect |
|---|---|---|
| `WOOFX3_MODULE_HTTP_CONNECT_TIMEOUT_MS` | `5000` | Time allowed to open the connection |
| `WOOFX3_MODULE_HTTP_REQUEST_TIMEOUT_MS` | `25000` | Ceiling on one request, redirects and body included |
| `WOOFX3_MODULE_HTTP_MAX_RESPONSE_BYTES` | `4194304` | Largest response body |
| `WOOFX3_MODULE_HTTP_MAX_REDIRECTS` | `5` | Redirects followed |

### OAuth integrations (`oauth[]`)

A module that calls an OAuth API (Spotify, say) declares the provider, and the
engine holds the credentials: module code never sees the client secret or the
streamer's tokens.

```json
"settings": [
  { "id": "clientId", "label": "Spotify client ID", "type": "text" },
  { "id": "clientSecret", "label": "Spotify client secret", "type": "secret" },
  { "id": "connect", "label": "Connect Spotify", "type": "button",
    "action": { "kind": "integration", "integration": "spotify" } }
],
"oauth": [{
  "id": "spotify",
  "authorizeUrl": "https://accounts.spotify.com/authorize",
  "tokenUrl": "https://accounts.spotify.com/api/token",
  "scopes": ["user-read-playback-state", "user-modify-playback-state"],
  "clientIdSetting": "clientId",
  "clientSecretSetting": "clientSecret",
  "hosts": ["api.spotify.com"]
}]
```

| Field | Notes |
|---|---|
| `id` | 1-40 lowercase letters, digits, `_` or `-`; named by `ctx.oauth.request` and by the connect button's `integration` |
| `authorizeUrl`, `tokenUrl` | `https` |
| `scopes` | Asked for when the streamer connects |
| `clientIdSetting` | A `text` setting holding the OAuth client id. The dashboard may supply its own app's id instead, for a provider woofx3 has an app with, together with the `tokenUrl` it checked that app against; the engine refuses the exchange when the installed integration's `tokenUrl` differs, so a module updated mid-connect cannot receive a code issued to that app |
| `clientSecretSetting` | Optional: a `secret` setting holding the client secret. Without it the client is public; the flow always uses PKCE |
| `hosts` | The hosts the token may go to, as for `net:` permissions: `https` on port 443 |

The streamer connects from the module's settings: the dashboard sends them to
`authorizeUrl` and receives the callback, and the engine exchanges the code
(`completeModuleOAuth`), with the client secret when there is one. The tokens
are kept in the module's settings under the reserved key `oauth.<id>`, sealed
at rest like a `secret` setting; `ctx.module.settings` leaves them out,
`ctx.module.setSetting` refuses them, and no manifest setting may take an id
starting with `oauth.`. Module code then calls the provider with
`ctx.oauth.request({ integration, url, method?, headers?, query?, body? })`:
the engine attaches the access token, refreshes it when it is about to expire
or the provider answers 401, and sends it only to `hosts`, through the same
checks as `ctx.http` ([Where `ctx.http` may connect](#where-ctx-http-may-connect)),
which these requests always enforce whatever `WOOFX3_MODULE_HTTP` says. A
redirect to another origin is refused rather than followed.
It throws while the integration is not connected. A token is used only with the `tokenUrl` and `hosts` it was issued under: once an update moves the `tokenUrl` or adds a host, `ctx.oauth.request` throws without sending anything until the streamer connects again, so an update cannot redirect the refresh token or the access token. Dropping a host needs no reconnect.

A workflow step or command action that names another module's action runs that
module's function, with that module's permissions. So an uploaded module whose
bundled workflows or commands name another module's action must itself declare
every permission that module declares; otherwise the install fails, naming the
reference and the missing permissions. The other module must be installed with
a readable manifest. Bundled system modules are exempt, and references to the
module's own actions need nothing beyond its own `permissions`.

The built-in `woofx3:action:function` action invokes whichever function its
`parameters.function` names, and that function runs with its own module's
permissions and OAuth tokens. An uploaded module may therefore use it only to
invoke a function it declares itself, named by its full canonical id
(`my_module:function:greet`). The install fails when a workflow step or command
action uses it with another module's function, with a `${...}` template (the
target would only be known at run time), or with no literal canonical function
id at all (including one with surrounding spaces). The same rule covers the
module's own `type: "function"` actions: each must point at one of the module's
own functions, so an action like
`{ "id": "x", "type": "function", "function": "other_module:function:timeout" }`
fails the install. Bundled system modules are exempt.

```json
{
  "id": "greet",
  "action": "woofx3:action:function",
  "parameters": { "function": "my_module:function:greet", "name": "${trigger.data.user}" }
}
```

### Local endpoints (`local[]`)

A module that controls something on the streamer's own network (OBS, a key
light, VTube Studio) declares it as a local endpoint. The module states facts
only: what it reaches, which of its settings hold the address, and how the
device can be found. How the engine reaches it, straight to the address or
through the woofx3 companion on the streamer's PC, is the platform's decision
(see [Local endpoints](../../services/connectors/companion/local-endpoints.md)).

```json
"settings": [
  { "id": "host", "label": "Host", "type": "text", "defaultValue": "127.0.0.1" },
  { "id": "port", "label": "Port", "type": "number", "defaultValue": "4455" },
  { "id": "password", "label": "Password", "type": "secret" }
],
"local": [{
  "id": "obs",
  "name": "OBS WebSocket",
  "protocol": "websocket",
  "hostSetting": "host",
  "portSetting": "port",
  "passwordSetting": "password",
  "discover": { "known": "obs-websocket" }
}]
```

| Field | Notes |
|---|---|
| `id` | 1-40 lowercase letters, digits, `_` or `-`; unique within the module |
| `name` | 1-80 characters. Shown in the companion and on the module install page |
| `protocol` | `websocket` or `http`. Any other value fails the install, because the platform could not carry it |
| `hostSetting` | A `text` setting holding the host. Its `defaultValue`, if any, must be empty, `localhost` or a loopback address (`127.0.0.0/8`, `::1`): the module path dials whatever the setting holds, so a default must not aim it at another device on the network |
| `portSetting` | A `number` setting holding the port |
| `passwordSetting` | Optional: a `secret` setting holding the endpoint's own password |
| `discover` | Optional, with exactly one of `mdns` or `known`. `mdns` is a DNS-SD service type such as `_elg._tcp`, browsed by the companion. `known` names a discoverer built into the companion (`obs-websocket` reads OBS's own WebSocket config file); it is checked for shape only, because which discoverers exist depends on the companion's version, not the engine's |

The install fails when a named setting is missing or of another type, or when
two endpoint fields name the same setting: the companion fills these settings
in, and two endpoints sharing one would overwrite each other's values. Unknown
fields in an entry also fail the install. The block is stored with the manifest
in `modules.manifest`, where the dashboard and sceneManager read it.

Module code cannot write an endpoint's host, port or password setting:
`ctx.module.setSetting` and `compareAndSetSetting` refuse them, because those
values decide where the engine connects. Only the streamer, in the dashboard,
or the companion that found the device sets them. The check is made when the
write is attempted, against the installed version's endpoints, so code of an
older version that is still running when an upgrade lands is refused too.

An upgrade that makes a setting an endpoint's host or port setting for the
first time (a new endpoint, or an endpoint whose `hostSetting` or
`portSetting` now names a different setting) puts that setting back to its
manifest default once every other install step has succeeded, and again once
the engine has loaded the new version, which closes the moment in between when
the old version's code could still write it. Each reset is logged. A fresh
install does the same for every endpoint. Until
then the setting was an ordinary one that module code could write, so a value
already stored there cannot be trusted as an address. A setting that keeps its
role across the upgrade keeps its value. The cost: a value the streamer typed
into the setting before it became an endpoint setting is cleared once, and
has to be set again.

#### Talking to a local endpoint (`ctx.local`)

Module code talks to its own websocket endpoints with `ctx.local`. It names
the endpoint by its `local[]` id and passes a message; the engine's companion
gateway (in the connectors host) checks the module may reach it, chooses the
address from the endpoint's settings or goes through the woofx3 companion,
keeps the connection open between calls and writes the message. Module code
never supplies an address, never names a module and never holds a socket.
The streamer approved the endpoint when they installed the module, so there
is no permission to declare.

| Call | Returns | Notes |
|---|---|---|
| `ctx.local.send({ endpoint, message, timeoutMs? })` | `{ ok: true, sessionEpoch }` | Writes one text frame and does not wait for an answer. |
| `ctx.local.request({ endpoint, message, match: { field, value }, timeoutMs? })` | `{ reply, sessionEpoch }` | Writes one text frame and waits for the first JSON object the device sends back whose top-level `field` holds `value` exactly (the string `"1"` is not the number 1). `reply` is that object. |

- `endpoint` is one of the module's own `local[]` ids. Only websocket
  endpoints are reachable.
- `message` is a string, sent as it is, or an object or list, sent as JSON.
  At most 65,536 bytes.
- `match.field` is letters, digits and `_`, at most 40 characters;
  `match.value` a non-empty string of at most 200 characters, or a whole
  number. Device protocols carry a request id in each message for this, such
  as VTube Studio's `requestID`. A second call waiting for the same match on
  the same endpoint at the same time is refused with `busy`.
- `timeoutMs` is how long the call may wait, at least 100. It defaults to, and
  is capped at, 4,500, and never runs past the end of the function's run
  (less 200 ms, so the answer gets back in time). With less than 100 ms left
  the call throws `timeout` without asking.
- A function may make at most 20 `ctx.local` calls per run.

`sessionEpoch` names the connection the gateway used. It changes whenever the
gateway opens a new one: after the connection was idle for 2 minutes, when
the device closed it, or when the endpoint's address or the relay
configuration changed. A device that wants one sign-in per connection
(VTube Studio, Streamlabs Desktop, Streamer.bot) needs the module to sign in
again when it changes; keep the last epoch in `ctx.storage` and compare.

```js
function run(ctx) {
  const answer = ctx.local.request({
    endpoint: "vts",
    message: { apiName: "VTubeStudioPublicAPI", apiVersion: "1.0", requestID: "state", messageType: "APIStateRequest" },
    match: { field: "requestID", value: "state" },
  });
  return ctx.success("VTube Studio answered", { active: answer.reply.data.active });
}
```

`local` is a Lua keyword, so Lua code writes `ctx["local"]`:

```lua
function run(ctx)
  local answer = ctx["local"].request({
    endpoint = "vts",
    message = { apiName = "VTubeStudioPublicAPI", apiVersion = "1.0", requestID = "state", messageType = "APIStateRequest" },
    match = { field = "requestID", value = "state" },
  })
  return ctx.success("VTube Studio answered", { active = answer.reply.data.active })
end
```

A refused call throws (Lua raises) an error whose `code` says why:

| `code` | Meaning |
|---|---|
| `not_declared` | The module declares no local endpoint with that id. |
| `protocol_unsupported` | The endpoint is an `http` one. |
| `adapter_owned` | The engine manages the endpoint itself; OBS's (`woofx3_obs/obs`) belongs to the connectors host's obs adapter, and module code reaches OBS through `ctx.obs` (see [OBS](../../services/connectors/obs/index.md)). |
| `not_routed` | The engine has no way to reach the endpoint: an empty host or port setting, or a cloud engine whose streamer has not turned the companion on for it. |
| `address_refused` | The address in the endpoint's settings is not on the streamer's own network. |
| `store_unreadable` | The engine could not read the module's settings. |
| `unavailable` | The device could not be reached in time, the connection closed while waiting, or no connectors host is running. |
| `timeout` | No answer before the time ran out, or too little of the run was left to ask. After a `send` times out, the message may still have been sent. |
| `busy` | Too many requests are waiting, or the same match is already pending. |
| `call_limit` | The run already made 20 `ctx.local` calls. |
| `invalid_arguments` | The call was refused before anything was sent; the message names the argument. |
| `invalid` | The gateway refused the request. |
| `request_failed` | The request could not be sent, or the answer could not be read. |

How the gateway picks the address, and which addresses it refuses, is
described in [Companion gateway → Module requests](../../services/connectors/companion/gateway.md#module-requests).
