import { describe, expect, test } from "bun:test";
import { TransportRegistry } from "./registry";
import { type EventTransport, TRANSPORT_IDS } from "./types";

const transport = {} as EventTransport;

describe("TransportRegistry", () => {
  test("creates the transport registered under an id", () => {
    const registry = new TransportRegistry();
    registry.register(TRANSPORT_IDS.Direct, () => transport);

    expect(registry.create(TRANSPORT_IDS.Direct)).toBe(transport);
  });

  test("refuses an id nothing is registered under, naming the available ids", () => {
    const registry = new TransportRegistry();
    registry.register(TRANSPORT_IDS.Direct, () => transport);

    expect(() => registry.create(TRANSPORT_IDS.Proxy)).toThrow(/proxy.*available: direct/);
  });

  test("refuses to register an id twice", () => {
    const registry = new TransportRegistry();
    registry.register(TRANSPORT_IDS.Direct, () => transport);

    expect(() => registry.register(TRANSPORT_IDS.Direct, () => transport)).toThrow(/registered twice/);
  });
});
