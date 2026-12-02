import type { SharedLogger } from "@woofx3/common/logging";
import {
  type ActorPaths,
  actorAt,
  alwaysLogged,
  busName,
  Catalog,
  canonicalName,
  classify,
  fromLegacy,
  metric,
  staticTypes,
} from "@woofx3/contracts/eventrules";
import type { RecordUserEventRequest } from "@woofx3/db/user_event.pb";
import type NATSClient from "@woofx3/nats/src/client";
import type { Msg } from "@woofx3/nats/src/types";
import { type DbClient, DbError } from "./db-client";
import { type EventCatalog, type LoggedEvent, SubjectSubscriptions } from "./event-catalog";
import type { EventLogSelectionSource } from "./event-log-selection";
import { timestampFromDate } from "./routes/helpers";

/** Who an event is attributed to, and the quantity it carries. */
export interface Attribution {
  /** The viewer's platform id. Absent when the event is attributable to nobody. */
  platformUserId?: string;
  userName?: string;
  /** Bits, gifted subs, raiders, channel points. Absent when the event carries none. */
  amount?: number;
}

type Payload = Record<string, unknown>;

const RULES = Catalog.static();

/**
 * The event types Analytics totals and the dashboard's recent figures count:
 * the event rules' metric types. They are recorded whatever the streamer's
 * selection, so a recap never depends on it. The recorder stores an event
 * under the subject it subscribed to, which is the CloudEvent type.
 *
 * A community gift arrives as one `SubscriptionGift` for the gifter plus one
 * gifted `Subscribe` per recipient. Both are recorded, as Twitch sent them; a
 * reader counting subs gained must not add the two.
 */
export const ANALYTICS_EVENT_TYPES: readonly string[] = staticTypes(metric);

/**
 * Every type recorded whatever the selection: the event rules' always-logged
 * types. They are the analytics types and moderation's "recent actions",
 * which a dashboard page reads back from the log but which are not viewer
 * activity. A module's own events are never among them; the streamer's
 * selection records those.
 */
export const ALWAYS_RECORDED_EVENT_TYPES: readonly string[] = staticTypes(alwaysLogged);

/**
 * Column widths of `user_events`. Must match userEventUserIDMaxLen and
 * userEventUserNameMaxLen in db/app/services/user_event_service.go.
 */
const USER_ID_MAX_LENGTH = 100;
const USER_NAME_MAX_LENGTH = 100;

/**
 * Waits between attempts after a failed write. Retrying is safe only because
 * the write is idempotent on the CloudEvent id: an attempt that succeeded but
 * whose response was lost cannot produce a second row.
 */
const DEFAULT_RETRY_DELAYS_MS: readonly number[] = [250, 1_000, 4_000];

interface CloudEventEnvelope {
  id?: unknown;
  origin?: unknown;
  simulated?: unknown;
  source?: unknown;
  type?: unknown;
  time?: unknown;
  platform?: unknown;
  sessionId?: unknown;
  data?: unknown;
}

/**
 * Writes the event types the streamer selected (`EventLogSelectionSource`)
 * and the `ALWAYS_RECORDED_EVENT_TYPES` to the `user_events` log: the history the
 * dashboard's event feed reads, and what Analytics aggregates
 * (docs/services/analytics.md).
 *
 * It sits on the bus rather than in each platform integration so there is one
 * writer for every platform and module, in the process that already holds the
 * db-proxy client, and so an event is recorded whether or not any workflow
 * reacts to it.
 */
export class UserEventRecorder {
  private subscriptions: SubjectSubscriptions;
  private recorded: ReadonlySet<string> = new Set();

  constructor(
    nats: NATSClient,
    private db: Pick<DbClient, "recordUserEvent">,
    private logger: SharedLogger,
    private catalog: EventCatalog,
    private selection: EventLogSelectionSource,
    private retryDelaysMs: readonly number[] = DEFAULT_RETRY_DELAYS_MS,
    private sleep: (ms: number) => Promise<void> = (ms) => new Promise((resolve) => setTimeout(resolve, ms))
  ) {
    this.subscriptions = new SubjectSubscriptions(
      nats,
      (subject, msg) => {
        void this.handle(subject, msg);
      },
      logger,
      "UserEventRecorder"
    );
  }

  /**
   * Records the enabled types and the always-recorded types from now on, following
   * the selection and the installed triggers as they change.
   */
  async start(): Promise<void> {
    this.selection.onChange((settings) => this.follow(settings.enabled));
    await this.follow(this.selection.settings.enabled);
    this.logger.info("UserEventRecorder started", { subjects: this.recorded.size });
  }

  private follow(enabled: readonly string[]): Promise<void> {
    this.recorded = new Set([...enabled, ...ALWAYS_RECORDED_EVENT_TYPES].map(canonicalName));
    return this.subscriptions.sync(this.recorded);
  }

  /** Exposed for tests; resolves once the event is recorded or given up on. */
  async handle(busSubject: string, msg: Msg): Promise<void> {
    const subject = canonicalName(busSubject);
    if (!this.recorded.has(subject)) {
      // Delivered just after its type was turned off or its triggers removed.
      return;
    }
    // An analytics type is recorded even with no installed trigger for it;
    // the event rules attribute it, and its platform is stamped.
    const logged = this.catalog.events.get(subject) ?? { subject, moduleId: "", onByDefault: false };
    let request: RecordUserEventRequest | null;
    try {
      request = toRequest(logged, msg.json() as CloudEventEnvelope);
    } catch (err) {
      this.logger.error("UserEventRecorder: failed to decode CloudEvent", {
        subject,
        error: err instanceof Error ? err.message : String(err),
      });
      return;
    }
    if (request === null) {
      return;
    }
    await this.record(request);
  }

  private async record(request: RecordUserEventRequest): Promise<void> {
    for (let attempt = 0; ; attempt++) {
      try {
        await this.db.recordUserEvent(request);
        return;
      } catch (err) {
        const permanent = err instanceof DbError && err.code === "invalid_argument";
        const delay = this.retryDelaysMs[attempt];
        if (permanent || delay === undefined) {
          this.logger.error("UserEventRecorder: event not recorded", {
            eventType: request.eventType,
            eventId: request.eventId,
            attempts: attempt + 1,
            error: err instanceof Error ? err.message : String(err),
          });
          return;
        }
        await this.sleep(delay);
      }
    }
  }
}

/**
 * The write for one bus message, or null when it is not an event to record:
 * one with no identity, or a simulation. Throws on an envelope whose stamp the
 * event rules cannot read. Exported for tests.
 *
 * `platform` is the CloudEvent's `platform` extension, which every platform
 * integration stamps. A module's own events (a goal reached, a Ko-fi tip
 * relayed by its webhook handler) carry none, and the log requires one, so
 * they are recorded under the id of the module that registered the trigger:
 * the event is the module's, and the module id is what the UI groups events
 * by. No publisher stamps a platform on module events, so this fallback is
 * the one place that assigns it.
 */
export function toRequest(logged: LoggedEvent, ce: CloudEventEnvelope): RecordUserEventRequest | null {
  const subject = canonicalName(logged.subject);
  const eventId = text(ce.id);
  const source = text(ce.source);
  const platform = text(ce.platform) ?? text(logged.moduleId);
  // An event without an identity cannot be deduplicated.
  if (eventId === undefined || source === undefined || platform === undefined) {
    return null;
  }
  // The stamp alone, not the whole classification, decides this: classify also
  // refuses a time or data the log tolerates. A simulated cheer is not a fact.
  const stamp = fromLegacy(ce);
  if (!stamp.ok) {
    throw new Error(stamp.error.message);
  }
  if (stamp.value.simulated) {
    return null;
  }
  const data = isPayload(ce.data) ? ce.data : {};
  const { platformUserId, userName, amount } = attribution(subject, logged.identity, data);
  const sessionId = text(ce.sessionId);

  return {
    eventId,
    source,
    eventType: text(ce.type) ?? busName(subject),
    platform,
    ...(platformUserId !== undefined ? { platformUserId } : {}),
    ...(userName !== undefined ? { userName } : {}),
    ...(sessionId !== undefined ? { sessionId } : {}),
    ...(amount !== undefined ? { amount: BigInt(amount) } : {}),
    eventValue: JSON.stringify(data),
    occurredAt: timestampFromDate(occurredAt(ce.time)),
  };
}

/** The CloudEvent `time`, or now when it is missing or unparseable. */
function occurredAt(time: unknown): Date {
  const parsed = typeof time === "string" ? new Date(time) : undefined;
  if (parsed === undefined || Number.isNaN(parsed.getTime())) {
    return new Date();
  }
  return parsed;
}

/**
 * Who an event is attributed to and its amount. A type the event rules give an
 * actor is read as they say. Any other is attributed through its trigger's
 * `emits` identity and carries no amount: `amount` is what the totals add up,
 * so it is set only where the rules know what it means. An id or name too long
 * for the log is dropped rather than failing the write, so a module's
 * oversized value costs the attribution, not the event.
 */
function attribution(subject: string, identity: ActorPaths | undefined, data: Payload): Attribution {
  const facts = classify(RULES, { type: subject, data });
  if (!facts.ok) {
    throw new Error(facts.error.message);
  }
  const { entry, actor, amount } = facts.value;
  if (entry?.actor) {
    return {
      ...(actor !== null ? { platformUserId: actor.id } : {}),
      ...(actor?.login ? { userName: actor.login } : {}),
      ...(amount !== null ? { amount } : {}),
    };
  }
  const viewer = identity === undefined ? null : actorAt(identity, data);
  if (viewer === null || viewer.id.length > USER_ID_MAX_LENGTH) {
    return {};
  }
  return {
    platformUserId: viewer.id,
    ...(viewer.login !== null && viewer.login.length <= USER_NAME_MAX_LENGTH ? { userName: viewer.login } : {}),
  };
}

function text(value: unknown): string | undefined {
  return typeof value === "string" && value.length > 0 ? value : undefined;
}

function isPayload(value: unknown): value is Payload {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}
