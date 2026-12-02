import { describe, expect, test } from "bun:test";
import { currentNotification, NotificationEnvelopeListener, type NotificationMeta } from "./notification";

// These tests drive raw EventSub packets through Twurple's real socket from a local server, so a Twurple upgrade that
// renames the raw-packet debug line or the private dispatch method fails here instead of silently
// dropping every notification in production.

const SUBSCRIPTION_ID = "sub-1";
const SOCKET_USER_ID = "42";
const KEEPALIVE_TIMEOUT_SECONDS = 30;
const WAIT_TIMEOUT_MS = 2000;

interface ListenerInternals {
  _initialUrl: string;
  _getSubscriptionsForUser(userId: string): unknown[];
  _getCorrectSubscriptionByTwitchId(id: string): unknown;
  _createSocketForUser(userId: string): void;
}

/**
 * Runs Twurple's real socket against a local WebSocket server that plays Twitch: it sends a welcome
 * and then the given notification packets, and resolves with what each handler observed.
 */
async function deliver(packets: unknown[], expectedHandlerCalls: number) {
  const warnings: string[] = [];
  const seen: Array<NotificationMeta | undefined> = [];
  let done: () => void = () => undefined;
  const handled = new Promise<void>((resolve) => {
    done = resolve;
  });

  const server = Bun.serve({
    port: 0,
    fetch(request, srv) {
      return srv.upgrade(request) ? undefined : new Response("upgrade required", { status: 426 });
    },
    websocket: {
      open(ws) {
        ws.send(
          JSON.stringify({
            metadata: { message_type: "session_welcome" },
            payload: { session: { id: "session-1", keepalive_timeout_seconds: KEEPALIVE_TIMEOUT_SECONDS } },
          })
        );
        for (const packet of packets) {
          ws.send(JSON.stringify(packet));
        }
      },
      message() {},
    },
  });

  const listener = new NotificationEnvelopeListener(
    { apiClient: {} as never },
    {
      warn: (message) => warnings.push(message),
      info: () => undefined,
    }
  );
  const internals = listener as unknown as ListenerInternals;
  const subscription = {
    id: SUBSCRIPTION_ID,
    start: () => undefined,
    _droppedByTwitch: () => undefined,
    _handleData: async () => {
      seen.push(currentNotification());
      if (seen.length >= expectedHandlerCalls) {
        done();
      }
    },
  };
  internals._initialUrl = `ws://127.0.0.1:${server.port}`;
  internals._getSubscriptionsForUser = () => [subscription];
  internals._getCorrectSubscriptionByTwitchId = (id) => (id === SUBSCRIPTION_ID ? subscription : undefined);

  try {
    internals._createSocketForUser(SOCKET_USER_ID);
    await Promise.race([
      handled,
      new Promise((_, reject) =>
        setTimeout(
          () => reject(new Error("no notification reached a handler: the Twurple upgrade broke stamping")),
          WAIT_TIMEOUT_MS
        )
      ),
    ]);
  } finally {
    listener.stop();
    server.stop(true);
  }
  return { seen, warnings };
}

function metadata(messageId: string, timestamp: Date) {
  return {
    message_id: messageId,
    message_type: "notification",
    message_timestamp: timestamp.toISOString(),
    subscription_type: "channel.follow",
    subscription_version: "2",
  };
}

describe("NotificationEnvelopeListener against the pinned Twurple", () => {
  test("a single notification carries its message id and timestamp", async () => {
    const at = new Date();
    const { seen, warnings } = await deliver(
      [
        {
          metadata: metadata("msg-single", at),
          payload: { subscription: { id: SUBSCRIPTION_ID }, event: { user_id: "7" } },
        },
      ],
      1
    );
    expect(warnings).toEqual([]);
    expect(seen).toHaveLength(1);
    expect(seen[0]?.messageId).toBe("msg-single");
    expect(seen[0]?.messageTimestamp.toISOString()).toBe(at.toISOString());
  });

  test("each event of a batched notification carries its own id and the message timestamp", async () => {
    const at = new Date();
    const { seen, warnings } = await deliver(
      [
        {
          metadata: metadata("msg-batch", at),
          payload: {
            subscription: { id: SUBSCRIPTION_ID },
            events: [
              { id: "event-a", data: { user_id: "1" } },
              { id: "event-b", data: { user_id: "2" } },
            ],
          },
        },
      ],
      2
    );
    expect(warnings).toEqual([]);
    expect(seen.map((meta) => meta?.messageId)).toEqual(["event-a", "event-b"]);
    expect(seen.every((meta) => meta?.messageTimestamp.toISOString() === at.toISOString())).toBe(true);
  });
});
