// Shared API Types for woofx3 UI and Backend

import type { PlatformAccessInfo } from "./action-access";
import type { ApiKeySummary, CreateApiKeyRequest, CreatedApiKey, RevokeApiKeyResult } from "./api-keys";
import type { EngineCapabilities } from "./capabilities";
import type { ActionStep, CommandSnapshot, CommandVisibility } from "./command";
import type {
  ConfigBundle,
  ConfigExportOptions,
  ConfigImportOptions,
  ConfigImportPlan,
  ConfigImportResult,
} from "./config-bundle";
import type {
  DatabaseRecord,
  DatabaseRecordCreate,
  DatabaseRecordCreateResult,
  DatabaseRecordDeleteResult,
  DatabaseRecordPage,
  DatabaseRecordsQuery,
  DatabaseRecordUpdate,
  DatabaseRecordUpdateResult,
} from "./databases";
import type { EngineEventSubscribeOptions, EngineEventSubscriber, EngineRequestAnswer } from "./engine-events";
import type { LogAccess, LogAccessScope, LogFileInfo, LogPage, LogQuery } from "./logs";
import type { MarketplaceAuthorQuery, MarketplaceCatalogQuery } from "./marketplace-catalog";
import type { ModerationActionRecord, ModerationConfig } from "./moderation-config";
import type {
  DecidePairingRequest,
  DecidePairingResponse,
  ListPendingPairingsResponse,
  LookupPairingRequest,
  LookupPairingResponse,
} from "./pairing";
import type { PlatformGatewayResult, SendToPlatformsParams } from "./platform-gateway";
import type { RegisterClientOptions } from "./rpc";
import type {
  EventLogPage,
  EventLogQuery,
  EventLogSelection,
  EventLogSettings,
  StreamEventSubscriber,
} from "./stream-events";
import type { TwitchDeviceLoginStartResult, TwitchDeviceLoginStateResult } from "./twitch-device-login";
import type {
  TwitchAddBlockedTermParams,
  TwitchBanUserParams,
  TwitchChatPinParams,
  TwitchCreateStreamMarkerParams,
  TwitchGetBlockedTermsParams,
  TwitchGetChattersParams,
  TwitchGetGamesParams,
  TwitchGetUsersParams,
  TwitchHelixResult,
  TwitchModifyChannelInformationParams,
  TwitchRemoveBlockedTermParams,
  TwitchSearchCategoriesParams,
  TwitchSendChatAnnouncementParams,
  TwitchSendChatMessageParams,
  TwitchSendShoutoutParams,
  TwitchUnbanUserParams,
  TwitchUpdateChatSettingsParams,
} from "./twitch-helix";
import type {
  ActionDefinition,
  AlertSnapshot,
  ModuleResourceUsage,
  ResourceInstanceDefinition,
  SceneSnapshot,
  TriggerDefinition,
  WidgetBehaviorKinds,
  WorkflowRunSnapshot,
  WorkflowRunStepSnapshot,
} from "./webhooks";
import type { TaskDefinition, WorkflowDefinition } from "./workflow-definition";

export type { ActionStep, CommandSnapshot, CommandVisibility } from "./command";

// ==================== Modules ====================

/**
 * Catalog row returned by getModules. `category` is optional because
 * engine-side mapping from the DB module record doesn't always have it
 * populated — the workflow builder defaults to "General" when missing.
 */
export interface Module {
  id: string;
  name: string;
  description: string;
  category?: string;
  version: string;
  author: string;
  isInstalled: boolean;
  iconUrl: string;
  /**
   * The marketplace listing an installed module came from, and that
   * listing's edition. Absent for a module that did not come from the
   * marketplace or was installed before the engine recorded it.
   */
  marketplaceListingId?: string;
  marketplaceEdition?: number;
  /** The custom module resource the module was installed from; see `EngineModuleSummary.uploadResourceId`. */
  uploadResourceId?: string;
}

export interface ModuleSetting {
  id: string;
  moduleId: string;
  key: string;
  /** Always empty for a `secret` setting; its value never leaves the engine. */
  value: string;
  valueType: string;
  /** Whether a value is stored — the only way to tell for a `secret` setting. */
  isSet?: boolean;
}

export interface ModuleSettingsResponse {
  settings: ModuleSetting[];
}

/** One installed theme a widget's `theme` settings field can select. */
export interface WidgetThemeOption {
  /** Theme canonical id `{moduleId}:theme:{id}` — the value the field stores. */
  id: string;
  name: string;
  description: string;
  /** The module that ships the theme. */
  moduleId: string;
  moduleVersion: string;
  contractVersion: number;
  /**
   * False when the theme no longer fits the widget's current contract (the
   * widget's module was upgraded past it). A frame selecting it renders the
   * widget's defaults, so a picker should not offer it, and should flag it
   * when it is the stored value.
   */
  compatible: boolean;
  previewUrl: string | null;
}

export interface WidgetThemes {
  /** The widget canonical id the list is for. */
  widget: string;
  /** The widget's contract version, or null when it cannot be themed. */
  contractVersion: number | null;
  /** Ordered by name. Empty when nothing installed targets the widget. */
  themes: WidgetThemeOption[];
}

/** One file in an installed module's archive, path relative to the module root (where manifest.json is). */
export interface ModuleFileEntry {
  path: string;
  /** Uncompressed size in bytes. */
  size: number;
}

export interface ModuleFileList {
  /** False when the engine holds no archive for this module (e.g. bundled or legacy installs); files is then []. */
  available: boolean;
  /** Sorted by path, files only (no directory entries). */
  files: ModuleFileEntry[];
}

/**
 * What module storage holds across every module: the size of the engine's
 * module storage database, in bytes.
 */
export interface ModuleStorageUsage {
  bytes: number;
}

/** The bytes a `getModuleFile` reads as text at most. */
export const MODULE_FILE_TEXT_LIMIT_BYTES = 1024 * 1024;

/**
 * One file from an installed module, for a read-only viewer. `kind` says
 * whether `content` is present: only for valid UTF-8 with no NUL bytes and
 * no larger than `MODULE_FILE_TEXT_LIMIT_BYTES`.
 */
export type ModuleFileContent =
  | { path: string; size: number; kind: "text"; content: string }
  | { path: string; size: number; kind: "binary" }
  | { path: string; size: number; kind: "too_large" };

/**
 * An inbound HTTP request the control plane relays to a module's webhook
 * handler. See `Woofx3EngineApi.handleInboundWebhook`.
 */
export interface InboundWebhookRequest {
  /** Minted by the control plane per request; the handler's `ctx.event.id`. */
  deliveryId: string;
  method: "GET" | "POST";
  /** Lowercased names; every request header except `cookie`. */
  headers: Record<string, string>;
  /** One value per key (the first occurrence). */
  query: Record<string, string>;
  /** The request body as UTF-8, exactly as received. */
  rawBody: string;
}

/** The response the control plane sends back to the third party, unchanged. */
export interface InboundWebhookResponse {
  status: number;
  headers: Record<string, string>;
  body: string;
}

export interface ModulesQuery {
  category?: string;
  search?: string;
  installed?: boolean;
  page?: number;
  pageSize?: number;
}

export interface PaginatedModules {
  modules: Module[];
  total: number;
  page: number;
  pageSize: number;
}

// ==================== Workflows ====================

export interface WorkflowStats {
  runsToday: number;
  successRate: number;
}

/**
 * Workflow shape as returned by the engine's Api class (matches WorkflowItem
 * inside api/src/api.ts). `isEnabled` is the source-of-truth boolean;
 * `definition` is the canonical `WorkflowDefinition` JSON, or null if the
 * row exists but has no definition stored yet (shouldn't happen for
 * workflows created via the new RPC). `stats` and timestamps are always
 * populated by the engine.
 */
export interface Workflow {
  id: string;
  name: string;
  description: string;
  isEnabled: boolean;
  definition: WorkflowDefinition | null;
  /** See `WorkflowMutationResult.revision`. */
  revision?: number;
  stats: WorkflowStats;
  createdAt: string;
  updatedAt: string;
  /** The workflow groups it belongs to. Absent from an engine without `workflows.groups`. */
  groupIds?: string[];
  /** Set on a workflow that came with a module: `{moduleKey}:workflow:{manifestId}`. */
  projectionKey?: string;
}

export interface WorkflowsQuery {
  enabled?: boolean;
  page?: number;
  pageSize?: number;
}

export interface PaginatedWorkflows {
  workflows: Workflow[];
  total: number;
  page: number;
  pageSize: number;
}

/**
 * Create a workflow from a canonical `WorkflowDefinition`. The engine
 * mints the `id` server-side, so callers pass the definition without it.
 */
export interface CreateWorkflowInput {
  definition: Omit<WorkflowDefinition, "id">;
  correlationKey?: string;
}

/**
 * Update an existing workflow by replacing its canonical definition. The
 * definition's `id` must match the path id.
 */
export interface UpdateWorkflowInput {
  definition: WorkflowDefinition;
  correlationKey?: string;
  /**
   * The `revision` the edit was made from. When the workflow has moved on, the
   * update changes nothing and answers with a `WorkflowUpdateConflict`.
   */
  expectedRevision?: number;
}

/**
 * Minimal response for create/update CRUD round-trips. The full snapshot
 * (including timestamps) reaches Convex via the `workflow.*` webhook;
 * callers of the RPC only need id + definition + isEnabled to confirm
 * the engine accepted the mutation.
 */
export interface WorkflowMutationResult {
  id: string;
  definition: WorkflowDefinition;
  isEnabled: boolean;
  /** Counts changes to the steps and trigger. Absent from an engine that doesn't count them. */
  revision?: number;
}

/** An update refused because the workflow changed after the caller read it. `current` is what is stored now. */
export interface WorkflowUpdateConflict {
  conflict: true;
  current: WorkflowMutationResult;
}

/**
 * Row returned by getWorkflowRuns. `status` is `string` at the wire level;
 * known values today are "success" | "failed" | "running" but the engine
 * may add more (e.g. "cancelled", "timeout") without breaking the
 * contract.
 */
export interface WorkflowRun {
  id: string;
  workflowId: string;
  workflowName: string;
  status: string;
  startedAt: string;
  duration: number;
  trigger: string;
}

export interface WorkflowRunsQuery {
  workflowId?: string;
  limit?: number;
}

/**
 * A recorded run as `getWorkflowRun` returns it: the run, every step it
 * recorded in the order it ran them, and the alerts it fired. The run and its
 * steps are the snapshots `workflow.run.recorded`, `workflow.run.updated` and
 * `workflow.run.step.recorded` carry, read from the engine's stored history.
 */
export interface WorkflowRunDetail {
  /** `workflowName` is "" when the workflow has since been deleted. */
  run: WorkflowRunSnapshot & { workflowName: string };
  steps: WorkflowRunStepSnapshot[];
  /** Newest first, at most WORKFLOW_RUN_ALERT_LIMIT. */
  alerts: AlertSnapshot[];
}

/** Most alerts `getWorkflowRun` returns for one run; a run fires a handful at most. */
export const WORKFLOW_RUN_ALERT_LIMIT = 50;

/** Arguments to `listWorkflowRunSnapshots`. Every field is optional. */
export interface WorkflowRunSnapshotsQuery {
  /** Only this workflow's runs. A workflow with no recorded runs lists none. */
  workflowId?: string;
  /** At most this many runs, 1 to WORKFLOW_RUN_SNAPSHOT_MAX_LIMIT. Default WORKFLOW_RUN_SNAPSHOT_DEFAULT_LIMIT. */
  limit?: number;
}

export const WORKFLOW_RUN_SNAPSHOT_DEFAULT_LIMIT = 50;
/**
 * Most runs one `listWorkflowRunSnapshots` call returns. db-proxy reads every
 * listed run's steps along with it, so the bound keeps one history read from
 * costing a query per run without end.
 */
export const WORKFLOW_RUN_SNAPSHOT_MAX_LIMIT = 200;

/**
 * Every trigger and action a workflow can use, and the module functions an
 * action can call, as `getWorkflowCatalog` returns them in one read. Triggers
 * fired by inbound HTTP (`transport` `"webhook"`) are left out: nothing binds
 * to them.
 */
export interface WorkflowCatalog {
  triggers: TriggerDefinition[];
  actions: ActionDefinition[];
  functions: AvailableFunction[];
}

/**
 * Whether the engine could load a stored workflow. `"error"` means the saved
 * definition is not running as saved: usually it never fires (unreadable,
 * refused, or its trigger could not be registered), though a refused update
 * can leave an earlier version running.
 */
export type WorkflowHealthStatus = "ok" | "error";

/**
 * One workflow's health, as returned by getWorkflowHealth and carried by the
 * `workflow.health.changed` and `workflow.health.reported` webhooks.
 *
 * A workflow with no entry is ok as far as the engine knows: disabled,
 * deleted, and healthy workflows all look the same here. Only an `"error"`
 * entry needs showing.
 */
export interface WorkflowHealth {
  workflowId: string;
  status: WorkflowHealthStatus;
  /** The engine's refusal, verbatim. Present only when status is "error". */
  reason?: string;
  /** ISO 8601. When the current status (and reason) began. */
  since: string;
}

// ==================== Twitch ====================

/**
 * Mirrors Twurple's `AccessTokenWithUserId` shape — what
 * `bootstrap()` parses from the engine's `twitch_token` setting and
 * passes to `RefreshingAuthProvider.addUserForToken`. Field names
 * match Twurple's expectations verbatim.
 */
export interface TwitchAccessToken {
  accessToken: string;
  /**
   * Absent when the dashboard keeps the refresh token itself and the engine
   * asks it for fresh tokens (`twitch.token.requested`).
   */
  refreshToken?: string;
  scope: string[];
  expiresIn: number;
  obtainmentTimestamp: number;
  userId: string;
  /**
   * The Twitch app that issued the token. Present when the token comes from a
   * dashboard: the engine then refreshes through that dashboard rather than
   * with Twitch app credentials of its own.
   */
  clientId?: string;
}

/**
 * The linked Twitch account as `getTwitchLink` describes it: who it is and
 * what it may do, never its tokens.
 */
export interface TwitchLinkedAccount {
  /** The broadcaster's Twitch user id. */
  userId: string;
  /**
   * The account's login, display name and avatar (an `https:` URL), from
   * Helix. Null when the engine could not ask Twitch (the engine's Twitch connection is
   * not running, or Twitch refused); the link itself is still there.
   */
  login: string | null;
  displayName: string | null;
  profileImageUrl: string | null;
  /** The scopes the token was granted. */
  scopes: string[];
  /** Milliseconds since the epoch when the current access token expires; null when it does not. */
  expiresAt: number | null;
  /**
   * Milliseconds since the epoch when renewing the token was refused, so the
   * link no longer works and the streamer has to link Twitch again; null
   * while it works. Kept in memory: after a restart it is null again until
   * the next renewal is refused.
   */
  authFailedAt: number | null;
}

/**
 * `getTwitchLink`'s answer. `revision` is the link's current revision, the
 * one `twitch.link.changed` deliveries are ordered by: a consumer that read
 * this ignores any delivery at or below it.
 */
export type TwitchLinkInfo =
  | { linked: false; revision: number }
  | ({ linked: true; revision: number } & TwitchLinkedAccount);

// ==================== Actions ====================

/**
 * A request to run actions that belong to no workflow.
 *
 * The run is not recorded and reports no lifecycle: both are keyed by a
 * workflow id, and there is no workflow here. `triggerId` is the caller's own
 * correlation handle, echoed into the engine's logs.
 */
export interface RunActionsInput {
  actions: ActionStep[];
  /** Names the run in the engine's logs, e.g. `command:hug`. */
  label?: string;
  /** What the actions resolve `${trigger.data...}` against. */
  event?: {
    type?: string;
    source?: string;
    data?: Record<string, unknown>;
  };
  triggerId?: string;
}

// ==================== Commands ====================

export interface CreateCommandInput {
  command: string;
  /** The tasks the command's workflow runs. Takes precedence over `actions`;
   *  either one non-empty creates the workflow. */
  steps?: TaskDefinition[];
  /** Actions to run in order, for a writer that has nothing but actions. */
  actions?: ActionStep[];
  cooldown: number;
  priority?: number;
  enabled: boolean;
  visibility: CommandVisibility;
  groupIds?: string[];
  usernames?: string[];
  /** See `CommandSnapshot.argumentPattern` for the syntax/extraction rule
   * and naming restriction. Omit/empty string for a command with no named
   * arguments. */
  argumentPattern?: string;
  /** Echoed back on the `command.created` webhook so an optimistic local
   * insert can be reconciled without a re-fetch. */
  correlationKey?: string;
}

/**
 * Manifest descriptor for a UI field whose options are populated
 * dynamically. Today only `internal` (NATS request/reply via the
 * engine) is supported; `http` is reserved for future use.
 *
 * For `internal`, the engine publishes a CloudEvent on `request.event`
 * via NATS request/reply. Workers reply with `msg.respond(...)`. The
 * engine forwards the reply back to Convex via the
 * `engine.response.received` webhook, which lands in the originating
 * action's `transientEvents` row keyed on correlationKey.
 */
export interface FieldOptionsDescriptor {
  kind: "internal";
  request: {
    event: string;
    payload?: Record<string, unknown>;
  };
  timeoutMs?: number;
}

/**
 * The manifest declarations that can hold a field with a request behind it:
 * a trigger's `schema`, an action's `schema`, a widget's `settingsSchema`, a
 * resource kind's `schema`, and the module's `settings`.
 */
export type FieldOptionsDeclaration = "trigger" | "action" | "widget" | "resource" | "setting";

/**
 * Where a field whose options (or button press) the engine answers is
 * declared, in an installed module's manifest. The engine looks the field up
 * and sends the request that manifest declares, so a caller can only ask for
 * a request some installed module declared, never name one.
 *
 * `declarationId` is the trigger, action or widget `id`, or the resource
 * `kind`; a module setting has none, since `settings` is one list per module.
 */
export interface FieldOptionsReference {
  /** Manifest-local module id, the first segment of the module's canonical ids. */
  moduleId: string;
  declaration: FieldOptionsDeclaration;
  declarationId?: string;
  /** The field's `id` within that declaration. */
  fieldId: string;
}

/**
 * One function registered by an installed module. Aggregated across all
 * modules by `listAvailableFunctions`. `qualifiedName` is barkloader's
 * `module/function` lookup path in ModuleRegistry.
 */
export interface AvailableFunction {
  id: string;
  moduleId: string;
  moduleName: string;
  /** Stable manifest-local function id (was `functionName` before the
   * rename to align with `triggers.manifest_id` and
   * `actions.manifest_id`). Forms the canonical id
   * `{moduleId}:function:{manifestId}`. */
  manifestId: string;
  /** Display name of the function. Distinct from `manifestId`. */
  name: string;
  /** Slash-separated barkloader invoke path (`{moduleName}/{manifestId}`). */
  qualifiedName: string;
  runtime: string;
}

/**
 * A resource kind a module declares in its manifest's `resources[]`: the
 * definition an instance is created from. `module-manifest.ts` reads it.
 */
export interface ManifestResourceKind {
  kind: string;
  name: string;
  description: string;
  /** A lucide icon name, when the module chose one. */
  icon?: string;
  /**
   * Where in an instance's value the reading shown beside its name is: object
   * keys and list indexes joined by `.` (`display.summary`). Absent means the
   * whole value.
   */
  summaryPath?: string;
  /**
   * The create-instance form, as config fields: the vocabulary actions and
   * triggers declare. Passed through as the manifest holds it; the engine
   * never reads it.
   */
  schema: unknown[];
}

/**
 * A resource kind an installed module declares. Two modules may each declare
 * a kind of the same name; `moduleName` tells them apart.
 */
export interface DeclaredResourceKind extends ManifestResourceKind {
  /** The declaring module's manifest id, the first segment of its instances' canonical ids. */
  moduleName: string;
}

/**
 * Full-replace update of everything but the steps; the engine's UpdateCommand
 * proto requires every other field, so the contract mirrors that rather than
 * offering partial patches. Callers should send the merged result of (current
 * snapshot ∪ user changes). The steps change only when `steps` or `actions` is
 * given.
 */
export interface UpdateCommandInput {
  command: string;
  /** Replaces the tasks of the command's workflow, creating it when the command
   *  has none; an empty list removes it. Omit both this and `actions` to keep
   *  the steps as they are. */
  steps?: TaskDefinition[];
  /** Actions to run in order, replacing the steps; ignored with `steps`. */
  actions?: ActionStep[];
  cooldown: number;
  priority: number;
  enabled: boolean;
  visibility: CommandVisibility;
  groupIds?: string[];
  usernames?: string[];
  /** See `CommandSnapshot.argumentPattern`. */
  argumentPattern?: string;
  /** Echoed back on the `command.updated` webhook. */
  correlationKey?: string;
}

// ==================== Workflow groups ====================

/**
 * A workflow group, shown to streamers as an alert group: a named set of
 * triggers switched on and off together. A group moves its members' own
 * switches, which stay the only ones that decide whether a trigger runs:
 *
 * - Switching a group on switches on every trigger in it, first saving how
 *   each one was unless another group that is on already holds it.
 * - Switching it off puts each trigger back how it was, unless another group
 *   that is on still includes it.
 * - Adding a trigger to a group that is on switches it on; removing it, or
 *   deleting the group, lets go of it as switching the group off would.
 * - Switching a held trigger by hand also changes the state it goes back to.
 *
 * Needs the `workflows.groups` capability.
 */
export interface WorkflowGroup {
  id: string;
  name: string;
  description: string;
  enabled: boolean;
  /** Workflow ids, ordered by id. */
  memberIds: string[];
}

export interface CreateWorkflowGroupInput {
  name: string;
  description?: string;
  /** Echoed back on the `workflow_group.created` webhook. */
  correlationKey?: string;
}

export interface UpdateWorkflowGroupInput {
  name: string;
  description?: string;
  /** Echoed back on the `workflow_group.updated` webhook. */
  correlationKey?: string;
}

// ==================== Groups ====================

/**
 * A "user group" (role). Users are added to groups; commands (and other
 * resources in the future) are granted to groups. This is the only
 * permission concept the UI ever deals with directly - raw Casbin rules
 * are never exposed.
 */
export interface GroupSnapshot {
  id: string;
  name: string;
  description: string;
  createdAt: string;
  /**
   * Built-in groups are seeded once for the engine: `everyone`,
   * `subscriber`, `vip`, `moderator`, `broadcaster`. They cannot be renamed
   * or deleted - the engine refuses both, so a UI should render those
   * affordances as disabled rather than relying on the call failing.
   *
   * Membership of all but `everyone` is owned by the platform membership sync
   * and will be overwritten if edited by hand, so member management should be
   * disabled for built-ins too. `everyone` has no membership at all and
   * matches every user implicitly.
   */
  isBuiltIn: boolean;
}

export interface CreateGroupInput {
  name: string;
  description?: string;
  /** Echoed back on the `group.created` webhook. */
  correlationKey?: string;
}

export interface UpdateGroupInput {
  name: string;
  description?: string;
  /** Echoed back on the `group.updated` webhook. */
  correlationKey?: string;
}

/**
 * One stored Casbin rule, as returned by `listPermissions()`. `ptype` selects
 * the rule family - "p" is a policy (v0=subject, v1=object, v2=action,
 * v3=effect) and "g"/"g2" are grouping rules (v0=subject, v1=group). This is
 * a diagnostic/read-only view of the derived policy cache; the source of
 * truth is groups, group membership, and command grants.
 */
export interface PermissionRule {
  id: number;
  ptype: string;
  v0: string;
  v1: string;
  v2: string;
  v3: string;
  v4: string;
  v5: string;
}

export interface ListPermissionsQuery {
  /** Exact rule family, e.g. "p" or "g". Takes precedence over `ptypePrefix`. */
  ptype?: string;
  /** Rule-family prefix, e.g. "g" to match both "g" and "g2". */
  ptypePrefix?: string;
  /** Restrict to rules whose subject (v0) matches exactly. */
  subject?: string;
}

// ==================== Assets ====================

/**
 * One stored user asset, or a folder holding others.
 *
 * `url` and `thumbnailUrl` are derived rather than stored: the engine
 * keeps repository keys, and the public URL they map to depends on where
 * the overlay gateway is reachable. Both are null for a folder, for a
 * resource whose bytes have not landed yet, and for a module archive, which
 * is never served publicly.
 *
 * A thumbnail never appears as a resource of its own -- it is a field on
 * the resource it was derived from.
 */
export interface Resource {
  id: string;
  name: string;
  /** Containing folder, or null at the root of the tree. */
  parentId: string | null;
  isFolder: boolean;
  /** "image" | "video" | "audio" | "other" | "folder" | "custom_module". */
  kind: string;
  /** Empty for folders. */
  contentType: string;
  size: number;
  /** "pending" | "ready" | "failed". Folders are always "ready". */
  status: string;
  url: string | null;
  thumbnailUrl: string | null;
  createdAt: string;
  updatedAt: string;
}

export interface ResourcesQuery {
  /** Unset lists the root; set lists that folder's direct children. */
  folderId?: string | null;
  /** Unset lists every kind except "custom_module"; module archives are listed only when asked for. */
  kind?: string;
  search?: string;
  page?: number;
  pageSize?: number;
}

export interface PaginatedResources {
  resources: Resource[];
  total: number;
  page: number;
  pageSize: number;
}

/**
 * Permission to upload one object straight to storage.
 *
 * Identical whichever storage backend is configured: on S3 `uploadUrl`
 * is a presigned PUT at the bucket, on local disk it points back at the
 * engine's own token-guarded endpoint. Callers perform one PUT with
 * exactly `headers` and never branch on the provider.
 */
export interface UploadGrant {
  resource: Resource;
  uploadUrl: string;
  method: string;
  headers: Array<{ name: string; value: string }>;
  /** Unix seconds, absolute so callers need not reason about clock skew. */
  expiresAt: number;
}

/** A grant to upload a video's captured frame; it creates no resource of its own. */
export type PosterUploadGrant = Omit<UploadGrant, "resource">;

export interface RequestUploadUrlInput {
  name: string;
  contentType: string;
  parentId?: string | null;
  /**
   * Exact byte length of the upload. The grant is bound to it, so storage
   * refuses a body of any other length.
   */
  size: number;
  ttlSeconds?: number;
  /**
   * Declares the upload a module archive for the engine to install. It must
   * be `application/zip` and sit at the root. A module archive is counted in
   * `getResourceUsage` like any upload, but has no public URL and is left out
   * of a listing that does not ask for kind "custom_module". Every other kind
   * follows from `contentType`.
   */
  kind?: "custom_module";
}

/** What the engine's user assets hold: every file resource, pending or ready. */
export interface ResourceUsage {
  bytes: number;
  files: number;
}

// ==================== Scenes ====================

export interface SceneWidget {
  id: string;
  type: string;
  position: { x: number; y: number };
  size: { w: number; h: number };
}

export interface Scene {
  id: string;
  name: string;
  widgets: SceneWidget[];
  createdAt: string;
}

export interface ScenesQuery {
  page?: number;
  pageSize?: number;
}

export interface PaginatedScenes {
  scenes: Scene[];
  total: number;
  page: number;
  pageSize: number;
}

// ==================== Chat & Events ====================

export interface ChatMessage {
  id: string;
  user: string;
  message: string;
  timestamp: string;
  badges: string[];
  color: string;
}

/**
 * Real-time stream event delivered by the engine. Known types today:
 * "follow" | "subscription" | "donation" | "raid" | "cheer" | "gift"
 * (plus platform-specific extensions). Typed as `string` so new event
 * types from the engine don't break the contract.
 */
export interface StreamEvent {
  id: string;
  type: string;
  user: string;
  amount?: number;
  message?: string;
  timestamp: string;
}

export interface StreamEventsQuery {
  accountId: string;
  limit?: number;
  types?: string[];
}

// ==================== User Preferences ====================

export interface UserPreferences {
  email: boolean;
  push: boolean;
  workflow: boolean;
  marketing: boolean;
}

// ==================== Dashboard ====================

/**
 * Entry in a user's dashboard layout. The engine stores `config` as an
 * opaque per-widget-type payload; consumers render / edit it based on
 * `type`. Position / size are UI-local concerns and aren't persisted here.
 */
export interface DashboardModule {
  id: string;
  type: string;
  title: string;
  config?: Record<string, unknown>;
}

export interface DashboardStats {
  activeWorkflows: number;
  totalWorkflows: number;
  installedModules: number;
  totalModules: number;
  /**
   * Platform events -- cheers, follows, subs, gifts, raids, redemptions -- that
   * occurred in the 24 hours before the call. Chat is not counted.
   */
  recentEvents: number;
}

/** One platform event, as the dashboard's activity feed shows it. */
export interface RecentActivity {
  /** The event type, e.g. `bits.cheered`. */
  type: string;
  /** e.g. `twitch`. */
  platform: string;
  /** The viewer's display name. Null for an anonymous cheer or gift. */
  userName: string | null;
  /** Bits, gifted subs, raiders or channel points. Null when the event carries no quantity. */
  amount: number | null;
  /** ISO 8601. When the event happened. */
  timestamp: string;
}

// ==================== OBS ====================

/** The connectors host's connection to OBS. Mirrors ObsConnectionState in connectors/src/adapters/obs/connection.ts. */
export type ObsConnectionState = "connecting" | "connected" | "retrying" | "stopped";

/** What the dashboard collected when the streamer approved a module's OAuth integration. */
export interface ModuleOAuthAuthorization {
  code: string;
  /** The PKCE verifier the authorize request's challenge was made from. */
  codeVerifier: string;
  /** The redirect URI the authorize request named; the provider checks it matches. */
  redirectUri: string;
  /** The OAuth client to exchange as, when the dashboard supplies the app; otherwise the module's own. */
  clientId?: string;
  /**
   * Required with `clientId`: the token endpoint the dashboard checked when it
   * chose that app. The engine refuses the exchange unless the module's
   * installed `tokenUrl` is still the same.
   */
  tokenUrl?: string;
}

export interface ModuleOAuthConnected {
  connected: true;
  scope: string[];
}

/**
 * What a scenes-table row composes. A `scene` is shown by overlays; an
 * `alert` is a library entry an alert step's layout is copied from, and is
 * never an overlay page. Fixed at creation.
 */
export type CompositionKind = "scene" | "alert";

/**
 * An alert composition: the same document as a scene (widgets, layout,
 * behaviors) plus its inputs, the `{{id}}` placeholders a client fills in
 * when it copies the alert into a step. The JSON fields
 * are passed through as stored, like a scene's `widgetsJson`; the document
 * is edited through the editor socket (`getSceneEditorSession` takes an
 * alert's id as well as a scene's).
 */
export interface AlertComposition {
  id: string;
  name: string;
  description: string;
  /** The published placements, in stacking order, as the scene editor stores them. */
  widgetsJson: string;
  /** The published canvas: `width`, `height`, `backgroundColor`, and any other keys. */
  layoutJson: string;
  /** The published behaviors, a JSON object keyed by behavior id. */
  behaviorsJson: string;
  /** The inputs, a JSON array of input fields (`{ id, label, type, ... }`, the engine's ConfigField). */
  inputsJson: string;
  /** Whether the editor holds unpublished changes. A copy is taken from the published document. */
  hasDraft: boolean;
  createdByType: string;
  createdByRef: string;
}

/**
 * Returned by `getCompositionPreviewUrl`: sceneManager's composition preview
 * page with a token that opens it once. The page plays whatever composition
 * the page framing it posts, driven by the protocol in
 * `@woofx3/scene/runtime` (`preview-protocol.ts`).
 */
export interface CompositionPreviewUrl {
  /** Absolute: `{sceneManager public URL}/preview/composition?token=…`. */
  url: string;
  /** How long `url` may be loaded for; ask again to load the page after. */
  expiresInSeconds: number;
}

/**
 * Returned by `repairScene`. `backups` counts what was set aside, 0 when the
 * scene had nothing unreadable. `not_found`: no such scene. `unavailable`:
 * sceneManager did not answer or is shutting down; asking again can work.
 * `failed`: the backups or the write-back failed, and nothing was changed.
 */
export type SceneRepairResult =
  | { ok: true; backups: number }
  | { ok: false; reason: "not_found" | "unavailable" | "failed"; detail: string };

/** Returned by `getSceneEditorSession`. */
export interface SceneEditorSession {
  token: string;
  /** The editor socket, relative to sceneManager's public URL. */
  path: string;
  /** How long `token` may be presented for; ask again to reconnect after. */
  expiresInSeconds: number;
}

/**
 * One value a workflow can read as `${viewer.<path>}` about the viewer its
 * triggering event names: the viewer's `id`, `platform` and `name`, and each
 * active viewer fact, a fact `{owner}:fact:{slug}` at `{owner}.{slug}`.
 *
 * `${viewer.*}` holds values only when the trigger's `emits` marks exactly
 * one `string` field with `identity: "viewer"`. A fact the viewer has no
 * value for yet reads as null, as does `name` when neither the event nor the
 * db knows it.
 */
/** One form answer in a `UserPageSubmissionDelivery`. A checkbox's value is a boolean, any other type's a string. */
export interface UserPageSubmissionField {
  id: string;
  label: string;
  type: "text" | "textarea" | "select" | "checkbox";
  value: string | boolean;
}

/** One form submission from a public user page. Answers and viewer are viewer-supplied and untrusted. */
export interface UserPageSubmissionDelivery {
  /** Minted by the sender and the idempotency key: resending it records nothing new. */
  submissionId: string;
  pageId: string;
  /** The form widget's id. */
  formId: string;
  formTitle?: string;
  /** ISO 8601. */
  submittedAt: string;
  /** Null for an anonymous viewer. */
  viewer: { platform: string; platformUserId: string; displayName: string; roles: string[] } | null;
  /** At most 20, ids unique, each value at most 5000 characters. */
  fields: UserPageSubmissionField[];
}

export interface UserPageSubmissionReceipt {
  status: "recorded" | "duplicate";
}

export interface ViewerFact {
  /** The path after `viewer.`, e.g. `"id"` or `"user.apple_mentions"`. */
  path: string;
  name: string;
  /** Empty when the fact's author wrote none. */
  description: string;
  /** What the value is; a timestamp is epoch milliseconds, compared as a number. */
  valueKind: "string" | "number" | "timestamp";
  /**
   * Whether a fact counts over the viewer's lifetime or the current stream
   * session, in which case it reads the current session's value. Absent on
   * `id`, `platform` and `name`, which are not facts.
   */
  window?: "lifetime" | "session";
}

/**
 * Outcome of `getObsStatus`.
 *
 * - `state`: the connection's state, or `unanswered` when the scene manager did
 *   not reply, which says nothing about OBS itself.
 * - `failure`: why the last connect attempt failed: `authentication` when OBS
 *   refused the password, `unreachable` when nothing answered at `address` or
 *   the connection was lost. Null while connected and before any attempt failed.
 *   `relay` when the endpoint is routed through the companion and the relay
 *   could not open the bridge (the companion is not connected, or the relay
 *   refused).
 * - `address`: the `host:port` the scene manager last tried. Never includes the
 *   password. Through the companion it is the bridge's host, never a ticket.
 * - `route`: how the last attempt reached OBS: straight to the address in the
 *   module's settings, or through the companion's bridge. Absent before any
 *   attempt.
 */
export interface ObsStatus {
  state: ObsConnectionState | "unanswered";
  failure: "authentication" | "unreachable" | "relay" | null;
  address: string | null;
  route?: "direct" | "companion";
}

/** Where a client's events go instead of its callback URL; see `setEventsTarget`. */
export interface EventsTarget {
  url: string;
  token: string;
}

// ==================== Local endpoints ====================

/** Where a cloud engine reaches the companion's bridge, and which endpoints go through it. */
export interface RelayConfig {
  /** `https://c-xxxxxxxxxxxx.woofx3.tv`; the dialer opens `wss://…/bridge/<moduleId>/<endpointId>`. */
  bridgeOrigin: string;
  endpoints: RelayEndpoint[];
}

/** A module's `local[]` endpoint, named by the module's manifest id and the endpoint's `id`. */
export interface RelayEndpoint {
  moduleId: string;
  endpointId: string;
}

// ==================== Alert queue controls ====================

/**
 * Outcome of `skipCurrentAlert`. `ok` is false only when the request could not
 * act at all (no overlay is open, or the scene manager did not answer), and
 * `reason` then says why. With `ok` true, `skipped` counts the distinct alerts
 * that were playing and were ended; 0 means nothing was playing.
 */
export interface AlertSkipResult {
  ok: boolean;
  skipped: number;
  reason?: string;
}

/**
 * Outcome of `clearAlertQueue`. `cleared` counts the distinct alerts that were
 * waiting to play and were dropped; the alert playing when the request arrived
 * keeps playing. `ok`/`reason` as for `AlertSkipResult`.
 */
export interface AlertClearResult {
  ok: boolean;
  cleared: number;
  reason?: string;
}

/**
 * Outcome of `replayAlert`. With `ok` true the alert was queued on at least
 * one open overlay under the fresh envelope id `replayEnvelopeId`; otherwise
 * `reason` says why it will not play.
 */
export interface AlertReplayResult {
  ok: boolean;
  replayEnvelopeId?: string;
  reason?: string;
}

/** Arguments to `listAlerts`. Every field is optional. */
export interface AlertListQuery {
  /** At most this many alerts, 1 to ALERT_LIST_MAX_LIMIT. Default ALERT_LIST_DEFAULT_LIMIT. */
  limit?: number;
  /** Alerts to skip from the newest, for the next page. Default 0. */
  offset?: number;
  /** Only the alerts this workflow run fired (`AlertSnapshot.workflowId`). */
  workflowId?: string;
}

export const ALERT_LIST_DEFAULT_LIMIT = 50;
export const ALERT_LIST_MAX_LIMIT = 500;

/**
 * A page of `listAlerts`: the engine's recorded alerts, newest first, each the
 * snapshot the `alert.*` callbacks carry. `totalCount` counts every alert the
 * query matches, not only this page.
 */
export interface AlertListPage {
  alerts: AlertSnapshot[];
  totalCount: number;
  limit: number;
  offset: number;
}

/** Hours `getAlertOverview` covers when the caller names none. */
export const ALERT_OVERVIEW_DEFAULT_HOURS = 24;
/**
 * The longest window `getAlertOverview` covers: a week. Must match
 * MaxAlertCountHours in db/database/repository/alert_repository.go.
 */
export const ALERT_OVERVIEW_MAX_HOURS = 7 * 24;
/** The width of one `AlertOverview` bucket, and the alignment of `hourStart`. */
export const ALERT_OVERVIEW_BUCKET_MS = 60 * 60 * 1000;

/**
 * What an alert counts as in an overview. `failed` takes `timed_out` too.
 * `replayed` is neither a success nor a failure: an operator superseded that
 * row, and the replay is a row of its own. `inFlight` is still on its way;
 * `unconfirmed` was on its way but nothing has reported on it for long
 * enough that no report is coming.
 */
export type AlertOutcome = "completed" | "failed" | "skipped" | "replayed" | "inFlight" | "unconfirmed";

/** Alerts by outcome; `total` counts them all. */
export type AlertOverviewTotals = { total: number } & Record<AlertOutcome, number>;

/** One hour of an overview: the alerts created in it, and how many of those failed. */
export interface AlertOverviewBucket {
  /** Epoch milliseconds, on the hour. */
  start: number;
  total: number;
  failed: number;
}

/**
 * How alerts have gone lately, as `getAlertOverview` answers: totals by
 * outcome over the window, and one bucket per hour, oldest first.
 *
 * The window is `hours` whole hours from `since` (epoch milliseconds), ending
 * with the hour that starts at the caller's `hourStart`. Alerts are placed by
 * when the engine recorded them.
 */
export interface AlertOverview {
  hours: number;
  since: number;
  /** Always ALERT_OVERVIEW_BUCKET_MS. */
  bucketMs: number;
  /**
   * Whether the counts cover only part of the window. From the engine: the
   * window starts before its alert retention horizon, so settled alerts in
   * the earliest hours have been pruned and only those still on their way
   * are counted there.
   */
  truncated: boolean;
  totals: AlertOverviewTotals;
  buckets: AlertOverviewBucket[];
}

/**
 * One alert in the overlays' queue. `alertId` is its recorded row
 * (`AlertSnapshot.id`), or "" for a delivery queued before deliveries carried
 * their row; `envelopeId` is its envelope id either way.
 */
export interface AlertQueueEntry {
  alertId: string;
  envelopeId: string;
  /** ISO 8601. When an overlay first reported starting it; set only on a playing alert. */
  startedAt?: string;
}

/**
 * Outcome of `getAlertQueue`: the alerts the open overlays are playing and
 * the alerts waiting behind them, each counted once however many alert
 * widgets show it. With `ok` false the queue could not be read (no overlay is
 * open, or the scene manager did not answer), both lists are empty, and
 * `reason` says why.
 */
export interface AlertQueueState {
  ok: boolean;
  playing: AlertQueueEntry[];
  waiting: AlertQueueEntry[];
  reason?: string;
}

// ==================== Module lifecycle response types ====================

/**
 * Response from `installModuleZip`. The install runs asynchronously on the
 * engine — `success` only indicates the engine accepted the request. The
 * final outcome arrives via the `module.installed` / `module.install_failed`
 * webhook, correlated by `moduleKey`.
 */
export interface ModuleInstallZipResponse {
  success: boolean;
  message?: string;
  alreadyInstalled?: boolean;
}

/**
 * Response from `uninstallModule` / `uninstallEngineModule`. The actual
 * removal is asynchronous; the outcome arrives via the `module.deleted`
 * or `module.delete_failed` webhook, correlated by `moduleKey`.
 */
export interface UninstallModuleResponse {
  requested: boolean;
}

// ==================== Marketplace installs ====================

/**
 * The streamer's answer to one `ModuleCommandConflict` of a
 * `module.install_failed` event. `commandId` is the command they were asked
 * about; when another has the name by now, they are asked again.
 *
 * - `overwrite`: the module's steps replace the command's, whose access,
 *   cooldown and enabled flag stay. The command becomes the module's, so
 *   uninstalling the module deletes it.
 * - `append`: the module's steps run after the command's. The command becomes
 *   the streamer's, and keeps the module from being uninstalled while the
 *   steps are in it.
 * - `rename`: the module's command is registered as `renameTo` instead.
 */
export type ModuleCommandDecision = { manifestId: string; commandId: string } & (
  | { action: "overwrite" | "append" }
  | { action: "rename"; renameTo: string }
);

/**
 * Sending `commandDecisions`, empty on a first try, says the caller can ask
 * the streamer: a module command whose name is taken then fails the install
 * with `commandConflicts` before anything is written, and the same install is
 * sent again with a decision for each. Without the field such a command is
 * left out. Needs the `modules.commandConflicts` capability.
 */
export interface ModuleCommandDecisions {
  commandDecisions?: ModuleCommandDecision[];
}

/**
 * What a marketplace install needs from its caller. The approvals are every
 * permission and `local[]` endpoint id the streamer approved for this
 * listing, including those an installed version already held; the install is
 * refused while the archive declares one outside them.
 *
 * `buyerToken` is the short-lived marketplace token the dashboard minted for
 * the buyer. The engine forwards it to the marketplace unread and keeps
 * nothing.
 *
 * `licenseKey` is the listing's license key, from an earlier `acquire` or the
 * buyer's entitlements. With one the engine downloads with it and claims
 * nothing; without one it claims the listing itself, for the buyer when there
 * is a `buyerToken` and anonymously when there is not (only a free listing
 * can be claimed that way). A key from a purchase, upgrade or gift also needs
 * the buyer's `buyerToken`. Needs the `marketplace.licenseKeys` capability;
 * an engine without it ignores the key.
 */
export interface MarketplaceInstallRequest extends ModuleCommandDecisions {
  approvedPermissions: string[];
  approvedLocalEndpoints: string[];
  buyerToken?: string;
  licenseKey?: string;
}

/**
 * What the marketplace asks to be paid before a listing can be held, as its
 * `acquire` answers with 402. `id` is what a checkout is started with.
 * `expiresAt` is an ISO 8601 timestamp.
 */
export interface MarketplacePurchaseIntent {
  id: string;
  amountCents: number;
  currency: string;
  kind: "full" | "upgrade";
  expiresAt: string;
}

/**
 * The outcome of `installMarketplaceListing`.
 *
 * - `installed`: barkloader accepted the archive under `moduleKey`
 *   (`{moduleId}:{version}:{first 7 hex of sha256}`, where `moduleId` is the
 *   manifest id every edition of the module shares, the catalog's
 *   `moduleKey`); the install finishes asynchronously with
 *   `module.installed` or `module.install_failed`. A later edition of an
 *   installed module replaces it in place. `alreadyInstalled` when that key
 *   was installed before, in which case `module.installed` has already been
 *   sent.
 * - `needs_approval`: the archive declares permissions or local endpoints
 *   outside the approval, e.g. because the listing was republished after the
 *   streamer reviewed it. Nothing was installed.
 * - `payment_required`: the buyer must buy the listing first. Nothing was
 *   downloaded. `intent` is the purchase to pay, from an engine with the
 *   `marketplace.licenseKeys` capability talking to a marketplace that opens
 *   one.
 */
export type MarketplaceInstallResult =
  | { status: "installed"; moduleKey: string; alreadyInstalled?: boolean }
  | {
      status: "needs_approval";
      name: string;
      version: string;
      unapproved: string[];
      /** Ids of `local[]` endpoints outside the approval. */
      unapprovedLocalEndpoints: string[];
    }
  | { status: "payment_required"; name: string; version: string; intent?: MarketplacePurchaseIntent };

/** A `local[]` endpoint as an install review shows it: what the module reaches on the streamer's network. */
export interface MarketplaceLocalEndpoint {
  id: string;
  name: string;
  protocol: string;
}

/**
 * The license key an installed marketplace module was downloaded with, and
 * the listing it unlocks, as `getInstalledModuleLicense` answers.
 */
export interface MarketplaceModuleLicense {
  listingId: string;
  key: string;
}

/**
 * The outcome of `installMarketplaceBundle`. An overlay listing becomes a
 * scene and an alert listing an alert composition; `engineId` is the new
 * one's id.
 */
export type MarketplaceBundleInstallResult =
  | { status: "installed"; listingId: string; engineId: string; kind: "scene" | "alert" }
  | { status: "payment_required"; name: string; version: string };

/** Summary row returned by `listEngineModules`. */
export interface EngineModuleSummary {
  name: string;
  version: string;
  state: string;
  /** `"SYSTEM"` marks a module that ships with the engine and cannot be uninstalled. */
  createdByType: string;
  /**
   * Manifest-local module id (`woofx3`, `woofx3_twitch`), the first segment of
   * every canonical id this module owns. Distinct from the display `name`.
   */
  moduleId: string;
  /** Composite `{moduleId}:{version}:{sha7}` the module was installed under. */
  moduleKey: string;
  /**
   * The installed manifest, parsed; null when absent or unparseable.
   *
   * A manifest's `resources[]` is the only declaration of the resource kinds a
   * module provides, and the `module.installed` webhook carries no manifest —
   * so a mirror that never reads this one sees no kinds.
   */
  manifest: Record<string, unknown> | null;
  /** See `Module.marketplaceListingId`. */
  marketplaceListingId?: string;
  marketplaceEdition?: number;
  /**
   * The custom module resource the module was installed from with
   * `installModuleFromResource`. Absent for any other install. At most one of
   * this and `marketplaceListingId` is set. The resource cannot be deleted
   * while the module is installed.
   */
  uploadResourceId?: string;
}

// ==================== Stream / workflow response types ====================

export interface StreamStatus {
  isLive: boolean;
  uptime: string;
  viewerCount: number;
  startedAt?: string;
  /**
   * Current stream title from Helix `getStreamByUserId`. Optional —
   * the mock implementation omits it; older engines that pre-date the
   * Helix-backed impl will too.
   */
  streamTitle?: string;
  /**
   * Game / category name from Helix. Same optionality contract as
   * `streamTitle`.
   */
  gameName?: string;
  /**
   * Broadcaster's Twitch user id, echoed back so the UI can correlate
   * the row with its own platform-link record. Optional — same reasons
   * as the other extended fields.
   */
  twitchUserId?: string;
}

/**
 * One online span within a stream session: the stream went live at
 * `startedAt` and went down at `endedAt`. Offline is the gap between
 * segments, not a segment of its own.
 */
export interface StreamSessionSegment {
  id: string;
  /** ISO 8601. When the stream went live. */
  startedAt: string;
  /** ISO 8601. When the stream went down; null while it is still live. */
  endedAt: string | null;
}

/**
 * The logical span a broadcast belongs to. A session can cover several
 * online/offline cycles, and can be entirely offline, so whether and when the
 * stream was live is read from `segments`, not from the session's own times.
 *
 * Splits and merges move segments between sessions, so an id cached from an
 * earlier read may no longer exist.
 */
export interface StreamSession {
  id: string;
  /** `open` for the session events are being stamped with; at most one is. */
  status: "open" | "closed";
  /** ISO 8601. When the session began, which may predate its first segment. */
  startedAt: string;
  /** ISO 8601. When a later session replaced this one; null while open. */
  endedAt: string | null;
  /**
   * Oldest first. Empty means the session has never been live, which is a
   * different fact from "went offline long ago".
   */
  segments: StreamSessionSegment[];
}

export interface StreamSessionsQuery {
  /** Page size, 1-200. Defaults to 50. */
  limit?: number;
  /** Sessions to skip, newest first. Defaults to 0. */
  offset?: number;
}

/**
 * A page of sessions, newest first. The list is not append-only (a split
 * inserts a session and a merge removes one), so offset paging can skip or
 * repeat a session that changed between pages.
 */
export interface PaginatedStreamSessions {
  sessions: StreamSession[];
  total: number;
  limit: number;
  offset: number;
}

export interface AnalyticsSettings {
  /** Whether the start of a free trial counts as a sub. Off until the streamer turns it on. */
  countFreeTrials: boolean;
}

/**
 * What a stream session added up to. Events count toward the session that
 * owns the time they occurred in -- from the session's start until the one
 * that replaced it began -- so a split or merge after the fact is reflected
 * on the next read. Anonymous cheers and gifts are included.
 */
export interface StreamSessionTotals {
  sessionId: string;
  /** Bits cheered. */
  bits: number;
  cheers: number;
  /**
   * Subscriptions viewers pay for themselves: new subs that were not gifted,
   * resubs, and upgrades from Prime or from a gift. Gifted subs are only in `giftedSubs`, so the two
   * add up without counting a gift twice.
   */
  subs: number;
  /** Subs gifted, counted from the gifter's side. */
  giftedSubs: number;
  follows: number;
  raids: number;
  /** Viewers brought by those raids. */
  raiders: number;
  /**
   * Highest per-minute viewer count while live. Null when no minute of the
   * session was sampled with a viewer count.
   */
  peakViewers: number | null;
  /** Mean of the sampled per-minute viewer counts, rounded. Null as above. */
  averageViewers: number | null;
  /** Minutes sampled with a viewer count; what the two figures above cover. */
  viewerSampleMinutes: number;
}

export interface ViewerTotalsQuery {
  /** e.g. `twitch`. */
  platform: string;
  /** The viewer's id on `platform`. */
  platformUserId: string;
  /** Totals for one session. Omit for the viewer's lifetime totals. */
  sessionId?: string;
}

/** What one viewer gave. Anonymous cheers and gifts are never attributed. */
export interface ViewerTotals {
  platform: string;
  platformUserId: string;
  /** The name on the viewer's most recent event; null when none carried one. */
  userName: string | null;
  /** The session the totals cover; null for lifetime. */
  sessionId: string | null;
  bits: number;
  cheers: number;
  giftedSubs: number;
  /** Gift events: one community gift of five subs is one gift. */
  gifts: number;
}

export type LeaderboardMetric = "bits" | "giftedSubs";

export interface LeaderboardQuery {
  metric: LeaderboardMetric;
  /** Rank one session. Omit for a lifetime leaderboard. */
  sessionId?: string;
  /** Keep viewers whose total is at least this, e.g. "gifted 5 or more". Integer >= 1; defaults to 1. */
  minTotal?: number;
  /** 1-100. Defaults to 10. */
  limit?: number;
}

export interface LeaderboardEntry {
  platform: string;
  platformUserId: string;
  /** The name on the viewer's most recent event; null when none carried one. */
  userName: string | null;
  /** Bits, or subs gifted. */
  total: number;
  /** The events behind `total`: cheers, or gifts. */
  events: number;
}

export interface Leaderboard {
  metric: LeaderboardMetric;
  /** The session ranked; null for lifetime. */
  sessionId: string | null;
  minTotal: number;
  /** Highest total first; ties by platform, then platform user id. */
  entries: LeaderboardEntry[];
}

/**
 * One sampled minute of a live segment. A minute with no entry was not
 * sampled, which is not the same as zero; a null metric is one whose read
 * failed that minute.
 */
export interface StreamGaugeSample {
  /** ISO 8601, truncated to the minute. */
  sampledAt: string;
  viewerCount: number | null;
  followerTotal: number | null;
  subscriberTotal: number | null;
  subscriberPoints: number | null;
}

/**
 * What a session event was, in the terms the session totals count it:
 * `sub` is a sub a viewer took out, renewed or upgraded themselves, and `giftedSubs` is
 * one gift from the gifter's side, however many subs it held.
 */
export type StreamSessionEventKind = "cheer" | "follow" | "sub" | "giftedSubs" | "raid";

export interface StreamSessionEvent {
  /** ISO 8601. */
  occurredAt: string;
  kind: StreamSessionEventKind;
  /** The name on the event; null when it carried none, as for an anonymous cheer or gift. */
  userName: string | null;
  /** Bits for a cheer, subs for a gift, raiders for a raid; null for the kinds that carry none. */
  amount: number | null;
}

export interface StreamSessionEventsQuery {
  sessionId: string;
  /** 1-1000. Defaults to 500. */
  limit?: number;
}

export interface StreamSessionEvents {
  sessionId: string;
  /** Oldest first, at most `limit` of them. */
  events: StreamSessionEvent[];
  /** Every counted event in the session, so a caller can say how many `events` left out. */
  total: number;
}

/**
 * Optional behaviour for `triggerWorkflowByName`.
 *
 * Supplying `triggerData` or `dryRun` makes the call wait for the engine to
 * answer, so the response says whether the run started and with which
 * execution id.
 */
export interface TriggerWorkflowOptions {
  /**
   * Sample payload for the run's trigger. The run starts from an event of the
   * workflow's own trigger type with this as its data, so `${trigger.data...}`
   * resolves exactly as it would for a real event, and the trigger's
   * conditions are evaluated against it. Only the named workflow runs: no
   * other workflow listening for the same event sees it. At most
   * `MAX_TRIGGER_DATA_BYTES` as JSON.
   */
  triggerData?: Record<string, unknown>;
  /** The sample event's platform ("twitch", ...), for `${trigger.platform}` conditions. */
  platform?: string;
  /**
   * Run even when `triggerData` does not satisfy the trigger conditions.
   * Default false: an unmatched sample is answered with `conditions_not_met`
   * and the unmet conditions, which is how a creator tests the "doesn't
   * match" path.
   */
  skipConditions?: boolean;
  /**
   * What started the run ("test", "dashboard", ...), recorded as its
   * `triggeredBy`. The same value the positional `triggeredBy` carries; give
   * one or the other, or the same value in both.
   */
  origin?: string;
  /**
   * Run without side effects. The engine decides what that means, never the
   * workflow's modules:
   * - actions that change something (chat, alerts, published events, module
   *   functions, and any action not declared side-effect free) are not called;
   *   each step records `{ dryRun: true, wouldDo: "<sentence>" }` instead.
   *   Parameters the real action would refuse still fail the step.
   * - waits complete at once, recording what they would have waited for.
   * The run is recorded with `dryRun: true` (see `WorkflowRunSnapshot`), and a
   * replay of it is a dry run too. A later step that reads a skipped step's
   * real output fails to resolve.
   */
  dryRun?: boolean;
  /**
   * Mark the run's trigger event as a simulation (`simulated` on the event's
   * envelope). Every step runs as it would for a real event; what a simulation
   * means is up to whatever reads the event. Needs `triggerData`.
   *
   * Send it only to an engine that lists the `workflows.simulatedRun`
   * capability: an older one ignores it and runs the workflow for real.
   */
  simulated?: boolean;
}

/** Most bytes `TriggerWorkflowOptions.triggerData` may encode to as JSON. */
export const MAX_TRIGGER_DATA_BYTES = 16 * 1024;

/** A trigger condition a sample payload did not satisfy. */
export interface UnmetTriggerCondition {
  field: string;
  operator: string;
  value: unknown;
  /** Set when the condition could not be evaluated, e.g. an unknown operator. */
  error?: string;
}

export interface TriggerWorkflowResponse {
  /**
   * The engine's id for the run, when the engine answered: set for `started`.
   * Empty for `requested` -- a published request is started asynchronously
   * after this call has returned, so correlate on `triggerId` instead; it is
   * the id the run's lifecycle is reported against.
   */
  executionId: string;
  /**
   * `requested`: published without waiting for the engine (no options given).
   * `started`: the engine began the run.
   * `conditions_not_met`: `triggerData` failed the trigger conditions and no
   * run started; see `unmetConditions`.
   */
  status: "requested" | "started" | "conditions_not_met";
  message: string;
  /** Correlation handle for the requested run. See `executionId`. */
  triggerId: string;
  /** The event type the run started from; set when the engine answered. */
  eventType?: string;
  /** Every condition the sample failed; set for `conditions_not_met`. */
  unmetConditions?: UnmetTriggerCondition[];
  /** True when the run started is a dry run. */
  dryRun?: boolean;
}

/** What `cancelWorkflow` did. */
export interface CancelWorkflowResult {
  executionId: string;
  /**
   * `cancelled`: the run was stopped, or already had been by an earlier
   * cancel. `already_finished`: it had completed or failed first, and is
   * unchanged.
   */
  outcome: "cancelled" | "already_finished";
  /** The run's status after the call: "cancelled", or the status it finished with. */
  status: string;
  message: string;
}

// ==================== API Interface ====================

/** RPC connectivity check; mirrors `GET /health` semantics. */
export type PingResponse = { status: "ok" };

/**
 * Gateway is the capnweb entry point. Unauthenticated callers see only
 * `ping()` and `authenticate()`. A successful `authenticate()` returns
 * the full `Woofx3EngineApi` stub.
 */
export interface Woofx3EngineGateway {
  ping(): Promise<{ status: string }>;
  authenticate(clientId: string, clientSecret: string): Woofx3EngineApi;
  registerClient(
    description: string,
    options: RegisterClientOptions
  ): Promise<{ clientId: string; clientSecret: string }>;
}

/**
 * Deployment-level information the UI needs to construct URLs.
 * Returned by `getEngineInfo()` — typically called once per UI
 * session and cached.
 *
 * Lives in the engine's `settings` table under `overlay.publicUrl`; set via
 * `setOverlayPublicUrl`. Falls back to the engine's configured
 * `sceneManagerUrl` when no override is configured.
 *
 * `engineSceneOverlayBaseUrl` is a cheap derivation
 * (`${overlayPublicUrl}/overlay/scene`), kept for backward
 * compatibility. Note: as of this writing `/overlay/scene/{id}` isn't
 * wired to a working streamware route — real scene loading goes
 * through the token-based `/overlay/{token}/...` routes instead — so
 * this field's value isn't currently fetchable. Pre-existing gap,
 * tracked separately.
 */
export interface EngineInfo {
  engineSceneOverlayBaseUrl: string;
  overlayPublicUrl: string;
  /** The release this engine runs (its image tag), or "dev" for an unversioned build. */
  version: string;
  /**
   * How this engine is run, as its deployment declares it (`WOOFX3_HOSTING`).
   * Absent when the deployment does not say, which a client treats as
   * unknown, not as any one of the values.
   */
  hosting?: EngineHosting;
}

/**
 * How an engine is run:
 * - `managed`: provisioned and operated by the woofx3 cloud.
 * - `self`: run by its owner on infrastructure they operate.
 * - `local`: run on the streamer's own machine by the desktop app.
 */
export type EngineHosting = (typeof ENGINE_HOSTINGS)[number];

export const ENGINE_HOSTINGS = ["managed", "self", "local"] as const;

/** `value` as an `EngineHosting`, or null when it is not one. */
export function parseEngineHosting(value: string): EngineHosting | null {
  return (ENGINE_HOSTINGS as readonly string[]).includes(value) ? (value as EngineHosting) : null;
}

/**
 * Storage backend configuration the engine reads at startup to
 * construct its Repository. Persisted in the engine `settings` table
 * keyed by `storage.*` keys; barkloader fetches these on boot via
 * the db-proxy GetSetting RPC and rebuilds the repository from them.
 *
 * Restart is required after changing the provider — barkloader does
 * not hot-reload repository configuration today.
 *
 * Provider semantics:
 *   - "file": local disk via FileRepository. `destination` is the
 *     filesystem path; everything else is ignored.
 *   - "s3": S3-compatible (AWS S3, Cloudflare R2, MinIO). Uses
 *     `bucket` + `region` for AWS S3; add `endpoint` to point at R2
 *     (`https://<account>.r2.cloudflarestorage.com`) or MinIO. Set
 *     `forcePathStyle: true` for MinIO.
 *
 * Credentials are persisted in the settings table — the operator is
 * responsible for protecting that surface. AWS S3 deployments can
 * leave `accessKey` / `secretKey` empty to use the engine's default
 * AWS credential chain (instance profile, env vars, etc.).
 *
 * This is purely about which repository backend barkloader writes
 * bytes to — not where those bytes are publicly reachable from. That's
 * `EngineInfo.overlayPublicUrl` (see its doc comment): everything,
 * including assets, is proxied through the same `/overlay/` surface
 * today regardless of which provider is selected here.
 */
export interface StorageConfig {
  provider: "file" | "s3";
  // File-backed
  destination?: string;
  // S3 / R2 / MinIO
  bucket?: string;
  prefix?: string;
  region?: string;
  endpoint?: string;
  accessKey?: string;
  secretKey?: string;
  forcePathStyle?: boolean;
}

// ==================== Local UI settings ====================
//
// The dashboard's own data (layouts, notes, counters, macros) kept by the
// engine, for a dashboard run without an account. Rules for revisions,
// tombstones and conflicts: docs/services/api/local-ui-settings.md.

/** A value a setting can hold: anything JSON can represent. */
export type UISettingValue = null | boolean | number | string | UISettingValue[] | { [key: string]: UISettingValue };

export interface UISetting {
  /** The kind of data, such as `dashboardLayouts`, `dashboardNotes`, `dashboardCounters` or `macros`. */
  namespace: string;
  key: string;
  /** Null for a tombstone. A live setting may also hold JSON `null`; `deleted` tells them apart. */
  value: UISettingValue;
  /**
   * The engine-wide revision of this setting's last write, set or delete.
   * Every write takes the next one, whatever its namespace.
   */
  revision: number;
  /** ISO 8601. */
  updatedAt: string;
  /** True for a tombstone: the setting was deleted at `revision`. */
  deleted: boolean;
}

/**
 * Outcome of `setUISetting` and `deleteUISetting`. `ok` false means the
 * `expectedRevision` did not match: nothing was written, and `current` is the
 * stored setting (a tombstone included), or null when the key was never
 * written.
 */
export type UISettingWriteResult =
  | { ok: true; setting: UISetting }
  | { ok: false; reason: "conflict"; current: UISetting | null };

/** One page of `listUISettingChangesSince`. */
export interface UISettingChanges {
  /** Oldest revision first, tombstones included. */
  changes: UISetting[];
  /** True when more changes follow the last one here; ask again from its revision. */
  hasMore: boolean;
}

export interface Woofx3EngineApi {
  ping(): Promise<PingResponse>;

  /**
   * Deployment URLs the UI needs to compose iframe sources. Returned
   * once per session and cached client-side. Stable for the lifetime
   * of a given engine deployment; if it changes (e.g. CDN reconfig)
   * the UI must re-fetch.
   */
  getEngineInfo(): Promise<EngineInfo>;

  /**
   * The capability ids this engine supports (see `ENGINE_CAPABILITIES` and
   * docs/services/api/capabilities.md). Clients gate features on these
   * ids rather than on the engine version, which is an image tag.
   */
  getEngineCapabilities(): Promise<EngineCapabilities>;

  /**
   * Set the `overlayPublicUrl` that `getEngineInfo()` returns — the
   * single public base URL for both overlay access and asset
   * resolution (see `EngineInfo`'s doc comment). The operator points
   * this at wherever this api service sits behind a tunnel or reverse
   * proxy. Empty string clears the setting (falls back to the
   * configured `sceneManagerUrl`). Wired to the UI settings form.
   */
  setOverlayPublicUrl(value: string): Promise<{ success: boolean }>;

  /**
   * Read the current storage backend configuration from engine
   * settings — which repository backend barkloader writes bytes to,
   * not where they're publicly reachable from (see `StorageConfig`'s
   * doc comment). Credentials (accessKey/secretKey) are masked or
   * returned blank to the UI — the operator can write new values but
   * cannot read existing ones.
   */
  getStorageConfig(): Promise<StorageConfig>;

  /**
   * Persist storage backend configuration to engine settings, then ask
   * the engine to swap its live Repository. No restart required.
   *
   * `reloaded` reports whether the running engine picked the change up.
   * `success: true, reloaded: false` means the settings are saved but
   * the engine is still serving the previous backend — it was
   * unreachable, or rejected the new configuration as unusable (bad
   * credentials, wrong endpoint, missing bucket). `message` carries the
   * reason.
   */
  setStorageConfig(config: StorageConfig): Promise<{ success: boolean; reloaded?: boolean; message?: string }>;

  // Client Management
  deleteClient(clientId: string): Promise<{ success: boolean; message: string }>;

  // API keys. See ./api-keys.ts and the `clients.apiKeys` capability.

  /**
   * Create an API key. Rejects when the name or the scopes are not acceptable,
   * and with an error `isScopeRefused` (./rpc) recognises when the caller is
   * an API key asking for a scope it does not have.
   */
  createApiKey(request: CreateApiKeyRequest): Promise<CreatedApiKey>;
  /** Every API key, oldest first. Never carries a secret. */
  listApiKeys(): Promise<ApiKeySummary[]>;
  /**
   * Revoke an API key and end its live sessions. Revoking one that is already
   * gone succeeds with `revoked: false`. Rejects for a client that is not an
   * API key; `deleteClient` removes those.
   */
  revokeApiKey(clientId: string): Promise<RevokeApiKeyResult>;

  // Modules — catalog + async install/uninstall lifecycle
  getModules(query?: ModulesQuery): Promise<PaginatedModules>;
  getModule(id: string): Promise<Module | null>;

  /**
   * Deliver a zipped module archive to the engine for installation. The
   * engine performs the install asynchronously and fires a
   * `module.installed` or `module.install_failed` webhook, correlated by
   * `context.moduleKey` (echoed back in the callback).
   *
   * `clientId` is injected automatically by the authenticated ApiSession;
   * callers only provide `moduleKey` for correlation.
   */
  installModuleZip(
    fileName: string,
    zipBase64: string,
    context?: { moduleKey?: string }
  ): Promise<ModuleInstallZipResponse>;

  /**
   * Install a module by URL. The engine fetches the archive server-side from
   * `downloadUrl` (a short-lived presigned URL produced by an upstream
   * marketplace), then hands the bytes to barkloader. The URL must be on one
   * of the engine's marketplace download hosts; it is fetched without
   * following redirects and capped in size, and refused when it does not
   * match `ctx.sha256` (checked when given). With the marketplace turned off
   * the call is refused. Install is asynchronous;
   * `module.installed` or `module.install_failed` is dispatched via webhook
   * once barkloader finishes, correlated by `moduleKey`.
   *
   * `clientId` is injected automatically by the authenticated ApiSession;
   * callers only provide `moduleKey` and the metadata `ctx`.
   *
   * `ctx` is used for logging and for echoing fields back through the
   * webhook payload (so the UI can show "Installing OBS Scenes v1.4.2 from
   * marketplace..." without an extra round-trip). Barkloader's parsed manifest
   * remains the source of truth for the module's actual name/version.
   */
  installModuleFromUrl(
    downloadUrl: string,
    moduleKey: string,
    ctx: {
      name: string;
      version: string;
      source: "marketplace";
      marketplaceModuleId: string;
      /** Lowercase hex SHA-256 of the archive, as the marketplace's download answer gives it. */
      sha256?: string;
    }
  ): Promise<ModuleInstallZipResponse>;

  /**
   * Install a marketplace module or theme listing by id. The engine reads the
   * listing, claims it unless given a `licenseKey` (for the buyer when given a
   * `buyerToken`, anonymously otherwise; a listing that must be bought first
   * answers `payment_required`), downloads the archive with the license key
   * and only from an allowed host, refuses it unless its size and SHA-256
   * match what the marketplace recorded, and checks the manifest's
   * permissions and `local[]` endpoints against the approval before handing
   * it to barkloader. Install webhooks the engine sends itself carry
   * `source: "marketplace"`. `clientId` is injected by the session.
   *
   * A marketplace refusal of the claim or the download throws in the
   * `formatMarketplaceCatalogError` format, so `parseMarketplaceCatalogError`
   * reads its status and code (`activation_limit`, `not_entitled`,
   * `account_required`, ...) back.
   */
  installMarketplaceListing(listingId: string, request: MarketplaceInstallRequest): Promise<MarketplaceInstallResult>;

  /**
   * Install a module from a custom module archive the caller uploaded with
   * `requestUploadUrl` (kind `custom_module`) and completed. The engine reads
   * the archive from its own storage, computes its key
   * (`{manifest id}:{manifest version}:{first 7 hex of sha256}`), refuses it
   * when its manifest declares permissions or `local[]` endpoints outside the
   * approval, and hands it to barkloader. Resolves with the key at once; the
   * outcome arrives as `module.installed` or `module.install_failed` keyed by
   * it, with `source: "upload"` and `uploadResourceId`. The resource cannot be
   * deleted while the module is installed. `clientId` is injected by the
   * session.
   */
  installModuleFromResource(
    resourceId: string,
    request: { approvedPermissions: string[]; approvedLocalEndpoints: string[] } & ModuleCommandDecisions
  ): Promise<{ moduleKey: string }>;

  /**
   * The license key the installed module `moduleId` (the manifest module id,
   * `EngineModuleSummary.moduleId`) was downloaded with, or null when it has
   * none: it did not come from the marketplace, or came without a key. The
   * key is the engine's only copy for an install made without an account;
   * uninstalling the module forgets it. Throws for a module that is not
   * installed. Needs the `marketplace.licenseKeys` capability.
   */
  getInstalledModuleLicense(moduleId: string): Promise<MarketplaceModuleLicense | null>;

  /**
   * Install an overlay or alert listing: its bundle becomes a new scene or
   * alert composition, through the same writes as `createScene` and
   * `createAlertComposition`. Claims the listing first (for the buyer when
   * given a `buyerToken`, anonymously otherwise, which only a free listing
   * allows) and downloads the bundle with the license key the claim answers
   * with. Needs the `marketplace.bundleLicenseKeys` capability.
   */
  installMarketplaceBundle(listingId: string, buyerToken?: string): Promise<MarketplaceBundleInstallResult>;

  // Marketplace catalog reads. Each answers with the marketplace's JSON
  // unchanged, to be parsed as the marketplace's own answer would be. An
  // optional `buyerToken` is forwarded as the buyer's bearer: with the dev
  // claim it reveals dev-tier listings, without it the read is the same as
  // an anonymous one. A marketplace failure throws a message that
  // `parseMarketplaceCatalogError` reads (`marketplace-catalog.ts`).
  //

  /** `GET /catalog`: search and browse every listing type. Unknown query keys are refused. */
  marketplaceSearch(query: MarketplaceCatalogQuery, buyerToken?: string): Promise<unknown>;

  /** `GET /catalog/counts`: `{counts{module, theme, emote, overlay, alert}, total}`. */
  marketplaceCounts(buyerToken?: string): Promise<unknown>;

  /** `GET /catalog/{id}`: `{listing}` with everything a listing page shows. */
  marketplaceGetListing(listingId: string, buyerToken?: string): Promise<unknown>;

  /** `GET /authors/{slug}`: `{author, listings[], total, limit, offset}`. */
  marketplaceGetAuthor(slug: string, query?: MarketplaceAuthorQuery, buyerToken?: string): Promise<unknown>;

  /** `GET /catalog/{id}/quote`: `{quote}` for the token's buyer. The token is required. */
  marketplaceQuote(listingId: string, buyerToken: string): Promise<unknown>;

  /** Lightweight summary of every module currently installed on the engine. */
  listEngineModules(): Promise<EngineModuleSummary[]>;

  /**
   * Request an async uninstall by module id. Returns `{ requested: true }`
   * immediately; the actual outcome arrives via the `module.deleted` or
   * `module.delete_failed` webhook, both carrying `moduleKey`. `clientId`
   * is injected by the authenticated session.
   */
  /**
   * Preferred uninstall path. `moduleKey` is the composite
   * `{moduleId}:{version}:{hash}` — the only stable cross-version,
   * cross-engine identifier for an installed module. The engine
   * resolves it to the underlying module name and forwards the
   * uninstall to barkloader.
   */
  uninstallModule(moduleKey: string): Promise<UninstallModuleResponse>;

  /** Lower-level equivalent of uninstallModule keyed on engine module name. */
  uninstallEngineModule(name: string, context?: { moduleKey?: string }): Promise<UninstallModuleResponse>;

  /**
   * Every `module_resources` row owned by this module that is still referenced
   * by an external workflow, command, or other consumer. Empty when nothing
   * outside the module depends on it. Keyed by composite `moduleKey`.
   */
  checkModuleResourceUsage(moduleKey: string): Promise<ModuleResourceUsage[]>;

  /**
   * Module-level settings declared in the manifest (`settings[]`), registered
   * at install time and read back by sandboxed functions as `ctx.module.settings`.
   * `moduleId` is the manifest-local module id (same id `ctx.module.id`
   * resolves to at runtime), not the composite moduleKey used for install/
   * uninstall. Returns an empty array if the module has no registered
   * settings, not an error.
   */
  getModuleSettings(moduleId: string): Promise<ModuleSettingsResponse>;

  /**
   * `value` must be a string. `valueType` is fixed at install time from the
   * manifest and cannot be changed through this call.
   */
  updateModuleSetting(moduleId: string, key: string, value: string): Promise<ModuleSetting>;

  /**
   * Raw manifest JSON barkloader parsed and stored at install time — the
   * authoritative source for schema-level declarations (`settings[]`,
   * `resources[]`, etc.). `moduleId` is the manifest-local module id, same
   * as `getModuleSettings`/`updateModuleSetting`. Returns null if no module
   * with that id is installed, or its stored manifest fails to parse.
   */
  getModuleManifest(moduleId: string): Promise<Record<string, unknown> | null>;

  /**
   * Every file in the archive an installed module was installed from:
   * functions, widget files, themes, the manifest, the README. Paths are
   * relative to the module root, the directory holding the manifest.
   * `moduleId` is the manifest-local module id, same as `getModuleManifest`.
   * `available` is false when the engine kept no archive for the module.
   * Throws when no module with that id is installed.
   */
  listModuleFiles(moduleId: string): Promise<ModuleFileList>;

  /**
   * One file from `listModuleFiles`, classified for a read-only viewer: text
   * with its content, or `binary` / `too_large` without it. Throws
   * `file not found in module: <path>` when the module has no such file, and
   * when no module with that id is installed.
   */
  getModuleFile(moduleId: string, path: string): Promise<ModuleFileContent>;

  /**
   * How much module storage (`ctx.storage`) holds across every module. The
   * engine never limits it; a hosted engine's plan may, and the dashboard
   * compares this figure to that limit.
   */
  getModuleStorageUsage(): Promise<ModuleStorageUsage>;

  /**
   * The installed themes made for one widget, for the picker behind a
   * `theme` settings field. `widgetCanonicalId` is `{moduleId}:widget:{id}`.
   * Themes come and go only with module installs, so a picker refreshes on
   * `module.installed` and `module.deleted`.
   */
  listWidgetThemes(widgetCanonicalId: string): Promise<WidgetThemes>;

  /**
   * Creates a runtime instance of a module-declared resource kind (e.g. a
   * user-defined counter — see manifest `resources[]`). `moduleName` is the
   * manifest-local module id, same as `getModuleSettings`. `instanceId` is
   * a caller-chosen manifest-local id; combined with moduleName/kind it
   * forms the canonical id `{moduleName}:{kind}:{instanceId}` that
   * `resource_ref` ConfigField values store. Fires
   * `MODULE_RESOURCE_INSTANCE_CREATED` on success.
   */
  createResourceInstance(
    moduleName: string,
    kind: string,
    instanceId: string,
    displayName: string,
    /** Values for the kind's `schema` fields. Kept verbatim; the owning module reads them. */
    settings?: Record<string, unknown>
  ): Promise<ResourceInstanceDefinition>;

  /**
   * The current value of each resource instance, keyed by canonical id; `null`
   * for an instance that holds nothing yet (or whose session value was cleared).
   *
   * An instance's value lives in its owning module's storage at
   * `state:<canonicalId>` — the convention every resource kind follows (see
   * docs/contracts/module-manifest/index.md), and the key a module updates.
   */
  getResourceValues(canonicalIds: string[]): Promise<Record<string, unknown>>;

  /**
   * Renames an instance or replaces the settings it runs with. Identity is
   * fixed, so everything referencing it keeps working. Fires
   * `MODULE_RESOURCE_INSTANCE_UPDATED` on success.
   */
  updateResourceInstance(
    canonicalId: string,
    displayName: string,
    settings?: Record<string, unknown>
  ): Promise<ResourceInstanceDefinition>;

  /**
   * Deletes a resource instance by its canonical id
   * (`{moduleName}:{kind}:{instanceId}`). Fires
   * `MODULE_RESOURCE_INSTANCE_DELETED` on success.
   */
  deleteResourceInstance(canonicalId: string): Promise<void>;

  /**
   * Lists every resource instance across every installed module for this
   * deployment. Backs a periodic full-snapshot reconcile so a consumer's
   * cache can self-heal from the engine's authoritative data instead of
   * relying solely on the create/delete webhooks above.
   */
  listAllResourceInstances(): Promise<ResourceInstanceDefinition[]>;

  /**
   * Resource instances owned by one installed module (keyed by composite
   * `moduleKey`). Used by the module detail RESOURCES tab. Optional
   * `moduleName` is a fallback when the composite key does not match the
   * engine row (e.g. reinstall hash drift).
   */
  listResourceInstancesForModule(moduleKey: string, moduleName?: string): Promise<ResourceInstanceDefinition[]>;

  /**
   * Every resource kind the installed modules' manifests declare, one entry
   * per declaration, by module and then in manifest order.
   */
  listResourceKinds(): Promise<DeclaredResourceKind[]>;

  // Triggers & actions catalog
  getTriggers(createdByType?: string, createdByRef?: string): Promise<TriggerDefinition[]>;
  getActions(createdByType?: string, createdByRef?: string): Promise<ActionDefinition[]>;
  /**
   * The triggers, actions and module functions a workflow can use, read
   * together.
   */
  getWorkflowCatalog(): Promise<WorkflowCatalog>;

  // Workflows
  getWorkflows(query?: WorkflowsQuery): Promise<PaginatedWorkflows>;
  getWorkflow(id: string): Promise<Workflow | null>;
  createWorkflow(data: CreateWorkflowInput): Promise<WorkflowMutationResult>;
  updateWorkflow(
    id: string,
    data: UpdateWorkflowInput
  ): Promise<WorkflowMutationResult | WorkflowUpdateConflict | null>;
  deleteWorkflow(id: string, correlationKey?: string): Promise<boolean>;
  setWorkflowEnabled(
    id: string,
    isEnabled: boolean,
    correlationKey?: string
  ): Promise<{ id: string; isEnabled: boolean }>;
  getWorkflowRuns(query?: WorkflowRunsQuery): Promise<WorkflowRun[]>;
  /**
   * One recorded run with its steps' inputs, outputs, errors, timings and
   * attempts, and the alerts it fired. Null when the engine holds no run with
   * that id.
   */
  getWorkflowRun(executionId: string): Promise<WorkflowRunDetail | null>;
  /**
   * Recorded runs as whole `WorkflowRunSnapshot`s, the shape the
   * `workflow.run.recorded` and `workflow.run.updated` callbacks carry, newest
   * first by start time. Rejects a `limit` out of range and a failed read
   * rather than answering an empty list.
   */
  listWorkflowRunSnapshots(query: WorkflowRunSnapshotsQuery): Promise<WorkflowRunSnapshot[]>;
  /**
   * Health of every enabled workflow the engine has loaded. Authoritative:
   * a client replaces its whole view with the answer, and any workflow not
   * listed with `"error"` is ok. Answered live by the workflow service, so it
   * reflects the engine now rather than the last webhook received. Rejects
   * while the engine is still loading its workflows, when the list would be
   * partial.
   */
  getWorkflowHealth(): Promise<WorkflowHealth[]>;
  /**
   * Every value `${viewer.*}` can resolve in a workflow, in a stable order:
   * `id`, `platform` and `name` first, then the active facts by path.
   */
  listViewerFacts(): Promise<ViewerFact[]>;

  // Databases (capability `databases.records`). The engine checks every
  // value against the database's columns and rejects one that does not fit,
  // naming the column. Each change emits `database.record.changed`.

  /** One page of a database's rows, in the order asked for, and how many it holds. */
  listDatabaseRecords(query: DatabaseRecordsQuery): Promise<DatabaseRecordPage>;
  /** One row, or null when the database holds no row with that id. */
  getDatabaseRecord(databaseId: string, recordId: string): Promise<DatabaseRecord | null>;
  createDatabaseRecord(create: DatabaseRecordCreate): Promise<DatabaseRecordCreateResult>;
  updateDatabaseRecord(update: DatabaseRecordUpdate): Promise<DatabaseRecordUpdateResult>;
  deleteDatabaseRecord(databaseId: string, recordId: string): Promise<DatabaseRecordDeleteResult>;
  /**
   * Rows newest first with only the columns public now, for the public user
   * page's projection. Empty for a database with no public column.
   */
  listPublicDatabaseRecords(databaseId: string, offset: number, limit: number): Promise<DatabaseRecordPage>;

  /**
   * Hands the engine one form submission from a public user page. The answer
   * means the submission and the event that queues its workflows are committed
   * together; a repeat of `submissionId` answers `duplicate` and queues nothing.
   *
   * Rejects with an error `isUserPageSubmissionRefused` (`./rpc`) recognises
   * when the delivery is malformed, which a resend cannot fix. Any other
   * rejection recorded nothing, so the caller resends.
   */
  deliverUserPageSubmission(delivery: UserPageSubmissionDelivery): Promise<UserPageSubmissionReceipt>;

  // Engine logs

  /** The engine's log files, newest first. */
  listLogFiles(): Promise<LogFileInfo[]>;
  /** Records matching `query`, newest first, a page at a time. */
  queryLogs(query: LogQuery): Promise<LogPage>;
  /**
   * A token for the engine's `/logs/stream` (live tail, SSE) or `/logs/export`
   * (zip of every log file) route. The engine does not decide who may ask: the
   * caller is authenticated, and a dashboard that serves other users must check
   * they may read logs, and for `export` that they administer the engine.
   */
  createLogAccess(scope: LogAccessScope): Promise<LogAccess>;

  // Local UI settings. Each write emits a `ui.setting.changed` webhook.

  /** A namespace's live settings, by key. Tombstones are left out. */
  listUISettings(namespace: string): Promise<UISetting[]>;
  /** One live setting, or null when the key was never written or was deleted. */
  getUISetting(namespace: string, key: string): Promise<UISetting | null>;
  /**
   * Store `value` under the next revision. With `expectedRevision`, write
   * only if it is the stored revision (0: the key has no live value), and
   * otherwise answer with a conflict. Rejects a namespace or key that is
   * empty or too long, and a value JSON cannot represent or that is too large.
   */
  setUISetting(
    namespace: string,
    key: string,
    value: UISettingValue,
    expectedRevision?: number
  ): Promise<UISettingWriteResult>;
  /** Replace a setting with a tombstone under the next revision; `expectedRevision` as on `setUISetting`. */
  deleteUISetting(namespace: string, key: string, expectedRevision?: number): Promise<UISettingWriteResult>;
  /**
   * Every setting written after `revision`, tombstones included, oldest
   * first, at most `limit` (default 100, at most 500). For a sync: start at
   * 0 and continue from the last revision returned while `hasMore`.
   */
  listUISettingChangesSince(revision: number, limit?: number): Promise<UISettingChanges>;

  // Commands (chat command CRUD on the engine — synchronous, emits
  // command.created / command.updated / command.deleted webhooks on success)
  createCommand(data: CreateCommandInput): Promise<CommandSnapshot>;
  updateCommand(id: string, data: UpdateCommandInput): Promise<CommandSnapshot>;
  deleteCommand(id: string, correlationKey?: string): Promise<{ deleted: boolean }>;
  // Sync — full snapshot list for reconciliation against the Convex mirror
  listCommands(): Promise<CommandSnapshot[]>;

  // Discovery — aggregated module function list for UI dropdowns.
  // Backed by db.listModules(); each module row carries its functions.
  listAvailableFunctions(): Promise<AvailableFunction[]>;

  // Groups ("user groups"/roles) — the only permission concept exposed to
  // the UI. Commands are granted to groups (or specific users, or left
  // "public") via CreateCommandInput/UpdateCommandInput's groupIds/usernames.
  // Emits group.created / group.updated / group.deleted /
  // group.member_added / group.member_removed webhooks on success.
  listGroups(): Promise<GroupSnapshot[]>;
  createGroup(data: CreateGroupInput): Promise<GroupSnapshot>;
  updateGroup(id: string, data: UpdateGroupInput): Promise<GroupSnapshot>;
  deleteGroup(id: string, correlationKey?: string): Promise<{ deleted: boolean }>;
  listGroupMembers(groupId: string): Promise<string[]>;
  addUserToGroup(groupId: string, username: string): Promise<{ ok: true }>;
  removeUserFromGroup(groupId: string, username: string): Promise<{ ok: true }>;
  /** Every group the user belongs to, for rendering a user's effective access. */
  listGroupsForUser(username: string): Promise<GroupSnapshot[]>;

  // Workflow groups (alert groups); see WorkflowGroup. Each change echoes a
  // `workflow_group.*` webhook carrying the call's correlationKey; members
  // whose switch moved arrive as their own `workflow.updated`.
  listWorkflowGroups(): Promise<WorkflowGroup[]>;
  createWorkflowGroup(data: CreateWorkflowGroupInput): Promise<WorkflowGroup>;
  /** Writes the name and description only. */
  updateWorkflowGroup(id: string, data: UpdateWorkflowGroupInput): Promise<WorkflowGroup>;
  deleteWorkflowGroup(id: string, correlationKey?: string): Promise<{ deleted: boolean }>;
  /** Setting a group to the state it is already in changes nothing. */
  setWorkflowGroupEnabled(id: string, enabled: boolean, correlationKey?: string): Promise<WorkflowGroup>;
  /** Refuses a chat command's workflow. Workflows already in the group are left as they are. */
  addWorkflowGroupMembers(groupId: string, workflowIds: string[], correlationKey?: string): Promise<WorkflowGroup>;
  removeWorkflowGroupMembers(groupId: string, workflowIds: string[], correlationKey?: string): Promise<WorkflowGroup>;

  // Permissions — read-only view of the derived Casbin policy rows. Useful
  // for a debugging/inspection panel; day-to-day management goes through the
  // group and command APIs above, which own these rows.
  listPermissions(query?: ListPermissionsQuery): Promise<PermissionRule[]>;

  // Generic user assets. Bytes never pass through the engine: callers
  // ask for a grant, PUT straight to storage, then report completion.
  requestUploadUrl(input: RequestUploadUrlInput): Promise<UploadGrant>;
  completeUpload(resourceId: string, size?: number): Promise<Resource>;
  // The engine decodes no video: a video's thumbnail comes from a frame
  // the caller captures and PUTs to this grant before requestProcessing.
  requestPosterUploadUrl(
    resourceId: string,
    contentType: string,
    size: number,
    ttlSeconds?: number
  ): Promise<PosterUploadGrant>;
  getResourceUsage(): Promise<ResourceUsage>;
  createFolder(name: string, parentId?: string | null): Promise<Resource>;
  getResource(id: string): Promise<Resource>;
  listResources(query?: ResourcesQuery): Promise<PaginatedResources>;
  updateResource(id: string, changes: { name?: string; parentId?: string | null }): Promise<Resource>;
  deleteResource(id: string): Promise<{ deleted: boolean }>;
  // Asynchronous. Completion lands on the resource as `thumbnailUrl`;
  // a resource the utility cannot apply to (audio has no frame to
  // render, nor does a video with no poster uploaded) simply keeps a
  // null thumbnail rather than failing.
  requestProcessing(resourceId: string, utility?: string): Promise<{ accepted: boolean }>;

  // Twitch token persistence — bridges the UI's OAuth callback to the
  // engine's bootstrap, which reads `twitch_token` from db settings.
  // `convexUserId` (optional) gets resolved to an engine-side user UUID
  // and stored on settings.user_id so the row is properly user-scoped.
  setTwitchToken(token: TwitchAccessToken, convexUserId?: string): Promise<{ ok: true }>;
  deleteTwitchToken(): Promise<{ ok: true }>;
  /**
   * The linked Twitch account, or `linked: false`. Every change to the link
   * sends a `twitch.link.changed` webhook with a higher `revision`.
   */
  getTwitchLink(): Promise<TwitchLinkInfo>;

  // Twitch device login: the engine links Twitch itself with its public
  // Twitch app (see ./twitch-device-login.ts).

  /** Start a device login for `scopes` (the engine's own set when omitted), replacing any login in progress. */
  startTwitchDeviceLogin(scopes?: string[]): Promise<TwitchDeviceLoginStartResult>;
  /** Where a device login stands. */
  getTwitchDeviceLogin(loginId: string): Promise<TwitchDeviceLoginStateResult>;
  /** Stop polling for a device login and forget it. `cancelled` is false when there was none in progress. */
  cancelTwitchDeviceLogin(loginId: string): Promise<{ cancelled: boolean }>;

  // Browser pairing and device login, for an approver: any client of this
  // engine. See ./pairing.ts and the `clients.pairing` and
  // `clients.deviceLogin` capabilities; on an engine with neither, each
  // answers `not_available`.

  /** The pairing a browser or device shows `userCode` for, with the origin or scopes to show the operator. */
  lookupPairing(request: LookupPairingRequest): Promise<LookupPairingResponse>;
  /**
   * Approve or deny a pairing. Once approved, the browser or device collects
   * its credentials on its next poll. An API key cannot approve a device that
   * asks for a scope the key lacks (`scope_not_held`). `deny` also withdraws an
   * approval that has not been claimed; any other second decision answers
   * `already_decided`.
   */
  decidePairing(request: DecidePairingRequest): Promise<DecidePairingResponse>;
  /** Every pairing not yet claimed or expired. */
  listPendingPairings(): Promise<ListPendingPairingsResponse>;

  // Twitch: each method performs one Helix call as the linked broadcaster
  // and answers with Twitch's own result (see ./twitch-helix.ts). They never
  // throw for a refusal; `ok: false` carries the reason.

  /** `GET /helix/channels` for the broadcaster. */
  twitchGetChannelInformation(): Promise<TwitchHelixResult>;
  /** `GET /helix/games`. */
  twitchGetGames(params: TwitchGetGamesParams): Promise<TwitchHelixResult>;
  /** `GET /helix/search/categories`. */
  twitchSearchCategories(params: TwitchSearchCategoriesParams): Promise<TwitchHelixResult>;
  /** `PATCH /helix/channels` for the broadcaster. */
  twitchModifyChannelInformation(params: TwitchModifyChannelInformationParams): Promise<TwitchHelixResult>;
  /** `POST /helix/streams/markers` on the broadcaster's stream. */
  twitchCreateStreamMarker(params: TwitchCreateStreamMarkerParams): Promise<TwitchHelixResult>;
  /** `GET /helix/channels/ads` for the broadcaster. */
  twitchGetAdSchedule(): Promise<TwitchHelixResult>;
  /** `POST /helix/channels/ads/schedule/snooze` for the broadcaster. */
  twitchSnoozeNextAd(): Promise<TwitchHelixResult>;
  /** `GET /helix/users`. */
  twitchGetUsers(params: TwitchGetUsersParams): Promise<TwitchHelixResult>;
  /** `GET /helix/moderation/blocked_terms` for the broadcaster. */
  twitchGetBlockedTerms(params: TwitchGetBlockedTermsParams): Promise<TwitchHelixResult>;
  /** `POST /helix/moderation/blocked_terms` for the broadcaster. */
  twitchAddBlockedTerm(params: TwitchAddBlockedTermParams): Promise<TwitchHelixResult>;
  /** `DELETE /helix/moderation/blocked_terms` for the broadcaster. */
  twitchRemoveBlockedTerm(params: TwitchRemoveBlockedTermParams): Promise<TwitchHelixResult>;
  /** `POST /helix/moderation/bans` for the broadcaster. */
  twitchBanUser(params: TwitchBanUserParams): Promise<TwitchHelixResult>;
  /** `DELETE /helix/moderation/bans` for the broadcaster. */
  twitchUnbanUser(params: TwitchUnbanUserParams): Promise<TwitchHelixResult>;
  /** `GET /helix/chat/settings` for the broadcaster. */
  twitchGetChatSettings(): Promise<TwitchHelixResult>;
  /** `PATCH /helix/chat/settings` for the broadcaster. */
  twitchUpdateChatSettings(params: TwitchUpdateChatSettingsParams): Promise<TwitchHelixResult>;
  /** `POST /helix/chat/messages` as the broadcaster. */
  twitchSendChatMessage(params: TwitchSendChatMessageParams): Promise<TwitchHelixResult>;
  /** `POST /helix/chat/announcements` for the broadcaster. */
  twitchSendChatAnnouncement(params: TwitchSendChatAnnouncementParams): Promise<TwitchHelixResult>;
  /** `POST /helix/chat/shoutouts` from the broadcaster. */
  twitchSendShoutout(params: TwitchSendShoutoutParams): Promise<TwitchHelixResult>;
  /** `GET /helix/chat/chatters` for the broadcaster. */
  twitchGetChatters(params: TwitchGetChattersParams): Promise<TwitchHelixResult>;
  /** `GET /helix/chat/pins` for the broadcaster (Twitch beta). */
  twitchGetChatPins(): Promise<TwitchHelixResult>;
  /** `PUT /helix/chat/pins` for the broadcaster (Twitch beta). */
  twitchPinChatMessage(params: TwitchChatPinParams): Promise<TwitchHelixResult>;
  /** `DELETE /helix/chat/pins` for the broadcaster (Twitch beta). */
  twitchUnpinChatMessage(params: TwitchChatPinParams): Promise<TwitchHelixResult>;
  /** `POST /helix/clips` on the broadcaster's stream. */
  twitchCreateClip(): Promise<TwitchHelixResult>;

  // Generic dynamic-options dispatch. The caller names the field; the engine
  // reads the request that field declares from the installed manifest, fires
  // it over NATS and forwards the reply via webhook ENGINE_RESPONSE_RECEIVED.
  // Returns once the field is resolved, before the reply arrives. An unknown
  // field, or a request descriptor in place of a reference, is refused.
  dispatchFieldOptionsRequest(
    reference: FieldOptionsReference,
    correlationKey: string
  ): Promise<{ dispatched: boolean }>;

  // Scenes
  //
  // Mirrors the workflow CRUD shape: the engine treats widgetsJson +
  // layoutJson as opaque strings (same pattern as workflows'
  // stepsJson + triggerJson). The UI composes the widget-instance
  // array and layout object, JSON-encodes them, and forwards. Engine
  // persists verbatim and emits `scene.*` webhooks with the
  // SceneSnapshot for reactive UI mirrors to consume.
  getScenes(query?: ScenesQuery): Promise<PaginatedScenes>;
  getScene(id: string): Promise<Scene | null>;
  /**
   * Every scene as its whole stored record (the `SceneSnapshot` the
   * `scene.*` webhooks carry), ordered by name, in one read. Alert
   * compositions are never listed; `listAlertCompositions` reads those.
   */
  listSceneSnapshots(): Promise<{ scenes: SceneSnapshot[] }>;
  /**
   * One scene's whole stored record, or null when the id is unknown or names
   * an alert composition.
   */
  getSceneSnapshot(id: string): Promise<SceneSnapshot | null>;

  /**
   * Get all available widgets registered in the engine.
   * Used by the scene manager to populate the widget palette.
   */
  getAvailableWidgets(): Promise<{
    widgets: Array<{
      id: string;
      manifestId: string;
      name: string;
      description: string;
      directory: string;
      alertTypes: string[];
      settingsSchema: string;
      surfaces: string[];
      hostsSurface: string;
      taxonomy: string[];
      /** See `WidgetDefinition.behaviorKinds`. */
      behaviorKinds: WidgetBehaviorKinds;
      createdByType: string;
      createdByRef: string;
    }>;
  }>;

  createScene(data: {
    name: string;
    description?: string;
    widgetsJson?: string;
    layoutJson?: string;
    correlationKey?: string;
  }): Promise<{
    id: string;
    overlayToken: {
      tokenId: string;
      token: string;
      sceneId: string;
      label: string;
      status: string;
      createdAt: string;
      url: string;
    };
  }>;
  /**
   * Patch semantics — omit a field to leave it unchanged. Empty
   * string for `name` / `description` is allowed (clears it); pass
   * `undefined` to leave alone.
   */
  updateScene(
    id: string,
    data: {
      name?: string;
      description?: string;
      widgetsJson?: string;
      layoutJson?: string;
      correlationKey?: string;
    }
  ): Promise<{ success: boolean }>;
  deleteScene(id: string, correlationKey?: string): Promise<{ success: boolean }>;

  // Alert compositions
  //
  // Stored beside scenes (the same row, `kind: "alert"`) and edited with
  // the same editor socket, but never listed with scenes, never shown as an
  // overlay page and never given an overlay token. They form a library: a
  // client copies one into an alert step's own layout, filling its inputs,
  // and the step never refers back to it. Each change emits the `scene.*`
  // webhooks with `kind: "alert"` in the snapshot.
  listAlertCompositions(): Promise<{ compositions: AlertComposition[] }>;
  /** The alert, or null when the id is unknown or names a scene. */
  getAlertComposition(id: string): Promise<AlertComposition | null>;
  /**
   * Create an alert. Omitted documents start empty (`[]`, `{}`, `{}`, `[]`).
   * `behaviorsJson` must be a JSON object and `inputsJson` an array of
   * input fields with unique ids; anything else is refused.
   */
  createAlertComposition(data: {
    name: string;
    description?: string;
    widgetsJson?: string;
    layoutJson?: string;
    behaviorsJson?: string;
    inputsJson?: string;
    correlationKey?: string;
  }): Promise<{ id: string }>;
  /**
   * Rename an alert, or replace the inputs it declares. Patch semantics:
   * omit a field to leave it unchanged. The document itself changes through
   * the editor socket. `success` is false when the id is unknown, names a
   * scene, or the values are refused.
   */
  updateAlertComposition(
    id: string,
    data: { name?: string; description?: string; inputsJson?: string; correlationKey?: string }
  ): Promise<{ success: boolean }>;
  /**
   * Delete an alert. Steps that started from it keep their own copies.
   * `success` is false when the id is unknown or names a scene.
   */
  deleteAlertComposition(id: string, correlationKey?: string): Promise<{ success: boolean }>;
  /**
   * A URL for the alert editor's live preview: sceneManager's page that plays
   * a composition the dashboard posts to it, with real widget frames, on a
   * timeline the dashboard plays, pauses and scrubs. Null when sceneManager
   * did not answer. The URL opens only that page, never an overlay, and names
   * no composition.
   */
  getCompositionPreviewUrl(): Promise<CompositionPreviewUrl | null>;

  // Stream status
  /** The broadcaster's live state. Single-broadcaster per deployment, so
   *  this takes no scope -- the parameter it used to accept was documented
   *  as unused and ignored. */
  getStreamStatus(): Promise<StreamStatus>;

  // Stream sessions
  /** Past and current stream sessions with their segments, newest first. */
  listStreamSessions(query?: StreamSessionsQuery): Promise<PaginatedStreamSessions>;
  /** One session with its segments, or null when no session has that id. */
  getStreamSession(id: string): Promise<StreamSession | null>;

  // Analytics
  /** A session's channel totals and viewer figures, or null when no session has that id. */
  getStreamSessionTotals(sessionId: string): Promise<StreamSessionTotals | null>;
  /** One viewer's totals for a session or lifetime, or null when the session does not exist. */
  getViewerTotals(query: ViewerTotalsQuery): Promise<ViewerTotals | null>;
  /** Top cheerers or gifters for a session or lifetime, or null when the session does not exist. */
  getLeaderboard(query: LeaderboardQuery): Promise<Leaderboard | null>;
  /** A session's per-minute gauge samples, oldest first, or null when no session has that id. */
  getStreamSessionGauges(sessionId: string): Promise<StreamGaugeSample[] | null>;
  /** The events a session's totals count, oldest first, or null when no session has that id. */
  getStreamSessionEvents(query: StreamSessionEventsQuery): Promise<StreamSessionEvents | null>;
  /** What the streamer chose to count. */
  getAnalyticsSettings(): Promise<AnalyticsSettings>;
  /**
   * Replace those choices and return them. They apply to the current stream
   * from its start; a finished stream keeps the totals it was filed with.
   */
  setAnalyticsSettings(settings: AnalyticsSettings): Promise<AnalyticsSettings>;

  /**
   * Publish a CloudEvent on the engine's NATS bus. The `eventType` becomes
   * the CloudEvent type and the NATS subject; workflows and modules
   * subscribed to that subject will fire. Used by the UI's Debug Tools
   * page to hand-fire events without a live Twitch session.
   *
   * `success` means the event reached the bus and nothing more -- whether a
   * workflow matched it, and how that run ended, is decided afterwards in
   * another process. A caller that needs to know supplies `triggerId`: the
   * engine echoes it onto the `workflow.run.*` events it emits, which is what
   * lets the outcome find its way back. `triggeredBy` names the origin
   * ("dashboard", ...) for display.
   */
  triggerEvent(
    eventType: string,
    eventData: Record<string, unknown>,
    triggerId?: string,
    triggeredBy?: string
  ): Promise<{ success: boolean; message: string }>;

  /**
   * Run a module's webhook handler on an inbound request the control plane
   * relayed. `triggerId` is the webhook trigger's canonical id,
   * `{moduleId}:trigger:{triggerId}`. The engine checks the handler's result
   * and publishes its events before returning. The response is the
   * handler's own, or the status the engine chose when it could not run or
   * accept the handler: 404, 500, 503 or 504.
   */
  handleInboundWebhook(triggerId: string, request: InboundWebhookRequest): Promise<InboundWebhookResponse>;

  // Workflow execution (user-facing)
  /**
   * Ask the engine to run one workflow, matched by id or by name.
   *
   * Without `options` this returns once the request is on the bus, not once
   * the run finishes. With them it waits for the engine to begin the run (or
   * refuse it) and returns its execution id; see `TriggerWorkflowOptions`.
   * Either way, supply `triggerId` to be told how that run ended: the engine
   * echoes it onto the `workflow.run.*` events it emits. `userId` is recorded
   * as provenance only and may be any string.
   */
  triggerWorkflowByName(
    workflowNameOrId: string,
    parameters?: Record<string, string>,
    userId?: string,
    triggerId?: string,
    triggeredBy?: string,
    options?: TriggerWorkflowOptions
  ): Promise<TriggerWorkflowResponse>;

  /**
   * Run a list of actions now, without a workflow to hang them on.
   *
   * The actions run in the order given, through the same executor and action
   * handlers a workflow uses, so anything a workflow step can do is available
   * here. Returns once the request is on the bus: the run happens in the
   * workflow engine, asynchronously, and is not recorded.
   */
  runActions(input: RunActionsInput): Promise<{ requested: true; triggerId: string }>;

  /**
   * Run a recorded workflow run again, whole or from `fromTaskId`.
   *
   * Returns once the request is on the bus. The replay's progress -- or the
   * engine's reason for refusing it -- is reported against `triggerId` on the
   * `workflow.run.*` events.
   */
  replayWorkflowRun(
    engineRunId: string,
    fromTaskId?: string,
    triggerId?: string,
    triggeredBy?: string
  ): Promise<{ triggerId: string }>;

  // Dashboard
  getDashboardStats(): Promise<DashboardStats>;

  // Alert queue controls. Alerts queue and play in each open overlay; the
  // scene manager carries these requests to every overlay that is open.

  /**
   * Play a recorded alert again. Re-dispatches the stored envelope under a
   * fresh envelope id, recorded as a new alert-log row, and marks the original
   * row `replayed`. Asking again for the same row while that replay is under
   * way, or within 30 s of it succeeding, returns the same result and plays
   * nothing, so a retry after a timeout cannot play the alert twice.
   */
  replayAlert(id: string): Promise<AlertReplayResult>;

  /**
   * End the alert playing on every open overlay now, mark it `skipped`, and
   * let the next queued alert start.
   */
  skipCurrentAlert(): Promise<AlertSkipResult>;

  /**
   * Drop every alert waiting to play on every open overlay and mark each
   * `skipped`. The alert playing now keeps playing; pair with
   * `skipCurrentAlert` to stop everything.
   */
  clearAlertQueue(): Promise<AlertClearResult>;

  /**
   * The engine's recorded alerts, newest first: every alert it dispatched
   * and how each one went, kept until the db proxy prunes settled alerts.
   */
  listAlerts(query?: AlertListQuery): Promise<AlertListPage>;

  /**
   * How alerts have gone over the `windowHours` hours (1 to
   * ALERT_OVERVIEW_MAX_HOURS, ALERT_OVERVIEW_DEFAULT_HOURS when omitted)
   * ending with the hour that starts at `hourStart`, epoch milliseconds on
   * the hour. The caller passes the start of its current hour, so the
   * arguments change once an hour. Anything out of range is refused, not
   * clamped.
   */
  getAlertOverview(hourStart: number, windowHours?: number): Promise<AlertOverview>;

  /**
   * What the open overlays are playing now and what waits behind it, as the
   * scene manager holds it.
   */
  getAlertQueue(): Promise<AlertQueueState>;

  /**
   * How the connectors host's connection to OBS is doing, for the OBS module's
   * page.
   */
  getObsStatus(): Promise<ObsStatus>;
  /**
   * What the dashboard's scene editor needs to open sceneManager's editor
   * socket for a scene: a token presented once, as `?token=`, on the socket
   * at `path` (relative to sceneManager's public URL). Null when the scene
   * does not exist or sceneManager does not answer.
   */
  getSceneEditorSession(sceneId: string): Promise<SceneEditorSession | null>;
  /**
   * Make a scene whose stored data sceneManager cannot read editable again:
   * every stored column it cannot read, and every placement in a readable
   * column that it cannot read, is copied into the db's `scene_backups` as
   * stored, then the readable rest is written back in its place. Data a newer
   * engine wrote can look unreadable to an older one, which is why nothing is
   * dropped without a backup.
   */
  repairScene(sceneId: string): Promise<SceneRepairResult>;

  /**
   * Finish connecting a module's OAuth integration (the manifest's `oauth[]`):
   * the engine exchanges the code the dashboard collected and keeps the
   * tokens where module code cannot read them, for `ctx.oauth.request`.
   * Answers with the scopes granted, never a token.
   */
  completeModuleOAuth(
    moduleId: string,
    integration: string,
    authorization: ModuleOAuthAuthorization
  ): Promise<ModuleOAuthConnected>;

  /**
   * Route the listed local endpoints through the companion's bridge, or stop
   * (null). Stored, so a restart keeps it. The bridge credential is not part
   * of it: the engine asks the dashboard that called this for one with the
   * `relay.credential.requested` request.
   */
  setRelayConfig(config: RelayConfig | null): Promise<{ ok: true }>;

  /**
   * Ship the calling client's events to `target` in batches instead of
   * POSTing each to its callback URL, or go back to the callback URL (null).
   * Requests stay on the callback URL either way. `target.url` must pass the
   * same check as a callback URL, and `target.token` is sent as its Bearer
   * token. Gated on `callbacks.eventsTarget`.
   */
  setEventsTarget(target: EventsTarget | null): Promise<{ ok: true }>;

  /**
   * Send one chat action (`chat.send`, `chat.announce`, `chat.pin`) to the
   * named platforms through the platform gateway. Never rejects for a send
   * that did not happen: `ok: false` carries `unavailable` or `invalid` (not
   * sent), or `timeout` or `failed` (may have been sent). With `ok: true`,
   * `reply.results` holds each platform's own outcome. Repeating an
   * `idempotencyKey` within the gateway's idempotency window replays a reply
   * that reached a platform (or joins a send still running); a reply where
   * nothing reached a platform is not held, so a retry sends again.
   */
  sendToPlatforms(params: SendToPlatformsParams): Promise<PlatformGatewayResult>;

  /**
   * Which platforms the engine can act on, their state and actions, and the
   * scopes the caller's link on each was granted. Feeds `resolveAccess`
   * (./action-access.ts); the caller's role is not part of it. Rejects when
   * the platform gateway cannot be asked.
   */
  getPlatformAccess(): Promise<PlatformAccessInfo>;

  // Overlay Tokens
  //
  // Overlay tokens (`ovl_` + base58) are the public identity of a
  // browser-source URL. One token maps to one scene; revoking it
  // invalidates the URL without deleting the scene.

  /** Mint a new overlay token for the given scene. Returns the token and
   *  the browser-source URL (`{overlayPublicUrl}/overlay/{token}/`). The
   *  plaintext token is returned exactly once — store it or mint again. */
  mintOverlayToken(input: { sceneId: string; label?: string }): Promise<{
    tokenId: string;
    token: string;
    sceneId: string;
    label: string;
    status: string;
    createdAt: string;
    url: string;
  }>;

  /** Tombstone an active token. Revocation sends a P2 `control:
   *  token.revoked` frame to all open overlay sockets and blanks the
   *  browser source without touching the scene. Idempotent. */
  revokeOverlayToken(input: { tokenId: string }): Promise<{ tokenId: string; status: string }>;

  /** Atomically revoke the old token and mint a replacement. Returns the
   *  new token + URL. The old token is permanently revoked. */
  rotateOverlayToken(input: { tokenId: string; label?: string }): Promise<{
    tokenId: string;
    token: string;
    sceneId: string;
    label: string;
    status: string;
    createdAt: string;
    url: string;
  }>;

  /** List all overlay tokens, optionally filtered by sceneId. Includes the browser-source URL for each. */
  listOverlayTokens(input?: { sceneId?: string; page?: number; pageSize?: number }): Promise<
    Array<{
      tokenId: string;
      token: string;
      sceneId: string;
      label: string;
      status: string;
      createdAt: string;
      url: string;
    }>
  >;
  // ==================== Engine-side operations ====================
  //
  // These are implemented by the engine and reachable over capnweb, but were
  // never declared here. Declaring them makes this contract describe what the
  // engine actually offers -- `api-session.ts` now derives the exposed surface
  // from these keys, so an undeclared method is no longer callable.

  /** Run a chat command as though `username` typed `!<commandName> <text>`
   *  in chat: `text` is parsed into args and `argumentPattern` variables the
   *  same way, the command's actions run, and `command.<slug>.invoked` fires for
   *  workflows. Authorization is enforced by db-proxy when it resolves the
   *  command, so a caller without permission is refused rather than silently
   *  ignored. Cooldown is not applied. */
  executeCommand(commandName: string, username: string, text?: string): Promise<{ success: boolean; message: string }>;

  /** Commands a caller may run. The username parameter is accepted but not
   *  yet used to filter the list. */
  getAvailableCommands(username?: string): Promise<{
    commands: Array<{
      id: string;
      name: string;
      /** How many steps it runs. The steps themselves are on listCommands. */
      stepCount: number;
      cooldown: number;
      enabled: boolean;
    }>;
  }>;

  /**
   * Workflow counts and a recent-activity feed, for a dashboard landing view.
   * `recentActivity` is the latest platform events of the last 24 hours,
   * newest first, at most 20; empty when nothing happened in that span.
   */
  getDashboard(): Promise<{
    workflows: { total: number; enabled: number; running: number };
    recentActivity: RecentActivity[];
  }>;

  getAvailableWorkflows(): Promise<{
    workflows: Array<{
      id: string;
      name: string;
      description: string;
      enabled: boolean;
      lastExecution?: { id: string; status: string; startedAt: string };
    }>;
  }>;

  getWorkflowStatus(executionId: string): Promise<{
    id: string;
    workflowId: string;
    workflowName: string;
    status: string;
    /** 0-100. */
    progress: number;
    startedAt: string;
    completedAt?: string;
    error?: string;
    steps: Array<{
      name: string;
      status: string;
      startedAt?: string;
      completedAt?: string;
    }>;
  }>;

  getWorkflowHistory(options: { workflowName?: string; userId?: string; status?: string; limit?: number }): Promise<{
    executions: Array<{
      id: string;
      workflowName: string;
      status: string;
      startedAt: string;
      completedAt?: string;
      startedBy: string;
    }>;
  }>;

  /**
   * Stop a run. The engine stops waiting for the step in flight (its effect,
   * if already sent, stands), drops any pending wait, and settles the run
   * `cancelled`, which reaches the history as a `workflow.run.updated`
   * webhook and a caller watching its `triggerId` as `workflow.run.cancelled`.
   * Idempotent. Throws for an id no run has.
   */
  cancelWorkflow(executionId: string, reason?: string): Promise<CancelWorkflowResult>;

  /** Push trigger-catalog changes to the caller. The callback is a capnweb
   *  stub, so it stays live for the duration of the session. */
  subscribeTriggerChanges(callback: {
    onTriggerChange(event: { type: string; moduleName: string }): Promise<void>;
  }): Promise<void>;

  /** Push live events to the caller for the life of the session.
   *
   *  With `types`, exactly those event types (CloudEvent `type`) are pushed
   *  that are in `EventLogSettings.offered`, so never chat messages
   *  (`chat.message.posted`, which has its own channel); others are ignored, and
   *  start being pushed if a module offering them is installed. Calling again
   *  on the same session replaces the previous registration and its types.
   *  Without `types`, the fixed set
   *  older clients relied on: follow, subscribe, gift, cheer, raid, stream
   *  online/offline and the three ad-break events.
   *
   *  An API key is pushed only the types its scopes cover. Naming one another
   *  scope covers fails with `ScopeRefused`. A type the event rules do not
   *  catalogue, such as a module's own event, is ignored for any key.
   *
   *  Events the api published itself (dashboard tests) are pushed too, with
   *  `source: "api"`; a client that wants only real activity drops those.
   *
   *  Delivery is not gapless: nothing buffers events behind this, so a client
   *  that connects late or reconnects has missed the gap and should re-read
   *  point-in-time state rather than assume a continuous stream. */
  subscribeStreamEvents(callback: StreamEventSubscriber, types?: string[]): Promise<void>;

  /** Push this client's engine events to the caller for the life of the
   *  session: the `CallbackEnvelope`s its callback URL would be sent, and the
   *  requests the engine needs it to answer (see `EngineEventFrame`). A client
   *  with a callback URL gets each event both ways; it is idempotent on the
   *  envelope `id`. An API key is pushed only the events its scopes cover.
   *  Calling again on the same session replaces the previous subscription.
   *
   *  Delivery is at most once, in order, with no replay; `seq` shows a gap.
   *  See docs/services/api/engine-callbacks.md. */
  subscribeEngineEvents(callback: EngineEventSubscriber, options?: EngineEventSubscribeOptions): Promise<void>;

  /** Answer a request pushed on this session's engine event stream, by its
   *  envelope `id`. Rejects when no such request is waiting for this client:
   *  it timed out, was answered already, or was sent to another client. */
  answerEngineRequest(requestId: string, answer: EngineRequestAnswer): Promise<void>;

  /** Read the engine's event log, newest first; see `EventLogQuery`. The
   *  history behind `subscribeStreamEvents`: a client reads a page on load and
   *  on reconnect, then merges live frames by `id`. An API key reads
   *  only the types it would be pushed; naming one another scope covers fails
   *  with `ScopeRefused`. */
  listEvents(query?: EventLogQuery): Promise<EventLogPage>;

  /** The engine's event-type selection, its defaults, what may be selected
   *  and the effective set; see `EventLogSettings`. */
  getEventLogSettings(): Promise<EventLogSettings>;

  /** Replace the selection. Types outside `offered` are kept but have no
   *  effect, so a selection naming an uninstalled module's events still
   *  saves, and reinstalling the module brings the choice back. Logging of a
   *  newly enabled type starts before this resolves. Rejects a malformed
   *  selection: not two lists of event types, or more than 500 in a list. */
  setEventLogSelection(selection: EventLogSelection): Promise<EventLogSettings>;

  /** The chat moderation config the engine runs; see `@woofx3/api/moderation-config`. An engine
   *  that has none stored, or one that no longer parses, answers the default: moderation off.
   *  Needs the `moderation.config` capability. */
  getModerationConfig(): Promise<ModerationConfig>;

  /** Replace the chat moderation config. Rejects with the first problem, in words a streamer
   *  can act on, when `parseModerationConfig` refuses it; otherwise stores it, the engine starts
   *  running it within moments, and the stored (normalised) config is returned. */
  setModerationConfig(config: ModerationConfig): Promise<ModerationConfig>;

  /** The most recent moderated lines, newest first: 1 to 100, 50 by default. Read from the
   *  engine's event log, so they last as long as it keeps events. */
  listModerationActions(limit?: number): Promise<ModerationActionRecord[]>;

  getUserProfile(userId: string): Promise<{
    id: string;
    username: string;
    treats: { total: number; points: number };
    stats?: Record<string, unknown>;
  }>;

  awardTreatsToUser(
    userId: string,
    treatType: string,
    title: string,
    description: string,
    points: number,
    awardedBy: string,
    imageUrl?: string,
    expiresInDays?: number
  ): Promise<{ success: boolean; message: string }>;

  /** Inject a synthetic Twitch event onto the bus. Intended for development
   *  and for exercising alert overlays without a live stream.
   *
   *  `triggerId` and `triggeredBy` behave exactly as on `triggerEvent`: supply
   *  a triggerId to be told how the resulting run ended, since this call's own
   *  result only reports that the event was published. */
  simulateTwitchEvent(
    eventType: string,
    eventData: Record<string, unknown>,
    triggerId?: string,
    triggeredBy?: string
  ): Promise<{ success: boolean; message: string }>;

  // ==================== Config bundles ====================
  // Backup, move and share a creator's configuration. Format and import rules:
  // docs/services/api/config-bundles.md.

  /**
   * The creator's workflows, chat commands, command groups and module
   * resource instances as a versioned bundle. Secrets, tokens, module
   * settings and live resource values are never included; group members and
   * per-user command grants only with `includeMembers`.
   */
  exportConfig(options?: ConfigExportOptions): Promise<ConfigBundle>;

  /**
   * What `importConfig` would do with `bundle` under the same options,
   * without writing anything. Throws when the bundle is malformed, too large,
   * or of an unsupported version.
   */
  previewImport(bundle: ConfigBundle, options?: ConfigImportOptions): Promise<ConfigImportPlan>;

  /**
   * Apply `bundle` through the same paths a save in the UI takes, so every
   * item is validated and announced by the usual webhooks. Re-plans against
   * the engine's current state rather than trusting an earlier preview.
   * Best-effort per item: the result reports each item's outcome.
   */
  importConfig(bundle: ConfigBundle, options?: ConfigImportOptions): Promise<ConfigImportResult>;
}

// ==================== Widgets ====================
//
// Widgets are user-facing components that the Convex scene editor places
// onto a scene canvas. They render alerts and module-supplied data inside
// browser sources. There are two distinct concepts in this contract — keep
// them straight:
//
//   - WidgetDefinition  (in webhooks.ts): a *registered* widget exposed by
//     an installed barkloader module. One row per (module, manifestId).
//     Engine-owned, projected to the UI via the
//     module.widget.{registered,deregistered} webhooks.
//
//   - WidgetInstance    (here):           a *placement* of a registered
//     widget onto a specific scene canvas. UI-owned. Scene-specific.
//     Many instances can reference the same WidgetDefinition; many
//     scenes can share the same WidgetDefinition catalog.
//
// The boundary: the engine never sees WidgetInstances. The UI never owns
// WidgetDefinitions (only consumes them). They communicate through the
// `widgetDefinitionRef` field below, which is the canonical or projection
// id of the WidgetDefinition.

/**
 * A widget *placement* on a scene canvas. Persisted by the UI on
 * `scenes.widgets`. Consumed by the browser source at render time to
 * position + configure each on-screen widget.
 */
export interface WidgetInstance {
  /** Stable id within a scene. UI-generated. The engine never sees this. */
  id: string;
  /**
   * Reference to the registered WidgetDefinition. Prefer the definition's
   * `projectionKey` (`{moduleKey}:widget:{manifestId}`) for cross-instance
   * stability; fall back to `canonicalId` (`{moduleId}:widget:{manifestId}`)
   * for legacy rows. Resolution is the UI's responsibility.
   */
  widgetDefinitionRef: string;
  /** Optional human label displayed in the scene editor only. */
  label?: string;
  /**
   * When set, the widget is anchored to a `sceneSlots` row — `position`
   * and `size` are interpreted relative to the slot's bounds. When unset,
   * they're absolute on the scene canvas.
   */
  slotId?: string;
  position: { x: number; y: number };
  size: { width: number; height: number };
  /**
   * Per-instance configuration values, keyed by
   * `WidgetSettingDefinition.key`. Values must conform to the corresponding
   * setting's `fieldType`; the UI validates on save.
   */
  settings: Record<string, unknown>;
  /** z-order; higher renders on top. Defaults to 0 when omitted. */
  zIndex?: number;
  /** Toggle for hiding without deleting. Defaults to true when omitted. */
  visible?: boolean;
}

/**
 * Catalog response shape — what the engine returns when the UI asks "what
 * widgets does this module expose?". Mirrors `WidgetDefinition` but adds
 * fields the UI may want for richer presentation (install time, source
 * module summary). Used by the optional `listWidgets` Cap'n Web RPC; not
 * required for the webhook-driven path which carries `WidgetDefinition`
 * directly.
 */
export interface WidgetCatalogEntry {
  definition: import("./webhooks").WidgetDefinition;
  /** Composite moduleKey of the source module — surfaces parent context. */
  moduleKey: string;
  moduleName: string;
  moduleVersion: string;
  /** Registration timestamp, ISO 8601, set by the engine on insert. */
  installedAt: string;
}
