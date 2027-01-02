import type { EngineHosting, UISetting } from "@woofx3/api";
import { CALLER_TIMEOUT_MS } from "@woofx3/api/platform-gateway";
import type {
  CallbackEvent,
  CommandCreatedEvent,
  CommandDeletedEvent,
  CommandUpdatedEvent,
  GroupCreatedEvent,
  GroupDeletedEvent,
  GroupMemberAddedEvent,
  GroupMemberRemovedEvent,
  GroupUpdatedEvent,
  SceneCreatedEvent,
  SceneDeletedEvent,
  SceneUpdatedEvent,
  WorkflowCreatedEvent,
  WorkflowDeletedEvent,
  WorkflowGroupCreatedEvent,
  WorkflowGroupDeletedEvent,
  WorkflowGroupUpdatedEvent,
  WorkflowUpdatedEvent,
} from "@woofx3/api/webhooks";
import { EngineEventType } from "@woofx3/api/webhooks";
import Event, { type BaseEvent } from "@woofx3/common/cloudevents/BaseEvent";
import { encode } from "@woofx3/common/cloudevents/utils";
import {
  INTEGRATION_ENABLED_UPDATED_SUBJECT,
  INTEGRATION_TOKEN_UPDATED_SUBJECT,
  type IntegrationEventPayloads,
  type IntegrationId,
  integrationEnabledSettingKey,
} from "@woofx3/common/integrations/integration-settings";
import type { SharedLogger } from "@woofx3/common/logging";
import type { Client } from "@woofx3/db/client.pb";
import type { ResponseStatus } from "@woofx3/db/common.pb";
import type NATSClient from "@woofx3/nats/src/client";
import { TwitchOAuthClient } from "@woofx3/twitch/oauth";
import { RpcTarget } from "capnweb";
import type { ClientRevocation } from "../client-sessions";
import { DEFAULT_COMPANION_REQUEST_TIMEOUT_MS } from "../config";
import type { DbClient } from "../db-client";
import type { EngineEventStream } from "../engine-event-stream";
import type { LogAccessTokens } from "../engine-logs/LogAccessTokens";
import type { LogStore } from "../engine-logs/LogStore";
import type { EventLogSelectionSource } from "../event-log-selection";
import { releaseStub } from "../held-stub";
import { EngineInstallId } from "../install-id";
import type { MarketplaceClient } from "../marketplace-client";
import type { PairingRegistry } from "../pairing";
import { PlatformGatewayClient } from "../platform-gateway-client";
import type { StreamEventBroadcaster } from "../stream-event-broadcaster";
import { TwitchDeviceLogins } from "../twitch-device-login";
import { TwitchProfiles } from "../twitch-profiles";
import { type TwitchLinkChange, TwitchTokenSource } from "../twitch-token-source";
import { UNVERSIONED } from "../version";
import type { WebhookClient } from "../webhook-client";
import { rebuildWorkflowDefinition, timestampToIso } from "./helpers";
import { moduleProjectionKey } from "./projection-key";
import type { WorkflowItem } from "./types";

/**
 * How long a request to the engine waits for its answer. The engine answers
 * as soon as it has decided -- before any step runs -- so this only expires
 * when nothing is listening.
 */
const ENGINE_REQUEST_TIMEOUT_MS = 5_000;

/**
 * Runs a module function in the barkloader sandbox and waits for its return
 * value. `BarkloaderClient` is the production implementation; a timeout
 * rejects with its `InvokeTimeoutError`.
 */
/** Envelope extensions a route sets on an event it publishes; everything else defaults in `Event()`. */
export type EnvelopeStamp = Pick<BaseEvent<unknown>, "origin" | "simulated" | "occurredat">;

export interface FunctionInvoker {
  isConnected(): boolean;
  invoke(func: string, event: Record<string, unknown>): Promise<unknown>;
}

export interface ApiOptions {
  db: DbClient;
  nats: NATSClient | null;
  functions: FunctionInvoker | null;
  barkloaderUrl: string;
  /** The engine secret barkloader authenticates its management routes with. */
  barkloaderKey: string;
  streamwareUrl?: string;
  sceneManagerUrl: string;
  apiUrl: string;
  logger: SharedLogger;
  /** The running release (`WOOFX3_VERSION`); "dev" for an unversioned build. */
  version?: string;
  /** How this engine is run (`WOOFX3_HOSTING`), or null when the deployment does not say. */
  hosting?: EngineHosting | null;
  /** The marketplace to install and read the catalog from; null or absent when it is turned off. */
  marketplace?: MarketplaceClient | null;
  /** The engine's public Twitch app (`WOOFX3_TWITCH_PUBLIC_CLIENT_ID`), for device logins; null or absent when it has none. */
  twitchPublicClientId?: string | null;
  /** The engine's confidential Twitch app (`WOOFX3_TWITCH_CLIENT_ID`); null or absent when it has none. */
  twitchClientId?: string | null;
  /** Twitch's OAuth endpoints; Twitch itself when absent. */
  twitchOAuth?: TwitchOAuthClient;
  /** How long a send to the platform gateway waits for its reply; the contract's CALLER_TIMEOUT_MS when absent. */
  platformGatewayTimeoutMs?: number;
  /** Epoch milliseconds now; `Date.now` when absent. */
  clock?: () => number;
  /**
   * How long `setRelayConfig` waits for the connectors host's companion
   * gateway to store a configuration (`WOOFX3_COMPANION_REQUEST_TIMEOUT_MS`);
   * DEFAULT_COMPANION_REQUEST_TIMEOUT_MS when absent.
   */
  companionRequestTimeoutMs?: number;
}

async function barkloaderRequestError(response: Response): Promise<Error> {
  const body = await response.text();
  return new Error(`Barkloader request failed (${response.status} ${response.statusText}): ${body || "empty body"}`);
}

/**
 * Shared host state and internal helpers for route modules.
 */
export class ApiRouteHost extends RpcTarget {
  /**
   * Each held trigger-change callback, with the session that subscribed it
   * (the callback itself for an in-process caller with no session) and that
   * session's client (null for an in-process caller).
   */
  protected triggerSubscribers = new Map<
    {
      onTriggerChange(event: { type: string; moduleName: string }): Promise<void>;
    },
    { session: object; clientId: string | null }
  >();
  protected webhookClient: WebhookClient | null = null;
  protected streamEventBroadcaster: StreamEventBroadcaster | null = null;
  protected engineEventStream: EngineEventStream | null = null;
  protected eventLogSelection: EventLogSelectionSource | null = null;
  protected clientRevocation: ClientRevocation | null = null;
  /** The engine's own log files, and the tokens for its plain HTTP log routes. */
  protected logStore: LogStore | null = null;
  protected logAccessTokens: LogAccessTokens | null = null;
  /** The engine's browser pairings and device logins; null until `setPairingRegistry`. */
  protected pairingRegistry: PairingRegistry | null = null;
  /**
   * The linked Twitch account's token. An instance property, not a method,
   * so capnweb never offers it to a client.
   */
  readonly twitchToken: TwitchTokenSource;
  /** Twitch device logins in progress. An instance property for the same reason as `twitchToken`. */
  readonly twitchDeviceLogins: TwitchDeviceLogins;
  /** The linked account's Helix profile. An instance property for the same reason as `twitchToken`. */
  readonly twitchProfiles: TwitchProfiles;
  /** The platform gateway in connectors. An instance property for the same reason as `twitchToken`. */
  readonly platformGateway: PlatformGatewayClient;
  /** What the marketplace counts this engine's license key downloads by. An instance property for the same reason as `twitchToken`. */
  readonly installId: EngineInstallId;

  protected db: DbClient;
  protected nats: NATSClient | null;
  protected functions: FunctionInvoker | null;
  protected barkloaderUrl: string;
  /** An instance property for the same reason as `twitchToken`. */
  protected readonly barkloaderKey: string;
  protected streamwareUrl: string;
  protected sceneManagerUrl: string;
  protected apiUrl: string;
  protected logger: SharedLogger;
  protected version: string;
  protected hosting: EngineHosting | null;
  protected marketplace: MarketplaceClient | null;
  protected readonly clock: () => number;
  protected readonly companionRequestTimeoutMs: number;

  protected getBarkloaderBaseUrl(): string {
    return this.barkloaderUrl.endsWith("/") ? this.barkloaderUrl.slice(0, -1) : this.barkloaderUrl;
  }

  /** The one way to reach barkloader's HTTP routes: every one but public asset reads needs the bearer. */
  protected barkloaderFetch(path: string, init?: RequestInit): Promise<Response> {
    const headers = new Headers(init?.headers);
    headers.set("Authorization", `Bearer ${this.barkloaderKey}`);
    return fetch(`${this.getBarkloaderBaseUrl()}${path}`, { ...init, headers });
  }

  protected async barkloaderRequest(path: string, init?: RequestInit): Promise<Response> {
    const response = await this.barkloaderFetch(path, init);
    if (!response.ok) {
      throw await barkloaderRequestError(response);
    }
    return response;
  }

  /**
   * `barkloaderRequest` for a lookup where "not there" is an expected
   * answer: a 404 resolves to null instead of throwing. Every other failure
   * still throws.
   */
  protected async barkloaderRequestOrNull(path: string, init?: RequestInit): Promise<Response | null> {
    const response = await this.barkloaderFetch(path, init);
    if (response.status === 404) {
      await response.body?.cancel();
      return null;
    }
    if (!response.ok) {
      throw await barkloaderRequestError(response);
    }
    return response;
  }

  protected workflowToItem(wf: {
    id?: string;
    name?: string;
    description?: string;
    enabled?: boolean;
    stepsJson?: string;
    triggerJson?: string;
    revision?: number;
    createdAt?: { seconds?: bigint; nanos?: number };
    updatedAt?: { seconds?: bigint; nanos?: number };
    taxonomy?: string[];
    groupIds?: string[];
    createdByType?: string;
    createdByRef?: string;
    manifestId?: string;
  }): WorkflowItem {
    const projectionKey = moduleProjectionKey(wf, "workflow");
    return {
      id: wf.id ?? "",
      name: wf.name ?? "",
      description: wf.description ?? "",
      isEnabled: wf.enabled ?? false,
      definition: rebuildWorkflowDefinition(wf),
      revision: wf.revision,
      stats: { runsToday: 0, successRate: 100 },
      createdAt: timestampToIso(wf.createdAt),
      updatedAt: timestampToIso(wf.updatedAt),
      taxonomy: wf.taxonomy ?? [],
      groupIds: wf.groupIds ?? [],
      ...(projectionKey ? { projectionKey } : {}),
    };
  }

  /**
   * Re-read the callback list after a client was revoked: it drops a deleted
   * client for good, and lists again one whose delete failed. Never throws:
   * a failed refresh is logged, and the list is read again on the next one.
   */
  protected async refreshCallbackUrlsAfterRevoke(clientId: string): Promise<void> {
    if (!this.webhookClient) {
      return;
    }
    try {
      await this.webhookClient.refreshCallbackUrls();
    } catch (err) {
      this.logger.error("Failed to refresh callback URLs after revoking a client", {
        clientId,
        error: err instanceof Error ? err.message : String(err),
      });
    }
  }

  /**
   * Delete `client` and end everything it holds: its cached credentials, its
   * sessions and every delivery to it. Answers with db-proxy's verdict.
   */
  protected async deleteClientAndRevoke(client: Pick<Client, "id" | "clientId">): Promise<ResponseStatus> {
    const { id, clientId } = client;
    let status: ResponseStatus;
    try {
      status = await this.db.deleteClient(id);
    } finally {
      // After the delete, not before: from here on a fresh validation is
      // refused by db-proxy, so only sessions admitted before this point can
      // exist, and revoking ends those and any still authenticating. In a
      // `finally`, because a delete that committed can still fail on its way
      // back. Revoking a client the delete did not remove costs it its open
      // sessions and its callbacks until the refresh below lists it again;
      // it authenticates again and loses nothing else.
      this.clientRevocation?.revoke(clientId);
      // Not awaited: the reply must go out before the revoked sessions'
      // sockets close, which happens on the next macrotask, and a client
      // deleting itself is waiting on that reply.
      void this.refreshCallbackUrlsAfterRevoke(clientId);
    }
    if (status.code === "OK") {
      // Only once db-proxy confirms the delete, and in the same turn as the
      // refresh above started, so neither it nor any later refresh lists the
      // client again.
      this.webhookClient?.forgetDeletedClient(clientId);
    }
    return status;
  }

  /** Best effort: a failed or unconfigured send is logged, never thrown. */
  protected async emitWebhook(event: CallbackEvent, context: Record<string, unknown>): Promise<void> {
    if (!this.webhookClient) {
      this.logger.warn("No webhook client set, skipping webhook", { type: event.type, ...context });
      return;
    }
    try {
      await this.webhookClient.send(event);
    } catch (err) {
      this.logger.error("Failed to send webhook", { type: event.type, ...context, err });
    }
  }

  protected async emitWorkflowWebhook(
    event: WorkflowCreatedEvent | WorkflowUpdatedEvent | WorkflowDeletedEvent
  ): Promise<void> {
    await this.emitWebhook(event, {});
  }

  protected async emitCommandWebhook(
    event: CommandCreatedEvent | CommandUpdatedEvent | CommandDeletedEvent
  ): Promise<void> {
    await this.emitWebhook(event, {});
  }

  protected async emitGroupWebhook(
    event: GroupCreatedEvent | GroupUpdatedEvent | GroupDeletedEvent | GroupMemberAddedEvent | GroupMemberRemovedEvent
  ): Promise<void> {
    await this.emitWebhook(event, {});
  }

  protected async emitWorkflowGroupWebhook(
    event: WorkflowGroupCreatedEvent | WorkflowGroupUpdatedEvent | WorkflowGroupDeletedEvent
  ): Promise<void> {
    await this.emitWebhook(event, {});
  }

  protected async emitSceneWebhook(event: SceneCreatedEvent | SceneUpdatedEvent | SceneDeletedEvent): Promise<void> {
    await this.emitWebhook(event, {});
  }

  /** Announces a local UI setting write. Best effort: a reader that missed it pages the changes. */
  protected async emitUISettingWebhook(setting: UISetting): Promise<void> {
    await this.emitWebhook(
      {
        type: EngineEventType.UI_SETTING_CHANGED,
        namespace: setting.namespace,
        key: setting.key,
        revision: setting.revision,
        deleted: setting.deleted,
        value: setting.value,
      },
      { namespace: setting.namespace, key: setting.key }
    );
  }

  /**
   * Forgets the old account's profile and announces the change. The webhook
   * is best effort: a reader that missed it reads `getTwitchLink`.
   */
  private onTwitchLinkChanged(change: TwitchLinkChange): void {
    this.twitchProfiles.forget();
    void this.emitWebhook(
      { type: EngineEventType.TWITCH_LINK_CHANGED, ...change },
      { revision: change.revision, twitchUserId: change.linked ? change.userId : null }
    );
  }

  /**
   * Write the linked Twitch account's token, mark the integration enabled and
   * tell the services that hold one to reload it. `engineUserId` scopes the
   * row to the engine user who linked it, when known.
   *
   * Linking again re-enables, so a Convex re-registration (which calls
   * setTwitchToken) switches a disabled integration back on.
   */
  protected async storeTwitchToken<T extends { userId: string }>(stored: T, engineUserId?: string): Promise<void> {
    await this.twitchToken.store(stored, engineUserId);
    await this.writeIntegrationEnabled("twitch", true);
    await this.announceIntegrationChanged("twitch", true);
  }

  /**
   * Record whether an integration should run. The token and this row are two
   * writes, not one transaction: an adapter runs while it is connected AND
   * enabled, and the host's 60 s reconcile heals a missed event or a crash
   * between the writes. Throws when the row is not stored, so the RPC fails
   * rather than reporting a link the host will not act on.
   */
  protected async writeIntegrationEnabled(id: IntegrationId, enabled: boolean): Promise<void> {
    const key = integrationEnabledSettingKey(id);
    if (!(await this.db.trySetSetting(key, String(enabled)))) {
      throw new Error(`could not store ${key}`);
    }
  }

  /**
   * Engine `settings` writes publish no event of their own. The enabled event
   * goes first so a listener that reacts to the token event already sees the
   * new flag. Each publish is best effort: the rows are written, so a missed
   * event only delays the pickup until the next reconcile.
   */
  protected async announceIntegrationChanged(id: IntegrationId, enabled: boolean): Promise<void> {
    await this.publishBestEffort(INTEGRATION_ENABLED_UPDATED_SUBJECT, { integration: id, enabled });
    await this.publishBestEffort(INTEGRATION_TOKEN_UPDATED_SUBJECT, { integration: id });
  }

  private async publishBestEffort<S extends keyof IntegrationEventPayloads>(
    subject: S,
    payload: IntegrationEventPayloads[S]
  ): Promise<void> {
    try {
      await this.publishEvent(subject, payload);
    } catch (err) {
      this.logger.warn(`Failed to publish ${subject}`, { err });
    }
  }

  protected dropTriggerSubscribers(matches: (owner: { session: object; clientId: string | null }) => boolean): void {
    for (const [held, owner] of this.triggerSubscribers) {
      if (matches(owner)) {
        this.triggerSubscribers.delete(held);
        releaseStub(held);
      }
    }
  }

  protected async notifyTriggerChange(moduleName: string): Promise<void> {
    type Subscriber = { onTriggerChange(event: { type: string; moduleName: string }): Promise<void> };
    const dead: Subscriber[] = [];
    for (const cb of this.triggerSubscribers.keys()) {
      try {
        await cb.onTriggerChange({ type: "registered", moduleName });
      } catch {
        dead.push(cb);
      }
    }
    for (const cb of dead) {
      if (this.triggerSubscribers.delete(cb)) {
        releaseStub(cb);
      }
    }
  }

  /**
   * Publish an event type no shared factory models -- a pass-through of a
   * module-supplied type, or one that belongs to no family.
   *
   * Where a typed factory does exist, prefer `publishEventTuple`: it carries
   * the payload interface, so a field the contract declares cannot be quietly
   * left out.
   */
  protected async publishEvent(
    eventType: string,
    data: Record<string, unknown>,
    subject?: string,
    platform?: string,
    source = "api",
    correlation?: { triggerId?: string; triggeredBy?: string },
    stamp?: EnvelopeStamp
  ): Promise<void> {
    // `platform` is a top-level CloudEvents extension attribute, not payload:
    // event types are platform-agnostic, so it is the only thing telling a
    // workflow where a `follow.received` came from. Omitted rather than empty
    // for events with no originating platform.
    //
    // `correlation` is likewise extension attributes rather than payload, and
    // is grouped into one object because it travels together: a caller that
    // supplies a triggerId is waiting on the run the event causes, and the
    // engine echoes both onto the lifecycle events it emits. Omitted entirely
    // for the events nobody is waiting on, which is most of them.
    const event = Event<Record<string, unknown>>(
      {
        type: eventType,
        source,
        ...(platform ? { platform } : {}),
        ...(correlation?.triggerId ? { triggerId: correlation.triggerId } : {}),
        ...(correlation?.triggeredBy ? { triggeredBy: correlation.triggeredBy } : {}),
        ...stamp,
      },
      data
    );
    await this.publishBytes(subject ?? eventType, encode(event), {
      eventType,
      eventId: event.id,
    });
  }

  /**
   * Send a CloudEvent as a NATS request and decode the receiver's JSON reply.
   *
   * For a command whose caller needs the receiver's answer, where
   * `publishEvent` would return before the receiver had decided anything.
   * Built like `publishEvent`, so a receiver subscribed to the same subject
   * reads either the same way.
   */
  protected async requestEvent<T>(
    eventType: string,
    data: Record<string, unknown>,
    correlation?: { triggerId?: string; triggeredBy?: string },
    timeoutMs = ENGINE_REQUEST_TIMEOUT_MS
  ): Promise<T> {
    const event = Event<Record<string, unknown>>(
      {
        type: eventType,
        source: "api",
        ...(correlation?.triggerId ? { triggerId: correlation.triggerId } : {}),
        ...(correlation?.triggeredBy ? { triggeredBy: correlation.triggeredBy } : {}),
      },
      data
    );
    return this.requestBytes<T>(eventType, encode(event), timeoutMs);
  }

  /** Send a plain JSON body as a NATS request and decode the JSON reply. */
  protected async requestJson<T>(subject: string, body: unknown, timeoutMs = ENGINE_REQUEST_TIMEOUT_MS): Promise<T> {
    return this.requestBytes<T>(subject, new TextEncoder().encode(JSON.stringify(body)), timeoutMs);
  }

  private async requestBytes<T>(subject: string, payload: Uint8Array, timeoutMs: number): Promise<T> {
    if (!this.nats) {
      throw new Error("NATS client not available");
    }
    let reply: { data: Uint8Array };
    try {
      reply = await this.nats.request(subject, payload, { timeout: timeoutMs });
    } catch (err) {
      const detail = err instanceof Error ? err.message : String(err);
      throw new Error(`No answer on ${subject} (is the workflow engine running?): ${detail}`);
    }
    return JSON.parse(new TextDecoder().decode(reply.data)) as T;
  }

  /**
   * Publish an `EventTuple` from one of the shared event factories, which is
   * how every other service publishes.
   */
  protected async publishEventTuple([subject, payload]: [string, Uint8Array]): Promise<void> {
    await this.publishBytes(subject, payload, { eventType: subject });
  }

  private async publishBytes(
    subject: string,
    payload: Uint8Array,
    log: { eventType: string; eventId?: string }
  ): Promise<void> {
    if (!this.nats) {
      this.logger.error("Cannot publish event - NATS client not available", { eventType: log.eventType });
      throw new Error("NATS client not available");
    }

    this.logger.debug("Publishing event to NATS", { ...log, subject });
    await this.nats.publish(subject, payload);
    this.logger.info("Event published successfully", { ...log, subject });
  }

  constructor(opts: ApiOptions) {
    super();
    if (!opts.db) {
      throw new Error("ApiOptions.db is required");
    }
    if (!opts.barkloaderUrl) {
      throw new Error("ApiOptions.barkloaderUrl is required");
    }
    if (!opts.barkloaderKey) {
      throw new Error("ApiOptions.barkloaderKey is required");
    }
    if (!opts.sceneManagerUrl) {
      throw new Error("ApiOptions.sceneManagerUrl is required");
    }
    this.db = opts.db;
    this.installId = new EngineInstallId(this.db);
    const twitchOAuth = opts.twitchOAuth ?? new TwitchOAuthClient();
    this.twitchToken = new TwitchTokenSource({
      db: this.db,
      dashboard: () => this.webhookClient,
      ownClientId: opts.twitchClientId ?? null,
      publicClient: twitchOAuth,
      onLinkChanged: (change) => this.onTwitchLinkChanged(change),
      now: opts.clock,
    });
    this.twitchProfiles = new TwitchProfiles({ logger: opts.logger, now: opts.clock });
    this.twitchDeviceLogins = new TwitchDeviceLogins({
      clientId: opts.twitchPublicClientId ?? null,
      oauth: twitchOAuth,
      storeToken: (token) => this.storeTwitchToken(token),
      logger: opts.logger,
    });
    this.platformGateway = new PlatformGatewayClient({
      nats: opts.nats,
      logger: opts.logger,
      timeoutMs: opts.platformGatewayTimeoutMs ?? CALLER_TIMEOUT_MS,
    });
    this.nats = opts.nats;
    this.functions = opts.functions;
    this.barkloaderUrl = opts.barkloaderUrl;
    this.barkloaderKey = opts.barkloaderKey;
    this.streamwareUrl = opts.streamwareUrl ?? "";
    this.sceneManagerUrl = opts.sceneManagerUrl;
    this.apiUrl = opts.apiUrl;
    this.logger = opts.logger;
    this.version = opts.version ?? UNVERSIONED;
    this.hosting = opts.hosting ?? null;
    this.marketplace = opts.marketplace ?? null;
    this.clock = opts.clock ?? (() => Date.now());
    this.companionRequestTimeoutMs = opts.companionRequestTimeoutMs ?? DEFAULT_COMPANION_REQUEST_TIMEOUT_MS;
  }
}

/**
 * Declare a route module.
 *
 * Route modules are plain object literals whose methods are copied onto the
 * Api prototype by `registerAllRoutes`, so at runtime `this` is an
 * `ApiRouteHost`. Nothing said so at compile time: TypeScript types `this`
 * inside an object literal as the literal itself, so every `this.db` resolved
 * against a bag of sibling methods and failed. Wrapping the literal supplies
 * the contextual `ThisType` that makes `this` mean what it means at runtime.
 *
 * The identity function is the whole implementation; `T` is inferred from the
 * literal so the module's own shape is preserved exactly and
 * `RegisteredApiRoutes` still derives from it.
 *
 * `ThisType<ApiRouteHost>` is deliberately not an intersection. Two
 * constraints force that:
 *
 *   - `ThisType<ApiRouteHost & RegisteredApiRoutes>` is circular, since
 *     `RegisteredApiRoutes` is itself derived from `typeof` these modules.
 *   - Any intersection at all, even with an empty interface, makes the host's
 *     `protected` members inaccessible.
 *
 * So a route module can reach the host and its own methods, and nothing else.
 * Behaviour shared between route modules belongs in a module both import, not
 * on `this`.
 */
export function routeModule<T>(routes: T & ThisType<ApiRouteHost>): T {
  return routes;
}
