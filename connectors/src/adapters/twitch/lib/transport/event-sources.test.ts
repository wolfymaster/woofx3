import { describe, expect, test } from "bun:test";
import { STATIC_ENTRIES, sources } from "@woofx3/contracts/eventrules";
import { TWITCH_PLATFORM } from "../publishEvent";
import { TWITCH_DESIRED_SUBSCRIPTIONS } from "../twitchEventBus";
import { deliveredByProxy, directSubscriptions, EVENT_RULES, type EventSourceRules } from "./event-sources";
import { SUBSCRIPTION_TYPES, TRANSPORT_IDS, type TransportId } from "./types";

/**
 * Twitch subscription types the event rules list that the engine has no
 * handler for. The engine reads each of these subscriptions from
 * channel.chat.notification, which carries the same sub with its chat
 * context; the proxy holds no chat, so it subscribes to them natively.
 */
const PROXY_ONLY_NATIVES = ["channel.subscribe", "channel.subscription.gift", "channel.subscription.message"];

const typesOf = (desired: readonly { type: string }[]) => desired.map((subscription) => subscription.type);

describe("the twitch adapter's subscriptions against the event rules", () => {
  // SUBSCRIPTION_FACTORIES is a Record over these values, so they are exactly the natives with a handler.
  const handled = Object.values(SUBSCRIPTION_TYPES);
  const catalogued = new Set(STATIC_ENTRIES.flatMap((entry) => sources(entry.type, TWITCH_PLATFORM)));

  test("every native with a handler is a twitch source of some event", () => {
    expect(handled.filter((native) => !catalogued.has(native))).toEqual([]);
  });

  test("every twitch source in the rules has a handler or is one the proxy alone holds", () => {
    const unhandled = [...catalogued].filter((native) => !(handled as string[]).includes(native));
    expect(unhandled.sort()).toEqual([...PROXY_ONLY_NATIVES].sort());
  });

  test("the adapter desires exactly the natives it has a handler for", () => {
    expect(typesOf(TWITCH_DESIRED_SUBSCRIPTIONS).sort()).toEqual([...handled].sort());
  });
});

// Rules for two platforms that share event types, so a split that read
// anything but the platform it is given would answer wrongly. On kick,
// channel.subscription.new is mixed: it carries a proxied subscription and an
// announcement the proxy does not deliver, so the proxy never relays it.
const NATIVE_EVENTS: Readonly<Record<string, Readonly<Record<string, readonly string[]>>>> = {
  twitch: { "channel.chat.message": ["chat.message.posted"], "channel.follow": ["follow.received"] },
  kick: {
    "chat.message.sent": ["chat.message.posted"],
    "channel.followed": ["follow.received"],
    "channel.subscription.new": ["subscription.started", "chat.announcement.posted"],
  },
};
const TWO_PLATFORMS: EventSourceRules = {
  eventsFrom: (platform, nativeType) => NATIVE_EVENTS[platform]?.[nativeType] ?? [],
  sources: (eventType, platform) =>
    Object.entries(NATIVE_EVENTS[platform] ?? {})
      .filter(([, events]) => events.includes(eventType))
      .map(([native]) => native),
  proxySubscriptions: () => ["follow.received", "subscription.started"],
  proxyNatives: (platform) => ({ twitch: ["channel.follow"], kick: ["channel.followed"] })[platform] ?? [],
};

describe("directSubscriptions", () => {
  test("on the direct transport, the engine holds every desired subscription", () => {
    expect(
      typesOf(directSubscriptions(TWITCH_DESIRED_SUBSCRIPTIONS, TRANSPORT_IDS.Direct, TWITCH_PLATFORM, EVENT_RULES))
    ).toEqual(typesOf(TWITCH_DESIRED_SUBSCRIPTIONS));
  });

  test("on the proxy transport, the engine holds every native the proxy does not relay", () => {
    const held = typesOf(
      directSubscriptions(TWITCH_DESIRED_SUBSCRIPTIONS, TRANSPORT_IDS.Proxy, TWITCH_PLATFORM, EVENT_RULES)
    );

    expect(held).toEqual([
      SUBSCRIPTION_TYPES.ChannelChatMessage,
      SUBSCRIPTION_TYPES.ChannelChatNotification,
      SUBSCRIPTION_TYPES.ChannelHypeTrainBegin,
      SUBSCRIPTION_TYPES.ChannelAdBreakBegin,
    ]);
    for (const absent of [
      SUBSCRIPTION_TYPES.ChannelFollow,
      SUBSCRIPTION_TYPES.ChannelCheer,
      SUBSCRIPTION_TYPES.ChannelRaid,
      SUBSCRIPTION_TYPES.ChannelPointsRedemptionAdd,
      SUBSCRIPTION_TYPES.StreamOnline,
      SUBSCRIPTION_TYPES.StreamOffline,
    ]) {
      expect(held).not.toContain(absent);
    }
  });

  const KICK_DESIRED = ["chat.message.sent", "channel.followed", "channel.subscription.new"];

  test.each<{ platform: string; transport: TransportId; desired: string[]; held: string[] }>([
    {
      platform: "kick",
      transport: TRANSPORT_IDS.Proxy,
      desired: KICK_DESIRED,
      held: ["chat.message.sent", "channel.subscription.new"],
    },
    { platform: "kick", transport: TRANSPORT_IDS.Direct, desired: KICK_DESIRED, held: KICK_DESIRED },
    {
      platform: "twitch",
      transport: TRANSPORT_IDS.Proxy,
      desired: ["channel.chat.message", "channel.follow"],
      held: ["channel.chat.message"],
    },
  ])("on $platform over $transport, holds $held", ({ platform, transport, desired, held }) => {
    const subscriptions = desired.map((type) => ({ type }));

    expect(typesOf(directSubscriptions(subscriptions, transport, platform, TWO_PLATFORMS))).toEqual(held);
  });

  test("refuses a desired native the rules name no event for", () => {
    // channel.follow is a twitch native, so under kick the rules name no event for it.
    expect(() => directSubscriptions([{ type: "channel.follow" }], TRANSPORT_IDS.Proxy, "kick", TWO_PLATFORMS)).toThrow(
      "kick: the event rules name no event for subscription type channel.follow"
    );
  });
});

describe("deliveredByProxy", () => {
  // What a basic engine's own connection drops (the proxy delivers it) and
  // what it publishes, over the real catalog.
  test.each([
    { eventType: "subscription.started", delivered: true },
    { eventType: "subscription.gifted", delivered: true },
    { eventType: "subscription.renewed", delivered: true },
    { eventType: "follow.received", delivered: true },
    { eventType: "stream.started", delivered: true },
    { eventType: "subscription.received", delivered: false },
    { eventType: "subscription.gift_upgraded", delivered: false },
    { eventType: "subscription.prime_upgraded", delivered: false },
    { eventType: "subscription.gift_forwarded", delivered: false },
    { eventType: "chat.announcement.posted", delivered: false },
    { eventType: "shared.subscription.started", delivered: false },
    { eventType: "shared.chat.announcement.posted", delivered: false },
    { eventType: "charity.donation.received", delivered: false },
    { eventType: "chat.message.posted", delivered: false },
    { eventType: "hype_train.started", delivered: false },
    { eventType: "ad_break.ended", delivered: false },
    { eventType: "weather.changed", delivered: false },
  ])("twitch $eventType: $delivered", ({ eventType, delivered }) => {
    expect(deliveredByProxy(TWITCH_PLATFORM, EVENT_RULES)(eventType)).toBe(delivered);
  });

  test.each([
    { platform: "kick", eventType: "follow.received", delivered: true },
    { platform: "kick", eventType: "subscription.started", delivered: false },
    { platform: "kick", eventType: "chat.message.posted", delivered: false },
    { platform: "twitch", eventType: "follow.received", delivered: true },
    { platform: "twitch", eventType: "subscription.started", delivered: false },
  ])("$platform $eventType over the two-platform rules: $delivered", ({ platform, eventType, delivered }) => {
    expect(deliveredByProxy(platform, TWO_PLATFORMS)(eventType)).toBe(delivered);
  });
});
