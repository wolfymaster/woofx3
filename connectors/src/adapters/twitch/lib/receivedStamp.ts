import type { PlatformStamp } from "@woofx3/common/cloudevents/Twitch";
import type { Context } from "../types";

/**
 * The stamp for an event this engine received straight from Twitch. Twurple
 * hands handlers neither Twitch's `message_id` nor its send time, so the engine
 * assigns both: `occurredat` is the receive time and `platformeventid` a fresh
 * id. The id is not Twitch's, so nothing may treat it as a deduplication key.
 */
export function receivedStamp(ctx: Pick<Context, "clock" | "ids">): PlatformStamp {
  return { occurredAt: new Date(ctx.clock.now()), platformEventId: ctx.ids.next() };
}
