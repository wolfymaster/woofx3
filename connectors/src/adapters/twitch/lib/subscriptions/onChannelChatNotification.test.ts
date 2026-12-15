import { beforeEach, describe, expect, mock, test } from "bun:test";
import type { HelixUser } from "@twurple/api";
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

  test("a sub in this channel is published as this channel's subscribe", async () => {
    await handler(notice("sub", null, { tier: "1000" }));
    expect(publishedTopics()).toEqual([EventType.Subscribe]);
  });

  test("a gifted sub says whether it is one of a community gift", async () => {
    const recipient = { tier: "1000", recipientId: "r-1", recipientDisplayName: "R" };
    await handler(notice("sub_gift", null, { ...recipient, communityGiftId: "community-1" }));
    await handler(notice("sub_gift", null, { ...recipient, communityGiftId: null }));
    await handler(notice("sub", null, { tier: "1000" }));

    const published = publish.mock.calls.map(
      (call) => JSON.parse(new TextDecoder().decode(call[1] as Uint8Array)).data
    );
    expect(published.map((data) => [data.isGift, data.isCommunityGift])).toEqual([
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
    notice("sub", null, { tier: "1000" }),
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
      // Gift and prime upgrades and pay-it-forwards reach the engine only as chat notices, so it publishes them.
      published: [
        EventType.GiftPaidUpgrade,
        EventType.PrimePaidUpgrade,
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
        EventType.Resub,
        EventType.SubscriptionGift,
        EventType.GiftPaidUpgrade,
        EventType.PrimePaidUpgrade,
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
