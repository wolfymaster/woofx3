import { describe, expect, test } from "bun:test";
import type { EngineEventFrame, StreamEventFrame } from "@woofx3/api";
import { ENGINE_SCOPES, type EngineScope } from "@woofx3/api/api-keys";
import { isScopeRefused } from "@woofx3/api/rpc";
import {
  type CallbackEvent,
  EngineEventType,
  EngineRequestType,
  makeCallbackEnvelope,
  makeRequestEnvelope,
} from "@woofx3/api/webhooks";
import type { SharedLogger } from "@woofx3/common/logging";
import type NATSClient from "@woofx3/nats/src/client";
import type { Msg } from "@woofx3/nats/src/types";
import { Api } from "../src/api";
import { ApiSession } from "../src/api-session";
import { SessionLease } from "../src/client-sessions";
import { EngineEventStream } from "../src/engine-event-stream";
import type { EventCatalog, LoggedEvent } from "../src/event-catalog";
import { ENGINE_EVENT_SCOPES } from "../src/event-scopes";
import { StreamEventBroadcaster } from "../src/stream-event-broadcaster";

const logger = { debug() {}, info() {}, warn() {}, error() {} } as unknown as SharedLogger;
const ALL_SCOPES = Object.values(ENGINE_SCOPES);
/** Offered by a module's trigger, and unknown to the event rules. */
const MODULE_EVENT = "giveaways.started";
const INTERNAL_EVENT = "db.workflow.updated";
const OFFERED = ["follow.received", "moderation.action.taken", MODULE_EVENT, INTERNAL_EVENT];

function loggedEvent(eventType: string) {
  const at = { seconds: 1_790_000_000n, nanos: 0 };
  return { id: "row", eventId: `ce-${eventType}`, source: "test", eventType, eventValue: "{}", occurredAt: at };
}

/** An Api with both push paths live, and a session on it per call of `session`. */
async function engine() {
  const handlers = new Map<string, (msg: Msg) => void>();
  const nats = {
    async subscribe(subject: string, handler: (msg: Msg) => void) {
      handlers.set(subject, handler);
      return { unsubscribe: () => void handlers.delete(subject) };
    },
  } as unknown as NATSClient;
  const catalog = {
    events: new Map<string, LoggedEvent>(
      OFFERED.map((subject) => [subject, { subject, moduleId: "m", moduleName: "M", onByDefault: false }])
    ),
    onChange() {},
  } as unknown as EventCatalog;
  /** The event log: one moderation action, module event and follow, narrowed as db-proxy narrows it. */
  const db = {
    async listModules() {
      return [];
    },
    async listRecentUserEvents({ eventTypes = [] }: { eventTypes?: string[] }) {
      const events = OFFERED.filter((type) => eventTypes.length === 0 || eventTypes.includes(type)).map(loggedEvent);
      return { events, total: 0n, more: false };
    },
  };
  const api = new Api({
    db: db as never,
    nats: null,
    functions: null,
    barkloaderUrl: "http://b",
    barkloaderKey: "test-barkloader-key-0123456789abcdef",
    sceneManagerUrl: "http://scene.test",
    apiUrl: "http://api.test",
    logger,
  });
  const stream = new EngineEventStream(logger);
  api.setEngineEventStream(stream);
  const broadcaster = new StreamEventBroadcaster(nats, logger, catalog);
  await broadcaster.start();
  api.setStreamEventBroadcaster(broadcaster);
  return {
    stream,
    broadcaster,
    session: (scopes: EngineScope[] | null, clientId = "key") =>
      new ApiSession(api, clientId, new SessionLease(() => {}), scopes),
    deliver: (type: string) => handlers.get(type)?.({ json: () => ({ type, data: {} }) } as unknown as Msg),
  };
}

function engineListener() {
  const frames: EngineEventFrame[] = [];
  return { frames, onEngineEvent: async (frame: EngineEventFrame) => void frames.push(frame) };
}

function streamListener() {
  const types: string[] = [];
  return { types, onStreamEvent: async (frame: StreamEventFrame) => void types.push(frame.type) };
}

async function settle() {
  await new Promise((resolve) => setTimeout(resolve, 0));
}

function pushed(type: string): CallbackEvent {
  return {
    type: EngineEventType.STREAM_EVENT_PUSHED,
    frame: { type, source: "test", time: "2026-12-31T00:00:00.000Z", data: {} },
  };
}

/** Only `type`, and the frame of a wrapped stream event, decide who may receive an event. */
function eventOf(type: string): CallbackEvent {
  return type === EngineEventType.STREAM_EVENT_PUSHED ? pushed("follow.received") : ({ type } as CallbackEvent);
}

/** How many engine events a subscription with `scopes` is pushed when `event` happens. */
async function received(scopes: EngineScope[] | null, event: CallbackEvent): Promise<number> {
  const stream = new EngineEventStream(logger);
  const listener = engineListener();
  stream.subscribe(listener, undefined, {}, "key", scopes);
  const queued = stream.publish(makeCallbackEnvelope(event));
  await settle();
  expect(listener.frames).toHaveLength(queued);
  return queued;
}

const without = (scope: EngineScope) => ALL_SCOPES.filter((candidate) => candidate !== scope);

describe("engine events are pushed by scope", () => {
  const families: [string, CallbackEvent, EngineScope][] = [
    ["Twitch link", eventOf("twitch.link.changed"), "engine:read"],
    ["capability report", eventOf("engine.capabilities.reported"), "engine:read"],
    ["pairing", eventOf("client.pairing.started"), "clients:admin"],
    ["module", eventOf("module.installed"), "modules:read"],
    ["module asset", eventOf("module.asset.registered"), "modules:read"],
    ["module resource", eventOf("module.resource.instance.updated"), "modules:read"],
    ["module storage", eventOf("module.storage.changed"), "modules:read"],
    ["module trigger", eventOf("module.trigger.registered"), "automation:read"],
    ["module action", eventOf("module.action.registered"), "automation:read"],
    ["module function", eventOf("module.function.registered"), "automation:read"],
    ["module widget", eventOf("module.widget.registered"), "scenes:read"],
    ["widget status", eventOf("module.widget.status.changed"), "scenes:read"],
    ["workflow", eventOf("workflow.updated"), "automation:read"],
    ["workflow run", eventOf("workflow.run.step.recorded"), "automation:read"],
    ["workflow health", eventOf("workflow.health.changed"), "automation:read"],
    ["workflow group", eventOf("workflow_group.updated"), "automation:read"],
    ["command", eventOf("command.updated"), "automation:read"],
    ["group", eventOf("group.member_added"), "automation:read"],
    ["field options answer", eventOf("engine.response.received"), "automation:write"],
    ["scene", eventOf("scene.updated"), "scenes:read"],
    ["overlay token", eventOf("overlay.token.minted"), "scenes:write"],
    ["database record", eventOf("database.record.changed"), "data:read"],
    ["dashboard setting", eventOf("ui.setting.changed"), "data:read"],
    ["alert", eventOf("alert.recorded"), "stream:read"],
    ["stream", eventOf("stream.online"), "stream:read"],
    ["session", eventOf("session.summary"), "stream:read"],
    ["wrapped follow", pushed("follow.received"), "stream:read"],
  ];
  test.each(families)("%s", async (_, event, scope) => {
    expect(await received([scope], event)).toBe(1);
    expect(await received(without(scope), event)).toBe(0);
    expect(await received(null, event)).toBe(1);
  });

  test("every event type needs exactly the scope of its table entry", async () => {
    for (const type of Object.values(EngineEventType)) {
      const scope = ENGINE_EVENT_SCOPES[type];
      expect(await received([scope], eventOf(type))).toBe(1);
      expect(await received(without(scope), eventOf(type))).toBe(0);
    }
  });

  test.each([
    ["an engine event with no table entry", eventOf("future.thing.changed")],
    ["a wrapped module event", pushed(MODULE_EVENT)],
    ["a wrapped internal event", pushed(INTERNAL_EVENT)],
  ])("%s reaches full access only", async (_, event) => {
    expect(await received(ALL_SCOPES, event)).toBe(0);
    expect(await received(null, event)).toBe(1);
  });

  test("a wrapped moderation event needs chat:moderate too", async () => {
    const event = pushed("moderation.action.taken");
    expect(await received(["stream:read"], event)).toBe(0);
    expect(await received(["stream:read", "chat:moderate"], event)).toBe(1);
  });
});

describe("subscribeEngineEvents with an API key", () => {
  test("a stream:read key sees stream events only, numbered without a gap", async () => {
    const { stream, session } = await engine();
    const key = engineListener();
    const dashboard = engineListener();
    await session(["stream:read"]).subscribeEngineEvents(key);
    await session(null, "dashboard").subscribeEngineEvents(dashboard);

    const types = ["alert.recorded", "workflow.updated", "ui.setting.changed", "client.pairing.started"];
    for (const type of [...types, "stream.offline"]) {
      stream.publish(makeCallbackEnvelope(eventOf(type)));
    }
    await settle();

    expect(key.frames.map(({ seq, envelope }) => [seq, envelope.type as string])).toEqual([
      [1, "alert.recorded"],
      [2, "stream.offline"],
    ]);
    expect(dashboard.frames).toHaveLength(5);
  });

  test("naming a type outside its scopes is refused, and leaves no subscription", async () => {
    const { stream, session } = await engine();
    const types = [EngineEventType.ALERT_RECORDED, EngineEventType.WORKFLOW_UPDATED];

    const err = await session(["stream:read"])
      .subscribeEngineEvents(engineListener(), { types })
      .catch((thrown: unknown) => thrown as Error);

    expect(isScopeRefused(err)).toBe(true);
    expect((err as Error).message).toBe(
      "ScopeRefused: subscribeEngineEvents workflow.updated requires the scope automation:read"
    );
    expect(stream.subscriberCount).toBe(0);
    await session(["stream:read", "automation:read"]).subscribeEngineEvents(engineListener(), { types });
    await session(null).subscribeEngineEvents(engineListener(), { types });
    expect(stream.subscriberCount).toBe(2);
  });

  test("a key that may not answer the engine's requests is never asked one", async () => {
    const { stream, session } = await engine();
    const reader = engineListener();
    await session(["stream:read"], "reader").subscribeEngineEvents(reader);
    await session(["stream:read", "engine:admin"], "admin").subscribeEngineEvents(engineListener());

    expect(stream.clientIds()).toEqual(["admin"]);
    expect(stream.hasSubscriber("reader")).toBe(false);
    const request = makeRequestEnvelope({ type: EngineRequestType.TWITCH_TOKEN_REQUESTED });
    await expect(stream.request(request, "reader", 1_000)).rejects.toThrow("no engine event stream subscription");
    expect(reader.frames).toEqual([]);
    stream.stop();
  });
});

describe("subscribeStreamEvents with an API key", () => {
  test.each<[string, EngineScope[] | null, string[], string[]]>([
    ["a platform event", ["stream:read"], ["follow.received"], ["follow.received"]],
    [
      "a moderation event with chat:moderate",
      ["stream:read", "chat:moderate"],
      ["moderation.action.taken"],
      ["moderation.action.taken"],
    ],
    ["types no scope covers", ALL_SCOPES, ["follow.received", MODULE_EVENT, INTERNAL_EVENT], ["follow.received"]],
    ["full access", null, OFFERED, OFFERED],
  ])("%s", async (_, scopes, types, expected) => {
    const { broadcaster, session, deliver } = await engine();
    const listener = streamListener();
    await session(scopes).subscribeStreamEvents(listener, types);
    // Binds every subject, so what reaches the key is what the filter let through.
    await session(null, "dashboard").subscribeStreamEvents(streamListener(), OFFERED);
    expect(broadcaster.subscriberCount).toBe(2);

    for (const type of OFFERED) {
      deliver(type);
    }
    await settle();

    expect(listener.types).toEqual(expected);
  });

  test("naming a type outside its scopes is refused", async () => {
    const { broadcaster, session } = await engine();
    const err = await session(["stream:read"])
      .subscribeStreamEvents(streamListener(), ["moderation.action.taken"])
      .catch((thrown: unknown) => thrown as Error);

    expect(isScopeRefused(err)).toBe(true);
    expect((err as Error).message).toEndWith("moderation.action.taken requires the scope chat:moderate");
    expect(broadcaster.subscriberCount).toBe(0);
  });

  test("a key that names no types gets the default set", async () => {
    const { session, deliver } = await engine();
    const listener = streamListener();
    await session(["stream:read"]).subscribeStreamEvents(listener);

    deliver("follow.received");
    await settle();

    expect(listener.types).toEqual(["follow.received"]);
  });
});

describe("listEvents with an API key", () => {
  const read = async (scopes: EngineScope[] | null, types?: string[]) => {
    const { session } = await engine();
    const page = await session(scopes).listEvents(types === undefined ? undefined : { types });
    return page.events.map((event) => event.type);
  };

  test.each<[string, EngineScope[] | null, string[] | undefined, string[]]>([
    ["a stream:read key gets no moderation, module or internal event", ["stream:read"], undefined, ["follow.received"]],
    [
      "chat:moderate adds moderation actions",
      ["stream:read", "chat:moderate"],
      undefined,
      ["follow.received", "moderation.action.taken"],
    ],
    ["a type no scope covers is left out", ALL_SCOPES, ["follow.received", MODULE_EVENT], ["follow.received"]],
    ["only types no scope covers read nothing, not everything", ALL_SCOPES, [MODULE_EVENT, INTERNAL_EVENT], []],
    ["full access reads the whole log", null, undefined, OFFERED],
    ["full access reads the types it names", null, [MODULE_EVENT], [MODULE_EVENT]],
  ])("%s", async (_, scopes, types, expected) => {
    expect(await read(scopes, types)).toEqual(expected);
  });

  test("naming a type outside its scopes is refused", async () => {
    const err = await read(["stream:read"], ["follow.received", "moderation.action.taken"]).catch(
      (thrown: unknown) => thrown as Error
    );

    expect(isScopeRefused(err)).toBe(true);
    expect((err as Error).message).toBe(
      "ScopeRefused: listEvents moderation.action.taken requires the scope chat:moderate"
    );
  });
});
