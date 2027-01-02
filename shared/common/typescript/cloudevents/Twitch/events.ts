import type * as Stream from "../messages.gen";
/**
 * Event types are platform-agnostic: the same `follow.received` is emitted
 * whether the follow arrived from Twitch or anywhere else. Which platform it
 * came from travels as the CloudEvent's top-level `platform` attribute, so a
 * workflow can subscribe to the event class and narrow by platform only when
 * it actually cares.
 *
 * The value is also the NATS subject (see `encodeEvent`), so the hierarchy
 * reads left to right and a prefix such as `subscription.>` is a usable subscription.
 */
export enum EventType {
  ChatMessage = "chat.message.posted",
  Cheer = "bits.cheered",
  Follow = "follow.received",
  HypeTrainBegin = "hype_train.started",
  Raid = "raid.received",
  Redeem = "reward.redeemed",
  StreamOnline = "stream.started",
  StreamOffline = "stream.ended",
  Subscribe = "subscription.started",
  SubscriptionGift = "subscription.gifted",
  SubscriptionReceived = "subscription.received",
  Resub = "subscription.renewed",
  GiftPaidUpgrade = "subscription.gift_upgraded",
  PrimePaidUpgrade = "subscription.prime_upgraded",
  Unraid = "raid.cancelled",
  PayItForward = "subscription.gift_forwarded",
  Announcement = "chat.announcement.posted",
  CharityDonation = "charity.donation.received",
  BitsBadgeTier = "bits.badge_tier.reached",
  WatchStreak = "watch_streak.shared",
  SharedSubscribe = "shared.subscription.started",
  SharedSubscriptionGift = "shared.subscription.gifted",
  SharedRaid = "shared.raid.received",
  SharedResub = "shared.subscription.renewed",
  SharedGiftPaidUpgrade = "shared.subscription.gift_upgraded",
  SharedPrimePaidUpgrade = "shared.subscription.prime_upgraded",
  SharedPayItForward = "shared.subscription.gift_forwarded",
  SharedAnnouncement = "shared.chat.announcement.posted",
  AdBreakUpcoming = "ad_break.scheduled",
  AdBreakBegin = "ad_break.started",
  AdBreakEnd = "ad_break.ended",
}

/** The payload types are generated from shared/contracts/stream/openapi.yaml; these names point at them. */
export type ChatMessage = Stream.SchemaUserMessage;
export type Cheer = Stream.SchemaChannelCheer;
export type Follow = Stream.SchemaChannelFollow;
export type HypeTrainContribution = Stream.SchemaHypeTrainContribution;
export type HypeTrainBegin = Stream.SchemaChannelHypeTrain;
export type Raid = Stream.SchemaChannelRaid;
export type Redeem = Stream.SchemaChannelPointsRedeem;
export type AdBreakUpcoming = Stream.SchemaChannelAdBreakUpcoming;
export type AdBreakBegin = Stream.SchemaChannelAdBreakBegin;
export type AdBreakEnd = Stream.SchemaChannelAdBreakEnd;
export type StreamOnline = Stream.SchemaStreamOnline;
export type StreamOffline = Stream.SchemaStreamOffline;
export type Subscribe = Stream.SchemaChannelSubscribe;
export type SubscriptionGift = Stream.SchemaChannelSubscriptionGift;
export type SubscriptionReceived = Stream.SchemaChannelSubscriptionReceived;
export type Resub = Stream.SchemaChannelResub;
export type GiftPaidUpgrade = Stream.SchemaChannelGiftPaidUpgrade;
export type PrimePaidUpgrade = Stream.SchemaChannelPrimePaidUpgrade;
export type Unraid = Stream.SchemaChannelUnraid;
export type PayItForward = Stream.SchemaChannelPayItForward;
export type Announcement = Stream.SchemaChannelAnnouncement;
export type CharityDonation = Stream.SchemaChannelCharityDonation;
export type BitsBadgeTier = Stream.SchemaChannelBitsBadgeTier;
export type WatchStreak = Stream.SchemaChannelWatchStreak;
export type SharedSubscribe = Stream.SchemaChannelSharedSubscribe;
export type SharedSubscriptionGift = Stream.SchemaChannelSharedSubscriptionGift;
export type SharedRaid = Stream.SchemaChannelSharedRaid;
export type SharedResub = Stream.SchemaChannelResub;
export type SharedGiftPaidUpgrade = Stream.SchemaChannelGiftPaidUpgrade;
export type SharedPrimePaidUpgrade = Stream.SchemaChannelPrimePaidUpgrade;
export type SharedPayItForward = Stream.SchemaChannelPayItForward;
export type SharedAnnouncement = Stream.SchemaChannelAnnouncement;

/** CloudEvent attributes a chat message's event may carry besides its payload. */
export interface ChatMessageAttributes {
  /** Set on an engine line a workflow said; see BaseEvent.workflowChain. */
  workflowChain?: string;
  /** Set on an engine line a simulation said. */
  simulated?: boolean;
}
