import { AsyncLocalStorage } from "node:async_hooks";
import type { ApiClient } from "@twurple/api";
import { EventSubWsListener } from "@twurple/eventsub-ws";

/**
 * What EventSub's message envelope says about one notification. Twurple hands
 * a handler only the decoded event and drops the envelope, so the listener
 * below carries these two fields alongside the handler call instead.
 */
export interface NotificationMeta {
  /** EventSub `message_id`; for a batched notification, the id of that event within the batch. */
  messageId: string;
  /** EventSub `message_timestamp`: when Twitch sent the message. */
  messageTimestamp: Date;
}

const current = new AsyncLocalStorage<NotificationMeta>();

/** The envelope of the notification whose handler is running, or undefined outside one. */
export function currentNotification(): NotificationMeta | undefined {
  return current.getStore();
}

/** Prefix of the debug line Twurple writes for every raw EventSub packet, before it decodes the packet. */
const RAW_PACKET_PREFIX = "Received data: ";

/** Twurple's LogLevel values; INFO and below are worth surfacing, DEBUG is read for raw packets only. */
const LOG_LEVEL_INFO = 3;
const LOG_LEVEL_DEBUG = 4;

interface RawPacket {
  metadata?: { message_timestamp?: unknown };
}

export interface NotificationListenerLogger {
  warn(message: string, metadata?: Record<string, unknown>): void;
  info(message: string, metadata?: Record<string, unknown>): void;
}

/**
 * An EventSub listener whose notification handlers run inside the notification
 * envelope, readable with `currentNotification()`.
 *
 * Twurple 8.1.x exposes neither `message_id` nor `message_timestamp` to a
 * handler. The socket passes the id to `_handleSingleEventPayload` and keeps
 * the timestamp to itself, but it logs every raw packet at debug level
 * immediately before decoding it, in the same synchronous call. The custom log
 * sink reads the timestamp off that line and the override reads the id, so the
 * two meet without a second parse of the stream. A notification whose
 * timestamp could not be read is dropped with a warning: an event without a
 * time it happened must not be stamped with a guess.
 */
export class NotificationEnvelopeListener extends EventSubWsListener {
  private packetTimestamp: Date | undefined;

  constructor(
    config: { apiClient: ApiClient },
    private readonly sink: NotificationListenerLogger
  ) {
    super({
      ...config,
      logger: {
        minLevel: LOG_LEVEL_DEBUG,
        custom: (level: number, message: string) => {
          if (level === LOG_LEVEL_DEBUG) {
            if (message.startsWith(RAW_PACKET_PREFIX)) {
              this.packetTimestamp = readTimestamp(message.slice(RAW_PACKET_PREFIX.length));
            }
            return;
          }
          if (level <= LOG_LEVEL_INFO) {
            (level === LOG_LEVEL_INFO ? this.sink.info : this.sink.warn).call(this.sink, `twurple: ${message}`);
          }
        },
      },
    });
  }

  /** @internal Called by Twurple's socket once per notification (or per event of a batch). */
  override _handleSingleEventPayload(...args: Parameters<EventSubWsListener["_handleSingleEventPayload"]>): void {
    const [, , messageId] = args;
    const messageTimestamp = this.packetTimestamp;
    if (messageTimestamp === undefined) {
      this.sink.warn("twitch: dropping an EventSub notification whose message timestamp could not be read", {
        messageId,
      });
      return;
    }
    current.run({ messageId, messageTimestamp }, () => super._handleSingleEventPayload(...args));
  }
}

function readTimestamp(raw: string): Date | undefined {
  let packet: RawPacket;
  try {
    packet = JSON.parse(raw) as RawPacket;
  } catch {
    return undefined;
  }
  const stamp = packet.metadata?.message_timestamp;
  if (typeof stamp !== "string") {
    return undefined;
  }
  const at = new Date(stamp);
  return Number.isNaN(at.getTime()) ? undefined : at;
}
