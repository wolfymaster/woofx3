import type { HelixUser } from "@twurple/api";
import type EventFactory from "@woofx3/common/cloudevents/EventFactory";
import type { Clock, IdSource, Logger, Timers } from "../../host/deps";
import type { ChatterMembershipEnricher } from "./lib/chatterMembership";
import type { EventMetrics } from "./lib/eventMetrics";
import type { SelfSentRegistry } from "./lib/self-sent";

/**
 * Where the adapter's events go. The adapter's scoped bus satisfies it, and
 * refuses any subject its manifest does not list.
 */
export interface EventPublisher {
  publish(subject: string, data: Uint8Array): Promise<void>;
}

export interface Context {
  broadcaster: HelixUser;
  logger: Logger;
  messageBus: EventPublisher;
  events: EventFactory;
  metrics: EventMetrics;
  /**
   * Fills in the membership fields Twitch does not stamp on a message.
   * Optional: enrichment is switched off by config, and a chat message
   * publishes fine without it - the unresolved fields are simply absent.
   */
  membershipEnricher?: ChatterMembershipEnricher;
  /** The engine's own chat lines, claimed as their echoes arrive on the chat feed. */
  selfSent: SelfSentRegistry;
  /** Read where an event has to be stamped with the time it arrived. */
  clock: Clock;
  /** Source of the engine-assigned `platformeventid` on events received from Twitch. */
  ids: IdSource;
  /** Timers that outlive one callback, such as the synthesized ad break end. */
  timers: Timers;
  /** True for an event type another connection already delivers; see PublishTarget. */
  deliveredElsewhere?: (eventType: string) => boolean;
  /** Told when stream.started / stream.ended arrives, after it is published. */
  onStreamLiveChange?: (live: boolean, startedAt?: string) => void;
}
