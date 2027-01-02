# Workflow API

Workflow CRUD and execution is exposed through two API layers. The **DB Proxy** provides the canonical Twirp RPC interface used by internal services. The **API Server** wraps the DB Proxy with a UI-focused interface exposed via Cap'n Web RPC.

```
UI / WebSocket Client
    |
    v
API Server (Cap'n Web RPC)    <-- user-friendly, high-level
    |
    v
DB Proxy (Twirp RPC)          <-- canonical CRUD, protobuf schemas
    |
    v
PostgreSQL / SQLite
```

## DB Proxy (Twirp RPC)

**Transport:** HTTP POST with Protobuf or JSON payloads (Twirp protocol)
**Base path:** `/twirp/workflow.WorkflowService/`

All requests use `POST`. Set `Content-Type: application/json` for JSON payloads or `Content-Type: application/protobuf` for binary.

### Endpoints

| Method | Path | Description |
|--------|------|-------------|
| CreateWorkflow | `/twirp/workflow.WorkflowService/CreateWorkflow` | Create a new workflow definition |
| GetWorkflow | `/twirp/workflow.WorkflowService/GetWorkflow` | Get a workflow by ID |
| UpdateWorkflow | `/twirp/workflow.WorkflowService/UpdateWorkflow` | Update an existing workflow |
| DeleteWorkflow | `/twirp/workflow.WorkflowService/DeleteWorkflow` | Delete a workflow |
| ListWorkflows | `/twirp/workflow.WorkflowService/ListWorkflows` | List workflows with filtering and pagination |
| ExecuteWorkflow | `/twirp/workflow.WorkflowService/ExecuteWorkflow` | Trigger a workflow execution |
| GetWorkflowExecution | `/twirp/workflow.WorkflowService/GetWorkflowExecution` | Get execution status |
| ListWorkflowExecutions | `/twirp/workflow.WorkflowService/ListWorkflowExecutions` | List executions with filtering |
| CancelWorkflowExecution | `/twirp/workflow.WorkflowService/CancelWorkflowExecution` | Cancel a running execution |

### Schemas

#### Workflow

```json
{
  "id": "string",
  "name": "string",
  "description": "string",
  "createdBy": "string",
  "enabled": true,
  "steps": [WorkflowStep],
  "variables": { "key": "value" },
  "onSuccess": "string",
  "onFailure": "string",
  "maxRetries": 3,
  "timeoutSeconds": 300,
  "createdAt": "2026-01-15T10:30:00Z",
  "updatedAt": "2026-01-15T10:30:00Z"
}
```

#### WorkflowStep

```json
{
  "id": "string",
  "name": "string",
  "description": "string",
  "type": "command | http | condition | wait | action",
  "parameters": { "key": "value" },
  "onSuccess": "step-id",
  "onFailure": "step-id",
  "timeoutSeconds": 30,
  "retryAttempts": 2,
  "async": false,
  "outputs": { "varName": "expression" }
}
```

#### WorkflowExecution

```json
{
  "id": "string",
  "workflowId": "string",
  "status": "pending | running | completed | failed | cancelled",
  "startedBy": "string",
  "inputs": { "key": "value" },
  "outputs": { "key": "value" },
  "error": "string",
  "startedAt": "2026-01-15T10:30:00Z",
  "completedAt": "2026-01-15T10:31:00Z",
  "createdAt": "2026-01-15T10:30:00Z",
  "updatedAt": "2026-01-15T10:31:00Z",
  "steps": [ExecutionStep]
}
```

#### ExecutionStep

One row per attempt at a task. `inputsJson` is the parameters as resolved at run time, and
`outputsJson` the task's exports, both raw JSON.

```json
{
  "id": "string",
  "stepId": "string",
  "name": "string",
  "status": "pending | running | completed | failed | skipped",
  "attempt": 1,
  "stepIndex": 0,
  "error": "string",
  "inputsJson": "{\"text\":\"hi\"}",
  "outputsJson": "{\"sent\":true}",
  "startedAt": "2026-01-15T10:30:00Z",
  "completedAt": "2026-01-15T10:30:05Z",
  "durationMs": 5000,
  "createdAt": "2026-01-15T10:30:05Z",
  "updatedAt": "2026-01-15T10:30:05Z"
}
```

### Request / Response Examples

#### CreateWorkflow

**Request:**

```json
{
  "name": "Welcome New Follower",
  "description": "Plays a welcome animation when someone follows",
  "createdBy": "user-456",
  "enabled": true,
  "steps": [
    {
      "id": "step-1",
      "name": "Play Sound",
      "type": "action",
      "parameters": {
        "action": "playSound",
        "sound": "welcome.mp3"
      }
    },
    {
      "id": "step-2",
      "name": "Show Alert",
      "type": "command",
      "parameters": {
        "command": "obs.showSource",
        "source": "FollowAlert"
      },
      "onSuccess": "step-3"
    },
    {
      "id": "step-3",
      "name": "Hide Alert",
      "type": "command",
      "parameters": {
        "command": "obs.hideSource",
        "source": "FollowAlert"
      },
      "timeoutSeconds": 5
    }
  ],
  "variables": {
    "alertDuration": "5"
  },
  "maxRetries": 1,
  "timeoutSeconds": 30
}
```

**Response:**

```json
{
  "status": { "code": "OK", "message": "" },
  "workflow": {
    "id": "wf-789",
    "name": "Welcome New Follower",
    "description": "Plays a welcome animation when someone follows",
    "createdBy": "user-456",
    "enabled": true,
    "steps": [ ... ],
    "variables": { "alertDuration": "5" },
    "maxRetries": 1,
    "timeoutSeconds": 30,
    "createdAt": "2026-01-15T10:30:00Z",
    "updatedAt": "2026-01-15T10:30:00Z"
  }
}
```

#### GetWorkflow

**Request:**

```json
{ "id": "wf-789" }
```

**Response:** Same shape as `CreateWorkflow` response.

#### ListWorkflows

**Request:**

```json
{
  "includeDisabled": false,
  "page": 1,
  "pageSize": 20,
  "sortBy": "name",
  "sortDesc": false
}
```

**Response:**

```json
{
  "status": { "code": "OK", "message": "" },
  "workflows": [ ... ],
  "totalCount": 42,
  "page": 1,
  "pageSize": 20
}
```

#### ExecuteWorkflow

**Request:**

```json
{
  "workflowId": "wf-789",
  "startedBy": "user-456",
  "inputs": { "username": "wolfymaster" },
  "async": true,
  "correlationId": "evt-abc-123"
}
```

**Response:**

```json
{
  "status": { "code": "OK", "message": "" },
  "executionId": "exec-001",
  "async": true,
  "statusUrl": "/twirp/workflow.WorkflowService/GetWorkflowExecution",
  "outputs": {}
}
```

#### ListWorkflowExecutions

**Request:**

```json
{
  "workflowId": "wf-789",
  "status": "completed",
  "page": 1,
  "pageSize": 10,
  "sortBy": "started_at",
  "sortDesc": true
}
```

**Response:**

```json
{
  "status": { "code": "OK", "message": "" },
  "executions": [ ... ],
  "totalCount": 15,
  "page": 1,
  "pageSize": 10
}
```

#### CancelWorkflowExecution

**Request:**

```json
{
  "id": "exec-001",
  "reason": "User requested cancellation"
}
```

**Response:**

```json
{ "code": "OK", "message": "" }
```

## API Server (Cap'n Web RPC)

> **Design principle:** The engine API receives a single canonical `WorkflowDefinition`
> object (see [schema.md](./schema.md)) containing `name`, `trigger`, and `tasks`.
> UI-specific state such as visual layout (ReactFlow nodes/edges) is the responsibility
> of the calling UI and should be stored separately (e.g., in Convex for woofx3-ui).

> **Naming note:** The canonical runtime schema uses **`tasks`** (not `steps`). The DB
> Proxy layer documented above still exposes `steps` in its proto contract — the API
> server wraps that legacy field by serializing the canonical definition into
> `variables._definition` on write. Callers of the API server should always work in
> terms of the canonical `WorkflowDefinition` (with `tasks`); the `steps` field
> belongs only to the DB Proxy / execution history layer.

**Transport:** HTTP batch RPC (`POST /api`) or WebSocket (`ws://localhost:8080/api`)
**Protocol:** Cap'n Web -- methods are called by name with JSON arguments. Multiple calls can be batched in a single request.

These methods wrap the DB Proxy and provide a higher-level interface designed for UI consumption. The API server automatically scopes requests to the current application.

### Methods

#### createWorkflow

Creates a new workflow in the engine from a canonical `WorkflowDefinition`. The engine
mints the workflow `id`, so callers pass the definition without one. ReactFlow
`nodes`/`edges` are NOT part of this API — the UI persists visual layout separately.

**Signature:**

```typescript
createWorkflow(data: CreateWorkflowInput): Promise<WorkflowMutationResult>
```

**`CreateWorkflowInput`:**

| Name | Type | Required | Description |
|------|------|----------|-------------|
| `accountId` | string | yes | Application/account ID |
| `definition` | `Omit<WorkflowDefinition, "id">` | yes | Canonical definition — see [schema.md](./schema.md) for the full shape (`name`, `description?`, `trigger`, `tasks`, `options?`) |
| `correlationKey` | string | no | Round-trips back on the `workflow.created` webhook so the caller can match the echo to its originating request |

The definition is validated server-side against [`validateWorkflowDefinition`](../../../api/src/workflow/validate-definition.ts) before the DB write. Validation requires
a non-empty `name`, `trigger.type === "event"` with a non-empty `event` (or `"schedule"` with a
valid cron expression), a non-empty
`tasks[]` array with unique ids, and known operators/task types.

**Returns `WorkflowMutationResult`:**

```typescript
{
  id: string;                    // Engine-minted workflow id
  definition: WorkflowDefinition; // Echoes back the stored definition with id filled in
  isEnabled: boolean;            // Always false on create; enable via setWorkflowEnabled
}
```

A workflow created through this method is always stored disabled, and the input has no
field to change that, so nothing someone is authoring goes live before they switch it on.
A caller that installs a ready-made workflow it wants running (a config bundle, a starter
pack) creates it, then calls `setWorkflowEnabled(id, true)`. Workflows a module declares
are registered by the module install instead and are created enabled; see
[Workflow entry](../../contracts/module-manifest/actions-and-commands.md#workflow-entry-workflows).

The full workflow snapshot (with timestamps) also fires as a `workflow.created` webhook
to the registered callback URL.

---

#### updateWorkflow

Replaces an existing workflow's canonical definition. The `definition.id` in the body
must match the path `id`. Any legacy `_nodes`/`_edges`/`_steps`/`_trigger` variables
left over from earlier storage shapes are purged on update.

**Signature:**

```typescript
updateWorkflow(id: string, data: UpdateWorkflowInput): Promise<WorkflowMutationResult | null>
```

**`UpdateWorkflowInput`:**

| Name | Type | Required | Description |
|------|------|----------|-------------|
| `definition` | `WorkflowDefinition` | yes | Full canonical definition — its `id` must equal the path `id` |
| `correlationKey` | string | no | Round-trips back on the `workflow.updated` webhook |

**Returns:** `WorkflowMutationResult` with the updated definition, or `null` if no
workflow exists at `id`.

#### getAvailableWorkflows

Returns all enabled workflows with their most recent execution status.

**Parameters:** None

**Response:**

```json
{
  "workflows": [
    {
      "id": "wf-789",
      "name": "Welcome New Follower",
      "description": "Plays a welcome animation when someone follows",
      "enabled": true,
      "lastExecution": {
        "id": "exec-001",
        "status": "completed",
        "startedAt": "2026-01-15T10:30:00Z"
      }
    }
  ]
}
```

#### triggerWorkflowByName

Runs one workflow, matched by id first and then by case-insensitive name.

**Parameters:**

| Name | Type | Required | Description |
|------|------|----------|-------------|
| `workflowNameOrId` | string | yes | Id or name of the workflow to run |
| `parameters` | Record\<string, string\> | no | Inputs, visible as `${trigger.data.inputs}` when no sample data is given |
| `userId` | string | no | Provenance only |
| `triggerId` | string | no | Correlation id echoed onto the run's `workflow.run.*` events; minted when absent |
| `triggeredBy` | string | no | What started the run (`"test"`, `"dashboard"`, ...). A run whose origin is exactly `"dashboard"` is not recorded |
| `options` | `TriggerWorkflowOptions` | no | See below |

`TriggerWorkflowOptions`:

| Field | Type | Description |
|-------|------|-------------|
| `triggerData` | Record\<string, unknown\> | Sample payload. The run starts from an event of the workflow's trigger type with this as its data, and only this workflow runs. At most 16 KiB (`MAX_TRIGGER_DATA_BYTES`) as JSON |
| `platform` | string | The sample event's platform, for `${trigger.platform}` conditions. Requires `triggerData` |
| `skipConditions` | boolean | Run even when the sample fails the trigger conditions. Default `false`. Requires `triggerData` |
| `origin` | string | Same as `triggeredBy`. Giving both with different values is an error |
| `dryRun` | boolean | Run without side effects; see [Dry Runs](./execution.md#dry-runs). Waits for the engine's answer like `triggerData`, and records the run as origin `test` unless one is given. The response carries `dryRun: true` |
| `simulated` | boolean | Mark the run's event as a simulation; see [Simulated runs](./execution.md#simulated-runs). Requires `triggerData` |

Without `triggerData` the request is published and the call returns at once:

```json
{ "executionId": "", "status": "requested", "message": "Requested a run of \"Raid shoutout\"", "triggerId": "5f0c..." }
```

With `triggerData` the call waits for the engine's answer (see
[Manual Runs](./execution.md#manual-runs-and-sample-trigger-data)):

```json
{
  "executionId": "9b1c...",
  "status": "started",
  "message": "Started \"Raid shoutout\" with sample raid.received data",
  "triggerId": "5f0c...",
  "eventType": "raid.received"
}
```

```json
{
  "executionId": "",
  "status": "conditions_not_met",
  "message": "The sample does not match the trigger conditions of \"Raid shoutout\": ${trigger.data.viewers} gte 10",
  "triggerId": "5f0c...",
  "eventType": "raid.received",
  "unmetConditions": [{ "field": "${trigger.data.viewers}", "operator": "gte", "value": 10 }]
}
```

The call throws for an unknown or disabled workflow, invalid options, an engine
refusal, or no answer from the engine within 5 seconds.

`triggerData`, `platform`, `skipConditions` and `simulated` are privileged. They let the
caller choose the event a workflow runs from and bypass its trigger
conditions. For that reason they are only accepted from engine API clients:
the dashboard backend and other authenticated RPC sessions. They are never
accepted from module code, which cannot start workflows at all.

A run whose origin (`triggeredBy` / `origin`) is exactly `"dashboard"` is not
written to the run history. Its outcome only reaches the caller watching its
`triggerId`. Use `"test"` for a test run that should appear in the history.

#### getWorkflowStatus

Returns detailed execution status including per-step progress and a progress percentage.

**Parameters:**

| Name | Type | Required | Description |
|------|------|----------|-------------|
| `executionId` | string | yes | ID of the execution to check |

**Response:**

```json
{
  "id": "exec-001",
  "workflowId": "wf-789",
  "workflowName": "Welcome New Follower",
  "status": "running",
  "progress": 66,
  "startedAt": "2026-01-15T10:30:00Z",
  "steps": [
    { "name": "Play Sound", "status": "completed", "startedAt": "...", "completedAt": "..." },
    { "name": "Show Alert", "status": "completed", "startedAt": "...", "completedAt": "..." },
    { "name": "Hide Alert", "status": "running", "startedAt": "..." }
  ]
}
```

#### getWorkflowRun

Returns one recorded run whole: the run, every step it recorded in the order it ran them,
and the alerts it fired. Answers `null` when the engine holds no run with that id.

The run and its steps are the snapshots the `workflow.run.recorded`,
`workflow.run.updated` and `workflow.run.step.recorded` callbacks carry
(`WorkflowRunSnapshot`, `WorkflowRunStepSnapshot`), so a client can load a run with this
read and keep it current from the callbacks. Each step carries its resolved `inputs`,
its `outputs`, its `error`, `startedAt`, `completedAt`, `durationMs` and `attempt`, with
a field the step never recorded left out. `alerts` are `AlertSnapshot`s, newest first, at
most 50. `workflowName` is `""` for a run whose workflow has since been deleted. The run
is kept as long as [getWorkflowHistory](#getworkflowhistory) keeps it.

**Parameters:**

| Name | Type | Required | Description |
|------|------|----------|-------------|
| `executionId` | string | yes | ID of the run |

**Response:**

```json
{
  "run": {
    "id": "exec-001",
    "workflowId": "wf-789",
    "workflowName": "Welcome New Follower",
    "status": "completed",
    "triggeredBy": "twitch",
    "triggerEvent": "{\"type\":\"follow.received\",...}",
    "startedAt": "2026-01-15T10:30:00.000000000Z",
    "completedAt": "2026-01-15T10:30:06.000000000Z",
    "createdAt": "2026-01-15T10:30:00.000000000Z",
    "updatedAt": "2026-01-15T10:30:06.000000000Z"
  },
  "steps": [
    {
      "id": "step-1",
      "executionId": "exec-001",
      "taskId": "show-alert",
      "status": "success",
      "attempt": 1,
      "stepIndex": 0,
      "inputs": "{\"target\":\"default\",...}",
      "outputs": "{}",
      "startedAt": "2026-01-15T10:30:00.000000000Z",
      "completedAt": "2026-01-15T10:30:06.000000000Z",
      "durationMs": 6000,
      "createdAt": "2026-01-15T10:30:06.000000000Z",
      "updatedAt": "2026-01-15T10:30:06.000000000Z"
    }
  ],
  "alerts": [{ "id": "alert-1", "workflowId": "exec-001", "status": "completed", "...": "..." }]
}
```

#### listWorkflowRunSnapshots

Lists recorded runs, newest first by start time, each as the `WorkflowRunSnapshot` the
`workflow.run.recorded` and `workflow.run.updated` callbacks carry: the fields of `run` in
[getWorkflowRun](#getworkflowrun) without `workflowName`, and without steps or alerts. A
field the run never recorded is left out, so a run with no `triggerEvent` has no stored
trigger event to replay.

A workflow with no recorded runs lists none. A `limit` that is not a whole number from 1
to 200 is refused, and a failed read rejects instead of answering an empty list.

**Parameters:**

| Name | Type | Required | Description |
|------|------|----------|-------------|
| `workflowId` | string | no | Only this workflow's runs |
| `limit` | number | no | At most this many runs, 1 to 200. Default 50 |

**Response:**

```json
[
  {
    "id": "exec-001",
    "workflowId": "wf-789",
    "status": "completed",
    "triggeredBy": "twitch",
    "triggerEvent": "{\"type\":\"follow.received\",...}",
    "startedAt": "2026-01-15T10:30:00.000000000Z",
    "completedAt": "2026-01-15T10:30:06.000000000Z",
    "createdAt": "2026-01-15T10:30:00.000000000Z",
    "updatedAt": "2026-01-15T10:30:06.000000000Z"
  }
]
```

#### getWorkflowCatalog

Returns what the workflow builder composes from, in one read: `triggers` as
`getTriggers()` lists them, `actions` as `getActions()` lists them, and `functions` as
`listAvailableFunctions()` lists them. A trigger fired by inbound HTTP (`transport`
`"webhook"`) is left out, because its module's handler fires it and nothing binds to it.
The three are read together and the call fails whole if any read fails, so a client never
holds a catalog with one part missing.

```json
{
  "triggers": [TriggerDefinition],
  "actions": [ActionDefinition],
  "functions": [AvailableFunction]
}
```

#### getWorkflowHistory

Returns paginated execution history with optional filtering.

The history reaches back as far as the engine's event detail retention:
db-proxy's cleanup worker deletes runs that settled (`completed`, `failed`,
`cancelled`) more than `EVENT_DETAIL_RETENTION_PERIOD` ago (default 7 days),
with their steps. A pending or running run is never deleted. See
[Analytics: retention](../db/analytics.md#retention).

**Parameters:**

| Name | Type | Required | Description |
|------|------|----------|-------------|
| `workflowName` | string | no | Filter by workflow name |
| `userId` | string | no | Filter by user who triggered |
| `status` | string | no | Filter by execution status |
| `limit` | number | no | Max results to return |

**Response:**

```json
{
  "executions": [
    {
      "id": "exec-001",
      "workflowName": "Welcome New Follower",
      "status": "completed",
      "startedAt": "2026-01-15T10:30:00Z",
      "completedAt": "2026-01-15T10:31:00Z",
      "startedBy": "user-456"
    }
  ]
}
```

#### cancelWorkflow

Stops a run. See [Cancelling a Run](./execution.md#cancelling-a-run) for what
the engine does.

**Parameters:**

| Name | Type | Required | Description |
|------|------|----------|-------------|
| `executionId` | string | yes | The engine's run id (the run history's `engineRunId`) |
| `reason` | string | no | Recorded as `cancelled: <reason>`; defaults to "Cancelled by user" |

**Response** (`CancelWorkflowResult`):

```json
{ "executionId": "9b1c...", "outcome": "cancelled", "status": "cancelled", "message": "The run was cancelled" }
```

```json
{ "executionId": "9b1c...", "outcome": "already_finished", "status": "completed", "message": "The run had already completed; nothing was changed" }
```

Idempotent: cancelling a cancelled run answers `cancelled` again. When the
engine does not know the run (it was in flight across an engine restart), the
api settles its history row as `cancelled` instead, unless the row has already
settled. The dashboard learns of the change through the `workflow.run.updated`
webhook, and a caller watching the run's `triggerId` through
`workflow.run.cancelled`. Throws for an id no run has.

## Workflow groups

A workflow group (shown to streamers as an *alert group*) is a named set of workflows switched on and off together. Groups are engine-owned (db-proxy `WorkflowGroupService`, `db/proto/v1/workflow_group.proto`) and advertised by the `workflows.groups` capability. They move nothing and change no workflow definition: a group switch writes its members' own `enabled`, which stays the only switch the runtime, `ListWorkflows` and merging read.

### Methods

| Method | What it does |
|---|---|
| `listWorkflowGroups()` | Every group, by name, with its `memberIds` |
| `createWorkflowGroup({ name, description?, correlationKey? })` | A new group, off and empty, so nothing changes. Names are unique |
| `updateWorkflowGroup(id, { name, description?, correlationKey? })` | Name and description only |
| `deleteWorkflowGroup(id, correlationKey?)` | Releases every member first if the group is on, then removes the group |
| `setWorkflowGroupEnabled(id, enabled, correlationKey?)` | Holds (on) or releases (off) every member; a no-op when already in that state |
| `addWorkflowGroupMembers(groupId, workflowIds, correlationKey?)` | Holds each new member if the group is on. Refuses a chat command's workflow |
| `removeWorkflowGroupMembers(groupId, workflowIds, correlationKey?)` | Releases each removed member if the group is on |

Each returns the group as it now stands and echoes a `workflow_group.*` webhook with the call's `correlationKey`. Members whose switch or group list changed arrive as their own `workflow.updated`, carrying `groupIds`.

### Hold and release

Each workflow has one saved state, `pre_group_enabled`, set while at least one group that is on contains it ("held") and empty otherwise.

```
hold(X):    if X is not held: save X's enabled
            enabled = true
release(X): if no other group that is on contains X: enabled = saved; clear saved
            otherwise: leave X alone
```

- On always wins: a workflow stays on while any group that is on contains it, and goes back to its saved state when the last one lets go. The saved state is the one the earliest group took, so a later group never saves a state another forced.
- A manual `setWorkflowEnabled` on a held workflow also replaces its saved state, so the manual choice is what comes back. The group does not force it on again while it stays on; another group switching on does.
- Held workflows are never merged, and only workflows in exactly the same groups merge, so a duplicate put in another group to split its steps stays apart.
- Every change, the member rows it moves and the outbox events commit in one transaction, locking the group row and then the member rows in id order, so overlapping switches serialize. db-proxy checks the saved states at start and repairs any that disagree with the groups that are on.

## Event-Driven Updates

When workflows are created, updated, or deleted through the DB Proxy, CloudEvents are published to the NATS message bus. The workflow engine subscribes to these events and hot-reloads its internal registry without requiring a restart.

### CloudEvent Subjects

| Subject | Trigger | Effect |
|---------|---------|--------|
| `workflow.change.add` | Workflow created | Engine registers the new workflow definition |
| `workflow.change.update` | Workflow updated | Engine replaces the existing definition |
| `workflow.change.delete` | Workflow deleted | Engine unregisters the workflow |
| `workflow.run.start` | Execution requested | Engine starts a new workflow execution; answers a request with the outcome |
| `workflow.run.cancel` | Cancel requested (request/reply) | Engine stops the run and answers with the outcome |
| `workflow.run.cancelled` | A run was cancelled | Relayed to a caller watching the run's `triggerId` |

The parent subject `workflow.change` can be used to subscribe to all CRUD events at once.

### Flow

```
Client -> DB Proxy (CreateWorkflow)
              |
              |--> Persists to database
              |--> Publishes CloudEvent to NATS (workflow.change.add)
                        |
                        v
                   Workflow Engine
                     |--> Updates WorkflowRegistry
                     |--> Workflow is immediately available for triggering
```

This event-driven approach means the workflow engine does not poll the database. Changes are propagated in real-time through NATS, keeping the engine's in-memory registry consistent with the persisted state.
