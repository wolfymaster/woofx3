import { describe, expect, test } from "bun:test";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import {
  type CategoryContract,
  type CategoryId,
  type Entry,
  type Placement,
  place,
  type ResourceKind,
  type TopicKind,
} from "@woofx3/contracts/placement";
import { CATEGORY_CONTRACT } from "@woofx3/contracts/placement/categories.gen";

const REPO_ROOT = join(import.meta.dir, "../..");
const readJson = (path: string) => JSON.parse(readFileSync(join(REPO_ROOT, path), "utf8"));

function entry(overrides: Partial<Entry> = {}): Entry {
  return { kind: "trigger", moduleId: "shop", builtIn: false, topic: null, inCategory: false, ...overrides };
}

const KINDS: ResourceKind[] = [
  { id: "core:counter", label: "Counter", icon: "Tally5" },
  { id: "shop:wheel", label: "Wheel", icon: "Disc" },
];

/** What a person reads on the way to an entry: "An app › Rewards and points". */
function paths<E extends Entry>({ categories, placed }: Placement<E>): string[][] {
  const pathOf = (id: CategoryId | null): string[] => {
    const at = categories.find((category) => category.id === id);
    return at ? [...pathOf(at.parent), at.label] : [];
  };
  return placed.map(({ places }) => places.map((where) => pathOf(where).join(" › ")));
}

const at = (given: Entry) => paths(place([given], KINDS))[0];

// A layout sharing no category or group with the real one.
const OTHER_LAYOUT: CategoryContract = {
  limits: { firstQuestion: 3, question: 3 },
  groups: ["x", "y", "z"].map((id) => ({ id, label: id.toUpperCase(), icon: id })),
  fallback: "z",
  categories: (["trigger", "action", "lookup"] as const).flatMap((kind) =>
    ([["y", "x"], "resourceKind", "module"] as const).map((holds) => ({
      id: `${kind}_${holds}` as CategoryId,
      kind,
      holds,
      label: `${kind} ${holds}`,
      phrase: "?",
      icon: "?",
    }))
  ),
  topics: CATEGORY_CONTRACT.topics.map((topic, i) => ({ ...topic, group: [null, "x", "y", "z"][i % 4] ?? null })),
};

// Every topic as a built-in entry, an installed one and an installed one that
// asks to be listed outside its module, with entries that name no usable topic.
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
  entry({ resourceKind: "core:counter" }),
];

describe("place", () => {
  const cases: [string, Entry, string[]][] = [
    [
      "built in: by what it is about",
      entry({ builtIn: true, topic: "subscription" }),
      ["A viewer does something › Subs and memberships"],
    ],
    [
      "built in, about something a person made",
      entry({ builtIn: true, resourceKind: "core:counter" }),
      ["Things I made › Counter"],
    ],
    ["installed: under its module", entry({ topic: "bits.cheered" }), ["An app › Cheers, tips and donations"]],
    [
      "installed, and asking to be listed outside its module",
      entry({ topic: "bits.cheered", inCategory: true }),
      ["An app › Cheers, tips and donations", "A viewer does something › Cheers, tips and donations"],
    ],
    ["a kind of thing its own module brings", entry({ resourceKind: "shop:wheel" }), ["An app › Wheel"]],
    [
      "a kind of thing, asking to be listed outside its module",
      entry({ kind: "action", resourceKind: "shop:wheel", inCategory: true }),
      ["An app › Wheel", "Things I made › Wheel"],
    ],
    ["asking, but its group is only inside modules", entry({ topic: "ad_break", inCategory: true }), ["An app › Ads"]],
    ["no topic: its event's", entry({ event: "raid.received" }), ["An app › Follows and visits"]],
    ["the closest namespace of its event", entry({ event: "subscription.gifted" }), ["An app › Subs and memberships"]],
    ["an event named while installed", entry({ event: "command.*.invoked" }), ["An app › Chat"]],
    ["its topic wins over its event", entry({ topic: "stream", event: "raid.received" }), ["An app › My stream"]],
    [
      "what it works on wins over its event",
      entry({ resourceKind: "core:counter", event: "raid.received" }),
      ["An app › Counter"],
    ],
    [
      "a topic wins over what it works on",
      entry({ topic: "stream", resourceKind: "core:counter" }),
      ["An app › My stream"],
    ],
    [
      "a lookup of something a person made",
      entry({ kind: "action", builtIn: true, topic: "timer.read", resourceKind: "core:counter" }),
      ["Things I made › Counter"],
    ],
    ["a module's own event", entry({ event: "shop.opened", inCategory: true }), ["An app › Everything else"]],
    ["an action's event says nothing", entry({ kind: "action", event: "raid.received" }), ["An app › Everything else"]],
    ["an unknown topic", entry({ topic: "new.thing" }), ["An app › Everything else"]],
    ["a topic of the wrong kind", entry({ topic: "chat.send" }), ["An app › Everything else"]],
    ["a kind of thing nobody declares", entry({ resourceKind: "gone:thing" }), ["An app › Everything else"]],
    ["built in and unplaced: not lost", entry({ builtIn: true }), ["Things I made › Everything else"]],
  ];
  test.each(cases)("%s", (_name, given, want) => {
    expect(at(given)).toEqual(want);
  });

  test("an action whose topic is a lookup is one", () => {
    const kinds = ["points.read", "chat.send"].map(
      (topic) => place([entry({ kind: "action", topic })], []).placed[0]?.kind
    );
    expect(kinds).toEqual(["lookup", "action"]);
  });

  test("leaves out an entry that is never offered", () => {
    const { placed } = place([entry({ topic: false, inCategory: true, event: "raid.received" })], KINDS);
    expect(placed).toEqual([]);
  });

  test("one group is the same group wherever it is, and only groups that hold something are listed", () => {
    const { categories } = place([entry({ topic: "bits.cheered", inCategory: true })], KINDS);
    const groups = categories.filter(({ parent }) => parent !== null);
    expect(groups.map(({ group }) => group)).toEqual(["money", "money"]);
    expect(new Set(groups.map(({ id }) => id)).size).toBe(2);
  });

  test("lists kinds of thing first, then the contract's groups in order, whatever order entries come in", () => {
    const { categories } = place(
      [entry(), entry({ topic: "stream" }), entry({ topic: "subscription" }), entry({ resourceKind: "shop:wheel" })],
      KINDS
    );
    expect(categories.filter(({ parent }) => parent !== null).map(({ label }) => label)).toEqual([
      "Wheel",
      "Subs and memberships",
      "My stream",
      "Everything else",
    ]);
  });
});

describe("the layout can change without its entries", () => {
  test.each([
    ["the real layout", CATEGORY_CONTRACT],
    ["a completely different one", OTHER_LAYOUT],
  ])("every offered entry is reachable in %s", (_name, contract) => {
    const { categories, placed } = place(EVERY_ENTRY, KINDS, contract);
    const kinds = new Map(categories.map((known) => [known.id, known.kind]));

    expect(placed.map((item) => item.entry)).toEqual(EVERY_ENTRY);
    for (const { kind, places } of placed) {
      expect(places.length).toBeGreaterThan(0);
      expect(places.every((where) => kinds.get(where) === kind)).toBe(true);
    }
  });

  test("moving a topic moves its entries and nothing else", () => {
    const moved: CategoryContract = {
      ...CATEGORY_CONTRACT,
      topics: CATEGORY_CONTRACT.topics.map((topic) =>
        topic.id === "bits.cheered" ? { ...topic, group: "visits" } : topic
      ),
    };
    const before = paths(place(EVERY_ENTRY, KINDS));
    const after = paths(place(EVERY_ENTRY, KINDS, moved));
    const changed = EVERY_ENTRY.filter((_, i) => String(before[i]) !== String(after[i]));

    expect(changed.map(({ topic, moduleId }) => [topic, moduleId])).toEqual([
      ["bits.cheered", "core"],
      ["bits.cheered", "shop"],
      ["bits.cheered", "lights"],
    ]);
  });

  test("an installed entry that did not ask is only ever under its module", () => {
    for (const contract of [CATEGORY_CONTRACT, OTHER_LAYOUT]) {
      const { categories, placed } = place(EVERY_ENTRY, KINDS, contract);
      const inModules = new Set(
        categories.flatMap(({ id, parent }) =>
          categories.some((top) => top.id === parent && top.byModule) ? [id] : []
        )
      );
      const silent = placed.filter((item) => !item.entry.builtIn && !item.entry.inCategory);

      expect(silent.length).toBeGreaterThan(0);
      expect(silent.every(({ places }) => places.every((where) => inModules.has(where)))).toBe(true);
    }
  });
});

interface ManifestRow {
  name: string;
  event?: string;
  topic?: string | false;
  schema?: { type?: string; kind?: string; resourceKind?: string }[];
}

// The whole tree a person walks: a change to it has to be made here too.
test("every built-in trigger, action and lookup has its place", () => {
  const manifest = readJson("modules/woofx3/manifest.json");
  const kinds: ResourceKind[] = manifest.resources.map((made: { kind: string; name: string; icon: string }) => ({
    id: made.kind,
    label: made.name,
    icon: made.icon,
  }));
  const rows = (["trigger", "action"] as const).flatMap((kind) =>
    (manifest[`${kind}s`] as ManifestRow[]).map((row) => ({
      ...entry({ kind, moduleId: manifest.id, builtIn: true, topic: row.topic ?? null }),
      name: row.name,
      event: row.event,
      resourceKind: row.schema?.find((field) => field.type === "resource_ref")?.resourceKind,
    }))
  );
  const placement = place(rows, kinds);
  const tree: Record<TopicKind, Record<string, string[]>> = { trigger: {}, action: {}, lookup: {} };
  placement.placed.forEach(({ entry: row, kind }, i) => {
    const [where] = paths(placement)[i] as [string];
    tree[kind][where] = [...(tree[kind][where] ?? []), row.name];
  });

  expect(tree).toEqual({
    trigger: {
      "A viewer does something › Follows and visits": ["Someone follows"],
      "A viewer does something › Subs and memberships": [
        "Someone subscribes on any platform",
        "A new sub",
        "Someone gifts subs",
        "Someone resubscribes",
      ],
      "A viewer does something › Chat": ["Chat command", "Someone sends a chat message"],
      "A viewer does something › Rewards and points": ["Someone redeems a reward"],
      "My stream › My stream": ["You go live", "You go offline"],
      "Things I made › Counter": ["Counter changed", "Counter goal reached"],
      "Things I made › Timer": ["Timer started", "Timer paused", "Timer ended"],
      "Things I made › Queue": ["Added to queue", "Next in queue"],
      "Things I made › Schedule": ["Schedule runs"],
      "Things I made › Form": ["Form submitted"],
    },
    action: {
      "On screen › On screen": ["Alert", "Set widget visibility"],
      "Chat › Chat": ["Run command", "Send chat message", "Send announcement", "Pin message"],
      "Things I made › Counter": ["Increment counter", "Decrement counter", "Set counter", "Reset counter"],
      "Things I made › Timer": ["Start timer", "Pause timer", "Reset timer", "Add time to timer", "Set timer"],
      "Things I made › Queue": [
        "Add to queue",
        "Take next from queue",
        "Remove from queue",
        "Clear queue",
        "Move to another queue",
      ],
      "Things I made › Schedule": ["Start schedule", "Stop schedule"],
      "Things I made › Database": ["Add a row", "Change a row"],
    },
    lookup: {
      "About a viewer › About a viewer": ["Look up a viewer"],
      "Things I made › Timer": ["Read timer"],
      "Things I made › Schedule": ["Read schedule"],
      "Things I made › Database": ["Read a row"],
    },
  });
});

test("a platform's module with every event a topic covers fills no group past what one question shows", () => {
  const topics = CATEGORY_CONTRACT.topics.filter(({ kind }) => kind === "trigger").map(({ id }) => id);
  const events: string[] = readJson("shared/common/contracts/event-rules.json")
    .kinds.map((kind: { type: string }) => kind.type)
    .filter((type: string) => topics.some((topic) => type === topic || type.startsWith(`${topic}.`)));
  const counts = new Map<string, number>();
  for (const [where = ""] of paths(
    place(
      events.map((event) => entry({ event })),
      KINDS
    )
  )) {
    counts.set(where, (counts.get(where) ?? 0) + 1);
  }

  expect(events.length).toBeGreaterThan(CATEGORY_CONTRACT.limits.question);
  expect(counts.has("An app › Everything else")).toBe(false);
  expect(Math.max(...counts.values())).toBeLessThanOrEqual(CATEGORY_CONTRACT.limits.question);
});

// The generated file holds each topic's group. Code reading it directly would
// place entries by a rule of its own.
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
