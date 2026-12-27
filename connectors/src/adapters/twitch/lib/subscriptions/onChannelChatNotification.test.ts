import { beforeEach, describe, expect, mock, test } from "bun:test";
import type { HelixUser } from "@twurple/api";
import { rawDataSymbol } from "@twurple/common";
import type { EventSubChannelChatNotificationEvent } from "@twurple/eventsub-base";
import type { EventSubWsListener } from "@twurple/eventsub-ws";
import EventFactory from "@woofx3/common/cloudevents/EventFactory";
import { EventType } from "@woofx3/common/cloudevents/Twitch/events";
import { countingIds, FakeTime, RecordingLogger, unreadEventMetrics } from "../../../../host/testing";
import type { Context } from "../../types";
import { TWITCH_PLATFORM } from "../publishEvent";
import { SelfSentRegistry } from "../self-sent";
import { deliveredByProxy, EVENT_RULES } from "../transport/event-sources";
import onChannelChatNotification from "./onChannelChatNotification";

type Handler = (event: EventSubChannelChatNotificationEvent) => Promise<void>;

const BROADCASTER = "broadcaster-1";
const PARTNER = "partner-7";

/** The fields every notice carries, as Twurple exposes them. */
function notice(type: string, sourceBroadcasterId: string | null, fields: Record<string, unknown>) {
  return {
    [rawDataSymbol]: {},
    type,
    broadcasterId: BROADCASTER,
    broadcasterDisplayName: "Streamer",
    chatterId: "chatter-1",
    chatterDisplayName: "Viewer",
    chatterIsAnonymous: false,
    messageId: "message-1",
    messageText: "",
    sourceBroadcasterId,
    sourceBroadcasterDisplayName: sourceBroadcasterId ? "Partner" : null,
    ...fields,
  } as unknown as EventSubChannelChatNotificationEvent;
}

describe("onChannelChatNotification", () => {
  let publish: ReturnType<typeof mock>;
  let handler: Handler;

  beforeEach(() => {
    publish = mock(() => {});
    const ctx = {
      broadcaster: { id: BROADCASTER } as HelixUser,
      logger: { warn: mock(() => {}) } as unknown as Context["logger"],
      metrics: unreadEventMetrics(),
      clock: new FakeTime(),
      ids: countingIds(),
      messageBus: { publish } as unknown as Context["messageBus"],
      events: new EventFactory({ source: "test" }),
    } as unknown as Context;
    const listener = {
      onChannelChatNotification: mock((_broadcaster: string, _user: string, h: Handler) => {
        handler = h;
        return {};
      }),
    };
    onChannelChatNotification(ctx, listener as unknown as EventSubWsListener);
  });

  const publishedTopics = () => publish.mock.calls.map((call) => call[0]);
  const publishedData = (type: EventType) =>
    publish.mock.calls
      .filter((call) => call[0] === type)
      .map((call) => JSON.parse(new TextDecoder().decode(call[1] as Uint8Array)).data);

  const viewer = { userId: "chatter-1", userName: "Viewer", isAnonymous: false, tier: "1000" };
  const recipient = { tier: "1000", recipientId: "r-1", recipientDisplayName: "R" };
  const communityRecipient = notice("sub_gift", null, { ...recipient, communityGiftId: "community-1" });
  const resub = { tier: "1000", isPrime: true, durationMonths: 1, cumulativeMonths: 3, streakMonths: null };
  const noGifter = { isGifterAnonymous: null, gifterId: null, gifterDisplayName: null };
  const gifter = { isGifterAnonymous: false, gifterId: "g-1", gifterDisplayName: "G" };

  test.each<{ name: string; notices: EventSubChannelChatNotificationEvent[]; received: object[] }>([
    {
      name: "a new sub is 1",
      notices: [notice("sub", null, { tier: "1000", isPrime: false })],
      received: [{ ...viewer, amount: 1, isGift: false, isPrime: false, isFreeTrial: false, months: 1 }],
    },
    {
      name: "a new Prime sub says so",
      notices: [notice("sub", null, { tier: "1000", isPrime: true })],
      received: [{ ...viewer, amount: 1, isGift: false, isPrime: true, isFreeTrial: false, months: 1 }],
    },
    {
      name: "a resub is 1",
      notices: [notice("resub", null, { ...resub, ...noGifter, isGift: false })],
      received: [{ ...viewer, amount: 1, isGift: false, isPrime: true, isFreeTrial: false, months: 3 }],
    },
    {
      name: "a gift to one viewer is 1, from the gifter",
      notices: [notice("sub_gift", null, { ...recipient, communityGiftId: null })],
      received: [{ ...viewer, amount: 1, isGift: true, isPrime: false, isFreeTrial: false, months: null }],
    },
    {
      name: "a community gift is one event for the whole gift, not one per recipient",
      notices: [
        notice("community_sub_gift", null, { amount: 3, tier: "1000" }),
        communityRecipient,
        communityRecipient,
        communityRecipient,
      ],
      received: [{ ...viewer, amount: 3, isGift: true, isPrime: false, isFreeTrial: false, months: null }],
    },
    {
      name: "an anonymous community gift says so",
      notices: [notice("community_sub_gift", null, { amount: 5, tier: "1000", chatterIsAnonymous: true })],
      received: [
        { ...viewer, isAnonymous: true, amount: 5, isGift: true, isPrime: false, isFreeTrial: false, months: null },
      ],
    },
    {
      name: "a resub shared on a gifted sub was counted with the gift",
      notices: [notice("resub", null, { ...resub, ...gifter, isGift: true })],
      received: [],
    },
    {
      name: "an upgrade to a paid sub is 1, from the viewer who now pays",
      notices: [notice("prime_paid_upgrade", null, { tier: "1000" }), notice("gift_paid_upgrade", null, gifter)],
      received: [
        { ...viewer, amount: 1, isGift: false, isPrime: false, isFreeTrial: false, months: null },
        { ...viewer, tier: null, amount: 1, isGift: false, isPrime: false, isFreeTrial: false, months: null },
      ],
    },
    {
      name: "a gift paid forward is counted by its own gift notice",
      notices: [notice("pay_it_forward", null, gifter)],
      received: [],
    },
    {
      name: "a sub in a partner's channel during shared chat is not this channel's",
      notices: [notice("shared_chat_sub", PARTNER, { tier: "1000" })],
      received: [],
    },
  ])("subscription.received: $name", async ({ notices, received }) => {
    for (const event of notices) {
      await handler(event);
    }
    expect(publishedData(EventType.SubscriptionReceived)).toEqual(received);
  });

  test("a sub in this channel is published as this channel's subscribe", async () => {
    await handler(notice("sub", null, { tier: "1000", isPrime: false }));
    expect(publishedTopics()).toEqual([EventType.Subscribe, EventType.SubscriptionReceived]);
  });

  test("a gifted sub says whether it is one of a community gift", async () => {
    await handler(communityRecipient);
    await handler(notice("sub_gift", null, { ...recipient, communityGiftId: null }));
    await handler(notice("sub", null, { tier: "1000", isPrime: false }));

    expect(publishedData(EventType.Subscribe).map((data) => [data.isGift, data.isCommunityGift])).toEqual([
      [true, true],
      [true, false],
      [false, false],
    ]);
  });

  test("a partner's subs, gifts and raids during shared chat are published as shared events", async () => {
    await handler(notice("shared_chat_sub", PARTNER, { tier: "1000" }));
    await handler(
      notice("shared_chat_sub_gift", PARTNER, { tier: "1000", recipientId: "r-1", recipientDisplayName: "R" })
    );
    await handler(notice("shared_chat_community_sub_gift", PARTNER, { tier: "1000", amount: 5 }));
    await handler(
      notice("shared_chat_raid", PARTNER, { raiderId: "raider-1", raiderDisplayName: "Raider", viewerCount: 20 })
    );

    expect(publishedTopics()).toEqual([
      EventType.SharedSubscribe,
      EventType.SharedSubscribe,
      EventType.SharedSubscriptionGift,
      EventType.SharedRaid,
    ]);
    const payload = JSON.parse(new TextDecoder().decode(publish.mock.calls[3][1] as Uint8Array));
    expect(payload.data).toMatchObject({
      sourceBroadcasterId: PARTNER,
      fromBroadcasterUserId: "raider-1",
      viewers: 20,
    });
  });

  test("a raid notice in this channel publishes nothing, since raid.received already announces it", async () => {
    await handler(notice("raid", null, { raiderId: "raider-1", raiderDisplayName: "Raider", viewerCount: 20 }));
    expect(publishedTopics()).toEqual([]);
  });
});

describe("onChannelChatNotification beside the proxy", () => {
  const NOTICES = [
    notice("sub", null, { tier: "1000", isPrime: false }),
    notice("resub", null, {
      tier: "1000",
      isPrime: false,
      durationMonths: 1,
      cumulativeMonths: 3,
      streakMonths: 2,
      isGift: false,
      isGifterAnonymous: false,
      gifterId: null,
      gifterDisplayName: null,
    }),
    notice("community_sub_gift", null, { amount: 5, tier: "1000" }),
    notice("gift_paid_upgrade", null, { isGifterAnonymous: false, gifterId: "g-1", gifterDisplayName: "G" }),
    notice("prime_paid_upgrade", null, { tier: "1000" }),
    notice("pay_it_forward", null, { isGifterAnonymous: false, gifterId: "g-1", gifterDisplayName: "G" }),
    notice("charity_donation", null, {
      charityName: "Cats",
      amount: { localizedValue: 5, currency: "USD" },
    }),
    notice("announcement", null, { announcementColor: "PRIMARY" }),
    notice("shared_chat_sub", PARTNER, { tier: "1000" }),
    notice("bits_badge_tier", null, { newTier: 1000 }),
  ];

  async function publishedFor(deliveredElsewhere: Context["deliveredElsewhere"]) {
    const published: string[] = [];
    const logger = new RecordingLogger();
    const ctx: Context = {
      broadcaster: { id: BROADCASTER } as HelixUser,
      logger,
      metrics: unreadEventMetrics(),
      clock: new FakeTime(),
      ids: countingIds(),
      timers: new FakeTime(),
      selfSent: new SelfSentRegistry({ capacity: 1, ttlMs: 1 }, new FakeTime()),
      messageBus: {
        publish: async (subject) => {
          published.push(subject);
        },
      },
      events: new EventFactory({ source: "test" }),
      deliveredElsewhere,
    };
    let handler: Handler | undefined;
    const listener = {
      onChannelChatNotification: mock((_broadcaster: string, _user: string, h: Handler) => {
        handler = h;
        return {};
      }),
    };
    // stylegate:ignore ANY-TST-004 reason="The same one-method listener double is cast the same way in the suite above; EventSubWsListener has no fake to share."
    onChannelChatNotification(ctx, listener as unknown as EventSubWsListener);
    for (const event of NOTICES) {
      await handler?.(event);
    }
    return {
      topics: published,
      dropped: logger.at("debug").map((entry) => entry.metadata?.subject),
    };
  }

  test.each<{
    transport: string;
    deliveredElsewhere: Context["deliveredElsewhere"];
    published: string[];
    dropped: string[];
  }>([
    {
      transport: "proxy",
      deliveredElsewhere: deliveredByProxy(TWITCH_PLATFORM, EVENT_RULES),
      // Upgrades, pay-it-forwards and subscription.received come only from chat notices, so the engine publishes them.
      published: [
        EventType.SubscriptionReceived,
        EventType.SubscriptionReceived,
        EventType.SubscriptionReceived,
        EventType.GiftPaidUpgrade,
        EventType.SubscriptionReceived,
        EventType.PrimePaidUpgrade,
        EventType.SubscriptionReceived,
        EventType.PayItForward,
        EventType.CharityDonation,
        EventType.Announcement,
        EventType.SharedSubscribe,
        EventType.BitsBadgeTier,
      ],
      dropped: [EventType.Subscribe, EventType.Resub, EventType.SubscriptionGift],
    },
    {
      transport: "direct",
      deliveredElsewhere: undefined,
      published: [
        EventType.Subscribe,
        EventType.SubscriptionReceived,
        EventType.Resub,
        EventType.SubscriptionReceived,
        EventType.SubscriptionGift,
        EventType.SubscriptionReceived,
        EventType.GiftPaidUpgrade,
        EventType.SubscriptionReceived,
        EventType.PrimePaidUpgrade,
        EventType.SubscriptionReceived,
        EventType.PayItForward,
        EventType.CharityDonation,
        EventType.Announcement,
        EventType.SharedSubscribe,
        EventType.BitsBadgeTier,
      ],
      dropped: [],
    },
  ])("on the $transport transport, publishes only what no other connection delivers", async (row) => {
    const { topics, dropped } = await publishedFor(row.deliveredElsewhere);

    expect(topics).toEqual(row.published);
    expect(dropped).toEqual(row.dropped);
  });
});
