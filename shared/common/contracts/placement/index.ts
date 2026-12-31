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
  type CategoryContract,
  type CategoryId,
  type TopCategory,
  type Topic,
  type TopicKind,
} from "./categories.gen";

export type { CategoryContract, CategoryId, TopicKind };

/** A trigger or action row, as its module declared it. */
export interface Entry {
  readonly kind: "trigger" | "action";
  readonly moduleId: string;
  /** True for a module that ships inside the engine. */
  readonly builtIn: boolean;
  /** Null when the manifest names none; false when it is never offered. */
  readonly topic: string | false | null;
  /** The module asks for its entry to be listed outside the module as well. */
  readonly inCategory: boolean;
  /** The event that starts a trigger. */
  readonly event?: string;
  /** The `id` of the {@link ResourceKind} its settings pick one of. */
  readonly resourceKind?: string;
}

/** A kind of thing a person can make, such as a counter. */
export interface ResourceKind {
  readonly id: string;
  readonly label: string;
  readonly icon: string;
}

export interface Category {
  readonly id: CategoryId;
  /** Null on an answer to the first question. */
  readonly parent: CategoryId | null;
  readonly kind: TopicKind;
  /** True on the one that lists the installed modules. */
  readonly byModule: boolean;
  /** What its entries are about: the same in every category for one group. Null on a first answer. */
  readonly group: string | null;
  readonly label: string;
  /** The category inside a sentence. */
  readonly phrase: string;
  readonly icon: string;
}

export interface Placed<E extends Entry> {
  readonly entry: E;
  /** `lookup` for an action whose topic is one. */
  readonly kind: TopicKind;
  /** Every category it is listed in; at least one. */
  readonly places: readonly CategoryId[];
}

export interface Placement<E extends Entry> {
  /** In reading order: every first answer, then the groups in each that hold something. */
  readonly categories: readonly Category[];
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
 * Places every offered entry in a group, and each group in a category.
 *
 * What an entry is about comes from the first of these that says: its topic, the
 * kind of thing its settings pick, the topic its event belongs to. Nothing on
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
  const topics = new Map(contract.topics.map((topic) => [topic.id, topic]));
  const groups: Group[] = [
    ...kinds.map((kind) => ({ ...kind, id: `kind:${kind.id}`, isResourceKind: true })),
    ...contract.groups.map((group) => ({ ...group, isResourceKind: false })),
  ];
  const groupOf = (id: string) => groups.find((group) => group.id === id);
  const fallback = groupOf(contract.fallback);
  if (fallback === undefined) {
    throw new Error(`the category contract has no group ${contract.fallback}`);
  }

  const children = new Map<CategoryId, Category>();
  const childOf = (parent: TopCategory, group: Group): CategoryId => {
    const id = `${parent.id}/${group.id}` as CategoryId;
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
    if (entry.topic === false) {
      return [];
    }
    const named = entry.topic === null ? undefined : topics.get(entry.topic);
    const fits = named?.kind === entry.kind || (named?.kind === "lookup" && entry.kind === "action");
    const topic = fits ? named : undefined;
    const kind = topic?.kind ?? entry.kind;
    const group =
      groupOf(topic?.group ?? "") ??
      groupOf(`kind:${entry.resourceKind}`) ??
      groupOf(eventTopic(entry, topics)?.group ?? "") ??
      fallback;

    const category = (holds: "module" | "resourceKind") => categoryOf(contract, kind, holds);
    const shared = group.isResourceKind
      ? category("resourceKind")
      : contract.categories.find(
          ({ kind: holding, holds }) => holding === kind && Array.isArray(holds) && holds.includes(group.id)
        );
    if (entry.builtIn) {
      return [{ entry, kind, places: [childOf(shared ?? category("resourceKind"), group)] }];
    }
    const own = childOf(category("module"), group);
    return [{ entry, kind, places: entry.inCategory && shared ? [own, childOf(shared, group)] : [own] }];
  });

  const rank = new Map(groups.map((group, at) => [group.id, at]));
  const reading = [...children.values()].sort((a, b) => rankOf(rank, a) - rankOf(rank, b));
  const categories = contract.categories.flatMap(({ holds, ...top }): Category[] => [
    { ...top, parent: null, byModule: holds === "module", group: null },
    ...reading.filter(({ parent }) => parent === top.id),
  ]);
  return { categories, placed };
}

function rankOf(rank: ReadonlyMap<string, number>, { group }: Category): number {
  return rank.get(group ?? "") ?? rank.size;
}

/** A topic is an event's type or a namespace of events, so the closest one says what its trigger is. */
function eventTopic({ kind, event }: Entry, topics: ReadonlyMap<string, Topic>): Topic | undefined {
  if (kind !== "trigger" || event === undefined) {
    return undefined;
  }
  const names = event.split(".");
  for (let length = names.length; length > 0; length--) {
    const topic = topics.get(names.slice(0, length).join("."));
    if (topic?.kind === "trigger") {
      return topic;
    }
  }
  return undefined;
}

function categoryOf(contract: CategoryContract, kind: TopicKind, holds: "module" | "resourceKind"): TopCategory {
  const found = contract.categories.find((category) => category.kind === kind && category.holds === holds);
  if (found === undefined) {
    throw new Error(`the category contract has no ${kind} category by ${holds}`);
  }
  return found;
}
