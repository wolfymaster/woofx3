/**
 * Where a trigger, action or lookup is offered.
 *
 * An entry says what it is; `categories.json` alone says where that goes, and
 * `place` alone reads it. Placement is worked out when shown and never stored,
 * so a new layout needs no migration, reinstall or resync. See
 * docs/contracts/categories.md.
 */
import {
  CATEGORY_CONTRACT,
  type Category,
  type CategoryContract,
  type EntryKind,
  type ShelfId,
  type TopShelf,
} from "./categories.gen";

export type { CategoryContract, EntryKind, ShelfId };

/** A trigger or action row, as its module declared it. */
export interface Entry {
  readonly kind: "trigger" | "action";
  readonly moduleId: string;
  /** True for a module that ships inside the engine. */
  readonly builtIn: boolean;
  /** Null when the manifest names none. */
  readonly category: string | null;
  /** Never offered. */
  readonly internal: boolean;
  /** The action reads something for the steps after it. */
  readonly lookup: boolean;
  /** The module asks for its entry to be listed outside the module as well. */
  readonly alsoOutsideApp: boolean;
  /** The event that starts a trigger. */
  readonly event?: string;
  /** The `id` of the {@link ResourceKind} it works on: the one it names, else the one its settings pick. */
  readonly resourceKind?: string;
}

/** A kind of thing a person can make, such as a counter. */
export interface ResourceKind {
  readonly id: string;
  readonly label: string;
  readonly icon: string;
}

export interface Shelf {
  readonly id: ShelfId;
  /** Null on an answer to the first question. */
  readonly parent: ShelfId | null;
  readonly kind: EntryKind;
  /** True on the one that lists the installed modules. */
  readonly byModule: boolean;
  /** What its entries are about: the same on every shelf for one group. Null on a first answer. */
  readonly group: string | null;
  readonly label: string;
  /** The shelf inside a sentence. */
  readonly phrase: string;
  readonly icon: string;
}

export interface Placed<E extends Entry> {
  readonly entry: E;
  /** `lookup` for an action that is one. */
  readonly kind: EntryKind;
  /** Every shelf it is listed on; at least one. */
  readonly places: readonly ShelfId[];
}

export interface Placement<E extends Entry> {
  /** In reading order: every first answer, then the groups in each that hold something. */
  readonly shelves: readonly Shelf[];
  readonly placed: readonly Placed<E>[];
}

/** The most answers one question shows. */
export const QUESTION_LIMIT = CATEGORY_CONTRACT.limits.question;

interface Group {
  readonly id: string;
  readonly label: string;
  readonly icon: string;
  readonly isResourceKind: boolean;
}

/**
 * Places every offered entry in a group, and each group on a shelf.
 *
 * What an entry is about comes from the first of these that says: its category, the
 * kind of thing it works on, the category its event belongs to. Nothing on
 * offer is ever lost: the rest is in the contract's fallback group.
 *
 * A built-in entry is found by what it is about. An installed one is found under
 * its module, divided into the same groups, and outside it only when it asks.
 */
export function place<E extends Entry>(
  entries: readonly E[],
  kinds: readonly ResourceKind[],
  contract: CategoryContract = CATEGORY_CONTRACT
): Placement<E> {
  const categories = new Map(contract.categories.map((category) => [category.id, category]));
  const groups: Group[] = [
    ...kinds.map((kind) => ({ ...kind, id: `kind:${kind.id}`, isResourceKind: true })),
    ...contract.groups.map((group) => ({ ...group, isResourceKind: false })),
  ];
  const groupOf = (id: string) => groups.find((group) => group.id === id);
  const fallback = groupOf(contract.fallback);
  if (fallback === undefined) {
    throw new Error(`the category contract has no group ${contract.fallback}`);
  }

  const children = new Map<ShelfId, Shelf>();
  const childOf = (parent: TopShelf, group: Group): ShelfId => {
    const id = `${parent.id}/${group.id}` as ShelfId;
    children.set(id, {
      id,
      parent: parent.id,
      kind: parent.kind,
      byModule: false,
      group: group.id,
      label: group.label,
      phrase: parent.phrase,
      icon: group.icon,
    });
    return id;
  };

  const placed = entries.flatMap((entry): Placed<E>[] => {
    if (entry.internal) {
      return [];
    }
    const kind = entry.kind === "action" && entry.lookup ? "lookup" : entry.kind;
    const named = categories.get(entry.category ?? "");
    const category = named?.kinds.includes(kind) ? named : undefined;
    const group =
      groupOf(category?.group ?? "") ??
      groupOf(`kind:${entry.resourceKind}`) ??
      groupOf(eventCategory(entry, categories)?.group ?? "") ??
      fallback;

    const shelf = (holds: "module" | "resourceKind") => shelfOf(contract, kind, holds);
    const shared = group.isResourceKind
      ? shelf("resourceKind")
      : contract.shelves.find(
          ({ kind: holding, holds }) => holding === kind && Array.isArray(holds) && holds.includes(group.id)
        );
    if (entry.builtIn) {
      return [{ entry, kind, places: [childOf(shared ?? shelf("resourceKind"), group)] }];
    }
    const own = childOf(shelf("module"), group);
    return [{ entry, kind, places: entry.alsoOutsideApp && shared ? [own, childOf(shared, group)] : [own] }];
  });

  const rank = new Map(groups.map((group, at) => [group.id, at]));
  const reading = [...children.values()].sort((a, b) => rankOf(rank, a) - rankOf(rank, b));
  const shelves = contract.shelves.flatMap(({ holds, ...top }): Shelf[] => [
    { ...top, parent: null, byModule: holds === "module", group: null },
    ...reading.filter(({ parent }) => parent === top.id),
  ]);
  return { shelves, placed };
}

function rankOf(rank: ReadonlyMap<string, number>, { group }: Shelf): number {
  return rank.get(group ?? "") ?? rank.size;
}

/** A category is an event's type or a namespace of events, so the closest one says what its trigger is. */
function eventCategory({ kind, event }: Entry, categories: ReadonlyMap<string, Category>): Category | undefined {
  if (kind !== "trigger" || event === undefined) {
    return undefined;
  }
  const names = event.split(".");
  for (let length = names.length; length > 0; length--) {
    const category = categories.get(names.slice(0, length).join("."));
    if (category?.kinds.includes("trigger")) {
      return category;
    }
  }
  return undefined;
}

function shelfOf(contract: CategoryContract, kind: EntryKind, holds: "module" | "resourceKind"): TopShelf {
  const found = contract.shelves.find((shelf) => shelf.kind === kind && shelf.holds === holds);
  if (found === undefined) {
    throw new Error(`the category contract has no ${kind} shelf by ${holds}`);
  }
  return found;
}
