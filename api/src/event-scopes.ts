import { ENGINE_SCOPES, type EngineScope } from "@woofx3/api/api-keys";
import { type CallbackEvent, EngineEventType } from "@woofx3/api/webhooks";
import { Catalog, type Domain, STATIC_ENTRIES } from "@woofx3/contracts/eventrules";
import { ScopeRefused } from "./scope-refused";

// Which scope an API key needs to receive each event, pushed or read from the
// event log, beyond the scope of the call itself.
//
// Choosing a scope for a new event: take the one METHOD_SCOPES gives the
// method that reads what the event is about.

export const ENGINE_EVENT_SCOPES: Record<EngineEventType, EngineScope> = {
  [EngineEventType.TWITCH_LINK_CHANGED]: ENGINE_SCOPES.ENGINE_READ,
  [EngineEventType.ENGINE_CAPABILITIES_REPORTED]: ENGINE_SCOPES.ENGINE_READ,

  [EngineEventType.CLIENT_PAIRING_STARTED]: ENGINE_SCOPES.CLIENTS_ADMIN,

  [EngineEventType.MODULE_INSTALLED]: ENGINE_SCOPES.MODULES_READ,
  [EngineEventType.MODULE_INSTALL_FAILED]: ENGINE_SCOPES.MODULES_READ,
  [EngineEventType.MODULE_DELETED]: ENGINE_SCOPES.MODULES_READ,
  [EngineEventType.MODULE_DELETE_FAILED]: ENGINE_SCOPES.MODULES_READ,
  [EngineEventType.MODULE_ASSET_REGISTERED]: ENGINE_SCOPES.MODULES_READ,
  [EngineEventType.MODULE_ASSET_DEREGISTERED]: ENGINE_SCOPES.MODULES_READ,
  [EngineEventType.MODULE_RESOURCE_INSTANCE_CREATED]: ENGINE_SCOPES.MODULES_READ,
  [EngineEventType.MODULE_RESOURCE_INSTANCE_UPDATED]: ENGINE_SCOPES.MODULES_READ,
  [EngineEventType.MODULE_RESOURCE_INSTANCE_DELETED]: ENGINE_SCOPES.MODULES_READ,
  [EngineEventType.MODULE_STORAGE_CHANGED]: ENGINE_SCOPES.MODULES_READ,

  [EngineEventType.MODULE_TRIGGER_REGISTERED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.MODULE_TRIGGER_DEREGISTERED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.MODULE_ACTION_REGISTERED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.MODULE_ACTION_DEREGISTERED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.MODULE_FUNCTION_REGISTERED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.MODULE_FUNCTION_DEREGISTERED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.WORKFLOW_CREATED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.WORKFLOW_UPDATED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.WORKFLOW_DELETED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.WORKFLOW_RUN_STARTED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.WORKFLOW_RUN_COMPLETED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.WORKFLOW_RUN_FAILED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.WORKFLOW_RUN_CANCELLED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.WORKFLOW_RUN_RECORDED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.WORKFLOW_RUN_UPDATED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.WORKFLOW_RUN_STEP_RECORDED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.WORKFLOW_HEALTH_CHANGED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.WORKFLOW_HEALTH_SNAPSHOT]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.WORKFLOW_GROUP_CREATED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.WORKFLOW_GROUP_UPDATED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.WORKFLOW_GROUP_DELETED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.COMMAND_CREATED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.COMMAND_UPDATED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.COMMAND_DELETED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.GROUP_CREATED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.GROUP_UPDATED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.GROUP_DELETED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.GROUP_MEMBER_ADDED]: ENGINE_SCOPES.AUTOMATION_READ,
  [EngineEventType.GROUP_MEMBER_REMOVED]: ENGINE_SCOPES.AUTOMATION_READ,

  // The answer to `dispatchFieldOptionsRequest`, which needs this scope.
  [EngineEventType.ENGINE_RESPONSE_RECEIVED]: ENGINE_SCOPES.AUTOMATION_WRITE,

  [EngineEventType.MODULE_WIDGET_REGISTERED]: ENGINE_SCOPES.SCENES_READ,
  [EngineEventType.MODULE_WIDGET_DEREGISTERED]: ENGINE_SCOPES.SCENES_READ,
  [EngineEventType.WIDGET_STATUS_CHANGED]: ENGINE_SCOPES.SCENES_READ,
  [EngineEventType.SCENE_CREATED]: ENGINE_SCOPES.SCENES_READ,
  [EngineEventType.SCENE_UPDATED]: ENGINE_SCOPES.SCENES_READ,
  [EngineEventType.SCENE_DELETED]: ENGINE_SCOPES.SCENES_READ,

  // As `listOverlayTokens`.
  [EngineEventType.OVERLAY_TOKEN_MINTED]: ENGINE_SCOPES.SCENES_WRITE,
  [EngineEventType.OVERLAY_TOKEN_REVOKED]: ENGINE_SCOPES.SCENES_WRITE,

  [EngineEventType.DATABASE_RECORD_CHANGED]: ENGINE_SCOPES.DATA_READ,
  [EngineEventType.UI_SETTING_CHANGED]: ENGINE_SCOPES.DATA_READ,

  [EngineEventType.ALERT_RECORDED]: ENGINE_SCOPES.STREAM_READ,
  [EngineEventType.ALERT_PLAYING]: ENGINE_SCOPES.STREAM_READ,
  [EngineEventType.ALERT_REPLAYED]: ENGINE_SCOPES.STREAM_READ,
  [EngineEventType.ALERT_COMPLETED]: ENGINE_SCOPES.STREAM_READ,
  [EngineEventType.ALERT_FAILED]: ENGINE_SCOPES.STREAM_READ,
  [EngineEventType.ALERT_TIMED_OUT]: ENGINE_SCOPES.STREAM_READ,
  [EngineEventType.ALERT_SKIPPED]: ENGINE_SCOPES.STREAM_READ,
  [EngineEventType.STREAM_ONLINE]: ENGINE_SCOPES.STREAM_READ,
  [EngineEventType.STREAM_OFFLINE]: ENGINE_SCOPES.STREAM_READ,
  [EngineEventType.SESSION_STARTED]: ENGINE_SCOPES.STREAM_READ,
  [EngineEventType.SESSION_SUMMARY]: ENGINE_SCOPES.STREAM_READ,
  // Only an envelope: `mayReceiveEngineEvent` also checks the stream event inside.
  [EngineEventType.STREAM_EVENT_PUSHED]: ENGINE_SCOPES.STREAM_READ,
};

/** The scope for each stream event the event rules catalogue, by its domain. */
const STREAM_EVENT_DOMAIN_SCOPES: Record<Domain, EngineScope> = {
  activity: ENGINE_SCOPES.STREAM_READ,
  monetization: ENGINE_SCOPES.STREAM_READ,
  chat: ENGINE_SCOPES.STREAM_READ,
  stream: ENGINE_SCOPES.STREAM_READ,
  moderation: ENGINE_SCOPES.CHAT_MODERATE,
  resource: ENGINE_SCOPES.MODULES_READ,
  module: ENGINE_SCOPES.MODULES_READ,
  run: ENGINE_SCOPES.AUTOMATION_READ,
  data: ENGINE_SCOPES.DATA_READ,
};

const CATALOG = Catalog.static();

/**
 * The scope a stream event type needs, or null when the event rules do not
 * catalogue it. Its names are open-ended: a trigger may offer a module's own
 * event or one of the engine's internal subjects (`db.workflow.updated`), and
 * nothing says what those carry, so no scope covers them.
 */
export function streamEventScope(type: string): EngineScope | null {
  const entry = CATALOG.lookup(type);
  return entry === null ? null : STREAM_EVENT_DOMAIN_SCOPES[entry.domain];
}

/** Whether a client with `scopes` (null is full access) may receive a stream event of `type`. */
export function mayReceiveStreamEvent(scopes: readonly EngineScope[] | null, type: string): boolean {
  if (scopes === null) {
    return true;
  }
  const scope = streamEventScope(type);
  return scope !== null && scopes.includes(scope);
}

/**
 * Throws `ScopeRefused` for the first of `types` that a scope the client lacks
 * covers, naming it and `call`. A type no scope covers passes: the caller
 * leaves it out, as it would a type nothing publishes.
 */
export function assertMayNameStreamEvents(
  scopes: readonly EngineScope[] | null,
  types: readonly string[],
  call: string
): void {
  for (const type of types) {
    const scope = streamEventScope(type);
    if (scopes !== null && scope !== null && !scopes.includes(scope)) {
      throw new ScopeRefused(`${call} ${type}`, scope);
    }
  }
}

/** Every stream event type a key with `scopes` may receive. */
export function readableStreamEvents(scopes: readonly EngineScope[]): string[] {
  return STATIC_ENTRIES.map((entry) => entry.type).filter((type) => mayReceiveStreamEvent(scopes, type));
}

/**
 * Whether a client with `scopes` (null is full access) may be pushed `event`.
 * An event type missing from the table is refused to every scoped client.
 */
export function mayReceiveEngineEvent(scopes: readonly EngineScope[] | null, event: CallbackEvent): boolean {
  if (scopes === null) {
    return true;
  }
  if (!scopes.includes(ENGINE_EVENT_SCOPES[event.type])) {
    return false;
  }
  return event.type !== EngineEventType.STREAM_EVENT_PUSHED || mayReceiveStreamEvent(scopes, event.frame.type);
}
