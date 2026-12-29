/**
 * Where a trigger, action or lookup is offered.
 *
 * An entry says what it is (`topic`). `categories.json` alone says where that
 * goes, and `place` alone reads it. Placement is worked out when shown and
 * never stored, so a new layout needs no migration, reinstall or resync. See
 * docs/contracts/categories.md.
 */
import {
  CATEGORY_CONTRACT,
  type Category,
  type CategoryContract,
  type CategoryId,
  type TopicKind,
} from "./categories.gen";

export type { Category, CategoryContract, CategoryId, TopicKind };

/** A trigger or action row, as its module declared it. */
export interface Entry {
  readonly kind: "trigger" | "action";
  readonly moduleId: string;
  /** True for a module that ships inside the engine. */
  readonly builtIn: boolean;
  /** Null when the manifest names none; false when it is never offered. */
  readonly topic: string | false | null;
  /** The module asks for its topic's shared category as well. */
  readonly inCategory: boolean;
}

export interface Placed<E extends Entry> {
  readonly entry: E;
  /** `lookup` for an action whose topic is one. */
  readonly kind: TopicKind;
  /** Every category it is listed in; at least one. */
  readonly places: readonly CategoryId[];
}

/** The categories to draw: their order, words, icons and parents. */
export const CATEGORIES: readonly Category[] = CATEGORY_CONTRACT.categories;

/**
 * Places every offered entry. It takes a catalog's whole list, because a
 * module's entries are divided into groups only when it has too many of one
 * kind to show at once.
 *
 * - Built in: its topic's category.
 * - Installed: under its module, and in its topic's category only when the
 *   module asked for that.
 * - No topic, one this version does not know, or one without a category: under
 *   its module, so nothing on offer is ever lost.
 * - Topic `false`: left out.
 */
export function place<E extends Entry>(
  entries: readonly E[],
  contract: CategoryContract = CATEGORY_CONTRACT
): Placed<E>[] {
  const topics = new Map(contract.topics.map((topic) => [topic.id, topic]));
  const offered = entries.flatMap((entry) => {
    if (entry.topic === false) {
      return [];
    }
    const named = entry.topic === null ? undefined : topics.get(entry.topic);
    const fits = named?.kind === entry.kind || (named?.kind === "lookup" && entry.kind === "action");
    const topic = fits ? named : undefined;
    return [{ entry, topic, kind: topic?.kind ?? entry.kind }];
  });

  const countKey = (moduleId: string, kind: TopicKind) => `${kind}:${moduleId}`;
  const counts = new Map<string, number>();
  for (const { entry, kind } of offered) {
    const key = countKey(entry.moduleId, kind);
    counts.set(key, (counts.get(key) ?? 0) + 1);
  }

  return offered.map(({ entry, topic, kind }) => {
    const shared = topic?.category ?? null;
    if (entry.builtIn && shared !== null) {
      return { entry, kind, places: [shared] };
    }
    const crowded = (counts.get(countKey(entry.moduleId, kind)) ?? 0) > contract.limits.question;
    const own = (crowded ? topic?.group : null) ?? moduleCategory(contract, kind);
    return { entry, kind, places: entry.inCategory && shared !== null ? [own, shared] : [own] };
  });
}

function moduleCategory(contract: CategoryContract, kind: TopicKind): CategoryId {
  const top = contract.categories.find((category) => category.byModule && category.kind === kind);
  if (top === undefined) {
    throw new Error(`the category contract lists no modules for kind ${kind}`);
  }
  return top.id;
}
