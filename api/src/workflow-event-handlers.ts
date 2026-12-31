import type { WorkflowDefinition } from "@woofx3/api";
import type {
  WorkflowCreatedEvent,
  WorkflowDeletedEvent,
  WorkflowSnapshot,
  WorkflowUpdatedEvent,
} from "@woofx3/api/webhooks";
import { EngineEventType } from "@woofx3/api/webhooks";
import type { SharedLogger } from "@woofx3/common/logging";
import type NATSClient from "@woofx3/nats/src/client";
import { readWaitingFor } from "./module-removal";
import { asString, pickFirst, readRow } from "./outbox";
import { subscribeProjections } from "./projection";
import type { WebhookClient } from "./webhook-client";

// The db proxy publishes workflow lifecycle events on
// `db.workflow.{created,updated,deleted}`. The CloudEvent's `data`
// is the raw `*models.WorkflowDefinition` GORM model, JSON-marshaled with
// Go's default field-name casing (`ID`, `Name`, `Steps`, `Trigger`).
// The deleted payload is the smaller `{ "id": "..." }`
// shape produced by workflow_service.DeleteWorkflow. We accept both
// capitalized and lowercase / snake_case keys so a future normalization
// of the publisher payload (to match the snake_case used by module
// events) won't silently break this consumer.
interface RawWorkflowRow {
  ID?: unknown;
  id?: unknown;
  Name?: unknown;
  name?: unknown;
  Steps?: unknown;
  steps?: unknown;
  steps_json?: unknown;
  Trigger?: unknown;
  trigger?: unknown;
  trigger_json?: unknown;
  Enabled?: unknown;
  enabled?: unknown;
  projection_key?: unknown;
  waiting_for?: unknown;
  projectionKey?: unknown;
  created_by_type?: unknown;
  merged_into?: unknown;
  revision?: unknown;
  Taxonomy?: unknown;
  taxonomy?: unknown;
  CreatedAt?: unknown;
  created_at?: unknown;
  UpdatedAt?: unknown;
  updated_at?: unknown;
  group_ids?: unknown;
}

// Taxonomy arrives either as a real array (the snake_case map built by
// db/app/services/module_event_payload.go `buildWorkflowChangeData`) or as
// a JSON-encoded string (the raw GORM model's `Taxonomy` column, when the
// CloudEvent carries the model directly — see the RawWorkflowRow comment
// above). Accepts either shape, preferring the first non-empty match.
function asTaxonomy(...values: unknown[]): string[] {
  for (const v of values) {
    if (Array.isArray(v)) {
      return v.filter((x): x is string => typeof x === "string");
    }
    if (typeof v === "string" && v !== "") {
      const parsed = parseJson<unknown>(v, null);
      if (Array.isArray(parsed)) {
        return parsed.filter((x): x is string => typeof x === "string");
      }
    }
  }
  return [];
}

function parseJson<T>(raw: string, fallback: T): T {
  if (!raw) {
    return fallback;
  }
  try {
    return JSON.parse(raw) as T;
  } catch {
    return fallback;
  }
}

function buildSnapshot(ce: Record<string, unknown>): WorkflowSnapshot | null {
  const row = readRow<RawWorkflowRow>(ce);
  const id = pickFirst(row.ID, row.id);
  if (id === "") {
    return null;
  }
  const triggerRaw = pickFirst(row.Trigger, row.trigger, row.trigger_json);
  const trigger = parseJson<WorkflowDefinition["trigger"] | null>(triggerRaw, null);
  if (!trigger) {
    return null;
  }
  const stepsRaw = pickFirst(row.Steps, row.steps, row.steps_json);
  const tasks = parseJson<WorkflowDefinition["tasks"]>(stepsRaw, []);

  const definition: WorkflowDefinition = {
    id,
    name: pickFirst(row.Name, row.name),
    trigger,
    tasks,
  };

  // A row from a db-proxy that predates workflow timestamps carries none;
  // consumers upsert by them, so it is stamped with the time it arrived.
  // A row without `enabled` defaults to false, matching the "inert on
  // create" contract.
  const now = new Date().toISOString();
  const isEnabled = typeof row.Enabled === "boolean" ? row.Enabled : row.enabled === true;
  const snapshot: WorkflowSnapshot = {
    id,
    definition,
    isEnabled,
    createdAt: pickFirst(row.CreatedAt, row.created_at) || now,
    updatedAt: pickFirst(row.UpdatedAt, row.updated_at) || now,
    taxonomy: asTaxonomy(row.Taxonomy, row.taxonomy),
  };
  const projectionKey = pickFirst(row.projection_key, row.projectionKey);
  // Empty for one that is the streamer's own, which one a module added becomes
  // when it is kept: a consumer that heard nothing would keep the old owner.
  if (projectionKey !== "" || typeof row.created_by_type === "string") {
    snapshot.projectionKey = projectionKey;
  }
  if (Array.isArray(row.waiting_for)) {
    snapshot.waitingFor = readWaitingFor(row.waiting_for);
  }
  if (typeof row.revision === "number") {
    snapshot.revision = row.revision;
  }
  // Absent from a db-proxy without workflow groups; the mirror then keeps what it has.
  if (Array.isArray(row.group_ids)) {
    snapshot.groupIds = row.group_ids.filter((x): x is string => typeof x === "string");
  }
  return snapshot;
}

export interface ParsedWorkflowChange<T> {
  clientId: string;
  event: T | null;
}

export function parseWorkflowCreated(ce: Record<string, unknown>): ParsedWorkflowChange<WorkflowCreatedEvent> {
  const clientId = asString(ce.client_id);
  const snapshot = buildSnapshot(ce);
  return {
    clientId,
    event: snapshot
      ? {
          type: EngineEventType.WORKFLOW_CREATED,
          workflow: snapshot,
        }
      : null,
  };
}

export function parseWorkflowUpdated(ce: Record<string, unknown>): ParsedWorkflowChange<WorkflowUpdatedEvent> {
  const clientId = asString(ce.client_id);
  const snapshot = buildSnapshot(ce);
  return {
    clientId,
    event: snapshot
      ? {
          type: EngineEventType.WORKFLOW_UPDATED,
          workflow: snapshot,
        }
      : null,
  };
}

export function parseWorkflowDeleted(ce: Record<string, unknown>): ParsedWorkflowChange<WorkflowDeletedEvent> {
  const clientId = asString(ce.client_id);
  // workflow_service.DeleteWorkflow publishes `{ "id": <uuid> }` (plus
  // `projection_key` for module-installed workflows); fall back to the
  // CloudEvent `entity_id` extension if for any reason the data payload
  // is missing the id.
  const row = readRow<RawWorkflowRow>(ce);
  const workflowId = pickFirst(row.ID, row.id, ce.entity_id);
  if (!workflowId) {
    return { clientId, event: null };
  }
  const projectionKey = pickFirst(row.projection_key, row.projectionKey);
  const event: WorkflowDeletedEvent = {
    type: EngineEventType.WORKFLOW_DELETED,
    workflowId,
  };
  if (projectionKey !== "") {
    event.projectionKey = projectionKey;
  }
  const mergedInto = pickFirst(row.merged_into);
  if (mergedInto !== "") {
    event.mergedInto = mergedInto;
  }
  return { clientId, event };
}

/**
 * Initialise NATS subscriptions for the workflow lifecycle outbox
 * (`db.workflow.{created,updated,deleted}.*`) and project each onto
 * webhook callbacks. Required so workflows created by side-channels
 * other than the api's own createWorkflow RPC reach the UI — most
 * notably workflows declared in a module manifest, which barkloader
 * registers via Twirp directly against the db proxy.
 */
export async function initWorkflowHandlers(
  nats: NATSClient,
  webhookClient: WebhookClient,
  logger: SharedLogger
): Promise<void> {
  await subscribeProjections({ nats, webhookClient, logger }, [
    {
      subject: "db.workflow.created",
      name: "db.workflow.created",
      parse: (ce) => {
        const { clientId, event } = parseWorkflowCreated(ce);
        return event ? { event, clientId } : null;
      },
    },
    {
      subject: "db.workflow.updated",
      name: "db.workflow.updated",
      parse: (ce) => {
        const { clientId, event } = parseWorkflowUpdated(ce);
        return event ? { event, clientId } : null;
      },
    },
    {
      subject: "db.workflow.deleted",
      name: "db.workflow.deleted",
      parse: (ce) => {
        const { clientId, event } = parseWorkflowDeleted(ce);
        return event ? { event, clientId } : null;
      },
    },
  ]);
}
