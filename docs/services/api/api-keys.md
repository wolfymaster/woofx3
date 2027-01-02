# API keys

An API key gives a program (a command line tool, a stream deck, a script) its own access to an engine, limited to what it needs. It is a client of the engine like any other, of kind `api_key`, with a list of scopes. It is not bound to a web origin and has no callback URL or events target.

An engine that has API keys advertises the `clients.apiKeys` capability. The types and helpers are in `@woofx3/api/api-keys` (`shared/clients/typescript/api/api-keys.ts`).

## The key

A key is one string:

```
wx3_<client id, 32 hex digits>_<client secret, 64 hex digits>
```

It only packs a client id and secret together. The gateway's `authenticate(clientId, clientSecret)` takes them apart, with the client id in the hyphenated form the engine issued it in: any other spelling of the id is refused as wrong credentials. `parseApiKey` does this, and `formatApiKey` is its inverse.

```ts
import { parseApiKey } from "@woofx3/api/api-keys";

const parsed = parseApiKey(process.env.WOOFX3_API_KEY ?? "");
if (!parsed.ok) {
  throw new Error(parsed.error);
}
const api = gateway.authenticate(parsed.value.clientId, parsed.value.clientSecret);
```

The engine keeps only a SHA-256 hash of the secret, so the key is shown once, in the answer to `createApiKey`. A lost key cannot be recovered: create another and revoke the old one. That is also how a key is rotated.

## Managing keys

| Method | What it does |
| --- | --- |
| `createApiKey({ name, scopes })` | Creates a key and answers with it, once, as `apiKey`. Needs a name of 1 to 100 characters and at least one scope. |
| `listApiKeys()` | Every key's client id, name, scopes, creation time and last use, oldest first. Never a secret. |
| `revokeApiKey(clientId)` | Deletes the key. Its open connections are closed with code 4401, its calls are refused and its subscriptions end. Answers `{ revoked: false }` when it was already gone, and refuses a client that is not an API key. |

A program can also ask for a key itself: it shows a short code, and a person who is already signed in approves it. See [Device login](./pairing.md#device-login).

All three methods need `clients:admin`. A key can only create keys, or approve device logins, with scopes it has itself. A key's scopes never change once it is created.

`lastUsedAt` is when the engine last checked the key against its database, which it does at most once per authentication cache period (`WOOFX3_AUTH_CACHE_TTL_MS`, a minute by default). A key used in between shows the earlier time.

A key counts as a client when the engine decides whether anyone has registered yet (see [Client registration](../../operations/deployment.md#client-registration)), so registration stays closed while any key exists.

## Scopes

Every engine method but `ping` needs exactly one scope. `METHOD_SCOPES` in `api/src/method-scopes.ts` names it, and a method without an entry does not compile. A client that is not an API key, whether it registered or a browser paired it, has no scopes and may call everything.

| Scope | What it allows |
| --- | --- |
| `engine:read` | Read what the engine is: version, capabilities, statistics, which accounts are linked. |
| `engine:admin` | Change how the engine runs: storage, platform links, relay, analytics, config import and export. |
| `clients:admin` | Create and revoke API keys, delete clients, approve browser pairings and device logins. |
| `logs:read` | Read and export the engine's logs. |
| `modules:read` | Read installed modules, their settings and resources, and the marketplace catalog. |
| `modules:write` | Install, configure and uninstall modules, and change their resources. |
| `automation:read` | Read workflows, their runs, commands, groups, triggers and actions. |
| `automation:write` | Change workflows, commands and groups. |
| `scenes:read` | Read scenes, alert compositions and widgets. |
| `scenes:write` | Change scenes and alert compositions, and read and manage overlay tokens. |
| `files:read` | Read uploaded files and folders. |
| `files:write` | Upload, change and delete files and folders. |
| `data:read` | Read database records, dashboard settings and viewers. |
| `data:write` | Change database records, dashboard settings and viewers. |
| `stream:read` | Read the stream, its sessions, events, alerts and chatters, and subscribe to [events](#events). |
| `stream:control` | Act on the live stream: run workflows and actions, control alerts, send chat, change the title. |
| `chat:moderate` | Moderate chat: bans, blocked terms, chat settings, pins and the moderation config. |

A `write`, `control` or `admin` scope does not include the matching `read` scope: a key that needs both is given both.

A call outside a key's scopes is refused before it runs, with an error whose message is `ScopeRefused: <call> requires the scope <scope>`. `isScopeRefused` recognises it. The credentials are fine and retrying cannot succeed.

Some scopes reach further than their name suggests:

- `clients:admin` can approve a [browser pairing](./pairing.md), and a paired browser has full access. It can also delete the dashboard's own client. Treat a key with it as a key to the whole engine.
- `modules:write` installs code that runs on the engine.
- `stream:control` runs workflows, commands and module actions, which do whatever they were written to do, moderation included. `sendToPlatforms` is checked per action: pinning, deleting, warning, timing out and banning also need `chat:moderate`.
- `stream:read` reads alerts, and an alert carries the event that caused it, whatever its type. Likewise `automation:read` reads workflow runs, which carry the event that started them.
- `logs:read` mints [log access tokens](./engine-logs.md). One issued before the key was revoked works until it expires, a minute after it was issued.

## Events

`subscribeEngineEvents` and `subscribeStreamEvents` both need `stream:read`. What a key is then pushed depends on its other scopes: the engine checks each event against them as it delivers it. A client that is not an API key is pushed everything.

`ENGINE_EVENT_SCOPES` in `api/src/event-scopes.ts` gives each engine event the scope of the methods that read the same thing, and an event type without an entry does not compile:

| Events | Scope |
| --- | --- |
| `alert.*`, `stream.*`, `session.*` | `stream:read` |
| `workflow.*`, `workflow_group.*`, `command.*`, `group.*`, and a module's triggers, actions and functions (`module.trigger.*`, `module.action.*`, `module.function.*`) | `automation:read` |
| `engine.response.received` | `automation:write` |
| `module.installed`, `module.install_failed`, `module.deleted`, `module.delete_failed`, `module.asset.*`, `module.resource.instance.*`, `module.storage.changed` | `modules:read` |
| `scene.*`, `module.widget.*` | `scenes:read` |
| `overlay.token.*` | `scenes:write` |
| `database.record.changed`, `ui.setting.changed` | `data:read` |
| `twitch.link.changed`, `engine.capabilities.reported` | `engine:read` |
| `client.pairing.started` | `clients:admin` |

Stream events (`subscribeStreamEvents`, and the ones `stream.event.pushed` wraps) are the types in the event rules, `shared/common/contracts/event-rules.json`. Follows, subscriptions, cheers, raids, ad breaks and the rest need `stream:read`; `moderation.action.taken` needs `chat:moderate`.

**An event the engine cannot place is never pushed to a key, whatever its scopes.** Stream event names are open-ended: a module names its own (`giveaways.started`), and a trigger can offer one of the engine's internal subjects (`db.workflow.updated`). Nothing says what those carry, so only a client with full access receives them.

A subscription that names no types is pushed whatever the key may read, and the rest is left out silently. One that names a type outside the key's scopes is refused with `ScopeRefused: subscribeEngineEvents <type> requires the scope <scope>` and nothing is subscribed. A stream event type no scope covers is ignored, as one no installed module offers is.

The event log follows the same rule. `listEvents` returns to a key only the stream events it would be pushed, and refuses a named type outside its scopes with `ScopeRefused: listEvents <type> requires the scope <scope>`.

`subscribeTriggerChanges` needs `automation:read` alone, as `getTriggers` does. The engine sends its requests (`twitch.token.requested` and the others) only to a client that may answer them, which for a key means `engine:admin`.

Client secrets, callback tokens and overlay tokens are never in an event.

## When a key is refused

`authenticate` refuses a key with `AuthenticationRefused`, as it does wrong credentials, when its stored scopes are missing or include one the engine does not know. The engine's log says which. This happens after an engine is rolled back to a release without a scope the key was given: the whole key is refused, not run with part of its scopes.

A release from before API keys runs on a database that holds them. It refuses every key, because it does not know their kind, and leaves the rows alone, so the keys work again after the next upgrade. Its other clients are unaffected.
