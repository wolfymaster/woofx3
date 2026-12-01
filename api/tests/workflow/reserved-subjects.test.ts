import { describe, expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import {
  producibleEventTypes,
  publishedEventTypeProblem,
  RESERVED_SUBJECT_PREFIXES,
} from "../../src/workflow/reserved-subjects";
import { validateWorkflowDefinition } from "../../src/workflow/validate-definition";

const CONTRACT = join(import.meta.dir, "../../../shared/common/contracts/reserved-subjects.json");

/** One list of the contract, read from disk rather than through the import the module under test uses. */
function contractList(name: string): string[] {
  const contract: unknown = JSON.parse(readFileSync(CONTRACT, "utf8"));
  if (typeof contract !== "object" || contract === null || !(name in contract)) {
    throw new Error(`reserved-subjects.json declares no ${name}`);
  }
  const list: unknown = (contract as Record<string, unknown>)[name];
  if (!Array.isArray(list) || !list.every((e) => typeof e === "string")) {
    throw new Error(`reserved-subjects.json ${name} is not a list of strings`);
  }
  return list;
}

describe("reserved subjects", () => {
  test("are the contract's command and engine-asserted lists", () => {
    const engine = [...contractList("commandSubjectPrefixes"), ...contractList("engineAssertedPrefixes")];
    expect([...RESERVED_SUBJECT_PREFIXES].sort()).toEqual(engine.sort());
  });

  test("point every platform event entry at simulateTwitchEvent", () => {
    for (const entry of contractList("platformEventEntries")) {
      const subject = entry.endsWith(".") ? `${entry}x` : entry;
      expect(publishedEventTypeProblem(subject)).toContain("simulateTwitchEvent");
    }
  });

  test("name the prefix a subject falls under", () => {
    expect(publishedEventTypeProblem("widget.queue.clear")).toBe('is reserved for the engine ("widget.queue.")');
    expect(publishedEventTypeProblem("workflow.cancel")).toBe('is reserved for the engine ("workflow.cancel")');
    expect(publishedEventTypeProblem("channel.cheer")).toContain("simulateTwitchEvent");
    expect(publishedEventTypeProblem("custom.*")).toContain("wildcard");
    expect(publishedEventTypeProblem("custom.\u00a0event")).toContain("whitespace");
    expect(publishedEventTypeProblem("custom.\u0007event")).toContain("control character");
    expect(publishedEventTypeProblem("message.send")).not.toBeNull();
    expect(publishedEventTypeProblem("command.created")).toBe('is reserved for the engine ("command.")');
    expect(publishedEventTypeProblem("platform.gateway.send")).toBe('is reserved for the engine ("platform.gateway.")');
    expect(publishedEventTypeProblem("platform.gatewayx")).toBeNull();
    expect(publishedEventTypeProblem("platform.other")).toBeNull();
    expect(publishedEventTypeProblem("message.sent")).toBeNull();
    expect(publishedEventTypeProblem("badge.awarded")).toBeNull();
    expect(publishedEventTypeProblem("stream.started.notification")).toBeNull();
  });
});

describe("validateWorkflowDefinition publish_event", () => {
  function publishing(eventType: string) {
    return validateWorkflowDefinition({
      id: "x",
      name: "X",
      trigger: { type: "event", event: "e" },
      tasks: [{ id: "t1", type: "action", action: "publish_event", parameters: { eventType } }],
    });
  }

  test("refuses a reserved subject at save time", () => {
    const r = publishing("ui.notify.alert");
    expect(r.ok).toBe(false);
    if (!r.ok) {
      expect(r.errors).toEqual([
        {
          path: "tasks[0].parameters.eventType",
          message: '"ui.notify.alert" is reserved for the engine ("ui.notify.")',
        },
      ]);
    }
  });

  test("accepts an event of the workflow's own, and leaves an expression to the engine", () => {
    expect(publishing("badge.awarded").ok).toBe(true);
    expect(publishing("${trigger.data.kind}").ok).toBe(true);
  });
});

describe("producibleEventTypes", () => {
  test("keeps a module's own events and drops engine-declared ones it only listens to", () => {
    const declared = ["store.order.created", "module.shop.sold", "channel.cheer", "stream.online", "module.other.x"];
    expect([...producibleEventTypes(declared, "shop")].sort()).toEqual(["module.shop.sold", "store.order.created"]);
  });
});

describe("event rules publish vectors", () => {
  const vectors = JSON.parse(
    readFileSync(join(import.meta.dir, "../../../shared/common/contracts/testdata/event-rules/declare.json"), "utf8")
  ) as { publish: { publisher: string; type: string; verdict: { ok?: true; code?: string; namespace?: string } }[] };

  test("agree with the reserved-subjects matcher on every workflow publish", () => {
    for (const c of vectors.publish.filter((v) => v.publisher === "workflow")) {
      const problem = publishedEventTypeProblem(c.type);
      if (c.verdict.ok) {
        expect({ type: c.type, problem }).toEqual({ type: c.type, problem: null });
        continue;
      }
      expect({ type: c.type, refused: problem !== null }).toEqual({ type: c.type, refused: true });
      if (c.verdict.code === "malformed") {
        expect(problem).toContain("wildcard");
        continue;
      }
      expect({ type: c.type, entry: problem?.includes(`(${JSON.stringify(c.verdict.namespace)})`) }).toEqual({
        type: c.type,
        entry: true,
      });
      expect({ type: c.type, platform: problem?.includes("simulateTwitchEvent") }).toEqual({
        type: c.type,
        platform: c.verdict.code === "platformEvent",
      });
    }
  });
});
