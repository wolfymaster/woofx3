# Module manifest: trigger fields

The taxonomy of trigger fields, how a field is declared, and the conditions that show or hide one.

### Taxonomy

Triggers, actions, workflows, and modules all support an open, multi-valued `taxonomy: string[]` field for UI classification. Each entry is a dotted hierarchical path — read left-to-right as most-general → most-specific (e.g. `platform.twitch.chat` reads as platform → twitch → chat) — mirroring the same dotted-path convention already used for CloudEvents subjects (`shared/common/golang/cloudevents/subjects.go`, e.g. `db.workflow.created`). Multiple array entries express **independent classification axes** on the same resource, rather than trying to encode everything into one path:

```json
{
  "taxonomy": ["platform.twitch.chat", "function.chat"]
}
```

```json
{
  "taxonomy": ["platform.govee", "function.lighting"]
}
```

The vocabulary is intentionally open — there is no fixed enum and the engine does not validate taxonomy terms against a known list. Module authors are free to introduce new terms as new platforms or functional groupings come along; the UI is responsible for interpreting and displaying whatever terms appear.

#### How the action picker reads an action's taxonomy

An action is filed under its **first** `taxonomy` entry, so put the entry that says where the action belongs first and any further axes after it. The entry's first segment is the section in the picker's left rail and its second segment the heading inside that section; deeper segments are kept for other surfaces and do not split the picker further. `platform.obs` lists the action under **Platforms › OBS**, `tools.counter` under **Stream tools › Counters**.

An action with no `taxonomy` is listed under the module that provides it, as one section named after the module. Because of that fallback, a taxonomy is optional for an action that should simply sit with the rest of its module; declare one when the action belongs with similar actions from other modules (every `platform.obs` action reads as one OBS group regardless of which module ships it).

Sections are by purpose, not by the module shipping the action, so file an action by what it does. The bundled `woofx3` module uses: `workflow` (Function, Print), `chat`, `overlay.alerts` and `overlay.scenes` (**Overlays**), and `tools.counter`, `tools.timer` and `tools.queue` (**Stream tools**). The picker lists `workflow` first; an older engine's `system` family is labelled **Built-in** and also listed first.

On install, every action `taxonomy` entry must be a dotted path of names, each of `[A-Za-z0-9_-]` (`platform.obs`, not `platform.`, `platform..obs` or `platform obs`), and no entry may appear twice on one action. The vocabulary itself is not checked.

`taxonomy` replaces the older single-value `category` field, which is still accepted on manifests for backward compatibility: when a manifest sets `category` but not `taxonomy`, the engine folds it into a single-element `taxonomy` array at parse time. Everything downstream of the manifest (the DB row, the outbox events, the API) carries only `taxonomy` — `category` is not persisted.

### Field declarations

A trigger's `schema`, an action's `schema`, a widget's `settingsSchema` and a module's `settings` all mean the same thing — *render these inputs, collect these values* — so they are **the same shape**: a bare array of `ConfigField`. The canonical type lives in `shared/clients/typescript/api/ui-schema.ts`.

There is exactly one spelling for every property, and **no aliases**. Unknown properties are rejected at install, so a typo is reported where it can be fixed rather than silently producing a half-configured control — a field the renderer does not recognise is dropped, and a control that half-exists is harder to diagnose than one that never installed.

What legitimately differs per surface is where the *value* is stored — module settings persist engine-side in `module_settings` and are read by sandboxed functions as `ctx.module.settings`, while trigger, action and widget values live UI-side in workflow definitions and scene instances. That is a storage difference, not a reason to describe a field differently.

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `id` | string | yes | Stable field id; the key the collected value is stored under. Unique within one declaration. |
| `label` | string | yes | Display name shown above the input. |
| `type` | string | yes | One of the [field types](#field-types) below. |
| `required` | boolean | no | Marks the field as mandatory in the form. |
| `placeholder` | string | no | Placeholder shown inside empty inputs. |
| `unit` | string | no | Suffix shown next to numeric inputs (e.g. `bits`). |
| `options` | array | no | Static `{ value, label }` choices with distinct values. Required for `select` unless a `source` supplies them; beside a `source` they are pinned ahead of the fetched ones. |
| `source` | object | no | Dynamic option source; see [dynamic-source select fields](#dynamic-source-select-fields-source-kind). |
| `defaultValue` | any | no | Initial value used when none is set. |
| `min`, `max` | number | no | Bounds for `number` / `range`. |
| `mediaType` | string | no | For `media` — `image`, `audio` or `video`. |
| `kinds` | string[] | no | For `asset` — filter the picker by `ManifestAsset.kind`. |
| `resourceKind` | string | no | Required for `resource_ref` — which resource kind the picker lists: `kind`, or `module:kind` to name the declaring module. See [Naming a kind](./resources-and-settings.md#naming-a-kind). |
| `surface` | string | no | Required for `layout` — the surface whose widgets the layout places (`alert`). |
| `itemFields` | array | no | Required for `list`, and only allowed there — the fields of one row. See [list fields](#list-fields). |
| `action` | object | no | Required for `button` — the request the button fires. See [module-level settings](./resources-and-settings.md#module-level-settings-settings). |
| `eventPath` | string | no | Trigger `schema` only. Dot path into the event payload this field maps to. |
| `scope` | string | no | Trigger `schema` only. `"envelope"` makes `eventPath` read the envelope around the event's data. Only `platform` can be read there. |
| `operator` | string | no | Trigger `schema` only. Comparison emitted with this field's value (e.g. `gte`, `eq`). |
| `operators` | string[] | no | Trigger `schema` only, `number` fields only. Comparisons the user chooses between, e.g. `["gte", "eq"]` for "at least" or "exactly". At least two of `eq`, `ne`, `gt`, `gte`, `lt`, `lte`, no repeats; `operator` is required alongside and names the default. |
| `description` | string | no | Short prose rendered as muted helper text below the input. Always visible. |
| `hint` | string | no | Longer prose rendered inside the field's info-icon popover. |
| `examplePayload` | string | no | JSON-encoded **example** of the event payload this field reads from, rendered with syntax highlighting in the info-icon popover. An illustration, not a declaration: nothing reads its keys. |
| `anyText` | string | no | Trigger `schema` only. The words a [trigger sentence](./triggers.md#trigger-sentences) shows in place of this field when it is set to "any". `""` drops that part of the sentence; whitespace alone is rejected. Rejected on an action field, which is never set to "any". |
| `missingText` | string | no | Trigger and action `schema` only. The words a [trigger sentence](./triggers.md#trigger-sentences) or [action sentence](./actions-and-commands.md#action-sentences) shows in place of this field while it has no value: for a required field, until one is set; for an optional action field, whenever the step leaves it empty, so they say what the action does then. Must be non-empty when present. |
| `prefix` | string | no | Trigger `schema` only. Words a [trigger sentence](./triggers.md#trigger-sentences) puts before this field's value, such as `"on"` before a platform. Left out with the value when the field is "any". |
| `visibleWhen` | object | no | `{ "field": "<sibling id>", "oneOf": ["a", "b"] }`. Shows the field only while that sibling holds one of the listed values. A form must drop a hidden field's value on save and skip its `required`. |

The info icon next to a field's label appears if and only if `hint` or `examplePayload` is present. `description` renders independently below the input.

#### Field types

`number`, `range`, `text`, `select`, `media`, `toggle`, `color`, `font`, `asset`, `resource_ref`, `button`, `layout`, `list`, `theme`.

`theme` is never declared by a manifest; declaring one fails the install. The engine adds it, as the field `theme`, to the settings of a widget that declares a [theme contract](./widgets-and-themes.md#themes). Its value is a theme canonical id (`{moduleId}:theme:{id}`), or absent for the widget's own look. The list is mirrored in `shared/clients/typescript/api/ui-schema.ts`, and a barkloader test fails when the two differ.

The set is closed — an unrecognised token fails the install rather than falling back to a text input, because a silent fallback is indistinguishable from a working field.

Note `text` and `toggle`, not `string` and `boolean`. These name **controls**. The `string` / `boolean` tokens belong to [`DataShape`](./triggers.md#emits-and-returns), which names **values**. The two vocabularies are deliberately different because the things they describe are different: a `toggle` renders a switch, a `boolean` is what comes back in a payload. Neither list is a superset of the other.

Five of them carry extra requirements, each checked at install:

| Type | Requires | Why |
|---|---|---|
| `select` | `options` or a `source` | A select with nothing to select is a dead control. Without a `source`, also a `defaultValue` that is one of the `options`. |
| `resource_ref` | `resourceKind` | A picker that does not say what to pick lists nothing. |
| `button` | `action` | A button with nothing to fire does nothing. |
| `layout` | `surface` | A canvas that does not say which widgets it may hold can place nothing. |
| `list` | `itemFields` | A list that does not say what a row holds renders empty rows. |

#### List fields

A `list` collects any number of rows, each made of the fields in `itemFields`.
The stored value is an array of objects keyed by those fields' ids. The bundled
counter's goals are one:

```json
{ "id": "goals", "label": "Goals", "type": "list", "itemFields": [
  { "id": "value", "label": "Goal", "type": "number", "required": true },
  { "id": "name", "label": "Name", "type": "text" }
] }
```

which stores `[{ "value": 100, "name": "New emote" }, { "value": 250 }]`.

A row holds only controls that fit in one row and carry a plain value:
`number`, `text`, `select`, `toggle` and `color`. A list inside a list, a
picker that opens its own dialog, and a button are rejected. Row fields are
otherwise validated like any field list, so their ids must be unique within
the row. A module setting cannot be a `list`, because `settings` declares no
`itemFields`.

A row field may not carry an `internal` `source` or `action`: the api and the
UI resolve those on top-level fields only.

#### Picker field types

These `type` values render dedicated pickers in the UI rather than freeform inputs. The engine treats their values opaquely (canonical id strings) and forwards them to the function at runtime.

| `type` | Extra fields | Stored value | Picker source |
|--------|-------------|---------------|----------------|
| `color` | — | CSS color string (`"#7ad7ff"`). | Native browser color picker. |
| `font` | — | CSS font-family list (`"\"Lobster\", cursive"`). Plain lists such as `"Roboto, system-ui, sans-serif"` are valid too. | Searchable list of every Google Fonts family; any other family name can be typed in. See [widget fonts](../../libraries/module-sdk.md#fonts). |
| `asset` | `kinds?: string[]` | Asset canonical id (`"twitch_platform:asset:bell.mp3"`). | Scoped to **this module's** `assets[]`, optionally filtered by `kinds`. |
| `resource_ref` | `resourceKind: string` (required) | Instance canonical id (`"woofx3:counter:death_count"`). Stored verbatim; the function receives it via `ctx.event.parameters.<id>`. | Cross-module: every installed module's instances of the given `resourceKind` (see [Naming a kind](./resources-and-settings.md#naming-a-kind)). Backed by `ListResourceInstancesByKind` and refreshed live via the `module.resource.instance.{created,deleted}` webhook events. |

`resource_ref` is the discriminator that lets actions and widgets reference runtime instances (counters, timers, queues, future polls/leaderboards, etc.) without the engine learning what each kind means. See [Runtime resource instances](./../../services/barkloader/resources.md#runtime-resource-instances).

> **Asset URLs must not be baked into saved workflows at manifest-authoring
> time.** A repository key (`asset.repositoryKey` on the `Asset` row, see
> `db/proto/v1/module_asset.proto`) only resolves to a servable path on
> the deployment that installed the module — hardcoding a resolved
> `http://…` string breaks the moment the workflow runs on a different
> install, or the deployer moves assets to a different host/CDN.
>
> For a **settingsSchema `asset` field** (an operator-facing picker, filled
> in by an external editor UI when configuring a user-authored workflow),
> the stored value is the asset's canonical id
> (`"twitch_platform:asset:bell.mp3"`). Resolving that to a fetchable URL
> is the responsibility of whatever produces the saved workflow (today,
> external editor tooling, not this repo) — there is no
> workflow-engine expression-language mechanism for this specific case.
>
> For a **bundled workflow referencing one of its own module's declared
> `assets[]`** (e.g. `wolfy_profile`'s alert workflows), there is a
> mechanism: write `${asset:<id>}` in the step's `parameters`, matching an
> `assets[].id` in the same manifest. Barkloader bakes it into an absolute,
> deployment-portable form at install time — see
> [Expression resolution → Referencing module assets](../../services/workflow/expressions.md#referencing-module-assets-from-a-bundled-workflow-asset-id)
> for the full mechanism (`overlay.publicUrl`, the `${woofx3_asset_url:...}`
> baked form, and why `${woofx3_asset_url}` alone — the earlier, retired
> mechanism — wasn't sufficient).



#### Dynamic-source select fields (`source.kind`)

Independent of the `type` value, **any field can carry a `source` property to load its options dynamically from a live data source**. This is how the Twitch channel-point trigger's "Reward" dropdown gets populated from the broadcaster's actual rewards instead of asking the user to paste a UUID. The form renderer short-circuits the type lookup whenever `source.kind` is recognized, so the field's `type` becomes documentation rather than a renderer selector.

These source kinds can supply any field's options:

| `source.kind` | What it does | Where it dispatches |
|----------------|---------------|----------------------|
| `"internal"` | Generic NATS request/reply against any subject. The engine wraps the descriptor's `payload` in a CloudEvent envelope, fires `nats.request(<event>, ...)`, unwraps the worker's reply (CloudEvent envelope or bare JSON), and forwards through `engine.response.received` to land in the UI's `transientEvents`. The default UI transform expects a `[{value, label}, ...]` shape; workers may include extra fields. | Worker subscribed to `descriptor.request.event` (e.g. `barkloader.field_options.get`). |
| `"commands"` | UI-only specialisation that lists registered chat commands. Renderer resolves locally without a NATS round-trip. | Convex `commands` table. |
| `"platforms"` | UI-only: the streaming platforms, for a `select` on the envelope's `platform` (`scope: "envelope"`). The value is a platform id, such as `twitch`. Renderer resolves locally. | The platform ids in `platform-gateway.gen.ts`. |

The UI never sends the descriptor. It names the field (`FieldOptionsReference` in `shared/clients/typescript/api/api.ts`: the module id, the declaration holding the field — `trigger`, `action`, `widget`, `resource` or `setting` — that declaration's id, and the field id), and the api's `dispatchFieldOptionsRequest` reads the installed module's stored manifest and sends exactly the request declared there. A reference to a module that is not installed or is disabled, to a field that does not exist, or to one that declares no `internal` request is refused (only top-level fields resolve; a list's `itemFields` cannot declare an `internal` source), and so is a request descriptor in place of a reference: a caller cannot choose the subject or payload, only ask for a request some installed module declared. A settings `button` whose `action` is `internal` goes through the same path, addressed as `{ moduleId, declaration: "setting", fieldId }`.

```jsonc
// What the UI sends for the reward field below
{ "moduleId": "woofx3_twitch", "declaration": "trigger", "declarationId": "channelpoints_redeem", "fieldId": "rewardId" }
```

`internal` descriptor shape (`shared/clients/typescript/api/api.ts` `FieldOptionsDescriptor`):

```jsonc
{
  "id": "rewardId",
  "label": "Reward",
  "type": "select",
  "source": {
    "kind": "internal",
    "request": {
      "event": "platform.gateway.api.execute",               // NATS subject
      "payload": { "platform": "twitch", "command": "listChannelPointRewards" }  // request body, opaque to the engine
    },
    "timeoutMs": 10000                                       // optional, defaults to 10s
  },
  "required": true,
  "eventPath": "rewardId",                                   // for trigger schemas — runtime filter binding
  "operator": "eq"
}
```

The worker's reply data is a list of options: strings, or `{value, label, group?}` objects. The UI coerces a string to `{value: s, label: s}`, and lists options that carry a `group` under that heading. A worker that cannot list replies `{ "error": "<reason>" }`; the api relays that as a failed request, and the UI shows the reason in place of the options. Implementing a new `internal` source is just adding a new command branch to a worker that already subscribes to a NATS subject — no engine, manifest schema, or UI code changes.

The field's `type` decides whether a value outside the options can be saved. `select` is strict: only a listed option can be picked. `text` is a text box that offers the options as suggestions, and flags a typed value that is not among them rather than refusing it; use it when the value may also be typed while the source cannot answer, or built from a `${...}` variable. The OBS platform module's name fields are the worked example (see [OBS control](../../services/connectors/obs/index.md#name-pickers-engine-obs-options-get)).

The request is sent verbatim, so for an uploaded module barkloader accepts an `internal` `source` (or a button's `action`) only on these subjects, and refuses the install otherwise (see [Engine integrity](../engine-integrity.md)):

- `barkloader.field_options.get`, for the module's own functions: `payload.moduleId` must be the manifest's `id`, and `payload.functionId` a function it declares. The responder runs that function with its module's permissions, so naming another module is refused.
- `platform.gateway.api.execute`, for the reads in `GATEWAY_FORM_READS` (`barkloader/lib_module/src/manifest_validate.rs`), today only `listChannelPointRewards`: `payload.platform` must be `twitch` and `payload.command` one of the allowed reads.
The gateway subject answers any method of the Twitch client, writes included, so a module may not declare it as a trigger event: `platform.gateway.` is reserved.

The bundled system module's forms may also read engine subjects. Engine-held names a platform module offers, such as OBS's scenes, come from one of its own functions calling a host extension (`ctx.obs.listScenes`), through `barkloader.field_options.get`.

A select may carry `options` beside an `internal` source. The options are pinned: the form lists them first, then what the source returns, and a fetched option whose value a pinned one already names is dropped (`mergePinnedOptions` in `shared/clients/typescript/api/ui-schema.ts`). A platform picker can pin `origin` and `all` this way and leave the connected platforms to the source. Barkloader checks option values are distinct; without a `source` the `defaultValue` must be one of the options, and with a `source` it must be a string, since it may name a value only the source knows.

### Conditional fields (`visibleWhen`)

`visibleWhen` hides a field until another field of the same form holds a matching value, such as an announcement colour that only a Twitch target uses. `isFieldVisible(field, values)` in `shared/clients/typescript/api/ui-schema.ts` decides; an unset or non-text sibling hides the field. Barkloader refuses a condition that names the field itself or an id not in the same list, a target that has a `visibleWhen` of its own (one level only), a target that holds no text (`number`, `range`, `toggle`, `button`, `layout`, `list`), an empty `oneOf` or a blank value in it, and any `visibleWhen` inside a `list` field's `itemFields`.

An engine that predates `visibleWhen` refuses a manifest that uses it, because manifest properties are checked strictly. Take care before uploading such a module to a fleet that still runs older engines.

An `internal` source or action is supported on top-level fields only. The api and the UI do not resolve one inside a `list` field's `itemFields`, so barkloader refuses it there, for every module.

A worked example lives at `modules/platform/twitch/manifest.json` in the **woofx3-modules** repository (the `reward.redeemed` trigger) and `connectors/src/adapters/twitch/lib/twitch.ts` `listChannelPointRewards()`.

#### Helping users map fields to event payloads

The Twitch cheer trigger is the canonical worked example. The module author already knows that "Minimum bits" maps to the `bits` property of the `bits.cheered` event payload (encoded via `eventPath`). The end user needs the same knowledge to author conditions or to pick which payload field to read elsewhere. The new manifest fields surface that knowledge directly in the form:

```json
{
  "id": "minBits",
  "label": "Minimum bits",
  "type": "number",
  "eventPath": "bits",
  "operator": "gte",
  "description": "Only fire when the cheer meets or exceeds this amount.",
  "hint": "Compares against the 'bits' field on the Twitch bits.cheered event payload.",
  "examplePayload": "{\n  \"bits\": 1000,\n  \"isAnonymous\": false,\n  \"userName\": \"viewer42\",\n  \"userId\": \"123456\",\n  \"message\": \"Cheer1000 woof\"\n}"
}
```

In the UI, the user sees:

- Below the input: the `description` text as muted helper text.
- Next to the label: an info icon. Hovering it shows a popover containing the `hint` paragraph followed by the `examplePayload` JSON rendered with syntax highlighting. Clicking the icon pins the popover open so the JSON can be read or copied.
