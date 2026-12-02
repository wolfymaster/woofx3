// Protocol type round-trip tests: P1 (`woofx3.widget`) envelope/boot
// guards and P2 (`woofx3.overlay-events`) frames through JSON — both
// protocols travel as structured-cloned postMessage data or JSON
// WebSocket text, so JSON round-trip fidelity is the contract.

import { describe, expect, it } from "bun:test";
import {
  isOverlayEventsEnvelope,
  makeOverlayEventsEnvelope,
  OVERLAY_EVENTS_PROTOCOL,
  OVERLAY_EVENTS_VERSION,
  type OverlayEventsFrame,
} from "../../api/overlay-events";
import { SDK_VERSION } from "../src/widget-host-shim";
import {
  decodePlacementBoot,
  encodePlacementBoot,
  isWidgetBootPayload,
  isWidgetProtocolEnvelope,
  PROTOCOL_VERSION,
  parseHostToWidgetMessage,
  parseWidgetToHostMessage,
  WIDGET_PROTOCOL,
  type WidgetBootPayload,
  type WidgetProtocolMessage,
} from "../src/widget-protocol";

function jsonRoundTrip<T>(value: T): unknown {
  return JSON.parse(JSON.stringify(value));
}

describe("P1 woofx3.widget — envelope guard", () => {
  const messages: WidgetProtocolMessage[] = [
    {
      proto: WIDGET_PROTOCOL,
      v: PROTOCOL_VERSION,
      nonce: "n1",
      type: "hello",
      instanceId: "inst-1",
      sdkVersion: "0.1.0",
      wants: ["storage", "events", "status"],
    },
    {
      proto: WIDGET_PROTOCOL,
      v: PROTOCOL_VERSION,
      nonce: "n1",
      type: "init",
      settings: { label: "x" },
      capabilities: ["storage"],
    },
    {
      proto: WIDGET_PROTOCOL,
      v: PROTOCOL_VERSION,
      nonce: "n1",
      type: "init.reject",
      reason: "unsupported version",
      supportedVersions: [1],
    },
    { proto: WIDGET_PROTOCOL, v: PROTOCOL_VERSION, nonce: "n1", type: "storage.get", id: "g1", key: "count" },
    {
      proto: WIDGET_PROTOCOL,
      v: PROTOCOL_VERSION,
      nonce: "n1",
      type: "storage.value",
      id: "g1",
      key: "count",
      value: 7,
    },
    { proto: WIDGET_PROTOCOL, v: PROTOCOL_VERSION, nonce: "n1", type: "storage.subscribe", subId: "s1", key: "count" },
    { proto: WIDGET_PROTOCOL, v: PROTOCOL_VERSION, nonce: "n1", type: "storage.unsubscribe", subId: "s1" },
    {
      proto: WIDGET_PROTOCOL,
      v: PROTOCOL_VERSION,
      nonce: "n1",
      type: "storage.changed",
      subId: "s1",
      key: "count",
      value: { n: 8 },
      occurredAt: "2026-06-12T00:00:00Z",
    },
    { proto: WIDGET_PROTOCOL, v: PROTOCOL_VERSION, nonce: "n1", type: "events.subscribe", subId: "e1" },
    {
      proto: WIDGET_PROTOCOL,
      v: PROTOCOL_VERSION,
      nonce: "n1",
      type: "events.subscribe",
      subId: "e2",
      types: ["follow.received"],
      queue: { retryTimeoutMs: 5000, maxInFlight: 1, autoComplete: false, priorityExpr: "data.amount ?? 0" },
    },
    { proto: WIDGET_PROTOCOL, v: PROTOCOL_VERSION, nonce: "n1", type: "events.unsubscribe", subId: "e1" },
    {
      proto: WIDGET_PROTOCOL,
      v: PROTOCOL_VERSION,
      nonce: "n1",
      type: "event.deliver",
      subId: "e1",
      event: {
        type: "follow.received",
        source: "twitch",
        time: "2026-06-12T00:00:00Z",
        data: { userName: "wolfy" },
        eventId: "evt-1",
      },
    },
    { proto: WIDGET_PROTOCOL, v: PROTOCOL_VERSION, nonce: "n1", type: "event.complete", subId: "e1", eventId: "evt-1" },
    {
      proto: WIDGET_PROTOCOL,
      v: PROTOCOL_VERSION,
      nonce: "n1",
      type: "status.report",
      key: "count",
      value: 9,
      ts: "2026-06-12T00:00:00Z",
    },
    { proto: WIDGET_PROTOCOL, v: PROTOCOL_VERSION, nonce: "n1", type: "dispose", reason: "scene updated" },
    { proto: WIDGET_PROTOCOL, v: PROTOCOL_VERSION, nonce: "n1", type: "ping", ts: 1718150400000 },
    { proto: WIDGET_PROTOCOL, v: PROTOCOL_VERSION, nonce: "n1", type: "pong", ts: 1718150400000 },
  ];

  it("every message type survives JSON round-trip and passes the guard", () => {
    for (const message of messages) {
      const decoded = jsonRoundTrip(message);
      expect(isWidgetProtocolEnvelope(decoded)).toBe(true);
      expect(decoded).toEqual(message as unknown as Record<string, unknown>);
    }
  });

  it("rejects wrong proto, wrong version, and missing nonce", () => {
    expect(isWidgetProtocolEnvelope({ proto: "other", v: 1, type: "hello", nonce: "n" })).toBe(false);
    expect(isWidgetProtocolEnvelope({ proto: WIDGET_PROTOCOL, v: 2, type: "hello", nonce: "n" })).toBe(false);
    expect(isWidgetProtocolEnvelope({ proto: WIDGET_PROTOCOL, v: 1, type: "hello" })).toBe(false);
    expect(isWidgetProtocolEnvelope({ proto: WIDGET_PROTOCOL, v: 1, type: "", nonce: "n" })).toBe(false);
    expect(isWidgetProtocolEnvelope(null)).toBe(false);
    expect(isWidgetProtocolEnvelope("hello")).toBe(false);
  });
});

describe("P1 woofx3.widget — boot payload guard", () => {
  const boot: WidgetBootPayload = {
    v: PROTOCOL_VERSION,
    nonce: "n1",
    instanceId: "inst-1",
    moduleId: "mod-1",
    widgetCanonicalId: "mod-1:widget:w1",
    surface: "scene",
    settings: { label: "x" },
    capabilities: ["storage"],
    resourceBaseUrl: "https://cdn.example.test/modules/mod-1/abc123/widgets/w1/",
  };

  it("accepts a valid payload (with and without the optional canonical id)", () => {
    expect(isWidgetBootPayload(jsonRoundTrip(boot))).toBe(true);
    const { widgetCanonicalId, ...minimal } = boot;
    expect(isWidgetBootPayload(jsonRoundTrip(minimal))).toBe(true);
  });

  it("rejects missing or mis-typed required fields", () => {
    expect(isWidgetBootPayload({ ...boot, v: 99 })).toBe(false);
    expect(isWidgetBootPayload({ ...boot, nonce: "" })).toBe(false);
    expect(isWidgetBootPayload({ ...boot, instanceId: undefined })).toBe(false);
    expect(isWidgetBootPayload({ ...boot, moduleId: 7 })).toBe(false);
    expect(isWidgetBootPayload({ ...boot, surface: undefined })).toBe(false);
    expect(isWidgetBootPayload({ ...boot, surface: "overlay" })).toBe(false);
    expect(isWidgetBootPayload({ ...boot, settings: null })).toBe(false);
    expect(isWidgetBootPayload({ ...boot, capabilities: "storage" })).toBe(false);
    expect(isWidgetBootPayload({ ...boot, resourceBaseUrl: "" })).toBe(false);
    expect(isWidgetBootPayload({ ...boot, resourceBaseUrl: undefined })).toBe(false);
    expect(isWidgetBootPayload(null)).toBe(false);
  });
});

describe("P2 woofx3.overlay-events — frame round-trip", () => {
  const frames: OverlayEventsFrame[] = [
    {
      kind: "storage",
      id: "evt-1",
      moduleId: "spotify_sr",
      key: "now_playing",
      value: { track: "song" },
      previousValue: null,
      occurredAt: "2026-06-12T00:00:00Z",
    },
    {
      kind: "event",
      type: "follow.received",
      source: "twitch",
      time: "2026-06-12T00:00:00Z",
      data: { userName: "wolfy" },
    },
    { kind: "scene.updated", sceneId: "scene-1", revision: 4 },
    { kind: "control", action: "token.revoked" },
    { kind: "control", action: "reconnect" },
    { kind: "attach.ready", token: "ovl_abc123" },
    { kind: "attach.ack", v: 1 },
  ];

  it("every frame kind survives JSON round-trip inside the envelope", () => {
    for (const frame of frames) {
      const envelope = makeOverlayEventsEnvelope(frame);
      expect(envelope.proto).toBe(OVERLAY_EVENTS_PROTOCOL);
      expect(envelope.v).toBe(OVERLAY_EVENTS_VERSION);
      const decoded = jsonRoundTrip(envelope);
      expect(isOverlayEventsEnvelope(decoded)).toBe(true);
      expect(decoded).toEqual(envelope as unknown as Record<string, unknown>);
    }
  });

  it("rejects wrong proto / version / unknown frame kind / missing frame", () => {
    const good = makeOverlayEventsEnvelope({ kind: "control", action: "reconnect" });
    expect(isOverlayEventsEnvelope({ ...good, proto: "woofx3.widget" })).toBe(false);
    expect(isOverlayEventsEnvelope({ ...good, v: 2 })).toBe(false);
    expect(isOverlayEventsEnvelope({ ...good, frame: { kind: "mystery" } })).toBe(false);
    expect(isOverlayEventsEnvelope({ ...good, frame: null })).toBe(false);
    expect(isOverlayEventsEnvelope({ proto: OVERLAY_EVENTS_PROTOCOL, v: 1 })).toBe(false);
    expect(isOverlayEventsEnvelope(null)).toBe(false);
  });
});

describe("placement boot in the fragment", () => {
  it("round-trips through the fragment, text of any script included", () => {
    const boot = { nonce: "n-1", instanceId: "w_1", settings: { text: "Ça va? 🎉 <b>" }, linkedResources: {} };
    const hash = "#" + encodePlacementBoot(boot);
    expect(hash.startsWith("#boot=")).toBe(true);
    expect(hash.slice("#boot=".length)).not.toMatch(/[+/=]/);
    expect(decodePlacementBoot(hash)).toEqual(boot);
  });

  it("finds it beside other fragment parameters", () => {
    const encoded = encodePlacementBoot({ nonce: "n", instanceId: "i", settings: {} });
    expect(decodePlacementBoot(`#a=1&${encoded}&b=2`)).toEqual({ nonce: "n", instanceId: "i", settings: {} });
  });

  it("is null for no fragment, garbage, or a non-object", () => {
    expect(decodePlacementBoot("")).toBeNull();
    expect(decodePlacementBoot("#boot=%%%")).toBeNull();
    expect(decodePlacementBoot("#boot=" + btoa("[1]"))).toBeNull();
  });
});

describe("parseWidgetToHostMessage and parseHostToWidgetMessage", () => {
  const nonce = "n-1";
  const env = (type: string, extra: Record<string, unknown> = {}, v: unknown = PROTOCOL_VERSION) => ({
    proto: WIDGET_PROTOCOL,
    v,
    nonce,
    type,
    ...extra,
  });

  it("reads each side's messages typed, with defaults for optional fields", () => {
    expect(parseWidgetToHostMessage(env("storage.get", { id: "g1", key: "count" }), nonce)).toMatchObject({
      type: "storage.get",
      id: "g1",
      key: "count",
    });
    expect(parseWidgetToHostMessage(env("status.report", { key: "k", value: 1 }), nonce)).toMatchObject({ ts: "" });
    expect(parseHostToWidgetMessage(env("asset.error", { id: "a1", code: "bogus" }), nonce)).toMatchObject({
      code: "unavailable",
    });
  });

  it("keeps only the queue settings it understands", () => {
    const msg = parseWidgetToHostMessage(
      env("events.subscribe", { subId: "s1", queue: { maxInFlight: 2.7, retryTimeoutMs: -1, extra: true } }),
      nonce
    );
    expect(msg).toMatchObject({ type: "events.subscribe", queue: { maxInFlight: 2 } });
  });

  it("refuses another channel's messages, malformed ones, and unknown types", () => {
    expect(parseWidgetToHostMessage(env("storage.get", { id: "g1", key: "k" }), "other")).toBeNull();
    expect(parseWidgetToHostMessage(env("storage.get", { key: "k" }), nonce)).toBeNull();
    expect(parseWidgetToHostMessage(env("event.complete", { subId: "s1" }), nonce)).toBeNull();
    expect(parseWidgetToHostMessage(env("made.up"), nonce)).toBeNull();
    expect(parseHostToWidgetMessage(env("asset.value", { id: "a1", bytes: "not bytes" }), nonce)).toBeNull();
    expect(parseHostToWidgetMessage(env("event.deliver", { subId: "s1", event: { type: "x" } }), nonce)).toBeNull();
  });

  it("reads hello and init.reject at any version, and everything else only at this one", () => {
    expect(parseWidgetToHostMessage(env("hello", {}, 2), nonce)).toMatchObject({ type: "hello", v: 2 });
    expect(parseHostToWidgetMessage(env("init.reject", { reason: "old" }, 3), nonce)).toMatchObject({ v: 3 });
    expect(parseHostToWidgetMessage(env("init", {}, 2), nonce)).toBeNull();
    expect(parseWidgetToHostMessage(env("hello", {}, "1"), nonce)).toBeNull();
  });
});

describe("SDK_VERSION", () => {
  it("is the package's version", async () => {
    const pkg = (await Bun.file(new URL("../package.json", import.meta.url)).json()) as { version: string };
    expect(SDK_VERSION).toBe(pkg.version);
  });
});
