import { PLATFORM_GATEWAY_SUBJECTS } from "@woofx3/api/platform-gateway";
import {
  SHOUTOUT_ENQUEUE_SUBJECT,
  TWITCHAPI_SERVED_BUDGET_MS,
  TWITCHAPI_SUBJECT,
} from "@woofx3/common/cloudevents/Twitch/commands";
import { EventType as TwitchEventType } from "@woofx3/common/cloudevents/Twitch/events";
import { INTEGRATION_TOKEN_UPDATED_SUBJECT } from "@woofx3/common/integrations/integration-settings";
import type { Meter } from "@woofx3/common/logging";
import { TWITCH_TOKEN_SUBJECT } from "@woofx3/twitch/dashboard-auth-provider";
import type { TwitchConfig } from "../../config/twitch";
import type {
  Adapter,
  AdapterContext,
  AdapterManifest,
  AdapterModule,
  ServedRequestContext,
  Unavailable,
} from "../../host/adapter";
import type { RandomSource, Timers } from "../../host/deps";
import type { LinkState } from "../../host/link-readers";
import TwitchApplication, { type TwitchAppContext, type TwitchReplyDeps, twitchApiErrorReply } from "./application";
import { type TwitchEgressSession, twitchEgress } from "./egress";
import { gatewayApiRefusal, readGatewayApiRequest, toGatewayApiReply } from "./gateway-api";
import { EventMetrics } from "./lib/eventMetrics";
import { PlatformConnectionMetrics } from "./lib/platformMetrics";
import { SelfSentRegistry } from "./lib/self-sent";
import { SendQueue } from "./lib/send-queue";

/** Every subject the adapter publishes: one per Twitch event type. */
export const TWITCH_EVENT_SUBJECTS: readonly string[] = Object.values(TwitchEventType);

/** Why the host is answering for a stopped adapter, in words a streamer can act on. */
const UNAVAILABLE_MESSAGES: Record<Unavailable["reason"], string> = {
  stopped: "Twitch is turned off or not running in this engine",
  starting: "Twitch is turned off or not running in this engine: it is still connecting, try again shortly",
  parked:
    "Twitch is turned off or not running in this engine: it failed repeatedly and waits until Twitch is relinked or re-enabled",
};

const NOT_LINKED_MESSAGE = "Twitch is not linked yet: the streamer has to connect Twitch first";

/**
 * The `twitchapi` reply while the adapter cannot answer. Coded for every
 * command, since the host answers before reading the request: `not_linked`
 * when no account is linked, else `integration_unavailable`. A link not read
 * yet counts as linked, because nothing says the streamer has to link.
 */
export function twitchApiUnavailableReply(unavailable: Unavailable, deps: TwitchReplyDeps): Uint8Array {
  if (unavailable.link !== null && !unavailable.link.connected) {
    return twitchApiErrorReply(NOT_LINKED_MESSAGE, "not_linked", deps);
  }
  return twitchApiErrorReply(UNAVAILABLE_MESSAGES[unavailable.reason], "integration_unavailable", deps);
}

export interface TwitchAdapterDeps extends TwitchReplyDeps {
  config: TwitchConfig;
  timers: Timers;
  random: RandomSource;
  meter: Meter;
}

/**
 * Twitch as a host adapter: runs while Twitch is linked and enabled, turns
 * EventSub into bus events, answers `twitchapi` through the host, and
 * performs the platform gateway's chat actions. Each start builds a fresh
 * TwitchApplication, so nothing from an earlier run leaks into the next one.
 * The send queue and the record of the engine's own chat lines live as long
 * as the adapter, so writes stay in order, and a line said before a restart
 * is still known when it echoes after it.
 */
export class TwitchAdapter implements Adapter {
  readonly manifest: AdapterManifest;
  private run: { app: TwitchApplication; ctx: TwitchAppContext } | undefined;
  private readonly selfSent: SelfSentRegistry;
  /** Built once: a run builds its own application, and a second set of instruments would repeat the series. */
  private readonly metrics: EventMetrics;
  private readonly platformMetrics: PlatformConnectionMetrics;

  constructor(private readonly deps: TwitchAdapterDeps) {
    this.metrics = new EventMetrics(deps.meter, deps.clock);
    this.platformMetrics = new PlatformConnectionMetrics(
      deps.meter,
      "twitch",
      () => this.run?.app.eventSubStatus().ready ?? false
    );
    this.selfSent = new SelfSentRegistry(deps.config.selfSent, deps.clock);
    const queue = new SendQueue(deps.config.sendQueueCap);
    this.manifest = {
      id: "twitch",
      publishes: TWITCH_EVENT_SUBJECTS,
      subscribes: [INTEGRATION_TOKEN_UPDATED_SUBJECT],
      requests: [TWITCH_TOKEN_SUBJECT, SHOUTOUT_ENQUEUE_SUBJECT],
      serves: [
        {
          subject: TWITCHAPI_SUBJECT,
          budgetMs: TWITCHAPI_SERVED_BUDGET_MS,
          handle: (request, ctx) => this.handle(request, ctx),
          unavailableReply: (unavailable) => twitchApiUnavailableReply(unavailable, deps),
        },
        {
          subject: PLATFORM_GATEWAY_SUBJECTS.apiExecute,
          budgetMs: TWITCHAPI_SERVED_BUDGET_MS,
          handle: (request, ctx) => this.handleGatewayApi(request, ctx),
          unavailableReply: (unavailable) =>
            toGatewayApiReply(twitchApiUnavailableReply(unavailable, deps), undefined, deps),
        },
      ],
      egress: twitchEgress({ session: () => this.egressSession(), queue, clock: deps.clock }),
    };
  }

  desired(link: LinkState): boolean {
    return link.connected && link.enabled;
  }

  /**
   * Rejects when no Twitch token is stored after all, so the host marks the
   * adapter degraded and retries: the link said connected, and the next
   * settings read settles which one is right.
   */
  async start(ctx: AdapterContext, signal: AbortSignal): Promise<void> {
    if (this.run !== undefined) {
      throw new Error("the twitch adapter is already running; the host never starts it twice");
    }
    const app = new TwitchApplication({
      clock: this.deps.clock,
      ids: this.deps.ids,
      timers: this.deps.timers,
      random: this.deps.random,
      selfSent: this.selfSent,
      metrics: this.metrics,
      platformMetrics: this.platformMetrics,
    });
    const appCtx: TwitchAppContext = {
      logger: ctx.logger,
      bus: ctx.bus,
      db: ctx.dbProxy,
      config: this.deps.config,
      reportFault: (reason) => ctx.reportFault(reason),
      liveStatus: ctx.liveStatus,
    };
    this.run = { app, ctx: appCtx };
    const outcome = await app.start(appCtx, signal);
    if (outcome === "not_linked") {
      throw new Error("Twitch is not linked: no Twitch token is stored");
    }
  }

  async stop(): Promise<void> {
    const run = this.run;
    this.run = undefined;
    await run?.app.stop(run.ctx);
  }

  detail(): Record<string, unknown> {
    const run = this.run;
    return {
      broadcasterId: run?.ctx.broadcaster?.id ?? null,
      eventSub: run?.app.eventSubStatus() ?? null,
      ownLinesAwaitingEcho: this.selfSent.size,
    };
  }

  /**
   * The running connection's Helix access for egress. The gateway only hands
   * a request over while the adapter is connected; a write waiting in the
   * queue can still find it stopped, or reconnecting after a relink.
   */
  private egressSession(): TwitchEgressSession {
    const run = this.run;
    if (run === undefined) {
      return { kind: "unavailable", reason: "stopped" };
    }
    const twitchApi = run.ctx.twitchApi;
    const broadcaster = run.ctx.broadcaster;
    if (twitchApi === undefined || broadcaster === undefined) {
      return { kind: "unavailable", reason: "starting" };
    }
    return { kind: "ready", broadcasterId: broadcaster.id, helix: (args, call) => twitchApi.helix(args, call) };
  }

  private async handle(request: Uint8Array, ctx: ServedRequestContext): Promise<Uint8Array> {
    const run = this.run;
    if (run === undefined) {
      throw new Error("twitchapi reached the twitch adapter while it is not running");
    }
    return run.app.handleTwitchApiRequest(run.ctx, request, ctx.deadline);
  }

  /** The same handler as `twitchapi`, behind the platform gateway's request and reply shapes. */
  private async handleGatewayApi(request: Uint8Array, ctx: ServedRequestContext): Promise<Uint8Array> {
    const read = readGatewayApiRequest(request);
    if (read.kind === "refused") {
      return gatewayApiRefusal(read.reply, this.deps);
    }
    return toGatewayApiReply(await this.handle(read.legacyBody, ctx), read.command, this.deps);
  }
}

/** The registry entry's module: one adapter for the life of the process, no host state. */
export function twitchAdapterModule(deps: TwitchAdapterDeps): AdapterModule {
  return { create: () => new TwitchAdapter(deps) };
}
