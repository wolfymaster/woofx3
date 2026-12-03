/** Stable ids of the ways the adapter can receive Twitch events. */
export const TRANSPORT_IDS = {
  Direct: "direct",
  Proxy: "proxy",
} as const;

export type TransportId = (typeof TRANSPORT_IDS)[keyof typeof TRANSPORT_IDS];

/** The transports an engine can run today; a setting naming any other id is refused at startup. */
export const AVAILABLE_TRANSPORT_IDS = [TRANSPORT_IDS.Direct, TRANSPORT_IDS.Proxy] as const;

/** EventSub subscription types, as Twitch names them. */
export const SUBSCRIPTION_TYPES = {
  ChannelAdBreakBegin: "channel.ad_break.begin",
  ChannelChatMessage: "channel.chat.message",
  ChannelChatNotification: "channel.chat.notification",
  ChannelCheer: "channel.cheer",
  ChannelFollow: "channel.follow",
  ChannelHypeTrainBegin: "channel.hype_train.begin",
  ChannelPointsRedemptionAdd: "channel.channel_points_custom_reward_redemption.add",
  ChannelRaid: "channel.raid",
  StreamOffline: "stream.offline",
  StreamOnline: "stream.online",
} as const;

export type SubscriptionType = (typeof SUBSCRIPTION_TYPES)[keyof typeof SUBSCRIPTION_TYPES];

/**
 * One subscription the adapter wants. An optional one needs a scope the
 * streamer may not have granted: it is attempted, but a refusal only costs its
 * own events and never counts against readiness.
 */
export type OptionalSubscription = { type: SubscriptionType; optional: true; scope: string };

export type DesiredSubscription = { type: SubscriptionType; optional: false } | OptionalSubscription;

export type DesiredSubscriptions = readonly DesiredSubscription[];

/**
 * How the adapter gets EventSub notifications from Twitch (or from something
 * that holds the connection for it). A transport makes `desired` delivered
 * and reports whether Twitch confirmed all of it; what each notification
 * becomes is the adapter's business, not the transport's.
 */
export interface EventTransport {
  /** Starts delivery and waits until every subscription is confirmed or refused, the settle window ends, or `signal` aborts. */
  start(desired: DesiredSubscriptions, signal: AbortSignal): Promise<void>;
  /** Requests every subscription again, with whatever credentials are now held. */
  resubscribe(signal: AbortSignal): Promise<void>;
  /** True only while every required subscription is confirmed. Stays live after start. */
  isReady(): boolean;
  /** Required subscriptions the platform has refused, for diagnostics. */
  failedSubscriptions(): SubscriptionFailure[];
  /** Required subscriptions the platform has confirmed. */
  establishedCount(): number;
  stop(): Promise<void>;
}

export interface SubscriptionFailure {
  id: string;
  reason: string;
}
