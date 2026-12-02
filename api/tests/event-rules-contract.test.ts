import { describe, expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import {
  alertable,
  alertDefaultOn,
  alwaysLogged,
  BUS_NAMES,
  type BusNames,
  browserDefault,
  busName,
  Catalog,
  canonicalName,
  canonicalPattern,
  classify,
  emitsActor,
  type Facts,
  fromLegacy,
  isFresh,
  isPattern,
  type KindEntry,
  kindFromTrigger,
  legacyName,
  logOffered,
  mayDeclare,
  mayPublish,
  metric,
  type Provenance,
  PUBLISHERS,
  parseKindEntry,
  proxySubscription,
  proxySubscriptions,
  RULES_VERSION,
  type RulesResult,
  retention,
  sessionTotal,
  staticTypes,
  streamTally,
  type Verdict,
  wakesEngine,
} from "@woofx3/contracts/eventrules";

// The same cases the Go and Rust runtimes are tested against
// (shared/common/golang/eventrules/runtime_test.go and
// shared/common/rust/eventrules/tests/vectors.rs), so all three answer every
// rule the same way.
const VECTOR_DIR = join(import.meta.dir, "../../shared/common/contracts/testdata/event-rules");

type Json = Record<string, unknown>;

function readVectors(name: string): Json {
  const file: Json = JSON.parse(readFileSync(join(VECTOR_DIR, name), "utf8"));
  expect(file.rulesVersion).toBe(RULES_VERSION);
  return file;
}

function list(file: Json, key: string): Json[] {
  const value = file[key];
  if (!Array.isArray(value) || value.length === 0) {
    throw new Error(`the vectors have no ${key}`);
  }
  return value;
}

function unwrap<T>(result: RulesResult<T>): T {
  if (!result.ok) {
    throw new Error(`${result.error.code}: ${result.error.message}`);
  }
  return result.value;
}

function entriesOf(raw: unknown): KindEntry[] {
  return Array.isArray(raw) ? raw.map((entry) => unwrap(parseKindEntry(entry))) : [];
}

function catalogWith(raw: unknown): Catalog {
  return unwrap(Catalog.static().with(entriesOf(raw)));
}

function factsView(f: Facts): Json {
  return {
    known: f.entry !== null,
    type: f.type,
    platform: f.platform,
    simulated: f.simulated,
    actor: f.actor,
    amount: f.amount,
    timeMs: f.timeMs,
  };
}

function errorCode<T>(result: RulesResult<T>): string | null {
  return result.ok ? null : result.error.code;
}

describe("classify vectors", () => {
  const vectors = readVectors("classify.json");
  for (const c of list(vectors, "cases")) {
    test(String(c.name), () => {
      const result = classify(catalogWith(c.entries), c.envelope);
      if (c.error !== undefined) {
        expect(errorCode(result)).toBe(String(c.error));
        return;
      }
      expect(factsView(unwrap(result))).toEqual(c.facts as Json);
    });
  }
  for (const c of list(vectors, "triggers")) {
    test(`trigger ${String(c.trigger)}`, () => {
      const result = kindFromTrigger(Catalog.static(), String(c.trigger));
      if (c.error !== undefined) {
        expect(errorCode(result)).toBe(String(c.error));
        return;
      }
      expect(unwrap(result).type).toBe(String(c.type));
    });
  }
  for (const c of list(vectors, "catalogs")) {
    test(String(c.name), () => {
      expect(errorCode(Catalog.static().with(entriesOf(c.entries)))).toBe((c.error as string | null) ?? null);
    });
  }
});

const POLICIES: Readonly<Record<string, (f: Facts) => boolean>> = {
  alertDefaultOn,
  alertable,
  alwaysLogged,
  browserDefault,
  logOffered,
  metric,
  proxySubscription,
  sessionTotal,
  streamTally,
  wakesEngine,
};

describe("legacy vectors", () => {
  const vectors = readVectors("legacy.json");
  for (const c of list(vectors, "cases")) {
    test(String(c.name), () => {
      expect<Json>({ ...unwrap(fromLegacy(c.envelope)) }).toEqual(c.want as Json);
    });
  }
  for (const c of list(vectors, "errors")) {
    test(String(c.name), () => {
      expect(errorCode(fromLegacy(c.envelope))).toBe(String(c.error));
    });
  }
});

describe("policy vectors", () => {
  const vectors = readVectors("policies.json");
  for (const c of list(vectors, "cases")) {
    test(String(c.name), () => {
      const f = unwrap(classify(catalogWith(c.entries), c.envelope));
      const answers: Json = {};
      for (const [name, policy] of Object.entries(POLICIES)) {
        answers[name] = policy(f);
      }
      expect(answers).toEqual(c.policies as Json);
      expect<Json>({ ...retention(f) }).toEqual(c.retention as Json);
      const maxAgeMs = typeof c.maxAgeMs === "number" ? c.maxAgeMs : undefined;
      expect(isFresh(f, Number(c.nowMs), maxAgeMs)).toBe(c.fresh === true);
    });
  }
  test("proxySubscriptions", () => {
    expect(proxySubscriptions()).toEqual(vectors.proxySubscriptions as string[]);
  });
  test("staticTypes", () => {
    const lists: Json = {};
    for (const [name, policy] of Object.entries(POLICIES)) {
      lists[name] = staticTypes(policy);
    }
    expect(lists).toEqual(vectors.staticTypes as Json);
  });
});

function verdictView(verdict: Verdict): Json {
  return verdict.ok ? { ok: true } : { code: verdict.code, namespace: verdict.namespace };
}

function provenanceOf(value: unknown): Provenance {
  if (value !== "user" && value !== "system") {
    throw new Error(`unknown provenance ${String(value)}`);
  }
  return value;
}

describe("declare vectors", () => {
  const vectors = readVectors("declare.json");
  for (const c of list(vectors, "declare")) {
    test(String(c.name), () => {
      const verdict = mayDeclare(String(c.moduleId), String(c.trigger), provenanceOf(c.provenance));
      expect(verdictView(verdict)).toEqual(c.verdict as Json);
    });
  }
  for (const c of list(vectors, "publish")) {
    test(String(c.name), () => {
      const publisher = PUBLISHERS.find((p) => p === c.publisher);
      if (publisher === undefined) {
        throw new Error(`unknown publisher ${String(c.publisher)}`);
      }
      expect(verdictView(mayPublish(publisher, String(c.type)))).toEqual(c.verdict as Json);
    });
  }
  for (const c of list(vectors, "patterns")) {
    test(`pattern ${String(c.subject)}`, () => {
      expect(isPattern(String(c.subject))).toBe(c.pattern === true);
    });
  }
  for (const c of list(vectors, "emits")) {
    test(`emits ${String(c.name)}`, () => {
      const result = emitsActor(String(c.emits));
      if (c.error !== undefined) {
        expect(errorCode(result)).toBe(String(c.error));
        return;
      }
      expect(result.ok ? (result.value as unknown as Json) : result.error).toEqual(c.want as Json);
    });
  }
});

describe("parseKindEntry", () => {
  test("refuses an axis value the rules do not define", () => {
    const result = parseKindEntry({
      type: "module.store.order.placed",
      domain: "weather",
      kind: "fact",
      audience: "self",
      unit: "none",
      origin: "module",
      retention: "log",
    });
    expect(errorCode(result)).toBe("invalidEntry");
  });
});

describe("a runnable example", () => {
  test("classifies a cheer and answers its rules", () => {
    const facts = unwrap(
      classify(Catalog.static(), {
        type: "channel.cheer",
        source: "twitch",
        platform: "twitch",
        time: "2026-01-02T03:04:05Z",
        data: { userId: "1001", userName: "fan", amount: 100 },
      })
    );
    const now = Date.UTC(2026, 0, 2, 3, 4, 35);
    expect([facts.actor?.login, facts.amount]).toEqual(["fan", 100]);
    expect([metric(facts), streamTally(facts), isFresh(facts, now)]).toEqual([true, true, true]);
    expect(mayPublish("workflow", "channel.cheer")).toEqual({
      ok: false,
      code: "platformEvent",
      namespace: "channel.",
    });
  });
});

describe("rename vectors", () => {
  const vectors = readVectors("renames.json");
  for (const c of list(vectors, "canonicalName")) {
    test(`canonicalName ${String(c.name)}`, () => {
      expect(canonicalName(String(c.name))).toBe(String(c.want));
    });
  }
  for (const c of list(vectors, "legacyName")) {
    test(`legacyName ${String(c.name)}`, () => {
      expect(legacyName(String(c.name))).toBe(String(c.want));
    });
  }
  for (const c of list(vectors, "canonicalPattern")) {
    test(`canonicalPattern ${String(c.pattern)}`, () => {
      expect(canonicalPattern(String(c.pattern))).toEqual(c.want as string[]);
    });
  }
  for (const c of list(vectors, "busName")) {
    for (const era of ["legacy", "canonical"] as const satisfies readonly BusNames[]) {
      test(`busName ${String(c.name)} in the ${era} era`, () => {
        expect(busName(String(c.name), era)).toBe(String(c[era]));
      });
    }
  }
  test("the bus carries the legacy spelling in this release", () => {
    expect(BUS_NAMES).toBe("legacy");
    expect(busName("follow.received")).toBe("channel.follow");
  });
  for (const name of list(vectors, "grammar")) {
    test(`${String(name)} is a name the catalog may hold`, () => {
      expect(canonicalName(String(name))).toBe(String(name));
    });
  }
});

describe("a legacy spelling meets the canonical rules", () => {
  const vectors = readVectors("renames.json");
  const guards = vectors.guards as Json;
  for (const c of guards.declare as Json[]) {
    test(`declare ${String(c.trigger)} as ${String(c.moduleId)}`, () => {
      const verdict = mayDeclare(String(c.moduleId), String(c.trigger), provenanceOf(c.provenance));
      expect<Json>(verdict.ok ? { ok: true } : { code: verdict.code }).toEqual(c.verdict as Json);
    });
  }
  for (const c of guards.publish as Json[]) {
    test(`publish ${String(c.type)}`, () => {
      const verdict = mayPublish("workflow", String(c.type));
      expect<Json>(verdict.ok ? { ok: true } : { code: verdict.code }).toEqual(c.verdict as Json);
    });
  }
  test("a legacy type classifies as its canonical entry", () => {
    const catalog = Catalog.static();
    expect(unwrap(kindFromTrigger(catalog, "follow.received"))).toBe(
      unwrap(kindFromTrigger(catalog, "channel.follow"))
    );
    const facts = unwrap(classify(catalog, { type: "follow.received", source: "twitch", platform: "twitch" }));
    expect(facts.entry?.type).toBe("channel.follow");
  });
  test("a catalog refuses an entry under the other spelling of a type it holds", () => {
    const entry = unwrap(
      parseKindEntry({ ...unwrap(kindFromTrigger(Catalog.static(), "channel.follow")), type: "follow.received" })
    );
    expect(errorCode(Catalog.static().with([entry]))).toBe("duplicateEntry");
  });
});
