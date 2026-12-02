import type { PlatformStamp } from "@woofx3/common/cloudevents/Twitch";
import { currentNotification } from "@woofx3/twitch/notification";

/**
 * The stamp for the event built by the EventSub handler now running: when
 * Twitch sent the message and its `message_id`. Undefined outside a handler
 * the listener dispatched, where there is no envelope to read.
 */
export function notificationStamp(): PlatformStamp | undefined {
  const notification = currentNotification();
  if (notification === undefined) {
    return undefined;
  }
  return { occurredAt: notification.messageTimestamp, platformEventId: notification.messageId };
}
