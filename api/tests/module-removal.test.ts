import { describe, expect, test } from "bun:test";
import type { ModuleRemovalAnswers } from "@woofx3/api";
import { parseCommandUpdated } from "../src/command-event-handlers";
import { readWaitingFor, toItemVersion, toRemovalBody, toRemovalPlan } from "../src/module-removal";
import { parseWorkflowUpdated } from "../src/workflow-event-handlers";

describe("module removal", () => {
  test("the plan reaches the client in its own terms", () => {
    const plan = toRemovalPlan({
      items: [
        {
          type: "MODULE_ITEM_TYPE_COMMAND",
          id: "c1",
          name: "!hug",
          from_module: true,
          uses_trigger: false,
          module_steps: 1,
          total_steps: 3,
          module_widgets: 0,
          can_keep_without_steps: true,
        },
      ],
      untouched: 4,
      overlays: [{ id: "s1", name: "Main" }],
      instances: [{ kind: "counter", name: "Deaths" }],
      has_saved_values: true,
      used_by_modules: [],
    });
    expect(plan.items).toEqual([
      {
        type: "command",
        id: "c1",
        name: "!hug",
        fromModule: true,
        usesTrigger: false,
        moduleSteps: 1,
        totalSteps: 3,
        moduleWidgets: 0,
        canKeepWithoutSteps: true,
      },
    ]);
    expect({ untouched: plan.untouched, saved: plan.hasSavedValues }).toEqual({ untouched: 4, saved: true });
  });

  test("answers are sent in barkloader's words", () => {
    const body = toRemovalBody({
      decisions: [{ type: "workflow", id: "w1", action: "keep_without_steps" }],
      deleteSavedData: false,
    });
    expect(JSON.parse(body)).toEqual({
      decisions: [{ type: "workflow", id: "w1", action: "keep_without_steps" }],
      delete_saved_data: false,
    });
  });

  test.each([
    [{ type: "scene", id: "w1", action: "keep" }],
    [{ type: "workflow", id: "", action: "keep" }],
    [{ type: "workflow", id: "w1", action: "archive" }],
    [{ type: "toString", id: "w1", action: "keep" }],
  ])("refuses %p", (decision) => {
    const answers = { decisions: [decision], deleteSavedData: false } as unknown as ModuleRemovalAnswers;
    expect(() => toRemovalBody(answers)).toThrow("Not a removal decision");
  });

  test("an unknown kind of item is an error, not a guess", () => {
    const version = {
      type: "MODULE_ITEM_TYPE_UNSPECIFIED" as const,
      id: "x",
      name: "x",
      manifestId: "x",
      canSwap: true,
    };
    expect(() => toItemVersion(version)).toThrow("Unknown kind");
  });

  test("events carry what an item waits for and the key it had", () => {
    const waiting_for = [{ module_id: "hype", name: "Hype Board" }];
    const entity = { id: "w1", name: "Raid", trigger: "{}", steps: "[]", former_projection_key: "k", waiting_for };
    const workflow = parseWorkflowUpdated({ data: entity }).event?.workflow;
    expect(workflow?.waitingFor).toEqual([{ moduleId: "hype", name: "Hype Board" }]);
    expect(workflow?.formerProjectionKey).toBe("k");
    const command = parseCommandUpdated({ data: { id: "c1", command: "hug", waiting_for } })?.command;
    expect(command?.waitingFor).toEqual([{ moduleId: "hype", name: "Hype Board" }]);
    expect(readWaitingFor(undefined)).toEqual([]);
  });
});
