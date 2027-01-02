import type { EventSubChannelChatMessageEvent, EventSubSubscription } from "@twurple/eventsub-base";
import type { EventSubWsListener } from "@twurple/eventsub-ws";
import type { ChatterMembership } from "@woofx3/common/cloudevents/Chat/events";
import type { Context } from "../../types";
import { type EventTuple, publishEvent } from "../publishEvent";
import { receivedStamp } from "../receivedStamp";

/**
 * Map Twitch's badges onto the platform-neutral ChatterMembership shape.
 *
 * This covers only what a badge can answer. Following has no badge at all and
 * the subscriber badge's version encodes tier by a brittle convention, so both
 * are filled in out of band by the enricher - see chatterMembership.ts.
 *
 * Badges are a Twitch wire detail and stop here: nothing downstream knows how
 * this channel reports membership, only that it does. Twitch exposes no
 * queryable roster for moderator/VIP/subscriber status but stamps the badges
 * onto every message, so reading them here is what lets consumers keep the
 * built-in subscriber/vip/moderator/broadcaster groups current.
 *
 * `sourceBadges` is populated instead of `badges` for messages arriving through
 * a shared-chat session; prefer it when present so a shared-chat message is
 * attributed with the chatter's badges in their own channel rather than this
 * one.
 *
 * Broadcaster and moderator are authority over a channel, and a partner
 * channel's broadcaster or moderators are neither here. They are false for a
 * message that originated in another channel, or its sender would pass every
 * check that trusts those roles on this one: the chat built-ins that change
 * the stream, and the built-in moderator and broadcaster groups.
 */
export function readMembership(event: EventSubChannelChatMessageEvent, broadcasterId: string): ChatterMembership {
  const hasBadge = (name: string): boolean => {
    if (event.sourceBadges !== null && event.sourceBadges !== undefined) {
      return event.hasSourceBadge(name) ?? false;
    }
    return event.hasBadge(name);
  };

  const fromThisChannel = (event.sourceBroadcasterId ?? broadcasterId) === broadcasterId;

  return {
    isBroadcaster: fromThisChannel && hasBadge("broadcaster"),
    isModerator: fromThisChannel && hasBadge("moderator"),
    // "founder" is the badge long-term subscribers keep in place of the
    // subscriber badge; both mean an active subscription.
    isSubscriber: hasBadge("subscriber") || hasBadge("founder"),
    isVip: hasBadge("vip"),
  };
}

async function chatMessageEvent(ctx: Context, event: EventSubChannelChatMessageEvent): Promise<EventTuple> {
  const {
    bits,
    chatterId,
    chatterName,
    chatterDisplayName,
    messageId,
    sourceBroadcasterName,
    sourceBroadcasterId,
    messageText,
  } = event;

  // Claimed before any wait, so a line is matched while its record is
  // freshest. A claim never outlives this one message.
  const ownLine = ctx.selfSent.claimEcho({
    messageId,
    text: messageText,
    fromBroadcaster: chatterId === ctx.broadcaster.id,
  });

  // Following and subscription tier are not on the message at all, so
  // they come from Helix. The enricher bounds how long that may take and
  // leaves the fields absent when it does not resolve: a chat message
  // must never wait on a permissions lookup.
  const badged = readMembership(event, ctx.broadcaster.id);
  const membership = ctx.membershipEnricher
    ? await ctx.membershipEnricher.enrich(ctx.broadcaster.id, chatterId, badged)
    : badged;

  return ctx.events.Twitch(receivedStamp(ctx)).chatMessage(
    {
      messageId,
      amount: bits,
      channelId: sourceBroadcasterId,
      channelName: sourceBroadcasterName,
      chatterId,
      chatterName: chatterDisplayName,
      chatterLogin: chatterName,
      isPaid: Boolean(bits),
      message: messageText,
      membership,
      fromEngine: ownLine !== null,
    },
    { workflowChain: ownLine?.workflowChain, simulated: ownLine?.simulated }
  );
}

export default function onChannelChatmessage(ctx: Context, listener: EventSubWsListener): EventSubSubscription {
  return listener.onChannelChatMessage(
    ctx.broadcaster.id,
    ctx.broadcaster.id,
    async (event: EventSubChannelChatMessageEvent) => {
      await publishEvent(ctx, () => chatMessageEvent(ctx, event));
    }
  );
}
