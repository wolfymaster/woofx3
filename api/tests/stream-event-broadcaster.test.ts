import { describe, expect, test } from "bun:test";
import type { StreamEventFrame } from "@woofx3/api";
import type { SharedLogger } from "@woofx3/common/logging";
import type NATSClient from "@woofx3/nats/src/client";
import type { Msg } from "@woofx3/nats/src/types";
import type { EventCatalog, LoggedEvent } from "../src/event-catalog";
import { DEFAULT_STREAM_EVENT_TYPES, StreamEventBroadcaster, toFrame } from "../src/stream-event-broadcaster";

const logger = { info() {}, warn() {}, error() {}, debug() {} } as unknown as SharedLogger;

function fakeBus() {
  const handlers = new Map<string, (msg: Msg) => void>();
  const nats = {
    async subscribe(subject: string, handler: (msg: Msg) => void) {
      handlers.set(subject, handler);
      return {
        unsubscribe: () => {
          handlers.delete(subject);
        },
      };
    },
  } as unknown as NATSClient;
  const deliver = (subject: string, event: Record<string, unknown>) => {
    handlers.get(subject)?.({ json: () => event } as unknown as Msg);
  };
  return { nats, handlers, deliver };
}

/** A catalog whose set the test changes by hand. */
function fakeCatalog(subjects: string[], moduleId = "woofx3_twitch") {
  let listener: ((events: ReadonlyMap<string, LoggedEvent>) => Promise<void> | void) | undefined;
  const toMap = (next: string[]) =>
    new Map<string, LoggedEvent>(
      next.map((subject) => [subject, { subject, moduleId, moduleName: moduleId, onByDefault: false }])
    );
  const catalog = {
    events: toMap(subjects),
    onChange(fn: typeof listener) {
      listener = fn;
    },
  };
  const change = async (next: string[]) => {
    catalog.events = toMap(next);
    await listener?.(catalog.events);
  };
  return { catalog: catalog as unknown as EventCatalog, change };
}

const AD_BREAKS = ["ad_break.scheduled", "ad_break.started", "ad_break.ended"];

async function flush() {
  await Promise.resolve();
  await Promise.resolve();
}

function collector() {
  const frames: StreamEventFrame[] = [];
  return {
    frames,
    subscriber: {
      onStreamEvent: async (frame: StreamEventFrame) => {
        frames.push(frame);
      },
    },
  };
}

function event(type: string, id = "evt-1") {
  return { id, type, source: "twitch", time: "2026-09-28T18:00:00.000Z", platform: "twitch", data: {} };
}

describe("toFrame", () => {
  const ce = { id: "evt-1", type: "shop.order.created", source: "shop", time: "2026-09-28T18:00:00.000Z", data: {} };

  test.each([
    [
      "a stamped platform event",
      { ...ce, platform: "twitch" },
      { moduleId: "woofx3_twitch", moduleName: "Twitch" },
      "twitch",
    ],
    ["a module event with no platform", ce, { moduleId: "shop_orders", moduleName: "Shop Orders" }, undefined],
    ["an event no installed trigger declares", ce, undefined, undefined],
  ])("%s", (_label, envelope, logged, platform) => {
    const frame = toFrame("shop.order.created", envelope, logged);

    expect(frame.platform).toBe(platform);
    expect(frame.moduleId).toBe(logged?.moduleId);
    expect(frame.moduleName).toBe(logged?.moduleName);
  });
});

describe("StreamEventBroadcaster", () => {
  test("a subscriber that names no types gets the legacy set, ad breaks included", async () => {
    const { nats, handlers, deliver } = fakeBus();
    const { catalog } = fakeCatalog(["follow.received", "goal.reached", ...AD_BREAKS]);
    const broadcaster = new StreamEventBroadcaster(nats, logger, catalog);
    await broadcaster.start();
    expect(handlers.size).toBe(0);

    const { frames, subscriber } = collector();
    await broadcaster.subscribe(subscriber, undefined, {}, null, null);
    expect([...handlers.keys()].sort()).toEqual([...DEFAULT_STREAM_EVENT_TYPES].sort());

    deliver("ad_break.scheduled", {
      id: "evt-1",
      type: "ad_break.scheduled",
      source: "twitch",
      time: "2026-09-28T18:00:00.000Z",
      platform: "twitch",
      data: { nextAdAt: "2026-09-28T18:01:00.000Z", secondsUntil: 60, durationSeconds: 90 },
    });
    await flush();

    expect(frames).toEqual([
      {
        id: "evt-1",
        type: "ad_break.scheduled",
        source: "twitch",
        time: "2026-09-28T18:00:00.000Z",
        platform: "twitch",
        moduleId: "woofx3_twitch",
        moduleName: "woofx3_twitch",
        data: { nextAdAt: "2026-09-28T18:01:00.000Z", secondsUntil: 60, durationSeconds: 90 },
      },
    ]);
  });

  test("pushes each subscriber exactly the offered types it asked for", async () => {
    const { nats, handlers, deliver } = fakeBus();
    const { catalog } = fakeCatalog(["follow.received", "goal.reached", ...AD_BREAKS]);
    const broadcaster = new StreamEventBroadcaster(nats, logger, catalog);
    await broadcaster.start();

    const widget = collector();
    const adBreaks = collector();
    await broadcaster.subscribe(
      widget.subscriber,
      ["goal.reached", "chat.message.posted", "not.installed"],
      {},
      null,
      null
    );
    await broadcaster.subscribe(adBreaks.subscriber, AD_BREAKS, {}, null, null);
    expect([...handlers.keys()].sort()).toEqual(["goal.reached", ...AD_BREAKS].sort());

    deliver("goal.reached", event("goal.reached", "evt-1"));
    deliver("ad_break.started", event("ad_break.started", "evt-2"));
    await flush();

    expect(widget.frames.map((frame) => frame.id)).toEqual(["evt-1"]);
    expect(adBreaks.frames.map((frame) => frame.id)).toEqual(["evt-2"]);
  });

  test("a client may ask by either spelling, and the frame keeps the type as published", async () => {
    const { nats, handlers, deliver } = fakeBus();
    const { catalog } = fakeCatalog(["follow.received"]);
    const broadcaster = new StreamEventBroadcaster(nats, logger, catalog);
    await broadcaster.start();

    const legacy = collector();
    const canonical = collector();
    await broadcaster.subscribe(legacy.subscriber, ["follow.received"], {}, null, null);
    await broadcaster.subscribe(canonical.subscriber, ["follow.received"], {}, null, null);
    expect([...handlers.keys()]).toEqual(["follow.received"]);

    deliver("follow.received", event("follow.received"));
    await flush();

    expect(legacy.frames.map((frame) => frame.type)).toEqual(["follow.received"]);
    expect(canonical.frames.map((frame) => frame.type)).toEqual(["follow.received"]);
  });

  test("a second call from one session replaces its first", async () => {
    const { nats, handlers, deliver } = fakeBus();
    const { catalog } = fakeCatalog(["follow.received", "goal.reached"]);
    const broadcaster = new StreamEventBroadcaster(nats, logger, catalog);
    await broadcaster.start();
    const session = {};

    const first = collector();
    const second = collector();
    await broadcaster.subscribe(first.subscriber, ["follow.received"], session, null, null);
    await broadcaster.subscribe(second.subscriber, ["goal.reached"], session, null, null);

    expect(broadcaster.subscriberCount).toBe(1);
    expect([...handlers.keys()]).toEqual(["goal.reached"]);
    deliver("goal.reached", event("goal.reached"));
    await flush();
    expect(first.frames).toEqual([]);
    expect(second.frames).toHaveLength(1);
  });

  test("a disconnected subscriber's types are unbound, and a replaced stub breaking changes nothing", async () => {
    const { nats, handlers } = fakeBus();
    const { catalog } = fakeCatalog(["follow.received", "goal.reached"]);
    const broadcaster = new StreamEventBroadcaster(nats, logger, catalog);
    await broadcaster.start();
    const breakers: (() => void)[] = [];
    const stub = () => ({
      onStreamEvent: async () => {},
      onRpcBroken(callback: () => void) {
        breakers.push(callback);
      },
    });
    const session = {};

    await broadcaster.subscribe(stub(), ["follow.received"], session, null, null);
    await broadcaster.subscribe(stub(), ["goal.reached"], session, null, null);
    await broadcaster.subscribe(stub(), ["goal.reached"], {}, null, null);

    breakers[0]?.();
    await flush();
    expect(broadcaster.subscriberCount).toBe(2);

    breakers[1]?.();
    await flush();
    expect(broadcaster.subscriberCount).toBe(1);
    expect([...handlers.keys()]).toEqual(["goal.reached"]);

    breakers[2]?.();
    await flush();
    expect(broadcaster.subscriberCount).toBe(0);
    expect(handlers.size).toBe(0);
  });

  test("binds an asked-for type once a module offers it, and drops it when removed", async () => {
    const { nats, handlers } = fakeBus();
    const { catalog, change } = fakeCatalog([]);
    const broadcaster = new StreamEventBroadcaster(nats, logger, catalog);
    await broadcaster.start();
    await broadcaster.subscribe(collector().subscriber, ["goal.reached"], {}, null, null);
    expect(handlers.size).toBe(0);

    await change(["goal.reached"]);
    expect([...handlers.keys()]).toEqual(["goal.reached"]);

    await change([]);
    expect(handlers.size).toBe(0);
  });

  test.each([
    ["an engine event that names no platform gets the engine's", "woofx3", "woofx3"],
    ["another module's event that names no platform has none", "woofx3_kofi", undefined],
  ])("%s", async (_name, moduleId, expected) => {
    const { nats, deliver } = fakeBus();
    const { catalog } = fakeCatalog(["goal.reached"], moduleId);
    const broadcaster = new StreamEventBroadcaster(nats, logger, catalog);
    await broadcaster.start();
    const { frames, subscriber } = collector();
    await broadcaster.subscribe(subscriber, ["goal.reached"], {}, null, null);

    deliver("goal.reached", {
      id: "evt-2",
      type: "goal.reached",
      source: "counter",
      time: "2026-09-28T18:00:00.000Z",
      data: {},
    });
    await flush();

    expect(frames[0]?.platform).toBe(expected);
  });

  test("unsubscribe ends one session's registration and frees its subjects", async () => {
    const { nats, handlers, deliver } = fakeBus();
    const { catalog } = fakeCatalog(["follow.received"]);
    const broadcaster = new StreamEventBroadcaster(nats, logger, catalog);
    await broadcaster.start();
    const revoked = collector();
    const session = {};
    await broadcaster.subscribe(revoked.subscriber, ["follow.received"], session, "c1", null);

    broadcaster.unsubscribe(session);
    broadcaster.unsubscribe(session);
    await flush();
    deliver("follow.received", event("follow.received"));
    await flush();

    expect(revoked.frames).toEqual([]);
    expect(broadcaster.subscriberCount).toBe(0);
    expect(handlers.size).toBe(0);
  });
  test("dropClient ends every registration of that client, and only that client", async () => {
    const { nats, deliver } = fakeBus();
    const { catalog } = fakeCatalog(["follow.received"]);
    const broadcaster = new StreamEventBroadcaster(nats, logger, catalog);
    await broadcaster.start();
    const first = collector();
    const second = collector();
    const kept = collector();
    await broadcaster.subscribe(first.subscriber, ["follow.received"], {}, "doomed", null);
    await broadcaster.subscribe(second.subscriber, ["follow.received"], {}, "doomed", null);
    await broadcaster.subscribe(kept.subscriber, ["follow.received"], {}, "admin", null);

    broadcaster.dropClient("doomed");
    await flush();
    deliver("follow.received", event("follow.received"));
    await flush();

    expect(first.frames).toEqual([]);
    expect(second.frames).toEqual([]);
    expect(kept.frames).toHaveLength(1);
  });
});
