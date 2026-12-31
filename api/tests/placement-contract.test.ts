import { describe, expect, test } from "bun:test";
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import {
  type CategoryContract,
  type Entry,
  type EntryKind,
  type Placement,
  place,
  type ResourceKind,
  type ShelfId,
} from "@woofx3/contracts/placement";
import { CATEGORY_CONTRACT } from "@woofx3/contracts/placement/categories.gen";

const REPO_ROOT = join(import.meta.dir, "../..");
const readJson = (path: string) => JSON.parse(readFileSync(join(REPO_ROOT, path), "utf8"));

function entry(overrides: Partial<Entry> = {}): Entry {
  return {
    kind: "trigger",
    moduleId: "shop",
    builtIn: false,
    category: null,
    internal: false,
    lookup: false,
    alsoOutsideApp: false,
    ...overrides,
  };
}

const KINDS: ResourceKind[] = [
  { id: "core:counter", label: "Counter", icon: "Tally5" },
  { id: "shop:wheel", label: "Wheel", icon: "Disc" },
];

/** What a person reads on the way to an entry: "An app › Rewards and points". */
function paths<E extends Entry>({ shelves, placed }: Placement<E>): string[][] {
  const pathOf = (id: ShelfId | null): string[] => {
    const at = shelves.find((shelf) => shelf.id === id);
    return at ? [...pathOf(at.parent), at.label] : [];
  };
  return placed.map(({ places }) => places.map((where) => pathOf(where).join(" › ")));
}

const at = (given: Entry) => paths(place([given], KINDS))[0];

// A layout sharing no shelf or group with the real one.
const OTHER_LAYOUT: CategoryContract = {
  limits: { firstQuestion: 3, question: 3 },
  groups: ["x", "y", "z"].map((id) => ({ id, label: id.toUpperCase(), icon: id })),
  fallback: "z",
  shelves: (["trigger", "action", "lookup"] as const).flatMap((kind) =>
    ([["y", "x"], "resourceKind", "module"] as const).map((holds) => ({
      id: `${kind}_${holds}` as ShelfId,
      kind,
      holds,
      label: `${kind} ${holds}`,
      phrase: "?",
      icon: "?",
    }))
  ),
  categories: CATEGORY_CONTRACT.categories.map((category, i) => ({
    ...category,
    group: ["x", "y", "z"][i % 3] as string,
  })),
};

// Every category as a built-in entry, an installed one and an installed one that
// asks to be listed outside its module, with entries that name no usable category.
const EVERY_ENTRY: Entry[] = [
  ...CATEGORY_CONTRACT.categories.flatMap(({ id: category, kinds }) =>
    kinds.flatMap((is) => {
      const named = { kind: is === "trigger" ? is : "action", lookup: is === "lookup", category } as const;
      return [
        entry({ ...named, moduleId: "core", builtIn: true }),
        entry(named),
        entry({ ...named, moduleId: "lights", alsoOutsideApp: true }),
      ];
    })
  ),
  entry(),
  entry({ kind: "action", alsoOutsideApp: true }),
  entry({ category: "from.a.newer.contract", alsoOutsideApp: true }),
  entry({ builtIn: true, moduleId: "core" }),
  entry({ resourceKind: "core:counter" }),
];

describe("place", () => {
  const cases: [string, Entry, string[]][] = [
    [
      "built in: by what it is about",
      entry({ builtIn: true, category: "subscription" }),
      ["A viewer does something › Subs and memberships"],
    ],
    [
      "built in, about something a person made",
      entry({ builtIn: true, resourceKind: "core:counter" }),
      ["Things I made › Counter"],
    ],
    ["installed: under its module", entry({ category: "bits.cheered" }), ["An app › Cheers, tips and donations"]],
    [
      "installed, and asking to be listed outside its module",
      entry({ category: "bits.cheered", alsoOutsideApp: true }),
      ["An app › Cheers, tips and donations", "A viewer does something › Cheers, tips and donations"],
    ],
    ["a kind of thing its own module brings", entry({ resourceKind: "shop:wheel" }), ["An app › Wheel"]],
    [
      "a kind of thing, asking to be listed outside its module",
      entry({ kind: "action", resourceKind: "shop:wheel", alsoOutsideApp: true }),
      ["An app › Wheel", "Things I made › Wheel"],
    ],
    [
      "asking, but its group is only inside modules",
      entry({ category: "ad_break", alsoOutsideApp: true }),
      ["An app › Ads"],
    ],
    ["no category: its event's", entry({ event: "raid.received" }), ["An app › Follows and visits"]],
    ["the closest namespace of its event", entry({ event: "subscription.gifted" }), ["An app › Subs and memberships"]],
    ["an event named while installed", entry({ event: "command.*.invoked" }), ["An app › Chat"]],
    ["its category wins over its event", entry({ category: "stream", event: "raid.received" }), ["An app › My stream"]],
    [
      "what it works on wins over its event",
      entry({ resourceKind: "core:counter", event: "raid.received" }),
      ["An app › Counter"],
    ],
    [
      "a category wins over what it works on",
      entry({ category: "stream", resourceKind: "core:counter" }),
      ["An app › My stream"],
    ],
    [
      "a lookup of something a person made",
      entry({ kind: "action", builtIn: true, lookup: true, resourceKind: "core:counter" }),
      ["Things I made › Counter"],
    ],
    ["a module's own event", entry({ event: "shop.opened", alsoOutsideApp: true }), ["An app › Everything else"]],
    ["an action's event says nothing", entry({ kind: "action", event: "raid.received" }), ["An app › Everything else"]],
    ["an unknown category", entry({ category: "new.thing" }), ["An app › Everything else"]],
    ["a category of the wrong kind", entry({ category: "chat.send" }), ["An app › Everything else"]],
    [
      "a lookup named as an action is",
      entry({ kind: "action", lookup: true, category: "chat.send" }),
      ["An app › Everything else"],
    ],
    ["a kind of thing nobody declares", entry({ resourceKind: "gone:thing" }), ["An app › Everything else"]],
    ["built in and unplaced: not lost", entry({ builtIn: true }), ["Things I made › Everything else"]],
  ];
  test.each(cases)("%s", (_name, given, want) => {
    expect(at(given)).toEqual(want);
  });

  test("one category can be of several kinds, and the entry says which it is", () => {
    const kinds = [true, false].map((lookup) => {
      const { placed, shelves } = place([entry({ kind: "action", category: "points", lookup })], []);
      return [placed[0]?.kind, shelves.find(({ group }) => group !== null)?.label];
    });
    expect(kinds).toEqual([
      ["lookup", "Rewards and points"],
      ["action", "Rewards and points"],
    ]);
  });

  test("leaves out an entry that is never offered", () => {
    const { placed } = place([entry({ internal: true, category: "raid.received", event: "raid.received" })], KINDS);
    expect(placed).toEqual([]);
  });

  test("one group is the same group wherever it is, and only groups that hold something are listed", () => {
    const { shelves } = place([entry({ category: "bits.cheered", alsoOutsideApp: true })], KINDS);
    const groups = shelves.filter(({ parent }) => parent !== null);
    expect(groups.map(({ group }) => group)).toEqual(["money", "money"]);
    expect(new Set(groups.map(({ id }) => id)).size).toBe(2);
  });

  test("lists kinds of thing first, then the contract's groups in order, whatever order entries come in", () => {
    const { shelves } = place(
      [
        entry(),
        entry({ category: "stream" }),
        entry({ category: "subscription" }),
        entry({ resourceKind: "shop:wheel" }),
      ],
      KINDS
    );
    expect(shelves.filter(({ parent }) => parent !== null).map(({ label }) => label)).toEqual([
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
    const { shelves, placed } = place(EVERY_ENTRY, KINDS, contract);
    const kinds = new Map(shelves.map((known) => [known.id, known.kind]));

    expect(placed.map((item) => item.entry)).toEqual(EVERY_ENTRY);
    for (const { kind, places } of placed) {
      expect(places.length).toBeGreaterThan(0);
      expect(places.every((where) => kinds.get(where) === kind)).toBe(true);
    }
  });

  test("moving a category moves its entries and nothing else", () => {
    const moved: CategoryContract = {
      ...CATEGORY_CONTRACT,
      categories: CATEGORY_CONTRACT.categories.map((category) =>
        category.id === "bits.cheered" ? { ...category, group: "visits" } : category
      ),
    };
    const before = paths(place(EVERY_ENTRY, KINDS));
    const after = paths(place(EVERY_ENTRY, KINDS, moved));
    const changed = EVERY_ENTRY.filter((_, i) => String(before[i]) !== String(after[i]));

    expect(changed.map(({ category, moduleId }) => [category, moduleId])).toEqual([
      ["bits.cheered", "core"],
      ["bits.cheered", "shop"],
      ["bits.cheered", "lights"],
    ]);
  });

  test("an installed entry that did not ask is only ever under its module", () => {
    for (const contract of [CATEGORY_CONTRACT, OTHER_LAYOUT]) {
      const { shelves, placed } = place(EVERY_ENTRY, KINDS, contract);
      const inModules = new Set(
        shelves.flatMap(({ id, parent }) => (shelves.some((top) => top.id === parent && top.byModule) ? [id] : []))
      );
      const silent = placed.filter((item) => !item.entry.builtIn && !item.entry.alsoOutsideApp);

      expect(silent.length).toBeGreaterThan(0);
      expect(silent.every(({ places }) => places.every((where) => inModules.has(where)))).toBe(true);
    }
  });
});

interface ManifestRow {
  name: string;
  event?: string;
  category?: string;
  resourceKind?: string;
  internal?: true;
  lookup?: true;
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
      ...entry({ kind, moduleId: manifest.id, builtIn: true }),
      ...row,
    }))
  );
  const placement = place(rows, kinds);
  const tree: Record<EntryKind, Record<string, string[]>> = { trigger: {}, action: {}, lookup: {} };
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

test("a platform's module with every event a category covers fills no group past what one question shows", () => {
  const categories = CATEGORY_CONTRACT.categories.filter(({ kinds }) => kinds.includes("trigger")).map(({ id }) => id);
  const events: string[] = readJson("shared/common/contracts/event-rules.json")
    .kinds.map((kind: { type: string }) => kind.type)
    .filter((type: string) => categories.some((category) => type === category || type.startsWith(`${category}.`)));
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

// The generated file holds each category's group. Code reading it directly would
// place entries by a rule of its own.
test("only place() and this test import the generated categories", () => {
  const listed = Bun.spawnSync(["git", "ls-files", "api", "connectors", "sceneManager", "shared"], { cwd: REPO_ROOT });
  expect(listed.exitCode).toBe(0);
  const importers = listed.stdout
    .toString()
    .split("\n")
    .filter((file) => /\.tsx?$/.test(file) && existsSync(join(REPO_ROOT, file)))
    .filter((file) => /from\s+"[^"]*categories\.gen"/.test(readFileSync(join(REPO_ROOT, file), "utf8")));

  expect(importers.sort()).toEqual([
    "api/tests/placement-contract.test.ts",
    "shared/common/contracts/placement/index.ts",
  ]);
});
