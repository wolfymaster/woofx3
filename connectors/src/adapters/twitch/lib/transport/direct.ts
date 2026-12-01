import type { EventSubWsListener } from "@twurple/eventsub-ws";
import type { Context } from "../../types";
import TwitchEventBus from "../twitchEventBus";
import type { DesiredSubscriptions, EventTransport, SubscriptionFailure } from "./types";

/**
 * Receives EventSub notifications over the engine's own WebSocket to Twitch.
 * This is the only transport that touches Twurple's listener; everything past
 * it sees notifications through the handlers it binds.
 */
export class DirectEventTransport implements EventTransport {
  private bus: TwitchEventBus | undefined;

  constructor(
    private readonly ctx: Context,
    private readonly listener: EventSubWsListener,
    private readonly settleTimeoutMs: number
  ) {}

  async start(desired: DesiredSubscriptions, signal: AbortSignal): Promise<void> {
    if (this.bus !== undefined) {
      throw new Error("twitch: the direct transport is already started");
    }
    this.bus = new TwitchEventBus(this.ctx, this.listener, desired);
    await this.bus.start(signal, this.settleTimeoutMs);
  }

  resubscribe(signal: AbortSignal): Promise<void> {
    return this.started().resubscribe(signal, this.settleTimeoutMs);
  }

  isReady(): boolean {
    return this.bus?.isReady() ?? false;
  }

  failedSubscriptions(): SubscriptionFailure[] {
    return this.bus?.failedSubscriptions() ?? [];
  }

  establishedCount(): number {
    return this.bus?.establishedCount() ?? 0;
  }

  async stop(): Promise<void> {
    this.bus?.disconnect();
    this.bus = undefined;
  }

  private started(): TwitchEventBus {
    if (this.bus === undefined) {
      throw new Error("twitch: the direct transport is not started");
    }
    return this.bus;
  }
}
