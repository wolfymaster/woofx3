import { describe, expect, test } from "bun:test";
import {
  ENV_REFERENCE_MESSAGE,
  parseGoDurationMs,
  validateWorkflowDefinition,
} from "../../src/workflow/validate-definition";

describe("validateWorkflowDefinition", () => {
  test("accepts a minimal valid definition", () => {
    const def = {
      id: "x",
      name: "X",
      trigger: { type: "event" as const, event: "bits.cheered" },
      tasks: [{ id: "t1", type: "action" as const, action: "print", parameters: { message: "hi" } }],
    };
    expect(validateWorkflowDefinition(def)).toEqual({ ok: true, value: def });
  });

  test("accepts a command trigger only when asked to", () => {
    const def = {
      id: "x",
      name: "!hug",
      trigger: { type: "command" as const, event: "command.hug.invoked" },
      tasks: [{ id: "t1", type: "action" as const, action: "print", parameters: { message: "hi" } }],
    };
    const refused = validateWorkflowDefinition(def);
    expect(refused.ok).toBe(false);
    if (!refused.ok) {
      expect(refused.errors[0].path).toBe("trigger.type");
    }
    expect(validateWorkflowDefinition(def, { allowCommandTrigger: true }).ok).toBe(true);
  });

  describe("trigger.maxEventAge", () => {
    const withMaxEventAge = (maxEventAge: unknown) => ({
      id: "x",
      name: "X",
      trigger: { type: "event" as const, event: "bits.cheered", maxEventAge },
      tasks: [{ id: "t1", type: "action" as const, action: "print", parameters: { message: "hi" } }],
    });

    test.each([undefined, "", "PT5M", "P1DT12H", "never"])("accepts %p", (maxEventAge) => {
      expect(validateWorkflowDefinition(withMaxEventAge(maxEventAge)).ok).toBe(true);
    });

    test.each(["garbage", "PT0S", "-PT5M", "P1M", 60, null])("refuses %p", (maxEventAge) => {
      const result = validateWorkflowDefinition(withMaxEventAge(maxEventAge));
      expect(result.ok).toBe(false);
      if (!result.ok) {
        expect(result.errors.map((e) => e.path)).toContain("trigger.maxEventAge");
      }
    });
  });

  test("rejects missing trigger", () => {
    const r = validateWorkflowDefinition({ id: "x", name: "X", tasks: [] });
    expect(r.ok).toBe(false);
    if (!r.ok) {
      expect(r.errors[0].path).toBe("trigger");
    }
  });

  test("rejects action task with no action field", () => {
    const r = validateWorkflowDefinition({
      id: "x",
      name: "X",
      trigger: { type: "event", event: "e" },
      tasks: [{ id: "t1", type: "action", parameters: { message: "hi" } }],
    });
    expect(r.ok).toBe(false);
    if (!r.ok) {
      expect(r.errors.some((e) => e.path === "tasks[0].action")).toBe(true);
    }
  });

  test("rejects task dependsOn referencing unknown id", () => {
    const r = validateWorkflowDefinition({
      id: "x",
      name: "X",
      trigger: { type: "event", event: "e" },
      tasks: [{ id: "t1", type: "action", action: "print", dependsOn: ["ghost"], parameters: {} }],
    });
    expect(r.ok).toBe(false);
    if (!r.ok) {
      expect(r.errors.some((e) => e.path === "tasks[0].dependsOn[0]")).toBe(true);
    }
  });

  test("rejects duplicate task ids", () => {
    const r = validateWorkflowDefinition({
      id: "x",
      name: "X",
      trigger: { type: "event", event: "e" },
      tasks: [
        { id: "t1", type: "action", action: "print", parameters: {} },
        { id: "t1", type: "action", action: "print", parameters: {} },
      ],
    });
    expect(r.ok).toBe(false);
  });

  test("rejects condition task with onTrue referencing unknown task", () => {
    const r = validateWorkflowDefinition({
      id: "x",
      name: "X",
      trigger: { type: "event", event: "e" },
      tasks: [
        {
          id: "c1",
          type: "condition",
          conditions: [{ field: "${trigger.data.x}", operator: "eq", value: 1 }],
          onTrue: ["missing"],
        },
      ],
    });
    expect(r.ok).toBe(false);
  });

  test("rejects unknown operator", () => {
    const r = validateWorkflowDefinition({
      id: "x",
      name: "X",
      trigger: {
        type: "event",
        event: "e",
        conditions: [{ field: "${trigger.data.x}", operator: "like" as never, value: 1 }],
      },
      tasks: [{ id: "t1", type: "action", parameters: {} }],
    });
    expect(r.ok).toBe(false);
  });

  test("accepts empty trigger conditions", () => {
    const r = validateWorkflowDefinition({
      id: "x",
      name: "X",
      trigger: { type: "event", event: "e", conditions: [] },
      tasks: [{ id: "t1", type: "action", action: "print", parameters: {} }],
    });
    expect(r.ok).toBe(true);
  });
});

describe("schedule triggers", () => {
  test("accepts a valid cron expression", () => {
    const result = validateWorkflowDefinition({
      id: "wf-1",
      name: "Hourly",
      trigger: { type: "schedule", schedule: "0 * * * *" },
      tasks: [{ id: "t1", type: "log", parameters: { msg: "tick" } }],
    });
    expect(result.ok).toBe(true);
  });

  test("rejects a schedule trigger with empty schedule", () => {
    const result = validateWorkflowDefinition({
      id: "wf-1",
      name: "Broken",
      trigger: { type: "schedule", schedule: "" },
      tasks: [{ id: "t1", type: "log" }],
    });
    expect(result.ok).toBe(false);
    if (!result.ok) {
      expect(result.errors.some((e) => e.path.includes("trigger.schedule"))).toBe(true);
    }
  });

  test("rejects a schedule trigger with malformed cron", () => {
    const result = validateWorkflowDefinition({
      id: "wf-1",
      name: "Broken",
      trigger: { type: "schedule", schedule: "not-a-cron" },
      tasks: [{ id: "t1", type: "log" }],
    });
    expect(result.ok).toBe(false);
  });

  describe("wait tasks", () => {
    const withWait = (wait: unknown) =>
      validateWorkflowDefinition({
        id: "x",
        name: "X",
        trigger: { type: "event", event: "raid.received" },
        tasks: [{ id: "pause", type: "wait", wait }],
      });
    const paths = (r: ReturnType<typeof validateWorkflowDefinition>) => (r.ok ? [] : r.errors.map((e) => e.path));

    test("accepts a delay", () => {
      expect(withWait({ type: "delay", durationMs: 10_000 }).ok).toBe(true);
    });

    test("accepts an event wait with a timeout", () => {
      expect(withWait({ type: "event", event: "follow.received", timeout: "30s", onTimeout: "continue" }).ok).toBe(
        true
      );
    });

    test("rejects a delay out of bounds", () => {
      expect(paths(withWait({ type: "delay", durationMs: 0 }))).toEqual(["tasks[0].wait.durationMs"]);
      expect(paths(withWait({ type: "delay", durationMs: 24 * 60 * 60 * 1000 + 1 }))).toEqual([
        "tasks[0].wait.durationMs",
      ]);
      expect(paths(withWait({ type: "delay", durationMs: 1.5 }))).toEqual(["tasks[0].wait.durationMs"]);
    });

    test("rejects event fields on a delay", () => {
      expect(paths(withWait({ type: "delay", durationMs: 100, event: "e", timeout: "1s" }))).toEqual([
        "tasks[0].wait.event",
        "tasks[0].wait.timeout",
      ]);
    });

    test("rejects an event wait without an event", () => {
      expect(paths(withWait({ type: "event" }))).toEqual(["tasks[0].wait.event"]);
    });

    test("treats cleared fields on a delay as absent", () => {
      expect(
        withWait({ type: "delay", durationMs: 500, event: "", conditions: [], timeout: null, onTimeout: "" }).ok
      ).toBe(true);
    });

    test("reads an empty type as event and ignores a zero durationMs", () => {
      expect(withWait({ type: "", event: "follow.received", durationMs: 0 }).ok).toBe(true);
    });

    test("accepts an event wait with no timeout", () => {
      expect(withWait({ type: "event", event: "stream.ended" }).ok).toBe(true);
    });

    test("refuses a numeric timeout, which the engine reads as nanoseconds", () => {
      expect(paths(withWait({ type: "event", event: "e", timeout: 30000 }))).toEqual(["tasks[0].wait.timeout"]);
    });

    test("refuses timeouts the engine cannot parse or that are under a second", () => {
      for (const timeout of ["", "30", "5 minutes", "500ms", "-1m"]) {
        expect(paths(withWait({ type: "event", event: "e", timeout }))).toEqual(["tasks[0].wait.timeout"]);
      }
    });

    test("accepts Go duration strings", () => {
      for (const timeout of ["1s", "1.5s", "2m", "1h30m", "90s"]) {
        expect(withWait({ type: "event", event: "e", timeout }).ok).toBe(true);
      }
    });

    test("rejects a wait task without a wait config", () => {
      expect(paths(withWait(undefined))).toEqual(["tasks[0].wait"]);
    });
  });

  describe("env references", () => {
    const withParameters = (parameters: Record<string, unknown>) => ({
      id: "x",
      name: "X",
      trigger: { type: "event" as const, event: "bits.cheered" },
      tasks: [{ id: "t1", type: "action" as const, action: "print", parameters }],
    });

    test("refuses a function call that could only fail, with its path", () => {
      const r = validateWorkflowDefinition(
        withParameters({ request: ["plain", { text: "Hi ${shout(trigger.data.name)}" }] })
      );
      expect(r).toEqual({
        ok: false,
        errors: [
          {
            path: "tasks[0].parameters.request[1].text",
            message: '${shout(trigger.data.name)}: unknown function "shout"',
          },
        ],
      });
    });

    test("accepts function calls the engine can run", () => {
      const r = validateWorkflowDefinition(
        withParameters({ text: "Rolled ${random(1, 6)}: ${round(trigger.data.x, 2)}" })
      );
      expect(r.ok).toBe(true);
    });

    test("refuses ${env.*} in a nested step parameter, with its path", () => {
      const r = validateWorkflowDefinition(
        withParameters({ request: { headers: ["plain", { auth: "Bearer ${env.TWITCH_TOKEN}" }] } })
      );
      expect(r).toEqual({
        ok: false,
        errors: [{ path: "tasks[0].parameters.request.headers[1].auth", message: ENV_REFERENCE_MESSAGE }],
      });
    });

    test("refuses ${env.*} in a trigger condition", () => {
      const r = validateWorkflowDefinition({
        ...withParameters({ message: "hi" }),
        trigger: {
          type: "event" as const,
          event: "bits.cheered",
          conditions: [{ field: "${trigger.data.user}", operator: "eq" as const, value: "${env.OWNER}" }],
        },
      });
      expect(r.ok).toBe(false);
      if (!r.ok) {
        expect(r.errors).toEqual([{ path: "trigger.conditions[0].value", message: ENV_REFERENCE_MESSAGE }]);
      }
    });

    test("accepts a definition that reads only workflow sources", () => {
      expect(validateWorkflowDefinition(withParameters({ message: "${trigger.data.userName}" })).ok).toBe(true);
    });
  });

  describe("parseGoDurationMs", () => {
    test("follows time.ParseDuration", () => {
      expect(parseGoDurationMs("0")).toBe(0);
      expect(parseGoDurationMs("1h30m")).toBe(5_400_000);
      expect(parseGoDurationMs("1.5s")).toBe(1500);
      expect(parseGoDurationMs("250ms")).toBe(250);
      expect(parseGoDurationMs("-2s")).toBe(-2000);
      expect(parseGoDurationMs("10")).toBeNull();
      expect(parseGoDurationMs("")).toBeNull();
      expect(parseGoDurationMs("1d")).toBeNull();
    });
  });
});

describe("retired event names", () => {
  const withEvents = (trigger: string, wait: string) =>
    validateWorkflowDefinition({
      id: "x",
      name: "X",
      trigger: { type: "event", event: trigger },
      tasks: [{ id: "pause", type: "wait", wait: { type: "event", event: wait } }],
    });
  const problems = (r: ReturnType<typeof validateWorkflowDefinition>) =>
    r.ok ? [] : r.errors.map((e) => `${e.path}: ${e.message}`);

  const cases: { retired: string; canonical: string }[] = [
    { retired: "channel.follow", canonical: "follow.received" },
    { retired: "channel.cheer", canonical: "bits.cheered" },
    { retired: "stream.offline", canonical: "stream.ended" },
    { retired: "chat.command.hug", canonical: "command.hug.invoked" },
    { retired: "chat.command.*", canonical: "command.*.invoked" },
  ];

  for (const { retired, canonical } of cases) {
    test(`refuses ${retired} in a trigger and a wait, naming ${canonical}`, () => {
      expect(problems(withEvents(retired, "follow.received"))).toEqual([
        `trigger.event: "${retired}" is a retired event name; use "${canonical}"`,
      ]);
      expect(problems(withEvents("follow.received", retired))).toEqual([
        `tasks[0].wait.event: "${retired}" is a retired event name; use "${canonical}"`,
      ]);
    });
  }

  test("accepts canonical names, patterns over them, and names the rules do not know", () => {
    for (const name of ["follow.received", "command.*.invoked", "follow.>", "acme.custom"]) {
      expect(withEvents(name, name).ok).toBe(true);
    }
  });
});
