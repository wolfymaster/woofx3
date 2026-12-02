// Shim round-trip tests over a simulated parent/child window pair —
// no jsdom; the shim takes injectable `windowRef` / `parentRef`.

import { afterEach, describe, expect, it, mock, spyOn } from "bun:test";
import {
  HELLO_RETRY_INTERVAL_MS,
  installWidgetHostShim,
  SDK_VERSION,
  type ShimMessageEvent,
  type ShimParentWindow,
  type ShimWindow,
} from "../src/widget-host-shim";
import {
  encodePlacementBoot,
  isWidgetProtocolEnvelope,
  PROTOCOL_VERSION,
  WIDGET_PROTOCOL,
  type WidgetBootPayload,
} from "../src/widget-protocol";

const NONCE = "nonce-test-1234";

function makeBoot(overrides: Partial<WidgetBootPayload> = {}): WidgetBootPayload {
  return {
    v: PROTOCOL_VERSION,
    nonce: NONCE,
    instanceId: "inst-1",
    moduleId: "mod-1",
    widgetCanonicalId: "mod-1:widget:w1",
    surface: "scene",
    settings: { label: "watchers", accent: "#fff" },
    capabilities: ["storage", "events", "status"],
    resourceBaseUrl: "https://cdn.example.test/modules/mod-1/abc123/widgets/w1/",
    ...overrides,
  };
}

interface Harness {
  windowRef: ShimWindow;
  /** Fire a non-message window event (`load`, `DOMContentLoaded`). */
  fire(type: string): void;
  parent: ShimParentWindow & { messages: Array<{ data: unknown; origin: string }> };
  /** Simulate a message arriving in the child window. */
  deliver(data: unknown, source?: unknown): void;
  /** Messages of a given P1 type the child has posted to the parent. */
  sent(type: string): Array<Record<string, unknown>>;
  listenerCount(): number;
}

function makeHarness(boot: unknown, hash = ""): Harness {
  const listeners: Array<(event: ShimMessageEvent) => void> = [];
  const others = new Map<string, Array<(event: ShimMessageEvent) => void>>();
  const parent = {
    messages: [] as Array<{ data: unknown; origin: string }>,
    postMessage(message: unknown, targetOrigin: string): void {
      parent.messages.push({ data: message, origin: targetOrigin });
    },
  };
  const windowRef: ShimWindow = {
    __WOOFX3_WIDGET_BOOT__: boot,
    location: { hash },
    addEventListener(type, listener): void {
      if (type === "message") {
        listeners.push(listener);
        return;
      }
      others.set(type, [...(others.get(type) ?? []), listener]);
    },
    removeEventListener(type, listener): void {
      if (type !== "message") {
        others.set(
          type,
          (others.get(type) ?? []).filter((l) => l !== listener)
        );
        return;
      }
      const idx = listeners.indexOf(listener);
      if (idx >= 0) {
        listeners.splice(idx, 1);
      }
    },
  };
  return {
    windowRef,
    fire(type: string): void {
      for (const listener of others.get(type) ?? []) {
        listener({ source: null, data: null });
      }
    },
    parent,
    deliver(data: unknown, source: unknown = parent): void {
      for (const listener of listeners.slice()) {
        listener({ source, data });
      }
    },
    sent(type: string): Array<Record<string, unknown>> {
      return parent.messages
        .map((m) => m.data as Record<string, unknown>)
        .filter((m) => m !== null && typeof m === "object" && m.type === type);
    },
    listenerCount(): number {
      return listeners.length;
    },
  };
}

function fromParent(body: Record<string, unknown>): Record<string, unknown> {
  return { proto: WIDGET_PROTOCOL, v: PROTOCOL_VERSION, nonce: NONCE, ...body };
}

function initMsg(): Record<string, unknown> {
  return fromParent({ type: "init", settings: {}, capabilities: [] });
}

function install(h: Harness) {
  return installWidgetHostShim({ windowRef: h.windowRef, parentRef: h.parent });
}

const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

afterEach(() => {
  mock.restore();
});

describe("installWidgetHostShim — boot + handshake", () => {
  it("defines widgetHost synchronously with frozen boot settings", () => {
    const h = makeHarness(makeBoot());
    const host = install(h);
    expect(host).not.toBeNull();
    expect(h.windowRef.widgetHost).toBe(host!);
    expect(host!.moduleId).toBe("mod-1");
    expect(host!.instanceId).toBe("inst-1");
    expect(host!.settings.label).toBe("watchers");
    expect(Object.isFrozen(host!.settings)).toBe(true);
  });

  it("host.theme is null for a widget without a theme contract", () => {
    const host = install(makeHarness(makeBoot()))!;
    expect(host.theme).toBeNull();
  });

  it("host.theme carries the boot payload's theme, frozen", () => {
    const theme = {
      id: "neonpack:theme:neon",
      contractVersion: 1,
      variables: { accent: "#ff2bd6" },
      assets: { background: "https://engine.test/grid.webm", endSound: null },
      defaultAssets: { background: null, endSound: null },
      fallback: null,
    };
    const host = install(makeHarness(makeBoot({ theme })))!;
    expect(host.theme).toEqual(theme);
    expect(Object.isFrozen(host.theme)).toBe(true);
    expect(Object.isFrozen(host.theme!.variables)).toBe(true);
  });

  it("rejects a boot payload whose theme is malformed", () => {
    const errorSpy = spyOn(console, "error").mockImplementation(() => {});
    const bad = { id: 7, contractVersion: 1, variables: {}, assets: {}, defaultAssets: {}, fallback: null };
    const host = install(makeHarness(makeBoot({ theme: bad as never })));
    expect(host).toBeNull();
    expect(errorSpy).toHaveBeenCalledTimes(1);
  });

  it("getResourceUrl joins the boot payload's resourceBaseUrl and a path, tolerating extra/missing slashes", () => {
    const h = makeHarness(makeBoot({ resourceBaseUrl: "https://cdn.example.test/modules/mod-1/abc123/widgets/w1/" }));
    const host = install(h)!;
    expect(host.getResourceUrl("asset.png")).toBe("https://cdn.example.test/modules/mod-1/abc123/widgets/w1/asset.png");
    expect(host.getResourceUrl("/asset.png")).toBe(
      "https://cdn.example.test/modules/mod-1/abc123/widgets/w1/asset.png"
    );
    const h2 = makeHarness(makeBoot({ resourceBaseUrl: "https://cdn.example.test/w1" }));
    const host2 = install(h2)!;
    expect(host2.getResourceUrl("asset.png")).toBe("https://cdn.example.test/w1/asset.png");
  });

  it("posts a valid hello immediately with targetOrigin '*'", () => {
    const h = makeHarness(makeBoot());
    install(h);
    expect(h.parent.messages.length).toBe(1);
    expect(h.parent.messages[0]!.origin).toBe("*");
    const hello = h.sent("hello")[0]!;
    expect(isWidgetProtocolEnvelope(hello)).toBe(true);
    expect(hello.nonce).toBe(NONCE);
    expect(hello.instanceId).toBe("inst-1");
    expect(hello.sdkVersion).toBe(SDK_VERSION);
    expect(hello.wants).toEqual(["storage", "events", "status", "settings", "assets"]);
    expect("moduleId" in hello).toBe(false);
  });

  it("re-posts hello every 250ms until init arrives, then stops", async () => {
    const h = makeHarness(makeBoot());
    install(h);
    await sleep(HELLO_RETRY_INTERVAL_MS * 2 + 80);
    const before = h.sent("hello").length;
    expect(before).toBeGreaterThanOrEqual(2);

    h.deliver(initMsg());
    await sleep(HELLO_RETRY_INTERVAL_MS + 80);
    expect(h.sent("hello").length).toBe(before);
  });

  it("fails loud and installs nothing when the boot payload is missing", () => {
    const errorSpy = spyOn(console, "error").mockImplementation(() => {});
    const h = makeHarness(undefined);
    const host = install(h);
    expect(host).toBeNull();
    expect(h.windowRef.widgetHost).toBeUndefined();
    expect(errorSpy).toHaveBeenCalledTimes(1);
    expect(h.parent.messages.length).toBe(0);
  });

  it("rejects a malformed boot payload (wrong v / missing nonce)", () => {
    const errorSpy = spyOn(console, "error").mockImplementation(() => {});
    const h = makeHarness({ ...makeBoot(), v: 99 });
    expect(install(h)).toBeNull();
    const h2 = makeHarness({ ...makeBoot(), nonce: "" });
    expect(install(h2)).toBeNull();
    expect(errorSpy).toHaveBeenCalledTimes(2);
  });

  it("init.reject is terminal: hello stops and the queue is dropped", async () => {
    const errorSpy = spyOn(console, "error").mockImplementation(() => {});
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    host.reportStatus("count", 1);
    h.deliver(fromParent({ type: "init.reject", reason: "unsupported version", supportedVersions: [2] }));
    expect(errorSpy).toHaveBeenCalledTimes(1);
    await sleep(HELLO_RETRY_INTERVAL_MS + 80);
    const helloCount = h.sent("hello").length;
    expect(helloCount).toBe(1);
    // A late init must not flush the dropped queue.
    h.deliver(initMsg());
    expect(h.sent("status.report").length).toBe(0);
  });
});

describe("installWidgetHostShim — capabilities", () => {
  it("reports what the boot payload offers until init says what the frame gets", () => {
    const h = makeHarness(makeBoot({ capabilities: ["storage", "events", "status", "bogus"] }));
    const host = install(h)!;
    expect(host.capabilities).toEqual(["storage", "events", "status"]);

    h.deliver(fromParent({ type: "init", settings: {}, capabilities: ["events", "status", "assets"] }));
    expect(host.capabilities).toEqual(["events", "status", "assets"]);
  });
});

describe("installWidgetHostShim — queueing", () => {
  it("queues outgoing calls before init and flushes them in order on init", () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    host.reportStatus("count", 1);
    void host.storage.get("count");
    host.storage.subscribe("goal", () => {});
    // Only the hello has gone out so far.
    expect(h.parent.messages.length).toBe(1);

    h.deliver(initMsg());
    const types = h.parent.messages.map((m) => (m.data as Record<string, unknown>).type).filter((t) => t !== "hello");
    expect(types).toEqual(["status.report", "storage.get", "storage.subscribe"]);
  });
});

describe("installWidgetHostShim — storage", () => {
  it("storage.get correlates concurrent reads by id", async () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());

    const pCount = host.storage.get("count");
    const pGoal = host.storage.get("goal");
    const gets = h.sent("storage.get");
    expect(gets.length).toBe(2);
    const countId = gets.find((g) => g.key === "count")!.id as string;
    const goalId = gets.find((g) => g.key === "goal")!.id as string;
    expect(countId).not.toBe(goalId);

    // Answer out of order to prove correlation is by id, not arrival.
    h.deliver(fromParent({ type: "storage.value", id: goalId, key: "goal", value: 100 }));
    h.deliver(fromParent({ type: "storage.value", id: countId, key: "count", value: 7 }));
    expect(await pCount).toBe(7);
    expect(await pGoal).toBe(100);
  });

  it("storage.subscribe delivers changed frames and unsubscribe stops them", () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());

    const cb = mock(() => {});
    const unsubscribe = host.storage.subscribe("count", cb);
    const sub = h.sent("storage.subscribe")[0]!;
    expect(sub.key).toBe("count");
    const subId = sub.subId as string;

    h.deliver(
      fromParent({
        type: "storage.changed",
        subId,
        key: "count",
        value: 3,
        occurredAt: "2026-06-12T00:00:00Z",
      })
    );
    expect(cb).toHaveBeenCalledTimes(1);
    expect(cb).toHaveBeenCalledWith(3);

    unsubscribe();
    const unsub = h.sent("storage.unsubscribe")[0]!;
    expect(unsub.subId).toBe(subId);

    h.deliver(
      fromParent({
        type: "storage.changed",
        subId,
        key: "count",
        value: 4,
        occurredAt: "2026-06-12T00:00:01Z",
      })
    );
    expect(cb).toHaveBeenCalledTimes(1);
    // Unsubscribe is idempotent: a second call posts nothing new.
    unsubscribe();
    expect(h.sent("storage.unsubscribe").length).toBe(1);
  });
});

describe("installWidgetHostShim — assets", () => {
  it("resolves a relative path against the widget's resources and correlates the answer by id", async () => {
    const h = makeHarness(makeBoot({ resourceBaseUrl: "https://engine.test/assets/modules/mod-1/abc123/widgets/w1/" }));
    const host = install(h)!;
    h.deliver(initMsg());
    const pending = host.assets.load("data/anim.json");
    const [load] = h.sent("asset.load");
    expect(load!.path).toBe("/assets/modules/mod-1/abc123/widgets/w1/data/anim.json");
    const bytes = new TextEncoder().encode('{"v":"5.7"}').buffer;
    h.deliver(fromParent({ type: "asset.value", id: load!.id, contentType: "application/json", bytes }));
    const asset = await pending;
    expect(asset.path).toBe("/assets/modules/mod-1/abc123/widgets/w1/data/anim.json");
    expect(asset.contentType).toBe("application/json");
    expect(asset.json()).toEqual({ v: "5.7" });
    expect(asset.text()).toBe('{"v":"5.7"}');
  });

  it("reads a media setting's value by the path of its url, whatever origin it names", async () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());
    void host.assets.load({ url: "https://other-name.test/assets/user/res-1/anim.json" });
    expect(h.sent("asset.load")[0]!.path).toBe("/assets/user/res-1/anim.json");
  });

  it("rejects a reference to a file the engine does not store without asking the host", async () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());
    await expect(host.assets.load("https://cdn.example.org/anim.json")).rejects.toMatchObject({
      code: "not_engine_asset",
    });
    expect(h.sent("asset.load")).toHaveLength(0);
  });

  it("rejects an empty reference instead of throwing, so callers need only a catch", async () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());
    let pending: Promise<unknown> | undefined;
    expect(() => {
      pending = host.assets.load("");
    }).not.toThrow();
    await expect(pending!).rejects.toMatchObject({ code: "not_engine_asset" });
  });

  it("rejects with the host's reason", async () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());
    const pending = host.assets.load("/assets/modules/other/v1/secret.json");
    const [load] = h.sent("asset.load");
    h.deliver(fromParent({ type: "asset.error", id: load!.id, code: "out_of_scope" }));
    await expect(pending).rejects.toMatchObject({ name: "WidgetAssetError", code: "out_of_scope" });
  });

  it("rejects pending loads when disposed", async () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());
    const pending = host.assets.load("/assets/user/res-1/anim.json");
    h.deliver(fromParent({ type: "dispose", reason: "test" }));
    await expect(pending).rejects.toMatchObject({ code: "disposed" });
  });
});

describe("installWidgetHostShim — placement boot in the fragment", () => {
  // What the cacheable frame document inlines: the widget, not the placement.
  function widgetBoot(): Record<string, unknown> {
    const { nonce: _n, instanceId: _i, settings: _s, ...rest } = makeBoot();
    return rest;
  }

  it("merges the fragment's placement over the inlined widget boot", () => {
    const hash = "#" + encodePlacementBoot({ nonce: NONCE, instanceId: "inst-9", settings: { label: "fragment" } });
    const h = makeHarness(widgetBoot(), hash);
    const host = install(h)!;
    expect(host.instanceId).toBe("inst-9");
    expect(host.settings.label).toBe("fragment");
    expect(h.sent("hello")[0]!.nonce).toBe(NONCE);
  });

  it("refuses a widget boot with no placement to go with it", () => {
    spyOn(console, "error").mockImplementation(() => {});
    expect(install(makeHarness(widgetBoot()))).toBeNull();
  });
});

describe("installWidgetHostShim — settings", () => {
  it("reports each setting the script reads, once", async () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());

    expect(host.settings.label).toBe("watchers");
    void host.settings.label;
    void ("accent" in host.settings);
    await Promise.resolve();
    expect(h.sent("settings.reads")).toEqual([expect.objectContaining({ keys: ["label", "accent"], all: false })]);

    void host.settings.label;
    await Promise.resolve();
    expect(h.sent("settings.reads").length).toBe(1);
  });

  it("reports the settings read before a subscription ahead of it", () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());
    void host.settings.label;
    host.onEvent(() => {});

    const types = h.parent.messages.map((m) => (m.data as { type: string }).type);
    expect(types.filter((type) => type === "settings.reads" || type === "events.subscribe")).toEqual([
      "settings.reads",
      "events.subscribe",
    ]);
  });

  it("reports every setting read when the script spreads them", async () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());
    const copy = { ...host.settings };
    expect(copy).toEqual({ label: "watchers", accent: "#fff" });
    await Promise.resolve();
    expect(h.sent("settings.reads").at(-1)).toMatchObject({ all: true });
  });

  it("tells the host once that the widget redraws itself, and reports no reads after", async () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());
    void host.settings.label;
    const seen: unknown[] = [];
    host.onSettingsChange((settings) => seen.push(settings.label));
    host.onSettingsChange(() => {});
    void host.settings.accent;
    await Promise.resolve();
    expect(h.sent("settings.reads")).toEqual([expect.objectContaining({ keys: [], all: false, handles: true })]);

    h.deliver(fromParent({ type: "settings.changed", settings: { label: "followers" } }));
    expect(seen).toEqual(["followers"]);
    expect(host.settings.label).toBe("followers");
    await Promise.resolve();
    expect(h.sent("settings.reads")).toHaveLength(1);
  });

  it("holds the report until init, like every other message", async () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    void host.settings.label;
    await Promise.resolve();
    expect(h.sent("settings.reads").length).toBe(0);
    h.deliver(initMsg());
    expect(h.sent("settings.reads")).toEqual([expect.objectContaining({ keys: ["label"] })]);
  });

  it("applies a settings change to host.settings and the bindings", () => {
    const doc = fakeDocument();
    const h = makeHarness(makeBoot());
    const host = installWidgetHostShim({ windowRef: h.windowRef, parentRef: h.parent, documentRef: doc })!;
    h.deliver(initMsg());
    expect(doc.vars.get("--setting-label")).toBe("watchers");

    h.deliver(fromParent({ type: "settings.changed", settings: { label: "lurkers" } }));
    expect(host.settings).toEqual({ label: "lurkers" });
    expect(Object.isFrozen(host.settings)).toBe(true);
    expect(doc.vars.get("--setting-label")).toBe("lurkers");
    expect(doc.vars.has("--setting-accent")).toBe(false);
  });

  it("links the stylesheet for a font setting and follows its changes", () => {
    const links: Array<{ href: string; removed: boolean }> = [];
    const fontDocumentRef = {
      head: { appendChild: () => undefined },
      createElement: () => {
        const link = { href: "", removed: false };
        links.push(link);
        return {
          setAttribute: (name: string, value: string) => {
            if (name === "href") {
              link.href = value;
            }
          },
          remove: () => {
            link.removed = true;
          },
        };
      },
    };
    const h = makeHarness(
      makeBoot({
        settings: { fontFamily: "Roboto, sans-serif" },
        fonts: { settings: ["fontFamily"], stylesheetUrl: "/fonts/css" },
      })
    );
    h.windowRef.location = { hash: "", href: "http://scenes.test/frames/mod-1/w1" };
    installWidgetHostShim({ windowRef: h.windowRef, parentRef: h.parent, fontDocumentRef });
    expect(links.map((l) => l.href)).toEqual(["http://scenes.test/fonts/css?family=Roboto"]);

    h.deliver(initMsg());
    h.deliver(fromParent({ type: "settings.changed", settings: { fontFamily: '"Lobster", cursive' } }));
    expect(links.filter((l) => !l.removed).map((l) => l.href)).toEqual(["http://scenes.test/fonts/css?family=Lobster"]);
  });

  it("ignores a settings.changed without a settings object", () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());
    h.deliver(fromParent({ type: "settings.changed", settings: null }));
    h.deliver(fromParent({ type: "settings.changed", settings: [1] }));
    expect(host.settings.label).toBe("watchers");
  });

  it("offers no update callback: widgets never handle updates", () => {
    const host = install(makeHarness(makeBoot()))! as unknown as Record<string, unknown>;
    expect(host.onSettings).toBeUndefined();
  });
});

describe("installWidgetHostShim — behaviors", () => {
  const typewriter = {
    type: "transition",
    kind: "typewriter",
    phase: "in",
    durationMs: 800,
    easing: "ease-out",
    params: { phase: "in" },
  } as const;

  it("marks the frame with the entrance in the boot payload before the widget runs", () => {
    const doc = fakeDocument();
    const h = makeHarness(makeBoot({ behavior: typewriter }));
    installWidgetHostShim({ windowRef: h.windowRef, parentRef: h.parent, documentRef: doc });
    expect(doc.attributes.get("data-transition")).toBe("typewriter");
    expect(doc.attributes.get("data-transition-phase")).toBe("in");
    expect(doc.vars.get("--transition-duration")).toBe("800ms");
    expect(doc.vars.get("--transition-easing")).toBe("ease-out");
  });

  it("refuses a boot payload whose entrance is malformed", () => {
    const h = makeHarness(makeBoot({ behavior: { ...typewriter, phase: undefined } as never }));
    const errors = spyOn(console, "error").mockImplementation(() => {});
    expect(
      installWidgetHostShim({ windowRef: h.windowRef, parentRef: h.parent, documentRef: fakeDocument() })
    ).toBeNull();
    expect(errors).toHaveBeenCalledTimes(1);
  });

  it("plays what the host sends, a transition and an effect side by side, and clears both on null", () => {
    const doc = fakeDocument();
    const h = makeHarness(makeBoot());
    installWidgetHostShim({ windowRef: h.windowRef, parentRef: h.parent, documentRef: doc });
    h.deliver(initMsg());
    h.deliver(fromParent({ type: "behavior", behavior: { ...typewriter, phase: "out" } }));
    h.deliver(
      fromParent({
        type: "behavior",
        behavior: { type: "effect", kind: "sparkle", durationMs: null, easing: "linear", params: {} },
      })
    );
    expect(doc.attributes.get("data-transition-phase")).toBe("out");
    expect(doc.attributes.get("data-effect")).toBe("sparkle");
    expect(doc.vars.has("--effect-duration")).toBe(false);
    expect(doc.vars.get("--effect-easing")).toBe("linear");
    h.deliver(fromParent({ type: "behavior", behavior: null }));
    expect(doc.attributes.has("data-transition")).toBe(false);
    expect(doc.attributes.has("data-effect")).toBe(false);
    expect([...doc.vars.keys()].filter((name) => /^--(transition|effect)-/.test(name))).toEqual([]);
  });

  it("ignores a malformed behavior", () => {
    const doc = fakeDocument();
    const h = makeHarness(makeBoot());
    installWidgetHostShim({ windowRef: h.windowRef, parentRef: h.parent, documentRef: doc });
    h.deliver(initMsg());
    h.deliver(fromParent({ type: "behavior", behavior: { ...typewriter, kind: "x y" } }));
    h.deliver(fromParent({ type: "behavior", behavior: { ...typewriter, type: "activity" } }));
    expect(doc.attributes.has("data-transition")).toBe(false);
  });
});

describe("installWidgetHostShim — rendered", () => {
  it("reports rendered two frames after load", async () => {
    const h = makeHarness(makeBoot());
    install(h);
    h.deliver(initMsg());
    h.fire("load");
    expect(h.sent("rendered").length).toBe(0);
    await sleep(60);
    expect(h.sent("rendered").length).toBe(1);
  });
});

/** Just enough document for the bindings: :root's custom properties. */
function fakeDocument() {
  const vars = new Map<string, string>();
  const attributes = new Map<string, string>();
  const documentElement = {
    style: {
      setProperty: (name: string, value: string) => void vars.set(name, value),
      removeProperty: (name: string) => {
        vars.delete(name);
        return "";
      },
    },
    getAttribute: (name: string) => attributes.get(name) ?? null,
    setAttribute: (name: string, value: string) => void attributes.set(name, value),
    removeAttribute: (name: string) => void attributes.delete(name),
    textContent: null as string | null,
  };
  return { vars, attributes, documentElement, querySelectorAll: () => [] };
}

describe("installWidgetHostShim — events", () => {
  function makeEvent(overrides: Record<string, unknown> = {}) {
    return {
      type: "follow.received",
      source: "twitch",
      time: "2026-06-12T00:00:00Z",
      data: { userName: "wolfy" },
      eventId: "evt-1",
      ...overrides,
    };
  }

  it("event.deliver fires the matching onEvent handler with the typed event, decorated with complete()", () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());

    const handler = mock(() => {});
    const unsubscribe = host.onEvent(handler);
    const subId = h.sent("events.subscribe")[0]!.subId as string;

    const event = makeEvent();
    h.deliver(fromParent({ type: "event.deliver", subId, event }));
    expect(handler).toHaveBeenCalledTimes(1);
    const delivered = handler.mock.calls[0]![0] as Record<string, unknown>;
    expect(delivered).toMatchObject(event);
    expect(typeof delivered.complete).toBe("function");

    unsubscribe();
    expect(h.sent("events.unsubscribe")[0]!.subId).toBe(subId);
    h.deliver(fromParent({ type: "event.deliver", subId, event }));
    expect(handler).toHaveBeenCalledTimes(1);
  });

  it("completes an event whose handler throws, so later events are not held behind it", () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());

    host.onEvent(
      () => {
        throw new Error("widget bug");
      },
      { autoComplete: false }
    );
    const subId = h.sent("events.subscribe")[0]!.subId as string;
    expect(() => h.deliver(fromParent({ type: "event.deliver", subId, event: makeEvent() }))).not.toThrow();

    expect(h.sent("event.complete")).toEqual([expect.objectContaining({ subId, eventId: "evt-1" })]);
  });

  it("passes queue config through on events.subscribe", () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());

    const queue = { retryTimeoutMs: 5000, maxInFlight: 2, autoComplete: false, priorityExpr: "data.amount ?? 0" };
    host.onEvent(() => {}, queue);
    const sub = h.sent("events.subscribe")[0]!;
    expect(sub.queue).toEqual(queue);
  });

  it("autoComplete default (true): posts event.complete right after the handler returns", () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());

    host.onEvent(() => {});
    const subId = h.sent("events.subscribe")[0]!.subId as string;
    h.deliver(fromParent({ type: "event.deliver", subId, event: makeEvent() }));

    const complete = h.sent("event.complete");
    expect(complete.length).toBe(1);
    expect(complete[0]).toMatchObject({ subId, eventId: "evt-1" });
  });

  it("autoComplete:false — no event.complete until the widget calls it explicitly, and a repeat call is a no-op", () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());

    let handlerEvent: { complete(): void } | undefined;
    host.onEvent(
      (event) => {
        handlerEvent = event;
      },
      { autoComplete: false }
    );
    const subId = h.sent("events.subscribe")[0]!.subId as string;
    h.deliver(fromParent({ type: "event.deliver", subId, event: makeEvent() }));

    expect(h.sent("event.complete").length).toBe(0);
    handlerEvent!.complete();
    expect(h.sent("event.complete").length).toBe(1);
    handlerEvent!.complete();
    expect(h.sent("event.complete").length).toBe(1);
  });

  it("calling complete() inside the handler suppresses the auto-complete follow-up", () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());

    host.onEvent((event) => {
      event.complete();
    });
    const subId = h.sent("events.subscribe")[0]!.subId as string;
    h.deliver(fromParent({ type: "event.deliver", subId, event: makeEvent() }));

    expect(h.sent("event.complete").length).toBe(1);
  });

  it("event.deliver with a missing or empty eventId is dropped", () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());

    const handler = mock(() => {});
    host.onEvent(handler);
    const subId = h.sent("events.subscribe")[0]!.subId as string;
    h.deliver(fromParent({ type: "event.deliver", subId, event: makeEvent({ eventId: undefined }) }));
    h.deliver(fromParent({ type: "event.deliver", subId, event: makeEvent({ eventId: "" }) }));
    expect(handler).not.toHaveBeenCalled();
  });
});

describe("installWidgetHostShim — status reporting", () => {
  it("reportStatus emits status.report with key/value/ts", () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());

    host.reportStatus("count", 5);
    const report = h.sent("status.report")[0]!;
    expect(report.key).toBe("count");
    expect(report.value).toBe(5);
    expect(typeof report.ts).toBe("string");
    expect(Number.isNaN(Date.parse(report.ts as string))).toBe(false);
  });

  it("reportComplete sugars to status.report('complete', {reason})", () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());

    host.reportComplete("goal hit");
    host.reportComplete();
    const reports = h.sent("status.report");
    expect(reports.length).toBe(2);
    expect(reports[0]!.key).toBe("complete");
    expect(reports[0]!.value).toEqual({ reason: "goal hit" });
    expect(reports[1]!.value).toBeNull();
  });
});

describe("installWidgetHostShim — flushing the queue at init", () => {
  it("sends the rest when one queued message cannot be posted", () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    host.reportStatus("first", 1);
    host.reportStatus("second", 2);
    const realPost = h.parent.postMessage.bind(h.parent);
    h.parent.postMessage = (message: unknown, origin: string) => {
      if ((message as { key?: string }).key === "first") {
        throw new DOMException("could not be cloned", "DataCloneError");
      }
      realPost(message, origin);
    };

    expect(() => h.deliver(initMsg())).not.toThrow();
    expect(h.sent("status.report").map((m) => m.key)).toEqual(["second"]);
  });
});

describe("installWidgetHostShim — inbound validation", () => {
  it("accepts a newer host's init.reject, so an older shim stops saying hello", async () => {
    const h = makeHarness(makeBoot());
    install(h);
    h.deliver({ ...fromParent({ type: "init.reject", reason: "too old", supportedVersions: [2] }), v: 2 });
    const before = h.sent("hello").length;
    await sleep(600);
    expect(h.sent("hello").length).toBe(before);
  });

  it("ignores messages with a wrong nonce", () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver({ ...initMsg(), nonce: "wrong-nonce" });

    // Still uninitialized: outgoing traffic stays queued.
    host.reportStatus("count", 1);
    expect(h.sent("status.report").length).toBe(0);

    h.deliver(initMsg());
    expect(h.sent("status.report").length).toBe(1);

    const cb = mock(() => {});
    host.storage.subscribe("count", cb);
    const subId = h.sent("storage.subscribe")[0]!.subId as string;
    h.deliver({
      ...fromParent({
        type: "storage.changed",
        subId,
        key: "count",
        value: 9,
        occurredAt: "2026-06-12T00:00:00Z",
      }),
      nonce: "wrong-nonce",
    });
    expect(cb).not.toHaveBeenCalled();
  });

  it("ignores messages whose source is not the parent window", () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    const stranger = { postMessage: () => {} };
    h.deliver(initMsg(), stranger);
    host.reportStatus("count", 1);
    expect(h.sent("status.report").length).toBe(0);
  });

  it("ignores non-protocol data and unknown message types without breaking", () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());

    h.deliver("just a string");
    h.deliver(null);
    h.deliver({ random: true });
    h.deliver(fromParent({ type: "future.fancy.thing", payload: 42 }));

    // Channel still works afterwards.
    host.reportStatus("count", 2);
    expect(h.sent("status.report").length).toBe(1);
  });

  it("answers ping with pong echoing ts", () => {
    const h = makeHarness(makeBoot());
    install(h);
    h.deliver(initMsg());
    h.deliver(fromParent({ type: "ping", ts: 1718150400000 }));
    const pong = h.sent("pong")[0]!;
    expect(pong.ts).toBe(1718150400000);
    expect(pong.nonce).toBe(NONCE);
  });
});

describe("installWidgetHostShim — dispose", () => {
  it("dispose tears down subscriptions, resolves pending gets null, and goes inert", async () => {
    const h = makeHarness(makeBoot());
    const host = install(h)!;
    h.deliver(initMsg());

    const storageCb = mock(() => {});
    const eventCb = mock(() => {});
    host.storage.subscribe("count", storageCb);
    host.onEvent(eventCb);
    const storageSubId = h.sent("storage.subscribe")[0]!.subId as string;
    const eventSubId = h.sent("events.subscribe")[0]!.subId as string;
    const pending = host.storage.get("count");

    h.deliver(fromParent({ type: "dispose", reason: "scene updated" }));
    expect(await pending).toBeNull();
    expect(h.listenerCount()).toBe(0);

    const sentBefore = h.parent.messages.length;
    h.deliver(
      fromParent({
        type: "storage.changed",
        subId: storageSubId,
        key: "count",
        value: 1,
        occurredAt: "2026-06-12T00:00:00Z",
      })
    );
    h.deliver(
      fromParent({
        type: "event.deliver",
        subId: eventSubId,
        event: { type: "t", source: "s", time: "now", data: null },
      })
    );
    expect(storageCb).not.toHaveBeenCalled();
    expect(eventCb).not.toHaveBeenCalled();

    // Outgoing surface is inert but never throws.
    host.reportStatus("count", 9);
    expect(await host.storage.get("count")).toBeNull();
    expect(h.parent.messages.length).toBe(sentBefore);
  });
});
