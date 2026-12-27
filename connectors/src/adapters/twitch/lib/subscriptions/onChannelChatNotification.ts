import { getRawData } from "@twurple/common";
import type {
  EventSubChannelChatNotificationEvent,
  EventSubChannelChatRaidNotificationEvent,
  EventSubSubscription,
} from "@twurple/eventsub-base";
import type { EventSubWsListener } from "@twurple/eventsub-ws";
import type { SubscriptionReceived } from "@woofx3/common/cloudevents/Twitch";
import type { Context } from "../../types";
import { type EventTuple, publishEvent } from "../publishEvent";
import { receivedStamp } from "../receivedStamp";

function baseFields(event: EventSubChannelChatNotificationEvent) {
  return {
    broadcasterId: event.broadcasterId,
    broadcasterName: event.broadcasterDisplayName,
    chatterId: event.chatterId,
    chatterName: event.chatterDisplayName,
    chatterIsAnonymous: event.chatterIsAnonymous,
    messageId: event.messageId,
    messageText: event.messageText,
    sourceBroadcasterId: event.sourceBroadcasterId,
    sourceBroadcasterName: event.sourceBroadcasterDisplayName,
  };
}

/** Whether a sub or resub notice starts a free trial. Read from Twitch's own payload: Twurple has no getter for it. */
function isFreeTrial(event: EventSubChannelChatNotificationEvent): boolean {
  const notice = (getRawData(event) as unknown as Record<string, { is_free_trial?: boolean } | undefined>)[event.type];
  return notice?.is_free_trial === true;
}

export default function onChannelChatNotification(ctx: Context, listener: EventSubWsListener): EventSubSubscription {
  return listener.onChannelChatNotification(
    ctx.broadcaster.id,
    ctx.broadcaster.id,
    async (event: EventSubChannelChatNotificationEvent) => {
      // The channel.raid subscription (onChannelRaid) publishes every raid on this
      // channel; publishing its chat notice too would announce each raid twice.
      if (event.type === "raid") {
        return;
      }
      await publishEvent(ctx, () => notificationEvent(ctx, event));
      const received = subscriptionReceived(event);
      if (received !== null) {
        await publishEvent(ctx, () => ctx.events.Twitch(receivedStamp(ctx)).subscriptionReceived(received));
      }
    }
  );
}

/**
 * The one `subscription.received` a notice stands for, or null when it brings
 * no subscription that another notice does not already count: each recipient
 * of a community gift, a resub message shared on a gifted sub, and a gift paid
 * forward all follow a gift notice of their own. An upgrade is the viewer
 * choosing to pay, so it counts; Twitch does not say for how many months, nor
 * at which tier when the upgraded sub was a gift.
 */
function subscriptionReceived(event: EventSubChannelChatNotificationEvent): SubscriptionReceived | null {
  const user = {
    userId: event.chatterId,
    userName: event.chatterDisplayName,
    isAnonymous: event.chatterIsAnonymous,
  };
  switch (event.type) {
    case "sub": {
      return {
        ...user,
        amount: 1,
        tier: event.tier,
        isGift: false,
        isPrime: event.isPrime,
        isFreeTrial: isFreeTrial(event),
        months: 1,
      };
    }
    case "resub": {
      return event.isGift
        ? null
        : {
            ...user,
            amount: 1,
            tier: event.tier,
            isGift: false,
            isPrime: event.isPrime,
            isFreeTrial: isFreeTrial(event),
            months: event.cumulativeMonths,
          };
    }
    case "sub_gift": {
      return event.communityGiftId === null
        ? { ...user, amount: 1, tier: event.tier, isGift: true, isPrime: false, isFreeTrial: false, months: null }
        : null;
    }
    case "community_sub_gift": {
      return {
        ...user,
        amount: event.amount,
        tier: event.tier,
        isGift: true,
        isPrime: false,
        isFreeTrial: false,
        months: null,
      };
    }
    case "prime_paid_upgrade": {
      return { ...user, amount: 1, tier: event.tier, isGift: false, isPrime: false, isFreeTrial: false, months: null };
    }
    case "gift_paid_upgrade": {
      return { ...user, amount: 1, tier: null, isGift: false, isPrime: false, isFreeTrial: false, months: null };
    }
    default: {
      return null;
    }
  }
}

/** The bus event for one chat notification other than a raid in this channel. */
function notificationEvent(
  ctx: Context,
  event: Exclude<EventSubChannelChatNotificationEvent, EventSubChannelChatRaidNotificationEvent>
): EventTuple {
  const base = baseFields(event);
  const twitch = ctx.events.Twitch(receivedStamp(ctx));

  switch (event.type) {
    case "sub": {
      return twitch.subscribe({
        isGift: false,
        isCommunityGift: false,
        tier: event.tier,
        isFreeTrial: isFreeTrial(event),
        userId: event.chatterId,
        userName: event.chatterDisplayName,
      });
    }
    case "resub": {
      return twitch.resub({
        ...base,
        tier: event.tier,
        isPrime: event.isPrime,
        isFreeTrial: isFreeTrial(event),
        durationMonths: event.durationMonths,
        cumulativeMonths: event.cumulativeMonths,
        streakMonths: event.streakMonths,
        isGift: event.isGift,
        gifterIsAnonymous: event.isGifterAnonymous,
        gifterId: event.gifterId,
        gifterName: event.gifterDisplayName,
      });
    }
    case "sub_gift": {
      return twitch.subscribe({
        isGift: true,
        isCommunityGift: event.communityGiftId !== null,
        tier: event.tier,
        isFreeTrial: false,
        userId: event.recipientId,
        userName: event.recipientDisplayName,
      });
    }
    case "community_sub_gift": {
      return twitch.subscriptionGift({
        amount: event.amount,
        gifterId: event.chatterId,
        gifterName: event.chatterDisplayName,
        isAnonymous: event.chatterIsAnonymous,
        tier: event.tier,
      });
    }
    case "gift_paid_upgrade": {
      return twitch.giftPaidUpgrade({
        ...base,
        isGifterAnonymous: event.isGifterAnonymous,
        gifterId: event.gifterId,
        gifterName: event.gifterDisplayName,
      });
    }
    case "prime_paid_upgrade": {
      return twitch.primePaidUpgrade({
        ...base,
        tier: event.tier,
      });
    }
    case "unraid": {
      return twitch.unraid({ ...base });
    }
    case "pay_it_forward": {
      return twitch.payItForward({
        ...base,
        isGifterAnonymous: event.isGifterAnonymous,
        gifterId: event.gifterId,
        gifterName: event.gifterDisplayName,
      });
    }
    case "announcement": {
      return twitch.announcement({
        ...base,
        color: event.announcementColor,
      });
    }
    case "charity_donation": {
      return twitch.charityDonation({
        ...base,
        charityName: event.charityName,
        amount: event.amount.localizedValue,
        currency: event.amount.currency,
      });
    }
    case "bits_badge_tier": {
      return twitch.bitsBadgeTier({
        ...base,
        newTier: event.newTier,
      });
    }
    case "watch_streak": {
      return twitch.watchStreak({
        ...base,
        streakCount: event.streakCount,
        channelPointsAwarded: event.channelPointsAwarded,
      });
    }
    case "shared_chat_sub": {
      return twitch.sharedSubscribe({
        ...base,
        isGift: false,
        isCommunityGift: false,
        tier: event.tier,
        isFreeTrial: isFreeTrial(event),
        userId: event.chatterId,
        userName: event.chatterDisplayName,
      });
    }
    case "shared_chat_resub": {
      return twitch.sharedResub({
        ...base,
        tier: event.tier,
        isPrime: event.isPrime,
        isFreeTrial: isFreeTrial(event),
        durationMonths: event.durationMonths,
        cumulativeMonths: event.cumulativeMonths,
        streakMonths: event.streakMonths,
        isGift: event.isGift,
        gifterIsAnonymous: event.isGifterAnonymous,
        gifterId: event.gifterId,
        gifterName: event.gifterDisplayName,
      });
    }
    case "shared_chat_sub_gift": {
      return twitch.sharedSubscribe({
        ...base,
        isGift: true,
        isCommunityGift: event.communityGiftId !== null,
        tier: event.tier,
        isFreeTrial: false,
        userId: event.recipientId,
        userName: event.recipientDisplayName,
      });
    }
    case "shared_chat_community_sub_gift": {
      return twitch.sharedSubscriptionGift({
        ...base,
        amount: event.amount,
        gifterId: event.chatterId,
        gifterName: event.chatterDisplayName,
        isAnonymous: event.chatterIsAnonymous,
        tier: event.tier,
      });
    }
    case "shared_chat_gift_paid_upgrade": {
      return twitch.sharedGiftPaidUpgrade({
        ...base,
        isGifterAnonymous: event.isGifterAnonymous,
        gifterId: event.gifterId,
        gifterName: event.gifterDisplayName,
      });
    }
    case "shared_chat_prime_paid_upgrade": {
      return twitch.sharedPrimePaidUpgrade({
        ...base,
        tier: event.tier,
      });
    }
    case "shared_chat_raid": {
      return twitch.sharedRaid({
        ...base,
        fromBroadcasterUserId: event.raiderId,
        fromBroadcasterUserName: event.raiderDisplayName,
        viewers: event.viewerCount,
      });
    }
    case "shared_chat_pay_it_forward": {
      return twitch.sharedPayItForward({
        ...base,
        isGifterAnonymous: event.isGifterAnonymous,
        gifterId: event.gifterId,
        gifterName: event.gifterDisplayName,
      });
    }
    case "shared_chat_announcement": {
      return twitch.sharedAnnouncement({
        ...base,
        color: event.color,
      });
    }
    default: {
      // Exhaustiveness check: if Twurple adds a new notice_type, this
      // assignment fails to compile until a case above handles it.
      const unexpected: never = event;
      throw new Error(`unknown chat notification type ${JSON.stringify((unexpected as { type: unknown }).type)}`);
    }
  }
}
