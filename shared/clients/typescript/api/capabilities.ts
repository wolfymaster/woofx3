import type { EngineHosting } from "./api";

/**
 * Engine capability ids: the features this engine build supports that a
 * client may need to detect before using. `getEngineCapabilities()` returns
 * exactly these values, so an id listed here is a promise the engine keeps.
 *
 * A client asks for this list rather than comparing `getEngineInfo().version`
 * against the release that shipped a feature: a build from source reports
 * `dev`, and a list keeps clients from tracking which release shipped what.
 * The capability table in docs/services/api/capabilities.md records each
 * id's first release (its Since column) only so a client knows when every
 * supported engine has the id and its check can be removed.
 *
 * An id is `<area>.<feature>` in camelCase and never changes meaning once
 * shipped: a behavior change that clients must tell apart gets a new id.
 * Every id must also be listed in docs/services/api/capabilities.md.
 */
export const ENGINE_CAPABILITIES = {
  /**
   * This engine runs on the streamer's own machine under the desktop app
   * (`getEngineInfo().hosting` is `local`). Advertised only by such an engine;
   * see HOSTING_ENGINE_CAPABILITIES.
   */
  engineLocalMode: "engine.localMode",
  /**
   * Browser pairing (./pairing.ts): the gateway's `startPairing`,
   * `claimPairing` and `cancelPairing`, `ping().pairing`, an approver's
   * `lookupPairing`, `decidePairing` and `listPendingPairings`, the
   * `client.pairing.started` event, and paired clients bound to their origin.
   * Advertised only by a local or self-hosted engine; see
   * HOSTING_ENGINE_CAPABILITIES.
   */
  clientsPairing: "clients.pairing",
  /**
   * How entries are offered: the fields of `CatalogOffer` on triggers and
   * actions, the bundled triggers for events several platforms
   * send, and conditions on `${trigger.platform}` and, in a wait,
   * `${event.platform}`.
   */
  catalogCategories: "catalog.categories",
  /**
   * API keys (./api-keys.ts): `createApiKey`, `listApiKeys` and
   * `revokeApiKey`, and clients limited to their scopes, whose calls outside
   * them are refused with `SCOPE_REFUSED` (./rpc.ts).
   */
  clientsApiKeys: "clients.apiKeys",
  /**
   * Device login (./pairing.ts): a program outside a browser starts a pairing
   * of kind `device` with the scopes it asks for, and claims an API key once
   * a client approves it. Approvers see each pairing's `kind` and `scopes`.
   */
  clientsDeviceLogin: "clients.deviceLogin",
  /**
   * Events targets: `registerClient`'s `eventsUrl` and `eventsToken`, and
   * `setEventsTarget`. A client with a target gets its events in batches
   * there instead of on its callback URL.
   */
  callbacksEventsTarget: "callbacks.eventsTarget",
  /**
   * Databases (./databases.ts): the `database` resource kind, the
   * `listDatabaseRecords`, `getDatabaseRecord`, `createDatabaseRecord`,
   * `updateDatabaseRecord`, `deleteDatabaseRecord` and
   * `listPublicDatabaseRecords` methods, the `database.record.changed`
   * event, and the `database.insert`, `database.update` and `database.get`
   * workflow actions.
   */
  databases: "databases.records",
  /**
   * Chat moderation (./moderation-config.ts): `getModerationConfig`,
   * `setModerationConfig` and `listModerationActions`, and a connectors host
   * that runs the config on chat.
   */
  moderationConfig: "moderation.config",
  /**
   * Workflow groups (alert groups): `listWorkflowGroups`, `createWorkflowGroup`,
   * `updateWorkflowGroup`, `deleteWorkflowGroup`, `setWorkflowGroupEnabled`,
   * `addWorkflowGroupMembers`, `removeWorkflowGroupMembers`, the
   * `workflow_group.*` events, and `groupIds` on workflows.
   */
  workflowsGroups: "workflows.groups",
  /**
   * Simulated runs: the `simulated` option of `triggerWorkflowByName`, which
   * runs a workflow from sample data with its event marked as a simulation.
   */
  workflowsSimulatedRun: "workflows.simulatedRun",
  /**
   * Scene preview version switching: the scene overlay framed by the editor
   * follows the `view` its layout messages name (`PreviewLayoutMessage` in
   * @woofx3/scene/editor), switching between the published scene and the
   * draft in place instead of being reloaded at another URL.
   */
  scenesPreviewView: "scenes.previewView",
  /**
   * Licensed marketplace installs: `installMarketplaceListing` takes a
   * `licenseKey`, or claims the listing itself (anonymously when it is free
   * and there is no `buyerToken`), downloads with the key and the engine's
   * install id, keeps the key on the installed module, and answers
   * `payment_required` with the purchase `intent`.
   * `getInstalledModuleLicense` reads the kept key back.
   */
  marketplaceLicenseKeys: "marketplace.licenseKeys",
  /**
   * Licensed bundle installs: `installMarketplaceBundle` claims the overlay or
   * alert listing (anonymously for a free listing with no `buyerToken`) and
   * downloads its bundle with the license key and the engine's install id.
   */
  marketplaceBundleLicenseKeys: "marketplace.bundleLicenseKeys",
  /**
   * Stamped events: every event the engine publishes carries the `origin`,
   * `occurredat` and `dataschema` envelope extensions, and `simulated` and
   * `platformeventid` where they apply. See docs/contracts/cloudevents/index.md.
   */
  eventsEnvelope: "events.envelope",
  /**
   * The workflow trigger's `maxEventAge` (`TriggerConfig.maxEventAge` in
   * ./workflow-definition.ts): an engine that has it starts no run and raises
   * no alert for an event older than the window, and takes the field on save.
   * One without it accepts the field and ignores it.
   */
  eventsMaxEventAge: "events.maxEventAge",
  /**
   * Every event the engine publishes carries its canonical name, and workflow
   * triggers, stored event names and the bus all use it. An engine without the
   * id publishes the names used before the grammar.
   */
  eventsCanonicalNames: "events.canonicalNames",
  /**
   * `getPlatformAccess` (./action-access.ts): each platform's state and
   * actions with the scopes the caller's link was granted, and the
   * `chat.shoutout` gateway action. An engine without the id offers no
   * user actions on a person.
   */
  platformsAccess: "platforms.access",
  /**
   * `commandDecisions` on module installs, and `commandConflicts` on
   * `module.install_failed`: a module command whose name is taken stops the
   * install for the streamer to decide. An engine without the id registers a
   * second command with the name, and chat runs only the older one.
   */
  modulesCommandConflicts: "modules.commandConflicts",
  /**
   * `getAnalyticsSettings` and `setAnalyticsSettings`: whether free trials
   * count as subs. An engine without the id counts every trial it is told of.
   */
  analyticsFreeTrials: "analytics.freeTrials",
} as const;

export type EngineCapability = (typeof ENGINE_CAPABILITIES)[keyof typeof ENGINE_CAPABILITIES];

/**
 * Version of the `EngineCapabilities` response shape itself, not of the
 * engine. It changes only if the response stops being a flat id list.
 */
export const ENGINE_CAPABILITIES_SCHEMA = 1;

/**
 * Returned by `getEngineCapabilities()`. `capabilities` is sorted and
 * unique. It is typed `string[]` rather than `EngineCapability[]` because a
 * client built against an older contract must tolerate ids it does not know.
 */
export interface EngineCapabilities {
  schema: typeof ENGINE_CAPABILITIES_SCHEMA;
  capabilities: string[];
}

/**
 * Ids declared here that this build does not advertise, so clients can name
 * them before or after the engine supports them: a shared contract that lands
 * before the engine implements it, or an older protocol the engine no longer
 * serves.
 */
export const UNADVERTISED_ENGINE_CAPABILITIES: ReadonlySet<EngineCapability> = new Set<EngineCapability>([
  // What a run causes is not marked as simulated yet, and the run is recorded like a real one.
  ENGINE_CAPABILITIES.workflowsSimulatedRun,
]);

/**
 * Ids that describe how an engine is run rather than what its build can do,
 * each advertised only by an engine whose deployment declares one of the
 * listed hostings (`EngineInfo.hosting`).
 */
export const HOSTING_ENGINE_CAPABILITIES: ReadonlyMap<EngineCapability, readonly EngineHosting[]> = new Map<
  EngineCapability,
  readonly EngineHosting[]
>([
  [ENGINE_CAPABILITIES.engineLocalMode, ["local"]],
  [ENGINE_CAPABILITIES.clientsPairing, ["local", "self"]],
]);

/** Whether an engine with `hosting` offers browser pairing: whether it advertises `clients.pairing`. */
export function hostingOffersPairing(hosting: EngineHosting | null): boolean {
  return supportedEngineCapabilities(hosting).includes(ENGINE_CAPABILITIES.clientsPairing);
}

/**
 * The capability ids this engine advertises, sorted and unique: every id its
 * build supports, plus the ids for `hosting` when the deployment declares one.
 */
export function supportedEngineCapabilities(hosting: EngineHosting | null = null): EngineCapability[] {
  return [...new Set(Object.values(ENGINE_CAPABILITIES))]
    .filter((id) => !UNADVERTISED_ENGINE_CAPABILITIES.has(id))
    .filter((id) => {
      const required = HOSTING_ENGINE_CAPABILITIES.get(id);
      return required === undefined || (hosting !== null && required.includes(hosting));
    })
    .sort();
}

/**
 * A `getEngineCapabilities()` answer as read by a client: every id listed,
 * sorted and unique, including ids this contract does not declare (a newer
 * engine lists features an older client has never heard of). Entries that
 * are not strings, and empty strings, are dropped.
 *
 * Throws on an answer that is not the schema-1 shape. A different `schema`
 * means the answer is no longer a flat id list, and guessing at it could
 * offer a feature the engine does not have.
 */
export function parseEngineCapabilities(raw: unknown): EngineCapabilities {
  if (typeof raw !== "object" || raw === null || Array.isArray(raw)) {
    throw new Error(`Engine answered getEngineCapabilities with ${JSON.stringify(raw) ?? String(raw)}`);
  }
  const body = raw as { schema?: unknown; capabilities?: unknown };
  if (body.schema !== ENGINE_CAPABILITIES_SCHEMA) {
    throw new Error(
      `Engine answered getEngineCapabilities with schema ${JSON.stringify(body.schema) ?? "undefined"}; this client reads schema ${ENGINE_CAPABILITIES_SCHEMA}`
    );
  }
  if (!Array.isArray(body.capabilities)) {
    throw new Error("Engine answered getEngineCapabilities without a capabilities list");
  }
  const ids = new Set<string>();
  for (const id of body.capabilities) {
    if (typeof id === "string" && id !== "") {
      ids.add(id);
    }
  }
  return { schema: ENGINE_CAPABILITIES_SCHEMA, capabilities: [...ids].sort() };
}
