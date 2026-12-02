import type { EventSubChannelFollowEvent, EventSubSubscription } from "@twurple/eventsub-base";
import type { EventSubWsListener } from "@twurple/eventsub-ws";
import type { Context } from "../../types";
import { publishEvent } from "../publishEvent";
import { notificationStamp } from "../platformStamp";

export default function onChannelFollow(ctx: Context, listener: EventSubWsListener): EventSubSubscription {
  return listener.onChannelFollow(ctx.broadcaster.id, ctx.broadcaster.id, async (event: EventSubChannelFollowEvent) => {
    await publishEvent(
      ctx,
      () =>
        ctx.events.Twitch(notificationStamp()).follow({
          userId: event.userId,
          userName: event.userDisplayName,
        }),
      event.followDate
    );
  });
}
