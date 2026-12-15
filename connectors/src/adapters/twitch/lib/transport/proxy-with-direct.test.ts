import { describe, expect, mock, test } from "bun:test";
import { TWITCH_PLATFORM } from "../publishEvent";
import { directSubscriptions, EVENT_RULES } from "./event-sources";
import { ProxyWithDirectTransport } from "./proxy-with-direct";
import { type DesiredSubscriptions, type EventTransport, SUBSCRIPTION_TYPES, TRANSPORT_IDS } from "./types";

const DESIRED: DesiredSubscriptions = [
  { type: SUBSCRIPTION_TYPES.ChannelChatMessage, optional: false },
  { type: SUBSCRIPTION_TYPES.ChannelChatNotification, optional: false },
  { type: SUBSCRIPTION_TYPES.ChannelCheer, optional: false },
  { type: SUBSCRIPTION_TYPES.ChannelHypeTrainBegin, optional: false },
  { type: SUBSCRIPTION_TYPES.StreamOnline, optional: false },
  { type: SUBSCRIPTION_TYPES.ChannelAdBreakBegin, optional: true, scope: "channel:read:ads" },
];

function fakeTransport(state: { ready: boolean; established: number; failures?: string[] }) {
  return {
    start: mock(async (_desired: DesiredSubscriptions, _signal: AbortSignal) => {}),
    resubscribe: mock(async () => {}),
    isReady: () => state.ready,
    failedSubscriptions: () => (state.failures ?? []).map((id) => ({ id, reason: "refused" })),
    establishedCount: () => state.established,
    stop: mock(async () => {}),
  } satisfies EventTransport;
}

const typesOf = (desired: DesiredSubscriptions) => desired.map((subscription) => subscription.type);

const proxySplit = (desired: DesiredSubscriptions) =>
  directSubscriptions(desired, TRANSPORT_IDS.Proxy, TWITCH_PLATFORM, EVENT_RULES);

describe("ProxyWithDirectTransport", () => {
  test("gives chat, hype train and ad breaks to the direct transport and every other subscription to the proxy", async () => {
    const proxy = fakeTransport({ ready: true, established: 2 });
    const direct = fakeTransport({ ready: true, established: 3 });

    await new ProxyWithDirectTransport(proxy, direct, proxySplit).start(DESIRED, new AbortController().signal);

    expect(typesOf(direct.start.mock.calls[0][0])).toEqual([
      SUBSCRIPTION_TYPES.ChannelChatMessage,
      SUBSCRIPTION_TYPES.ChannelChatNotification,
      SUBSCRIPTION_TYPES.ChannelHypeTrainBegin,
      SUBSCRIPTION_TYPES.ChannelAdBreakBegin,
    ]);
    expect(typesOf(proxy.start.mock.calls[0][0])).toEqual([
      SUBSCRIPTION_TYPES.ChannelCheer,
      SUBSCRIPTION_TYPES.StreamOnline,
    ]);
  });

  test.each([
    { proxyReady: true, directReady: true, ready: true },
    { proxyReady: true, directReady: false, ready: false },
    { proxyReady: false, directReady: true, ready: false },
  ])("is ready only when both are: proxy $proxyReady, direct $directReady", ({ proxyReady, directReady, ready }) => {
    const transport = new ProxyWithDirectTransport(
      fakeTransport({ ready: proxyReady, established: 0 }),
      fakeTransport({ ready: directReady, established: 0 }),
      proxySplit
    );

    expect(transport.isReady()).toBe(ready);
  });

  test("adds up what both established and lists what either refused", () => {
    const transport = new ProxyWithDirectTransport(
      fakeTransport({ ready: true, established: 5 }),
      fakeTransport({ ready: false, established: 1, failures: ["direct-sub"] }),
      proxySplit
    );

    expect(transport.establishedCount()).toBe(6);
    expect(transport.failedSubscriptions()).toEqual([{ id: "direct-sub", reason: "refused" }]);
  });

  test("resubscribes both, so a relink asks Twitch again for what the engine holds", async () => {
    const proxy = fakeTransport({ ready: true, established: 0 });
    const direct = fakeTransport({ ready: true, established: 0 });

    await new ProxyWithDirectTransport(proxy, direct, proxySplit).resubscribe(new AbortController().signal);

    expect(proxy.resubscribe).toHaveBeenCalledTimes(1);
    expect(direct.resubscribe).toHaveBeenCalledTimes(1);
  });

  test("stops the direct connection even when the proxy refuses to stop, and reports the refusal", async () => {
    const proxy = fakeTransport({ ready: true, established: 0 });
    proxy.stop.mockImplementation(async () => {
      throw new Error("socket stuck");
    });
    const direct = fakeTransport({ ready: true, established: 0 });

    await expect(new ProxyWithDirectTransport(proxy, direct, proxySplit).stop()).rejects.toThrow("socket stuck");
    expect(direct.stop).toHaveBeenCalledTimes(1);
  });
});
