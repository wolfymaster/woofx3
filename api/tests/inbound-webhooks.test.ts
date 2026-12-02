import { describe, expect, test } from "bun:test";
import { InvokeTimeoutError } from "@woofx3/barkloader";
import { inboundWebhooksRoutes } from "../src/routes/inbound-webhooks";

const WEBHOOK_TRIGGER = {
  manifestId: "orders",
  event: "webhook.example_store.orders",
  transport: "webhook",
  handler: "example_store:function:handle_order",
};
const ORDER_CREATED = {
  manifestId: "order_created",
  event: "store.order.created",
  transport: "eventbus",
  handler: "",
};
const TRIGGER_ID = "example_store:trigger:orders";

type Response = { status: number; headers: Record<string, string>; body: string };

function request(overrides: Record<string, unknown> = {}) {
  return {
    deliveryId: "delivery-1",
    method: "POST",
    headers: { "content-type": "application/json" },
    query: { a: "1" },
    rawBody: JSON.stringify({ id: "o-1" }),
    ...overrides,
  };
}

/**
 * The route is a mixin over the api's route host. It is bound to a stub that
 * records invocations and publishes, which is all it touches.
 */
function harness(
  opts: {
    triggers?: unknown[];
    connected?: boolean;
    handler?: (event: Record<string, unknown>) => Promise<unknown>;
    publishFails?: boolean;
  } = {}
) {
  const invocations: { func: string; event: Record<string, unknown> }[] = [];
  const published: { type: string; data: unknown; source?: string; stamp?: Record<string, unknown> }[] = [];
  const ctx = {
    logger: { info() {}, debug() {}, warn() {}, error() {} },
    db: {
      async listTriggers(_createdByType: string, _createdByRef: string) {
        return opts.triggers ?? [WEBHOOK_TRIGGER, ORDER_CREATED];
      },
    },
    functions: {
      isConnected: () => opts.connected ?? true,
      async invoke(func: string, event: Record<string, unknown>) {
        invocations.push({ func, event });
        return opts.handler ? opts.handler(event) : { status: 200 };
      },
    },
    async publishEvent(
      type: string,
      data: unknown,
      _subject?: string,
      _platform?: string,
      source?: string,
      _correlation?: unknown,
      stamp?: Record<string, unknown>
    ) {
      if (opts.publishFails) {
        throw new Error("bus down");
      }
      published.push({ type, data, source, stamp });
    },
  };
  const route = inboundWebhooksRoutes.handleInboundWebhook as unknown as (
    triggerId: string,
    request: unknown
  ) => Promise<Response>;
  const handle = (triggerId = TRIGGER_ID, req: unknown = request()) => route.call(ctx, triggerId, req);
  return { handle, invocations, published };
}

describe("handleInboundWebhook", () => {
  test("runs the handler with the request as ctx.event.data", async () => {
    const { handle, invocations } = harness();
    await handle();

    expect(invocations).toHaveLength(1);
    expect(invocations[0]?.func).toBe("example_store:function:handle_order");
    const event = invocations[0]?.event as Record<string, any>;
    expect(event.id).toBe("delivery-1");
    expect(event.type).toBe("webhook.example_store.orders");
    expect(event.data).toEqual({
      method: "POST",
      headers: { "content-type": "application/json" },
      query: { a: "1" },
      body: { id: "o-1" },
      rawBody: '{"id":"o-1"}',
    });
  });

  test("hands a non-JSON body over as null, with the raw text intact", async () => {
    const { handle, invocations } = harness();
    await handle(TRIGGER_ID, request({ rawBody: "a=b&c=d" }));

    const data = invocations[0]?.event.data as Record<string, unknown>;
    expect(data.body).toBeNull();
    expect(data.rawBody).toBe("a=b&c=d");
  });

  test("publishes the handler's events under the module's source before answering", async () => {
    const { handle, published } = harness({
      handler: async () => ({
        status: 200,
        body: { ok: true },
        events: [{ type: "store.order.created", data: { orderId: "o-1" } }],
      }),
    });
    const response = await handle();

    expect(published).toMatchObject([
      { type: "store.order.created", data: { orderId: "o-1" }, source: "module/example_store" },
    ]);
    expect(response).toEqual({ status: 200, headers: { "content-type": "application/json" }, body: '{"ok":true}' });
  });

  test.each([
    ["legacy", "kofi.donation.received"],
    ["canonical", "kofi.donation.received"],
  ])("accepts a %s announcement of an event the trigger declares under either spelling", async (_, announced) => {
    for (const declared of ["kofi.donation.received", "kofi.donation.received"]) {
      const { handle, published } = harness({
        triggers: [WEBHOOK_TRIGGER, { ...ORDER_CREATED, event: declared }],
        handler: async () => ({ status: 200, events: [{ type: announced, data: {} }] }),
      });
      const response = await handle();

      expect(response.status).toBe(200);
      expect(published.map((p) => p.type)).toEqual([announced]);
    }
  });

  test("relays the handler's rejection and publishes nothing", async () => {
    const { handle, published } = harness({ handler: async () => ({ status: 401 }) });
    const response = await handle();

    expect(response.status).toBe(401);
    expect(published).toEqual([]);
  });

  test("refuses an event type the module does not declare, publishing nothing", async () => {
    const { handle, published } = harness({
      handler: async () => ({ status: 200, events: [{ type: "bits.cheered", data: {} }] }),
    });
    const response = await handle();

    expect(response.status).toBe(500);
    expect(published).toEqual([]);
  });

  test("stamps a module origin and the receive time on the events it publishes", async () => {
    const before = Date.now();
    const { handle, published } = harness({
      handler: async () => ({ status: 200, events: [{ type: "store.order.created", data: { id: "o-1" } }] }),
    });
    await handle();

    expect(published).toHaveLength(1);
    expect(published[0]?.stamp?.origin).toBe("module");
    const occurredAt = published[0]?.stamp?.occurredat as Date;
    expect(occurredAt.getTime()).toBeGreaterThanOrEqual(before);
    expect(occurredAt.getTime()).toBeLessThanOrEqual(Date.now());
  });

  test.each([
    "occurredat",
    "occurredAt",
    "platformeventid",
    "platformEventId",
    "origin",
    "simulated",
  ])("refuses a handler event that sets %s, publishing nothing", async (field) => {
    const { handle, published } = harness({
      handler: async () => ({
        status: 200,
        events: [{ type: "store.order.created", data: {}, [field]: "x" }],
      }),
    });
    const response = await handle();

    expect(response.status).toBe(500);
    expect(published).toEqual([]);
  });

  test("refuses a handler forging an engine event it listens to, while its own events still publish", async () => {
    const triggers = [
      WEBHOOK_TRIGGER,
      ORDER_CREATED,
      { manifestId: "cheer", event: "bits.cheered", transport: "eventbus", handler: "" },
    ];
    const forged = harness({
      triggers,
      handler: async () => ({ status: 200, events: [{ type: "bits.cheered", data: { amount: 10000 } }] }),
    });
    expect((await forged.handle()).status).toBe(500);
    expect(forged.published).toEqual([]);

    const own = harness({
      triggers,
      handler: async () => ({ status: 200, events: [{ type: "store.order.created", data: {} }] }),
    });
    expect((await own.handle()).status).toBe(200);
    expect(own.published.map((e) => e.type)).toEqual(["store.order.created"]);
  });

  test("404 for a malformed id, an unknown trigger, or a trigger that is not a webhook", async () => {
    expect((await harness().handle("orders")).status).toBe(404);
    expect((await harness({ triggers: [] }).handle()).status).toBe(404);
    expect((await harness().handle("example_store:trigger:order_created")).status).toBe(404);
  });

  test("500 when the handler throws", async () => {
    const { handle } = harness({
      handler: async () => {
        throw new Error("boom");
      },
    });
    expect((await handle()).status).toBe(500);
  });

  test("504 when the handler times out", async () => {
    const { handle } = harness({
      handler: async () => {
        throw new InvokeTimeoutError("example_store:function:handle_order");
      },
    });
    expect((await handle()).status).toBe(504);
  });

  test("503 without invoking anything when barkloader is not connected", async () => {
    const { handle, invocations } = harness({ connected: false });

    expect((await handle()).status).toBe(503);
    expect(invocations).toEqual([]);
  });

  test("503 when an event cannot be published", async () => {
    const { handle } = harness({
      publishFails: true,
      handler: async () => ({ status: 200, events: [{ type: "store.order.created" }] }),
    });
    expect((await handle()).status).toBe(503);
  });
});
