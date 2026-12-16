import { afterEach, describe, expect, test } from "bun:test";
import { EventType } from "@woofx3/common/cloudevents/Twitch/events";
import { systemTimers, type Timers } from "../../../../host/deps";
import { RecordingLogger, text } from "../../../../host/testing";
import { ProxyEventTransport, type ProxyTransportOptions } from "./proxy";
import { dialProxy } from "./proxy-socket";
import { SUBSCRIPTION_TYPES } from "./types";

const TOKEN = "eng1.s3cret";
const DESIRED = [{ type: SUBSCRIPTION_TYPES.StreamOnline, optional: false } as const];
const OPTIONS: ProxyTransportOptions = {
  settleTimeoutMs: 300,
  connectTimeoutMs: 1_000,
  backoff: { baseMs: 20, maxMs: 40 },
  publishedIdsCapacity: 3,
  heartbeatIntervalMs: 30,
  publishTimeoutMs: 200,
};

/** An envelope as the proxy stamps it: `occurredat` is the proxy's receive time, `id` Twitch's message id. */
function envelope(id: string, overrides: Record<string, unknown> = {}) {
  return {
    specversion: "1.0",
    id,
    type: EventType.Follow,
    source: "platform-proxy",
    platform: "twitch",
    time: "2026-12-03T10:00:00.000Z",
    occurredat: "2026-12-03T10:00:00.000Z",
    origin: "platform",
    data: { userId: "u1", userName: "viewer" },
    ...overrides,
  };
}

const eventFrame = (id: string, attempt = 1, env: unknown = envelope(id)) =>
  JSON.stringify({ t: "event", id, attempt, envelope: env });

/** A real WebSocket server that speaks the proxy's frames, in place of the proxy. */
class FakeProxy {
  readonly acks: string[] = [];
  readonly connections: WebSocket[] = [];
  readonly authHeaders: Array<string | null> = [];
  readonly pings: number[] = [];
  answerPings = true;
  acceptToken: string | null = TOKEN;
  private readonly server: ReturnType<typeof Bun.serve>;
  private readonly sockets = new Set<{ send(data: string): void; close(code?: number): void }>();

  constructor() {
    this.server = Bun.serve({
      port: 0,
      fetch: (request, server) => {
        const header = request.headers.get("Authorization");
        this.authHeaders.push(header);
        if (this.acceptToken === null || header !== `Bearer ${this.acceptToken}`) {
          return new Response("unknown engine or bad token", { status: 401 });
        }
        return server.upgrade(request, { data: undefined })
          ? undefined
          : new Response("expected a WebSocket upgrade", { status: 426 });
      },
      websocket: {
        open: (ws) => {
          this.sockets.add(ws);
        },
        message: (ws, message) => {
          if (String(message) === "ping") {
            this.pings.push(Date.now());
            if (this.answerPings) {
              ws.send("pong");
            }
            return;
          }
          const frame = JSON.parse(String(message)) as { t: string; ids: string[] };
          expect(frame.t).toBe("ack");
          this.acks.push(...frame.ids);
        },
        close: (ws) => {
          this.sockets.delete(ws);
        },
      },
    });
  }

  get url(): string {
    return `ws://localhost:${this.server.port}/v1/engine/connect`;
  }

  get open(): number {
    return this.sockets.size;
  }

  send(frame: string): void {
    for (const socket of this.sockets) {
      socket.send(frame);
    }
  }

  dropConnections(): void {
    for (const socket of this.sockets) {
      socket.close(1012);
    }
  }

  stop(): void {
    this.server.stop(true);
  }
}

async function until(condition: () => boolean, what: string): Promise<void> {
  const deadline = Date.now() + 2_000;
  while (!condition()) {
    if (Date.now() > deadline) {
      throw new Error(`timed out waiting for ${what}`);
    }
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
}

interface Published {
  subject: string;
  body: Record<string, unknown>;
  occurredAt: Date;
}

function harness(proxy: FakeProxy, overrides: { options?: Partial<ProxyTransportOptions> } = {}) {
  const published: Published[] = [];
  const live: Array<[boolean, string | undefined]> = [];
  const logger = new RecordingLogger();
  const delays: number[] = [];
  const timers: Timers = {
    ...systemTimers,
    setTimeout: (fn, ms) => {
      delays.push(ms);
      return systemTimers.setTimeout(fn, ms);
    },
  };
  const control = { publish: async (): Promise<void> => {}, onLive: (): void => {} };
  const transport = new ProxyEventTransport({
    url: proxy.url,
    token: TOKEN,
    logger,
    timers,
    random: { next: () => 0.999 },
    openSocket: dialProxy,
    publish: async (subject, data, occurredAt) => {
      await control.publish();
      published.push({ subject, body: JSON.parse(text(data)) as Record<string, unknown>, occurredAt });
    },
    subjects: new Set<string>(Object.values(EventType)),
    onStreamLiveChange: (isLive, startedAt) => {
      control.onLive();
      live.push([isLive, startedAt]);
    },
    options: { ...OPTIONS, ...overrides.options },
  });
  return { transport, published, live, logger, delays, control };
}

const proxies: FakeProxy[] = [];
const transports: ProxyEventTransport[] = [];

function setup(overrides: { options?: Partial<ProxyTransportOptions> } = {}) {
  const proxy = new FakeProxy();
  proxies.push(proxy);
  const h = harness(proxy, overrides);
  transports.push(h.transport);
  return { proxy, ...h };
}

afterEach(async () => {
  await Promise.all(transports.splice(0).map((transport) => transport.stop()));
  for (const proxy of proxies.splice(0)) {
    proxy.stop();
  }
});

const signal = () => new AbortController().signal;

describe("ProxyEventTransport", () => {
  test("dials with the engine's bearer token, is ready once connected and counts every required subscription", async () => {
    const { proxy, transport } = setup();
    expect(transport.isReady()).toBe(false);
    expect(transport.establishedCount()).toBe(0);

    await transport.start(DESIRED, signal());

    expect(proxy.authHeaders).toEqual([`Bearer ${TOKEN}`]);
    expect(transport.isReady()).toBe(true);
    expect(transport.establishedCount()).toBe(1);
    expect(transport.failedSubscriptions()).toEqual([]);
  });

  test("publishes the envelope as received and does not restamp occurredat or the id", async () => {
    const { proxy, transport, published } = setup();
    await transport.start(DESIRED, signal());
    const stale = envelope("msg-old", { occurredat: "2026-12-01T08:00:00.000Z" });

    proxy.send(eventFrame("msg-old", 1, stale));
    await until(() => proxy.acks.length === 1, "the ack");

    expect(published).toEqual([
      { subject: EventType.Follow, body: stale, occurredAt: new Date("2026-12-01T08:00:00.000Z") },
    ]);
  });

  test("acks only after the bus accepted the event, and in the order the proxy sent them", async () => {
    const { proxy, transport, published, control } = setup();
    await transport.start(DESIRED, signal());
    const release = Promise.withResolvers<void>();
    control.publish = () => release.promise;

    proxy.send(eventFrame("m1"));
    proxy.send(eventFrame("m2"));
    await new Promise((resolve) => setTimeout(resolve, 50));
    expect(proxy.acks).toEqual([]);

    release.resolve();
    await until(() => proxy.acks.length === 2, "both acks");
    expect(published.map((event) => event.body.id)).toEqual(["m1", "m2"]);
    expect(proxy.acks).toEqual(["m1", "m2"]);
  });

  test("leaves an event unacked when the bus refuses it, and publishes the redelivery", async () => {
    const { proxy, transport, published, logger, control } = setup();
    await transport.start(DESIRED, signal());
    control.publish = async () => {
      throw new Error("bus is down");
    };

    proxy.send(eventFrame("m1"));
    await until(() => logger.at("error").length > 0, "the failure log");
    expect(proxy.acks).toEqual([]);

    control.publish = async () => {};
    proxy.send(eventFrame("m1", 2));
    await until(() => proxy.acks.length === 1, "the ack of the redelivery");
    expect(published).toHaveLength(1);
  });

  test("a throwing stream-live listener is logged and does not stop the frames behind it", async () => {
    const { proxy, transport, published, logger, control } = setup();
    await transport.start(DESIRED, signal());
    control.onLive = () => {
      throw new Error("listener broke");
    };

    proxy.send(eventFrame("m1", 1, envelope("m1", { type: EventType.StreamOnline })));
    proxy.send(eventFrame("m2"));
    await until(() => proxy.acks.length === 2, "both acks");
    expect(published).toHaveLength(2);
    expect(logger.at("error").some((line) => line.message.includes("stream-live listener failed"))).toBe(true);
  });

  test("drops frames queued for a connection that has since closed; the proxy offers them again", async () => {
    const { proxy, transport, published, control } = setup();
    await transport.start(DESIRED, signal());
    let release: () => void = () => {};
    control.publish = () => new Promise<void>((resolve) => (release = resolve));

    proxy.send(eventFrame("m1"));
    proxy.send(eventFrame("m2"));
    await until(() => published.length === 0 && proxy.open === 1, "the first frame in flight");
    proxy.dropConnections();
    await until(() => !transport.isReady(), "the drop");
    control.publish = async () => {};
    release();
    await until(() => transport.isReady(), "the reconnect");
    proxy.send(eventFrame("m2", 2));
    await until(() => proxy.acks.includes("m2"), "the redelivery's ack");
    expect(published.filter((p) => p.body.id === "m2")).toHaveLength(1);
  });

  test("leaves a bus that never answers unacked and carries on with the next event", async () => {
    const { proxy, transport, published, control, logger } = setup();
    await transport.start(DESIRED, signal());
    control.publish = () => new Promise<void>(() => {});
    proxy.send(eventFrame("m1"));
    await until(() => logger.at("error").length > 0, "the timeout log");
    expect(proxy.acks).toEqual([]);

    control.publish = async () => {};
    proxy.send(eventFrame("m2"));
    await until(() => proxy.acks.includes("m2"), "the next event's ack");
    expect(published).toHaveLength(1);
  });

  test("pings the proxy and stays connected while it answers", async () => {
    const { proxy, transport } = setup();
    await transport.start(DESIRED, signal());
    await until(() => proxy.pings.length >= 3, "three pings");
    expect(transport.isReady()).toBe(true);
    expect(proxy.open).toBe(1);
  });

  test("closes and redials a connection the proxy stops answering on", async () => {
    const { proxy, transport, logger } = setup();
    await transport.start(DESIRED, signal());
    proxy.answerPings = false;
    await until(() => logger.at("error").some((line) => line.message.includes("stopped answering")), "the watchdog");
    expect(proxy.acks).toEqual([]);
    proxy.answerPings = true;
    await until(() => transport.isReady() && proxy.pings.length > 0, "a new connection");
    expect(transport.isReady()).toBe(true);
  });

  test("acks a redelivery of an event it already published without publishing it twice", async () => {
    const { proxy, transport, published } = setup();
    await transport.start(DESIRED, signal());

    proxy.send(eventFrame("m1"));
    await until(() => proxy.acks.length === 1, "the first ack");
    proxy.send(eventFrame("m1", 2));
    await until(() => proxy.acks.length === 2, "the second ack");

    expect(published).toHaveLength(1);
  });

  test("forgets the oldest published ids past its capacity", async () => {
    const { proxy, transport, published } = setup();
    await transport.start(DESIRED, signal());

    for (const id of ["m1", "m2", "m3", "m4"]) {
      proxy.send(eventFrame(id));
    }
    await until(() => proxy.acks.length === 4, "four acks");
    proxy.send(eventFrame("m1", 2));
    await until(() => proxy.acks.length === 5, "the redelivery ack");

    expect(published.map((event) => event.body.id)).toEqual(["m1", "m2", "m3", "m4", "m1"]);
  });

  const malformed: Array<[name: string, frame: string, ackedId: string | undefined]> = [
    ["not JSON", "{nope", undefined],
    ["an unknown frame type", JSON.stringify({ t: "ping" }), undefined],
    ["an event frame without an envelope", JSON.stringify({ t: "event", id: "bad1", attempt: 1 }), "bad1"],
    ["an envelope without occurredat", eventFrame("bad2", 1, { ...envelope("bad2"), occurredat: undefined }), "bad2"],
    [
      "an envelope with an unreadable occurredat",
      eventFrame("bad3", 1, envelope("bad3", { occurredat: "yesterday" })),
      "bad3",
    ],
    [
      "an event of a type the adapter does not publish",
      eventFrame("bad4", 1, envelope("bad4", { type: "chat.sent" })),
      "bad4",
    ],
  ];

  test.each(malformed)("skips %s and keeps serving", async (_name, frame, ackedId) => {
    const { proxy, transport, published, logger } = setup();
    await transport.start(DESIRED, signal());

    proxy.send(frame);
    proxy.send(eventFrame("good"));
    await until(() => proxy.acks.includes("good"), "the good event's ack");

    expect(published.map((event) => event.body.id)).toEqual(["good"]);
    expect(proxy.acks).toEqual(ackedId === undefined ? ["good"] : [ackedId, "good"]);
    expect(logger.at("error").length).toBeGreaterThan(0);
  });

  test("tells the adapter when the stream starts and ends", async () => {
    const { proxy, transport, live } = setup();
    await transport.start(DESIRED, signal());

    proxy.send(
      eventFrame(
        "s1",
        1,
        envelope("s1", { type: EventType.StreamOnline, data: { startedAt: "2026-12-03T09:59:00.000Z" } })
      )
    );
    proxy.send(eventFrame("s2", 1, envelope("s2", { type: EventType.StreamOffline, data: {} })));
    await until(() => proxy.acks.length === 2, "both acks");

    expect(live).toEqual([
      [true, "2026-12-03T09:59:00.000Z"],
      [false, undefined],
    ]);
  });

  test("reconnects after the proxy drops the connection and takes the redelivery", async () => {
    const { proxy, transport, published, delays } = setup();
    await transport.start(DESIRED, signal());
    proxy.send(eventFrame("m1"));
    await until(() => proxy.acks.length === 1, "the first ack");

    proxy.dropConnections();
    await until(() => !transport.isReady(), "readiness to drop");
    await until(() => transport.isReady() && proxy.open === 1, "the reconnect");
    proxy.send(eventFrame("m1", 2));
    proxy.send(eventFrame("m2"));
    await until(() => proxy.acks.length === 3, "acks after reconnect");

    expect(proxy.authHeaders).toHaveLength(2);
    expect(published.map((event) => event.body.id)).toEqual(["m1", "m2"]);
    expect(delays.some((ms) => ms < OPTIONS.backoff.maxMs)).toBe(true);
  });

  test("an refused token leaves it not ready, retries with capped jittered backoff and connects once accepted", async () => {
    const { proxy, transport, logger, delays } = setup();
    proxy.acceptToken = null;

    await transport.start(DESIRED, signal());
    expect(transport.isReady()).toBe(false);
    expect(logger.at("error").length).toBeGreaterThan(0);

    await until(() => proxy.authHeaders.length >= 5, "several attempts");
    const reconnectDelays = delays.filter((ms) => ms !== OPTIONS.settleTimeoutMs && ms !== OPTIONS.connectTimeoutMs);
    expect(reconnectDelays.slice(0, 4)).toEqual([19, 39, 39, 39]);
    expect(Math.max(...reconnectDelays)).toBeLessThanOrEqual(OPTIONS.backoff.maxMs);

    proxy.acceptToken = TOKEN;
    await until(() => transport.isReady(), "the connection once the token is accepted");
  });

  test("start gives up waiting when its signal aborts and stop leaves nothing connected", async () => {
    const { proxy, transport } = setup({ options: { settleTimeoutMs: 60_000 } });
    proxy.acceptToken = null;
    const controller = new AbortController();
    const started = transport.start(DESIRED, controller.signal);
    controller.abort();
    await started;

    await transport.stop();
    const attempts = proxy.authHeaders.length;
    await new Promise((resolve) => setTimeout(resolve, 100));

    expect(proxy.authHeaders).toHaveLength(attempts);
    expect(transport.isReady()).toBe(false);
  });

  test("stop closes the socket and waits for the event being published", async () => {
    const { proxy, transport, published, control } = setup();
    await transport.start(DESIRED, signal());
    const release = Promise.withResolvers<void>();
    control.publish = () => release.promise;
    proxy.send(eventFrame("m1"));
    await new Promise((resolve) => setTimeout(resolve, 30));

    let stopped = false;
    const stopping = transport.stop().then(() => {
      stopped = true;
    });
    await until(() => proxy.open === 0, "the socket to close");
    await new Promise((resolve) => setTimeout(resolve, 30));
    expect(stopped).toBe(false);

    release.resolve();
    await stopping;
    expect(published.map((event) => event.body.id)).toEqual(["m1"]);
    expect(transport.isReady()).toBe(false);
  });

  test("refuses a second start", async () => {
    const { transport } = setup();
    await transport.start(DESIRED, signal());
    await expect(transport.start(DESIRED, signal())).rejects.toThrow(/already started/);
  });
});
