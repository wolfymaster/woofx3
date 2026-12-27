import { describe, expect, test } from "bun:test";
import type { HelixUser } from "@twurple/api";
import { rawDataSymbol } from "@twurple/common";
import type { EventSubSubscription } from "@twurple/eventsub-base";
import type { EventSubWsListener } from "@twurple/eventsub-ws";
import EventFactory from "@woofx3/common/cloudevents/EventFactory";
import { countingIds, FakeTime, unreadEventMetrics } from "../../../../host/testing";
import type { Context } from "../../types";
import { SelfSentRegistry } from "../self-sent";
import onChannelAdBreakBegin, { AdBreakAnnouncer } from "./onChannelAdBreakBegin";
import onChannelChatMessage from "./onChannelChatMessage";
import onChannelChatNotification from "./onChannelChatNotification";
import onChannelCheer from "./onChannelCheer";
import onChannelFollow from "./onChannelFollow";
import onChannelHypeTrainBegin from "./onChannelHypeTrainBegin";
import onChannelRaid from "./onChannelRaid";
import onChannelRedemptionAdd from "./onChannelRedemptionAdd";
import onStreamOffline from "./onStreamOffline";
import onStreamOnline from "./onStreamOnline";

const RECEIVED_AT = "2026-03-04T05:06:07.890Z";

type Register = (ctx: Context, listener: EventSubWsListener) => EventSubSubscription;

const chatMessage = {
  messageId: "chat-message-1",
  chatterId: "u1",
  chatterName: "pup",
  chatterDisplayName: "Pup",
  messageText: "hi",
  bits: 0,
  sourceBroadcasterId: null,
  sourceBroadcasterName: null,
  sourceBadges: null,
  hasBadge: () => false,
};

const redemption = {
  id: "r1",
  userId: "u1",
  userDisplayName: "Pup",
  rewardId: "w1",
  rewardTitle: "Hydrate",
  rewardCost: 100,
  input: "",
};

const cases: Array<[name: string, register: Register, event: unknown, next?: unknown]> = [
  ["chat message", onChannelChatMessage, chatMessage],
  [
    "chat notification",
    onChannelChatNotification,
    { [rawDataSymbol]: {}, type: "sub", chatterId: "u1", chatterDisplayName: "Pup", tier: "1000" },
  ],
  ["cheer", onChannelCheer, { bits: 5, isAnonymous: false, userDisplayName: "Pup", userId: "u1", message: "" }],
  ["follow", onChannelFollow, { userDisplayName: "Pup", userId: "u1" }],
  [
    "hype train begin",
    onChannelHypeTrainBegin,
    {
      id: "h1",
      broadcasterId: "broadcaster-1",
      broadcasterDisplayName: "Wolfy",
      level: 1,
      total: 10,
      progress: 1,
      goal: 100,
      topContributors: [],
      startDate: new Date("2026-03-04T05:00:00.000Z"),
      expiryDate: new Date("2026-03-04T05:10:00.000Z"),
    },
  ],
  ["raid", onChannelRaid, { raidingBroadcasterId: "b2", raidingBroadcasterDisplayName: "Howl", viewers: 3 }],
  ["redemption", onChannelRedemptionAdd, redemption],
  ["stream online", onStreamOnline, { broadcasterId: "broadcaster-1", broadcasterName: "Wolfy" }],
  ["stream offline", onStreamOffline, { broadcasterId: "broadcaster-1", broadcasterName: "Wolfy" }],
  [
    "ad break begin",
    (ctx, listener) => onChannelAdBreakBegin(ctx, listener, new AdBreakAnnouncer(ctx)),
    { durationSeconds: 60, isAutomatic: true, startDate: new Date("2026-03-04T05:06:00.000Z") },
    // A begin with the pending break's start time is a redelivery and is dropped.
    { durationSeconds: 60, isAutomatic: true, startDate: new Date("2026-03-04T05:09:00.000Z") },
  ],
];

/**
 * Each subscription method the adapter calls is replaced by one that keeps the
 * handler it is given, so a test can deliver a notification the way Twurple's
 * socket does: by calling the handler with the decoded event.
 */
function listenerWithHandlers(): { listener: EventSubWsListener; deliver: (event: unknown) => Promise<void> } {
  const listener = {} as EventSubWsListener;
  let handler: ((event: unknown) => unknown) | undefined;
  const register = (_: unknown, ...rest: unknown[]) => {
    handler = rest.find((arg) => typeof arg === "function") as typeof handler;
    return { id: "sub-1" } as unknown as EventSubSubscription;
  };
  for (const method of [
    "onChannelAdBreakBegin",
    "onChannelChatMessage",
    "onChannelChatNotification",
    "onChannelCheer",
    "onChannelFollow",
    "onChannelHypeTrainBeginV2",
    "onChannelRaidTo",
    "onChannelRedemptionAdd",
    "onStreamOffline",
    "onStreamOnline",
  ]) {
    Object.assign(listener, { [method]: register });
  }
  return {
    listener,
    deliver: async (event) => {
      await handler?.(event);
      await new Promise((resolve) => setTimeout(resolve, 0));
    },
  };
}

describe("events received from EventSub are stamped by the engine", () => {
  test.each(cases)("%s", async (_name, register, event, next = event) => {
    const published: Uint8Array[] = [];
    const ctx = {
      broadcaster: { id: "broadcaster-1" } as HelixUser,
      logger: { warn() {}, error() {}, debug() {}, info() {} },
      messageBus: { publish: async (_subject: string, data: Uint8Array) => void published.push(data) },
      events: new EventFactory({ source: "twitch" }),
      metrics: unreadEventMetrics(),
      selfSent: new SelfSentRegistry({ capacity: 1, ttlMs: 1 }, new FakeTime()),
      clock: new FakeTime(Date.parse(RECEIVED_AT)),
      ids: countingIds(),
      timers: new FakeTime(),
    } as unknown as Context;
    const { listener, deliver } = listenerWithHandlers();
    register(ctx, listener);

    await deliver(event);
    await deliver(next);

    const wires = published.map((data) => JSON.parse(new TextDecoder().decode(data)));
    const [first, second] = wires.filter((wire) => wire.platformeventid !== undefined);
    expect(second).toBeDefined();
    expect(first.occurredat).toBe(RECEIVED_AT);
    expect(second.occurredat).toBe(RECEIVED_AT);
    expect(first.platformeventid).toBeString();
    expect(second.platformeventid).not.toBe(first.platformeventid);
  });
});
