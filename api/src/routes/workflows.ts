import type {
  CreateWorkflowInput,
  UpdateWorkflowInput,
  WorkflowDefinition,
  WorkflowHealth,
  WorkflowMutationResult,
  WorkflowUpdateConflict,
} from "@woofx3/api";
import { EngineEventType } from "@woofx3/api/webhooks";
import { TRIGGER_TYPE_COMMAND } from "@woofx3/api/workflow-definition";
import type * as workflow from "@woofx3/db/workflow.pb";
import * as protoscript from "protoscript";
import { DbError } from "../db-client";
import { assertValidWorkflowDefinition } from "../workflow/validate-definition";
import { requestWorkflowHealth } from "../workflow-health-emitter";
import { routeModule } from "./context";
import { rebuildWorkflowDefinition, timestampToIso } from "./helpers";
import type { WorkflowItem } from "./types";

/**
 * Refuse to change or delete a chat command's workflow here: its command owns
 * it, and writes it with the command's steps. db-proxy refuses the same; this
 * says so before the round trip, in words a streamer can act on.
 */
function assertNotCommandWorkflow(wf: workflow.Workflow): void {
  let trigger: { type?: unknown } | null = null;
  try {
    trigger = JSON.parse(wf.triggerJson || "null");
  } catch {
    // An unreadable trigger is not a command's; the update replaces it.
  }
  if (trigger?.type === TRIGGER_TYPE_COMMAND) {
    throw new Error(`"${wf.name}" is a chat command's steps; change it from the command instead`);
  }
}

export const workflowsRoutes = routeModule({
  async getWorkflows(query?: { enabled?: boolean; page?: number; pageSize?: number }): Promise<{
    workflows: WorkflowItem[];
    total: number;
    page: number;
    pageSize: number;
  }> {
    const page = query?.page ?? 1;
    const pageSize = query?.pageSize ?? 20;
    const response = await this.db.listWorkflows({
      includeDisabled: query?.enabled === undefined ? true : !query.enabled,
      page,
      pageSize,
      sortBy: "",
      sortDesc: false,
    });
    return {
      workflows: response.workflows.map((wf: workflow.Workflow) => this.workflowToItem(wf)),
      total: response.totalCount ?? 0,
      page: response.page ?? page,
      pageSize: response.pageSize ?? pageSize,
    };
  },

  async getWorkflow(id: string): Promise<WorkflowItem | null> {
    this.logger.info("Getting workflow", { id });
    const found = await this.db.findWorkflow({ id });
    if (!found) {
      this.logger.warn("Workflow not found", { id });
      return null;
    }
    this.logger.info("Retrieved workflow", { id, name: found.name });
    return this.workflowToItem(found);
  },

  async createWorkflow(data: CreateWorkflowInput): Promise<WorkflowMutationResult> {
    // DB mints the id, so we can't validate with a stable id here. Run the
    // validation with a placeholder and then swap in the real id before
    // storing + emitting. All id references inside the definition (e.g.
    // dependsOn) refer to TASK ids, so the workflow id itself is inert.
    assertValidWorkflowDefinition({ id: "pending", ...data.definition });

    this.logger.info("Creating workflow", { name: data.definition.name });

    // Steps and trigger are persisted as raw JSON; the engine reads
    // them directly off the workflow row. The definition's `id` is
    // assigned by the DB on insert, so the initial write uses a
    // placeholder id in the in-memory `storedDefinition`.
    const response = await this.db.createWorkflow({
      name: data.definition.name,
      description: data.definition.description ?? "",
      enabled: false,
      stepsJson: JSON.stringify(data.definition.tasks ?? []),
      triggerJson: JSON.stringify(data.definition.trigger),
      variables: {},
      onSuccess: "",
      onFailure: "",
      maxRetries: 0,
      timeoutSeconds: 0,
      createdByType: "USER",
      createdByRef: "",
      // Empty for USER-authored workflows; the rest are for MODULE-owned
      // rows. protoscript defaults them to these values at the wire, so
      // stating them changes nothing but lets the request typecheck.
      manifestId: "",
      taxonomy: [],
      recordOnly: false,
    });
    const createdId = response.id ?? "";
    const storedDefinition: WorkflowDefinition = { id: createdId, ...data.definition };

    this.logger.info("Created workflow", { id: createdId, name: storedDefinition.name });

    const createdAt = timestampToIso(response.createdAt);
    const updatedAt = timestampToIso(response.updatedAt);

    void this.emitWorkflowWebhook({
      type: EngineEventType.WORKFLOW_CREATED,
      correlationKey: data.correlationKey,
      workflow: {
        id: createdId,
        definition: storedDefinition,
        isEnabled: false,
        createdAt,
        updatedAt,
        taxonomy: response.taxonomy ?? [],
      },
    });

    return { id: createdId, definition: storedDefinition, isEnabled: false };
  },

  async updateWorkflow(
    id: string,
    data: UpdateWorkflowInput
  ): Promise<WorkflowMutationResult | WorkflowUpdateConflict | null> {
    if (data.definition.id !== id) {
      throw new Error(`definition.id (${data.definition.id}) must match path id (${id})`);
    }
    assertValidWorkflowDefinition(data.definition);

    this.logger.info("Updating workflow", { id });
    const existing = await this.db.findWorkflow({ id });
    if (!existing) {
      this.logger.warn("Workflow not found for update", { id });
      return null;
    }
    assertNotCommandWorkflow(existing);

    let response: workflow.Workflow;
    try {
      response = await this.db.updateWorkflow({
        id,
        name: data.definition.name,
        description: data.definition.description ?? "",
        // No `enabled`: an edit is not a switch, and sending the current value
        // would make a group-held workflow's forced state its saved one.
        stepsJson: JSON.stringify(data.definition.tasks ?? []),
        triggerJson: JSON.stringify(data.definition.trigger),
        expectedRevision: data.expectedRevision,
        variables: existing.variables ?? {},
        onSuccess: existing.onSuccess ?? "",
        onFailure: existing.onFailure ?? "",
        maxRetries: existing.maxRetries ?? 0,
        timeoutSeconds: existing.timeoutSeconds ?? 0,
      });
    } catch (err) {
      if (err instanceof DbError && err.code === "aborted") {
        const current = await this.db.getWorkflow({ id });
        const definition = rebuildWorkflowDefinition(current);
        if (definition) {
          this.logger.info("Refused a workflow update made from an older copy", { id });
          return {
            conflict: true,
            current: { id, definition, isEnabled: current.enabled ?? false, revision: current.revision },
          };
        }
      }
      throw err;
    }

    this.logger.info("Updated workflow", { id, name: response.name });

    // What is stored, not what was sent: the save may have merged other steps in.
    const definition = rebuildWorkflowDefinition(response) ?? data.definition;
    const isEnabled = response.enabled ?? false;
    const revision = response.revision;
    const createdAt = timestampToIso(existing.createdAt);
    const updatedAt = timestampToIso(response.updatedAt);

    void this.emitWorkflowWebhook({
      type: EngineEventType.WORKFLOW_UPDATED,
      correlationKey: data.correlationKey,
      workflow: {
        id,
        definition,
        isEnabled,
        revision,
        createdAt,
        updatedAt,
        taxonomy: response.taxonomy ?? [],
        groupIds: response.groupIds ?? [],
      },
    });

    return { id, definition, isEnabled, revision };
  },

  async deleteWorkflow(id: string, correlationKey?: string): Promise<boolean> {
    this.logger.info("Deleting workflow", { id });
    const existing = await this.db.findWorkflow({ id });
    if (existing) {
      assertNotCommandWorkflow(existing);
    }
    const deleted = await this.db.tryDeleteWorkflow({ id });
    this.logger.info("Workflow deleted", { id, success: deleted });
    if (deleted) {
      void this.emitWorkflowWebhook({
        type: EngineEventType.WORKFLOW_DELETED,
        correlationKey,
        workflowId: id,
      });
    }
    return deleted;
  },

  async setWorkflowEnabled(
    id: string,
    isEnabled: boolean,
    correlationKey?: string
  ): Promise<{ id: string; isEnabled: boolean }> {
    const existing = await this.db.getWorkflow({ id });
    assertNotCommandWorkflow(existing);
    // Toggle enabled without rewriting the workflow definition —
    // pass the existing JSON columns through unchanged.
    const response = await this.db.updateWorkflow({
      id,
      name: existing.name ?? "",
      description: existing.description ?? "",
      enabled: isEnabled,
      stepsJson: existing.stepsJson ?? "",
      triggerJson: existing.triggerJson ?? "",
      expectedRevision: existing.revision,
      variables: existing.variables ?? {},
      onSuccess: existing.onSuccess ?? "",
      onFailure: existing.onFailure ?? "",
      maxRetries: existing.maxRetries ?? 0,
      timeoutSeconds: existing.timeoutSeconds ?? 0,
    });

    const definition = rebuildWorkflowDefinition(response);
    if (definition) {
      const createdAt = timestampToIso(existing.createdAt);
      const updatedAt = timestampToIso(response.updatedAt);
      void this.emitWorkflowWebhook({
        type: EngineEventType.WORKFLOW_UPDATED,
        correlationKey,
        workflow: {
          id,
          definition,
          isEnabled: response.enabled ?? false,
          revision: response.revision,
          createdAt,
          updatedAt,
          taxonomy: response.taxonomy ?? [],
          groupIds: response.groupIds ?? [],
        },
      });
    }

    return { id, isEnabled: response.enabled ?? false };
  },

  /**
   * Asked of the workflow service rather than kept here from the health
   * webhooks: only the engine knows what it has loaded, and an answer cached
   * in this process would be empty after an api restart and stale after a
   * missed event -- the two cases a client calls this to recover from.
   */
  async getWorkflowHealth(): Promise<WorkflowHealth[]> {
    if (!this.nats) {
      throw new Error("NATS client not available");
    }
    const report = await requestWorkflowHealth(this.nats);
    if (!report.loaded) {
      throw new Error("the workflow engine is still loading workflows; health is not known yet");
    }
    return report.workflows;
  },

  async getWorkflowRuns(query?: { workflowId?: string; limit?: number }): Promise<
    Array<{
      id: string;
      workflowId: string;
      workflowName: string;
      status: string;
      startedAt: string;
      duration: number;
      trigger: string;
      error: string;
    }>
  > {
    const req: workflow.ListWorkflowExecutionsRequest = {
      workflowId: query?.workflowId || "",
      status: "",
      startedBy: "",
      from: protoscript.Timestamp.initialize(),
      to: protoscript.Timestamp.initialize(),
      page: 1,
      pageSize: query?.limit || 10,
      sortBy: "startedAt",
      sortDesc: true,
    };

    // An empty strip reads better here than an error page.
    const executions = await this.db.tryListWorkflowExecutions(req);

    // Get workflow names and calculate durations
    const runs = await Promise.all(
      executions.map(async (exec) => {
        // Get workflow name
        const workflowReq: workflow.GetWorkflowRequest = {
          id: exec.workflowId,
        };
        const workflowRow = await this.db.findWorkflow(workflowReq);
        const workflowName = workflowRow?.name || "Unknown Workflow";

        // Calculate startedAt timestamp
        const startedAt = exec.startedAt
          ? new Date(Number(exec.startedAt.seconds) * 1000 + exec.startedAt.nanos / 1000000).toISOString()
          : "";

        // Calculate duration in ms
        let duration = 0;
        if (exec.startedAt && exec.completedAt) {
          const startMs = Number(exec.startedAt.seconds) * 1000 + exec.startedAt.nanos / 1000000;
          const endMs = Number(exec.completedAt.seconds) * 1000 + exec.completedAt.nanos / 1000000;
          duration = endMs - startMs;
        } else if (exec.startedAt) {
          // Still running - calculate from now
          const startMs = Number(exec.startedAt.seconds) * 1000 + exec.startedAt.nanos / 1000000;
          duration = Date.now() - startMs;
        }

        // Extract trigger from inputs metadata if available
        const trigger = (exec.inputs?.trigger as string) || "manual";

        return {
          id: exec.id,
          workflowId: exec.workflowId,
          workflowName,
          status: exec.status,
          startedAt,
          duration: Math.round(duration),
          trigger,
          // Why a run failed, not just that it did. The engine records this on
          // the execution as well as the failing step, and without it a failed
          // run is a red badge with nothing to act on.
          error: exec.error ?? "",
        };
      })
    );

    return runs;
  },
});
