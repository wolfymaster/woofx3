import type { EventSubSubscription } from "@twurple/eventsub-base";
import type { EventSubWsListener } from "@twurple/eventsub-ws";
import type { Context } from "../types";
import {
  type DesiredSubscriptions,
  type OptionalSubscription,
  SUBSCRIPTION_TYPES,
  type SubscriptionFailure,
  type SubscriptionType,
} from "./transport/types";
import onChannelAdBreakBegin, { AdBreakAnnouncer } from "./subscriptions/onChannelAdBreakBegin";
import onChannelChatmessage from "./subscriptions/onChannelChatMessage";
import onChannelChatNotification from "./subscriptions/onChannelChatNotification";
import onChannelCheer from "./subscriptions/onChannelCheer";
import onChannelFollow from "./subscriptions/onChannelFollow";
import onChannelHypeTrainBegin from "./subscriptions/onChannelHypeTrainBegin";
import onChannelRaid from "./subscriptions/onChannelRaid";
import onChannelRedemptionAdd from "./subscriptions/onChannelRedemptionAdd";
import onStreamOffline from "./subscriptions/onStreamOffline";
import onStreamOnline from "./subscriptions/onStreamOnline";

/** State an optional subscription keeps across resubscribes. */
interface SubscriptionDeps {
  adBreaks: AdBreakAnnouncer;
}

type SubscriptionFactory = (ctx: Context, listener: EventSubWsListener, deps: SubscriptionDeps) => EventSubSubscription;

/** How each EventSub type is subscribed to on a Twurple listener; exhaustive over the types. */
const SUBSCRIPTION_FACTORIES: Record<SubscriptionType, SubscriptionFactory> = {
  [SUBSCRIPTION_TYPES.ChannelAdBreakBegin]: (ctx, listener, deps) =>
    onChannelAdBreakBegin(ctx, listener, deps.adBreaks),
  [SUBSCRIPTION_TYPES.ChannelChatMessage]: onChannelChatmessage,
  [SUBSCRIPTION_TYPES.ChannelChatNotification]: onChannelChatNotification,
  [SUBSCRIPTION_TYPES.ChannelCheer]: onChannelCheer,
  [SUBSCRIPTION_TYPES.ChannelFollow]: onChannelFollow,
  [SUBSCRIPTION_TYPES.ChannelHypeTrainBegin]: onChannelHypeTrainBegin,
  [SUBSCRIPTION_TYPES.ChannelPointsRedemptionAdd]: onChannelRedemptionAdd,
  [SUBSCRIPTION_TYPES.ChannelRaid]: onChannelRaid,
  [SUBSCRIPTION_TYPES.StreamOffline]: onStreamOffline,
  [SUBSCRIPTION_TYPES.StreamOnline]: onStreamOnline,
};

/**
 * Every subscription the twitch adapter needs, kept as data so the expected
 * count is known before any of them is created: readiness is "Twitch
 * confirmed all of these", which cannot be judged without it. The optional
 * ones need a scope the streamer may not have granted; a refusal only costs
 * the events they carry, so they are left out of readiness. An adapter that
 * reports unready over a missing optional scope would be restarted forever
 * for something only a relink in the UI can fix.
 */
export const TWITCH_DESIRED_SUBSCRIPTIONS: DesiredSubscriptions = [
  { type: SUBSCRIPTION_TYPES.ChannelChatMessage, optional: false },
  { type: SUBSCRIPTION_TYPES.ChannelChatNotification, optional: false },
  { type: SUBSCRIPTION_TYPES.ChannelCheer, optional: false },
  { type: SUBSCRIPTION_TYPES.ChannelFollow, optional: false },
  { type: SUBSCRIPTION_TYPES.ChannelHypeTrainBegin, optional: false },
  { type: SUBSCRIPTION_TYPES.ChannelRaid, optional: false },
  { type: SUBSCRIPTION_TYPES.ChannelPointsRedemptionAdd, optional: false },
  { type: SUBSCRIPTION_TYPES.StreamOnline, optional: false },
  { type: SUBSCRIPTION_TYPES.StreamOffline, optional: false },
  { type: SUBSCRIPTION_TYPES.ChannelAdBreakBegin, optional: true, scope: "channel:read:ads" },
];

function requiredCount(desired: DesiredSubscriptions): number {
  return desired.filter((subscription) => !subscription.optional).length;
}

export default class TwitchEventBus {
  private subscriptions: EventSubSubscription[] = [];
  private readonly established = new Set<string>();
  private readonly failures = new Map<string, string>();
  private readonly optionalById = new Map<string, OptionalSubscription>();
  private readonly optionalWarned = new Set<string>();
  private bindings: { unbind(): void }[] = [];
  private readonly optionalDeps: SubscriptionDeps;

  constructor(
    private readonly ctx: Context,
    private readonly listener: EventSubWsListener,
    private readonly desired: DesiredSubscriptions = TWITCH_DESIRED_SUBSCRIPTIONS
  ) {
    this.optionalDeps = { adBreaks: new AdBreakAnnouncer(ctx) };
  }

  /**
   * True only when Twitch has confirmed every subscription. A listener
   * whose subscriptions were refused (e.g. HTTP 429 "number of websocket
   * transports limit exceeded") stays connected and silent — it receives
   * no events at all — so this is what health must be gated on rather
   * than on the socket being open.
   *
   * Stays live after boot: Twurple retries refused subscriptions, so a
   * bus that starts unhealthy flips to healthy on its own once the
   * retries land, with no restart needed.
   */
  isReady(): boolean {
    return this.failedSubscriptions().length === 0 && this.establishedCount() === requiredCount(this.desired);
  }

  /** Required subscriptions Twitch has refused, for logging and diagnostics. */
  failedSubscriptions(): SubscriptionFailure[] {
    return [...this.failures].filter(([id]) => !this.optionalById.has(id)).map(([id, reason]) => ({ id, reason }));
  }

  /** Count of required subscriptions Twitch has confirmed, out of the expected total. */
  establishedCount(): number {
    return [...this.established].filter((id) => !this.optionalById.has(id)).length;
  }

  /** Total subscriptions this bus expects to establish. */
  static get expectedSubscriptionCount(): number {
    return requiredCount(TWITCH_DESIRED_SUBSCRIPTIONS);
  }

  /**
   * Start the EventSub WebSocket listener and register channel handlers.
   * Subscriptions activate when Twitch sends session_welcome (Twurple calls
   * subscription.start internally). Do not call subscription.start() during boot.
   * Waits up to `timeoutMs` for Twitch to confirm them
   * (TWITCH_DEFAULTS.subscriptionSettleTimeoutMs), and stops waiting when
   * `signal` aborts; the caller then disconnects.
   */
  async start(signal: AbortSignal, timeoutMs: number): Promise<void> {
    this.unbindOutcomes();
    this.established.clear();
    this.failures.clear();
    this.optionalWarned.clear();
    // Bind before creating anything: a confirmation that arrives while
    // no handler is attached is lost, and readiness would never settle.
    const settled = this.trackSubscriptionOutcomes(signal, timeoutMs);
    this.listener.start();
    this.registerSubscriptions();
    await settled;
  }

  /**
   * Recreate every subscription on the running listener, so each is
   * requested again with whatever token the auth provider now holds. Used
   * after the streamer relinks Twitch: a relink is how a scope gets granted,
   * and an optional subscription refused for that scope is only retried by
   * asking again. Readiness drops only for as long as Twitch takes to
   * confirm the new batch. Stops waiting when `signal` aborts.
   */
  async resubscribe(signal: AbortSignal, timeoutMs: number): Promise<void> {
    this.unbindOutcomes();
    this.established.clear();
    this.failures.clear();
    this.optionalWarned.clear();
    const settled = this.trackSubscriptionOutcomes(signal, timeoutMs);
    this.registerSubscriptions();
    await settled;
  }

  private unbindOutcomes(): void {
    for (const binding of this.bindings) {
      binding.unbind();
    }
    this.bindings = [];
  }

  /**
   * Resolves once every subscription has been confirmed or refused, once
   * `timeoutMs` elapses, or once `signal` aborts — whichever comes first.
   * The event handlers stay bound afterwards so later retries keep
   * `isReady()` current.
   */
  private trackSubscriptionOutcomes(signal: AbortSignal, timeoutMs: number): Promise<void> {
    const expected = requiredCount(this.desired);
    return new Promise<void>((resolve) => {
      let finished = false;
      const finish = () => {
        if (finished) {
          return;
        }
        finished = true;
        this.ctx.timers.clearTimeout(timer);
        signal.removeEventListener("abort", finish);
        resolve();
      };
      const timer = this.ctx.timers.setTimeout(finish, timeoutMs);
      if (signal.aborted) {
        finish();
        return;
      }
      signal.addEventListener("abort", finish, { once: true });
      // Optional subscriptions are recorded like any other and filtered out
      // when read: an outcome can arrive before the factory that created the
      // subscription has returned, so its id may not be known as optional yet.
      const settledCount = () => this.establishedCount() + this.failedSubscriptions().length;

      this.bindings.push(
        this.listener.onSubscriptionCreateSuccess((subscription) => {
          this.optionalWarned.delete(subscription.id);
          this.failures.delete(subscription.id);
          this.established.add(subscription.id);
          if (settledCount() >= expected) {
            finish();
          }
        })
      );
      this.bindings.push(
        this.listener.onSubscriptionCreateFailure((subscription, error) => {
          this.established.delete(subscription.id);
          this.failures.set(subscription.id, error.message);
          const optional = this.optionalById.get(subscription.id);
          if (optional) {
            this.warnOptionalRefused(subscription.id, optional, error);
            return;
          }
          if (settledCount() >= expected) {
            finish();
          }
        })
      );
    });
  }

  /**
   * Twurple retries a refused subscription, and a missing scope is refused
   * on every retry, so this warns once per subscription per start rather
   * than once per attempt.
   */
  private warnOptionalRefused(id: string, optional: OptionalSubscription, error: Error): void {
    if (this.optionalWarned.has(id)) {
      return;
    }
    this.optionalWarned.add(id);
    this.ctx.logger.warn(
      `twitch: optional subscription ${optional.type} refused; its events will not be published. If the reason is a missing scope, reconnect Twitch to grant ${optional.scope}.`,
      { subscription: optional.type, scope: optional.scope, reason: error.message }
    );
  }

  disconnect(): void {
    this.unbindOutcomes();
    this.optionalDeps.adBreaks.dispose();
    this.established.clear();
    this.failures.clear();
    this.clearSubscriptions();
    this.listener.stop();
  }

  private registerSubscriptions(): void {
    this.clearSubscriptions();

    for (const desired of this.desired) {
      const subscription = SUBSCRIPTION_FACTORIES[desired.type](this.ctx, this.listener, this.optionalDeps);
      if (desired.optional) {
        this.optionalById.set(subscription.id, desired);
      }
      this.subscriptions.push(subscription);
    }
  }

  private clearSubscriptions(): void {
    for (const sub of this.subscriptions) {
      sub.stop();
    }
    this.subscriptions = [];
    this.optionalById.clear();
  }
}
