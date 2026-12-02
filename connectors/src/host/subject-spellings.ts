import { busName, canonicalName } from "@woofx3/contracts/eventrules";
import type { ScopedBus, ScopedHandler } from "./scoped-bus";

/**
 * Every spelling a served subject may arrive under: the bus's own and the
 * canonical one. A subject without a rename has one spelling. Callers move to
 * the canonical name on their own schedule, so a server answers both until the
 * old one is retired; deriving the pair from the rename rules keeps one list.
 */
export function subjectSpellings(subject: string): string[] {
  return [...new Set([busName(subject), canonicalName(subject)])];
}

/** Subscribes one handler on every spelling of `subject`. A message arrives under exactly one, so the handler runs once per message. */
export async function subscribeSpellings(
  scope: Pick<ScopedBus, "subscribe">,
  subject: string,
  handler: ScopedHandler
): Promise<void> {
  for (const spelling of subjectSpellings(subject)) {
    await scope.subscribe(spelling, handler);
  }
}
