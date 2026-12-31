# Module manifest: triggers

Trigger entries and webhook triggers, and what a trigger emits and returns. The fields that describe a trigger's inputs are in [Trigger fields](./trigger-fields.md).

### Trigger entry (`triggers[]`)

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `id` | string | yes | Manifest-local trigger id. Combined with the module id and the `trigger` kind to form the canonical id (`{moduleId}:trigger:{id}`). Must match `[A-Za-z0-9._-]+`. |
| `name` | string | yes | Display name. Used only for presentation; never used as an identifier. |
| `description` | string | no | Human-readable summary. |
| `type` | string | yes | Trigger transport: `eventbus`, `webhook`, `command`, `schedule`. Determines how install wires the trigger up. See [Webhook triggers](#webhook-triggers) for `webhook`. |
| `event` | string | yes (for `eventbus`) | The NATS subject this trigger fires on (e.g. `subscription.started`). Stored on the trigger row as `event`. The trigger's `id` is the manifest-local identifier and is **not** the same as `event` — earlier versions conflated them. Must not start with `webhook.`, which is reserved. An uploaded module also may not use a subject the engine treats as a command, because a webhook handler can publish its module's eventbus trigger events verbatim: `db.`, `engine.`, `ui.alert.`, `platform.gateway.`, `workflow.run.start`, `workflow.run.replay`, `workflow.run.cancel`, `workflow.command.execute` and `workflow.action.execute` (prefix match). Nor may it claim an event the engine asserts: `command.`, `session.`, `setting.`, `database.`, `userpage.`, `viewer.`, `workflow.`, `barkloader.`, `service.heartbeat.reported`, `MESSAGEBUS_INIT`, or `module.` outside `module.<its id>.`. Platform events such as `bits.*`, `chat.message.posted` and `stream.started` stay open to the platform module that brings them. Such a trigger is a listen declaration: the module receives the event, but its functions and webhook handlers may not produce it. A handler that returns `bits.cheered`, or any other event the engine declares, has the whole result refused and nothing published; the module's own events (its other eventbus triggers and `module.<its id>.`) still publish. Engines built before this rule accept a forged engine event from a module, and marketplace review is the only defence on them. The full list is the namespaces of `shared/common/contracts/event-rules.json` (see [Engine integrity](../engine-integrity.md#reserved-subjects)). A new event of the module's own must be declared under `module.<its id>.` or its claimed `eventNamespace`; see [Declaring events](#declaring-events). Rejected on a `webhook` trigger. |
| `handler` | string | yes (for `webhook`) | Manifest-local id of the function that handles inbound HTTP requests for a `webhook` trigger. Rejected on every other type. |
| `taxonomy` | array of string | no | Open, multi-valued UI classification (e.g. `["platform.twitch.chat", "function.chat"]`). Sent to RegisterTrigger as `taxonomy`. See [Taxonomy](./trigger-fields.md#taxonomy). **Legacy:** superseded by `category`. |
| `category` | string | no | **Legacy.** UX / registry grouping (e.g. `platform.twitch`). Still accepted; folded into a single-element `taxonomy` at parse time when `taxonomy` is unset, otherwise falls back to `type`. New manifests should use `taxonomy` instead. |
| `schema` | array | no | `ConfigField[]` describing user-editable inputs the UI surfaces when wiring this trigger to a workflow; see [Field declarations](./trigger-fields.md#field-declarations). |
| `emits` | object | no | `DataShape` naming what `trigger.data` carries when this trigger fires; see [Emits and returns](#emits-and-returns). Forwarded to the DB as `emits`. |
| `sentence` | string | no | One-line English template the UI renders for a configured instance of this trigger, e.g. `"{reward} is redeemed"`; see [Trigger sentences](#trigger-sentences). Forwarded to the DB as `sentence`. |
| `platform` | string | no | The streaming platform the trigger's events come from, e.g. `"kick"`: 1 to 50 characters of `[a-z0-9_-]`. Only a module that brings a streaming platform's events sets it; most modules do not, and nothing requires it. Barkloader stamps it as the `platform` of every such event the module publishes, and the event log and live feed record the event under it. Viewers are identified by `(platform, id)`, so naming one makes the events about viewers of that platform. Absent publishes the event with no platform, which is normal: the event log and feeds record it under the module, and show the module's name where a platform would be shown. An uploaded module may not name `twitch`. Only on `eventbus` triggers. |
| `allowVariants` | boolean | no | When true, the UI lets a user create multiple bound instances of this trigger (each with its own `schema` values). Used for trigger classes like cheer / subscribe that fan out per tier or threshold. |
| `topic` | string or `false` | no | What this entry is, as a [topic id](../categories.md). `false` means it is never offered. A topic of another kind fails the install; one this engine does not know installs with a warning. Without one, the entry is only found under its module. |
| `inCategory` | boolean | no | When true, the entry is also listed outside its module, by what it is about. Installed modules only. Warns when its topic is only ever found under a module. |
| `icon` | string | no | Icon name shown beside the entry. |
| `label` | string | no | Short name for tight places, starting with the word that tells it apart. Defaults to `name`. |

On install, when `databaseProxyUrl` is set in `.woofx3.json`, each trigger is registered via Twirp `module.ModuleService/RegisterTrigger`. The trigger row's `event` column carries the NATS subject from the manifest's `event` field; `manifest_id` carries the manifest's `id`; `config_schema` is the JSON-encoded `schema`; `emits` is the JSON-encoded `emits` (`{}` when the manifest declares none); `sentence` is the manifest's `sentence` (`""` when it declares none). `taxonomy` is resolved in priority order: a non-empty `taxonomy` array as given, else a non-empty `category` wrapped in a single-element array, else the `type` field — see [Taxonomy](./trigger-fields.md#taxonomy).

##### Requiring an engine version

`minEngineVersion` ties a module version to the engine release it needs: a module that uses a manifest field or host behavior an older engine does not understand declares the first release that has it.

- The value must be one semver version. A range, a `v` prefix, surrounding whitespace or anything else that is not a version fails validation.
- An install is refused when `minEngineVersion` is above the running engine's release. The error names the module, the version it requires and the engine's version. An already installed module whose minimum is above the engine (after an engine rollback) is not loaded at boot and stays out of the sandbox registry until the engine is upgraded.
- Comparison follows semver precedence: a prerelease is below its release, so an engine at `0.88.0-rc.1` does not satisfy `0.88.0`, and build metadata is ignored.
- The engine's release is `WOOFX3_VERSION` (or `version` in `.woofx3.json`), the value `getEngineInfo().version` returns. A build without a semver release, such as `dev`, enforces no minimum.
- Engines that predate the field ignore it, so it does not stop such an engine installing the module. A client choosing which module version to offer should compare against `getEngineInfo().version` itself.

##### Declaring events

An `eventbus` trigger either listens to an event the engine or a platform declares (`bits.cheered`, `chat.message.posted`), or declares a new event of the module's own. Declaring is deny by default: a new event is refused at install and update unless its name is

- under `module.<module id>.`, or
- under the namespace the manifest claims with `eventNamespace`, as `<eventNamespace>.<name>`.

```json
{
  "id": "woofx3_kofi",
  "eventNamespace": "kofi",
  "triggers": [
    {
      "id": "donation",
      "type": "eventbus",
      "event": "kofi.donation.received",
      "taxonomy": ["platform.kofi", "alert.donation"],
      "emits": { "fields": [{ "path": "amount", "type": "number" }] }
    }
  ]
}
```

The claim is one lowercase `snake_case` word (`kofi`, `spam_battle`), not already used by the engine: no engine namespace, event type or the `alert` root (`chat`, `workflow`, `module`, `tip`, `alert`) can be claimed. It is unique among the modules installed on an engine: the first install holds it, and another module claiming it is refused with a message naming the namespace and the module that holds it. Uninstalling a module, or updating it without the claim, releases the claim. A refusal names the namespace and what to change; the same rules run for an update as for a first install, so an update can be refused for a declaration the installed version made.

An event a module declares must also describe itself:

- `emits` lists at least one typed field, so workflows and alerts know what the payload carries (a viewer marked with `identity` is checked as described under [Emits and returns](#emits-and-returns)).
- A `platform.<id>` entry in `taxonomy` names a platform the engine integrates or the module's own claim or id. It cannot name another module's platform.

Compatibility:

- Modules that were installed before this rule keep working. Their stored manifests are held only to the reserved namespaces (see `event` above), never to the claim rules, and nothing re-validates them until they are updated.
- Updating such a module to a version that still declares unclaimed events is refused. Add `eventNamespace` to the manifest before publishing the update.
- Engines older than this rule ignore `eventNamespace` and stay allow by default, so a manifest that carries the claim installs on both.
- The bundled system module is exempt from the claim rules, as it is from the reserved namespaces.

## Webhook triggers

A `type: "webhook"` trigger gives the module a public URL, minted by the control plane,
and names the function that handles requests to it:

```json
{ "id": "orders", "name": "Store webhook", "type": "webhook", "handler": "handle_order" }
```

- **Nothing binds to it.** `event`, `schema`, `emits`, `platform`, `sentence` and `allowVariants` are rejected on a
  webhook trigger, and no workflow or widget may reference it or any `webhook.*` event.
  Barkloader stores its `event` as the reserved `webhook.{moduleId}.{triggerId}`, which
  nothing publishes.
- **The handler runs in the request path.** `ctx.event.data` is the request,
  `{ method, headers, query, body, rawBody }`, and the function returns
  `{ status, headers?, body?, events? }`. See [Module SDK → Webhook handlers](../../libraries/module-sdk.md#webhook-handlers).
- **The handler verifies the request itself**, with [`ctx.crypto`](../../services/barkloader/sandbox.md#ctx-crypto) and
  a key from module code or a [`secret` setting](./resources-and-settings.md#module-level-settings-settings).
- **The engine acts on the result.** It checks the result, then publishes each returned
  event before the provider gets its response. An event's `type` must be the `event` of an
  `eventbus` trigger this module declares; that trigger is what workflows bind to. A handler
  never publishes anything itself ([Engine integrity](../engine-integrity.md)).
- **Limits:** 5 s per request; response body at most 64 KiB, with only `content-type` and
  `x-*` headers, and a `content-type` that is not a page (HTML, XHTML, SVG or XML): the
  dashboard serves the answer from its own origin; at most 16 events, each `data` at most
  64 KiB. A result that breaks any rule is a 500 and publishes nothing.

### Emits and returns

`schema` describes a **form** the user fills in. `emits` and `returns` describe **values that exist at runtime**. Different things, and the naming keeps them apart on purpose.

Neither is called a schema, because **nothing is ever validated against them**. They answer one question — *which paths can a workflow reference?* — for the variable picker. Calling them schemas would promise enforcement the engine does not perform.

The workflow builder offers suggestions for `${trigger.data.X}` and `${tasks.<id>.<key>}`. Without a declaration it falls back to deriving them from config fields, which leaves a real gap:

- Only a config field carrying an `eventPath` becomes a variable. A trigger that emits payload keys it does not also expose as config fields cannot advertise them at all — and a trigger with no config fields offers no variables whatsoever.
- An action's result had no declaration that was not form-shaped.

Both fields are **optional**. A module that declares neither behaves exactly as it does today.

#### `DataShape`

```jsonc
{
  "fields": [
    {
      "path": "user_name",            // dot path into the value: "bits", "channel.title"
      "type": "string",               // string | number | boolean | array | object | unknown
      "label": "Who cheered",         // optional, a short plain name; without one a picker lists the path under more details
      "description": "Who cheered.",  // optional, shown in the variable picker
      "example": "viewer42"           // optional
    }
  ]
}
```

A field may also carry identity annotations (see [Identity fields](#identity-fields)) and a closed set of `options` (see [Field options](#field-options)).

Deliberately a flat list of path strings rather than full JSON Schema: it matches `${trigger.data.X}` access exactly and renders straight into a picker. It carries no `required`, no nesting and no constraints — those would all be promises the engine does not keep.

**Validated at install.** A malformed declaration aborts the install before any database or filesystem side effect, so a bad shape can never land and render wrong variables forever. Structure is enforced when the manifest is parsed (`fields` must be a list; every entry needs `path` and `type`; a key the shape or a field does not define is rejected, so a misspelling cannot be dropped silently), and these rules are checked after, each reporting the offending resource by id:

| Rule | Why |
|---|---|
| `path` must be non-empty | An unnamed variable cannot be referenced. |
| `type` must be one of the six tokens | The accepted set is quoted back, so `"integer"` tells you it should have been `"number"`. |
| `label`, when present, must be non-empty | A blank name shows as nothing; leave the key out instead. |
| paths must be unique within one shape | A path is a variable's identity. Two entries under one are either redundant or contradictory, and nothing can tell which — deduplicating would mean silently picking one. |

#### A trigger declares what it `emits`

```json
{
  "id": "channel_cheer",
  "name": "Cheer",
  "type": "eventbus",
  "event": "bits.cheered",
  "emits": {
    "fields": [
      { "path": "bits", "type": "number", "description": "Bits cheered.", "example": 1000 },
      { "path": "isAnonymous", "type": "boolean" },
      { "path": "userName", "type": "string", "description": "Display name of the cheerer." },
      { "path": "message", "type": "string" }
    ]
  }
}
```

Not to be confused with the `examplePayload` property on an individual **config field**: that is an illustration rendered in that field's info popover, scoped to explaining one input, and nothing reads its keys. `emits` is the machine-readable declaration for the whole payload, and is what feeds variable autocomplete. Declaring both is reasonable — one is for a human reading the form, the other for the variable picker.

#### Identity fields

A field in `emits` can say **who** the event is about. Per-viewer facts take their subject from such a field, so a trigger that never marks one cannot feed a viewer fact.

```json
{
  "id": "channel_cheer",
  "name": "Cheer",
  "type": "eventbus",
  "event": "bits.cheered",
  "emits": {
    "fields": [
      {
        "path": "userId",
        "type": "string",
        "identity": "viewer",
        "anonymousWhen": "isAnonymous",
        "displayName": "userName"
      },
      { "path": "isAnonymous", "type": "boolean" },
      { "path": "userName", "type": "string" }
    ]
  }
}
```

| Key | Meaning |
|---|---|
| `identity` | What the field identifies. `"viewer"` is the only accepted token. |
| `anonymousWhen` | Optional. Path of a `boolean` field in the same shape that is true when the platform withheld the identity (an anonymous cheer or gift). Such events are not attributed to anyone, rather than to the placeholder id the platform sends. On an `array` identity it applies to the whole event. |
| `displayName` | Optional, and only on a `string` identity. Path of a different `string` field in the same shape carrying the viewer's human-readable name. |

An `array` identity field is an array of string ids naming several viewers at once (for example a list of chatter ids), and each one is a subject of the event.

The event's **actor**, the one viewer the event log and `${viewer.*}` attribute it to, is the trigger's one `string` identity field. A trigger with an `array` identity, or with more than one identity field, still marks its events as about viewers (a per-viewer fact can take any of them as its subject), but names no single actor. The event rules' `emitsActor` reads this the same way in every service ([Event rules](../event-rules.md)).

The annotations are kept verbatim in the `emits` registered for the trigger; a field without them is registered without the keys. They are validated at install with the rest of the shape:

| Rule | Why |
|---|---|
| `identity` must be `"viewer"` | The engine keys state by it, so a token it does not know would identify nothing. |
| `identity` only on a `string` or `array` field | An id is a string; an `array` is a list of string ids. |
| `identity` only in a trigger's `emits` | A function result never attributes anything; on `returns` it is rejected. |
| `anonymousWhen` and `displayName` only alongside `identity` | Without an identity there is nothing for them to qualify, and silently dropping `anonymousWhen` would attribute anonymous events. |
| `anonymousWhen` names a declared `boolean` path; `displayName` a declared `string` path | Both are read from the same payload as the identity, by exact path. |
| `displayName` only on a `string` identity | One name cannot name each viewer of an array. |
| `displayName` names a field other than the identity | An id is not a name; pointing at itself would show ids where names were promised. |

#### Field options

A `string` or `number` field whose values come from a known, closed set can list them with `options`, each value with the words a streamer reads for it. A condition editor then offers a picker ("Tier is Tier 1 or Tier 2") instead of asking the streamer to type the value the payload carries ("1000").

```json
{
  "path": "tier",
  "type": "string",
  "description": "The subscription tier.",
  "options": [
    { "value": "1000", "label": "Tier 1" },
    { "value": "2000", "label": "Tier 2" },
    { "value": "3000", "label": "Tier 3" }
  ]
}
```

List options only when the set is closed: a picker offers only what is listed, so a value missing from it can only be checked with a typed `${…}`. Leave `options` out when the values are open (a user name, a reward title). It is allowed in `returns` too, for a function result with a fixed set of outcomes.

When a trigger's `emits` field has no `options`, the condition editor borrows them from a `select` config field of the same trigger whose `eventPath` names that path, so a trigger already offering a choice in its settings offers the same choice in conditions.

| Rule | Why |
|---|---|
| `options` only on a `string` or `number` field | A closed set is a set of scalars a condition compares with `eq` or `in`. |
| at least one option | An empty list would offer nothing to choose; leave the key out instead. |
| each `value` of the field's `type` | A `"1000"` option on a `number` field could never equal the `1000` the payload carries, so a condition built from it would never match. |
| each `label` non-empty, each `value` listed once | A blank label shows nothing to pick, and a repeated value is two names for one thing. |
| no keys beyond `value` and `label` | As everywhere in a shape, a misspelt key is rejected rather than dropped. |

#### Alert summaries

A trigger's `emits` can say how one event reads in an alert feed. Without it the feed can only show the trigger's name ("Channel point redemption"), and the streamer has to open the run to see who redeemed what.

```json
{
  "id": "channel_points_redeem",
  "name": "Channel point redemption",
  "type": "eventbus",
  "event": "reward.redeemed",
  "emits": {
    "summary": "{userName} redeemed {rewardTitle}",
    "details": ["“{userInput}”"],
    "fields": [
      { "path": "userName", "type": "string" },
      { "path": "rewardTitle", "type": "string" },
      { "path": "userInput", "type": "string" }
    ]
  }
}
```

| Key | Meaning |
|---|---|
| `summary` | Optional. One line naming what happened and who it was, e.g. `"{chatterName} resubscribed for {cumulativeMonths} months"`. |
| `details` | Optional. Up to 4 short secondary lines shown under the summary, e.g. `"{tier}"`, `"{streakMonths}-month streak"`. The UI drops a detail whose placeholder values are missing or empty, so a detail can name an optional field. |

Each `{path}` placeholder names a `path` declared in the same shape's `fields`, and is filled from the event's data. The brace grammar is the one [trigger sentences](#trigger-sentences) use: no escapes, no nesting, no empty `{}`. Both keys are kept verbatim in the `emits` registered for the trigger; a shape without them is registered without the keys. They are validated at install with the rest of the shape, each error naming the trigger:

| Rule | Why |
|---|---|
| only in a trigger's `emits` | A function result is never shown as an alert; on `returns` they are rejected. |
| `summary` and each detail non-empty | An empty template renders as nothing; omit the key instead. |
| braces well-formed | There is no escape syntax, so a stray brace would reach the streamer verbatim. |
| every placeholder a declared `path` | Nothing could be substituted for it. Matching is exact: `{ userName }` does not name `userName`. |
| at least one placeholder in `summary` and in each detail | A constant summary says nothing the trigger's name does not; a detail is dropped only when its values are missing, so a constant one would show under every alert. |
| at most 4 `details` | An alert row has room for a few short lines, not a payload dump. |

#### Trigger sentences

A trigger's `sentence` is how the UI describes one configured instance of it in plain English. Each `{fieldId}` placeholder names a field in the trigger's `schema`, and the UI substitutes, in order of preference: the value the user configured, the field's `anyText` when it is set to "any", or the field's `missingText` (rendered as a warning) while a required field has no value yet.

```json
{
  "id": "channel_subscribe",
  "name": "Subscribe",
  "type": "eventbus",
  "event": "subscription.started",
  "sentence": "Someone subs at {tier}",
  "schema": [
    {
      "id": "tier",
      "label": "Tier",
      "type": "select",
      "required": true,
      "options": [{ "value": "1000", "label": "Tier 1" }, { "value": "2000", "label": "Tier 2" }],
      "anyText": "any tier",
      "missingText": "a tier you have not picked"
    }
  ]
}
```

A sentence is rejected at install, naming the trigger, when:

| Rule | Why |
|------|-----|
| it is empty or only whitespace | An empty sentence renders as nothing; omit the key instead. |
| a brace is unbalanced, nested, or encloses nothing (`{}`) | There is no escape syntax, so a stray brace would reach the user verbatim. |
| a placeholder is not the `id` of a field in the trigger's `schema` | Nothing could be substituted for it. Matching is exact: `{ tier }` does not name `tier`. |
| the trigger is a `webhook` trigger | Nothing configures it, so there is nothing to describe. |

Absent means the author declared none, and the UI falls back to the trigger's `name`.

#### An action declares what it `returns`

Same shape, describing the function's result rather than an event payload. See the [action entry](./actions-and-commands.md#action-entry-actions) below for a worked example.
