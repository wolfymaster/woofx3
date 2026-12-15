import { eventsFrom, proxyNatives, proxySubscriptions, sources } from "@woofx3/contracts/eventrules";
import { TRANSPORT_IDS, type TransportId } from "./types";

/**
 * What the split between the proxy and the engine's own connection reads
 * from the event rules. Platform-neutral: a platform adapter passes its own
 * platform id and native subscription types.
 */
export interface EventSourceRules {
  /** The event types a platform's native subscription type can produce. */
  eventsFrom(platform: string, nativeType: string): readonly string[];
  /** The native subscription types of a platform that can produce an event type. */
  sources(eventType: string, platform: string): readonly string[];
  /** The event types a platform proxy is allowed to deliver. */
  proxySubscriptions(): readonly string[];
  /** The native subscription types a platform proxy relays: every event they produce is a proxy subscription. */
  proxyNatives(platform: string): readonly string[];
}

export const EVENT_RULES: EventSourceRules = { eventsFrom, sources, proxySubscriptions, proxyNatives };

/**
 * The desired native subscriptions the engine holds on its own connection.
 * On the direct transport that is all of them. On the proxy transport the
 * proxy relays only the natives in `proxyNatives`, so the engine holds every
 * other one: a native that can produce an event the proxy does not deliver,
 * or one that mixes such events with proxied ones. A desired native the rules
 * name no event for is refused: it would be dropped from the split without
 * anyone noticing.
 */
export function directSubscriptions<T extends { readonly type: string }>(
  desired: readonly T[],
  transport: TransportId,
  platform: string,
  rules: EventSourceRules
): T[] {
  switch (transport) {
    case TRANSPORT_IDS.Direct: {
      return [...desired];
    }
    case TRANSPORT_IDS.Proxy: {
      const relayed = new Set(rules.proxyNatives(platform));
      return desired.filter((subscription) => {
        if (rules.eventsFrom(platform, subscription.type).length === 0) {
          throw new Error(`${platform}: the event rules name no event for subscription type ${subscription.type}`);
        }
        return !relayed.has(subscription.type);
      });
    }
    default: {
      const unexpected: never = transport;
      throw new Error(`unknown transport ${JSON.stringify(unexpected)}`);
    }
  }
}

/**
 * Whether the proxy delivers events of a type, so the engine's own connection
 * must not publish a second copy: the type is a proxy subscription and one of
 * its sources is a native the proxy relays. A proxied type whose only source
 * is a mixed native (a gift upgrade, seen only as a chat notification) never
 * reaches the proxy, so the engine publishes it. Decided per type: per-event
 * facts such as `simulated` or `exempt` are not consulted, since which
 * connection carries an event cannot depend on one event's payload.
 */
export function deliveredByProxy(platform: string, rules: EventSourceRules): (eventType: string) => boolean {
  const proxied = new Set(rules.proxySubscriptions());
  const relayed = new Set(rules.proxyNatives(platform));
  return (eventType) =>
    proxied.has(eventType) && rules.sources(eventType, platform).some((native) => relayed.has(native));
}
