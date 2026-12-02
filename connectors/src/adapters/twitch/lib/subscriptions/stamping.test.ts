import { describe, expect, test } from "bun:test";
import type { HelixUser } from "@twurple/api";
import type { EventSubSubscription } from "@twurple/eventsub-base";
import EventFactory from "@woofx3/common/cloudevents/EventFactory";
import { NotificationEnvelopeListener } from "@woofx3/twitch/notification";
import { FakeTime, unreadEventMetrics } from "../../../../host/testing";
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

const MESSAGE_ID = "eventsub-message-1";
const MESSAGE_TIMESTAMP = "2026-03-04T05:06:07.890Z";

type Register = (ctx: Context, listener: NotificationEnvelopeListener) => EventSubSubscription;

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

const cases: Array<[name: string, register: Register, event: unknown]> = [
  ["chat message", onChannelChatMessage, chatMessage],
  [
    "chat notification",
    onChannelChatNotification,
    { type: "sub", chatterId: "u1", chatterDisplayName: "Pup", tier: "1000" },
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
  ],
];

/**
 * Each subscription method the adapter calls is replaced by one that keeps the
 * handler it is given, so a notification can be delivered through the
 * listener's own dispatch, the way Twurple's socket delivers it.
 */
function listenerWithHandlers(): { listener: NotificationEnvelopeListener; deliver: (event: unknown) => void } {
  const listener = new NotificationEnvelopeListener({ apiClient: {} as never }, { warn() {}, info() {} });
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
  const log = (listener as unknown as { _loggerOptions: { custom: (level: number, message: string) => void } })
    ._loggerOptions.custom;
  return {
    listener,
    deliver: (event) => {
      log(4, `Received data: ${JSON.stringify({ metadata: { message_timestamp: MESSAGE_TIMESTAMP } })}`);
      listener._handleSingleEventPayload({ _handleData: async () => handler?.(event) } as never, {}, MESSAGE_ID);
    },
  };
}

describe("EventSub notifications are stamped from the message envelope", () => {
  test.each(cases)("%s", async (_name, register, event) => {
    const published: Uint8Array[] = [];
    const ctx = {
      broadcaster: { id: "broadcaster-1" } as HelixUser,
      logger: { warn() {}, error() {}, debug() {}, info() {} },
      messageBus: { publish: async (_subject: string, data: Uint8Array) => void published.push(data) },
      events: new EventFactory({ source: "twitch" }),
      metrics: unreadEventMetrics(),
      selfSent: new SelfSentRegistry({ capacity: 1, ttlMs: 1 }, new FakeTime()),
      clock: new FakeTime(),
      timers: new FakeTime(),
    } as unknown as Context;
    const { listener, deliver } = listenerWithHandlers();
    register(ctx, listener);

    deliver(event);
    await new Promise((resolve) => setTimeout(resolve, 0));

    expect(published).toHaveLength(1);
    const wire = JSON.parse(new TextDecoder().decode(published[0]));
    expect(wire.occurredat).toBe(MESSAGE_TIMESTAMP);
    expect(wire.platformeventid).toBe(MESSAGE_ID);
  });
});
