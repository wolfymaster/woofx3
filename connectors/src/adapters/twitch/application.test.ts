import { describe, expect, mock, test } from "bun:test";
import type { HelixUser } from "@twurple/api";
import { rawDataSymbol } from "@twurple/common";
import type { EventSubSubscription } from "@twurple/eventsub-base";
import { TWITCH_DEFAULTS, type TwitchConfig } from "../../config/twitch";
import { systemTimers } from "../../host/deps";
import {
  countingIds,
  FakeTime,
  halfRandom,
  RecordingLogger,
  unreadEventMetrics,
  unreadPlatformMetrics,
} from "../../host/testing";
import type { TwitchApiAnswer, TwitchAppContext } from "./application";
import { HELIX_DEADLINE_MS } from "./lib/helix";
import { SelfSentRegistry } from "./lib/self-sent";

let stubCounter = 0;

function subscriptionStub(): EventSubSubscription {
  stubCounter += 1;
  return {
    id: `sub-${stubCounter}`,
    start: mock(() => {}),
    stop: mock(() => {}),
  } as unknown as EventSubSubscription;
}

/**
 * Mirrors Twitch confirming each subscription as it is created, so
 * `TwitchEventBus.start()` settles immediately instead of waiting out its
 * full timeout. `TwitchEventBus` binds the outcome handlers before it
 * registers anything, so emitting synchronously here is safe.
 */
function createMockListener() {
  const successHandlers: ((sub: EventSubSubscription) => void)[] = [];
  const confirmed = () => {
    const sub = subscriptionStub();
    for (const handler of successHandlers) {
      handler(sub);
    }
    return sub;
  };
  return {
    start: mock(() => {}),
    stop: mock(() => {}),
    onSubscriptionCreateSuccess: mock((h: (sub: EventSubSubscription) => void) => {
      successHandlers.push(h);
      return { unbind: mock(() => {}) };
    }),
    onSubscriptionCreateFailure: mock(() => ({ unbind: mock(() => {}) })),
    onChannelAdBreakBegin: mock(() => confirmed()),
    onChannelChatMessage: mock(() => confirmed()),
    onChannelChatNotification: mock(() => confirmed()),
    onChannelCheer: mock(() => confirmed()),
    onChannelFollow: mock(() => confirmed()),
    onChannelHypeTrainBeginV2: mock(() => confirmed()),
    onChannelRaidTo: mock(() => confirmed()),
    onChannelRedemptionAdd: mock(() => confirmed()),
    onStreamOnline: mock(() => confirmed()),
    onStreamOffline: mock(() => confirmed()),
  };
}

let helixClient: unknown = {};
let lastTwitchClientConfig: unknown;
let lastClient: MockTwitchClient | undefined;
let lastListener: ReturnType<typeof createMockListener> | undefined;

class MockTwitchClient {
  constructor(config: unknown) {
    lastTwitchClientConfig = config;
    lastClient = this;
  }

  init = mock(async () => {});
  close = mock(async () => {});
  ApiClient = mock(() => helixClient);
  EventBusListener = mock(() => {
    lastListener = createMockListener();
    return lastListener;
  });
  broadcaster = mock(async () => ({ id: "broadcaster-1", displayName: "Stream" }) as HelixUser);
}

mock.module("@woofx3/twitch", () => ({
  default: MockTwitchClient,
  requestTokenOverNats: () => async () => {
    throw new Error("no dashboard in this test");
  },
  TWITCH_NOT_LINKED: "TwitchNotLinked",
}));

const { default: TwitchApplication } = await import("./application");

/** A start signal that never aborts, for the tests that are not about aborting. */
const running = new AbortController().signal;

const CONFIG: TwitchConfig = {
  channel: "mychan",
  app: { clientId: "cid", clientSecret: "sec", redirectUri: "http://localhost/oauth" },
  membership: {
    ttlMs: TWITCH_DEFAULTS.membershipTtlMs,
    deadlineMs: TWITCH_DEFAULTS.membershipDeadlineMs,
    loadTimeoutMs: TWITCH_DEFAULTS.membershipLoadTimeoutMs,
    failureTtlMs: TWITCH_DEFAULTS.membershipFailureTtlMs,
    maxEntries: TWITCH_DEFAULTS.membershipMaxEntries,
  },
  transport: TWITCH_DEFAULTS.transport,
  proxy: undefined,
  sendQueueCap: TWITCH_DEFAULTS.sendQueueCap,
  selfSent: { capacity: TWITCH_DEFAULTS.selfSentCapacity, ttlMs: TWITCH_DEFAULTS.selfSentTtlMs },
};

function selfSentLines(): SelfSentRegistry {
  return new SelfSentRegistry(
    { capacity: TWITCH_DEFAULTS.selfSentCapacity, ttlMs: TWITCH_DEFAULTS.selfSentTtlMs },
    new FakeTime()
  );
}

function context(overrides: Partial<TwitchAppContext> = {}): TwitchAppContext {
  return {
    logger: new RecordingLogger(),
    bus: {
      subscribe: mock(async () => {}),
      publish: mock(async () => {}),
      request: mock(async () => ({ subject: "", data: new Uint8Array() })),
    },
    db: { baseURL: "http://db-proxy" },
    config: CONFIG,
    liveStatus: { reset: () => {}, seed: async () => {}, changed: () => {} },
    ...overrides,
  } as unknown as TwitchAppContext;
}

async function ask(
  app: InstanceType<typeof TwitchApplication>,
  ctx: TwitchAppContext,
  request: { command: string; args?: Record<string, unknown> },
  deadline = Number.MAX_SAFE_INTEGER
): Promise<TwitchApiAnswer> {
  return app.executeApi(ctx, request, deadline);
}

describe("TwitchApplication", () => {
  test("start wires TwitchClient with the channel and DB-backed settings, starts EventSub and listens for relinks", async () => {
    const ctx = context();
    const app = new TwitchApplication({
      clock: new FakeTime(),
      ids: countingIds(),
      timers: systemTimers,
      random: halfRandom,
      metrics: unreadEventMetrics(),
      platformMetrics: unreadPlatformMetrics(),
      selfSent: selfSentLines(),
    });

    expect(await app.start(ctx, running)).toBe("connected");

    expect(lastTwitchClientConfig).toEqual(expect.objectContaining({ channel: "mychan" }));
    expect(typeof (lastTwitchClientConfig as { getSetting: unknown }).getSetting).toBe("function");
    expect(ctx.bus.subscribe).toHaveBeenCalledWith("setting.integration.token.updated", expect.any(Function));
    expect(ctx.broadcaster?.id).toBe("broadcaster-1");
    expect(ctx.twitchApi).toBeDefined();
    expect(app.eventSubStatus().ready).toBe(true);
  });

  test("selected by config, the proxy transport takes events from the proxy instead of Twitch and publishes them as stamped", async () => {
    const acks: string[] = [];
    const sockets = new Set<{ send(data: string): void }>();
    const server = Bun.serve({
      port: 0,
      fetch: (request, srv) =>
        request.headers.get("Authorization") === "Bearer eng1.s3cret" && srv.upgrade(request, { data: undefined })
          ? undefined
          : new Response("refused", { status: 401 }),
      websocket: {
        open: (ws) => {
          sockets.add(ws);
        },
        message: (_ws, message) => {
          acks.push(...(JSON.parse(String(message)) as { ids: string[] }).ids);
        },
        close: (ws) => {
          sockets.delete(ws);
        },
      },
    });
    const ctx = context({
      config: {
        ...CONFIG,
        transport: "proxy",
        proxy: {
          url: `ws://localhost:${server.port}/v1/engine/connect`,
          token: "eng1.s3cret",
          connectTimeoutMs: TWITCH_DEFAULTS.proxyConnectTimeoutMs,
          reconnectBackoff: TWITCH_DEFAULTS.proxyReconnectBackoff,
          publishedIdsCapacity: TWITCH_DEFAULTS.proxyPublishedIdsCapacity,
          heartbeatIntervalMs: TWITCH_DEFAULTS.proxyHeartbeatIntervalMs,
          publishTimeoutMs: TWITCH_DEFAULTS.proxyPublishTimeoutMs,
        },
      },
    });
    const app = new TwitchApplication({
      clock: new FakeTime(),
      ids: countingIds(),
      timers: systemTimers,
      random: halfRandom,
      metrics: unreadEventMetrics(),
      platformMetrics: unreadPlatformMetrics(),
      selfSent: selfSentLines(),
    });
    try {
      expect(await app.start(ctx, running)).toBe("connected");
      expect(app.eventSubStatus().ready).toBe(true);
      // The proxy never delivers chat, hype train or ad breaks, so the engine holds its own EventSub connection for them.
      expect(lastListener?.start).toHaveBeenCalledTimes(1);
      expect(lastListener?.onChannelChatMessage).toHaveBeenCalledTimes(1);
      expect(lastListener?.onChannelChatNotification).toHaveBeenCalledTimes(1);
      expect(lastListener?.onChannelHypeTrainBeginV2).toHaveBeenCalledTimes(1);
      expect(lastListener?.onChannelAdBreakBegin).toHaveBeenCalledTimes(1);
      expect(lastListener?.onChannelFollow).not.toHaveBeenCalled();
      expect(lastListener?.onStreamOnline).not.toHaveBeenCalled();

      // The proxy relays channel.subscribe, so the engine's own chat notice copy of subscription.started is dropped.
      const onNotice = (lastListener?.onChannelChatNotification.mock.calls[0] as unknown[] | undefined)?.[2] as
        | ((event: Record<string, unknown>) => Promise<void>)
        | undefined;
      const noticeFields = {
        [rawDataSymbol]: {},
        broadcasterId: "broadcaster-1",
        broadcasterDisplayName: "Stream",
        chatterId: "chatter-1",
        chatterDisplayName: "Viewer",
        chatterIsAnonymous: false,
        messageId: "message-1",
        messageText: "",
        sourceBroadcasterId: null,
        sourceBroadcasterDisplayName: null,
      };
      await onNotice?.({ ...noticeFields, type: "sub", tier: "1000", isPrime: false });
      await onNotice?.({ ...noticeFields, type: "announcement", announcementColor: "PRIMARY" });
      await onNotice?.({
        ...noticeFields,
        type: "gift_paid_upgrade",
        isGifterAnonymous: false,
        gifterId: "g-1",
        gifterDisplayName: "G",
      });
      expect(ctx.bus.publish).toHaveBeenCalledWith("chat.announcement.posted", expect.any(Uint8Array));
      // A gift upgrade reaches the engine only as a chat notice, so the proxy never has it.
      expect(ctx.bus.publish).toHaveBeenCalledWith("subscription.gift_upgraded", expect.any(Uint8Array));
      expect(ctx.bus.publish).not.toHaveBeenCalledWith("subscription.started", expect.any(Uint8Array));
      expect(ctx.bus.publish).toHaveBeenCalledWith("subscription.received", expect.any(Uint8Array));

      const envelope = {
        id: "msg-1",
        type: "follow.received",
        source: "platform-proxy",
        time: "2026-12-03T10:00:00.000Z",
        occurredat: "2026-12-03T09:00:00.000Z",
        data: {},
      };
      for (const socket of sockets) {
        socket.send(JSON.stringify({ t: "event", id: "msg-1", attempt: 1, envelope }));
      }
      for (let waited = 0; acks.length === 0 && waited < 2_000; waited += 10) {
        await new Promise((resolve) => setTimeout(resolve, 10));
      }

      expect(acks).toEqual(["msg-1"]);
      expect(ctx.bus.publish).toHaveBeenCalledWith("follow.received", expect.any(Uint8Array));
    } finally {
      await app.stop(ctx);
      server.stop(true);
    }
  });

  test("stop closes the TwitchClient, stops EventSub and clears the context", async () => {
    const ctx = context();
    const app = new TwitchApplication({
      clock: new FakeTime(),
      ids: countingIds(),
      timers: systemTimers,
      random: halfRandom,
      metrics: unreadEventMetrics(),
      platformMetrics: unreadPlatformMetrics(),
      selfSent: selfSentLines(),
    });
    await app.start(ctx, running);
    const listener = lastListener;

    await app.stop(ctx);

    expect(lastClient?.close).toHaveBeenCalledTimes(1);
    expect(listener?.stop).toHaveBeenCalled();
    expect(ctx.twitchApi).toBeUndefined();
    expect(ctx.broadcaster).toBeUndefined();
    expect(app.eventSubStatus()).toEqual({ established: 0, expected: expect.any(Number), ready: false });
  });

  test("reports the stream's state and its start through the host's live status", async () => {
    const startDate = new Date("2026-10-31T12:00:00.000Z");
    helixClient = { streams: { getStreamByUserId: async () => ({ startDate }) } };
    try {
      const reads: Promise<unknown>[] = [];
      const reset = mock(() => {});
      const ctx = context({
        liveStatus: {
          reset,
          changed: () => {},
          seed: async (read, signal) => {
            reads.push(read(signal));
          },
        },
      });
      const app = new TwitchApplication({
        clock: new FakeTime(),
        ids: countingIds(),
        timers: systemTimers,
        random: halfRandom,
        metrics: unreadEventMetrics(),
        platformMetrics: unreadPlatformMetrics(),
        selfSent: selfSentLines(),
      });

      await app.start(ctx, running);

      expect(reset).toHaveBeenCalledTimes(1);
      expect(await reads[0]).toEqual({ live: true, startedAt: "2026-10-31T12:00:00.000Z" });
      await app.stop(ctx);
    } finally {
      helixClient = {};
    }
  });

  test("stop before anything connected is safe", async () => {
    const app = new TwitchApplication({
      clock: new FakeTime(),
      ids: countingIds(),
      timers: systemTimers,
      random: halfRandom,
      metrics: unreadEventMetrics(),
      platformMetrics: unreadPlatformMetrics(),
      selfSent: selfSentLines(),
    });

    await app.stop(context());

    expect(app.eventSubStatus().ready).toBe(false);
  });
});

describe("TwitchApplication api.execute commands", () => {
  const time = new FakeTime(Date.parse("2026-10-22T12:00:00.000Z"));
  const app = new TwitchApplication({
    clock: time,
    ids: countingIds(),
    timers: systemTimers,
    random: halfRandom,
    metrics: unreadEventMetrics(),
    platformMetrics: unreadPlatformMetrics(),
    selfSent: selfSentLines(),
  });

  test("answers a command with its result", async () => {
    const getStreamInfo = mock(async () => ({ title: "hello" }));
    const answer = await ask(app, context({ twitchApi: { getStreamInfo } as never }), {
      command: "getStreamInfo",
      args: { a: "b" },
    });

    // Fields a command does not take are dropped, not refused.
    expect(getStreamInfo).toHaveBeenCalledWith({});
    expect(answer).toEqual({ ok: true, command: "getStreamInfo", value: { title: "hello" } });
  });

  const refusals: Array<[name: string, command: string, error: string]> = [
    ["an unknown command", "not_a_real_command", "Unknown command: not_a_real_command"],
    ["a private helper", "resolveUser", "Unknown command: resolveUser"],
  ];
  for (const [name, command, error] of refusals) {
    test(`refuses ${name} with an uncoded error`, async () => {
      const answer = await ask(app, context({ twitchApi: {} as never }), { command });
      expect(answer).toEqual({ ok: false, error });
    });
  }

  const badArgs: Array<[command: string, args: unknown, error: string]> = [
    ["getUser", { userId: 123 }, "getUser: userId: Invalid input: expected string, received number"],
    ["shoutout", { userName: false }, "shoutout: userName: Invalid input: expected string, received boolean"],
    ["timeout", { userId: "u1" }, "timeout: durationSeconds: Invalid input: expected number, received undefined"],
    ["updateStream", { tags: "a,b" }, "updateStream: tags: Invalid input: expected array, received string"],
    ["searchCategories", {}, "searchCategories: query: Invalid input: expected string, received undefined"],
    [
      "addChannelModerator",
      { userId: null },
      "addChannelModerator: userId: Invalid input: expected string, received null",
    ],
  ];
  for (const [command, args, error] of badArgs) {
    test(`refuses ${command} with args of the wrong shape as invalid_arguments, without running it`, async () => {
      const run = mock(async () => ({ ok: true }));
      const answer = await ask(app, context({ twitchApi: { [command]: run } as never }), {
        command,
        args: args as Record<string, unknown>,
      });

      expect(answer).toEqual({ ok: false, error, code: "invalid_arguments" });
      expect(run).not.toHaveBeenCalled();
    });
  }

  test("passes a thrown TwitchApiError's code and drops the code of anything else", async () => {
    const { TwitchApiError } = await import("./lib/twitchApiError");
    const twitchApi = {
      shoutout: mock(async () => {
        throw new TwitchApiError("rate_limited", "slow down");
      }),
      clip: mock(async () => {
        throw new Error("boom");
      }),
    };
    const ctx = context({ twitchApi: twitchApi as never });

    expect(await ask(app, ctx, { command: "shoutout" })).toEqual({
      ok: false,
      error: "slow down",
      code: "rate_limited",
    });
    expect(await ask(app, ctx, { command: "clip" })).toEqual({ ok: false, error: "boom" });
  });

  const deadlines: Array<[name: string, remainingMs: number, helixDeadlineMs: number]> = [
    ["plenty of time left gets the Helix deadline", 60_000, HELIX_DEADLINE_MS],
    ["less time left than the Helix deadline gets what is left", 3_000, 3_000],
    ["a deadline already past gets none", -5, 0],
  ];
  for (const [name, remainingMs, helixDeadlineMs] of deadlines) {
    test(`a helix call with ${name}`, async () => {
      const helix = mock(async () => ({ ok: true, body: null }));
      await ask(
        app,
        context({ twitchApi: { helix } as never }),
        { command: "helix", args: {} },
        time.now() + remainingMs
      );
      expect(helix).toHaveBeenCalledWith({}, { helixDeadlineMs });
    });
  }
});
