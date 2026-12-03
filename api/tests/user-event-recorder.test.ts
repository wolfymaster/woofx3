import { describe, expect, mock, test } from "bun:test";
import type { EventLogSettings } from "@woofx3/api";
import { MODERATION_SUBJECTS } from "@woofx3/api/moderation-config";
import { EventType } from "@woofx3/common/cloudevents/Twitch/events";
import type { Msg } from "@woofx3/nats/src/types";
import { DbError } from "../src/db-client";
import type { EventCatalog, LoggedEvent } from "../src/event-catalog";
import type { EventLogSelectionSource } from "../src/event-log-selection";
import {
  ALWAYS_RECORDED_EVENT_TYPES,
  ANALYTICS_EVENT_TYPES,
  toRequest,
  UserEventRecorder,
} from "../src/user-event-recorder";

const SESSION_ID = "7f0c5a1e-0000-4000-8000-000000000001";
const TIME = "2026-09-27T20:00:00.000Z";

function fakeLogger() {
  return {
    debug: mock(() => {}),
    info: mock(() => {}),
    warn: mock(() => {}),
    error: mock(() => {}),
  } as any;
}

function envelope(type: string, data: Record<string, unknown>, overrides: Record<string, unknown> = {}) {
  return {
    specversion: "1.0.0",
    id: "ce-1",
    source: "twitch",
    type,
    time: TIME,
    platform: "twitch",
    sessionId: SESSION_ID,
    data,
    ...overrides,
  };
}

function makeMsg(subject: string, body: unknown): Msg {
  const text = JSON.stringify(body);
  return {
    subject,
    data: new TextEncoder().encode(text),
    json: () => JSON.parse(text),
    string: () => text,
    respond: () => false,
  };
}

/** A Twitch subject as the catalog lists it, with no identity: the fixed map attributes these. */
function twitch(subject: string): LoggedEvent {
  return { subject, moduleId: "woofx3_twitch", moduleName: "Module", onByDefault: true };
}

/**
 * A catalog and a selection the test changes by hand. `enabled` is what the
 * selection says is logged; the catalog holds every offered event.
 */
function fakeSources(events: LoggedEvent[], enabled: string[] = events.map((event) => event.subject)) {
  let listener: ((settings: EventLogSettings) => Promise<void> | void) | undefined;
  const catalog = {
    events: new Map(events.map((event) => [event.subject, event])) as ReadonlyMap<string, LoggedEvent>,
  };
  const settingsFor = (next: string[]): EventLogSettings => ({
    selection: { shown: [], hidden: [] },
    defaults: [],
    offered: [...catalog.events.keys()],
    enabled: next,
  });
  const selection = {
    settings: settingsFor(enabled),
    onChange(fn: typeof listener) {
      listener = fn;
    },
  };
  const change = async (
    nextEvents: LoggedEvent[],
    nextEnabled: string[] = nextEvents.map((event) => event.subject)
  ) => {
    catalog.events = new Map(nextEvents.map((event) => [event.subject, event]));
    selection.settings = settingsFor(nextEnabled);
    await listener?.(selection.settings);
  };
  return {
    catalog: catalog as unknown as EventCatalog,
    selection: selection as unknown as EventLogSelectionSource,
    change,
  };
}

function setup(
  recordUserEvent: (req: unknown) => Promise<unknown>,
  events: LoggedEvent[] = [twitch(EventType.Follow)],
  enabled?: string[]
) {
  const unsubscribed: string[] = [];
  const nats = {
    subscribe: mock(async (subject: string) => ({
      unsubscribe: () => {
        unsubscribed.push(subject);
      },
    })),
  } as any;
  const db = { recordUserEvent: mock(recordUserEvent) } as any;
  const logger = fakeLogger();
  const sleep = mock(async () => {});
  const { catalog, selection, change } = fakeSources(events, enabled);
  const recorder = new UserEventRecorder(nats, db, logger, catalog, selection, [10, 20], sleep);
  return { recorder, nats, db, logger, sleep, change, unsubscribed };
}

describe("toRequest", () => {
  test("records a cheer against its viewer, with bits, session and time", () => {
    const data = { amount: 500, isAnonymous: false, message: "hi", userId: "1001", userName: "Viewer" };
    const req = toRequest(twitch(EventType.Cheer), envelope(EventType.Cheer, data));

    expect(req).toEqual({
      eventId: "ce-1",
      source: "twitch",
      eventType: EventType.Cheer,
      platform: "twitch",
      moduleId: "woofx3_twitch",
      platformUserId: "1001",
      userName: "Viewer",
      sessionId: SESSION_ID,
      amount: 500n,
      eventValue: JSON.stringify(data),
      occurredAt: { seconds: BigInt(Date.parse(TIME) / 1000), nanos: 0 },
    });
  });

  test("attributes a legacy and a canonical type identically and records the type as published", () => {
    const data = { amount: 500, isAnonymous: false, message: "hi", userId: "1001", userName: "Viewer" };
    const legacy = toRequest(twitch("bits.cheered"), envelope("bits.cheered", data));
    const canonical = toRequest(twitch("bits.cheered"), envelope("bits.cheered", data));

    expect(legacy).toMatchObject({ platformUserId: "1001", userName: "Viewer", amount: 500n });
    expect({ ...canonical, eventType: "bits.cheered" }).toEqual(legacy as NonNullable<typeof legacy>);
    expect(legacy?.eventType).toBe("bits.cheered");
    expect(canonical?.eventType).toBe("bits.cheered");
  });

  test("an anonymous cheer counts its bits but names nobody", () => {
    const req = toRequest(
      twitch(EventType.Cheer),
      envelope(EventType.Cheer, { amount: 100, isAnonymous: true, message: "", userId: null, userName: null })
    );

    expect(req?.platformUserId).toBeUndefined();
    expect(req?.userName).toBeUndefined();
    expect(req?.amount).toBe(100n);
  });

  test("an anonymous gift is not attributed to the anonymous gifter account", () => {
    const req = toRequest(
      twitch(EventType.SubscriptionGift),
      envelope(EventType.SubscriptionGift, {
        amount: 5,
        gifterId: "274598607",
        gifterName: "AnAnonymousGifter",
        isAnonymous: true,
        tier: "1000",
      })
    );

    expect(req?.platformUserId).toBeUndefined();
    expect(req?.amount).toBe(5n);
  });

  test("a gift is attributed to its gifter", () => {
    const req = toRequest(
      twitch(EventType.SubscriptionGift),
      envelope(EventType.SubscriptionGift, {
        amount: 3,
        gifterId: "1001",
        gifterName: "Gifter",
        isAnonymous: false,
        tier: "1000",
      })
    );

    expect(req?.platformUserId).toBe("1001");
    expect(req?.userName).toBe("Gifter");
    expect(req?.amount).toBe(3n);
  });

  test("a follow is attributed by id", () => {
    const req = toRequest(twitch(EventType.Follow), envelope(EventType.Follow, { userId: "1001", userName: "Viewer" }));

    expect(req?.platformUserId).toBe("1001");
    expect(req?.amount).toBeUndefined();
  });

  test("a raid carries its raider count", () => {
    const req = toRequest(
      twitch(EventType.Raid),
      envelope(EventType.Raid, { fromBroadcasterUserId: "2002", fromBroadcasterUserName: "Raider", viewers: 42 })
    );

    expect(req?.platformUserId).toBe("2002");
    expect(req?.amount).toBe(42n);
  });

  test("a chat-notification sub event is attributed to its chatter unless anonymous", () => {
    const base = { chatterId: "1001", chatterName: "Viewer", tier: "1000", cumulativeMonths: 7 };
    const named = toRequest(twitch(EventType.Resub), envelope(EventType.Resub, { ...base, chatterIsAnonymous: false }));
    const anonymous = toRequest(
      twitch(EventType.Resub),
      envelope(EventType.Resub, { ...base, chatterIsAnonymous: true })
    );

    expect(named?.platformUserId).toBe("1001");
    expect(anonymous?.platformUserId).toBeUndefined();
  });

  test("an unstamped event is still recorded, without a session", () => {
    const req = toRequest(
      twitch(EventType.Follow),
      envelope(EventType.Follow, { userId: "1001", userName: "Viewer" }, { sessionId: undefined })
    );

    expect(req).not.toBeNull();
    expect(req?.sessionId).toBeUndefined();
  });

  test("a stamped simulation is not a fact, whatever its source", () => {
    const data = { amount: 500, isAnonymous: false, userId: "1001" };
    const simulated = envelope(EventType.Cheer, data, { source: "connectors", origin: "dashboard", simulated: true });
    const stamped = envelope(EventType.Cheer, data, { source: "api", origin: "platform" });

    expect(toRequest(twitch(EventType.Cheer), simulated)).toBeNull();
    expect(toRequest(twitch(EventType.Cheer), stamped)).not.toBeNull();
  });

  test("an engine event that names no platform is recorded under the engine's", () => {
    const logged: LoggedEvent = {
      subject: "session.started",
      moduleId: "woofx3",
      moduleName: "Module",
      onByDefault: false,
    };
    const req = toRequest(logged, envelope("session.started", {}, { source: "api", platform: undefined }));

    expect(req?.platform).toBe("woofx3");
  });

  test.each([
    ["an uploaded module", "shop_orders", "Shop Orders"],
    ["a first-party module", "woofx3_kofi", "Ko-fi"],
  ])("%s's event that names no platform is recorded under its module, with no platform", (_label, moduleId, moduleName) => {
    const logged: LoggedEvent = { subject: "shop.order.created", moduleId, moduleName, onByDefault: true };
    const req = toRequest(logged, envelope("shop.order.created", { orderId: "o-1" }, { platform: undefined }));

    expect(req).not.toBeNull();
    expect(req?.platform).toBeUndefined();
    expect(req?.moduleId).toBe(moduleId);
    expect(req?.platformUserId).toBeUndefined();
  });

  test("a platform event is recorded with its platform and the module that registered it", () => {
    const req = toRequest(twitch(EventType.Follow), envelope(EventType.Follow, { userId: "1001", userName: "Viewer" }));

    expect(req?.platform).toBe("twitch");
    expect(req?.moduleId).toBe("woofx3_twitch");
    expect(req?.platformUserId).toBe("1001");
  });

  test("an event with no id or no source is not recorded", () => {
    const data = { userId: "1001", userName: "Viewer" };

    expect(toRequest(twitch(EventType.Follow), envelope(EventType.Follow, data, { id: undefined }))).toBeNull();
    expect(toRequest(twitch(EventType.Follow), envelope(EventType.Follow, data, { source: undefined }))).toBeNull();
  });

  test("a module event is attributed through its trigger's identity annotations, with no amount", () => {
    const logged: LoggedEvent = {
      subject: "kofi.donation.received",
      moduleId: "woofx3_kofi",
      moduleName: "Ko-fi",
      onByDefault: true,
      identity: { id: "from.id", login: "from.name", anonymousWhen: "isPrivate" },
    };
    const data = { from: { id: "k-1", name: "Supporter" }, isPrivate: false, amount: 5 };
    const req = toRequest(logged, envelope("kofi.donation.received", data, { platform: "kofi", source: "kofi" }));

    expect(req).toEqual({
      eventId: "ce-1",
      source: "kofi",
      eventType: "kofi.donation.received",
      platform: "kofi",
      moduleId: "woofx3_kofi",
      platformUserId: "k-1",
      userName: "Supporter",
      sessionId: SESSION_ID,
      eventValue: JSON.stringify(data),
      occurredAt: { seconds: BigInt(Date.parse(TIME) / 1000), nanos: 0 },
    });
  });

  test("a module event that declares its platform is recorded under it, not under the module", () => {
    const logged: LoggedEvent = {
      subject: "kofi.donation.received",
      moduleId: "woofx3_kofi",
      moduleName: "Module",
      onByDefault: true,
    };
    const req = toRequest(
      logged,
      envelope("kofi.donation.received", {}, { platform: "kofi", source: "module/woofx3_kofi" })
    );

    expect(req?.platform).toBe("kofi");
  });

  test("a module event the platform withheld the viewer of names nobody", () => {
    const logged: LoggedEvent = {
      subject: "kofi.donation.received",
      moduleId: "woofx3_kofi",
      moduleName: "Ko-fi",
      onByDefault: true,
      identity: { id: "from.id", login: null, anonymousWhen: "isPrivate" },
    };
    const req = toRequest(logged, envelope("kofi.donation.received", { from: { id: "k-1" }, isPrivate: true }));

    expect(req).not.toBeNull();
    expect(req?.platformUserId).toBeUndefined();
  });

  test("a module event whose trigger marks no viewer is recorded unattributed, under its own platform", () => {
    const req = toRequest(
      { subject: "goal.reached", moduleId: "woofx3", moduleName: "Module", onByDefault: false },
      envelope("goal.reached", { target: "woofx3:counter:deaths" }, { platform: "system" })
    );

    expect(req?.platform).toBe("system");
    expect(req?.platformUserId).toBeUndefined();
    expect(req?.amount).toBeUndefined();
  });

  test("an id or name too long for the log costs the attribution, not the event", () => {
    const logged: LoggedEvent = {
      subject: "kofi.donation.received",
      moduleId: "woofx3_kofi",
      moduleName: "Ko-fi",
      onByDefault: true,
      identity: { id: "id", login: "name", anonymousWhen: null },
    };

    const longName = toRequest(logged, envelope("kofi.donation.received", { id: "k-1", name: "n".repeat(101) }));
    expect(longName?.platformUserId).toBe("k-1");
    expect(longName?.userName).toBeUndefined();

    const longId = toRequest(logged, envelope("kofi.donation.received", { id: "i".repeat(101), name: "Supporter" }));
    expect(longId).not.toBeNull();
    expect(longId?.platformUserId).toBeUndefined();
    expect(longId?.userName).toBeUndefined();
  });
});

describe("UserEventRecorder", () => {
  test("subscribes to the enabled types and the always-recorded types, and follows the selection", async () => {
    const goal: LoggedEvent = { subject: "goal.reached", moduleId: "woofx3", moduleName: "Module", onByDefault: false };
    const wheel: LoggedEvent = {
      subject: "wheel.landed",
      moduleId: "woofx3",
      moduleName: "Module",
      onByDefault: false,
    };
    const { recorder, nats, change, unsubscribed } = setup(async () => ({}), [goal, wheel], ["goal.reached"]);
    await recorder.start();

    const subjects = () => nats.subscribe.mock.calls.map(([subject]: [string]) => subject);
    expect(subjects()).toEqual(["goal.reached", ...ALWAYS_RECORDED_EVENT_TYPES]);

    await change([goal, wheel], ["wheel.landed"]);
    expect(subjects()).toEqual(["goal.reached", ...ALWAYS_RECORDED_EVENT_TYPES, "wheel.landed"]);
    expect(unsubscribed).toEqual(["goal.reached"]);
  });

  test("records moderation actions whatever the selection, attributed to the chatter, outside analytics", async () => {
    const { recorder, db } = setup(async () => ({}), [], []);
    await recorder.start();
    const subject = MODERATION_SUBJECTS.actionTaken;
    await recorder.handle(
      subject,
      makeMsg(
        subject,
        envelope(subject, { viewer: "v-1", chatterLogin: "viewer_one" }, { source: "connectors.moderation" })
      )
    );
    expect(db.recordUserEvent.mock.calls[0]?.[0]).toMatchObject({
      eventType: subject,
      platformUserId: "v-1",
      userName: "viewer_one",
    });
    expect(ANALYTICS_EVENT_TYPES).not.toContain(subject);
  });

  test("records an analytics type whatever the selection, even with no trigger for it", async () => {
    const { recorder, db } = setup(async () => ({}), [], []);
    await recorder.start();

    await recorder.handle(
      EventType.Follow,
      makeMsg(EventType.Follow, envelope(EventType.Follow, { userId: "1", userName: "One" }))
    );

    expect(db.recordUserEvent).toHaveBeenCalledTimes(1);
    expect(db.recordUserEvent.mock.calls[0]?.[0]).toMatchObject({ platform: "twitch", platformUserId: "1" });
  });

  test("does not record a type once it is turned off or its triggers are gone", async () => {
    const goal: LoggedEvent = { subject: "goal.reached", moduleId: "woofx3", moduleName: "Module", onByDefault: true };
    const { recorder, db, change } = setup(async () => ({}), [goal]);
    await recorder.start();
    const msg = () => makeMsg("goal.reached", envelope("goal.reached", {}, { platform: undefined }));

    await change([goal], []);
    await recorder.handle("goal.reached", msg());
    await change([]);
    await recorder.handle("goal.reached", msg());
    expect(db.recordUserEvent).not.toHaveBeenCalled();

    await change([goal]);
    await recorder.handle("goal.reached", msg());
    expect(db.recordUserEvent.mock.calls[0]?.[0]).toMatchObject({ eventType: "goal.reached", platform: "woofx3" });
  });

  test("retries a failed write with the same event id", async () => {
    let calls = 0;
    const { recorder, db, logger } = setup(async () => {
      calls++;
      if (calls < 3) {
        throw new DbError("recordUserEvent", "unavailable", "db-proxy down");
      }
      return {};
    });
    await recorder.start();

    await recorder.handle(EventType.Follow, makeMsg(EventType.Follow, envelope(EventType.Follow, { userId: "1" })));

    expect(db.recordUserEvent).toHaveBeenCalledTimes(3);
    const ids = db.recordUserEvent.mock.calls.map(([req]: [{ eventId: string }]) => req.eventId);
    expect(ids).toEqual(["ce-1", "ce-1", "ce-1"]);
    expect(logger.error).not.toHaveBeenCalled();
  });

  test("gives up and logs once the retries are spent", async () => {
    const { recorder, db, logger } = setup(async () => {
      throw new DbError("recordUserEvent", "unavailable", "db-proxy down");
    });
    await recorder.start();

    await recorder.handle(EventType.Follow, makeMsg(EventType.Follow, envelope(EventType.Follow, { userId: "1" })));

    expect(db.recordUserEvent).toHaveBeenCalledTimes(3);
    expect(logger.error).toHaveBeenCalledTimes(1);
  });

  test("does not retry a write db-proxy rejected as invalid", async () => {
    const { recorder, db, logger, sleep } = setup(async () => {
      throw new DbError("recordUserEvent", "invalid_argument", "amount must not be negative");
    });
    await recorder.start();

    await recorder.handle(EventType.Follow, makeMsg(EventType.Follow, envelope(EventType.Follow, { userId: "1" })));

    expect(db.recordUserEvent).toHaveBeenCalledTimes(1);
    expect(sleep).not.toHaveBeenCalled();
    expect(logger.error).toHaveBeenCalledTimes(1);
  });
});
