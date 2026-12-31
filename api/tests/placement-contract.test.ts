import { describe, expect, test } from "bun:test";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import {
  type Category,
  type CategoryContract,
  type CategoryId,
  type Entry,
  place,
  type TopicKind,
} from "@woofx3/contracts/placement";
import { CATEGORY_CONTRACT } from "@woofx3/contracts/placement/categories.gen";

const REPO_ROOT = join(import.meta.dir, "../..");

const id = (value: string) => value as CategoryId;

function entry(overrides: Partial<Entry> = {}): Entry {
  return { kind: "trigger", moduleId: "shop", builtIn: false, topic: null, inCategory: false, ...overrides };
}

function category(value: string, kind: TopicKind, byModule: boolean, parent: string | null = null): Category {
  return {
    id: id(value),
    parent: parent === null ? null : id(parent),
    kind,
    byModule,
    label: value,
    title: value,
    question: value,
    phrase: null,
    icon: value,
  };
}

// A layout sharing no category id or depth with the real one, and with a lower
// list limit, so a module is divided into groups sooner.
const OTHER_LAYOUT: CategoryContract = {
  limits: { firstQuestion: 2, question: 3 },
  categories: [
    category("a", "trigger", false),
    category("a.b", "trigger", false, "a"),
    category("a.b.c", "trigger", false, "a.b"),
    category("mods_t", "trigger", true),
    category("mods_t.g", "trigger", true, "mods_t"),
    category("d", "action", false),
    category("mods_a", "action", true),
    category("e", "lookup", false),
    category("mods_l", "lookup", true),
  ],
  topics: CATEGORY_CONTRACT.topics.map((topic, i) => ({
    ...topic,
    category: i % 5 === 0 ? null : id({ trigger: "a.b.c", action: "d", lookup: "e" }[topic.kind]),
    group: topic.kind === "trigger" && i % 2 === 0 ? id("mods_t.g") : null,
  })),
};

// Every topic as a built-in entry, an installed one and an installed one that
// opted in, with the entries that name no usable topic.
const EVERY_ENTRY: Entry[] = [
  ...CATEGORY_CONTRACT.topics.flatMap((topic) => {
    const kind = topic.kind === "trigger" ? "trigger" : "action";
    return [
      entry({ kind, topic: topic.id, moduleId: "core", builtIn: true }),
      entry({ kind, topic: topic.id }),
      entry({ kind, topic: topic.id, moduleId: "lights", inCategory: true }),
    ];
  }),
  entry(),
  entry({ kind: "action", inCategory: true }),
  entry({ topic: "from.a.newer.contract", inCategory: true }),
  entry({ builtIn: true, moduleId: "core" }),
];

describe("place", () => {
  const cases: [string, Entry, TopicKind, string[]][] = [
    ["built in: its topic's category", entry({ builtIn: true, topic: "subscription" }), "trigger", ["viewer.subs"]],
    ["installed: under its module", entry({ topic: "bits.cheered" }), "trigger", ["app.events"]],
    [
      "installed and opted in: both",
      entry({ topic: "bits.cheered", inCategory: true }),
      "trigger",
      ["app.events", "viewer.money"],
    ],
    [
      "opted in, but no category shows the topic",
      entry({ topic: "raid.cancelled", inCategory: true }),
      "trigger",
      ["app.events"],
    ],
    ["no topic", entry({ inCategory: true }), "trigger", ["app.events"]],
    ["an unknown topic", entry({ kind: "action", topic: "new.thing", inCategory: true }), "action", ["app.actions"]],
    ["a topic of the wrong kind", entry({ topic: "chat.send", inCategory: true }), "trigger", ["app.events"]],
    ["an installed lookup", entry({ kind: "action", topic: "points.read" }), "lookup", ["app.lookups"]],
    ["a built-in lookup", entry({ kind: "action", builtIn: true, topic: "timer.read" }), "lookup", ["look.mine"]],
    ["no topic: its event's", entry({ builtIn: true, event: "raid.received" }), "trigger", ["viewer.visits"]],
    [
      "no topic: the closest namespace of its event",
      entry({ inCategory: true, event: "bits.badge_tier.reached" }),
      "trigger",
      ["app.events"],
    ],
    [
      "an event named while installed",
      entry({ builtIn: true, event: "command.*.invoked" }),
      "trigger",
      ["viewer.chats"],
    ],
    [
      "its topic wins over its event",
      entry({ builtIn: true, topic: "stream", event: "raid.received" }),
      "trigger",
      ["stream"],
    ],
    ["a module's own event", entry({ inCategory: true, event: "shop.opened" }), "trigger", ["app.events"]],
    ["an action's event says nothing", entry({ kind: "action", event: "raid.received" }), "action", ["app.actions"]],
    ["built in without a topic: not lost", entry({ builtIn: true }), "trigger", ["app.events"]],
  ];
  test.each(cases)("%s", (_name, given, kind, places) => {
    expect(place([given])).toEqual([{ entry: given, kind, places: places.map(id) }]);
  });

  test("leaves out an entry that is never offered", () => {
    expect(place([entry({ topic: false, inCategory: true, event: "raid.received" })])).toEqual([]);
  });

  test("groups a module's entries only past the limit, counting what it offers of that kind", () => {
    const { question } = CATEGORY_CONTRACT.limits;
    const full = Array.from({ length: question }, () => entry({ topic: "follow.received" }));
    const notCounted = [
      entry({ topic: false }),
      entry({ kind: "action" }),
      entry({ moduleId: "other", topic: "follow.received" }),
    ];

    expect(place([...full, ...notCounted])[0]?.places).toEqual([id("app.events")]);

    const reward = entry({ topic: "reward.redeemed" });
    const crowded = new Map(place([...full, reward, ...notCounted]).map(({ entry, places }) => [entry, places]));
    expect(crowded.get(full[0] as Entry)).toEqual([id("app.events.viewers")]);
    // A topic without a group stays directly under the module.
    expect(crowded.get(reward)).toEqual([id("app.events")]);
    expect(crowded.get(notCounted[2] as Entry)).toEqual([id("app.events")]);
  });

  test("lists entries in the contract's order, whatever order they come in", () => {
    const events = ["stream.ended", "follow.received", "shop.opened", "stream.started", "subscription.gifted"];
    const placed = place(events.map((event) => entry({ event })));

    expect(placed.map((item) => item.entry.event)).toEqual([
      "follow.received",
      "subscription.gifted",
      "stream.ended",
      "stream.started",
      "shop.opened",
    ]);
  });

  test("a platform's module with every event a topic covers is never more than one question's worth at a time", () => {
    const { question } = CATEGORY_CONTRACT.limits;
    const rules = JSON.parse(readFileSync(join(REPO_ROOT, "shared/common/contracts/event-rules.json"), "utf8"));
    const topics = CATEGORY_CONTRACT.topics.map((topic) => topic.id);
    const events: string[] = rules.kinds
      .map((kind: { type: string }) => kind.type)
      .filter((type: string) => topics.some((topic) => type === topic || type.startsWith(`${topic}.`)));
    const placed = place(events.map((event) => entry({ event })));
    const answers = new Map<CategoryId, number>();
    for (const { places } of placed) {
      for (const where of places) {
        answers.set(where, (answers.get(where) ?? 0) + 1);
      }
    }
    const groups = [...answers.keys()].filter((where) => where !== id("app.events"));

    expect(placed).toHaveLength(events.length);
    expect(groups.length).toBeGreaterThan(1);
    expect((answers.get(id("app.events")) ?? 0) + groups.length).toBeLessThanOrEqual(question);
    expect(Math.max(...groups.map((where) => answers.get(where) ?? 0))).toBeLessThanOrEqual(question);
  });
});

describe("the layout can change without its entries", () => {
  test.each([
    ["the real layout", CATEGORY_CONTRACT],
    ["a completely different one", OTHER_LAYOUT],
  ])("every offered entry is reachable in %s", (_name, contract) => {
    const kinds = new Map(contract.categories.map((known) => [known.id, known.kind]));
    const placed = place(EVERY_ENTRY, contract);

    expect(placed.map((item) => item.entry)).toEqual(EVERY_ENTRY);
    for (const { kind, places } of placed) {
      expect(places.length).toBeGreaterThan(0);
      expect(places.every((place) => kinds.get(place) === kind)).toBe(true);
    }
  });

  test("the other layout shares no place with the real one", () => {
    const real = new Set(place(EVERY_ENTRY).flatMap(({ places }) => places));
    const other = place(EVERY_ENTRY, OTHER_LAYOUT).flatMap(({ places }) => places);

    expect(other.filter((where) => real.has(where))).toEqual([]);
  });

  test("moving a topic moves its entries and nothing else", () => {
    const moved: CategoryContract = {
      ...CATEGORY_CONTRACT,
      topics: CATEGORY_CONTRACT.topics.map((topic) =>
        topic.id === "bits.cheered" ? { ...topic, category: id("viewer.visits") } : topic
      ),
    };
    const before = place(EVERY_ENTRY);
    const changed = place(EVERY_ENTRY, moved).filter(
      ({ places }, i) => JSON.stringify(places) !== JSON.stringify(before[i]?.places)
    );

    expect(changed.map((item) => [item.entry.topic, item.entry.moduleId])).toEqual([
      ["bits.cheered", "core"],
      ["bits.cheered", "lights"],
    ]);
  });

  test("giving a topic a category never lists an installed entry that did not ask", () => {
    const everywhere: CategoryContract = {
      ...CATEGORY_CONTRACT,
      topics: CATEGORY_CONTRACT.topics.map((topic) =>
        topic.kind === "trigger" ? { ...topic, category: id("viewer.visits") } : topic
      ),
    };
    const silent = place(EVERY_ENTRY, everywhere).filter((item) => !item.entry.builtIn && !item.entry.inCategory);

    expect(silent.length).toBeGreaterThan(0);
    expect(silent.filter(({ places }) => places.includes(id("viewer.visits")))).toEqual([]);
  });
});

// The generated file holds each topic's category. Code reading it directly
// would place entries by a rule of its own.
test("only place() and this test import the generated categories", () => {
  const importers = ["api", "connectors", "sceneManager", "shared"].flatMap((root) =>
    readdirSync(join(REPO_ROOT, root), { recursive: true, encoding: "utf8" })
      .map((file) => `${root}/${file}`)
      .filter((file) => /\.tsx?$/.test(file) && !file.includes("node_modules"))
      .filter((file) => /from\s+"[^"]*categories\.gen"/.test(readFileSync(join(REPO_ROOT, file), "utf8")))
  );

  expect(importers.sort()).toEqual([
    "api/tests/placement-contract.test.ts",
    "shared/common/contracts/placement/index.ts",
  ]);
});
