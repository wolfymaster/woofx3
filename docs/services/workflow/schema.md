# Workflow Schema

Workflow definitions can be provided as JSON or YAML. This page documents every property in the schema.

## WorkflowDefinition

The root object of a workflow definition.

```json
{
  "id": "my-workflow",
  "name": "My Workflow",
  "description": "Optional description",
  "trigger": { ... },
  "tasks": [ ... ],
  "options": { ... }
}
```

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| `id` | `string` | Yes | Unique identifier for the workflow. Used for registration, lookups, and sub-workflow references. |
| `name` | `string` | Yes | Human-readable display name. |
| `description` | `string` | No | Optional description of what the workflow does. |
| `trigger` | [TriggerConfig](#triggerconfig) | Yes | Defines what event starts this workflow. |
| `tasks` | [TaskDefinition[]](#taskdefinition) | Yes | Ordered list of tasks to execute. Must contain at least one task. |
| `options` | [WorkflowOptions](#workflowoptions) | No | Global workflow settings like timeout and concurrency. |

---

## TriggerConfig

Defines the event that starts a workflow execution.

```json
{
  "$ref": "twitch_platform:trigger:channel_cheer",
  "type": "event",
  "event": "bits.cheered",
  "conditions": [
    { "field": "${trigger.data.amount}", "operator": "gte", "value": 100 }
  ]
}
```

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| `$ref` | `string` | No | Canonical id of the trigger declaration this workflow references (see [Canonical IDs and References](../../contracts/module-manifest/index.md#canonical-ids-and-references)). Recorded in `resource_references` so the system knows which trigger declaration — and which module — this workflow depends on. The engine **ignores `$ref` at execution time**; subscription is driven by `event`. Module-bundled workflows populate `$ref` automatically; UI-created workflows should populate it from the user's trigger selection so module deletion can detect the dependency. |
| `type` | `string` | Yes | Trigger type: `"event"` (subscribes to `event`), `"schedule"` (fires on the cron expression in `schedule`), or `"command"`. A `"command"` trigger belongs to the workflow a chat command runs: nothing subscribes it, and only its command starts it, by id, once the command has matched and passed its checks, so the `command.<slug>.invoked` event the same invocation announces cannot run it a second time. Its `event` is that `command.<slug>.invoked`, the event the run reads as `${trigger...}`; a run asked for with any other event type is refused. Only the command writes such a workflow: the workflow api and db-proxy refuse to create one, or to change, toggle or delete a command's workflow. See [How a command runs its steps](../api/chat-commands.md#how-a-command-runs-its-steps). |
| `event` | `string` | Yes | NATS subject to subscribe to. Uses dot notation (e.g., `bits.cheered`). Supports NATS-style wildcards (`*` for one token, `>` for the remaining tail). Same value lives on the underlying trigger row's `event` column. A `webhook.*` subject is a webhook trigger's reserved placeholder: nothing publishes it, and a workflow cannot bind to it — bind to the event its handler returns. |
| `conditions` | [ConditionConfig[]](#conditionconfig) | No | Optional conditions evaluated against the matching event payload before the workflow starts. All conditions are evaluated with AND logic; if any returns false the workflow does not run. The same `${trigger.data.X}` expression syntax used in step conditions is available here. If omitted, any event matching `event` triggers the workflow. |
| `maxEventAge` | `string` | No | Replaces the default [freshness window](./execution.md#event-freshness) for this trigger: an ISO 8601 duration such as `PT5M`, or `never` to accept events of any age. Empty or absent keeps the default. Garbage, zero and negative values are refused when the workflow is saved. |
| `order` | `integer` | No | Puts the workflow in line with the other workflows on the same event that set an `order`. For each event they run one at a time, lowest `order` first and by workflow id among equals, each starting once the one before it settles or pauses at a wait. A workflow that sets no `order` runs as soon as the event arrives, alongside everything else. Only an `event` trigger is ordered: a `command` trigger's workflow is run by its command, not dispatched by the event, so `order` on it has no effect. See [Ordered workflows](./execution.md#ordered-workflows). |

> **Why `$ref` and `event` are both present.** `event` is execution data — the actual NATS subject the workflow engine subscribes to, baked into the workflow at create time so the engine never needs a runtime lookup. `$ref` is reference metadata — the canonical id of the trigger declaration that owns that event, used only by the reference graph (in-use checks, upgrade tracking, "what depends on this module"). They live together in the same JSON object because they describe the same trigger from two different angles, but neither is derived from the other; both are populated at workflow create time.

---

## TaskDefinition

A single unit of work within a workflow. Tasks execute in dependency order determined by `dependsOn` relationships.

```json
{
  "id": "send-message",
  "type": "action",
  "action": "function",
  "function": "twitch_platform:function:sendChatMessage",
  "$ref": "twitch_platform:action:send_chat_message",
  "dependsOn": ["check-amount"],
  "parameters": {
    "message": "Thank you ${trigger.data.userName}!"
  },
  "exports": {
    "messageId": "result.id"
  },
  "onError": "continue",
  "timeout": "30s"
}
```

### Core Properties

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| `id` | `string` | Yes | Unique identifier within the workflow. Referenced by `dependsOn`, `onTrue`, and `onFalse` in other tasks. |
| `type` | `string` | Yes | Task type. One of: `action`, `log`, `wait`, `condition`, `workflow`. See [Task Types](./tasks.md). |
| `action` | `string` | Yes (when `type` is `"action"`) | Registered action handler name: `function`, `alert`, `command.run`, `chat.reply`, `scene.widget.visibility`, `database.insert`, `database.update`, `database.get` or `print` (see [Built-in Actions](./tasks.md#built-in-actions)). A step instantiating a module's `function` action uses `function`; one instantiating a `native` action uses that action's `handler`. |
| `function` | `string` | Yes (when `action` is `"function"`) | Canonical id of the function this step invokes (e.g. `twitch_platform:function:play_alert`). Top-level handler config — same shape as `wait` and `workflow` configs sit at the top level for their step types. The `function` action handler reads it at runtime and dispatches to the barkloader sandbox without any DB lookup. |
| `$ref` | `string` | No | Canonical id of the source action declaration this step instantiates (e.g. `twitch_platform:action:play_alert`). Recorded in `resource_references` for ownership tracking and the in-use check. The engine **ignores `$ref` at execution time** — dispatch is driven by `action` + `function`. Module-bundled workflows populate `$ref` automatically; UI-created workflows should populate it from the user's action selection. |
| `dependsOn` | `string[]` | No | List of task IDs that must complete before this task runs. The engine builds a directed acyclic graph from these relationships, plus the orderings a `condition`'s branches imply, and executes tasks in topological order, ties going to the task declared first. |
| `parameters` | `map<string, any>` | Yes | Task-specific inputs passed to the handler. For `function` actions the entire object is forwarded as a single argument to the sandboxed function. All string values support [expression resolution](#expression-syntax). |
| `exports` | `map<string, string>` | No | Extracts values from the task result and makes them available to downstream tasks. Keys are the export names, values are dot-notation paths into the task's result data. |
| `onError` | `string` | No | Error handling strategy. `"fail"` (default) stops the workflow. `"continue"` marks the task as failed but continues execution. |
| `timeout` | [Duration](#duration) | No | Maximum time the task is allowed to run before being considered failed. |
| `disabled` | `boolean` | No | Switches the task off without removing it. A disabled `condition` resolves as false without evaluating; any other disabled task is skipped. See [Disabling a task](./tasks.md#disabling-a-task). |

### Condition Properties

These properties control conditional execution. For non-`condition` type tasks, conditions act as **guards** -- the task is skipped if the condition evaluates to false. For `condition` type tasks, conditions control **branching** via `onTrue`/`onFalse`.

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| `condition` | [ConditionConfig](#conditionconfig) | No | Single condition (backward compatible). Evaluated before the task runs. |
| `conditions` | [ConditionConfig[]](#conditionconfig) | No | Multiple conditions. Combined using `conditionLogic`. |
| `conditionLogic` | `string` | No | How multiple conditions are combined. `"and"` (default) requires all conditions to be true. `"or"` requires at least one. |
| `onTrue` | `string[]` | No | Task IDs to execute when the condition is **true**. Only used with `type: "condition"`. Tasks listed in `onFalse` are skipped, along with everything under any condition among them. Listed tasks always run after the condition. See [condition](./tasks.md#condition). |
| `onFalse` | `string[]` | No | Task IDs to execute when the condition is **false**. Only used with `type: "condition"`. Tasks listed in `onTrue` are skipped, along with everything under any condition among them. Listed tasks always run after the condition. |

### Special Type Properties

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| `wait` | [WaitConfig](#waitconfig) | No | Configuration for `wait` type tasks. Defines what event to wait for and optional aggregation. |
| `workflow` | [WorkflowConfig](#workflowconfig) | No | Configuration for `workflow` type tasks. Defines which sub-workflow to execute. |

---

## ConditionConfig

A single condition that compares a field value against an expected value using an operator.

```json
{
  "field": "${trigger.data.amount}",
  "operator": "gte",
  "value": 500
}
```

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| `field` | `string` | Yes | The value to test. Supports [expression syntax](#expression-syntax) (e.g., `${trigger.data.amount}`). |
| `operator` | `string` | Yes | Comparison operator. See [Operators](#operators). |
| `value` | `any` | Yes | The expected value to compare against. Type depends on the operator. A string supports expression syntax, and so does each item of a list (an `in` item, a `between` bound). |

### Operators

| Operator | Aliases | Description | Value Type |
|----------|---------|-------------|------------|
| `eq` | `==`, `equals` | Equal (numeric or string comparison) | `any` |
| `ne` | `!=`, `not_equals` | Not equal | `any` |
| `gt` | `>` | Greater than | `number` |
| `gte` | `>=` | Greater than or equal | `number` |
| `lt` | `<` | Less than | `number` |
| `lte` | `<=` | Less than or equal | `number` |
| `contains` | | String contains substring | `string` |
| `starts_with` | | String starts with prefix | `string` |
| `ends_with` | | String ends with suffix | `string` |
| `in` | | Value exists in array | `any[]` |
| `not_in` | | Value does not exist in array | `any[]` |
| `exists` | | Field is not null/undefined | _(ignored)_ |
| `not_exists` | | Field is null/undefined | _(ignored)_ |
| `regex` | `matches` | Value matches regex pattern | `string` (regex) |
| `between` | `range` | Value is within inclusive range | `[min, max]` |

A null or missing field satisfies only `eq null`, `ne`, `in` a list holding `null`, `not_in` and `not_exists`; every other operator is false for it. A malformed `value` (an invalid `regex`, a `between` that is not `[min, max]`) is an error even when the field is null.

Each item of a list value is resolved on its own, so `"value": ["${trigger.data.low}", 1000]` bounds a `between` by a trigger field. An item that is exactly one `${…}` keeps its value's type, so a referenced number bound compares as a number; a reference to a list stays a single item and is not spliced into the list. An item naming a path that does not exist fails the condition, as a whole value does, and a `${viewer.*}` item the viewer has no value for is null. A `between` with a null bound is false.

Comparisons are numeric when both sides are numbers. A string is never converted to a number: `"100"` against `99` compares as text. Any other pair falls back to string comparison.

---

## WaitConfig

Configuration for `wait` type tasks. Pauses workflow execution until a matching event arrives or a timeout expires, or, for a `delay`, for a fixed time.

```json
{
  "type": "aggregation",
  "event": "bits.cheered",
  "conditions": [
    { "field": "${event.data.isAnonymous}", "operator": "eq", "value": false }
  ],
  "aggregation": {
    "strategy": "sum",
    "field": "data.amount",
    "threshold": 1000,
    "timeWindow": "5m"
  },
  "timeout": "10m",
  "onTimeout": "continue"
}
```

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| `type` | `string` | No | Wait type, `"event"` when omitted or empty. `"event"` waits for a single matching event. `"aggregation"` collects multiple events and checks an aggregation threshold. `"delay"` pauses for `durationMs` and then continues. |
| `event` | `string` | Yes, except for `delay` | Event type to wait for, matched exactly against each incoming event's `type`. |
| `conditions` | [ConditionConfig[]](#conditionconfig) | No | Conditions an incoming event must all match (AND) to be counted. Evaluated against the waited event only; see [Wait conditions](#wait-conditions). |
| `aggregation` | [AggregationConfig](#aggregationconfig) | No | Required when `type` is `"aggregation"`. Defines the aggregation strategy. |
| `timeout` | `string` | No | Maximum time to wait, as a duration string of at least `"1s"` (numbers are refused). If exceeded, behavior is determined by `onTimeout`. Without one, the wait lasts until its event arrives. |
| `onTimeout` | `string` | No | What happens when the timeout expires. `"continue"` marks the task as successful and proceeds. `"fail"` (default) fails the task and the workflow. |
| `durationMs` | `integer` | Only for `delay` | How long a delay pauses, in milliseconds, from `1` to `86400000` (24 hours). |

A `delay` takes only `type` and `durationMs`; setting `event`, `conditions`, `aggregation`, `timeout` or `onTimeout` on one is refused:

```json
{ "type": "delay", "durationMs": 10000 }
```

### Wait conditions

A wait's `conditions` are evaluated against the event being considered, not the run. The only [expression source](#sources) they can reference is `event`:

| Path | Description |
|------|-------------|
| `${event.id}` | Event id |
| `${event.type}` | Event type |
| `${event.source}` | Event source |
| `${event.time}` | Event timestamp |
| `${event.platform}` | Platform the event came from, such as `twitch`; empty when it came from none |
| `${event.data.X}` | Field `X` of the event payload |

`trigger`, task exports and `viewer` are not available. A condition that names them fails to resolve, so it never matches and the wait never sees a qualifying event. The waited event cannot be compared against a value from the trigger.

A condition whose `field` names a key the event does not carry also fails to resolve, so it is false for every operator, `not_exists` included.

---

## AggregationConfig

Defines how multiple events are aggregated in a `wait` task.

```json
{
  "strategy": "sum",
  "field": "data.amount",
  "threshold": 1000,
  "timeWindow": "5m"
}
```

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| `strategy` | `string` | Yes | Aggregation strategy. `"count"` is satisfied once the number of matching events reaches `threshold`. `"sum"` is satisfied once the running total of `field` reaches `threshold`. `"threshold"` is satisfied by the first single event whose `field` is at least `threshold`. Any other value, including a different case such as `"Count"`, is refused when the workflow is registered. |
| `field` | `string` | No | Plain dot path (no `${...}`) to the numeric field to aggregate, rooted at the event, as in `data.amount`. Only the payload is reachable, so it starts with `data.`. Used by `"sum"` and `"threshold"`; without it they read `data.amount` then `data.value`. An event whose value is missing or not a number is logged and not counted, and the wait keeps waiting: it is left out of the wait's `events` and never becomes its `lastEvent` or `data`. Every strategy adds the value to the exported `sum` and counts the event in `count`; a `"count"` still counts an event without a number and adds nothing to `sum`. |
| `threshold` | `number` | Yes | Target value. The wait is satisfied when the aggregated value reaches or exceeds this. |
| `timeWindow` | [Duration](#duration) | No | Time window for aggregation, measured from when the wait began; without one, the window ends at the wait's `timeout`. Events arriving after it are ignored; the window does not restart, so a wait whose threshold is not met inside it ends on `onTimeout`, or, with no `timeout`, never ends. |

---

## WorkflowConfig

Configuration for `workflow` type tasks. Executes another workflow as a sub-workflow.

```json
{
  "workflowId": "reward-sub-workflow",
  "waitUntilCompletion": true,
  "event": "custom.trigger.type",
  "eventData": {
    "userId": "${trigger.data.userId}",
    "amount": "${trigger.data.amount}"
  },
  "timeout": "2m"
}
```

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| `workflowId` | `string` | Yes | ID of the workflow to execute. Must be registered in the engine. Supports expression syntax. |
| `waitUntilCompletion` | `boolean` | No | If `true`, the parent workflow pauses until the sub-workflow completes. If `false` (default), the sub-workflow is fire-and-forget. |
| `event` | `string` | No | NATS subject for the trigger event sent to the sub-workflow. If omitted, uses the sub-workflow's own trigger event. Falls back to `"workflow.trigger"`. |
| `eventData` | `map<string, any>` | No | Data payload for the sub-workflow's trigger event. Supports expression syntax for passing data from the parent workflow. |
| `timeout` | [Duration](#duration) | No | Timeout when waiting for sub-workflow completion. Defaults to 5 minutes. Only relevant when `waitUntilCompletion` is `true`. |

---

## WorkflowOptions

Global settings for the workflow.

```json
{
  "timeout": "30m",
  "maxConcurrent": 5
}
```

| Property | Type | Required | Description |
|----------|------|----------|-------------|
| `timeout` | [Duration](#duration) | No | Maximum time the entire workflow is allowed to run. |
| `maxConcurrent` | `integer` | No | Maximum number of tasks that can execute concurrently. |

---

## Duration

Durations can be specified as either a Go duration string or a numeric value (nanoseconds).

**String format** (recommended):

| Unit | Suffix | Example |
|------|--------|---------|
| Nanoseconds | `ns` | `"500ns"` |
| Microseconds | `us` | `"100us"` |
| Milliseconds | `ms` | `"500ms"` |
| Seconds | `s` | `"30s"` |
| Minutes | `m` | `"5m"` |
| Hours | `h` | `"2h"` |

Combinations are supported: `"1h30m"`, `"5m30s"`.

**Numeric format**: Raw nanosecond count as a JSON number (e.g., `5000000000` for 5 seconds).

---

## Expression Syntax

All string values in task parameters, conditions, and workflow configs support template expressions using `${...}` syntax.

### Sources

| Source | Description | Example |
|--------|-------------|---------|
| `trigger` | The event that triggered the workflow | `${trigger.data.amount}`, `${trigger.type}`, `${trigger.id}` |
| `<taskId>` | Exported values from a completed task | `${check-amount.result}`, `${fetch-user.name}` |
| `viewer` | Facts of the viewer the triggering event is about; see [Viewer facts](../db/viewer-facts.md#facts-in-workflows-viewer) | `${viewer.user.messages}`, `${viewer.name}` |

There is no `env` source: a definition that references `${env.*}` is refused, with the path of the value, when it is saved and when the engine loads it. Keep API keys and tokens in [module settings](../../contracts/module-manifest/resources-and-settings.md#module-level-settings-settings), which the module's functions read.

### Path Navigation

Expressions support dot notation and array indexing:

```
${trigger.data.user.name}        // nested object access
${trigger.data.items[0]}         // array index
${trigger.data.items[0].name}    // combined
```

### Full vs Partial Expressions

- **Full expression**: `"${trigger.data.amount}"` -- resolves to the original type (number, object, etc.)
- **Partial expression**: `"User ${trigger.data.userName} cheered ${trigger.data.amount} bits"` -- always resolves to a string with interpolated values

### Trigger Event Fields

The `trigger` source exposes the full CloudEvents structure:

| Path | Type | Description |
|------|------|-------------|
| `trigger.id` | `string` | Event UUID |
| `trigger.type` | `string` | Event type (e.g., `bits.cheered`) |
| `trigger.source` | `string` | Event source (e.g., `twitch`) |
| `trigger.time` | `time` | Event timestamp |
| `trigger.data` | `object` | Event-specific payload |
| `trigger.data.*` | `any` | Fields within the payload (varies by event type) |
