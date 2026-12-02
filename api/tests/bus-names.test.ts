import { describe, expect, mock, test } from "bun:test";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join } from "node:path";
import type { SharedLogger } from "@woofx3/common/logging";
import type { Trigger } from "@woofx3/db/module_trigger.pb";
import type NATSClient from "@woofx3/nats/src/client";
import type { Msg } from "@woofx3/nats/src/types";
import { Api, type ApiOptions } from "../src/api";
import { busSubject } from "../src/bus-subject";
import { buildEventCatalog, SubjectSubscriptions } from "../src/event-catalog";
import { readEventLogSelection } from "../src/event-log-selection";

const logger = { info() {}, warn() {}, error() {}, debug() {} } as unknown as SharedLogger;
const SRC = join(import.meta.dir, "..", "src");

function trigger(event: string): Trigger {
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
  };
}

function sourceFiles(dir: string): string[] {
  return readdirSync(dir).flatMap((name) => {
    const path = join(dir, name);
    return statSync(path).isDirectory() ? sourceFiles(path) : path.endsWith(".ts") ? [path] : [];
  });
}

describe("busSubject", () => {
  test.each([
    ["channel.follow", "follow.received"],
    ["follow.received", "follow.received"],
    ["stream.online", "stream.started"],
    ["workflow.health.snapshot", "workflow.health.reported"],
    ["acme.thing.happened", "acme.thing.happened"],
    ["module.storage.*.changed", "module.storage.*.changed"],
    ["db.module.trigger.>", "db.module_trigger.>"],
  ])("%s is carried as %s", (name, bus) => {
    expect(busSubject(name)).toBe(bus);
  });

  test("an outbox pattern becomes the scopeless canonical subject", () => {
    const patterns = new Set<string>();
    for (const file of sourceFiles(SRC)) {
      for (const match of readFileSync(file, "utf8").matchAll(/"(db\.[a-z_.]+\.\*)"/g)) {
        patterns.add(match[1] as string);
      }
    }
    expect(patterns.size).toBeGreaterThan(20);
    for (const pattern of patterns) {
      expect(busSubject(pattern)).toMatch(/^db\.[a-z_]+\.[a-z_]+$/);
    }
    expect(busSubject("db.module.resource.instance.created.*")).toBe("db.module_resource_instance.created");
  });
});

describe("every subscription follows the era's spelling", () => {
  // Request handlers for commands, and the catalog's own wildcard, are not event subscriptions.
  const DIRECT = new Set([
    "application.ts",
    "event-catalog.ts",
    "relay-dashboard-edge.ts",
    "shoutout-queue.ts",
    "twitch-token-source.ts",
  ]);

  test("no source file subscribes to a bus subject without busSubject", () => {
    const offenders = sourceFiles(SRC)
      .filter((file) => !DIRECT.has(file.slice(SRC.length + 1)) && !file.endsWith("bus-subject.ts"))
      .filter((file) => /\bnats\w*\.subscribe\(/.test(readFileSync(file, "utf8")));
    expect(offenders).toEqual([]);
  });
});

describe("the catalog", () => {
  test("keys an event by its canonical name whichever spelling its triggers use", () => {
    const catalog = buildEventCatalog([trigger("channel.follow"), trigger("follow.received")]);

    expect([...catalog.keys()]).toEqual(["follow.received"]);
    expect(catalog.get("follow.received")?.subject).toBe("follow.received");
  });

  test("leaves out chat and shared-chat events in either spelling", () => {
    const catalog = buildEventCatalog([
      trigger("user.message"),
      trigger("chat.message.posted"),
      trigger("channel.sharedRaid"),
      trigger("shared.raid.received"),
    ]);

    expect([...catalog.keys()]).toEqual([]);
  });

  test("subscriptions bind the bus spelling and deliver the canonical name once", async () => {
    const bound: string[] = [];
    const nats = {
      async subscribe(subject: string, _handler: (msg: Msg) => void) {
        bound.push(subject);
        return { unsubscribe() {} };
      },
    } as unknown as NATSClient;
    const subscriptions = new SubjectSubscriptions(nats, () => {}, logger, "test");

    await subscriptions.sync(["channel.follow", "follow.received", "goal.reached"]);

    expect(bound).toEqual(["follow.received", "goal.reached"]);
    expect(subscriptions.subjects).toEqual(["follow.received", "goal.reached"]);
  });
});

describe("the event log selection", () => {
  test("reads either spelling as the canonical name and drops the duplicate", () => {
    expect(
      readEventLogSelection({ shown: ["channel.follow", "follow.received", "goal.reached"], hidden: ["user.message"] })
    ).toEqual({
      shown: ["follow.received", "goal.reached"],
      hidden: ["chat.message.posted"],
    });
  });
});

describe("test-fire", () => {
  function makeApi() {
    const published: { subject: string; type: string }[] = [];
    const nats = {
      publish: mock(async (subject: string, payload: Uint8Array) => {
        published.push({ subject, type: JSON.parse(new TextDecoder().decode(payload)).type });
      }),
    } as unknown as ApiOptions["nats"];
    const api = new Api({
      db: {} as ApiOptions["db"],
      nats,
      functions: null,
      barkloaderUrl: "http://barkloader.local",
      barkloaderKey: "test-barkloader-key-0123456789abcdef",
      sceneManagerUrl: "http://scene.test",
      apiUrl: "http://api.test",
      logger,
      version: "1.4.0",
    });
    return { api, published };
  }

  test.each([
    "channel.follow",
    "follow.received",
  ])("a simulated %s goes out under the bus name of this era", async (type) => {
    const { api, published } = makeApi();
    await api.simulateTwitchEvent(type, { userName: "alice" });

    expect(published).toEqual([{ subject: "follow.received", type: "follow.received" }]);
  });
});
