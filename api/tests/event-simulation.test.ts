import { describe, expect, test } from "bun:test";
import { eventsRoutes } from "../src/routes/events";

type Published = { subject: string; payload: Record<string, unknown>; stamp?: Record<string, unknown> };

/**
 * The routes are mixins over a context that supplies `publishEvent`. Standing
 * up the whole context to assert two fields would test the harness, so the
 * mixin is bound to a stub that records what it was asked to publish.
 */
function harness() {
  const published: Published[] = [];
  const logged: unknown[][] = [];
  const ctx = {
    logger: { info: (...a: unknown[]) => logged.push(a), debug: () => {}, warn: () => {}, error: () => {} },
    async publishEvent(
      eventType: string,
      data: Record<string, unknown>,
      subject?: string,
      platform?: string,
      _source?: string,
      _correlation?: unknown,
      stamp?: Record<string, unknown>
    ) {
      published.push({
        subject: subject ?? eventType,
        payload: { type: eventType, data, platform },
        stamp,
      });
    },
  };
  return {
    published,
    logged,
    routes: eventsRoutes as unknown as Record<string, (...a: unknown[]) => Promise<unknown>>,
    ctx,
  };
}

describe("simulateTwitchEvent", () => {
  // The old implementation published `twitch.${eventType}`, which matched no
  // registered trigger in any vocabulary this engine has had. A simulated
  // event has to be byte-identical to a real one or it exercises a path real
  // events never take.
  test("publishes the event type verbatim, with no platform prefix", async () => {
    const { published, routes, ctx } = harness();
    await routes.simulateTwitchEvent.call(ctx, "follow.received", { userName: "alice" });

    expect(published).toHaveLength(1);
    expect(published[0]?.subject).toBe("follow.received");
    expect(published[0]?.payload.type).toBe("follow.received");
  });

  // Event types are platform-agnostic since the event refactor, so `platform`
  // is the only thing telling a workflow where the event came from. Without
  // it a simulated event cannot satisfy a `${trigger.platform}` filter.
  test("stamps the originating platform", async () => {
    const { published, routes, ctx } = harness();
    await routes.simulateTwitchEvent.call(ctx, "bits.cheered", { amount: 100 });

    expect(published[0]?.payload.platform).toBe("twitch");
  });

  test("carries the event data through unchanged", async () => {
    const { published, routes, ctx } = harness();
    await routes.simulateTwitchEvent.call(ctx, "follow.received", { userName: "bob" });

    expect(published[0]?.payload.data).toEqual({ userName: "bob" });
  });
});

describe("simulation stamping", () => {
  test("a simulated event is marked simulated with a dashboard origin", async () => {
    const { published, routes, ctx } = harness();
    await routes.simulateTwitchEvent.call(ctx, "follow.received", {});

    expect(published[0]?.stamp).toEqual({ origin: "dashboard", simulated: true });
  });

  test("a triggered event is not marked simulated", async () => {
    const { published, routes, ctx } = harness();
    await routes.triggerEvent.call(ctx, "store.order.created", {});

    expect(published[0]?.stamp).toBeUndefined();
  });
});

describe("simulateTwitchEvent guard", () => {
  test.each([
    "db.workflow.created",
    "workflow.action.execute",
    "platform.gateway.send",
    "custom.thing",
    "channel.*",
    "channel.>",
    "",
    "follow.received x",
    "channel.",
    "channel..follow",
  ])("refuses %p and publishes nothing", async (eventType) => {
    const { published, routes, ctx } = harness();
    await expect(routes.simulateTwitchEvent.call(ctx, eventType, {})).rejects.toThrow(/Cannot simulate event/);
    expect(published).toHaveLength(0);
  });

  test("logs the event type without the event data", async () => {
    const { logged, routes, ctx } = harness();
    await routes.simulateTwitchEvent.call(ctx, "follow.received", { secretField: "hunter2" });

    expect(JSON.stringify(logged)).not.toContain("hunter2");
  });
});

describe("triggerEvent guard", () => {
  test.each([
    "workflow.action.execute",
    "workflow.command.execute",
    "platform.gateway.send",
    "platform.capabilities.get",
    "platform.field_options.get",
    "db.workflow.created.x",
    "engine.obs.x",
    "db.command.created",
    "module.installed",
    "command.sr.invoked",
    "custom.*",
    "custom.>",
    "",
    "custom thing",
    "a..b",
    ".x",
    "x.",
  ])("refuses %p and publishes nothing", async (eventType) => {
    const { published, routes, ctx } = harness();
    await expect(routes.triggerEvent.call(ctx, eventType, {})).rejects.toThrow(/Cannot trigger event/);
    expect(published).toHaveLength(0);
  });

  test("names the reservation in the refusal", async () => {
    const { routes, ctx } = harness();
    await expect(routes.triggerEvent.call(ctx, "db.workflow.created", {})).rejects.toThrow(/reserved for the engine/);
  });

  // The generic path was always correct; it must stay platform-free, since a
  // caller firing `db.workflow.created` is not on any platform.
  test("publishes verbatim and stamps no platform", async () => {
    const { published, routes, ctx } = harness();
    await routes.triggerEvent.call(ctx, "custom.thing.happened", { module_id: "x" });

    expect(published[0]?.subject).toBe("custom.thing.happened");
    expect(published[0]?.payload.platform).toBeUndefined();
  });
});
