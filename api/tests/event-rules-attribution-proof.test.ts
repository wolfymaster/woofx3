import { describe, expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { alwaysLogged, Catalog, classify, emitsActor, metric, staticTypes } from "@woofx3/contracts/eventrules";
import type { Trigger } from "@woofx3/db/module_trigger.pb";
import { buildEventCatalog } from "../src/event-catalog";
import { ALWAYS_RECORDED_EVENT_TYPES, ANALYTICS_EVENT_TYPES, toRequest } from "../src/user-event-recorder";

const RULES = Catalog.static();

/** Every payload field a static kind's actor or amount reads, set, so each kind finds its own. */
const FULL = {
  userId: "1001",
  userName: "fan",
  amount: 100,
  isAnonymous: false,
  fromBroadcasterUserId: "2002",
  fromBroadcasterUserName: "raider",
  viewers: 42,
  rewardCost: 500,
  gifterId: "3003",
  gifterName: "gifter",
  chatterId: "4004",
  chatterName: "chatter",
  chatterIsAnonymous: false,
  viewer: "5005",
  chatterLogin: "chatter_login",
};

const PAYLOADS: Record<string, Record<string, unknown>> = {
  full: FULL,
  anonymous: { ...FULL, isAnonymous: true, chatterIsAnonymous: true },
  "no names": { userId: "1001", fromBroadcasterUserId: "2002", gifterId: "3003", chatterId: "4004", viewer: "5005" },
  "bad amounts": { ...FULL, amount: -1, viewers: 1.5, rewardCost: "500" },
  empty: {},
};

function envelope(type: string, data: Record<string, unknown>) {
  return { id: "ce-1", source: "twitch", type, platform: "twitch", time: "2026-09-27T20:00:00.000Z", data };
}

describe("the event rules agree with the recorder's attribution", () => {
  test("the analytics types are the metric types", () => {
    expect([...ANALYTICS_EVENT_TYPES].sort()).toEqual(staticTypes(metric).sort());
  });

  test("the always-recorded types are the always-logged types", () => {
    expect([...ALWAYS_RECORDED_EVENT_TYPES].sort()).toEqual(staticTypes(alwaysLogged).sort());
  });

  for (const type of ALWAYS_RECORDED_EVENT_TYPES) {
    for (const [name, data] of Object.entries(PAYLOADS)) {
      test(`${type}, ${name} payload`, () => {
        const request = toRequest(
          { subject: type, moduleId: "woofx3_twitch", onByDefault: true },
          envelope(type, data)
        );
        const facts = classify(RULES, envelope(type, data));
        if (!facts.ok) {
          throw new Error(facts.error.message);
        }
        expect({
          platformUserId: request?.platformUserId ?? null,
          userName: request?.userName ?? null,
          amount: request?.amount === undefined ? null : Number(request.amount),
        }).toEqual({
          platformUserId: facts.value.actor?.id ?? null,
          userName: facts.value.actor?.login ?? null,
          amount: facts.value.amount,
        });
      });
    }
  }
});

describe("the event rules agree with the catalog's viewer identity", () => {
  const vectors = JSON.parse(
    readFileSync(join(import.meta.dir, "../../shared/common/contracts/testdata/event-rules/declare.json"), "utf8")
  ) as { emits: { name: string; emits: string; error?: string }[] };

  for (const c of vectors.emits) {
    test(c.name, () => {
      const trigger = {
        event: "module.store.order",
        transport: "",
        createdByRef: "store",
        taxonomy: [],
        emits: c.emits,
      } as unknown as Trigger;
      const identity = buildEventCatalog([trigger]).get("module.store.order")?.identity;
      const read = emitsActor(c.emits);
      const actor = read.ok ? read.value.actor : null;
      expect({
        path: identity?.path ?? null,
        displayName: identity?.displayName ?? null,
        anonymousWhen: identity?.anonymousWhen ?? null,
      }).toEqual({
        path: actor?.id ?? null,
        displayName: actor?.login ?? null,
        anonymousWhen: actor?.anonymousWhen ?? null,
      });
    });
  }
});
