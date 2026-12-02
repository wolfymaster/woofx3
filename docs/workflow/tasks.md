# Task Types

Tasks are the units of execution within a workflow. Each task has a `type` that determines its behavior and the shape of its `parameters`.

> **Strings inside `parameters` carry `${…}` expressions resolved by the engine before the task runs.** References, conditionals and a fixed set of functions, with no arithmetic operators. See [Expressions](./expressions.md) for what's in scope and where to use the streamware-side `{…}` syntax instead.

## Disabling a task

Any task can carry `"disabled": true`. It stays in the workflow, keeps its place in the dependency graph, and is recorded in the run history, but does no work. Nothing it would read is evaluated, so a disabled task cannot fail the run.

What "does no work" means depends on the type:

| Type | When disabled |
|------|---------------|
| `condition` | Resolves as **false**, exactly as if its conditions had failed: the task succeeds, exports `result: false`, its `onTrue` tasks are skipped and its `onFalse` tasks run. A guard reading `${id.result}` sees `false`. The recorded step is indistinguishable from a condition that evaluated false, so a resumed run re-derives the same branch. |
| any other type | Skipped, with the same status and history record as a task whose guard evaluated false. Its guard is not evaluated and it exports nothing. |

```json
{
  "id": "on-cheer",
  "type": "condition",
  "disabled": true,
  "condition": { "field": "${trigger.data.bits}", "operator": "gte", "value": 100 },
  "onTrue": ["play-alert"]
}
```

This is how a single trigger inside a workflow is switched off: the trigger's `condition` task is disabled, so the event still starts the run but that trigger's branch never fires.

A skip does not propagate through `dependsOn`. A task that `dependsOn` a disabled task still runs, and finds no exports from it; a task listed in a disabled condition's `onTrue` is skipped because the condition resolved false, not because of the dependency. Only a branch not taken skips what is under it, nested conditions' branches included (see [condition](#condition)).

## action

Executes a registered action. Actions are the primary way workflows interact with external systems.

The registered action name goes in the task's top-level **`action`** field. Handler-specific inputs go in `parameters`. This separation mirrors the `wait`/`workflow`/`condition` types, which keep dispatch config at the top level and `parameters` reserved for runtime inputs.

### Built-in Actions

#### `print`

Logs the parameters for debugging.

```json
{
  "id": "debug-log",
  "type": "action",
  "action": "print",
  "parameters": {
    "message": "Received ${trigger.data.amount} bits from ${trigger.data.userName}"
  }
}
```

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `action` | `string` | Yes | Must be `"print"`. Set at the task top level, not in `parameters`. |
| `parameters.message` | `string` | No | Message to log. Supports expressions. |

Returns all parameters as-is.

#### `command.run`

"Run command". Runs a chat command's steps as though someone had typed the
command with no arguments, so a schedule or another workflow can reuse a
command as a set of steps.

```json
{
  "id": "post-hug",
  "type": "action",
  "action": "command.run",
  "parameters": { "command": "hug" }
}
```

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `action` | `string` | Yes | Must be `"command.run"`. Set at the task top level. |
| `parameters.command` | `string` | Yes | The command's name, with or without the `!`. Supports expressions. |

Who may use the command is not checked: the author of the step is the one
asking, and a step has no chatter to check. Chat and the dashboard's Run
button still check it. The command must exist, be enabled and have steps, or
the step fails. The cooldown does not apply, as for a run from the dashboard.

The run starts with an empty `chatter`, `text` and `variables`, so a command
whose steps need an argument sees them blank. `command.<name>.invoked` is
announced after the steps start, so workflows listening for the command run
too; if only that announcement fails, the step fails saying the steps already
ran.

Returns:

| Field | Type | Description |
|-------|------|-------------|
| `started` | `boolean` | `false` when the command's own trigger conditions stopped the run. |
| `executionId` | `string` | The command's run, empty when it did not start. |

#### `chat.reply`

"Send chat message". Sends one message through the
[platform gateway](../services/platform-gateway.md) in connectors and waits for
what happened on each platform. This is how module functions reply: they
return `ctx.success(message)` and a `chat.reply` step posts it.

```json
{
  "id": "say-thanks",
  "type": "action",
  "action": "chat.reply",
  "parameters": {
    "message": "thanks for the ${trigger.data.amount} bits, ${trigger.data.userName}!",
    "platform": "origin"
  }
}
```

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `action` | `string` | Yes | Must be `"chat.reply"`. Set at the task top level. |
| `parameters.message` | `string` | Yes | What to say, up to 500 characters. Supports expressions. |
| `parameters.platform` | `string` | No | Where to say it: `origin` (the default), `all`, or a platform id such as `twitch`. Supports expressions. |

`platform` picks the gateway target:

| Value | Target |
|-------|--------|
| empty or `origin` | The platform the trigger event came from (its `platform` attribute). When the event carries a `messageId`, as `chat.message.posted` does, the line is posted as a reply to it. A trigger from no platform, such as a timer or the dashboard, sends to `all`. A trigger from a platform the gateway does not know fails the step. |
| `all` | Every platform that is linked and enabled. |
| a platform id | That platform alone. An id the gateway does not know fails the step. |

When a workflow is saved, `platform` must be empty, `origin`, `all`, an
expression, or shaped like a platform id (`^[a-z][a-z0-9_]{0,31}$`). A
platform this engine has no adapter for is not refused then, so a stored
workflow still loads; its step fails with the reason when it runs. Steps saved
before the parameter existed have none, and answer where they were triggered.

The step succeeds only when the gateway's reply is ok (see
[When a reply is ok](../services/platform-gateway.md#when-a-reply-is-ok)).
Otherwise it fails with one reason per platform, for example
`chat.send did not go through: twitch: unavailable (disabled)`, so
a turned-off or unlinked platform shows in the run history rather than passing
silently. It also fails when connectors is not running, and when the gateway
does not answer within its caller timeout of 12 seconds; that error says the platform may have acted,
since the request was sent.

Returns:

| Field | Type | Description |
|-------|------|-------------|
| `message` | `string` | The message sent. |
| `ok` | `boolean` | The gateway's verdict; always `true` on a step that succeeded. |
| `results` | `object` | One outcome per platform, keyed by platform id, in the gateway's wire shape (`status`, plus `messageId`, `reason`, `code` or `message` as the status has them). |

Each request carries:

- **Idempotency key** `<executionId>:<taskId>`. The engine never retries a
  step, so the key is used once per step of a run; a duplicate of that request
  gets the first reply instead of posting twice. A replay is a new run with a
  new key, so it posts again.
- **Requested by** `{ kind: "workflow", ref: <workflowId> }`.
- **Workflow chain** the run's chain plus this workflow. The platform's echo
  of the posted line carries it back on `chat.message.posted`, so a workflow
  answering chat lines that answers its own is stopped by the
  [loop guard](./execution.md#loops) after eight runs.

A dry run checks the message and platform the same way, without asking the
gateway, and records `would send "<message>" to <where>`.

Native rather than a module function, so replying in chat needs no module
installed. This is what a chat command's reply is made of — see
[Chat commands](../services/commands-ui.md).

#### `chat.announce`

"Send announcement". Posts a highlighted announcement through the
[platform gateway](../services/platform-gateway.md), to the same targets and
with the same replies, requests and failures as [`chat.reply`](#chatreply):
`message` and `platform` mean what they mean there, and the step fails unless
every platform it sends to announced. A platform with no announcements reports
that it cannot do this, which fails the step.

```json
{
  "id": "announce-raid",
  "type": "action",
  "action": "chat.announce",
  "parameters": {
    "message": "Raid incoming, say hi!",
    "platform": "twitch",
    "twitchColor": "purple"
  }
}
```

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `action` | `string` | Yes | Must be `"chat.announce"`. Set at the task top level. |
| `parameters.message` | `string` | Yes | What to announce, up to 500 characters. Supports expressions. |
| `parameters.platform` | `string` | No | `origin` (the default), `all`, or a platform id. Supports expressions. An announcement is never a reply, so the trigger's message id is not used. |
| `parameters.twitchColor` | `string` | No | One of `primary`, `blue`, `green`, `orange` or `purple`; `primary` is the channel's colour. Sent to the gateway as Twitch's options, and left out when unset. Other platforms ignore it. Supports expressions. |

The editor shows `twitchColor` while `platform` is `origin`, `all`, `twitch` or
an expression (a variable has no value to compare until the run), and hides it
for any other platform id. A stored `twitchColor` applies when the step runs.
Registration refuses a colour that is not
one of the five and is not an expression.

Returns the same `message`, `ok` and `results` as `chat.reply`. A dry run
records `would announce "<message>" in <where>`.

#### `chat.pin`

"Pin message". Posts a message and pins it, through the
[platform gateway](../services/platform-gateway.md). Only the send-and-pin form
of the gateway's `chat.pin` is offered: a step has no way to name an existing
line.

```json
{
  "id": "pin-rules",
  "type": "action",
  "action": "chat.pin",
  "parameters": {
    "message": "Be kind in chat.",
    "durationSeconds": 300
  }
}
```

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `action` | `string` | Yes | Must be `"chat.pin"`. Set at the task top level. |
| `parameters.message` | `string` | Yes | What to pin, up to 500 characters. Supports expressions. |
| `parameters.platform` | `string` | No | `origin` (the default), `all`, or a platform id. Supports expressions. |
| `parameters.durationSeconds` | `number` | No | How long it stays pinned, 30 to 1200. Left out when unset, so the platform uses its own default. A whole number, or text that is one (an expression's result). |

A line that was posted but could not be pinned fails the step, with a reason
that says it was posted. Registration refuses a duration outside the bounds
unless it is an expression; a resolved value outside them fails the step before
anything is sent. A dry run records `would send "<message>" to <where> and pin
it` with the duration when set.

Returns the same `message`, `ok` and `results` as `chat.reply`; the result's
`messageId` is the line that was pinned.

#### `platform.user.info`

"Look up a viewer". Looks a user up on a streaming platform and hands the
result to later steps. The lookup itself is the platform module's own function
(Twitch's `getUserInfo` for `twitch`), run the same way the `function` action
runs one; the engine only picks the platform and the provider.

```json
{
  "id": "who",
  "type": "action",
  "action": "platform.user.info",
  "parameters": { "user": "${trigger.data.variables.user}" }
}
```

A later step reads the result like any task export, for example
`${who.displayName}` in a `chat.reply` of a command.

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `action` | `string` | Yes | Must be `"platform.user.info"`. Set at the task top level. |
| `parameters.user` | `string` | Yes | Username or id. Supports expressions. |
| `parameters.platform` | `string` | No | `origin` (the default, the platform the trigger came from) or a platform id. `all` is refused. |

The result is what the provider returns plus `platform`. Every provider
returns at least `userId`, `userName`, `displayName`, `profileImageUrl` and
`isLive`; a provider may add fields of its own. A platform with no provider, or
a trigger from no platform when `platform` is `origin`, fails the step. A dry
run does not call the module.

To add a platform, give its module a user lookup function and add the platform
to `userInfoFunction` in `workflow/platform_user.go`.

#### `function`

Invokes a function registered in the Barkloader module system.

```json
{
  "id": "send-chat",
  "type": "action",
  "action": "function",
  "parameters": {
    "functionName": "sendChatMessage",
    "params": ["Hello ${trigger.data.userName}!"]
  }
}
```

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `action` | `string` | Yes | Must be `"function"`. Set at the task top level. |
| `parameters.functionName` | `string` | Yes | Name of the Barkloader function to invoke. |
| `parameters.params` | `any[]` | No | Arguments to pass to the function. Each element supports expressions. |

Returns the function's result as a map.

#### `alert`

Plays an on-stream alert. The step publishes an envelope onto NATS `engine.alert.enqueue`; the scene manager validates the layout and delivers it to every alert widget named `target` on a running scene. An alert widget plays one alert at a time, so alerts to the same name queue behind each other. See [Alerts](../services/widget-events.md#alerts) for how a scene plays one.

```json
{
  "id": "follower-alert",
  "type": "action",
  "action": "alert",
  "parameters": {
    "target": "default",
    "layout": {
      "width": 1920,
      "height": 1080,
      "widgets": [
        {
          "id": "message",
          "widgetCanonicalId": "woofx3:widget:text",
          "position": { "x": 360, "y": 780 },
          "size": { "width": 1200, "height": 160 },
          "settings": { "text": "${trigger.data.userName} just followed!", "duration": 6 }
        },
        {
          "id": "sound",
          "widgetCanonicalId": "woofx3:widget:audio",
          "position": { "x": 0, "y": 0 },
          "size": { "width": 1, "height": 1 },
          "settings": { "src": "${asset:pleasure}" }
        }
      ]
    }
  }
}
```

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `action` | `string` | Yes | Must be `"alert"`. Set at the task top level. |
| `parameters.target` | `string` | No | Name of the alert widgets to play on. Defaults to `"default"`, the name a scene's first alert widget gets. |
| `parameters.layout` | `object` | Yes | The alert, as a composition: `layout` (the canvas, `width` × `height`, which the alert widget scales to fit its area), `widgets` keyed by id (placements: `widget` canonical id, `x`, `y`, `width`, `height`, `rotation`, `opacity`, `visible`, `z`, `settings`, ...) and `behaviors` keyed by id (transitions and effects). Each entry must pass the engine's strict registry; each widget must name a widget whose `surfaces` include `"alert"` under an id of letters, digits, `-` or `_`. A widget or behavior that fails is dropped with a warning, a widget taking its behaviors with it. A widget with `visible: false` does not play. |
| `parameters.layout` (list shape) | `object` | — | Still accepted: a canvas `width` × `height` and `widgets[]`, each with `id`, `widgetCanonicalId`, `position`, `size` and `settings`, and optionally the `name`, `visible`, `rotation`, `opacity`, `locked` and `zIndex` the dashboard writes. It is converted to a composition with no behaviors: entries stack by `zIndex` when every entry has one, else in list order; a placement field that is missing or out of range takes the placement default; any other entry field is kept in the placement's `extra`. |
| `parameters.id` | `string` | No | Pin the envelope id (useful for tests / replays). When omitted, the action stamps a UUID — see below. |

`${…}` expressions anywhere in the layout, widget settings included, are resolved before the envelope is published, so layout widgets receive final values.

An alert lasts as long as its longest widget. A widget with a length of its own (a sound, a video, anything with a duration set) holds the alert until it finishes; one without (a Text or Image with no duration) stays up for the rest of the alert. An alert with no timed widget stays up for 5 seconds.

The action stamps a stable `id` onto every envelope at publish time (see `workflow/actions.go` `buildAlertEnvelope`), and records the alert in the alert log before it publishes. A caller-supplied `parameters.id` overrides the generated UUID; this is useful for replays and deterministic tests, but it means every play of the step shares one envelope id. The published envelope therefore also carries `rowId`, the alert log row recorded for that play, and the scene manager reports the play's lifecycle (`playing`, `completed`, `failed`, `skipped`) against that row, so overlapping plays of one envelope each settle their own row.

Returns:

| Field | Type | Description |
|-------|------|-------------|
| `published` | `boolean` | Always `true` on success |

#### `scene.widget.visibility`

Shows or hides one widget on a scene, on every overlay showing that scene. The step asks the scene manager over `engine.scene.apply` and waits for its answer, so a step naming a scene or widget that no longer exists fails with that reason instead of reporting success.

```json
{
  "id": "show-hype-board",
  "type": "action",
  "action": "scene.widget.visibility",
  "parameters": {
    "sceneId": "b9e34157-70d0-4c20-b313-08fb0884f62d",
    "placementId": "w-1791078000000",
    "visible": true
  }
}
```

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `action` | `string` | Yes | Must be `"scene.widget.visibility"`. Set at the task top level. |
| `parameters.sceneId` | `string` | Yes | The scene the widget is placed on. |
| `parameters.placementId` | `string` | Yes | The placement's `id` in the scene's widgets. A widget placed twice is two placements. |
| `parameters.visible` | `boolean` | No | `true` shows the widget, `false` hides it. Defaults to `true`; `"true"` and `"false"` are accepted, since a value from an expression arrives as text. |

A hidden widget is hidden, not removed: it keeps running, so showing it again is instant and it comes back with its state and timers as they were.

The change is saved: it is applied to the published scene like an edit, written back with the scene, and copied into the editor's draft, so a widget a step hid stays hidden across restarts and the editor shows it hidden, until a step or the editor shows it again. A widget meant to stay out of sight until something happens is saved hidden in the editor.

To show a widget for a while, follow this step with a [`wait`](#delay) and a second step with `visible: false`.

Returns:

| Field | Type | Description |
|-------|------|-------------|
| `sceneId` | `string` | The scene changed |
| `placementId` | `string` | The placement changed |
| `visible` | `boolean` | Whether it is now shown |

#### `database.insert`, `database.update`, `database.get`

Read and write the rows of a database (the bundled `database` resource kind). The db proxy owns the rows and checks every value against the database's columns, so the steps send each value as text and the db proxy converts it to its column's type: `"12"` to a number, `"true"`/`"false"` to a boolean, `YYYY-MM-DD` or an RFC 3339 time (as its UTC date) to a date, and an `http(s)` link to a url. A value that does not fit fails the step with the column named; the value itself is never quoted, since it may be a viewer's text.

```json
{
  "id": "save-answers",
  "type": "action",
  "action": "database.insert",
  "parameters": {
    "target": "woofx3:database:games",
    "values": { "game": "${trigger.data.answers.game}", "viewer": "${trigger.data.viewer.displayName}" },
    "key": "${trigger.data.submissionId}"
  }
}
```

| Action | Parameters | Returns |
|--------|------------|---------|
| `database.insert` | `target` (database id), `values` (column id to text), `key` (optional idempotency key) | `target`, `recordId`, `inserted`, `reason`: `duplicate` when a row was already added with `key` (its id is returned), `full` when the database holds its 10,000 rows |
| `database.update` | `target`, `record` (row id), `values` | `target`, `recordId`, `updated`, `reason`: `missing` when there is no such row. Only the columns given change; an empty value clears one |
| `database.get` | `target`, `matchColumn` (optional column id), `match` | `target`, `found`, `recordId`, `createdAt`, `values` (by column id, so `${steps.<id>.values.game}`). Without `matchColumn`, `match` is a row id; with it, the oldest row holding `match` in that column |

A dry run checks the parameters and writes nothing; whether the values fit the columns is only known when the step runs.

#### `publish_event`

Publishes an event to the NATS message bus.

```json
{
  "id": "notify",
  "type": "action",
  "action": "publish_event",
  "parameters": {
    "eventType": "badge.awarded",
    "source": "workflow",
    "data": {
      "userId": "${trigger.data.userId}",
      "reward": "special-badge"
    }
  }
}
```

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `action` | `string` | Yes | Must be `"publish_event"`. Set at the task top level. |
| `parameters.eventType` | `string` | Yes | CloudEvents type for the published event, and the NATS subject it is published on. May not be reserved (below), or contain a wildcard (`*`, `>`), whitespace or a control character. |
| `parameters.source` | `string` | No | CloudEvents source field. Defaults to `"workflow"`. |
| `parameters.data` | `object` | No | Event payload. Supports expressions. |

The event type is the subject the event goes out on, so a workflow could otherwise command the engine or forge the events it acts on (see [Engine integrity](../services/engine-integrity.md)). The engine refuses a reserved `eventType`:

- when the workflow is saved (api) or registered (engine), if `eventType` is written out;
- when the step runs, once an `eventType` built from an expression has resolved.

Reserved names are the namespaces of `shared/common/contracts/event-rules.json` a workflow is not a publisher in (see [Event rules](../services/contracts.md#event-rules)). A prefix ending in `.` holds that whole namespace; any other holds exactly that name.

- **Commands** (also refused as events declared by an uploaded module): `webhook.`, `db.`, `engine.`, `twitchapi`, `platform.gateway.`, `platform.capabilities.`, `platform.field_options.`, `connectors.`, `workflow.run.start`, `workflow.run.replay`, `workflow.run.cancel`, `workflow.command.execute`, `workflow.action.`.
- **Engine events**: `MESSAGEBUS_INIT`, `barkloader.`, `chat.`, `follow.`, `bits.`, `subscription.`, `raid.`, `hype_train.`, `reward.`, `charity.`, `watch_streak.`, `ad_break.`, `shared.`, `command.`, `database.`, `module.`, `session.`, `setting.`, `service.`, `bus.`, `stream.started`, `stream.ended`, `stream.status.`, `userpage.`, `viewer.`, `workflow.health.`, `workflow.run.`.

While the engine still accepts the names it published before the rename, those spellings are reserved too (see [Renamed events](../services/renamed-events.md)).

Pick an event name of the workflow's own, such as `badge.awarded`. To test a workflow against a platform event (`follow.received`, `stream.started`, ...), fire it with the api's `simulateTwitchEvent` rather than publishing it.

A workflow refused when it is saved or loaded is not registered, and a refused update unregisters the version it would have replaced: the db holds the refused definition, so the engine does not keep running the old one.

Returns:

| Field | Type | Description |
|-------|------|-------------|
| `eventId` | `string` | UUID of the published event |
| `eventType` | `string` | The event type |
| `published` | `boolean` | Always `true` on success |

---

## log

Logs a message. Useful for debugging and tracing workflow execution.

```json
{
  "id": "trace",
  "type": "log",
  "parameters": {
    "message": "Processing cheer of ${trigger.data.amount} from ${trigger.data.userName}"
  }
}
```

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `message` | `string` | Yes | Message to log. Supports expressions. |

---

## condition

Evaluates conditions and controls branching. Unlike conditions on other task types (which act as guards that skip the task), `condition` tasks determine which downstream tasks to execute or skip.

```json
{
  "id": "check-vip",
  "type": "condition",
  "conditions": [
    { "field": "${trigger.data.amount}", "operator": "gte", "value": 500 },
    { "field": "${trigger.data.isSubscriber}", "operator": "eq", "value": true }
  ],
  "conditionLogic": "or",
  "onTrue": ["send-vip-reward"],
  "onFalse": ["send-standard-reward"]
}
```

When the condition evaluates to `true`, tasks listed in `onFalse` are skipped. When `false`, tasks in `onTrue` are skipped. Both branches can contain multiple task IDs.

A branch behaves like the steps under an "if" in a step list, whatever `dependsOn` the tasks in it declare:

- **A branch task never runs before its condition.** Listing a task in `onTrue` or `onFalse` makes it wait for the condition, even with no `dependsOn` of its own.
- **A branch not taken skips everything under it, at any depth.** A condition inside a skipped branch is skipped too, never evaluated, and so are both of its branches, and theirs. A condition only needs to list its direct children.
- **The step after a condition waits for its branches.** A task outside a condition's branches that depends on the condition, or on any task in its branches, waits for every task in them, nested ones included. Skipped tasks count as finished, so it runs once the branch taken has finished, or right after the condition when that branch is empty. The one exception is a branch task that itself declares `dependsOn` that following task: the declared order is kept, and the following task does not wait for it.

```json
[
  { "id": "check", "type": "condition", "conditions": [{ "field": "${trigger.data.amount}", "operator": "gte", "value": 500 }],
    "onTrue": ["big-alert", "big-thanks"], "onFalse": ["small-thanks"] },
  { "id": "big-alert", "type": "log", "dependsOn": ["check"], "parameters": { "message": "big alert" } },
  { "id": "big-thanks", "type": "log", "dependsOn": ["big-alert"], "parameters": { "message": "big thanks" } },
  { "id": "small-thanks", "type": "log", "dependsOn": ["check"], "parameters": { "message": "small thanks" } },
  { "id": "log-it", "type": "log", "dependsOn": ["check"], "parameters": { "message": "after the branch" } }
]
```

`log-it` depends only on `check`, but runs after `big-alert` and `big-thanks` (or after `small-thanks`), never alongside them.

A condition listing an unknown task, or listing itself, is refused when the run starts, as is a condition that would have to run after its own branch.

The condition task itself always succeeds (unless evaluation throws an error). It exports:

| Export | Type | Description |
|--------|------|-------------|
| `result` | `boolean` | The evaluation result |

---

## wait

Pauses workflow execution until a matching event arrives or a timeout expires, or for a fixed time. Supports single-event, aggregation and delay modes.

### Single Event Wait

Waits for one matching event:

```json
{
  "id": "wait-for-follow",
  "type": "wait",
  "wait": {
    "type": "event",
    "event": "follow.received",
    "conditions": [
      { "field": "${event.data.userName}", "operator": "ne", "value": "" }
    ],
    "timeout": "5m",
    "onTimeout": "continue"
  }
}
```

A wait's `conditions` see only the event being considered, as `${event.data.X}`, `${event.type}` and `${event.id}`; `trigger` and task exports are not available to them. See [Wait conditions](./schema.md#wait-conditions).

### Aggregation Wait

Collects multiple events and checks a threshold:

```json
{
  "id": "wait-for-bits",
  "type": "wait",
  "wait": {
    "type": "aggregation",
    "event": "bits.cheered",
    "aggregation": {
      "strategy": "sum",
      "field": "data.amount",
      "threshold": 1000,
      "timeWindow": "10m"
    },
    "timeout": "30m",
    "onTimeout": "fail"
  }
}
```

### Delay

Pauses for a fixed time, then continues. "On raid, wait 10 seconds, then shout out" is a delay between the trigger and the shoutout:

```json
{
  "id": "settle",
  "type": "wait",
  "wait": {
    "type": "delay",
    "durationMs": 10000
  }
}
```

`durationMs` is required and must be a whole number from `1` to `86400000` (24 hours). A delay takes no `event`, `conditions`, `aggregation`, `timeout` or `onTimeout`; a workflow that sets any of them on a delay is refused when it is saved, as is one whose `durationMs` is out of range. A delay always succeeds, and events arriving while it runs do not end it early.

### Timeouts

An event or aggregation wait without a `timeout` waits for its event however long that takes; a run started by `stream.started` can wait for `stream.ended`.

With a `timeout`, the wait ends when it passes even if no event ever arrives: the engine arms a timer when the run pauses and cancels it when the wait is satisfied. What happens next follows `onTimeout`: `"fail"` (the default) fails the task and the run; `"continue"` marks the task successful with `timedOut: true` and runs the next task. If an event and the timeout land at the same moment, exactly one of them settles the wait.

`timeout` is a duration string such as `"30s"`, `"2m"` or `"1h30m"`, at least one second. A number is refused: it would be read as nanoseconds.

A `timeout` was accepted but not enforced by engines before this behaviour was introduced, so a workflow saved then that names one will now time out where it used to keep waiting.

A wait's own guard `condition`, if it has one, is evaluated again when the run resumes at the wait.

Paused waits and delays live in the engine's memory. A run paused when the engine stops is not resumed when it starts again.

### Aggregation Strategies

| Strategy | Description | `field` Required |
|----------|-------------|------------------|
| `count` | Counts matching events until `threshold` is reached | No |
| `sum` | Sums the numeric value at `field` across events until `threshold` | Yes |
| `threshold` | Satisfied when a single event's `field` value meets `threshold` | Yes |

`field` is a plain dot path rooted at the event, as in `data.amount`; only the
payload is reachable. With no `field` set, `sum` and `threshold` read `data.amount`
and then `data.value`. An event whose value is missing or not a number is logged as
an error and not counted, rather than contributing a default, so a `sum` that cannot
find its number is reported instead of quietly behaving like a `count`; the wait
keeps waiting for events that carry one.

Every strategy keeps both `count` and `sum` current, whichever one decides the
wait, so a `threshold` wait can still report how many events it saw and their
total. A `count` needs no number: an event it cannot read one from still counts
and adds nothing to `sum`.

Wait tasks export aggregation results for downstream tasks:

| Export | Type | Description |
|--------|------|-------------|
| `satisfied` | `boolean` | Whether the wait's event (or aggregation threshold) arrived. `true` for a delay that ran its course |
| `timedOut` | `boolean` | Whether the wait ended at its timeout |
| `count` | `number` | Events counted (aggregation waits, every strategy) |
| `sum` | `number` | Running total of the events' numbers (aggregation waits, every strategy) |
| `events` | `Event[]` | All received events |
| `lastEvent` | `Event` | The most recent received event, when there is one |
| `data` | `object` | `lastEvent`'s data. Empty when the wait ended without an event, and then any field read from it, such as `${pause.data.user}`, resolves to empty instead of failing |

---

## workflow

Executes another registered workflow as a sub-workflow. The parent can optionally wait for the sub-workflow to complete.

```json
{
  "id": "run-reward",
  "type": "workflow",
  "workflow": {
    "workflowId": "grant-reward",
    "waitUntilCompletion": true,
    "eventData": {
      "userId": "${trigger.data.userId}"
    },
    "timeout": "2m"
  }
}
```

The `workflow` config can alternatively be specified entirely through `parameters`:

```json
{
  "id": "run-reward",
  "type": "workflow",
  "parameters": {
    "workflowId": "grant-reward",
    "waitUntilCompletion": true,
    "eventData": {
      "userId": "${trigger.data.userId}"
    }
  }
}
```

When `waitUntilCompletion` is `true`, the task exports sub-workflow results:

| Export | Type | Description |
|--------|------|-------------|
| `executionId` | `string` | Sub-workflow execution UUID |
| `completed` | `boolean` | Whether the sub-workflow finished |
| `result` | `object` | Sub-workflow variables (when completed) |
| `variables` | `object` | Alias for `result` |

When `waitUntilCompletion` is `false`, only `executionId` and `completed: false` are exported.
