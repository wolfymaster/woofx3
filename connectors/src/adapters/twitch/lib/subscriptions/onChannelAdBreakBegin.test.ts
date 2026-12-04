import { describe, expect, mock, test } from "bun:test";
import type { HelixUser } from "@twurple/api";
import EventFactory from "@woofx3/common/cloudevents/EventFactory";
import type { Timers } from "../../../../host/deps";
import { countingIds, FakeTime, unreadEventMetrics } from "../../../../host/testing";
import type { Context } from "../../types";
import { AdBreakAnnouncer } from "./onChannelAdBreakBegin";

interface Published {
  topic: string;
  type: string;
  platform: string;
  data: Record<string, unknown>;
}

const NOW = Date.parse("2026-10-22T12:00:00.000Z");

function harness() {
  const published: Published[] = [];
  const scheduled: { fn: () => void; ms: number; cleared: boolean }[] = [];
  const timers: Timers = {
    setTimeout: (fn, ms) => {
      const entry = { fn, ms, cleared: false };
      scheduled.push(entry);
      return entry;
    },
    clearTimeout: (handle) => {
      (handle as { cleared: boolean }).cleared = true;
    },
    setInterval: () => {
      throw new Error("the announcer never sets an interval");
    },
    clearInterval: () => {
      throw new Error("the announcer never sets an interval");
    },
  };
  const ctx = {
    broadcaster: { id: "broadcaster-1" } as HelixUser,
    logger: { warn: mock(() => {}) } as unknown as Context["logger"],
    messageBus: {
      publish: mock((topic: string, bytes: Uint8Array) => {
        const event = JSON.parse(new TextDecoder().decode(bytes));
        published.push({ topic, type: event.type, platform: event.platform, data: event.data });
      }),
    } as unknown as Context["messageBus"],
    events: new EventFactory({ source: "twitch" }),
    metrics: unreadEventMetrics(),
    selfSent: {} as Context["selfSent"],
    clock: new FakeTime(NOW),
    ids: countingIds(),
    timers,
  } as Context;

  return { announcer: new AdBreakAnnouncer(ctx), published, scheduled };
}

const START = new Date("2026-09-28T18:00:00.000Z");

describe("AdBreakAnnouncer", () => {
  test("publishes ad_break.started with the break's timing", () => {
    const { announcer, published } = harness();

    announcer.begin({ durationSeconds: 90, isAutomatic: true, startDate: START });

    expect(published).toHaveLength(1);
    expect(published[0]).toEqual({
      topic: "ad_break.started",
      type: "ad_break.started",
      platform: "twitch",
      data: {
        durationSeconds: 90,
        isAutomatic: true,
        startedAt: "2026-09-28T18:00:00.000Z",
        endsAt: "2026-09-28T18:01:30.000Z",
      },
    });
  });

  test("synthesizes ad_break.ended once the duration elapses", () => {
    const { announcer, published, scheduled } = harness();

    announcer.begin({ durationSeconds: 60, isAutomatic: false, startDate: START });

    expect(scheduled).toHaveLength(1);
    expect(scheduled[0]?.ms).toBe(60_000);
    expect(published.map((p) => p.type)).toEqual(["ad_break.started"]);

    scheduled[0]?.fn();

    expect(published.map((p) => p.type)).toEqual(["ad_break.started", "ad_break.ended"]);
    expect(published[1]?.data).toEqual({
      durationSeconds: 60,
      isAutomatic: false,
      startedAt: "2026-09-28T18:00:00.000Z",
      endedAt: "2026-09-28T18:01:00.000Z",
    });
  });

  test("a new break publishes the previous break's pending end first", () => {
    const { announcer, published, scheduled } = harness();

    announcer.begin({ durationSeconds: 180, isAutomatic: true, startDate: START });
    announcer.begin({ durationSeconds: 30, isAutomatic: false, startDate: new Date(START.getTime() + 60_000) });

    expect(scheduled[0]?.cleared).toBe(true);
    expect(published.map((p) => p.type)).toEqual(["ad_break.started", "ad_break.ended", "ad_break.started"]);
    expect(published[1]?.data.startedAt).toBe("2026-09-28T18:00:00.000Z");
  });

  test("coerces Twitch's raw values", () => {
    const { announcer, published } = harness();

    announcer.begin({ durationSeconds: "60", isAutomatic: "true", startDate: START });

    expect(published[0]?.data).toMatchObject({ durationSeconds: 60, isAutomatic: true });
  });

  test("an unreadable start time falls back to now", () => {
    const { announcer, published } = harness();

    announcer.begin({ durationSeconds: 30, isAutomatic: false, startDate: new Date("garbage") });

    expect(published[0]?.data.startedAt).toBe(new Date(NOW).toISOString());
  });

  test("a redelivered begin for the pending break is ignored", () => {
    const { announcer, published, scheduled } = harness();

    announcer.begin({ durationSeconds: 90, isAutomatic: true, startDate: START });
    announcer.begin({ durationSeconds: 90, isAutomatic: true, startDate: new Date(START.getTime()) });

    expect(published.map((p) => p.type)).toEqual(["ad_break.started"]);
    expect(scheduled).toHaveLength(1);
    expect(scheduled[0]?.cleared).toBe(false);
  });

  test("dispose drops the pending end without publishing it", () => {
    const { announcer, published, scheduled } = harness();

    announcer.begin({ durationSeconds: 90, isAutomatic: true, startDate: START });
    announcer.dispose();

    expect(scheduled[0]?.cleared).toBe(true);
    expect(published.map((p) => p.type)).toEqual(["ad_break.started"]);
  });
});
