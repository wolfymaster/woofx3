import { subjectSpellings } from "@woofx3/contracts/eventrules";
import type { ScopedBus, ScopedHandler } from "./scoped-bus";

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
