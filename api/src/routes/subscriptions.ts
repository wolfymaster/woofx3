import { EngineEventType } from "@woofx3/api/webhooks";
import { EventType } from "@woofx3/common/cloudevents/Twitch/events";
import { subscribeBus } from "../bus-subject";
import { parseModuleTriggerDeregistered, parseModuleTriggerRegistered } from "../module-event-handlers";
import { getStreamStatus, type StreamStatus } from "../twitch-stream-status";
import { routeModule } from "./context";

/**
 * Subscriptions that stay on `Api`/`ApiRouteHost` rather than living in
 * a self-contained `*-event-handlers.ts` module (see
 * `module-event-handlers.ts`, `workflow-event-handlers.ts`,
 * `scene-event-handlers.ts`, `alert-log-handlers.ts`,
 * `widget-status-handlers.ts`, all initialised directly from
 * `application.ts`): these four need more than
 * `(nats, webhookClient, logger)` —
 *
 *   - `db.module.trigger.{registered,deregistered}.*` also has to
 *     notify in-process trigger subscribers via
 *     `this.notifyTriggerChange`, which reaches into
 *     `ApiRouteHost.triggerSubscribers`.
 *   - `stream.{online,offline}` also read `this.db` to enrich the
 *     event with the live stream status.
 */
export const subscriptionsRoutes = routeModule({
  async initSubscriptions(): Promise<void> {
    if (!this.nats) {
      this.logger.warn("NATS client not available, skipping subscriptions");
      return;
    }

    this.logger.info("Initializing NATS subscriptions for module events");

    await subscribeBus(this.nats, "db.module.trigger.registered.*", async (msg) => {
      try {
        const ce = msg.json() as Record<string, unknown>;
        const { clientId, event } = parseModuleTriggerRegistered(ce);
        await this.notifyTriggerChange(event.moduleKey);
        if (this.webhookClient) {
          await this.webhookClient.send(event, clientId || undefined);
        } else {
          this.logger.warn("No webhook client set, skipping callback for module.trigger.registered");
        }
      } catch (err) {
        this.logger.error("Failed to handle module.trigger.registered NATS event", { err });
      }
    });

    await subscribeBus(this.nats, "db.module.trigger.deregistered.*", async (msg) => {
      try {
        const ce = msg.json() as Record<string, unknown>;
        const { clientId, event } = parseModuleTriggerDeregistered(ce);
        await this.notifyTriggerChange(event.modulePrefix);
        if (this.webhookClient) {
          await this.webhookClient.send(event, clientId || undefined);
        } else {
          this.logger.warn("No webhook client set, skipping callback for module.trigger.deregistered");
        }
      } catch (err) {
        this.logger.error("Failed to handle module.trigger.deregistered NATS event", { err });
      }
    });

    // Twitch stream lifecycle. The connectors host's Twitch adapter publishes
    // `stream.online` / `stream.offline` cloudevents from
    // its EventSub listener; we translate them to the webhook
    // `stream.online` / `stream.offline` events the UI subscribes to.
    await subscribeBus(this.nats, EventType.StreamOnline, async (msg) => {
      try {
        const ce = msg.json() as Record<string, unknown>;
        const data = (ce.data as Record<string, unknown> | undefined) ?? ce;
        const twitchUserId =
          typeof data.broadcasterUserId === "string"
            ? (data.broadcasterUserId as string)
            : typeof data.broadcaster_user_id === "string"
              ? (data.broadcaster_user_id as string)
              : "";
        const startedAt =
          typeof data.startedAt === "string"
            ? (data.startedAt as string)
            : typeof data.started_at === "string"
              ? (data.started_at as string)
              : new Date().toISOString();
        if (!this.webhookClient) {
          return;
        }
        // Best-effort enrichment via the live-state RPC path so the UI
        // can render title / game / viewer count on the same event.
        // Failures degrade silently — the minimal payload is still
        // useful (the UI polls every minute as backup).
        let enrichment: StreamStatus | null = null;
        try {
          enrichment = await getStreamStatus(this.twitchToken, this.logger);
        } catch (err) {
          this.logger.warn("stream.online enrichment failed", {
            error: err instanceof Error ? err.message : String(err),
          });
        }
        await this.webhookClient.send({
          type: EngineEventType.STREAM_ONLINE,
          twitchUserId,
          startedAt: enrichment?.startedAt ?? startedAt,
          streamTitle: enrichment?.streamTitle,
          gameName: enrichment?.gameName,
          viewerCount: enrichment?.viewerCount,
        });
      } catch (err) {
        this.logger.error(`${EventType.StreamOnline}: handler failed`, {
          error: err instanceof Error ? err.message : String(err),
        });
      }
    });

    await subscribeBus(this.nats, EventType.StreamOffline, async (msg) => {
      try {
        const ce = msg.json() as Record<string, unknown>;
        const data = (ce.data as Record<string, unknown> | undefined) ?? ce;
        const twitchUserId =
          typeof data.broadcasterUserId === "string"
            ? (data.broadcasterUserId as string)
            : typeof data.broadcaster_user_id === "string"
              ? (data.broadcaster_user_id as string)
              : "";
        if (!this.webhookClient) {
          return;
        }
        await this.webhookClient.send({
          type: EngineEventType.STREAM_OFFLINE,
          twitchUserId,
        });
      } catch (err) {
        this.logger.error(`${EventType.StreamOffline}: handler failed`, {
          error: err instanceof Error ? err.message : String(err),
        });
      }
    });

    this.logger.info("NATS subscriptions initialized for module events");
  },
});
