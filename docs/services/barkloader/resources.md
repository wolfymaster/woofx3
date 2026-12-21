# Module resource instances

How Barkloader creates, reads and removes the runtime instances of a resource kind that a module declares in its [manifest](../../contracts/module-manifest/resources-and-settings.md).

## Runtime resource instances

Resource instances are runtime-created rows that record one specific instance of a declared kind — for example, a `death_count` counter or a `goal_progress` counter, both of kind `counter` declared by the bundled `woofx3` module. Instances live in the `module_resource_instances` table; the owning module owns the underlying value (in module storage).

A kind's `schema` is its create-instance form. Whatever that form produced — a counter's lifetime and starting value, say — is kept on the instance as its **settings**: a JSON object the engine stores verbatim and never interprets. The owning module reads it back with `ctx.resources.get`.

Settings can be changed afterwards (`updateResourceInstance`), along with the display name. Identity — module, kind and instance id — never changes, so everything holding the canonical id keeps working. A setting that describes how a value is *stored*, such as a counter's lifetime, applies from the module's next write, since the engine does not know which stored keys a setting governs.

### Lifecycle

| Step | API | Owner |
|------|-----|--------|
| Module declares it provides a kind | `manifest.resources[].kind` | Module manifest |
| User triggers instance creation (UI, chat command, etc.) | `createResourceInstance(...)` engine RPC, or `ctx.resources.create(kind, instanceId, displayName, settings?)` | Dashboard / module function |
| Engine persists the row + emits NATS event | `module.ModuleService/CreateResourceInstance` | DB proxy |
| Other parts of the system reference the instance | `resource_ref(resourceKind=...)` ConfigField → canonical id | UI / workflow editor |
| Owning function performs work using the canonical id | `ctx.event.parameters.target` | Module function |
| User triggers instance deletion | `ctx.resources.delete(canonicalId)` | Module function |
| Engine cascades on module uninstall | FK `module_resource_instances.module_id → modules.id ON DELETE CASCADE` | DB |

The owning module's storage is the source of truth for instance values. The engine's row is identity plus the settings the instance was created with (id, kind, instanceId, displayName, settings).

### `ctx.resources` surface

Available in both QuickJS and Lua function runtimes:

| Call | Returns | Notes |
|------|---------|-------|
| `ctx.resources.create(kind, instanceId, displayName?, settings?)` | `{ canonical_id, module_name, kind, instance_id, display_name, settings }` | The owning module is implicit (taken from the function's canonical path). `settings` must be an object. |
| `ctx.resources.get(canonicalId)` | the same shape, or `null` | How a function reads the settings of the instance it was asked to act on. `null` when nothing has the id — a workflow can name an instance deleted after it was configured. Throws for an instance another module owns, unless the streamer linked it to this module (see [Which instances a module reaches](#which-instances-a-module-reaches)). |
| `ctx.resources.delete(canonicalId)` | `void` | Idempotent from the caller's perspective when the row exists; surfaces an error if it doesn't. Also cancels every [deadline](./../../contracts/module-manifest/tasks-and-deadlines.md#deadlines-deadlines) entry keyed by `canonicalId`. Throws for an instance another module owns, linked or not. |
| `ctx.resources.list(kind)` | an array of the same shape | A bare `kind` returns the calling module's own instances of that kind; `module:kind` returns that module's instances the calling module may read: all of them for its own module, only the linked ones for another. |
| `ctx.resources.run(canonicalId, verb, params?)` | what the action returns | Runs the providing module's `{kind}.{verb}` action on the instance — `ctx.resources.run(timer, "add", { seconds: 60 })` runs `woofx3:action:timer.add` with `target` set to `timer`. See below. |
| `ctx.resources.compareAndSetSetting(canonicalId, key, expected, value)` | `{ swapped, current }` | Writes `settings[key] = value` on an instance this module owns, only while `settings[key]` still holds `expected`, compared by meaning (key order, `1` vs `1.0`, `[]` vs `{}`). `null`/`undefined` (`nil` in Lua) matches a key the instance does not hold, which is how a schema field the streamer never saved reads. `current` is the setting as it reads now, `null` when absent. A swap is announced as an instance update (`db.module.resource.instance.updated`), the same as a streamer's edit, so the dashboard and `resource:<canonicalId>` readers refresh. Throws for an instance another module owns, one that does not exist, or a value JSON cannot hold. See [List settings](./../../contracts/module-manifest/resources-and-settings.md#list-settings). |

#### Which instances a module reaches

A module **writes** only the instances it owns: `delete` and
`compareAndSetSetting` need the first segment of the canonical id to be the
calling module. It **reads** (`get`, `list`, `run`) the instances it owns, and the
ones the streamer linked to it: the value of one of its
[`resource_ref` settings](./../../contracts/module-manifest/resources-and-settings.md#linking-a-resource). Module code cannot write a
`resource_ref` setting (`ctx.module.setSetting` and `compareAndSetSetting` refuse
it), and a canonical id held in any other setting is not a link, so at run time a
link is either the streamer's pick or what the module's manifest `create` set at
install (which can reuse an instance that already exists). The rule lives in
`barkloader/lib_sandbox/src/resource_access.rs`.

`ctx.resources.run` is how a module drives a resource another module provides. The
action runs as the providing module — its function, its storage, the events it
announces — on the caller's thread, within the caller's time. Before running it the
engine checks that:

- the instance belongs to the calling module, or one of the calling module's
  `resource_ref` settings holds its canonical id: the streamer
  [linked it](./../../contracts/module-manifest/resources-and-settings.md#linking-a-resource);
- it exists and is of the kind its id names;
- the providing module declares `{kind}.{verb}` as a `type: "function"` action;
- the calling module declares every permission the providing module does, since the
  action runs with them.

Runs may nest (an action that runs another), up to four deep; deeper is refused as a
loop. A failure throws, carrying the reason from wherever in the chain it happened.

**Where an instance's value lives:** at `state:<canonicalId>` in the owning module's storage (e.g. `state:woofx3:counter:death_count`). This is the contract, not a suggestion: the engine's `getResourceValues` reads it, and the dashboard's value mirror keys on it, so a kind that stores its value anywhere else shows nothing on its first-party page.

The bundled `woofx3` module's kinds store these values, which is what a widget or page showing one reads:

| Kind | Value at `state:<canonicalId>` | No value stored means |
|------|--------------------------------|-----------------------|
| `counter` | `{ "value": <number>, "reached": { "<goal>": <epoch ms> } }`. `reached` records when each of the counter's goals was first reached, which is what decides whether reaching one again is the first time. A counter written before counters carried goals holds a bare number and still reads. Its goals are a `list` setting of `{ value, name }` rows, the name optional; goals set up before they had names are a comma-separated string of numbers, which still reads. | Its `initialValue` setting, no goal reached. |
| `timer` | `{ "running": true, "endsAt": <epoch ms> }` while counting down; `{ "running": false, "remainingMs": <ms> }` while stopped. A running timer is never rewritten as it ticks, so time left is `max(0, endsAt - now)`. | Stopped at its `duration` setting. |
| `queue` | An array of strings, first in line first. | Empty. |
| `form` | Nothing: a form is only its settings. Submissions arrive as [`userpage.form.submitted`](../api/user-page-forms.md). | Always. |
| `schedule` | `{ "running": true, "nextAt": <epoch ms>, "intervalMs": <ms>, "lastFiredAt": <epoch ms or null> }` while running; `{ "running": false, "lastFiredAt": <epoch ms or null> }` while stopped. A running schedule is only rewritten when it runs or its interval is edited. | Stopped, never run. |

Each kind also declares eventbus triggers, announced by its functions through
[`ctx.result`](./sandbox.md#ctx-result), so a workflow — and the dashboard's resource
pages, which edit those workflows — can act on a change however it was made. Every
trigger carries a `resource_ref` field bound to the event's `target`, which narrows a
workflow to one instance.

| Event | Announced when |
|-------|----------------|
| `counter.changed` | Any counter action moves the number. |
| `timer.started` | A timer goes from standing still to counting down. |
| `timer.paused` | Pause stops a timer that was counting down. |
| `timer.ended` | A running timer reaches zero. Every change that leaves a timer running arms the module's `timer_end` [deadline](./../../contracts/module-manifest/tasks-and-deadlines.md#deadlines-deadlines) for its `endsAt`, and the firing stops the timer and announces it. The `timer_reconcile` task (on load, then once a minute) ends any timer that ran out while the engine was down or whose deadline was not armed. Starting a timer from its ended workflow makes it repeat. |
| `queue.added` | An entry joins a queue, including by `queue.move`. |
| `queue.advanced` | The entry at the front of a queue is taken. |
| `schedule.fired` | A running schedule comes due. Starting a schedule arms the module's `schedule_due` [deadline](./../../contracts/module-manifest/tasks-and-deadlines.md#deadlines-deadlines) one interval out, and each firing announces the run and arms the next one on the same grid, so a slow workflow never makes it drift. The `schedule_reconcile` task (on load, then once a minute) arms what a restart dropped and applies an edited interval. A run more than an interval late, such as one that came due while the engine was off, is skipped rather than announced, and so is a run while the stream is offline unless the schedule's `runWhileOffline` setting is on. Workflows on this trigger are how a schedule does anything: any action can run on its interval. |
| `goal.reached` | A change carries a counter from below one of its goals to at or above it. Climbing further past that goal announces nothing more, and one change crossing several goals announces each. Reaching a goal again after dropping below it announces again only when the counter's `announceEveryTime` setting is on; `first` on the event says which crossing this was, and `goalName` carries the goal's name, or `""` when it has none. A counter with no goals announces none. |

**Storage is per module.** Every key a function reads or writes belongs to its own module — the store addresses a value by module and key — so two modules using the same key hold two separate values. Update a value from its previous one with `ctx.storage.compareAndSet(key, expected, value, options?)`, which writes only if the key still holds `expected` (or nothing, for `null`) and otherwise returns `{ swapped: false, current }` to retry from. A `get` followed by a `set` loses one of two concurrent updates.

### NATS subjects

Lifecycle events fire on the db-proxy outbox using the standard `db.{entityType}.{operation}.{appId}` shape:

| Subject (wildcard) | Fired when | CloudEvent `type` |
|---------------------|------------|--------------------|
| `db.module_resource_instance.created` | Module function calls `ctx.resources.create()` | `module.resource.instance.created` |
| `db.module_resource_instance.deleted` | Module function calls `ctx.resources.delete()`, or FK cascade from module uninstall | `module.resource.instance.deleted` |

The api/ service forwards both to the registered Convex webhook as `ModuleResourceInstanceCreatedEvent` / `ModuleResourceInstanceDeletedEvent` (see `shared/clients/typescript/api/webhooks.ts`).

### Uninstall behavior

`run_delete_resolved` calls `ListResourceInstancesByModule` after the existing `CheckModuleResourceUsage` check. If the module owns any instances, uninstall is **refused** and the existing in-use error path surfaces them with `resource_type` set to `instance:<kind>` (so the UI can render an instance-specific affordance — "delete this counter first"). FK cascade is reserved for the case where a module is being removed by an out-of-band path that doesn't go through `run_delete_resolved`.
