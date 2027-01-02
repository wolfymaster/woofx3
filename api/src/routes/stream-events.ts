import type {
  EventLogPage,
  EventLogQuery,
  EventLogSelection,
  EventLogSettings,
  StreamEventFrame,
  StreamEventSubscriber,
} from "@woofx3/api";
import type { EngineScope } from "@woofx3/api/api-keys";
import type * as user_event from "@woofx3/db/user_event.pb";
import type { DbClient } from "../db-client";
import { assertMayNameStreamEvents, mayReceiveStreamEvent, readableStreamEvents } from "../event-scopes";
import { timestampToEpochMs } from "../stream-session-resolver";
import { routeModule } from "./context";

const DEFAULT_EVENT_LOG_LIMIT = 50;
const MAX_EVENT_LOG_LIMIT = 100;

export const streamEventsRoutes = routeModule({
  /**
   * Subscribe to live stream events for the session's lifetime. `ApiSession`
   * passes itself as `context.session`, so a client's later call replaces its
   * earlier one; without it each call is a registration of its own.
   *
   * Throws rather than accepting a subscription it cannot serve: without NATS
   * the engine receives no events at all, and silently registering a callback
   * that never fires looks identical to a quiet stream. Likewise a type the
   * caller's scopes do not cover. A type no scope covers is ignored, like one
   * no module offers.
   */
  async subscribeStreamEvents(
    callback: StreamEventSubscriber,
    types?: string[],
    context?: { session: object; clientId: string; scopes: readonly EngineScope[] | null }
  ): Promise<void> {
    if (!this.streamEventBroadcaster) {
      throw new Error("Stream events are unavailable: the engine has no NATS connection");
    }
    if (types !== undefined && !isEventTypeList(types)) {
      throw new Error("types must be a list of non-empty strings");
    }
    const scopes = context?.scopes ?? null;
    assertMayNameStreamEvents(scopes, types ?? [], "subscribeStreamEvents");
    await this.streamEventBroadcaster.subscribe(
      callback,
      types,
      context?.session ?? callback,
      context?.clientId ?? null,
      scopes
    );
  },

  async getEventLogSettings(): Promise<EventLogSettings> {
    if (!this.eventLogSelection) {
      throw new Error("Event log settings are unavailable: the engine has no NATS connection");
    }
    return this.eventLogSelection.settings;
  },

  async setEventLogSelection(selection: EventLogSelection): Promise<EventLogSettings> {
    if (!this.eventLogSelection) {
      throw new Error("Event log settings are unavailable: the engine has no NATS connection");
    }
    return this.eventLogSelection.setSelection(selection);
  },

  /**
   * The log holds the events `subscribeStreamEvents` pushes, so a key reads
   * from it only what it would be pushed. The types are narrowed in the query
   * rather than in its answer, which keeps every page full and its cursor right.
   */
  async listEvents(query?: EventLogQuery, context?: { scopes: readonly EngineScope[] | null }): Promise<EventLogPage> {
    const { types: named, before, limit } = readEventLogQuery(query);
    const scopes = context?.scopes ?? null;
    assertMayNameStreamEvents(scopes, named, "listEvents");
    let types = named;
    if (scopes !== null) {
      types =
        named.length > 0 ? named.filter((type) => mayReceiveStreamEvent(scopes, type)) : readableStreamEvents(scopes);
      if (types.length === 0) {
        // An empty list would ask db-proxy for every type.
        return { events: [], nextCursor: null };
      }
    }
    // A page needs no count of the whole span, which is a scan of every
    // matching row on each request.
    const page = await this.db.listRecentUserEvents({
      limit,
      skipTotal: true,
      ...(types.length > 0 ? { eventTypes: types } : {}),
      ...(before !== undefined ? { before } : {}),
    });
    const moduleNames = await moduleNamesFor(this.db, page.events);
    const last = page.events.at(-1);
    return {
      events: page.events.map((event) => toFrame(event, moduleNames)),
      nextCursor: page.more && last !== undefined ? encodeCursor(last) : null,
    };
  },
});

function readEventLogQuery(query: EventLogQuery | undefined): {
  types: string[];
  before: user_event.UserEventPosition | undefined;
  limit: number;
} {
  const limit = query?.limit ?? DEFAULT_EVENT_LOG_LIMIT;
  if (!Number.isInteger(limit) || limit < 1 || limit > MAX_EVENT_LOG_LIMIT) {
    throw new Error(`limit must be an integer from 1 to ${MAX_EVENT_LOG_LIMIT}`);
  }
  const types = query?.types ?? [];
  if (!isEventTypeList(types)) {
    throw new Error("types must be a list of non-empty strings");
  }
  const before = query?.cursor === undefined ? undefined : decodeCursor(query.cursor);
  return { types, before, limit };
}

function isEventTypeList(types: unknown): types is string[] {
  return Array.isArray(types) && types.every((type) => typeof type === "string" && type.length > 0);
}

/**
 * A cursor is the position of the last event of a page, its occurred_at to
 * the nanosecond and its row id: the key the log is ordered by. Exact time
 * matters, since a cursor rounded to the millisecond would skip or repeat the
 * events of a page boundary that falls inside one millisecond.
 */
function encodeCursor(event: user_event.UserEvent): string {
  if (event.occurredAt === undefined) {
    throw new Error(`event log row ${event.id} has no occurredAt`);
  }
  const { seconds, nanos } = event.occurredAt;
  return Buffer.from(`${seconds}:${nanos}:${event.id}`, "utf8").toString("base64url");
}

/** Exported for tests. */
export function decodeCursor(cursor: unknown): user_event.UserEventPosition {
  const invalid = new Error("cursor is not one this engine issued");
  if (typeof cursor !== "string" || cursor.length === 0) {
    throw invalid;
  }
  const match = /^(\d{1,19}):(\d{1,9}):([0-9a-f-]{36})$/.exec(Buffer.from(cursor, "base64url").toString("utf8"));
  if (match === null) {
    throw invalid;
  }
  const [, seconds, nanos, id] = match as unknown as [string, string, string, string];
  return { occurredAt: { seconds: BigInt(seconds), nanos: Number(nanos) }, id };
}

/**
 * Display names of the modules a page of events belongs to. Read when the
 * page is served, not stored with the event, so a rename shows on events
 * already logged; a module that is gone has no entry.
 */
async function moduleNamesFor(
  db: Pick<DbClient, "listModules">,
  events: readonly user_event.UserEvent[]
): Promise<ReadonlyMap<string, string>> {
  if (!events.some((event) => event.moduleId != null)) {
    return new Map();
  }
  const modules = await db.listModules();
  return new Map(modules.map((module) => [module.moduleId, module.name]));
}

/**
 * Exported for tests. The frame `subscribeStreamEvents` pushed for the same
 * event. A module's name is `moduleNames`' entry for its id, else the id.
 */
export function toFrame(
  event: user_event.UserEvent,
  moduleNames: ReadonlyMap<string, string> = new Map()
): StreamEventFrame {
  const ms = timestampToEpochMs(event.occurredAt);
  if (ms === undefined) {
    throw new Error(`event log row ${event.id} has no occurredAt`);
  }
  return {
    id: event.eventId,
    type: event.eventType,
    source: event.source,
    time: new Date(ms).toISOString(),
    ...(event.platform != null ? { platform: event.platform } : {}),
    ...(event.moduleId != null
      ? { moduleId: event.moduleId, moduleName: moduleNames.get(event.moduleId) ?? event.moduleId }
      : {}),
    // db-proxy accepts only valid JSON into event_value.
    data: JSON.parse(event.eventValue),
  };
}
