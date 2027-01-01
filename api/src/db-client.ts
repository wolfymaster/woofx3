import * as alert from "@woofx3/db/alert.pb";
import * as clientPb from "@woofx3/db/client.pb";
import * as command from "@woofx3/db/command.pb";
import type * as common from "@woofx3/db/common.pb";
import { MigrationStatus, Ping } from "@woofx3/db/common.pb";
import * as database_record from "@woofx3/db/database_record.pb";
import * as group from "@woofx3/db/group.pb";
import * as local_ui_setting from "@woofx3/db/local_ui_setting.pb";
import * as module from "@woofx3/db/module.pb";
import type * as module_action from "@woofx3/db/module_action.pb";
import * as module_removal from "@woofx3/db/module_removal.pb";
import type * as module_resource_instance from "@woofx3/db/module_resource_instance.pb";
import * as module_setting from "@woofx3/db/module_setting.pb";
import type * as module_trigger from "@woofx3/db/module_trigger.pb";
import type * as module_widget from "@woofx3/db/module_widget.pb";
import * as overlay_token from "@woofx3/db/overlay_token.pb";
import * as permission from "@woofx3/db/permission.pb";
import * as resource from "@woofx3/db/resource.pb";
import * as scene from "@woofx3/db/scene.pb";
import type { DbProxyClientConfig } from "@woofx3/db/service-auth";
import * as setting from "@woofx3/db/setting.pb";
import * as storage from "@woofx3/db/storage.pb";
import * as stream_gauge from "@woofx3/db/stream_gauge.pb";
import * as stream_session from "@woofx3/db/stream_session.pb";
import * as treat from "@woofx3/db/treat.pb";
import * as user from "@woofx3/db/user.pb";
import * as user_event from "@woofx3/db/user_event.pb";
import * as user_page_submission from "@woofx3/db/user_page_submission.pb";
import * as viewer_fact from "@woofx3/db/viewer_fact.pb";
import * as widget_status from "@woofx3/db/widget_status.pb";
import * as workflow from "@woofx3/db/workflow.pb";
import * as workflow_group from "@woofx3/db/workflow_group.pb";

/**
 * A failure from db-proxy, carrying the reason as data.
 *
 * Two problems meet here. twirpscript's TwirpError does not extend Error, so
 * anything thrown from a Twirp call fails capnweb serialization; and the
 * response envelope reports failure in a `status.code` rather than by
 * throwing. Both become a DbError, so a caller has one thing to catch and one
 * place to read the reason from.
 *
 * `code` is the part that matters. It used to be flattened into the message,
 * which left callers matching on substrings -- `err.message.includes(
 * "unauthenticated")` -- and a test asserting an exact message template. The
 * message stays human-facing; decisions read `code`.
 */
export class DbError extends Error {
  /** Twirp code ("unauthenticated", "not_found", ...) or an envelope status code. */
  readonly code: string;
  /** The DbClient method that failed, e.g. "getCommand". */
  readonly op: string;

  constructor(op: string, code: string, message: string) {
    super(message.length > 0 ? message : `db.${op} failed (${code})`);
    this.name = "DbError";
    this.code = code;
    this.op = op;
  }
}

/** True when the failure is db-proxy refusing the caller, not a transport fault. */
export function isPermissionDenied(err: unknown): boolean {
  return err instanceof DbError && (err.code === "unauthenticated" || err.code === "permission_denied");
}

function toError(err: unknown, op: string): Error {
  if (err instanceof DbError) {
    return err;
  }
  if (err !== null && typeof err === "object") {
    const e = err as { code?: unknown; msg?: unknown };
    const code = typeof e.code === "string" ? e.code : "";
    const msg = typeof e.msg === "string" ? e.msg : "";
    if (code.length > 0 || msg.length > 0) {
      return new DbError(op, code || "unknown", msg);
    }
  }
  if (err instanceof Error) {
    return err;
  }
  return new DbError(op, "unknown", String(err));
}

/**
 * Read the payload out of a db-proxy response envelope, or throw.
 *
 * Every enveloped call used to hand the whole response back and let the
 * caller decide what a non-OK status meant. They decided it 48 times, in four
 * different ways. Deciding it here means a route method receives what it
 * asked for or does not run.
 */
function unwrap<T>(op: string, response: { status?: { code?: string; message?: string } }, payload: T | undefined): T {
  const code = response.status?.code;
  if (code !== "OK") {
    throw new DbError(op, code ?? "unknown", response.status?.message ?? "");
  }
  if (payload === undefined || payload === null) {
    throw new DbError(op, "not_found", `db.${op} returned no payload`);
  }
  return payload;
}

/**
 * Same check for the calls that return a bare ResponseStatus rather than
 * wrapping one. db-proxy uses both shapes; callers should not have to know
 * which they are dealing with.
 */
function unwrapStatus(op: string, status: { code?: string; message?: string }): void {
  if (status.code !== "OK") {
    throw new DbError(op, status.code ?? "unknown", status.message ?? "");
  }
}

/** Envelope check for calls whose success carries no payload. */
function unwrapVoid(op: string, response: { status?: { code?: string; message?: string } }): void {
  const code = response.status?.code;
  if (code !== "OK") {
    throw new DbError(op, code ?? "unknown", response.status?.message ?? "");
  }
}

/**
 * Runs a read keyed by a row id and returns null when db-proxy has no such
 * row. Ids are opaque to callers, so an id db-proxy cannot parse
 * (`invalid_argument`) is the same answer as one it cannot find; callers
 * validate every other argument first, so that code means the id.
 */
async function nullWhenMissing<T>(op: string, read: () => Promise<T>): Promise<T | null> {
  try {
    return await read();
  } catch (err) {
    const failure = toError(err, op);
    if (failure instanceof DbError && (failure.code === "not_found" || failure.code === "invalid_argument")) {
      return null;
    }
    throw failure;
  }
}

export class DbClient {
  private config: DbProxyClientConfig;

  constructor(config: DbProxyClientConfig) {
    this.config = config;
    return new Proxy(this, {
      get(target, prop, receiver) {
        const value = Reflect.get(target, prop, receiver);
        if (prop === "constructor" || typeof value !== "function") {
          return value;
        }
        const method = value as (...args: unknown[]) => unknown;
        return async function wrapped(this: unknown, ...args: unknown[]) {
          try {
            return await method.apply(this, args);
          } catch (err) {
            throw toError(err, String(prop));
          }
        };
      },
    });
  }

  async ping(): Promise<void> {
    await Ping({}, this.config);
  }

  /** How far the database is migrated; rejects when db-proxy cannot be reached. */
  async migrationStatus(): Promise<{ applied: string; latest: string; pending: number }> {
    const response = await MigrationStatus({}, this.config);
    unwrapVoid("migrationStatus", response);
    return { applied: response.applied, latest: response.latest, pending: response.pending };
  }

  async getCommand(req: command.GetCommandRequest): Promise<command.Command> {
    const response = await command.GetCommand(req, this.config);
    return unwrap("getCommand", response, response.command);
  }

  async listCommands(req: command.ListCommandsRequest): Promise<command.Command[]> {
    const response = await command.ListCommands(req, this.config);
    return unwrap("listCommands", response, response.commands ?? []);
  }

  async createCommand(req: command.CreateCommandRequest): Promise<command.Command> {
    const response = await command.CreateCommand(req, this.config);
    return unwrap("createCommand", response, response.command);
  }

  async updateCommand(req: command.UpdateCommandRequest): Promise<command.Command> {
    const response = await command.UpdateCommand(req, this.config);
    return unwrap("updateCommand", response, response.command);
  }

  async deleteCommand(req: command.DeleteCommandRequest): Promise<void> {
    unwrapStatus("deleteCommand", await command.DeleteCommand(req, this.config));
  }

  async createResource(req: resource.CreateResourceRequest): Promise<resource.Resource> {
    const response = await resource.CreateResource(req, this.config);
    return unwrap("createResource", response, response.resource);
  }

  async createResourceFolder(req: resource.CreateFolderRequest): Promise<resource.Resource> {
    const response = await resource.CreateFolder(req, this.config);
    return unwrap("createResourceFolder", response, response.resource);
  }

  async getResource(req: resource.GetResourceRequest): Promise<resource.Resource> {
    const response = await resource.GetResource(req, this.config);
    return unwrap("getResource", response, response.resource);
  }

  async listResources(
    req: resource.ListResourcesRequest
  ): Promise<{ resources: resource.Resource[]; total: number; page: number; pageSize: number }> {
    const response = await resource.ListResources(req, this.config);
    unwrapVoid("listResources", response);
    return {
      resources: response.resources ?? [],
      total: response.total ?? 0,
      page: response.page ?? 0,
      pageSize: response.pageSize ?? 0,
    };
  }

  async updateResource(req: resource.UpdateResourceRequest): Promise<resource.Resource> {
    const response = await resource.UpdateResource(req, this.config);
    return unwrap("updateResource", response, response.resource);
  }

  /** Returns the repository keys of everything removed, for the caller to purge. */
  async deleteResource(req: resource.DeleteResourceRequest): Promise<string[]> {
    const response = await resource.DeleteResource(req, this.config);
    unwrapVoid("deleteResource", response);
    return response.repositoryKeys ?? [];
  }

  async getResourceUsage(): Promise<{ bytes: bigint; files: bigint }> {
    const response = await resource.GetResourceUsage({}, this.config);
    unwrapVoid("getResourceUsage", response);
    return { bytes: response.bytes ?? 0n, files: response.files ?? 0n };
  }

  async createGroup(req: group.CreateGroupRequest): Promise<group.Group> {
    const response = await group.CreateGroup(req, this.config);
    return unwrap("createGroup", response, response.group);
  }

  async getGroup(req: group.GetGroupRequest): Promise<group.Group> {
    const response = await group.GetGroup(req, this.config);
    return unwrap("getGroup", response, response.group);
  }

  /** Every viewer fact definition, each with its status resolved against the triggers registered now. */
  async listFactDefinitions(): Promise<viewer_fact.FactDefinition[]> {
    const response = await viewer_fact.ListFactDefinitions({}, this.config);
    return unwrap("listFactDefinitions", response, response.definitions ?? []);
  }

  async listGroups(req: group.ListGroupsRequest): Promise<group.Group[]> {
    const response = await group.ListGroups(req, this.config);
    return unwrap("listGroups", response, response.groups ?? []);
  }

  async updateGroup(req: group.UpdateGroupRequest): Promise<group.Group> {
    const response = await group.UpdateGroup(req, this.config);
    return unwrap("updateGroup", response, response.group);
  }

  async deleteGroup(req: group.DeleteGroupRequest): Promise<void> {
    unwrapStatus("deleteGroup", await group.DeleteGroup(req, this.config));
  }

  async addUserToGroup(req: group.GroupMembershipRequest): Promise<common.ResponseStatus> {
    return group.AddUserToGroup(req, this.config);
  }

  async removeUserFromGroup(req: group.GroupMembershipRequest): Promise<common.ResponseStatus> {
    return group.RemoveUserFromGroup(req, this.config);
  }

  async listGroupMembers(req: group.ListGroupMembersRequest): Promise<string[]> {
    const response = await group.ListGroupMembers(req, this.config);
    return unwrap("listGroupMembers", response, response.usernames ?? []);
  }

  async listWorkflowGroups(): Promise<workflow_group.WorkflowGroup[]> {
    const response = await workflow_group.ListWorkflowGroups({}, this.config);
    unwrapVoid("listWorkflowGroups", response);
    return response.groups ?? [];
  }

  async createWorkflowGroup(req: workflow_group.CreateWorkflowGroupRequest): Promise<workflow_group.WorkflowGroup> {
    const response = await workflow_group.CreateWorkflowGroup(req, this.config);
    return unwrap("createWorkflowGroup", response, response.group);
  }

  async updateWorkflowGroup(req: workflow_group.UpdateWorkflowGroupRequest): Promise<workflow_group.WorkflowGroup> {
    const response = await workflow_group.UpdateWorkflowGroup(req, this.config);
    return unwrap("updateWorkflowGroup", response, response.group);
  }

  async deleteWorkflowGroup(req: workflow_group.DeleteWorkflowGroupRequest): Promise<void> {
    unwrapVoid("deleteWorkflowGroup", await workflow_group.DeleteWorkflowGroup(req, this.config));
  }

  async setWorkflowGroupEnabled(
    req: workflow_group.SetWorkflowGroupEnabledRequest
  ): Promise<workflow_group.WorkflowGroup> {
    const response = await workflow_group.SetWorkflowGroupEnabled(req, this.config);
    return unwrap("setWorkflowGroupEnabled", response, response.group);
  }

  async addWorkflowGroupMembers(
    req: workflow_group.AddWorkflowGroupMembersRequest
  ): Promise<workflow_group.WorkflowGroup> {
    const response = await workflow_group.AddWorkflowGroupMembers(req, this.config);
    return unwrap("addWorkflowGroupMembers", response, response.group);
  }

  async removeWorkflowGroupMembers(
    req: workflow_group.RemoveWorkflowGroupMembersRequest
  ): Promise<workflow_group.WorkflowGroup> {
    const response = await workflow_group.RemoveWorkflowGroupMembers(req, this.config);
    return unwrap("removeWorkflowGroupMembers", response, response.group);
  }

  async listUserGroupsForUser(req: group.ListUserGroupsForUserRequest): Promise<group.Group[]> {
    const response = await group.ListUserGroupsForUser(req, this.config);
    return unwrap("listUserGroupsForUser", response, response.groups ?? []);
  }

  async listPermissions(req: permission.ListPermissionsRequest): Promise<permission.Permission[]> {
    const response = await permission.ListPermissions(req, this.config);
    return unwrap("listPermissions", response, response.permissions ?? []);
  }

  async getWorkflow(req: workflow.GetWorkflowRequest): Promise<workflow.Workflow> {
    const response = await workflow.GetWorkflow(req, this.config);
    return unwrap("getWorkflow", response, response.workflow);
  }

  /** The workflow, or null when it does not exist. See findScene. */
  async findWorkflow(req: workflow.GetWorkflowRequest): Promise<workflow.Workflow | null> {
    const response = await nullWhenMissing("findWorkflow", () => workflow.GetWorkflow(req, this.config));
    return response ? unwrap("findWorkflow", response, response.workflow) : null;
  }

  async listWorkflows(
    req: workflow.ListWorkflowsRequest
  ): Promise<{ workflows: workflow.Workflow[]; totalCount: number; page: number; pageSize: number }> {
    const response = await workflow.ListWorkflows(req, this.config);
    unwrapVoid("listWorkflows", response);
    return {
      workflows: response.workflows ?? [],
      totalCount: response.totalCount ?? 0,
      page: response.page ?? 0,
      pageSize: response.pageSize ?? 0,
    };
  }

  async createWorkflow(req: workflow.CreateWorkflowRequest): Promise<workflow.Workflow> {
    const response = await workflow.CreateWorkflow(req, this.config);
    return unwrap("createWorkflow", response, response.workflow);
  }

  async updateWorkflow(req: workflow.UpdateWorkflowRequest): Promise<workflow.Workflow> {
    const response = await workflow.UpdateWorkflow(req, this.config);
    return unwrap("updateWorkflow", response, response.workflow);
  }

  /** Update, or null when it did not happen. See tryUpdateScene. */
  async tryUpdateWorkflow(req: workflow.UpdateWorkflowRequest): Promise<workflow.Workflow | null> {
    const response = await workflow.UpdateWorkflow(req, this.config);
    if (response.status?.code !== "OK" || !response.workflow) {
      return null;
    }
    return response.workflow;
  }

  /** Delete, reporting whether it happened. See tryDeleteScene. */
  async tryDeleteWorkflow(req: workflow.DeleteWorkflowRequest): Promise<boolean> {
    const status = await workflow.DeleteWorkflow(req, this.config);
    return status.code === "OK";
  }

  async deleteWorkflow(req: workflow.DeleteWorkflowRequest): Promise<void> {
    unwrapStatus("deleteWorkflow", await workflow.DeleteWorkflow(req, this.config));
  }

  // SceneService — widget arrangement persistence.
  // The engine treats widgets_json / layout_json as opaque strings,
  // mirroring the workflow steps_json / trigger_json pattern.
  async getScene(req: scene.GetSceneRequest): Promise<scene.Scene> {
    const response = await scene.GetScene(req, this.config);
    return unwrap("getScene", response, response.scene);
  }

  /**
   * The scene, or null when it does not exist. Distinct from `getScene`,
   * which treats absence as a failure: a lookup that legitimately tolerates
   * a miss says so at the call site rather than by catching.
   */
  async findScene(req: scene.GetSceneRequest): Promise<scene.Scene | null> {
    const response = await scene.GetScene(req, this.config);
    if (response.status?.code !== "OK" || !response.scene) {
      return null;
    }
    return response.scene;
  }

  /**
   * Paginated, so this returns the page rather than a bare array: the counts
   * are part of the answer, and dropping them would push a second call onto
   * every caller that renders a pager.
   */
  async listScenes(
    req: scene.ListScenesRequest
  ): Promise<{ scenes: scene.Scene[]; totalCount: number; page: number; pageSize: number }> {
    const response = await scene.ListScenes(req, this.config);
    unwrapVoid("listScenes", response);
    return {
      scenes: response.scenes ?? [],
      totalCount: response.totalCount ?? 0,
      page: response.page ?? 0,
      pageSize: response.pageSize ?? 0,
    };
  }

  async createScene(req: scene.CreateSceneRequest): Promise<scene.Scene> {
    const response = await scene.CreateScene(req, this.config);
    return unwrap("createScene", response, response.scene);
  }

  async updateScene(req: scene.UpdateSceneRequest): Promise<scene.Scene> {
    const response = await scene.UpdateScene(req, this.config);
    return unwrap("updateScene", response, response.scene);
  }

  async deleteScene(req: scene.DeleteSceneRequest): Promise<void> {
    unwrapStatus("deleteScene", await scene.DeleteScene(req, this.config));
  }

  /**
   * Update, or null when db-proxy refuses. For callers that report an
   * outcome rather than fail -- scene edits surface as `{ success: false }`
   * in the UI, and turning that into a thrown error would change what the
   * client sees.
   */
  async tryUpdateScene(req: scene.UpdateSceneRequest): Promise<scene.Scene | null> {
    const response = await scene.UpdateScene(req, this.config);
    if (response.status?.code !== "OK" || !response.scene) {
      return null;
    }
    return response.scene;
  }

  /**
   * A scenes row of any kind, or null when db-proxy has no such row. An id
   * it cannot parse is the same answer: ids are opaque to callers.
   */
  async findComposition(id: string): Promise<scene.Scene | null> {
    try {
      const response = await scene.GetScene({ id }, this.config);
      return response.status?.code === "OK" && response.scene ? response.scene : null;
    } catch (err) {
      const failure = toError(err, "findComposition");
      if (failure instanceof DbError && (failure.code === "not_found" || failure.code === "invalid_argument")) {
        return null;
      }
      throw failure;
    }
  }

  /** Delete, reporting whether it happened. Same reasoning as tryUpdateScene. */
  async tryDeleteScene(req: scene.DeleteSceneRequest): Promise<boolean> {
    const status = await scene.DeleteScene(req, this.config);
    return status.code === "OK";
  }

  async executeWorkflow(req: workflow.ExecuteWorkflowRequest): Promise<{ executionId: string; async: boolean }> {
    const response = await workflow.ExecuteWorkflow(req, this.config);
    unwrapVoid("executeWorkflow", response);
    return { executionId: response.executionId ?? "", async: response.async ?? false };
  }

  async getWorkflowExecution(req: workflow.GetWorkflowExecutionRequest): Promise<workflow.WorkflowExecution> {
    const response = await workflow.GetWorkflowExecution(req, this.config);
    return unwrap("getWorkflowExecution", response, response.execution);
  }

  /** The run with its steps, or null when db-proxy holds no run with that id. */
  async findWorkflowExecution(req: workflow.GetWorkflowExecutionRequest): Promise<workflow.WorkflowExecution | null> {
    const response = await nullWhenMissing("findWorkflowExecution", () =>
      workflow.GetWorkflowExecution(req, this.config)
    );
    return response ? unwrap("findWorkflowExecution", response, response.execution) : null;
  }

  async listWorkflowExecutions(
    req: workflow.ListWorkflowExecutionsRequest
  ): Promise<{ executions: workflow.WorkflowExecution[]; totalCount: number; page: number; pageSize: number }> {
    const response = await workflow.ListWorkflowExecutions(req, this.config);
    unwrapVoid("listWorkflowExecutions", response);
    return {
      executions: response.executions ?? [],
      totalCount: response.totalCount ?? 0,
      page: response.page ?? 0,
      pageSize: response.pageSize ?? 0,
    };
  }

  /**
   * Executions, or an empty list when the lookup fails. For callers rendering
   * a "recent runs" strip, where an empty strip is a better answer than an
   * error page.
   */
  async tryListWorkflowExecutions(req: workflow.ListWorkflowExecutionsRequest): Promise<workflow.WorkflowExecution[]> {
    const response = await workflow.ListWorkflowExecutions(req, this.config);
    if (response.status?.code !== "OK") {
      return [];
    }
    return response.executions ?? [];
  }

  async cancelWorkflowExecution(req: workflow.CancelWorkflowExecutionRequest): Promise<void> {
    unwrapStatus("cancelWorkflowExecution", await workflow.CancelWorkflowExecution(req, this.config));
  }

  /**
   * Advance a recorded run's status. db-proxy refuses to move a run out of a
   * terminal status, so this throws for a run that has already settled
   * differently.
   */
  async updateWorkflowRunStatus(req: workflow.UpdateWorkflowRunStatusRequest): Promise<workflow.WorkflowExecution> {
    const response = await workflow.UpdateWorkflowRunStatus(req, this.config);
    return unwrap("updateWorkflowRunStatus", response, response.execution);
  }

  async createAlert(req: alert.CreateAlertRequest): Promise<alert.AlertResponse> {
    return alert.CreateAlert(req, this.config);
  }

  async getAlert(req: alert.GetAlertRequest): Promise<alert.AlertResponse> {
    return alert.GetAlert(req, this.config);
  }

  async getAlertByEnvelopeId(req: alert.GetAlertByEnvelopeIdRequest): Promise<alert.AlertResponse> {
    return alert.GetAlertByEnvelopeId(req, this.config);
  }

  async listAlerts(req: alert.ListAlertsRequest): Promise<{ alerts: alert.Alert[]; totalCount: number }> {
    const response = await alert.ListAlerts(req, this.config);
    unwrapVoid("listAlerts", response);
    return { alerts: response.alerts ?? [], totalCount: Number(response.totalCount ?? 0) };
  }

  async countAlertsByHour(
    req: alert.CountAlertsByHourRequest
  ): Promise<{ counts: alert.AlertHourCount[]; truncated: boolean }> {
    const response = await alert.CountAlertsByHour(req, this.config);
    unwrapVoid("countAlertsByHour", response);
    return { counts: response.counts ?? [], truncated: response.truncated ?? false };
  }

  // `replayed` is the only status UpdateAlertStatus accepts.
  async markAlertReplayed(req: { id: string }): Promise<alert.AlertResponse> {
    return alert.UpdateAlertStatus({ id: req.id, status: "replayed" }, this.config);
  }

  async updateAlertLifecycle(req: alert.UpdateAlertLifecycleRequest): Promise<alert.AlertResponse> {
    return alert.UpdateAlertLifecycle(req, this.config);
  }

  async deleteAlert(req: alert.DeleteAlertRequest): Promise<common.ResponseStatus> {
    return alert.DeleteAlert(req, this.config);
  }

  /**
   * Drop every module storage key flagged session-scoped,
   * returning what went, by namespace and key. The storage RPCs carry no status
   * envelope, so there is nothing to unwrap.
   */
  async clearSessionScoped(req: storage.ClearSessionScopedRequest): Promise<storage.StorageItem[]> {
    const response = await storage.ClearSessionScoped(req, this.config);
    return response.clearedItems ?? [];
  }

  /** The module storage database's size in bytes. */
  async getModuleStorageUsage(): Promise<{ bytes: bigint }> {
    const response = await storage.GetUsage({}, this.config);
    return { bytes: response.bytes ?? 0n };
  }

  /** One module's stored value, decoded, or `undefined` when the key holds nothing. */
  async getModuleStorageValue(namespace: string, key: string): Promise<unknown> {
    const response = await storage.Get({ namespace, key }, this.config);
    // The generated decoder fills an absent `item` with an empty StorageItem,
    // so absence shows as a blank key rather than a missing field.
    if (!response.item || response.item.key === "") {
      return undefined;
    }
    return JSON.parse(response.item.value);
  }

  /**
   * The open session plus the two facts the extend-or-split decision reads.
   *
   * Returns the whole envelope rather than just the session: the three values
   * are one consistent answer, and a caller that fetched them separately could
   * see a segment close between the reads.
   */
  async ensureCurrentStreamSession(
    req: stream_session.EnsureCurrentStreamSessionRequest
  ): Promise<stream_session.StreamSessionStateResponse> {
    const response = await stream_session.EnsureCurrentStreamSession(req, this.config);
    unwrapVoid("ensureCurrentStreamSession", response);
    return response;
  }

  /** Ends the open session and opens its successor, returning both. */
  async splitStreamSession(
    req: stream_session.SplitStreamSessionRequest
  ): Promise<stream_session.SplitStreamSessionResponse> {
    const response = await stream_session.SplitStreamSession(req, this.config);
    unwrapVoid("splitStreamSession", response);
    return response;
  }

  async openStreamSessionSegment(
    req: stream_session.OpenStreamSessionSegmentRequest
  ): Promise<stream_session.StreamSessionSegment> {
    const response = await stream_session.OpenStreamSessionSegment(req, this.config);
    return unwrap("openStreamSessionSegment", response, response.segment);
  }

  async closeStreamSessionSegment(
    req: stream_session.CloseStreamSessionSegmentRequest
  ): Promise<stream_session.StreamSessionSegment> {
    const response = await stream_session.CloseStreamSessionSegment(req, this.config);
    return unwrap("closeStreamSessionSegment", response, response.segment);
  }

  /**
   * One session and its segments, or null when db-proxy has no session with
   * that id. Session ids are opaque to callers, so one db-proxy cannot parse
   * is the same answer as one it cannot find.
   */
  async findStreamSession(
    req: stream_session.GetStreamSessionRequest
  ): Promise<{ session: stream_session.StreamSession; segments: stream_session.StreamSessionSegment[] } | null> {
    let response: stream_session.StreamSessionResponse;
    try {
      response = await stream_session.GetStreamSession(req, this.config);
    } catch (err) {
      const failure = toError(err, "findStreamSession");
      if (failure instanceof DbError && (failure.code === "not_found" || failure.code === "invalid_argument")) {
        return null;
      }
      throw failure;
    }
    const session = unwrap("findStreamSession", response, response.session);
    return { session, segments: response.segments ?? [] };
  }

  /** A page of sessions, newest first, with every segment of those sessions. */
  async listStreamSessions(req: stream_session.ListStreamSessionsRequest): Promise<{
    sessions: stream_session.StreamSession[];
    segments: stream_session.StreamSessionSegment[];
    totalCount: number;
    limit: number;
    offset: number;
  }> {
    const response = await stream_session.ListStreamSessions(req, this.config);
    unwrapVoid("listStreamSessions", response);
    return {
      sessions: response.sessions ?? [],
      segments: response.segments ?? [],
      totalCount: Number(response.totalCount),
      limit: response.limit,
      offset: response.offset,
    };
  }

  /**
   * Records one platform event. Idempotent on the CloudEvent's source and id,
   * so a retry after an ambiguous failure cannot double-count.
   */
  async recordUserEvent(req: user_event.RecordUserEventRequest): Promise<user_event.RecordUserEventResponse> {
    const response = await user_event.RecordUserEvent(req, this.config);
    unwrapVoid("recordUserEvent", response);
    return response;
  }

  /**
   * Records a user page form submission and its trigger event in one
   * transaction, and returns whether this call wrote them: false for an id
   * already recorded. Rejects with `invalid_argument` for a malformed one.
   */
  async recordUserPageSubmission(req: user_page_submission.RecordUserPageSubmissionRequest): Promise<boolean> {
    const response = await user_page_submission.RecordUserPageSubmission(req, this.config);
    unwrapVoid("recordUserPageSubmission", response);
    return response.created;
  }

  // Database records. Values are refused with `invalid_argument`, naming the
  // column; a stale `expectedRevision` is refused with `aborted`.

  async createDatabaseRecord(
    req: database_record.CreateDatabaseRecordRequest
  ): Promise<database_record.CreateDatabaseRecordResponse> {
    const response = await database_record.CreateDatabaseRecord(req, this.config);
    unwrapVoid("createDatabaseRecord", response);
    return response;
  }

  async updateDatabaseRecord(
    req: database_record.UpdateDatabaseRecordRequest
  ): Promise<database_record.UpdateDatabaseRecordResponse> {
    const response = await database_record.UpdateDatabaseRecord(req, this.config);
    unwrapVoid("updateDatabaseRecord", response);
    return response;
  }

  /** Whether a row was deleted: false when the database held no row with that id. */
  async deleteDatabaseRecord(databaseId: string, recordId: string): Promise<boolean> {
    const response = await database_record.DeleteDatabaseRecord({ databaseId, recordId }, this.config);
    unwrapVoid("deleteDatabaseRecord", response);
    return response.deleted;
  }

  /** The row, or null when the database holds no row with that id. */
  async getDatabaseRecord(databaseId: string, recordId: string): Promise<database_record.DatabaseRecord | null> {
    const response = await database_record.GetDatabaseRecord({ databaseId, recordId }, this.config);
    unwrapVoid("getDatabaseRecord", response);
    return response.found ? (response.record ?? null) : null;
  }

  async listDatabaseRecords(
    req: database_record.ListDatabaseRecordsRequest
  ): Promise<database_record.ListDatabaseRecordsResponse> {
    const response = await database_record.ListDatabaseRecords(req, this.config);
    unwrapVoid("listDatabaseRecords", response);
    return response;
  }

  async listPublicDatabaseRecords(
    req: database_record.ListPublicDatabaseRecordsRequest
  ): Promise<database_record.ListPublicDatabaseRecordsResponse> {
    const response = await database_record.ListPublicDatabaseRecords(req, this.config);
    unwrapVoid("listPublicDatabaseRecords", response);
    return response;
  }

  /**
   * Records the gauge sample for one minute of the open segment. Rejects with
   * `failed_precondition` when no segment is open, and returns the stored row
   * with `created` false when the minute was already sampled.
   */
  async recordStreamGaugeSample(
    req: stream_gauge.RecordStreamGaugeSampleRequest
  ): Promise<stream_gauge.RecordStreamGaugeSampleResponse> {
    const response = await stream_gauge.RecordStreamGaugeSample(req, this.config);
    unwrapVoid("recordStreamGaugeSample", response);
    return response;
  }

  /**
   * A session's gauge samples, oldest first, resolved through its segments,
   * or null when db-proxy has no session with that id.
   */
  async findStreamGaugeSamples(streamSessionId: string): Promise<stream_gauge.StreamGaugeSample[] | null> {
    const response = await nullWhenMissing("findStreamGaugeSamples", () =>
      stream_gauge.ListStreamGaugeSamples({ streamSessionId }, this.config)
    );
    if (response === null) {
      return null;
    }
    unwrapVoid("findStreamGaugeSamples", response);
    return response.samples ?? [];
  }

  async listLocalUISettings(namespace: string): Promise<local_ui_setting.LocalUISetting[]> {
    const response = await local_ui_setting.ListLocalUISettings({ namespace }, this.config);
    unwrapVoid("listLocalUISettings", response);
    return response.settings ?? [];
  }

  /** A live setting, or null when the key was never written or is a tombstone. */
  async findLocalUISetting(namespace: string, key: string): Promise<local_ui_setting.LocalUISetting | null> {
    try {
      const response = await local_ui_setting.GetLocalUISetting({ namespace, key }, this.config);
      return unwrap("findLocalUISetting", response, response.setting);
    } catch (err) {
      const failure = toError(err, "findLocalUISetting");
      if (failure instanceof DbError && failure.code === "not_found") {
        return null;
      }
      throw failure;
    }
  }

  /** A conflict is an answer, not a failure: it resolves with `conflict` true. */
  async setLocalUISetting(
    req: local_ui_setting.SetLocalUISettingRequest
  ): Promise<local_ui_setting.SetLocalUISettingResponse> {
    const response = await local_ui_setting.SetLocalUISetting(req, this.config);
    unwrapVoid("setLocalUISetting", response);
    return response;
  }

  /** As `setLocalUISetting`, storing a tombstone. */
  async deleteLocalUISetting(
    req: local_ui_setting.DeleteLocalUISettingRequest
  ): Promise<local_ui_setting.DeleteLocalUISettingResponse> {
    const response = await local_ui_setting.DeleteLocalUISetting(req, this.config);
    unwrapVoid("deleteLocalUISetting", response);
    return response;
  }

  async listLocalUISettingChanges(
    req: local_ui_setting.ListLocalUISettingChangesRequest
  ): Promise<{ settings: local_ui_setting.LocalUISetting[]; hasMore: boolean }> {
    const response = await local_ui_setting.ListLocalUISettingChanges(req, this.config);
    unwrapVoid("listLocalUISettingChanges", response);
    return { settings: response.settings ?? [], hasMore: response.hasMore ?? false };
  }

  /**
   * Copies a closed session's per-viewer totals and timeline out of the raw
   * event log into permanent tables, rebuilding any earlier copy, so its
   * analytics outlive the log's retention window. Null for an unknown
   * session. Rejects with `failed_precondition` for the open session, and for
   * one whose raw events are already being pruned, whose copy then stands.
   */
  async compactStreamSession(streamSessionId: string): Promise<user_event.CompactStreamSessionResponse | null> {
    const response = await nullWhenMissing("compactStreamSession", () =>
      user_event.CompactStreamSession({ streamSessionId }, this.config)
    );
    if (response === null) {
      return null;
    }
    unwrapVoid("compactStreamSession", response);
    return response;
  }

  /** Channel totals for the time a session owns, or null for an unknown session. */
  async findStreamSessionEventTotals(streamSessionId: string): Promise<user_event.StreamSessionEventTotals | null> {
    const response = await nullWhenMissing("findStreamSessionEventTotals", () =>
      user_event.GetStreamSessionEventTotals({ streamSessionId }, this.config)
    );
    if (response === null) {
      return null;
    }
    return unwrap("findStreamSessionEventTotals", response, response.totals);
  }

  /**
   * One viewer's totals for a session, or lifetime without one. Null only
   * for an unknown session: a viewer with no events has zero totals.
   */
  async findViewerEventTotals(
    req: user_event.GetViewerEventTotalsRequest
  ): Promise<user_event.ViewerEventTotals | null> {
    const response = await nullWhenMissing("findViewerEventTotals", () =>
      user_event.GetViewerEventTotals(req, this.config)
    );
    if (response === null) {
      return null;
    }
    return unwrap("findViewerEventTotals", response, response.totals);
  }

  /** Viewers ranked by the metric, highest first, or null for an unknown session. */
  async findViewerLeaderboard(
    req: user_event.ListViewerLeaderboardRequest
  ): Promise<user_event.LeaderboardEntry[] | null> {
    const response = await nullWhenMissing("findViewerLeaderboard", () =>
      user_event.ListViewerLeaderboard(req, this.config)
    );
    if (response === null) {
      return null;
    }
    unwrapVoid("findViewerLeaderboard", response);
    return response.entries ?? [];
  }

  /**
   * The events a session's totals count, oldest first, and how many there are
   * in all, or null for an unknown session.
   */
  async findStreamSessionUserEvents(
    req: user_event.ListStreamSessionUserEventsRequest
  ): Promise<{ events: user_event.UserEvent[]; total: bigint } | null> {
    const response = await nullWhenMissing("findStreamSessionUserEvents", () =>
      user_event.ListStreamSessionUserEvents(req, this.config)
    );
    if (response === null) {
      return null;
    }
    unwrapVoid("findStreamSessionUserEvents", response);
    return { events: response.events ?? [], total: response.total };
  }

  /**
   * A page of the event log, newest first: the latest events at or after
   * `since` (the whole log without it) of `eventTypes` (every type without
   * them), older than `before` when it is set. `total` counts the span, and
   * `more` says whether an older page follows.
   */
  async listRecentUserEvents(
    req: Partial<user_event.ListRecentUserEventsRequest>
  ): Promise<{ events: user_event.UserEvent[]; total: bigint; more: boolean }> {
    // The generated encoder writes only the fields present; its signature
    // asks for every field only because protoscript types requests that way.
    const response = await user_event.ListRecentUserEvents(req as user_event.ListRecentUserEventsRequest, this.config);
    unwrapVoid("listRecentUserEvents", response);
    return { events: response.events ?? [], total: response.total, more: response.more };
  }

  async upsertWidgetStatus(req: widget_status.UpsertWidgetStatusRequest): Promise<widget_status.WidgetStatusResponse> {
    return widget_status.UpsertWidgetStatus(req, this.config);
  }

  async getWidgetStatus(req: widget_status.GetWidgetStatusRequest): Promise<widget_status.WidgetStatusResponse> {
    return widget_status.GetWidgetStatus(req, this.config);
  }

  async listWidgetStatus(req: widget_status.ListWidgetStatusRequest): Promise<widget_status.ListWidgetStatusResponse> {
    return widget_status.ListWidgetStatus(req, this.config);
  }

  async listWidgets(req: module_widget.ListWidgetsRequest): Promise<module_widget.ListWidgetsResponse> {
    return module.ListWidgets(req, this.config);
  }

  async deleteWidgetStatus(req: widget_status.DeleteWidgetStatusRequest): Promise<common.ResponseStatus> {
    return widget_status.DeleteWidgetStatus(req, this.config);
  }

  async getUser(req: user.GetUserRequest): Promise<user.User> {
    const response = await user.GetUser(req, this.config);
    return unwrap("getUser", response, response.user);
  }

  async getUserTreatsSummary(req: treat.GetUserTreatsSummaryRequest): Promise<treat.TreatsSummaryResponse> {
    return treat.GetUserTreatsSummary(req, this.config);
  }

  async awardTreat(req: treat.AwardTreatRequest): Promise<void> {
    unwrapVoid("awardTreat", await treat.AwardTreat(req, this.config));
  }

  async listModules(stateFilter?: string): Promise<module.Module[]> {
    const resp = await module.ListModules({ state: stateFilter ?? "" }, this.config);
    return resp.modules;
  }

  async getModule(id: string): Promise<module.Module | null> {
    const resp = await module.GetModule({ id }, this.config);
    return resp.module ?? null;
  }

  async getModuleByName(name: string): Promise<module.Module | null> {
    const resp = await module.GetModuleByName({ name }, this.config);
    return resp.module ?? null;
  }

  /** The installed module with this manifest id (e.g. `twitch_platform`), or null when none is installed. */
  async findModuleByModuleId(moduleId: string): Promise<module.Module | null> {
    let response: module.ModuleResponse;
    try {
      response = await module.GetModuleByModuleId({ moduleId }, this.config);
    } catch (err) {
      const failure = toError(err, "findModuleByModuleId");
      if (failure instanceof DbError && failure.code === "not_found") {
        return null;
      }
      throw failure;
    }
    return unwrap("findModuleByModuleId", response, response.module);
  }

  async getModuleByModuleKey(moduleKey: string): Promise<module.Module | null> {
    try {
      const resp = await module.GetModuleByModuleKey({ moduleKey }, this.config);
      return resp.module ?? null;
    } catch {
      return null;
    }
  }

  /** Stores `key`, sealed, on the module row `id` installed from `listingId`. */
  async setModuleMarketplaceLicenseKey(id: string, listingId: string, key: string): Promise<void> {
    const status = await module.SetModuleMarketplaceLicenseKey(
      { moduleId: id, marketplaceListingId: listingId, marketplaceLicenseKey: key },
      this.config
    );
    unwrapVoid("setModuleMarketplaceLicenseKey", { status });
  }

  /** `moduleId` is the manifest id. */
  async listModuleItemVersions(moduleId: string): Promise<module_removal.ModuleVersion[]> {
    const response = await module_removal.ListModuleVersions({ moduleId }, this.config);
    unwrapVoid("listModuleItemVersions", response);
    return response.versions;
  }

  async swapModuleItemVersion(moduleId: string, type: module_removal.ModuleItemType, id: string): Promise<void> {
    unwrapVoid("swapModuleItemVersion", {
      status: await module_removal.UseModuleVersion({ moduleId, type, id }, this.config),
    });
  }

  /**
   * Resources owned by this module that are still referenced externally
   * (workflows, commands, etc.). `moduleId` is the engine modules.id UUID.
   */
  async checkModuleResourceUsage(moduleId: string): Promise<
    Array<{
      resourceId: string;
      resourceType: string;
      resourceName: string;
      resourceDisplayName?: string;
      usedBy: Array<{
        sourceType: string;
        sourceId: string;
        sourceName: string;
        context: string;
      }>;
    }>
  > {
    const resp = await module.CheckModuleResourceUsage({ moduleId }, this.config);
    return (resp.inUse ?? []).map((row) => ({
      resourceId: row.resourceId,
      resourceType: row.resourceType,
      resourceName: row.resourceName,
      resourceDisplayName: row.resourceDisplayName || undefined,
      usedBy: (row.usedBy ?? []).map((u) => ({
        sourceType: u.sourceType,
        sourceId: u.sourceId,
        sourceName: u.sourceName,
        context: u.context,
      })),
    }));
  }

  async listTriggers(createdByType?: string, createdByRef?: string): Promise<module_trigger.Trigger[]> {
    const resp = await module.ListTriggers(
      { createdByType: createdByType ?? "", createdByRef: createdByRef ?? "" },
      this.config
    );
    return resp.triggers;
  }

  async listActions(createdByType?: string, createdByRef?: string): Promise<module_action.Action[]> {
    const resp = await module.ListActions(
      { createdByType: createdByType ?? "", createdByRef: createdByRef ?? "" },
      this.config
    );
    return resp.actions;
  }

  async findOrCreateByWoofx3UIUserId(woofx3UIUserId: string): Promise<{ id: string }> {
    const resp = await user.FindOrCreateByWoofx3UIUserId({ woofx3UiUserId: woofx3UIUserId }, this.config);
    if (!resp.user || resp.status?.code !== "OK") {
      throw new Error(`findOrCreateByWoofx3UIUserId failed: ${resp.status?.message ?? "unknown error"}`);
    }
    return { id: resp.user.id };
  }

  async setSetting(key: string, value: string, userId?: string): Promise<void> {
    unwrapVoid("setSetting", await this.writeSetting(key, value, userId));
  }

  /**
   * Write a setting, reporting whether it landed. For the settings screens,
   * which surface a failed save as `{ success: false }` rather than throwing.
   */
  async trySetSetting(key: string, value: string, userId?: string): Promise<boolean> {
    const response = await this.writeSetting(key, value, userId);
    return response.status?.code === "OK";
  }

  private async writeSetting(key: string, value: string, userId?: string): Promise<setting.SettingResponse> {
    return setting.SetSetting(
      {
        userId: userId ?? "",
        key,
        value: { stringValue: value },
      },
      this.config
    );
  }

  /**
   * Write a setting only when its key has none yet, and answer with the stored
   * value either way: concurrent first writers all get the value that won.
   */
  async setSettingIfAbsent(key: string, value: string): Promise<string> {
    const response = await setting.SetSetting(
      { userId: "", key, value: { stringValue: value }, onlyIfAbsent: true },
      this.config
    );
    const stored = response.setting?.value?.stringValue;
    if (!stored) {
      throw new Error(`setSettingIfAbsent: setting ${key} has no value after the write`);
    }
    return stored;
  }

  /** Remove a setting. Removing one that does not exist succeeds. */
  async deleteSetting(key: string): Promise<void> {
    unwrapVoid("deleteSetting", { status: await setting.DeleteSetting({ key }, this.config) });
  }

  async getSetting(key: string): Promise<string | null> {
    const resp = await setting.GetSetting({ key }, this.config);
    return resp.setting?.value?.stringValue ?? null;
  }

  async listSettings(keyPrefix: string): Promise<Record<string, string>> {
    const resp = await setting.ListSettingsByPrefix({ keyPrefix }, this.config);
    const result: Record<string, string> = {};
    for (const [key, value] of Object.entries(resp.settings ?? {})) {
      if (value != null) {
        result[key] = value;
      }
    }
    return result;
  }

  async createClient(req: clientPb.CreateClientRequest): Promise<clientPb.ClientResponse> {
    return clientPb.CreateClient(req, this.config);
  }

  async validateClient(clientId: string, clientSecret: string): Promise<clientPb.ClientResponse> {
    return clientPb.ValidateClient({ clientId, clientSecret }, this.config);
  }

  async listClients(): Promise<clientPb.ListClientsResponse> {
    return clientPb.ListClients({}, this.config);
  }

  async getClientByClientID(clientId: string): Promise<clientPb.ClientResponse> {
    return clientPb.GetClient({ clientId }, this.config);
  }

  async setClientEventsTarget(req: clientPb.SetClientEventsTargetRequest): Promise<clientPb.ClientResponse> {
    return clientPb.SetClientEventsTarget(req, this.config);
  }

  async deleteClient(id: string): Promise<common.ResponseStatus> {
    return clientPb.DeleteClient({ id }, this.config);
  }

  async mintOverlayToken(req: overlay_token.MintOverlayTokenRequest): Promise<overlay_token.OverlayTokenResponse> {
    return overlay_token.MintOverlayToken(req, this.config);
  }

  async revokeOverlayToken(req: overlay_token.RevokeOverlayTokenRequest): Promise<overlay_token.OverlayTokenResponse> {
    return overlay_token.RevokeOverlayToken(req, this.config);
  }

  async rotateOverlayToken(req: overlay_token.RotateOverlayTokenRequest): Promise<overlay_token.OverlayTokenResponse> {
    return overlay_token.RotateOverlayToken(req, this.config);
  }

  async listOverlayTokens(
    req: overlay_token.ListOverlayTokensRequest
  ): Promise<overlay_token.ListOverlayTokensResponse> {
    return overlay_token.ListOverlayTokens(req, this.config);
  }

  async resolveOverlayToken(
    req: overlay_token.ResolveOverlayTokenRequest
  ): Promise<overlay_token.ResolveOverlayTokenResponse> {
    return overlay_token.ResolveOverlayToken(req, this.config);
  }

  async listModuleSettings(
    req: module_setting.ListModuleSettingsRequest
  ): Promise<module_setting.ListModuleSettingsResponse> {
    return module_setting.ListModuleSettings(req, this.config);
  }

  async setModuleSetting(req: module_setting.SetModuleSettingRequest): Promise<module_setting.ModuleSettingRecord> {
    return module_setting.SetModuleSetting(req, this.config);
  }

  async createResourceInstance(
    req: module_resource_instance.CreateResourceInstanceRequest
  ): Promise<module_resource_instance.ResourceInstanceResponse> {
    return module.CreateResourceInstance(req, this.config);
  }

  async updateResourceInstance(
    req: module_resource_instance.UpdateResourceInstanceRequest
  ): Promise<module_resource_instance.ResourceInstanceResponse> {
    return module.UpdateResourceInstance(req, this.config);
  }

  async deleteResourceInstance(
    req: module_resource_instance.DeleteResourceInstanceRequest
  ): Promise<common.ResponseStatus> {
    return module.DeleteResourceInstance(req, this.config);
  }

  async listAllResourceInstances(
    req: module_resource_instance.ListAllResourceInstancesRequest
  ): Promise<module_resource_instance.ListResourceInstancesResponse> {
    return module.ListAllResourceInstances(req, this.config);
  }

  async listResourceInstancesByModule(
    moduleId: string
  ): Promise<module_resource_instance.ListResourceInstancesResponse> {
    return module.ListResourceInstancesByModule({ moduleId }, this.config);
  }
}
