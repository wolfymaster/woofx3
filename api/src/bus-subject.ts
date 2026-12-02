import { BUS_NAMES, busName, canonicalPattern } from "@woofx3/contracts/eventrules";
import type NATSClient from "@woofx3/nats/src/client";

/** An outbox pattern: `db.<entity>.<operation>.*`, or the tree `db.<entity>.>`. */
const OUTBOX_PATTERN = /^db\..+\.[*>]$/;

/**
 * The subject to subscribe to for an event, in the spelling the bus carries in
 * this release. Either spelling of the event may be given. An outbox pattern
 * keeps its wildcard while the bus carries the scope token and is the scopeless
 * canonical subject once it does not. `busName` is not used for those, because
 * `db.command.*` names the outbox row and also has a legacy event of its own
 * (`command.*`). Any other wildcard is returned as given: renames are defined
 * for concrete names only.
 */
export function busSubject(subject: string): string {
  if (OUTBOX_PATTERN.test(subject)) {
    return BUS_NAMES === "legacy" ? subject : (canonicalPattern(subject)[0] ?? subject);
  }
  return busName(subject);
}

/** Every api subscription to an event goes through here, so the subject follows the era's spelling. */
export function subscribeBus(
  nats: Pick<NATSClient, "subscribe">,
  subject: string,
  handler: Parameters<NATSClient["subscribe"]>[1]
): ReturnType<NATSClient["subscribe"]> {
  return nats.subscribe(busSubject(subject), handler);
}
