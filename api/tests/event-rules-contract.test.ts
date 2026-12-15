import { describe, expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import {
  alwaysLogged,
  browserDefault,
  Catalog,
  classify,
  emitsActor,
  eventsFrom,
  type Facts,
  isFresh,
  isPattern,
  type KindEntry,
  kindFromTrigger,
  isDefaultAlertTaxonomy,
  logWithheld,
  mayClaim,
  mayDeclare,
  mayKeep,
  mayPublishAsModule,
  mayPublish,
  metric,
  type Provenance,
  proxyNatives,
  PUBLISHERS,
  parseKindEntry,
  proxySubscription,
  proxySubscriptions,
  RULES_VERSION,
  type RulesResult,
  retention,
  sessionTotal,
  sources,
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
  alwaysLogged,
  browserDefault,
  logWithheld,
  metric,
  proxySubscription,
  sessionTotal,
  streamTally,
  wakesEngine,
};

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
  for (const c of list(vectors, "sources")) {
    test(`sources: ${String(c.name)}`, () => {
      expect(sources(String(c.type), String(c.platform))).toEqual(c.want as string[]);
    });
  }
  for (const c of list(vectors, "proxyNatives")) {
    test(`proxyNatives: ${String(c.name)}`, () => {
      expect(proxyNatives(String(c.platform))).toEqual(c.want as string[]);
    });
  }
  for (const c of list(vectors, "eventsFrom")) {
    test(`eventsFrom: ${String(c.name)}`, () => {
      expect(eventsFrom(String(c.platform), String(c.native))).toEqual(c.want as string[]);
    });
  }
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
      const claimed = typeof c.claimed === "string" ? c.claimed : undefined;
      const verdict = mayDeclare(String(c.moduleId), String(c.trigger), provenanceOf(c.provenance), claimed);
      expect(verdictView(verdict)).toEqual(c.verdict as Json);
    });
  }
  for (const c of list(vectors, "keep")) {
    test(`keep ${String(c.name)}`, () => {
      const verdict = mayKeep(String(c.moduleId), String(c.trigger), provenanceOf(c.provenance));
      expect(verdictView(verdict)).toEqual(c.verdict as Json);
    });
  }
  for (const c of list(vectors, "claim")) {
    test(`claim ${String(c.name)}`, () => {
      expect(verdictView(mayClaim(String(c.namespace)))).toEqual(c.verdict as Json);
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
  for (const c of list(vectors, "publishAsModule")) {
    test(String(c.name), () => {
      const verdict = mayPublishAsModule(String(c.moduleId), provenanceOf(c.provenance), String(c.type));
      expect(verdictView(verdict)).toEqual(c.verdict as Json);
    });
  }
  for (const c of list(vectors, "alertTaxonomy")) {
    test(String(c.name), () => {
      expect(isDefaultAlertTaxonomy(String(c.entry))).toBe(c.default === true);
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
        type: "bits.cheered",
        source: "twitch",
        platform: "twitch",
        time: "2026-01-02T03:04:05Z",
        data: { userId: "1001", userName: "fan", amount: 100 },
      })
    );
    const now = Date.UTC(2026, 0, 2, 3, 4, 35);
    expect([facts.actor?.login, facts.amount]).toEqual(["fan", 100]);
    expect([metric(facts), streamTally(facts), isFresh(facts, now)]).toEqual([true, true, true]);
    expect(mayPublish("workflow", "bits.cheered")).toEqual({
      ok: false,
      code: "platformEvent",
      namespace: "bits.",
    });
  });
});
