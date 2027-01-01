import { describe, expect, mock, test } from "bun:test";
import type { SharedLogger } from "@woofx3/common/logging";
import type { Trigger } from "@woofx3/db/module_trigger.pb";
import type NATSClient from "@woofx3/nats/src/client";
import type { Msg } from "@woofx3/nats/src/types";
import { buildEventCatalog, EventCatalog } from "../src/event-catalog";

const logger = { info() {}, warn() {}, error() {}, debug() {} } as unknown as SharedLogger;

function trigger(event: string, overrides: Partial<Trigger> = {}): Trigger {
  return {
    id: `t-${event}`,
    name: event,
    description: "",
    event,
    configSchema: "[]",
    allowVariants: false,
    createdByType: "MODULE",
    createdByRef: "woofx3_twitch",
    manifestId: event,
    taxonomy: [],
    emits: "{}",
    transport: "eventbus",
    handler: "",
    sentence: "",
    offer: {
      category: "",
      resourceKind: "",
      internal: false,
      lookup: false,
      alsoOutsideApp: false,
      icon: "",
      label: "",
    },
    ...overrides,
  };
}

function emits(...fields: Record<string, unknown>[]): string {
  return JSON.stringify({ fields });
}

describe("buildEventCatalog", () => {
  test("keeps every eventbus subject and leaves out webhook, chat, shared and wildcard ones", () => {
    const catalog = buildEventCatalog([
      trigger("follow.received"),
      trigger("ad_break.started"),
      trigger("goal.reached", { createdByRef: "woofx3" }),
      trigger("chat.message.posted"),
      trigger("shared.raid.received"),
      trigger("command.*.invoked", { createdByRef: "woofx3" }),
      trigger("subscription.*", { createdByRef: "woofx3" }),
      trigger("webhook.woofx3_kofi.kofi", { transport: "webhook", createdByRef: "woofx3_kofi" }),
      trigger("legacy.event", { transport: "" }),
    ]);

    expect([...catalog.keys()]).toEqual(["ad_break.started", "follow.received", "goal.reached", "legacy.event"]);
    expect(catalog.get("goal.reached")?.moduleId).toBe("woofx3");
  });

  test("reads the one string viewer identity from emits", () => {
    const catalog = buildEventCatalog([
      trigger("bits.cheered", {
        emits: emits(
          { path: "userId", type: "string", identity: "viewer", anonymousWhen: "isAnonymous", displayName: "userName" },
          { path: "isAnonymous", type: "boolean" },
          { path: "userName", type: "string" }
        ),
      }),
      trigger("chatters.seen", { emits: emits({ path: "ids", type: "array", identity: "viewer" }) }),
      trigger("two.viewers", {
        emits: emits(
          { path: "from", type: "string", identity: "viewer" },
          { path: "to", type: "string", identity: "viewer" }
        ),
      }),
    ]);

    expect(catalog.get("bits.cheered")?.identity).toEqual({
      id: "userId",
      anonymousWhen: "isAnonymous",
      login: "userName",
    });
    expect(catalog.get("chatters.seen")?.identity).toBeUndefined();
    expect(catalog.get("two.viewers")?.identity).toBeUndefined();
  });

  test("triggers of one subject that disagree on the viewer attribute it to nobody", () => {
    const catalog = buildEventCatalog([
      trigger("common.event", { createdByRef: "b", emits: emits({ path: "a", type: "string", identity: "viewer" }) }),
      trigger("common.event", { createdByRef: "a", emits: emits({ path: "b", type: "string", identity: "viewer" }) }),
    ]);

    expect(catalog.get("common.event")).toEqual({
      subject: "common.event",
      moduleId: "a",
      moduleName: "a",
      onByDefault: false,
    });
  });

  test("credits an event the engine and a platform's module both declare to the module", () => {
    const viewer = emits({ path: "userId", type: "string", identity: "viewer", displayName: "userName" });
    const catalog = buildEventCatalog(
      [
        trigger("follow.received", { createdByRef: "woofx3", emits: viewer }),
        trigger("follow.received", { createdByRef: "woofx3_twitch", emits: viewer, taxonomy: ["alert.follow"] }),
      ],
      new Map([["woofx3_twitch", "Twitch"]])
    );

    expect(catalog.get("follow.received")).toEqual({
      subject: "follow.received",
      moduleId: "woofx3_twitch",
      moduleName: "Twitch",
      onByDefault: true,
      identity: { id: "userId", login: "userName", anonymousWhen: null },
    });
  });

  test("names an event's module by its display name, else by its id", () => {
    const names = new Map([["woofx3_kofi", "Ko-fi"]]);
    const catalog = buildEventCatalog(
      [
        trigger("kofi.donation.received", { createdByRef: "woofx3_kofi" }),
        trigger("gone.event", { createdByRef: "uninstalled" }),
      ],
      names
    );

    expect(catalog.get("kofi.donation.received")?.moduleName).toBe("Ko-fi");
    expect(catalog.get("gone.event")?.moduleName).toBe("uninstalled");
  });

  test("leaves out the shared-chat events the rules catalogue", () => {
    const catalog = buildEventCatalog([trigger("shared.chat.announcement.posted"), trigger("sharing.started")]);

    expect([...catalog.keys()]).toEqual(["sharing.started"]);
  });

  test("offers a module event the rules do not catalogue, even one named like a shared-chat event", () => {
    const catalog = buildEventCatalog([trigger("shared.something_new"), trigger("goal.reached")]);

    expect([...catalog.keys()]).toEqual(["goal.reached", "shared.something_new"]);
  });

  test("an event is on by default when any of its triggers has an alert taxonomy other than chat or shared", () => {
    const catalog = buildEventCatalog([
      trigger("follow.received", { taxonomy: ["alert.follow"] }),
      trigger("bits.cheered", { taxonomy: ["bits", "alert.cheer.bits"] }),
      trigger("chat.highlighted", { taxonomy: ["alert.chat"] }),
      trigger("chat.first", { taxonomy: ["alert.chat.first"] }),
      trigger("raid.shared", { taxonomy: ["alert.shared.raid"] }),
      trigger("alert.chatter", { taxonomy: ["alert.chatter"] }),
      trigger("wheel.landed", { taxonomy: ["wheel"] }),
      trigger("bare.alert", { taxonomy: ["alert"] }),
      trigger("two.declarations", { createdByRef: "a" }),
      trigger("two.declarations", { createdByRef: "b", taxonomy: ["alert.custom"] }),
    ]);

    const onByDefault = [...catalog.values()].filter((event) => event.onByDefault).map((event) => event.subject);
    expect(onByDefault).toEqual(["alert.chatter", "bits.cheered", "follow.received", "two.declarations"]);
  });
});

function fakeBus() {
  const handlers = new Map<string, (msg: Msg) => void>();
  const nats = {
    async subscribe(subject: string, handler: (msg: Msg) => void) {
      handlers.set(subject, handler);
      return { unsubscribe() {} };
    },
  } as unknown as NATSClient;
  return { nats, handlers };
}

describe("EventCatalog", () => {
  test("re-reads the triggers on a trigger change and tells its listeners", async () => {
    let triggers: Trigger[] = [];
    const db = { listTriggers: mock(async () => triggers), listModules: mock(async () => []) };
    const { nats, handlers } = fakeBus();
    const catalog = new EventCatalog(nats, db, logger, { settleMs: 1 });
    const seen: string[][] = [];
    catalog.onChange((events) => {
      seen.push([...events.keys()]);
    });

    await catalog.start();
    expect(catalog.events.size).toBe(0);
    expect(seen).toEqual([]);

    triggers = [trigger("follow.received")];
    handlers.get("db.module_trigger.>")?.({} as Msg);
    handlers.get("db.module_trigger.>")?.({} as Msg);
    await Bun.sleep(20);
    catalog.stop();

    expect(seen).toEqual([["follow.received"]]);
    // The burst of two changes cost one read after the first.
    expect(db.listTriggers).toHaveBeenCalledTimes(2);
  });

  test("retries a failed read until the db answers", async () => {
    let calls = 0;
    const db = {
      listTriggers: mock(async () => {
        calls++;
        if (calls < 3) {
          throw new Error("db-proxy down");
        }
        return [trigger("follow.received")];
      }),
      listModules: mock(async () => []),
    };
    const catalog = new EventCatalog(fakeBus().nats, db, logger, { minBackoffMs: 1, maxBackoffMs: 2 });

    await catalog.start();
    await Bun.sleep(30);
    catalog.stop();

    expect(calls).toBe(3);
    expect([...catalog.events.keys()]).toEqual(["follow.received"]);
  });

  test("reads asked for during a read fold into one more", async () => {
    let release: () => void = () => {};
    const db = {
      listTriggers: mock(
        () =>
          new Promise<Trigger[]>((resolve) => {
            release = () => resolve([]);
          })
      ),
      listModules: mock(async () => []),
    };
    const catalog = new EventCatalog(fakeBus().nats, db, logger);

    const first = catalog.reload();
    const second = catalog.reload();
    const third = catalog.reload();
    release();
    await Bun.sleep(1);
    release();
    await Promise.all([first, second, third]);

    expect(db.listTriggers).toHaveBeenCalledTimes(2);
  });
});
