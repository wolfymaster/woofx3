# Module manifest: actions, functions, commands and workflows

The manifest entries that declare what a module can do: actions, functions, chat commands and bundled workflows.

### Action entry (`actions[]`)

> **Module actions vs. action handlers.** A manifest "action" is **not** a workflow primitive — it's a *configured implementation* of the workflow engine's built-in `action` step type. Each action's `type` says how it reaches a workflow action handler: `function` dispatches through the engine's `function` handler to a sandboxed module function, and `native` names an engine handler directly. At runtime the engine dispatches via that handler. Modules cannot add new step types or new action handlers; they only declare configured invocations of existing handlers. The shape mirrors how engine `TaskDefinition` puts handler-specific config (`wait`, `workflow`, etc.) at the top level next to `type`.
>
> See also: [terminology — `action` is overloaded](#module-actions-vs-action-handlers).

Common fields:

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `id` | string | yes | Manifest-local action id. Forms the canonical id `{moduleId}:action:{id}`. Must match `[A-Za-z0-9._-]+`. |
| `name` | string | yes | Display name. Presentation only. |
| `description` | string | no | Human-readable summary. |
| `type` | string | yes | `function` or `native`; any other value is refused at install. Determines which other top-level field is required. |
| `schema` | array | no | `ConfigField[]` describing user-editable inputs the UI surfaces when wiring this action into a workflow step; see [Field declarations](./trigger-fields.md#field-declarations). Forwarded to the DB as `params_schema`. |
| `returns` | object | no | `DataShape` naming what this action's function hands back; see [Emits and returns](./triggers.md#emits-and-returns). Powers the workflow builder's `${stepId.field}` autocomplete: when a downstream step references `${action-1.next}`, the picker looks up `action-1`'s declared `returns` to know `next` exists. Forwarded to the DB as `returns`. |
| `sentence` | string | no | One-line English template the UI renders for a configured step that runs this action, e.g. `"Add {step} to {target}"`; see [Action sentences](#action-sentences). Forwarded to the DB as `sentence` (`""` when absent). |
| `systemOnly` | boolean | no | Bundled system modules only. When `true`, a module that is not a system module is refused at install if any of its workflow steps or command actions names this action. See [Engine integrity](../engine-integrity.md#system-only-actions). |
| `taxonomy` | array of string | no | Open, multi-valued UI classification. The first entry places the action in the workflow builder's action picker; with none, the action is listed under its module. See [How the action picker reads an action's taxonomy](./trigger-fields.md#how-the-action-picker-reads-an-action-s-taxonomy). |
| `category` | string | no | What this entry is about, as a [category id](../categories.md). A category of another kind fails the install; one this engine does not know installs with a warning. |
| `resourceKind` | string | no | The kind of thing this entry works on: `timer`, or `module:kind`. Fails the install when no installed module provides it. |
| `internal` | boolean | no | The entry works but is never offered. Set at most one of `category`, `resourceKind` and `internal`. |
| `lookup` | boolean | no | The action reads something for the steps after it. Needs `returns`. |
| `alsoOutsideApp` | boolean | no | The entry is also listed outside its module, by what it is about. Installed modules only, and not with `internal`. Warns when its category is only ever found under a module. |
| `icon` | string | no | Icon name shown beside the entry. |
| `label` | string | no | Short name for tight places, starting with the word that tells it apart. Defaults to `name`. |

Type-specific fields:

| When `type` is | Required field | Description |
|----------------|----------------|-------------|
| `function`     | `function`     | Manifest-local function id (or full canonical id for cross-module references). Resolved to the canonical function id at install and stored on the action row's `call` column. The row's handler is `function`. |
| `native`       | `handler`      | Name of an action handler compiled into the workflow engine: `alert`, `chat.reply`, `scene.widget.visibility`, `database.insert`, `database.update`, `database.get`, `print` or `function` (the handlers registered in `workflow/app.go`). Must be non-empty; install does not check it against the engine's handlers, so a name the engine does not register installs and fails when a step runs. Stored as the action row's handler, with an empty `call`. **Bundled system modules only**: an uploaded module that declares a `native` action is refused at install, because naming an engine handler would let an upload bind workflow steps to engine internals. |

The bundled `woofx3` module (`modules/woofx3/manifest.json`) declares its engine handlers this way:

```json
{
  "id": "chat.reply",
  "name": "Send chat message",
  "type": "native",
  "handler": "chat.reply",
  "schema": [
    { "id": "message", "label": "Message", "type": "text", "required": true }
  ]
}
```

**Example — an increment action declaring what it returns:**

```json
{
  "id": "increment",
  "name": "Increment Counter",
  "description": "Increase the chosen counter by the configured step.",
  "type": "function",
  "function": "increment",
  "schema": [
    { "id": "target", "label": "Counter", "type": "resource_ref", "resourceKind": "counter", "required": true },
    { "id": "step", "label": "Increment by", "type": "number", "defaultValue": 1, "min": 1 }
  ],
  "returns": {
    "fields": [
      { "path": "target", "type": "string", "description": "Counter that was incremented." },
      { "path": "previous", "type": "number", "description": "Value before the increment." },
      { "path": "next", "type": "number", "description": "Value after the increment." },
      { "path": "step", "type": "number", "description": "Step applied." }
    ]
  }
}
```

A later workflow step can then reference `${increment.next}` (where `increment` is that step's id) in any of its own field values, and the workflow builder's variable picker will offer `next` / `previous` / `step` with their declared descriptions.

#### Action sentences

An action's `sentence` is how the UI describes a configured step that runs it, so a collapsed step reads as one line of plain English. It uses the [trigger sentence](./triggers.md#trigger-sentences) grammar: each `{fieldId}` placeholder names a field in the action's own `schema`, and never a trigger field or an earlier step's output. For the increment action above, `"sentence": "Add {step} to {target}"` renders as "Add 5 to Deaths". The UI substitutes, in order of preference:

- the value the user configured, or the option's label for a `select`
- the field's short variable name when the value is taken from an earlier step or the trigger (`next` for `${increment.next}`)
- the field's `missingText` while the field is empty: rendered as a warning for a required field, which the step cannot run without, and as ordinary words for an optional one, which the action runs without

An optional field's `missingText` says what the action does with the field left empty, in words that fit the sentence. The bundled `counter.increment` declares `"sentence": "Add {amount} to {target}"` and gives its optional `amount` the missing text `"the counter's step"`, so a step that leaves it empty reads "Add the counter's step to Deaths". An optional field with neither a value nor `missingText` is worded by the UI.

`anyText` does not apply, and is rejected on an action field: an action field is never set to "any".

A sentence is rejected at install, naming the action, when it is empty or only whitespace, when a brace is unbalanced, nested or encloses nothing, or when a placeholder is not the `id` of a field in the action's `schema`. The rules and their reasons are the trigger ones.

Absent means the author declared none, and clients build a sentence from the action's name and its setting labels instead. An action with no settings can usually leave it out.

### Function entry (`functions[]`)

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `id` | string | yes | Manifest-local function id. Forms the canonical id `{moduleId}:function:{id}`. Workflow steps and `function`-typed actions reference functions exclusively by canonical id. Must match `[A-Za-z0-9._-]+`. |
| `name` | string | yes | Display name. Presentation only. |
| `runtime` | string | yes | e.g. `lua`, `js`. |
| `path` | string | yes | Path inside the ZIP to the source file. |
| `entryPoint` | string | no | Entry symbol if not the default. |

Uploaded bytes are stored at **`modules/{moduleId}/functions/{path}`** (path as in the manifest, normalized).

#### Module actions vs. action handlers

The word `action` shows up at three layers in the system. Authors and reviewers should know which is which:

| Layer | What it is | Example | Extensible by modules? |
|-------|-----------|---------|------------------------|
| **Engine step type** | A workflow step's `type` field. The `action` value selects the action-dispatch step path. Other step types are `wait`, `condition`, `log`, `workflow`. | `step.type = "action"` | No — engine flow primitive |
| **Action handler** | When a step's type is `action`, the handler that runs the work. | `function`, `alert`, `chat.reply`, `print` | No — engine-built-in |
| **Module action** | What a manifest contributes — a parameterized invocation of an action handler, exposed in the UI as a building block. | `twitch_platform:action:play_alert` (type `function`, function `twitch_platform:function:play_alert`) | **Yes** — that's what this section is about |

A module's `actions[]` list is not "things modules add to the engine." It's "configured ways to use the engine's existing handlers, surfaced in the UI as building blocks for workflows."


### Workflow steps

A step is an action (the default) or a condition. Any other `type` refuses the
manifest.

| Field | Step type | Required | Description |
|-------|-----------|----------|-------------|
| `id` | both | no | Name other steps and `${id.field}` references use. Unique within the workflow. |
| `type` | both | no | `action` (default) or `condition`. |
| `dependsOn` | both | no | Ids of steps that must run first. |
| `action` | action | yes | An action by manifest-local id, or full canonical id for another module's; resolved at install. |
| `parameters` | action | no | Values handed to the action. |
| `conditions` | condition | yes | Non-empty list of `{ "field", "operator", "value" }`; `value` is omitted for `exists` and `not_exists`. See [condition tasks](../../services/workflow/tasks.md). |
| `conditionLogic` | condition | no | `and` (default) or `or`. |
| `onTrue` / `onFalse` | condition | no | Ids of the steps that run only on that outcome. |

`dependsOn`, `onTrue` and `onFalse` must name other steps in the same list.

```json
"steps": [
  { "id": "points", "action": "points.handle_chat" },
  { "id": "has-reply", "type": "condition", "dependsOn": ["points"],
    "conditions": [{ "field": "${points.message}", "operator": "ne", "value": "" }],
    "onTrue": ["reply"] },
  { "id": "reply", "dependsOn": ["has-reply"], "action": "woofx3:action:chat.reply",
    "parameters": { "message": "${points.message}" } }
]
```

### Command entry (`commands[]`)

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `id` | string | yes | Manifest-local command id. Forms the canonical id `{moduleId}:command:{id}`. Must match `[A-Za-z0-9._-]+`. |
| `name` | string | yes | Display name. Presentation only. |
| `pattern` | string | yes | The matching pattern (e.g. `!clip`). Stored and matched in lowercase, so `!Clip` is the same command. |
| `type` | string | yes | One of `prefix`, `exact`, `regex`. |
| `actions` | array | no | The actions the command runs, in order. Each entry is a [workflow step](#workflow-steps); `action` names an action in the same manifest by `id`, or another module's by canonical id. Stored as the command's actions exactly as declared. Mutually exclusive with `workflow`. |
| `workflow` | string | no | Reference to a workflow the command runs as its one action (use the workflow's `id`; resolved to its canonical id at install). Mutually exclusive with `actions`. |
| `requiredRole` | string | no | The least chat role that may invoke the command: `broadcaster`, `moderator`, `vip`, `subscriber`, `follower` or `everyone` (`mod` and `public` are accepted as spellings of `moderator` and `everyone`). Any other value refuses the manifest. Without it the command is open to everyone. |

`requiredRole` sets who may use the command when it is first registered.
Roles form a ladder, highest first, and a role admits itself and every role
above it: a `subscriber` command is open to subscribers, VIPs, moderators and
the broadcaster. The command is registered restricted to those built-in
groups; `everyone` registers it public. Once registered the command belongs to
the streamer, who may change who can use it, and reinstalling the module keeps
their choice.

A command declaring neither `actions` nor `workflow` runs nothing itself; it
still matches and still publishes `command.<slug>.invoked` for workflows listening
to it.

A command is registered once. Reinstalling or upgrading the module keeps an
existing command row, id and all, because the streamer may have edited it; only
a command the new manifest no longer declares is removed. The row is found by
the command's `id`, so a command the streamer renamed is kept under their name.
Changing a command's `actions` or `pattern` in a new module version therefore
reaches new installs, not existing ones, and changing its `id` replaces the row.

```json
"commands": [
  {
    "id": "sr",
    "name": "Song Request",
    "pattern": "!sr",
    "type": "prefix",
    "actions": [
      { "id": "queue_song", "action": "song_request" },
      {
        "action": "woofx3:action:chat.reply",
        "parameters": { "message": "${queue_song.message}" }
      }
    ]
  }
]
```

Each action's output is available to the actions after it as
`${<id>.<field>}`. `song_request` returns a
[`ctx.response`](../../services/barkloader/sandbox.md#ctx-response), and the `chat.reply` after it posts
that response's `message`.

#### `ctx.event` for a chat-command-triggered function

A chat command reaches a module function through one of two paths — a workflow
subscribed to the `command.*.invoked` CloudEvent (via the built-in "Chat Command"
trigger), or a `function` step in the command's own `actions`. Both converge on the
same shape, so a function doesn't need to know which path invoked it:

```js
ctx.event.data = {
  command: "sr",
  rawMessage: "!sr bad angel",
  text: "bad angel",                    // rawMessage with the matched command token stripped
  args: ["bad", "angel"],                // raw whitespace-split tokens
  variables: { songTitle: "bad angel" }, // named argument_pattern captures — {} if none declared
  chatter: "wolfymaster",
  platform: "twitch",
  channelId: undefined                   // reserved, never populated today
}
ctx.event.parameters = { /* deviceId, etc. */ } // workflow-step-authored config only — never
                                                 // command-derived data, to avoid field collisions
```

`ctx.event.simulated` is `true` when the function runs in a test, whatever the
trigger, and is absent otherwise. A test does everything a real event would, so
most functions ignore it. Check it before something that can't be undone, such as
spending money. Events the function announces are marked by the engine.

`variables` comes from a command's `argument_pattern` (a UI/admin-configured field
on the DB `commands` row — e.g. `"{songTitle}"` — not currently declarable from the
manifest's `commands[]` entry above). Dotted variable names (`"{user.name}"`) build
nested objects. See `modules/platform/spotify/functions/song_request.js` (**woofx3-modules**) for a
worked example.

To reply to the chat command, `return ctx.success(message)` and put a "Send chat
message" (`chat.reply`) action after the function's step that reads
`${<id>.message}` — see [`ctx.success` and `ctx.failure`](../../services/barkloader/sandbox.md#ctx-success-and-ctx-failure).

**Migrating from `ctx.chat`.** Functions can no longer post to chat themselves:
`ctx.chat.sendMessage(text)` no longer exists, and calling it throws because
`ctx.chat` is undefined. Replace the call with `return ctx.success(text)` and add
a "Send chat message" step after the function's step that posts
`${<stepId>.message}`. The streamer can then reword, condition or remove the
reply in the workflow. Guard the step on `${<stepId>.success}` if failures should
stay silent, otherwise a `ctx.failure(message)` posts its text to chat. Modules that
must also run on older engines, where `ctx.success` is missing, use the feature-detect
fallback in [`ctx.success` and `ctx.failure`](../../services/barkloader/sandbox.md#ctx-success-and-ctx-failure).
Publish the migrated module releases before upgrading the engine: a published module
that still calls `ctx.chat.sendMessage` throws a TypeError at runtime.

### Workflow entry (`workflows[]`)

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `id` | string | yes | Manifest-local workflow id. Forms the canonical id `{moduleId}:workflow:{id}`. Must match `[A-Za-z0-9._-]+`. |
| `name` | string | yes | Display name. Presentation only. |
| `trigger` | string | yes | Reference to a trigger. Use a manifest-local id to point at a trigger declared in this same manifest, or a full canonical id (`other_module:trigger:foo`) to reference a trigger from another module. Resolved to canonical form at install. |
| `steps[]` | array | yes | Ordered [workflow steps](#workflow-steps). |
| `taxonomy` | array of string | no | Open, multi-valued UI classification. See [Taxonomy](./trigger-fields.md#taxonomy). Set at install time only — not currently editable after creation. |

A bundled workflow is created **enabled**: it is part of what installing the module means, so the module works as soon as it is installed. The manifest has no field to ship one disabled. Installing a new version of the module updates its workflows in place and leaves each one's enabled state alone, so a workflow the streamer switched off stays off.
