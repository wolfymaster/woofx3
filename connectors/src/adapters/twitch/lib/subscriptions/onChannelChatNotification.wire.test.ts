import { afterEach, beforeEach, expect, test } from "bun:test";
import type { ApiClient, HelixUser } from "@twurple/api";
import { EventSubWsListener } from "@twurple/eventsub-ws";
import EventFactory from "@woofx3/common/cloudevents/EventFactory";
import { EventType } from "@woofx3/common/cloudevents/Twitch/events";
import { countingIds, FakeTime, RecordingLogger, unreadEventMetrics } from "../../../../host/testing";
import type { Context } from "../../types";
import onChannelChatNotification from "./onChannelChatNotification";

/**
 * Drives the handler with the JSON Twitch sends, through Twurple's own socket
 * and event classes, so a payload Twitch documents and our contract refuses
 * fails here. The base is the "Event Payload Example" at
 * https://dev.twitch.tv/docs/eventsub/reference/chat#channel-chat-notification
 */
const DOCUMENTED = {
  subscription: {
    id: "dc1a3cfc-a930-4972-bf9e-0ffc4e7a8996",
    status: "enabled",
    type: "channel.chat.notification",
    version: "1",
    condition: { broadcaster_user_id: "1971641", user_id: "2914196" },
    transport: { method: "websocket", session_id: "AgoQOtgGkFvXRlSkij343CndhIGY2VsbC1h" },
    created_at: "2023-10-06T18:04:38.807682738Z",
    cost: 0,
  },
  event: {
    broadcaster_user_id: "1971641",
    broadcaster_user_login: "streamer",
    broadcaster_user_name: "streamer",
    chatter_user_id: "49912639",
    chatter_user_login: "viewer23",
    chatter_user_name: "viewer23",
    chatter_is_anonymous: false,
    color: "",
    badges: [],
    system_message: "viewer23 subscribed at Tier 1. They've subscribed for 10 months!",
    message_id: "d62235c8-47ff-a4f4-84e8-5a29a65a9c03",
    message: { text: "", fragments: [] },
    notice_type: "resub",
    sub: null,
    resub: {
      cumulative_months: 10,
      duration_months: 0,
      streak_months: null,
      sub_tier: "1000",
      is_prime: false,
      is_gift: false,
      gifter_is_anonymous: null,
      gifter_user_id: null,
      gifter_user_name: null,
      gifter_user_login: null,
      is_free_trial: false,
    },
    sub_gift: null,
    community_sub_gift: null,
    gift_paid_upgrade: null,
    prime_paid_upgrade: null,
    pay_it_forward: null,
    raid: null,
    unraid: null,
    announcement: null,
    bits_badge_tier: null,
    charity_donation: null,
    watch_streak: null,
    modiversary: null,
    gifted_drops_summary: null,
    shared_chat_sub: null,
    shared_chat_resub: null,
    shared_chat_sub_gift: null,
    shared_chat_community_sub_gift: null,
    shared_chat_gift_paid_upgrade: null,
    shared_chat_prime_paid_upgrade: null,
    shared_chat_pay_it_forward: null,
    shared_chat_raid: null,
    shared_chat_announcement: null,
    shared_chat_modiversary: null,
    shared_chat_gifted_drops_summary: null,
    source_broadcaster_user_id: null,
    source_broadcaster_user_login: null,
    source_broadcaster_user_name: null,
    source_message_id: null,
    source_badges: null,
    is_source_only: null,
  },
};

const ANONYMOUS = {
  chatter_user_id: null,
  chatter_user_login: null,
  chatter_user_name: null,
  chatter_is_anonymous: true,
};
const GIFTER = {
  gifter_is_anonymous: false,
  gifter_user_id: "7",
  gifter_user_name: "Gifter",
  gifter_user_login: "gifter",
};
const SUB = { sub_tier: "1000", is_prime: false, duration_months: 1, is_free_trial: false };
const SUB_GIFT = {
  duration_months: 1,
  cumulative_total: 5,
  recipient_user_id: "9",
  recipient_user_name: "Lucky",
  recipient_user_login: "lucky",
  sub_tier: "1000",
  community_gift_id: null,
};
const COMMUNITY_GIFT = { id: "community-1", total: 5, sub_tier: "1000", cumulative_total: 5 };
const PAID_FORWARD = { recipient_user_id: null, recipient_user_name: null, recipient_user_login: null, ...GIFTER };

/** The documented event as another notice type, with that notice's object in place of the resub's. */
function notice(type: string, detail: object, chatter: object = {}) {
  return { ...DOCUMENTED.event, resub: null, ...chatter, notice_type: type, [type]: detail };
}

const viewer = {
  userId: "49912639",
  userName: "viewer23",
  isAnonymous: false,
  tier: "1000",
  isPrime: false,
  isFreeTrial: false,
};
const nobody = { ...viewer, userId: null, userName: null, isAnonymous: true };

let server: ReturnType<typeof startTwitch>;
let listener: EventSubWsListener;
let logger: RecordingLogger;
let published: { type: string; data: unknown }[];

function startTwitch() {
  const connected = Promise.withResolvers<{ send(message: string): void }>();
  const socketServer = Bun.serve({
    port: 0,
    fetch: (request, bun) => (bun.upgrade(request) ? undefined : new Response(null, { status: 400 })),
    websocket: {
      open(socket) {
        socket.send(
          JSON.stringify({
            metadata: { message_type: "session_welcome" },
            payload: { session: { id: "session-1", keepalive_timeout_seconds: 30 } },
          })
        );
        connected.resolve(socket);
      },
      message() {},
    },
  });
  return { socketServer, connected: connected.promise };
}

beforeEach(async () => {
  server = startTwitch();
  published = [];
  logger = new RecordingLogger();
  const subscribed = Promise.withResolvers<void>();
  const helix = {
    eventSub: {
      subscribeToChannelChatNotificationEvents: async () => ({
        id: DOCUMENTED.subscription.id,
        status: "enabled",
        _transport: { method: "websocket" },
      }),
      deleteSubscription: async () => {},
    },
  };
  const apiClient = {
    _authProvider: {},
    asUser: (_user: string, run: (client: typeof helix) => unknown) => run(helix),
  } as unknown as ApiClient;
  listener = new EventSubWsListener({ apiClient, url: `ws://127.0.0.1:${server.socketServer.port}/ws` });
  listener.onSubscriptionCreateSuccess(() => subscribed.resolve());
  const ctx = {
    broadcaster: { id: DOCUMENTED.event.broadcaster_user_id } as HelixUser,
    logger,
    metrics: unreadEventMetrics(),
    clock: new FakeTime(),
    ids: countingIds(),
    messageBus: {
      publish: (type: string, event: Uint8Array) => {
        published.push({ type, data: JSON.parse(new TextDecoder().decode(event)).data });
      },
    },
    events: new EventFactory({ source: "test" }),
  } as unknown as Context;
  onChannelChatNotification(ctx, listener);
  listener.start();
  await subscribed.promise;
});

afterEach(() => {
  listener.stop();
  server.socketServer.stop(true);
});

/** Sends one event as Twitch would and waits until the handler has published `count` events or logged a drop. */
async function deliver(event: object, count: number) {
  const socket = await server.connected;
  socket.send(
    JSON.stringify({
      metadata: {
        message_id: "message-1",
        message_type: "notification",
        message_timestamp: new Date().toISOString(),
        subscription_type: DOCUMENTED.subscription.type,
        subscription_version: DOCUMENTED.subscription.version,
      },
      payload: { subscription: DOCUMENTED.subscription, event },
    })
  );
  for (let turn = 0; turn < 100 && published.length < count; turn += 1) {
    await Bun.sleep(5);
  }
  // Lets an event that should not have been published arrive too.
  await Bun.sleep(5);
}

test.each<{ name: string; event: object; raw: string; received: object | null }>([
  {
    name: "Twitch's documented example, a resub",
    event: DOCUMENTED.event,
    raw: EventType.Resub,
    received: { ...viewer, amount: 1, isGift: false, months: 10 },
  },
  {
    name: "a new sub",
    event: notice("sub", SUB),
    raw: EventType.Subscribe,
    received: { ...viewer, amount: 1, isGift: false, months: 1 },
  },
  {
    name: "a new Prime sub",
    event: notice("sub", { ...SUB, is_prime: true }),
    raw: EventType.Subscribe,
    received: { ...viewer, amount: 1, isGift: false, isPrime: true, months: 1 },
  },
  {
    name: "a free trial",
    event: notice("sub", { ...SUB, is_free_trial: true }),
    raw: EventType.Subscribe,
    received: { ...viewer, amount: 1, isGift: false, isFreeTrial: true, months: 1 },
  },
  {
    name: "a free trial from someone who subscribed before",
    event: notice("resub", { ...DOCUMENTED.event.resub, is_free_trial: true }),
    raw: EventType.Resub,
    received: { ...viewer, amount: 1, isGift: false, isFreeTrial: true, months: 10 },
  },
  {
    name: "a resub shared on a gifted sub",
    event: notice("resub", { ...DOCUMENTED.event.resub, is_gift: true, ...GIFTER }),
    raw: EventType.Resub,
    received: null,
  },
  {
    name: "a single gift",
    event: notice("sub_gift", SUB_GIFT),
    raw: EventType.Subscribe,
    received: { ...viewer, amount: 1, isGift: true, months: null },
  },
  {
    name: "an anonymous single gift",
    event: notice("sub_gift", { ...SUB_GIFT, cumulative_total: null }, ANONYMOUS),
    raw: EventType.Subscribe,
    received: { ...nobody, amount: 1, isGift: true, months: null },
  },
  {
    name: "a community gift",
    event: notice("community_sub_gift", COMMUNITY_GIFT),
    raw: EventType.SubscriptionGift,
    received: { ...viewer, amount: 5, isGift: true, months: null },
  },
  {
    name: "an anonymous community gift",
    event: notice("community_sub_gift", { ...COMMUNITY_GIFT, cumulative_total: null }, ANONYMOUS),
    raw: EventType.SubscriptionGift,
    received: { ...nobody, amount: 5, isGift: true, months: null },
  },
  {
    name: "one recipient of an anonymous community gift",
    event: notice("sub_gift", { ...SUB_GIFT, community_gift_id: COMMUNITY_GIFT.id }, ANONYMOUS),
    raw: EventType.Subscribe,
    received: null,
  },
  {
    name: "a Prime upgrade",
    event: notice("prime_paid_upgrade", { sub_tier: "1000" }),
    raw: EventType.PrimePaidUpgrade,
    received: { ...viewer, amount: 1, isGift: false, months: null },
  },
  {
    name: "a gift upgrade",
    event: notice("gift_paid_upgrade", GIFTER),
    raw: EventType.GiftPaidUpgrade,
    received: { ...viewer, amount: 1, tier: null, isGift: false, months: null },
  },
  {
    name: "a gift paid forward anonymously",
    event: notice("pay_it_forward", PAID_FORWARD, ANONYMOUS),
    raw: EventType.PayItForward,
    received: null,
  },
  {
    name: "an anonymous gift in another channel of a shared chat",
    event: notice("shared_chat_sub_gift", SUB_GIFT, ANONYMOUS),
    raw: EventType.SharedSubscribe,
    received: null,
  },
  {
    name: "an anonymous community gift in another channel of a shared chat",
    event: notice("shared_chat_community_sub_gift", COMMUNITY_GIFT, ANONYMOUS),
    raw: EventType.SharedSubscriptionGift,
    received: null,
  },
])("$name", async ({ event, raw, received }) => {
  await deliver(event, received === null ? 1 : 2);

  expect(published.map((sent) => sent.type)).toEqual(received === null ? [raw] : [raw, EventType.SubscriptionReceived]);
  expect(published[1]?.data ?? null).toEqual(received);
});

test.each([
  ["sub", SUB],
  ["resub", DOCUMENTED.event.resub],
  ["shared_chat_sub", SUB],
  ["shared_chat_resub", DOCUMENTED.event.resub],
])("the detailed event of a %s says whether it is a free trial", async (type, detail) => {
  await deliver(notice(type, { ...detail, is_free_trial: true }), 1);

  expect(published[0]?.data).toMatchObject({ isFreeTrial: true });
});
