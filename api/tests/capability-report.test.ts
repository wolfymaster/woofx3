import { describe, expect, it } from "bun:test";
import { ENGINE_CAPABILITIES_SCHEMA, supportedEngineCapabilities } from "@woofx3/api";
import { EngineEventType } from "@woofx3/api/webhooks";
import { capabilitiesReportedEvent } from "../src/capability-report";
import { EngineEventStream } from "../src/engine-event-stream";
import { DEFAULT_WEBHOOK_CLIENT_CONFIG, WebhookClient } from "../src/webhook-client";

const silent = { debug() {}, info() {}, warn() {}, error() {} } as never;

describe("capabilitiesReportedEvent", () => {
  it("carries the version, schema and sorted ids the engine advertises", () => {
    const event = capabilitiesReportedEvent("v1.2.3", "managed");
    expect(event).toEqual({
      type: EngineEventType.ENGINE_CAPABILITIES_REPORTED,
      version: "v1.2.3",
      schema: ENGINE_CAPABILITIES_SCHEMA,
      enabled: [...supportedEngineCapabilities("managed")].sort(),
    });
  });
});

describe("WebhookClient.shipToEventsTargets", () => {
  async function clientWith(shipped: { url: string; type: string }[]) {
    const clients = [
      {
        clientId: "a",
        description: "a",
        callbackUrl: "",
        callbackToken: "",
        eventsUrl: "https://m.test/a",
        eventsToken: "ta",
      },
      {
        clientId: "b",
        description: "b",
        callbackUrl: "",
        callbackToken: "",
        eventsUrl: "https://m.test/b",
        eventsToken: "tb",
      },
      {
        clientId: "c",
        description: "c",
        callbackUrl: "https://ui.test/cb",
        callbackToken: "",
        eventsUrl: "",
        eventsToken: "",
      },
    ];
    const shipper = {
      ship: (target: { url: string }, envelope: { type: string }) =>
        shipped.push({ url: target.url, type: envelope.type }),
    };
    const wc = new WebhookClient(
      { listClients: async () => ({ clients }) } as never,
      silent,
      new EngineEventStream(silent),
      DEFAULT_WEBHOOK_CLIENT_CONFIG,
      shipper as never
    );
    await wc.refreshCallbackUrls();
    return wc;
  }

  it("ships to every events target and skips callback-only clients", async () => {
    const shipped: { url: string; type: string }[] = [];
    const wc = await clientWith(shipped);
    wc.shipToEventsTargets(capabilitiesReportedEvent("v1", null));
    expect(shipped).toEqual([
      { url: "https://m.test/a", type: "engine.capabilities.reported" },
      { url: "https://m.test/b", type: "engine.capabilities.reported" },
    ]);
  });

  it("ships to one client alone when it is named", async () => {
    const shipped: { url: string; type: string }[] = [];
    const wc = await clientWith(shipped);
    wc.shipToEventsTargets(capabilitiesReportedEvent("v1", null), "b");
    expect(shipped.map((s) => s.url)).toEqual(["https://m.test/b"]);
  });
});
