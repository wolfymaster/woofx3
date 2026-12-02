import { describe, expect, it, mock } from "bun:test";
import type { CompositionPreviewTokenReply } from "@woofx3/common/cloudevents/Scene/composition-preview";
import type { SceneRepairReply } from "@woofx3/common/cloudevents/Scene/editor";
import { MetricsHarness } from "@woofx3/common/logging/metrics-testing";
import { reportAlertNotPlayed } from "../src/events/alert-dispatch";
import { AlertMetrics } from "../src/events/alert-metrics";
import { SeenAlerts } from "../src/events/seen-alerts";
import { initSubscriptions, notifySceneUpdated } from "../src/nats-subscriptions";

function fakeLogger() {
  return { debug: () => {}, info: () => {}, warn: () => {}, error: () => {} } as any;
}

type LifecycleRequest = {
  id: string;
  envelopeId: string;
  status: string;
  error: string;
};

function writer(result: () => Promise<unknown> = async () => ({})) {
  const calls: LifecycleRequest[] = [];
  return {
    calls,
    client: {
      updateAlertLifecycle: (req: LifecycleRequest) => {
        calls.push(req);
        return result();
      },
    },
  };
}

describe("reportAlertNotPlayed", () => {
  it("records the refusal against the row the engine recorded", async () => {
    const { calls, client } = writer();

    await reportAlertNotPlayed(client, fakeLogger(), {
      target: { rowId: "row-1", envelopeId: "env-1" },
      reason: "layout must be an object, got nothing",
    });

    expect(calls).toEqual([
      {
        id: "row-1",
        envelopeId: "env-1",
        status: "failed",
        error: "layout must be an object, got nothing",
      },
    ]);
  });

  // The engine writes the row best-effort, so an alert published without one
  // answers NOT_FOUND. That is the expected case, not a fault — and throwing
  // here would kill the subscription and stop every alert behind it.
  it("survives a missing row without throwing", async () => {
    const debug = mock((_message: string, _meta?: unknown) => {});
    const logger = { ...fakeLogger(), debug };
    const { client } = writer(async () => {
      throw new Error("db.updateAlertLifecycle: not_found: alert not found for envelope");
    });

    await reportAlertNotPlayed(client, logger, {
      target: { rowId: "", envelopeId: "env-1" },
      reason: "the layout contains no widgets",
    });

    expect(debug).toHaveBeenCalledTimes(1);
  });

  // A correct alert nobody was listening for is still worth reporting: from
  // the browser it is indistinguishable from one that was never sent.
  it("carries the target name when nothing was listening", async () => {
    const { calls, client } = writer();

    await reportAlertNotPlayed(client, fakeLogger(), {
      target: { rowId: "row-1", envelopeId: "env-1" },
      reason: 'no alert widget named "sidebar" on a running scene',
    });

    expect(calls[0]?.error).toBe('no alert widget named "sidebar" on a running scene');
    expect(calls[0]?.status).toBe("failed");
  });
});

describe("notifySceneUpdated", () => {
  function documents() {
    const refreshed: string[] = [];
    return {
      refreshed,
      scenes: {
        refresh: async (sceneId: string) => {
          refreshed.push(sceneId);
        },
      },
    };
  }

  it("hands the save of the scene the db event names to the scene documents", () => {
    const { refreshed, scenes } = documents();

    expect(notifySceneUpdated(scenes, { data: { id: "scene-1" } })).toBe("scene-1");

    expect(refreshed).toEqual(["scene-1"]);
  });

  it("hands on nothing for an event without a scene id", () => {
    const { refreshed, scenes } = documents();

    expect(notifySceneUpdated(scenes, { data: {} })).toBeNull();
    expect(notifySceneUpdated(scenes, {})).toBeNull();

    expect(refreshed).toEqual([]);
  });
});

describe("alert queue control subjects", () => {
  /** A bus that records each subscription, so a test can deliver a request to one. */
  function fakeNats() {
    const handlers = new Map<string, (msg: any) => unknown>();
    return {
      handlers,
      nats: {
        subscribe: async (subject: string, handler: (msg: any) => unknown) => {
          handlers.set(subject, handler);
          return {};
        },
      },
    };
  }

  async function request(handlers: Map<string, (msg: any) => unknown>, subject: string, body: unknown) {
    let reply: unknown = null;
    await handlers.get(subject)!({
      subject,
      reply: "_INBOX.test",
      json: () => body,
      respond: (data: Uint8Array) => {
        reply = JSON.parse(new TextDecoder().decode(data));
        return true;
      },
    });
    return reply;
  }

  async function wire(
    deliveryStore: Record<string, unknown>,
    db: Record<string, unknown> = {},
    previewToken: () => Promise<CompositionPreviewTokenReply> = async () => ({ ok: false, reason: "unused" }),
    repair: (sceneId: string) => Promise<SceneRepairReply> = async () => ({ ok: true, backups: 0 })
  ) {
    const { handlers, nats } = fakeNats();
    await initSubscriptions({
      nats: nats as any,
      db: db as any,
      host: {} as any,
      deliveryStore: deliveryStore as any,
      framing: { frameAlert: async () => ({}) },
      alertMetrics: new AlertMetrics(new MetricsHarness().meter),
      moduleState: {} as any,
      resolver: {} as any,
      sceneDocuments: {
        refresh: async () => {},
        applyChange: async () => ({ ok: true as const }),
        published: async () => null,
        repair,
      },
      editorToken: async () => ({ ok: false, reason: "unused" }),
      previewToken,
      logger: fakeLogger(),
    });
    return handlers;
  }

  it("answers skip, clear, replay and state with a refusal when no overlay is open", async () => {
    const handlers = await wire({ connectedSceneIds: () => [] });

    expect(await request(handlers, "engine.widget_queue.skip", {})).toEqual({
      ok: false,
      skipped: 0,
      reason: "no overlay is open",
    });
    expect(await request(handlers, "engine.widget_queue.clear", {})).toEqual({
      ok: false,
      cleared: 0,
      reason: "no overlay is open",
    });
    expect(await request(handlers, "engine.widget_queue.replay", { id: "row-1" })).toEqual({
      ok: false,
      reason: "no overlay is open",
    });
    expect(await request(handlers, "widget.queue.state", {})).toEqual({
      ok: false,
      playing: [],
      waiting: [],
      reason: "no overlay is open",
    });
  });

  it("answers the alert queue controls under their canonical subjects too", async () => {
    const handlers = await wire({ connectedSceneIds: () => [] });

    expect(await request(handlers, "engine.widget_queue.skip", {})).toEqual({
      ok: false,
      skipped: 0,
      reason: "no overlay is open",
    });
    expect(await request(handlers, "engine.widget_queue.clear", {})).toEqual({
      ok: false,
      cleared: 0,
      reason: "no overlay is open",
    });
    expect(await request(handlers, "engine.widget_queue.replay", { id: "row-1" })).toEqual({
      ok: false,
      reason: "no overlay is open",
    });
  });

  // The queue read is a request with no rename row yet, so it has one subject.
  it("answers the queue read on its one subject", async () => {
    const handlers = await wire({ connectedSceneIds: () => [] });

    expect([...handlers.keys()].filter((subject) => subject.includes("queue.state"))).toEqual(["widget.queue.state"]);
  });

  it("hears alerts and scene commands under both spellings", async () => {
    const handlers = await wire({ connectedSceneIds: () => [] });

    for (const subject of [
      "engine.alert.enqueue",
      "engine.alert.enqueue",
      "engine.scene.apply",
      "engine.scene.apply",
      "engine.scene.repair",
    ]) {
      expect(handlers.has(subject)).toBe(true);
    }
  });

  it("repairs the scene a request names, and answers a repair that threw as failed", async () => {
    const repaired: string[] = [];
    const handlers = await wire({}, {}, undefined, async (sceneId) => {
      repaired.push(sceneId);
      if (sceneId === "broken") {
        throw new Error("load failed");
      }
      return { ok: true, backups: 2 };
    });

    expect(await request(handlers, "engine.scene.repair", { sceneId: "s1" })).toEqual({ ok: true, backups: 2 });
    expect(await request(handlers, "engine.scene.repair", { sceneId: "broken" })).toMatchObject({
      ok: false,
      reason: "failed",
    });
    expect(await request(handlers, "engine.scene.repair", {})).toMatchObject({ ok: false, reason: "not_found" });
    expect(repaired).toEqual(["s1", "broken"]);
  });

  it("answers a failure it did not expect instead of leaving the caller to time out", async () => {
    const handlers = await wire({
      connectedSceneIds: () => {
        throw new Error("store unavailable");
      },
    });

    expect(await request(handlers, "engine.widget_queue.skip", {})).toEqual({ ok: false, reason: "store unavailable" });
  });

  // Workflows can publish to arbitrary subjects; a plain publish must not be
  // able to skip, clear or replay anything.
  it("ignores a publish that is not a request", async () => {
    let touched = false;
    const handlers = await wire({
      connectedSceneIds: () => {
        touched = true;
        return ["scene-1"];
      },
    });
    let responded = false;
    for (const subject of [
      "engine.widget_queue.skip",
      "engine.widget_queue.clear",
      "engine.widget_queue.replay",
      "widget.queue.state",
    ]) {
      await handlers.get(subject)!({
        subject,
        json: () => ({ id: "row-1" }),
        respond: () => {
          responded = true;
          return false;
        },
      });
    }

    expect(touched).toBe(false);
    expect(responded).toBe(false);
  });

  it("answers the api's request for a composition preview token", async () => {
    const handlers = await wire({}, {}, async () => ({
      ok: true,
      token: "preview-token",
      expiresInSeconds: 300,
      path: "/preview/composition",
    }));

    expect(await request(handlers, "engine.scene.composition-preview-token", {})).toEqual({
      ok: true,
      token: "preview-token",
      expiresInSeconds: 300,
      path: "/preview/composition",
    });
  });

  it("refuses a replay without an id", async () => {
    const handlers = await wire({ connectedSceneIds: () => ["scene-1"] });

    expect(await request(handlers, "engine.widget_queue.replay", null)).toEqual({
      ok: false,
      reason: "alert id is required",
    });
  });
});

describe("module setting changes", () => {
  async function wire() {
    const handlers = new Map<string, (msg: any) => unknown>();
    const settingsUpdated: string[] = [];
    await initSubscriptions({
      nats: {
        subscribe: async (subject: string, handler: (msg: any) => unknown) => {
          handlers.set(subject, handler);
          return {};
        },
      } as any,
      db: {} as any,
      host: {} as any,
      deliveryStore: {} as any,
      framing: { frameAlert: async () => ({}) },
      alertMetrics: new AlertMetrics(new MetricsHarness().meter),
      moduleState: {
        settingUpdated: async (moduleId: string, key: string) => {
          settingsUpdated.push(`${moduleId}/${key}`);
        },
      } as any,
      resolver: {} as any,
      sceneDocuments: {
        refresh: async () => {},
        applyChange: async () => ({ ok: true as const }),
        published: async () => null,
        repair: async () => ({ ok: true as const, backups: 0 }),
      },
      editorToken: async () => ({ ok: false, reason: "unused" }),
      previewToken: async () => ({ ok: false, reason: "unused" }),
      logger: fakeLogger(),
    });
    const deliver = (data: unknown) => {
      const handler = handlers.get("db.module_setting.updated");
      if (!handler) {
        throw new Error("db.module_setting.updated is not subscribed");
      }
      return handler({ subject: "db.module_setting.updated", json: () => ({ data }) });
    };
    return { deliver, settingsUpdated };
  }

  it("hands every module's changed setting to the widgets reading it", async () => {
    const { deliver, settingsUpdated } = await wire();
    await deliver({ moduleId: "woofx3_wheel_spin", key: "items" });
    await deliver({ moduleId: "woofx3_wheel_spin" });
    expect(settingsUpdated).toEqual(["woofx3_wheel_spin/items"]);
  });
});

describe("OBS subjects", () => {
  // The connectors host answers these; a second responder here would race it.
  it("subscribes to none of the subjects the connectors host's obs adapter answers or hears", async () => {
    const subjects: string[] = [];
    await initSubscriptions({
      nats: {
        subscribe: async (subject: string) => {
          subjects.push(subject);
          return {};
        },
      } as never,
      db: {} as never,
      host: {} as never,
      deliveryStore: {} as never,
      framing: { frameAlert: async () => ({}) },
      alertMetrics: new AlertMetrics(new MetricsHarness().meter),
      moduleState: {} as never,
      resolver: {} as never,
      sceneDocuments: {
        refresh: async () => {},
        applyChange: async () => ({ ok: true as const }),
        published: async () => null,
        repair: async () => ({ ok: true as const, backups: 0 }),
      },
      editorToken: async () => ({ ok: false, reason: "unused" }),
      previewToken: async () => ({ ok: false, reason: "unused" }),
      logger: fakeLogger(),
    });
    expect(subjects.length).toBeGreaterThan(0);
    expect(
      subjects.filter((subject) => subject.startsWith("engine.obs.") || subject.startsWith("engine.relay."))
    ).toEqual([]);
  });
});

describe("SeenAlerts", () => {
  it("claims an id once, forgets the oldest past its capacity, and lets a released id be claimed again", () => {
    const seen = new SeenAlerts(2);

    expect(seen.claim("a")).toBe(true);
    expect(seen.claim("a")).toBe(false);
    expect(seen.claim("b")).toBe(true);
    expect(seen.claim("c")).toBe(true);
    expect(seen.claim("a")).toBe(true);
    seen.release("a");
    expect(seen.claim("a")).toBe(true);
  });

  it("refuses a capacity that holds nothing", () => {
    expect(() => new SeenAlerts(0)).toThrow("positive whole number");
  });
});
