import { describeRequestGuardPolicy } from "@woofx3/common/http/request-guard";
import { getMeter, resolveConfig as resolveLoggingConfig, type SharedLogger } from "@woofx3/common/logging";
import type { ApplicationContext, IApplication, Application as RuntimeApplication } from "@woofx3/common/runtime";
import type { Msg } from "@woofx3/nats/src/types";
import type { Api } from "./api";
import type { ApiConfig } from "./config";
import type DbService from "./db-service";
import { registerDependencyMetrics } from "./dependency-metrics";
import type { EngineEventStream } from "./engine-event-stream";
import type { EventCatalog } from "./event-catalog";
import type { EventLogSelectionSource } from "./event-log-selection";
import type { EventShipper } from "./event-shipper";
import type { StreamGaugeSampler } from "./stream-gauge-sampler";
import type { StreamSessionResolver } from "./stream-session-resolver";

export type ApiServices = {
  db: DbService;
};

export type ApiRuntimeContext = {
  runtimeConfig: ApiConfig;
};

type Context = ApplicationContext<ApiRuntimeContext, ApiServices>;

export type ApiApplicationHandle = RuntimeApplication<Context, ApiServices>;

/**
 * api's application shell. `run(ctx)` connects best-effort NATS, wires
 * the outbound webhook/alert/storage-change paths, and starts the HTTP
 * server — it blocks for the process lifetime — the shared runtime's
 * `applicationRunActor` treats a non-resolving promise as "running
 * normally" and only reacts if it rejects (see
 * `@woofx3/common/runtime/runtime.ts`). db connectivity is handled
 * upstream by the runtime via the registered `db` Service; NATS stays
 * outside that health-monitor-gated path and is treated as best-effort
 * so the API keeps serving traffic even when the message bus is down
 * (same "degrade gracefully" philosophy sceneManager uses for its own
 * optional NATS/OBS dependencies).
 */
export default class ApiApplication implements IApplication<ApiRuntimeContext, ApiServices> {
  readonly context: ApiRuntimeContext;
  readonly __finalContextType!: ApiRuntimeContext;
  private server: ReturnType<typeof Bun.serve> | null = null;
  private gaugeSampler: StreamGaugeSampler | null = null;
  private streamSessionResolver: StreamSessionResolver | null = null;
  private engineEventStream: EngineEventStream | null = null;
  private eventCatalog: EventCatalog | null = null;
  private eventLogSelection: EventLogSelectionSource | null = null;
  private api: Api | null = null;
  private eventShipper: EventShipper | null = null;

  constructor(runtimeConfig: ApiConfig) {
    this.context = { runtimeConfig };
  }

  async run(ctx: Context): Promise<void> {
    const [
      { createMessageBus },
      { initAlertLogHandlers },
      { Api },
      { ClientAuth },
      { ClientRevoker, ClientSessions },
      { PairingRegistry, pairedClientCreator },
      { createApiKeyClient },
      { DEFAULT_PAIRING_CONFIG },
      { RequestGuard },
      { EngineEventStream },
      { EventCatalog },
      { EventLogSelectionSource },
      { ApiGateway },
      { createHttpServer },
      { MarketplaceClient },
      { initModuleHandlers },
      { initOverlayTokenHandlers },
      { initSceneHandlers },
      { initCommandHandlers },
      { SessionSummaryEmitter },
      { StorageChangeEmitter },
      { StreamEventBroadcaster },
      { StreamEventForwarder },
      { StreamSessionResolver },
      { StreamGaugeSampler },
      { TwitchHelixGauges },
      { serveTwitchToken },
      { serveDashboardRelayCredential },
      { serveShoutoutQueue },
      { UserEventRecorder },
      { DEFAULT_WEBHOOK_CLIENT_CONFIG, WebhookClient },
      { EventShipper, sleep },
      { DEFAULT_EVENT_SHIPPER_CONFIG },
      { initWidgetStatusHandlers },
      { initWorkflowHandlers },
      { initWorkflowGroupHandlers },
      { WorkflowHealthEmitter },
      { WorkflowRunEmitter },
      { initWorkflowRunHandlers },
      { initDatabaseRecordHandlers },
      { default: BarkloaderClient },
      { BARKLOADER_HEARTBEAT_MAX_AGE_MS, checkReadiness, HEARTBEAT_SUBJECT, HeartbeatTracker },
      { connectMessageBus },
      { describeHealth },
      { ENGINE_CAPABILITIES_SCHEMA, hostingOffersPairing, supportedEngineCapabilities },
      { createLogs },
      { capabilitiesReportedEvent },
    ] = await Promise.all([
      import("@woofx3/nats"),
      import("./alert-log-handlers"),
      import("./api"),
      import("./auth"),
      import("./client-sessions"),
      import("./pairing"),
      import("./api-key-clients"),
      import("./pairing-config"),
      import("@woofx3/common/http/request-guard"),
      import("./engine-event-stream"),
      import("./event-catalog"),
      import("./event-log-selection"),
      import("./gateway"),
      import("./http"),
      import("./marketplace-client"),
      import("./module-event-handlers"),
      import("./overlay-token-handlers"),
      import("./scene-event-handlers"),
      import("./command-event-handlers"),
      import("./session-summary-emitter"),
      import("./storage-change-emitter"),
      import("./stream-event-broadcaster"),
      import("./stream-event-forwarder"),
      import("./stream-session-resolver"),
      import("./stream-gauge-sampler"),
      import("./twitch-helix-gauges"),
      import("./twitch-token-source"),
      import("./relay-dashboard-edge"),
      import("./shoutout-queue"),
      import("./user-event-recorder"),
      import("./webhook-client"),
      import("./event-shipper"),
      import("./config"),
      import("./widget-status-handlers"),
      import("./workflow-event-handlers"),
      import("./workflow-group-event-handlers"),
      import("./workflow-health-emitter"),
      import("./workflow-run-emitter"),
      import("./workflow-run-handlers"),
      import("./database-record-handlers"),
      import("@woofx3/barkloader"),
      import("./readiness"),
      import("./message-bus"),
      import("./health"),
      import("@woofx3/api"),
      import("./engine-logs"),
      import("./capability-report"),
    ]);

    const config = ctx.runtimeConfig;
    const logger = ctx.logger as SharedLogger;
    const db = ctx.services.db.client;

    logger.info("Starting API server", {
      port: config.port || 8080,
      ...describeRequestGuardPolicy(config.requestGuard),
    });

    // NATS is best-effort and non-blocking — kept outside the runtime's
    // health-monitor-gated service connect so the API still serves traffic
    // when the message bus is unavailable. It is waited for rather than tried
    // once: the orchestrator starts every service at once, and without a bus
    // no heartbeat ever arrives, so GET /ready would never see barkloader.
    logger.info("Connecting to NATS", { url: config.nats.url, name: config.nats.name });
    const natsClient = await connectMessageBus({
      connect: async () => {
        const client = await createMessageBus(config.nats, logger);
        await client.connect();
        return client;
      },
      logger,
    });
    if (natsClient) {
      logger.info("Connected to NATS");
    } else {
      logger.warn("Running in offline mode - some features may be unavailable");
    }

    // Runs module functions and waits for their result. It reconnects on its
    // own; until it is up, a webhook handler request answers 503.
    const functions = new BarkloaderClient({
      wsUrl: config.barkloaderWsUrl,
      key: config.barkloaderKey,
      onOpen: () => logger.info("Connected to barkloader"),
      onClose: () => logger.warn("Barkloader connection closed"),
      onError: () => logger.warn("Barkloader connection error"),
      maxRetries: Infinity,
      reconnectTimeout: 5000,
    });
    functions.connect();

    const api = new Api({
      db,
      nats: natsClient,
      functions,
      barkloaderUrl: config.barkloaderUrl,
      barkloaderKey: config.barkloaderKey,
      streamwareUrl: config.streamwareUrl,
      sceneManagerUrl: config.sceneManagerUrl,
      apiUrl: config.apiUrl,
      logger,
      version: config.version,
      hosting: config.hosting,
      marketplace: config.marketplace
        ? new MarketplaceClient({
            baseUrl: config.marketplace.url,
            downloadHosts: config.marketplace.downloadHosts,
            engineVersion: config.version,
            hosting: config.hosting,
          })
        : null,
      twitchPublicClientId: config.twitchPublicClientId,
      twitchClientId: config.twitchClientId,
      companionRequestTimeoutMs: config.companionRequestTimeoutMs,
      platformGatewayTimeoutMs: config.platformGatewayTimeoutMs,
    });
    this.api = api;

    // Barkloader readiness for GET /ready, from the heartbeats every service
    // publishes. Without NATS nothing arrives, and /ready stays not-ready.
    const heartbeats = new HeartbeatTracker();
    if (natsClient) {
      await natsClient.subscribe(HEARTBEAT_SUBJECT, (msg: Msg) => {
        try {
          heartbeats.record(msg.json(), Date.now());
        } catch {
          // A heartbeat that is not JSON is not a heartbeat.
        }
      });
    }

    const engineEventStream = new EngineEventStream(logger);
    this.engineEventStream = engineEventStream;
    api.setEngineEventStream(engineEventStream);
    this.eventShipper = new EventShipper({
      logger,
      config: DEFAULT_EVENT_SHIPPER_CONFIG,
      random: { next: Math.random },
      clock: { now: Date.now },
      meter: getMeter(),
      sleep,
      fetch,
    });
    this.eventShipper.start();
    const eventShipper = this.eventShipper;
    registerDependencyMetrics(
      getMeter(),
      {
        // No client means messaging is not configured: unknown, not down.
        nats: () => (natsClient ? !natsClient.isClosed() : null),
        db: async () => {
          await db.migrationStatus();
          return true;
        },
        barkloader: () =>
          natsClient ? heartbeats.isReady("barkloader", Date.now(), BARKLOADER_HEARTBEAT_MAX_AGE_MS) : null,
        convex_queue: () => eventShipper.deliveryHealthy(),
      },
      logger
    );
    const webhookClient = new WebhookClient(
      db,
      logger,
      engineEventStream,
      DEFAULT_WEBHOOK_CLIENT_CONFIG,
      this.eventShipper
    );
    api.setWebhookClient(webhookClient);
    try {
      await webhookClient.refreshCallbackUrls();
      webhookClient.shipToEventsTargets(capabilitiesReportedEvent(config.version, config.hosting));
    } catch (err) {
      logger.warn("Loading webhook callback URLs failed; they load again at the next registration", {
        error: err instanceof Error ? err.message : String(err),
      });
    }

    // api.initSubscriptions() covers only the module.trigger.* and
    // twitch stream lifecycle subscriptions — the ones that need more
    // than (nats, webhookClient, logger) (see routes/subscriptions.ts's
    // doc comment). Every other event family is a self-contained
    // handler module initialised here directly, same shape as
    // initOverlayTokenHandlers.
    await api.initSubscriptions();

    if (natsClient) {
      const storageChangeEmitter = new StorageChangeEmitter(natsClient, webhookClient, logger);
      await storageChangeEmitter.start();

      // Subscribed before the resolver starts, so no `session.ended` it
      // publishes can be missed.
      const sessionSummaryEmitter = new SessionSummaryEmitter(natsClient, db, webhookClient, logger);
      await sessionSummaryEmitter.start();

      this.streamSessionResolver = new StreamSessionResolver(natsClient, db, logger, webhookClient);
      await this.streamSessionResolver.start();

      // The recorder follows the streamer's selection of the catalog's
      // subjects, the broadcaster each subscriber's. Both listen before the
      // catalog's first read below, so neither misses it.
      this.eventCatalog = new EventCatalog(natsClient, db, logger);
      this.eventLogSelection = new EventLogSelectionSource(this.eventCatalog, db, logger);
      await this.eventLogSelection.start();
      api.setEventLogSelectionSource(this.eventLogSelection);
      const userEventRecorder = new UserEventRecorder(
        natsClient,
        db,
        logger,
        this.eventCatalog,
        this.eventLogSelection
      );
      await userEventRecorder.start();

      // Inside the bus block because segments open and close only through the
      // resolver above; without a bus, "is a segment open" would go stale.
      this.gaugeSampler = new StreamGaugeSampler(db, new TwitchHelixGauges(api.twitchToken), logger);
      this.gaugeSampler.start();

      const streamEventBroadcaster = new StreamEventBroadcaster(natsClient, logger, this.eventCatalog);
      await streamEventBroadcaster.start();
      api.setStreamEventBroadcaster(streamEventBroadcaster);
      await new StreamEventForwarder(
        natsClient,
        webhookClient,
        logger,
        this.eventCatalog,
        this.eventLogSelection
      ).start();
      await this.eventCatalog.start();

      await initOverlayTokenHandlers(natsClient, webhookClient, logger);
      await serveTwitchToken(natsClient, api.twitchToken, logger);
      await serveDashboardRelayCredential(natsClient, () => webhookClient, logger);
      await serveShoutoutQueue(
        natsClient,
        { linkedDashboardClientId: () => api.twitchToken.linkedDashboardClientId(), dashboard: () => webhookClient },
        logger
      );
      await initModuleHandlers(natsClient, webhookClient, logger);
      await initWorkflowHandlers(natsClient, webhookClient, logger);
      await initWorkflowGroupHandlers(natsClient, webhookClient, logger);
      await initSceneHandlers(natsClient, webhookClient, logger);
      await initCommandHandlers(natsClient, webhookClient, logger);
      await initAlertLogHandlers(natsClient, webhookClient, logger);
      await initWidgetStatusHandlers(natsClient, webhookClient, logger);
      // Run history, projected from the db-proxy outbox. Distinct from
      // WorkflowRunEmitter below, which forwards live lifecycle for a caller
      // waiting on one run: this carries persisted rows for the history.
      await initWorkflowRunHandlers(natsClient, webhookClient, logger);
      await initDatabaseRecordHandlers(natsClient, webhookClient, logger);

      const workflowRunEmitter = new WorkflowRunEmitter(natsClient, webhookClient, logger);
      await workflowRunEmitter.start();

      const workflowHealthEmitter = new WorkflowHealthEmitter(natsClient, webhookClient, logger);
      await workflowHealthEmitter.start();
    }

    const auth = new ClientAuth(db, logger, { ttlMs: config.authCacheTtlMs });
    const sessions = new ClientSessions(logger);
    api.setClientRevocation(new ClientRevoker(auth, sessions, engineEventStream, webhookClient, api));
    const pairingOriginList = new RequestGuard(config.requestGuard);
    const pairing = new PairingRegistry({
      config: DEFAULT_PAIRING_CONFIG,
      logger,
      // Browser pairing only where the operator's own browser talks to the
      // engine: a local or self-hosted engine, never a managed one.
      offersBrowserPairing: hostingOffersPairing(config.hosting),
      createPairedClient: pairedClientCreator(db),
      createApiKey: (request) => createApiKeyClient(db, request),
      isListedOrigin: (origin) => pairingOriginList.listsOrigin(origin),
      loopbackPairsUnlisted: config.hosting === "local",
      emit: (event) => {
        webhookClient.send(event).catch((err) => {
          logger.error("Failed to announce a started pairing", {
            pairingId: event.pairingId,
            error: err instanceof Error ? err.message : String(err),
          });
        });
      },
    });
    api.setPairingRegistry(pairing);
    const gateway = new ApiGateway(api, auth, db, logger, config.registration, sessions, pairing);
    gateway.setWebhookClient(webhookClient);
    const logs = createLogs({ directory: resolveLoggingConfig().logDir, logger });
    api.setLogs(logs.store, logs.tokens);

    this.server = createHttpServer({
      port: config.port,
      hostname: config.host,
      readiness: () =>
        checkReadiness({
          version: config.version,
          migrationStatus: () => db.migrationStatus(),
          heartbeats,
          now: Date.now,
        }),
      // timeOrigin and process.uptime() both measure from process start, so
      // startedAt plus uptimeSeconds always lands on the current time.
      health: () =>
        describeHealth(
          {
            name: config.engineName,
            region: config.engineRegion,
            version: config.version,
            startedAt: performance.timeOrigin,
            live: this.streamSessionResolver?.isLive() ?? null,
            capabilities: { schema: ENGINE_CAPABILITIES_SCHEMA, enabled: supportedEngineCapabilities(config.hosting) },
          },
          process.uptime()
        ),
      logger,
      gateway,
      requestGuard: config.requestGuard,
      onProcessingCallback: (body) => api.handleProcessingCallback(body as never),
      barkloaderWebhookSecret: config.barkloaderWebhookAuth === "required" ? config.barkloaderKey : null,
      logs: logs.http,
    });

    logger.info("API server started", {
      host: config.host,
      port: config.port,
      httpEndpoint: `http://localhost:${config.port}/api`,
      wsEndpoint: `ws://localhost:${config.port}/api`,
      healthEndpoint: `http://localhost:${config.port}/health`,
    });

    // Block for the process lifetime — Bun.serve doesn't return a
    // promise that resolves on its own; hold the runtime here until
    // terminate() stops the server.
    await new Promise<void>(() => {});
  }

  async terminate(): Promise<void> {
    // First, while the rest of the engine still runs, so its drain is not cut short.
    await this.eventShipper?.stop();
    this.eventShipper = null;
    this.api?.twitchDeviceLogins.stop();
    this.api = null;
    this.gaugeSampler?.stop();
    this.gaugeSampler = null;
    this.streamSessionResolver?.stop();
    this.streamSessionResolver = null;
    this.eventCatalog?.stop();
    this.eventCatalog = null;
    this.eventLogSelection?.stop();
    this.eventLogSelection = null;
    // Before the server, so subscribers' requests fail with a reason and
    // their stubs are released while their sessions are still open.
    this.engineEventStream?.stop();
    this.engineEventStream = null;
    this.server?.stop();
    this.server = null;
  }
}
