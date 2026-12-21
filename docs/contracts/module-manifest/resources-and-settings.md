# Module manifest: resources and settings

The manifest entries for the resource kinds a module declares and the module-level settings the streamer configures.

### Resource entry (`resources[]`)

A `resources[]` entry declares that this module is the **controller** for runtime instances of some named *kind* — the [Kubernetes CRD](https://kubernetes.io/docs/concepts/extend-kubernetes/api-extension/custom-resources/) analog. The engine learns identity (the kind name + which module owns it) but never learns what the kind *means* — all semantics (value storage, mutation operations, validation) live in the owning module's functions and actions.

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `kind` | string | yes | Open-ended kind identifier (e.g. `counter`, `timer`, `poll`). Must match `[A-Za-z0-9._-]+`. Forms the middle segment of instance canonical ids (`{moduleId}:{kind}:{instanceId}`). Unique within the manifest. |
| `name` | string | yes | Display name (singular). Shown in pickers and management UIs. |
| `description` | string | no | Short description. |
| `icon` | string | no | Optional asset canonical id for picker affordances. |
| `schema` | array | no | `ConfigField[]` — the fields a user fills in to create an instance of this kind; see [Field declarations](./trigger-fields.md#field-declarations). The engine never renders the form and never validates an instance's value against it. |
| `display.summary` | string | no | Where in an instance's value to look for the reading the dashboard shows beside its name: object keys and list indexes joined by `.` (`items`, `spin.item`, `entries.0`), each of `[A-Za-z0-9_-]`. A list reads as how many entries it holds, a number or text as itself. Left out, the whole value is read the same way, which suits a kind whose value is a number, text or a list; set it when the value is an object. |


Declaring a kind is necessary but not sufficient — the module must also expose **actions or commands** that actually create / mutate / delete instances. By convention these:

- A `createX` action whose function calls `ctx.resources.create(kind, instanceId, displayName)`.
- A `deleteX` action with a `target: resource_ref(resourceKind=...)` parameter that calls `ctx.resources.delete(target)`.
- One or more mutation actions (e.g. `increment`, `decrement`) whose `target` is a `resource_ref(resourceKind=...)`.

See `modules/utility/counter/manifest.json` in the **woofx3-modules** repository for the canonical example.

A dashboard reads every declared kind with the engine's `listResourceKinds()` (capability
`modules.resourceKinds`): one entry per `resources[]` entry of every installed module,
ordered by module and then as the manifest lists them, each
`{ moduleName, kind, name, description, icon?, schema, summaryPath? }`. `moduleName` is
the declaring manifest's `id`, and `summaryPath` is its `display.summary`.

#### Naming a kind

Kind names are an open namespace: two modules may each declare a `wheel`. A kind
is therefore identified by its module and its name, `{module}:{kind}`, the two
leading segments of every instance's canonical id. A `resourceKind` may be
written either way:

- `wheel` means this module's own `wheel` when it declares one, and otherwise
  the one installed module that declares it.
- `spinner:wheel` means the `wheel` that module `spinner` declares.

Install resolves every `resourceKind` to `{module}:{kind}` before validating,
registering or storing the manifest, so the stored manifest, registered schemas
and the dashboard only ever see the qualified form, and a module installed
later that declares the same name cannot change what an earlier install meant.
Install fails when a bare kind is declared by no installed module or by several
(write `module:kind` to say which), or when a qualified kind names a module that
is not installed or does not declare it.

### Module-level settings (`settings[]`)

A `settings[]` entry declares an engine-typed, module-scoped configuration value —
the mechanism a module uses for things like API credentials that its sandboxed
functions need at runtime (a Spotify client secret, a webhook URL, a poll interval).
It uses the same [field declaration](./trigger-fields.md#field-declarations) shape as everything else —
the difference from a widget's `settingsSchema` is **where the value is stored**, not
how the field is described. A widget's values are per-placement and live UI-side,
surfaced to browser-side widget code as `widgetHost.settings`; a module's values are a
flat, per-module namespace persisted in `module_settings` and surfaced to **sandboxed
function code** as `ctx.module.settings`.

Only the properties below are meaningful here — a module setting renders in a simple
settings pane, not the workflow builder, so `eventPath`, `operator` and the picker
types have nothing to bind to.

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `id` | string | yes | Manifest-local setting key, e.g. `clientId`. Combined with the module id to key the `module_settings` row (`module_id` + `key`, unique). This is the key a function reads via `ctx.module.settings.<id>`. |
| `label` | string | yes | Display label for the settings UI. |
| `description` | string | no | Defaults to `""`. |
| `type` | string | yes | A [field type](./trigger-fields.md#field-types) — in practice `text`, `number`, `toggle`, `list` or `button` — or `secret` for a credential, or `url` for a URL the streamer enters, whose origin `ctx.http` may then reach (see [Where `ctx.http` may connect](./permissions-and-integrations.md#where-ctx-http-may-connect)). `secret` and `url` are valid only here, never on a trigger, action or widget field, and neither may declare `defaultValue`. Validated at install. |
| `required` | boolean | no | Defaults to `false`. Descriptive only today — **not enforced** anywhere in the install or read path; a module function reading an unset required setting just sees the type's zero value. |
| `defaultValue` | string | no | Stored as a string regardless of `type`. If omitted, the effective default is `"0"` for `type: "number"`, `"false"` for `type: "toggle"`, `"[]"` for `type: "list"`, and `""` otherwise. On a `list` it must be a JSON array, as text. Rejected on `type: "secret"`: the manifest would ship the secret. |
| `itemFields` | array | no | Required for `type: "list"`, and only allowed there: the fields of one row, as on any other [`list` field](./trigger-fields.md#field-types). See [List settings](#list-settings). |
| `action` | object | no | Required for `type: "button"`. `{ kind: "internal", request: {...}, timeoutMs? }` or `{ kind: "integration", integration: "..." }`. Buttons store no value and are skipped by `RegisterModuleSettings`. |
| `resourceKind` | string | no | Required for `type: "resource_ref"`, and only allowed there: the kind of resource instance the setting links to (`timer`, or `woofx3:timer`; see [Naming a kind](#naming-a-kind)). Its value is that instance's canonical id. A `resource_ref` setting takes no `defaultValue`. See [Linking a resource](#linking-a-resource). |
| `create` | object | no | Only on a `resource_ref` setting: `{ instanceId, displayName, settings? }`, the instance install creates and links while the setting is empty. See [Linking a resource](#linking-a-resource). |

Example — credentials for a Spotify integration. The client id is plain configuration;
the client secret and refresh token are credentials, so they are `secret`:

```json
"settings": [
  {
    "id": "clientId",
    "label": "Spotify Client ID",
    "description": "Your Spotify application client ID from the Spotify Developer Dashboard.",
    "type": "text",
    "required": true
  },
  {
    "id": "clientSecret",
    "label": "Spotify Client Secret",
    "description": "Your Spotify application client secret.",
    "type": "secret",
    "required": true
  },
  {
    "id": "refreshToken",
    "label": "Spotify Refresh Token",
    "description": "OAuth refresh token for the streamer's Spotify account.",
    "type": "secret",
    "required": true
  }
]
```

#### Install-time registration

On install, barkloader registers every declared setting into the `module_settings`
table via the db-proxy `ModuleSettingService/RegisterModuleSettings` RPC, keyed by
the manifest-local module id (not the composite `{id}:{version}:{hash}` key used for
actions/widgets/background tasks). Re-installing or upgrading a module **never
overwrites** a value the user already configured — only a brand-new key gets its
manifest `default` (or type-based zero value) written. The one exception is a
setting whose declared `type` changed: its row takes the new type, and a value that
becomes `secret` is sealed in place, while a secret that stops being one is cleared
rather than decrypted into plain text.

#### Linking a resource

A module that works on a resource another module provides — a subathon board
adding time to a timer — links it with a `resource_ref` setting. The streamer
picks the instance in the module's settings, and the module's functions read its
canonical id from `ctx.module.settings` and drive it with
[`ctx.resources.run`](../../services/barkloader/resources.md#ctx-resources-surface).

```json
{
  "id": "timer",
  "label": "Subathon timer",
  "type": "resource_ref",
  "resourceKind": "timer",
  "create": { "instanceId": "hype_board_subathon", "displayName": "Hype Board subathon", "settings": { "duration": 3600 } }
}
```

With `create`, the module works without the streamer making an instance first.
After registering settings, install links every such setting that is still
empty: the instance is `{module}:{kind}:{instanceId}`, where `{module}`
is the module that declares the kind, resolved as [Naming a kind](#naming-a-kind)
describes. It is created with `displayName` and `settings` when it does
not exist and reused when it does, so a reinstall, or a second module asking for
the same instance, links rather than fails. A setting that already holds a value
is left alone, whether install linked it earlier or the streamer chose another
instance since.

Uninstalling the module leaves the instance in place: it belongs to the module
that provides the kind, and the streamer may have put it to other uses.

The module's widgets can show a linked instance. `widgetHost.linkedResources` maps
each linked `resource_ref` setting to its canonical id, and a widget subscribes to
`"state:" + canonicalId` for its value, or `"resource:" + canonicalId` for its value
with its settings, as it would to one of its own module's instances (see
[Widget storage](../../services/scene-manager/widget-storage.md#resource-readings)). The scene
manager serves either key from the owning module's storage only after checking, at
every read, that one of the widget module's `resource_ref` settings holds that id; any
other instance reads as nothing.
`linkedResources` is fixed when the frame loads, so choosing another instance in the
settings takes effect when the scene next loads.

#### List settings

A `list` setting holds rows the streamer adds and removes on the module's settings
page, in the same editor every other `list` field uses, and the module's functions
can change them too. Use one for data the streamer curates and the module also
writes, like the entries on a wheel:

```json
{
  "id": "items",
  "label": "Entries on the wheel",
  "type": "list",
  "itemFields": [{ "id": "label", "label": "Entry", "type": "text", "required": true }]
}
```

The value is stored as a JSON array of objects keyed by the `itemFields` ids, and
read that way everywhere:

- **Functions** read the rows as an array in `ctx.module.settings.<id>` (`[]` when
  empty). To change them, use `ctx.module.compareAndSetSetting(id, expected, value)`,
  which writes only while the setting still holds `expected` and answers
  `{ swapped, current }`. A run and the streamer, or two runs, changing the list at
  the same moment then can't lose one another's change: on `swapped: false`, apply the
  change again to `current` and retry. The comparison is by meaning (key order,
  `1` vs `1.0`), so the array a function read matches the stored list however it was
  saved. `ctx.module.settings` is read once per run, so retry from `current`, not
  from the settings.
- **Widgets** of the module subscribe to `"setting:" + id` to get the rows, sent
  again whenever the setting is saved. The scene manager serves only `list`
  settings this way; any other setting reads as `null`.

```js
function add(ctx, label) {
  var current = ctx.module.settings.items;
  for (var attempt = 0; attempt < 8; attempt++) {
    var next = current.concat([{ label: label }]);
    var outcome = ctx.module.compareAndSetSetting("items", current, next);
    if (outcome.swapped) {
      return next;
    }
    current = outcome.current;
  }
  throw new Error("the list kept changing; try again");
}
```

A resource kind's `schema` may declare a `list` field the same way, for rows that
belong to each instance rather than to the module: the entries of one list, say,
typed by the streamer when they create or edit it. Functions of the module that
declares the kind read them from `ctx.resources.get(id).settings.<field>` and change
them with `ctx.resources.compareAndSetSetting(id, field, expected, value)`, which works
like `ctx.module.compareAndSetSetting` for that one instance. Until the streamer saves
the field the instance does not hold it, so it reads as `undefined`; pass back what was
read, not a defaulted `[]`, as the first `expected`:

```js
function add(ctx, id, label) {
  var current = ctx.resources.get(id).settings.items;
  for (var attempt = 0; attempt < 8; attempt++) {
    var next = (current || []).concat([{ label: label }]);
    var outcome = ctx.resources.compareAndSetSetting(id, "items", current, next);
    if (outcome.swapped) {
      return next;
    }
    current = outcome.current;
  }
  throw new Error("the list kept changing; try again");
}
```

Only the module that declares the kind may write an instance's settings. Lua has
one empty table for `[]` and `{}`, so an empty table replacing a list is written as
an empty list.

#### Reading settings at runtime — `ctx.module`

Both the QuickJS and Lua sandbox runtimes expose the invoking function's module
identity and resolved settings as `ctx.module`:

```js
ctx.module = {
  id: string,        // manifest-local module id
  name: string,       // manifest display name
  version: string,    // semver string from the manifest
  settings: {          // one key per module_settings row for this module
    [key: string]: string | number | boolean | object[]
  },
  setSetting(key, value),                        // write a string, unconditionally
  compareAndSetSetting(key, expected, value)     // write only while it holds expected
}
```

Values are stored as `TEXT` in the database and coerced to a native `string` /
`number` / `boolean`, or a `list` setting's array of rows, at read time based on the
setting's declared `type`
(`HttpSettingsClient::coerce_value` in barkloader). Example, from
`modules/platform/spotify/functions/poll_current_track.js` (**woofx3-modules**):

```js
var clientId = ctx.module.settings.clientId;
var clientSecret = ctx.module.settings.clientSecret;
var refreshToken = ctx.module.settings.refreshToken;

if (!clientId || !clientSecret || !refreshToken) {
  return { error: "missing config" };
}
```

Module code cannot read the engine's environment: it holds the engine's own
credentials, and module code is end-user code. Per-install configuration belongs in
`ctx.module.settings`.

See [Sandbox runtime → `ctx.module`](../../services/barkloader/sandbox.md#ctx-module) for the full sandbox-side
contract, and [Module settings: the UI contract](../../services/api/module-settings.md)
for how a streamer's UI reads and writes these values after install.

> **Secrets.** A `type: "secret"` setting is sealed at rest by db-proxy, returned by the
> settings API only as `value: ""` plus `isSet`, and opened solely for this module's
> own functions, where it arrives in `ctx.module.settings` as a string. Every other
> type is plain `TEXT`, returned as-is. See
> [Module settings: the UI contract → Secret settings](../../services/api/module-settings.md#secret-settings).

> **`widget_settings` exists in the schema but is not wired up.** Migration 0020 also
> created a `widget_settings` table and a matching Go model/repository, intended as a
> future per-widget-instance counterpart to `settings[]`. As of this writing nothing
> in the install flow, the sandbox, or the API reads or writes it — it's inert
> scaffolding, not a working feature. Don't build against it yet.
