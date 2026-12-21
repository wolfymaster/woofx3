# Engine-internal subjects

The subjects the Go services publish and consume: widget and alert delivery, the db outbox, user pages, workflow and module events.

## Go — Widget & Alert Subjects

The scene manager takes alert intents from the workflow engine and answers the operator's alert queue controls over NATS request/reply:

| Subject | Direction | Payload | Pattern |
|---------|-----------|---------|---------|
| `engine.alert.enqueue` | workflow → sceneManager | `AlertEnvelope` JSON: `{ id, parameters, event, rowId }` (`rowId` absent when the alert log row could not be recorded) | publish/subscribe |
| `engine.widget_queue.skip` | api → sceneManager | `{}`; reply `{ ok, skipped, reason? }` | NATS request/reply |
| `engine.widget_queue.clear` | api → sceneManager | `{}`; reply `{ ok, cleared, reason? }` | NATS request/reply |
| `engine.widget_queue.replay` | api → sceneManager | `{ id }` (alert row id); reply `{ ok, replayEnvelopeId?, reason? }` | NATS request/reply |

See [Widget status reports](../../services/scene-manager/widget-events.md) for the report shape, queue semantics, and host API contract, and [Skip, clear and replay](../../services/scene-manager/widget-events.md#skip-clear-and-replay) for the `widget.queue.*` requests.

## Go — DB-Outbox Subjects (engine → api)

The api/ boundary projects db-proxy outbox events to outbound HTTPS webhooks. Every db.proxy CRUD operation publishes a CloudEvent on `db.{entity_snake}.{operation}`. The api subscribes to the wildcards and forwards typed events to the registered callback URL. This used to be centralized in `api/src/api.ts`; since the `api.ts` → per-domain module split, each entity type wires its own outbox subscription — see `api/src/alert-emitter.ts` (alerts), `api/src/overlay-token-handlers.ts` (overlay tokens), `api/src/module-event-handlers.ts` (modules), `api/src/storage-change-emitter.ts` (module storage), all wired up in `api/src/server.ts`, plus `shared/clients/typescript/api/webhooks.ts` for the event shapes.

Alert-related outbox subjects:

| Subject (wildcard) | Fired when | Webhook event |
|---------------------|------------|----------------|
| `db.alert.created` | streamware records a fresh alert envelope (`db.createAlert`) | `ALERT_RECORDED` |
| `db.alert.updated` | the lifecycle of the newest alert row for an envelope moves forward (`dispatched` / `playing` / `completed` / `failed` / `timed_out` / `skipped` / `replayed`); a refused transition publishes nothing | `ALERT_PLAYING` / `ALERT_COMPLETED` / `ALERT_FAILED` / `ALERT_TIMED_OUT` / `ALERT_SKIPPED` / `ALERT_REPLAYED` (chosen by `alert.status`); `dispatched` has no webhook |
| `db.alert.deleted` | an alert row is deleted; its snapshot carries the version after the row's last write | none |
| `db.widget_status.updated` | streamware upserts a non-alert widget event (`db.upsertWidgetStatus`) | `WIDGET_STATUS_CHANGED` |

Every alert snapshot carries the row's `version`, which the database increments with each write it publishes. The db proxy alone enforces the lifecycle rule; a receiver keeps the snapshot with the highest version of each row and does not re-check it.

The full set of webhook event types is defined in `shared/clients/typescript/api/webhooks.ts`. Each one also reaches clients subscribed to the engine event stream; see [Engine callbacks](../../services/api/engine-callbacks.md).

## Go — User Page Subjects

`SubjectUserPageFormSubmitted` (`userpage.form.submitted`) fires when a form submission from a public user page is recorded. See [User page forms](../../services/api/user-page-forms.md#the-trigger).

## Go — Workflow Subjects

The Go shared package defines NATS subjects for workflow-related events:

```go
// shared/common/golang/cloudevents/subjects.go
const (
    SubjectWorkflowChange  Subject = "workflow.change"
    SubjectWorkflowAdd     Subject = "workflow.change.add"
    SubjectWorkflowUpdate  Subject = "workflow.change.update"
    SubjectWorkflowDelete  Subject = "workflow.change.delete"
    SubjectWorkflowExecute Subject = "workflow.run.start"

    SubjectWorkflowHealthSnapshot Subject = "workflow.health.reported"
    SubjectWorkflowHealthChanged  Subject = "workflow.health.changed"
    SubjectWorkflowHealthGet      Subject = "workflow.health.get"
)
```

| Subject | Description |
|---------|-------------|
| `workflow.change` | A workflow definition changed (parent subject) |
| `workflow.change.add` | A new workflow was added |
| `workflow.change.update` | An existing workflow was updated |
| `workflow.change.delete` | A workflow was deleted |
| `workflow.run.start` | A workflow execution was triggered |
| `workflow.health.reported` | Every workflow in error, once the engine's first complete load finishes |
| `workflow.health.changed` | One workflow's health changed after the snapshot |
| `workflow.health.get` | Request/reply: the health of every workflow the engine has tried to load |

### Workflow health

Published by the workflow service with `source: "workflow"` (see
[Execution Model](../../services/workflow/execution.md#workflow-health)). Every message is built from
one entry shape:

```json
{ "workflowId": "wf-1", "status": "error", "reason": "task \"t1\": unknown action \"gone\"", "since": "2026-09-28T12:00:00Z" }
```

`status` is `"ok"` or `"error"`; `reason` is present only on an error; `since` is
RFC 3339 and marks when the current status and reason began.

`workflow.health.reported`, once per engine start, is authoritative: replace everything
with it; any workflow not listed is ok. Its `data`:

```json
{ "workflows": [ { "workflowId": "wf-1", "status": "error", "reason": "...", "since": "..." } ], "at": "2026-09-28T12:00:00Z" }
```

`workflow.health.changed` carries one entry as its `data`, for each change after the
snapshot. Apply it on top of the snapshot; for one workflow, keep the later `since`.

A request on `workflow.health.get` (any body) is answered with every tracked entry, ok
included. `loaded` is false until the first complete load, when the list is partial and
must not replace anything:

```json
{ "loaded": true, "at": "2026-09-28T12:00:00Z", "workflows": [ { "workflowId": "wf-1", "status": "ok", "since": "..." } ] }
```

The api forwards both events to registered clients as webhooks:
`workflow.health.reported` (`WorkflowHealthSnapshotEvent`: `{ type, workflows, at }`,
errors only) and `workflow.health.changed` (`WorkflowHealthChangedEvent`: the entry plus
`type`). It also sends a snapshot webhook of its own, built from `workflow.health.get`,
when it starts and whenever its bus connection comes back. It serves the request as the
`getWorkflowHealth()` RPC.

---

## Go -- Module Subjects

### Module resource-instance lifecycle

Runtime-created instances of module-declared kinds (counters, future timers/polls/etc. — see [`docs/contracts/module-manifest/index.md` § Runtime resource instances](../../services/barkloader/resources.md#runtime-resource-instances)). The db-proxy emits these on the standard `db.{entity_snake}.{operation}` outbox shape; the api/ service forwards them to the registered Convex webhook.

```go
// shared/common/golang/cloudevents/subjects.go
const (
    SubjectModuleResourceInstanceCreated         Subject = "module.resource.instance.created"
    SubjectModuleResourceInstanceDeleted         Subject = "module.resource.instance.deleted"
    SubjectDbModuleResourceInstanceCreatedPattern Subject = "db.module_resource_instance.created"
    SubjectDbModuleResourceInstanceDeletedPattern Subject = "db.module_resource_instance.deleted"
)
```

| Subject (wildcard) | Fired when | Payload |
|---------------------|------------|---------|
| `db.module_resource_instance.created` | A module function calls `ctx.resources.create()` (db-proxy persists the row before publishing). | `{ id, module_id, module_name, kind, instance_id, display_name, canonical_id }` |
| `db.module_resource_instance.deleted` | A module function calls `ctx.resources.delete()`, or a future cascade path runs. | Same shape as above. |
