import { context, propagation } from "@opentelemetry/api";
import { getCurrentSessionId } from "./session";

/**
 * Who produced an event. Wire values of the CloudEvents extension `origin`;
 * the extension names are camelCase like `sessionId` and `triggerId`, so they
 * are not the lowercase names the CloudEvents spec recommends.
 */
export const EventOrigin = {
  Platform: "platform",
  Module: "module",
  Engine: "engine",
  Dashboard: "dashboard",
  Workflow: "workflow",
  Schedule: "schedule",
} as const;

export type EventOrigin = (typeof EventOrigin)[keyof typeof EventOrigin];

/** Version a type's `dataschema` names until its payload shape changes. */
export const INITIAL_SCHEMA_VERSION = 1;

/** The `dataschema` of `type` at `version`: a URI ending `@<version>`, read back by `schemaVersion`. */
export function dataschemaFor(type: string, version = INITIAL_SCHEMA_VERSION): string {
  return `urn:woofx3:event:${type}@${version}`;
}

/** The version a `dataschema` names. An absent or unversioned one is version 1. */
export function schemaVersion(dataschema: string | undefined): number {
  const match = dataschema === undefined ? null : /@(\d+)$/.exec(dataschema);
  return match === null ? INITIAL_SCHEMA_VERSION : Number(match[1]);
}

export interface BaseEvent<T> {
  specversion: string;
  type: string;
  source: string;
  id: string;
  time: Date;
  /**
   * CloudEvents extension attribute naming the platform an event came from
   * ("twitch", ...). Provenance, not payload: `type` says what happened,
   * `platform` says where, so a subscriber can take `follow.received` from
   * every platform and narrow only when it cares.
   *
   * Absent on events that have no originating platform (module lifecycle,
   * db outbox, scheduler).
   */
  platform?: string;
  /**
   * CloudEvents extension attribute naming the stream session this event
   * happened during. Stamped centrally in `Event()` below, so every family
   * carries it -- unlike `platform`, which each factory sets for itself and
   * which only the Twitch one actually does.
   *
   * Not a stable key: a session can be split or merged afterwards, so a reader
   * aggregating events resolves this to a canonical session rather than
   * grouping on it directly. See docs/services/db/stream-sessions.md.
   *
   * Absent when the publishing process does not yet know a session -- before
   * the first `session.started` reaches it, or if it was never wired up.
   */
  sessionId?: string;
  /**
   * CloudEvents extension attribute correlating this event with whoever asked
   * for it.
   *
   * Unlike `sessionId`, it is never stamped automatically: only a caller that
   * intends to wait on the outcome supplies one. It travels unchanged onto the
   * workflow run events the engine emits, which is what lets that caller learn
   * what its event actually caused -- publishing is asynchronous, so the
   * outcome is never in the publish call's own result.
   */
  triggerId?: string;
  /**
   * CloudEvents extension attribute naming what caused this event
   * ("dashboard", "twitch", ...).
   *
   * Distinct from `source`, which names the service that published it: the api
   * publishes on behalf of several different origins, and only this says which.
   */
  triggeredBy?: string;
  /**
   * CloudEvents extension attribute naming who produced this event. Distinct
   * from `source`, which names the publishing service, and from `platform`,
   * which names the third party. Defaults to `engine`.
   */
  origin?: EventOrigin;
  /**
   * CloudEvents extension attribute, present (as `true`) only on an event a
   * dashboard or API simulation produced, or a run of one caused. Absent means a real event.
   */
  simulated?: boolean;
  /**
   * CloudEvents extension attribute: when the event happened at its source.
   * `time` is publish time. Defaults to `time`, which is correct for events
   * the engine itself originates. Only a host-side publisher sets it; module
   * code never does.
   */
  occurredat?: Date;
  /**
   * CloudEvents extension attribute carrying the source's own id for the event
   * (Twitch `message_id`), the key for deduplicating a redelivery. Only a
   * host-side publisher sets it; module code never does.
   */
  platformeventid?: string;
  /** The standard CloudEvents `dataschema` attribute: a URI ending `@<version>`. */
  dataschema?: string;
  /**
   * CloudEvents extension attribute naming the workflow runs that led to this
   * event, oldest first, as comma-separated workflow ids. The workflow engine
   * refuses a run whose chain is too long, which is what stops a workflow
   * that keeps triggering itself. Must match WorkflowChain in
   * workflow/internal/types/types.go.
   *
   * Absent on an event nothing in a workflow caused.
   */
  workflowChain?: string;
  /**
   * CloudEvents Distributed Tracing extension: the W3C `traceparent` of the
   * span that published this event. Stamped by `Event()` from the active
   * context; an explicit value wins. Engine-owned: modules never read or set it.
   */
  traceparent?: string;
  /** CloudEvents Distributed Tracing extension: W3C `tracestate`, paired with `traceparent`. */
  tracestate?: string;
  data: T;
}

/** Empty when nothing is recording, so untraced processes emit no trace attributes. */
function activeTraceAttributes(): Pick<BaseEvent<unknown>, "traceparent" | "tracestate"> {
  const carrier: Record<string, string> = {};
  propagation.inject(context.active(), carrier);
  return { traceparent: carrier.traceparent, tracestate: carrier.tracestate };
}

export default function Event<T>(opts: Partial<BaseEvent<T>>, data: T): BaseEvent<T> {
  const time = opts.time ?? new Date();
  return {
    specversion: "1.0.0",
    type: "unknown",
    source: "unknown",
    origin: EventOrigin.Engine,
    occurredat: time,
    dataschema: dataschemaFor(opts.type ?? "unknown"),
    // CloudEvents makes `source` + `id` the uniqueness key, so a fixed default
    // would leave every event from a given source indistinguishable from every
    // other -- no consumer could dedupe, and a module reading `ctx.event.id`
    // would see the same value forever. No factory passes an id, so generating
    // one here is what makes the key usable at all.
    id: crypto.randomUUID(),
    time,
    // Before the spread, so an explicit sessionId in opts still wins. Undefined
    // drops out at JSON.stringify, so an unknown session omits the attribute
    // rather than emitting a null.
    sessionId: getCurrentSessionId(),
    // Skipped when the caller passes a traceparent, so its tracestate is never mixed with ours.
    ...(opts.traceparent === undefined ? activeTraceAttributes() : {}),
    data,
    ...opts,
  };
}
