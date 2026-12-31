import { describe, expect, test } from "bun:test";
import {
  initWorkflowHandlers,
  parseWorkflowCreated,
  parseWorkflowDeleted,
  parseWorkflowUpdated,
} from "../src/workflow-event-handlers";

const sampleSteps = JSON.stringify([
  {
    id: "alert",
    type: "action",
    action: "function",
    function: "twitch_platform:function:play_alert",
    parameters: { text: "hello" },
    $ref: "twitch_platform:action:play_alert",
  },
]);

const sampleTrigger = JSON.stringify({
  $ref: "twitch_platform:trigger:twitch.channel.follow",
  type: "event",
  event: "twitch.channel.follow",
});

describe("parseWorkflowCreated", () => {
  test("maps Go-cased GORM payload to a workflow.created event", () => {
    const ce = {
      client_id: "client-a",
      data: {
        ID: "wf-uuid",
        Name: "wolfy_profile/Someone Follows the Stream",
        Steps: sampleSteps,
        Trigger: sampleTrigger,
      },
    };

    const { clientId, event } = parseWorkflowCreated(ce);
    expect(clientId).toBe("client-a");
    expect(event).not.toBeNull();
    if (!event) return;
    expect(event.type).toBe("workflow.created");
    expect(event.workflow.id).toBe("wf-uuid");
    expect(event.workflow.isEnabled).toBe(false);
    expect(event.workflow.definition?.name).toBe("wolfy_profile/Someone Follows the Stream");
    // The persisted trigger JSON also carries a `$ref` graph-metadata
    // key that isn't on the typed `TriggerConfig` shape; assert via
    // index access so the typed surface stays clean.
    const trigger = event.workflow.definition?.trigger as Record<string, unknown>;
    expect(trigger.type).toBe("event");
    expect(trigger.event).toBe("twitch.channel.follow");
    expect(trigger.$ref).toBe("twitch_platform:trigger:twitch.channel.follow");
    expect(event.workflow.definition?.tasks).toHaveLength(1);
    expect(event.workflow.definition?.tasks?.[0]?.id).toBe("alert");
  });

  test("also accepts snake_case payloads (forward compat)", () => {
    const ce = {
      data: {
        id: "wf-2",
        name: "snake",
        steps_json: sampleSteps,
        trigger_json: sampleTrigger,
      },
    };
    const { event } = parseWorkflowCreated(ce);
    expect(event).not.toBeNull();
    expect(event?.workflow.id).toBe("wf-2");
    expect(event?.workflow.definition?.name).toBe("snake");
  });

  test("returns null event when trigger JSON is missing", () => {
    const ce = {
      data: { ID: "wf-3", Name: "no-trigger", Steps: sampleSteps },
    };
    const { event } = parseWorkflowCreated(ce);
    expect(event).toBeNull();
  });

  test("returns null event when id is missing", () => {
    const ce = {
      data: { Name: "no-id", Steps: sampleSteps, Trigger: sampleTrigger },
    };
    const { event } = parseWorkflowCreated(ce);
    expect(event).toBeNull();
  });

  test("defaults a missing client_id extension to an empty string", () => {
    const ce = {
      data: {
        ID: "wf-4",
        Name: "x",
        Steps: sampleSteps,
        Trigger: sampleTrigger,
      },
    };
    const { clientId } = parseWorkflowCreated(ce);
    expect(clientId).toBe("");
  });

  test("threads projection_key onto the snapshot when present", () => {
    const ce = {
      data: {
        id: "wf-pk",
        name: "with pk",
        steps_json: sampleSteps,
        trigger_json: sampleTrigger,
        projection_key: "wolfy_profile:1.0.0:abc1234:workflow:follow-workflow",
      },
    };
    const { event } = parseWorkflowCreated(ce);
    expect(event?.workflow.projectionKey).toBe("wolfy_profile:1.0.0:abc1234:workflow:follow-workflow");
  });

  test("leaves projectionKey undefined when payload omits projection_key", () => {
    const ce = {
      data: {
        id: "wf-no-pk",
        name: "user wf",
        steps_json: sampleSteps,
        trigger_json: sampleTrigger,
      },
    };
    const { event } = parseWorkflowCreated(ce);
    expect(event?.workflow).not.toHaveProperty("projectionKey");
  });

  test("says a kept workflow no longer belongs to its module", () => {
    const data = {
      id: "w1",
      name: "Raid",
      steps_json: sampleSteps,
      trigger_json: sampleTrigger,
      created_by_type: "USER",
    };
    expect(parseWorkflowUpdated({ data }).event?.workflow.projectionKey).toBe("");
  });

  test("propagates enabled=true from the publisher payload", () => {
    const ce = {
      data: {
        id: "wf-enabled",
        name: "n",
        enabled: true,
        steps_json: sampleSteps,
        trigger_json: sampleTrigger,
      },
    };
    const { event } = parseWorkflowCreated(ce);
    expect(event?.workflow.isEnabled).toBe(true);
  });

  test("defaults isEnabled to false when payload omits enabled", () => {
    const ce = {
      data: {
        id: "wf-default",
        name: "n",
        steps_json: sampleSteps,
        trigger_json: sampleTrigger,
      },
    };
    const { event } = parseWorkflowCreated(ce);
    expect(event?.workflow.isEnabled).toBe(false);
  });

  test("accepts Go-cased Enabled key", () => {
    const ce = {
      data: {
        ID: "wf-go-cased",
        Name: "n",
        Enabled: true,
        Steps: sampleSteps,
        Trigger: sampleTrigger,
      },
    };
    const { event } = parseWorkflowCreated(ce);
    expect(event?.workflow.isEnabled).toBe(true);
  });
});

describe("parseWorkflowUpdated", () => {
  test("emits a workflow.updated event with the same shape as created", () => {
    const ce = {
      data: {
        ID: "wf-5",
        Name: "updated",
        Steps: sampleSteps,
        Trigger: sampleTrigger,
      },
    };
    const { event } = parseWorkflowUpdated(ce);
    expect(event).not.toBeNull();
    expect(event?.type).toBe("workflow.updated");
    expect(event?.workflow.id).toBe("wf-5");
  });
});

describe("workflow times", () => {
  test("carries the times the workflow was made and last written", () => {
    const { event } = parseWorkflowUpdated({
      data: {
        id: "wf-times",
        name: "timed",
        steps_json: sampleSteps,
        trigger_json: sampleTrigger,
        created_at: "2026-01-02T03:04:05.0000006Z",
        updated_at: "2026-01-02T04:04:05.0000006Z",
      },
    });
    expect(event?.workflow.createdAt).toBe("2026-01-02T03:04:05.0000006Z");
    expect(event?.workflow.updatedAt).toBe("2026-01-02T04:04:05.0000006Z");
  });

  test("stamps a row that carries no times with when it arrived", () => {
    const before = Date.now();
    const { event } = parseWorkflowUpdated({
      data: { id: "wf-untimed", name: "untimed", steps_json: sampleSteps, trigger_json: sampleTrigger },
    });
    expect(Date.parse(event?.workflow.updatedAt ?? "")).toBeGreaterThanOrEqual(before);
    expect(event?.workflow.createdAt).toBe(event?.workflow.updatedAt);
  });
});

describe("parseWorkflowDeleted", () => {
  test("reads lowercase id from delete payload", () => {
    const ce = {
      client_id: "client-z",
      data: { id: "wf-deleted" },
    };
    const { clientId, event } = parseWorkflowDeleted(ce);
    expect(clientId).toBe("client-z");
    expect(event).not.toBeNull();
    expect(event?.type).toBe("workflow.deleted");
    expect(event?.workflowId).toBe("wf-deleted");
  });

  test("threads merged_into onto the deleted event when present", () => {
    const { event } = parseWorkflowDeleted({ data: { id: "wf-old", merged_into: "wf-kept" } });
    expect(event?.mergedInto).toBe("wf-kept");
  });

  test("falls back to entity_id extension if data lacks id", () => {
    const ce = {
      entity_id: "wf-from-extension",
      data: {},
    };
    const { event } = parseWorkflowDeleted(ce);
    expect(event?.workflowId).toBe("wf-from-extension");
  });

  test("returns null event when no workflow id is present anywhere", () => {
    const { event } = parseWorkflowDeleted({ data: {} });
    expect(event).toBeNull();
  });

  test("threads projection_key onto the deleted event when present", () => {
    const ce = {
      data: {
        id: "wf-deleted",
        projection_key: "wolfy_profile:1.0.0:abc1234:workflow:follow-workflow",
      },
    };
    const { event } = parseWorkflowDeleted(ce);
    expect(event?.projectionKey).toBe("wolfy_profile:1.0.0:abc1234:workflow:follow-workflow");
  });

  test("leaves projectionKey undefined on USER-authored workflow deletes", () => {
    const ce = {
      data: { id: "user-wf" },
    };
    const { event } = parseWorkflowDeleted(ce);
    expect(event).not.toBeNull();
    expect(event).not.toHaveProperty("projectionKey");
  });
});

// ---------------------------------------------------------------------------
// initWorkflowHandlers — end-to-end subscribe -> parse -> webhook wiring,
// same FakeNatsClient/FakeWebhookClient pattern as
// overlay-token-handlers.test.ts.
// ---------------------------------------------------------------------------

const noopLogger = {
  debug: () => {},
  info: () => {},
  warn: () => {},
  error: () => {},
  child: () => noopLogger,
  withContext: () => noopLogger,
} as any;

class FakeNatsClient {
  private handlers: Map<string, (msg: { data: Uint8Array; subject: string }) => void | Promise<void>> = new Map();
  async subscribe(
    subject: string,
    handler: (msg: { data: Uint8Array; subject: string }) => void | Promise<void>
  ): Promise<void> {
    this.handlers.set(subject, handler);
  }
  async publish(): Promise<void> {}
  async request(): Promise<{ data: Uint8Array; subject: string }> {
    return { data: new Uint8Array(), subject: "" };
  }
  async dispatch(subject: string, data: Record<string, unknown>): Promise<void> {
    for (const [pattern, handler] of this.handlers) {
      if (subjectMatchesPattern(pattern, subject)) {
        await handler({ data: new TextEncoder().encode(JSON.stringify(data)), subject, json: () => data } as any);
        return;
      }
    }
    throw new Error(`No handler registered for subject: ${subject}`);
  }
}

function subjectMatchesPattern(pattern: string, subject: string): boolean {
  const patternParts = pattern.split(".");
  const subjectParts = subject.split(".");
  if (patternParts.length !== subjectParts.length) return false;
  for (let i = 0; i < patternParts.length; i++) {
    if (patternParts[i] !== "*" && patternParts[i] !== subjectParts[i]) return false;
  }
  return true;
}

class FakeWebhookClient {
  public sentEvents: Array<{ type: string; [key: string]: unknown }> = [];
  async send(event: { type: string; [key: string]: unknown }): Promise<void> {
    this.sentEvents.push(event);
  }
  async refreshCallbackUrls(): Promise<void> {}
}

describe("initWorkflowHandlers", () => {
  test("db.workflow.created dispatches a workflow.created webhook", async () => {
    const nats = new FakeNatsClient();
    const webhook = new FakeWebhookClient();
    await initWorkflowHandlers(nats as any, webhook as any, noopLogger);

    await nats.dispatch("db.workflow.created", {
      data: { ID: "wf-1", Name: "My Workflow", Steps: sampleSteps, Trigger: sampleTrigger },
    });

    expect(webhook.sentEvents).toHaveLength(1);
    expect(webhook.sentEvents[0]?.type).toBe("workflow.created");
  });

  test("db.workflow.deleted dispatches a workflow.deleted webhook", async () => {
    const nats = new FakeNatsClient();
    const webhook = new FakeWebhookClient();
    await initWorkflowHandlers(nats as any, webhook as any, noopLogger);

    await nats.dispatch("db.workflow.deleted", {
      data: { id: "wf-1" },
    });

    expect(webhook.sentEvents).toHaveLength(1);
    expect(webhook.sentEvents[0]?.type).toBe("workflow.deleted");
  });

  test("skips the webhook when the payload is missing required fields", async () => {
    const nats = new FakeNatsClient();
    const webhook = new FakeWebhookClient();
    await initWorkflowHandlers(nats as any, webhook as any, noopLogger);

    await nats.dispatch("db.workflow.created", { data: {} });

    expect(webhook.sentEvents).toHaveLength(0);
  });
});

describe("workflow groups on workflow events", () => {
  test("carries group_ids when db-proxy sends them", () => {
    const { event } = parseWorkflowUpdated({
      data: { id: "wf-g", name: "n", trigger_json: sampleTrigger, steps_json: "[]", group_ids: ["g-1", "g-2"] },
    });
    expect(event?.workflow.groupIds).toEqual(["g-1", "g-2"]);
  });

  test("leaves groupIds absent for a db-proxy without groups", () => {
    const { event } = parseWorkflowUpdated({
      data: { id: "wf-g", name: "n", trigger_json: sampleTrigger, steps_json: "[]" },
    });
    expect(event?.workflow).not.toHaveProperty("groupIds");
  });
});
