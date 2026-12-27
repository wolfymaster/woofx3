import { describe, expect, test } from "bun:test";
import {
  initModuleHandlers,
  parseModuleActionDeregistered,
  parseModuleActionRegistered,
  parseModuleDeleted,
  parseModuleDeleteFailed,
  parseModuleFunctionRegistered,
  parseModuleInstalled,
  parseModuleInstallFailed,
  parseModuleTriggerDeregistered,
  parseModuleTriggerRegistered,
  parseModuleWidgetDeregistered,
  parseModuleWidgetRegistered,
} from "../src/module-event-handlers";

describe("parseModuleTriggerRegistered", () => {
  test("maps snake_case NATS payload to camelCase webhook shape", () => {
    const ce = {
      data: {
        module_prefix: "twitch",
        module_key: "twitch:1.0.0:abcdef1",
        module_name: "Twitch",
        version: "1.0.0",
        triggers: [
          {
            id: "uuid-1",
            taxonomy: ["platform.twitch", "function.chat"],
            name: "follow.received",
            description: "desc",
            event: "twitch.channel.follow",
            config_schema: "[]",
            allow_variants: false,
            created_by_type: "MODULE",
            created_by_ref: "twitch",
          },
        ],
      },
      client_id: "client-a",
    };

    const result = parseModuleTriggerRegistered(ce);

    expect(result).toEqual({
      clientId: "client-a",
      event: {
        type: "module.trigger.registered",
        modulePrefix: "twitch",
        moduleKey: "twitch:1.0.0:abcdef1",
        moduleName: "Twitch",
        version: "1.0.0",
        triggers: [
          {
            id: "uuid-1",
            taxonomy: ["platform.twitch", "function.chat"],
            name: "follow.received",
            description: "desc",
            event: "twitch.channel.follow",
            configSchema: "[]",
            allowVariants: false,
            createdByType: "MODULE",
            createdByRef: "twitch",
          },
        ],
      },
    });
  });

  test("carries a declared emits shape through", () => {
    const emits = JSON.stringify({ fields: [{ path: "bits", type: "number" }] });
    const ce = {
      data: {
        module_key: "k",
        triggers: [{ id: "uuid-1", name: "cheer", emits }],
      },
    };

    const result = parseModuleTriggerRegistered(ce);

    expect(result.event.triggers[0]?.emits).toBe(emits);
  });

  // The db column defaults to "{}". Forwarding that would make every trigger
  // look like it declares a shape naming nothing, and the UI would stop
  // falling back to the configFields derivation.
  test("omits an undeclared emits rather than forwarding the column default", () => {
    const ce = {
      data: {
        module_key: "k",
        triggers: [
          { id: "uuid-1", name: "a", emits: "{}" },
          { id: "uuid-2", name: "b" },
        ],
      },
    };

    const result = parseModuleTriggerRegistered(ce);

    expect(result.event.triggers[0]).not.toHaveProperty("emits");
    expect(result.event.triggers[1]).not.toHaveProperty("emits");
  });

  test("carries a declared sentence and omits the empty column default", () => {
    const ce = {
      data: {
        module_key: "k",
        triggers: [
          { id: "uuid-1", name: "a", sentence: "{reward} is redeemed" },
          { id: "uuid-2", name: "b", sentence: "" },
        ],
      },
    };

    const result = parseModuleTriggerRegistered(ce);

    expect(result.event.triggers[0]?.sentence).toBe("{reward} is redeemed");
    expect(result.event.triggers[1]).not.toHaveProperty("sentence");
  });

  test("carries transport through, and omits it when the engine sent none", () => {
    const ce = {
      data: {
        module_key: "k",
        triggers: [
          { id: "uuid-1", name: "orders", transport: "webhook" },
          { id: "uuid-2", name: "cheer" },
        ],
      },
    };

    const result = parseModuleTriggerRegistered(ce);

    expect(result.event.triggers[0]?.transport).toBe("webhook");
    expect(result.event.triggers[1]).not.toHaveProperty("transport");
  });

  test("defaults missing fields to empty values", () => {
    const ce = { data: {} };
    const result = parseModuleTriggerRegistered(ce);
    expect(result.clientId).toBe("");
    expect(result.event.moduleKey).toBe("");
    expect(result.event.moduleName).toBe("");
    expect(result.event.version).toBe("");
    expect(result.event.triggers).toEqual([]);
  });

  test("reads top-level keys if `data` is absent (legacy envelopes)", () => {
    const ce = {
      module_key: "k",
      module_name: "n",
      version: "v",
      triggers: [],
    };
    const result = parseModuleTriggerRegistered(ce);
    expect(result.event.moduleKey).toBe("k");
    expect(result.event.moduleName).toBe("n");
  });

  test("passes projection_key through as projectionKey on each trigger", () => {
    const ce = {
      data: {
        module_prefix: "twitch",
        module_key: "twitch:1.0.0:abcdef1",
        module_name: "Twitch",
        version: "1.0.0",
        triggers: [
          {
            id: "uuid-1",
            taxonomy: ["platform.twitch"],
            name: "follow.received",
            description: "desc",
            event: "twitch.channel.follow",
            config_schema: "[]",
            allow_variants: false,
            created_by_type: "MODULE",
            created_by_ref: "twitch",
            projection_key: "twitch:1.0.0:abcdef1:trigger:follow.received",
          },
        ],
      },
    };
    const result = parseModuleTriggerRegistered(ce);
    expect(result.event.triggers[0]?.projectionKey).toBe("twitch:1.0.0:abcdef1:trigger:follow.received");
  });

  test("leaves projectionKey undefined when payload omits projection_key", () => {
    const ce = {
      data: {
        module_key: "k",
        triggers: [{ id: "uuid-1" }],
      },
    };
    const result = parseModuleTriggerRegistered(ce);
    expect(result.event.triggers[0]).not.toHaveProperty("projectionKey");
  });
});

describe("parseModuleActionRegistered", () => {
  test("maps snake_case NATS payload to camelCase webhook shape", () => {
    const ce = {
      data: {
        module_prefix: "twitch",
        module_key: "twitch:1.0.0:abcdef1",
        module_name: "Twitch",
        version: "1.0.0",
        actions: [
          {
            id: "uuid-a",
            name: "send",
            description: "desc",
            call: "mod.send",
            type: "function",
            params_schema: "{}",
            taxonomy: ["platform.govee", "function.lighting"],
            created_by_type: "MODULE",
            created_by_ref: "twitch",
          },
        ],
      },
      client_id: "client-b",
    };

    const result = parseModuleActionRegistered(ce);

    expect(result).toEqual({
      clientId: "client-b",
      event: {
        type: "module.action.registered",
        modulePrefix: "twitch",
        moduleKey: "twitch:1.0.0:abcdef1",
        moduleName: "Twitch",
        version: "1.0.0",
        actions: [
          {
            id: "uuid-a",
            name: "send",
            description: "desc",
            call: "mod.send",
            type: "function",
            paramsSchema: "{}",
            taxonomy: ["platform.govee", "function.lighting"],
            createdByType: "MODULE",
            createdByRef: "twitch",
          },
        ],
      },
    });
  });

  test("degrades a malformed (non-array) taxonomy to an empty array", () => {
    const ce = {
      data: {
        module_key: "k",
        actions: [{ id: "uuid-a", name: "send", taxonomy: "not-an-array" }],
      },
    };
    const result = parseModuleActionRegistered(ce);
    expect(result.event.actions[0]?.taxonomy).toEqual([]);
  });

  test("filters non-string entries out of a taxonomy array", () => {
    const ce = {
      data: {
        module_key: "k",
        actions: [{ id: "uuid-a", name: "send", taxonomy: ["platform.twitch", 42, null] }],
      },
    };
    const result = parseModuleActionRegistered(ce);
    expect(result.event.actions[0]?.taxonomy).toEqual(["platform.twitch"]);
  });

  test("passes projection_key through as projectionKey on each action", () => {
    const ce = {
      data: {
        module_key: "twitch:1.0.0:abcdef1",
        actions: [
          {
            id: "uuid-a",
            name: "send",
            created_by_type: "MODULE",
            created_by_ref: "twitch",
            projection_key: "twitch:1.0.0:abcdef1:action:send",
          },
        ],
      },
    };
    const result = parseModuleActionRegistered(ce);
    expect(result.event.actions[0]?.projectionKey).toBe("twitch:1.0.0:abcdef1:action:send");
  });

  test("leaves projectionKey undefined when payload omits projection_key", () => {
    const ce = {
      data: {
        module_key: "k",
        actions: [{ id: "uuid-a" }],
      },
    };
    const result = parseModuleActionRegistered(ce);
    expect(result.event.actions[0]).not.toHaveProperty("projectionKey");
  });

  test("carries a declared sentence and omits the empty column default", () => {
    const ce = {
      data: {
        module_key: "k",
        actions: [
          { id: "uuid-a", name: "increment", sentence: "Add {amount} to {counter}" },
          { id: "uuid-b", name: "reset", sentence: "" },
        ],
      },
    };

    const result = parseModuleActionRegistered(ce);

    expect(result.event.actions[0]?.sentence).toBe("Add {amount} to {counter}");
    expect(result.event.actions[1]).not.toHaveProperty("sentence");
  });
});

describe("parseModuleWidgetRegistered", () => {
  test("maps snake_case NATS payload to camelCase webhook shape", () => {
    const ce = {
      data: {
        module_prefix: "scene_widgets",
        module_key: "scene_widgets:1.0.0:abc",
        module_name: "Scene Widgets",
        version: "1.0.0",
        widgets: [
          {
            id: "uuid-w1",
            canonical_id: "scene_widgets:widget:raid_counter",
            projection_key: "scene_widgets:1.0.0:abc:widget:raid_counter",
            manifest_id: "raid_counter",
            name: "Raid Counter",
            description: "Counts incoming raids",
            directory: "widgets/raid_counter",
            alert_types: ["raid"],
            settings_schema: JSON.stringify([
              {
                id: "minViewers",
                type: "number",
                label: "Minimum viewers",
                defaultValue: 1,
              },
              {
                id: "tier",
                type: "select",
                label: "Display tier",
                defaultValue: "default",
                options: [
                  { label: "Default", value: "default" },
                  { label: "Big", value: "big" },
                ],
              },
            ]),
            surfaces: ["scene", "alert"],
            hosts_surface: "",
            created_by_type: "MODULE",
            created_by_ref: "scene_widgets",
          },
        ],
      },
      client_id: "client-x",
    };

    const result = parseModuleWidgetRegistered(ce);

    expect(result).toEqual({
      clientId: "client-x",
      event: {
        type: "module.widget.registered",
        modulePrefix: "scene_widgets",
        moduleKey: "scene_widgets:1.0.0:abc",
        moduleName: "Scene Widgets",
        version: "1.0.0",
        widgets: [
          {
            id: "uuid-w1",
            canonicalId: "scene_widgets:widget:raid_counter",
            projectionKey: "scene_widgets:1.0.0:abc:widget:raid_counter",
            manifestId: "raid_counter",
            name: "Raid Counter",
            description: "Counts incoming raids",
            directory: "widgets/raid_counter",
            alertTypes: ["raid"],
            settings: [
              {
                id: "minViewers",
                type: "number",
                label: "Minimum viewers",
                defaultValue: 1,
              },
              {
                id: "tier",
                type: "select",
                label: "Display tier",
                defaultValue: "default",
                options: [
                  { label: "Default", value: "default" },
                  { label: "Big", value: "big" },
                ],
              },
            ],
            surfaces: ["scene", "alert"],
            // The raw widget declares none, so the parser reports an empty axis
            // rather than inventing one.
            taxonomy: [],
            // Likewise for the kinds it plays itself.
            behaviorKinds: { transitions: [], effects: [] },
            createdByType: "MODULE",
            createdByRef: "scene_widgets",
          },
        ],
      },
    });
  });

  test("carries the kinds a widget declares, dropping entries without an id", () => {
    const ce = {
      data: {
        module_key: "k",
        widgets: [
          {
            id: "uuid-w1",
            manifest_id: "text",
            name: "Text",
            directory: "widgets/text",
            behavior_kinds: {
              transitions: [{ id: "typewriter", label: "Typewriter" }, { id: "wave" }, { label: "No id" }, "fade"],
              effects: [{ id: "sparkle", label: "Sparkle" }],
            },
          },
        ],
      },
    };
    const result = parseModuleWidgetRegistered(ce);
    expect(result.event.widgets[0]?.behaviorKinds).toEqual({
      transitions: [
        { id: "typewriter", label: "Typewriter" },
        { id: "wave", label: "wave" },
      ],
      effects: [{ id: "sparkle", label: "Sparkle" }],
    });
  });

  test("maps a widget's declared fields onto the shared ConfigField shape", () => {
    const ce = {
      data: {
        module_key: "k",
        widgets: [
          {
            id: "uuid-w1",
            manifest_id: "x",
            name: "X",
            directory: "widgets/x",
            alertTypes: ["follow"],
            settings_schema: JSON.stringify([
              {
                id: "label",
                type: "text",
                label: "Label",
                defaultValue: "hi",
              },
            ]),
          },
        ],
      },
    };
    const result = parseModuleWidgetRegistered(ce);
    expect(result.event.widgets[0]?.alertTypes).toEqual(["follow"]);
    expect(result.event.widgets[0]?.settings[0]).toEqual({
      id: "label",
      type: "text",
      label: "Label",
      defaultValue: "hi",
    });
  });

  test("defaults missing fields to empty values", () => {
    const ce = { data: {} };
    const result = parseModuleWidgetRegistered(ce);
    expect(result.event.moduleKey).toBe("");
    expect(result.event.widgets).toEqual([]);
  });

  test("widget description is omitted when blank", () => {
    const ce = {
      data: {
        module_key: "k",
        widgets: [
          {
            id: "uuid-w1",
            manifest_id: "x",
            name: "X",
            directory: "d",
            alert_types: [],
            settings_schema: "[]",
          },
        ],
      },
    };
    const result = parseModuleWidgetRegistered(ce);
    expect(result.event.widgets[0]).not.toHaveProperty("description");
  });

  test("settings without options leave the options field unset", () => {
    const ce = {
      data: {
        module_key: "k",
        widgets: [
          {
            id: "w",
            manifest_id: "x",
            name: "X",
            directory: "d",
            alert_types: [],
            settings_schema: JSON.stringify([{ id: "k", type: "number", label: "L", defaultValue: 0 }]),
          },
        ],
      },
    };
    const result = parseModuleWidgetRegistered(ce);
    expect(result.event.widgets[0]?.settings[0]).not.toHaveProperty("options");
  });
});

describe("parseModuleWidgetDeregistered", () => {
  test("maps full-module-delete payload (carries module_key + name + version)", () => {
    const ce = {
      data: {
        module_prefix: "scene_widgets",
        module_key: "scene_widgets:1.0.0:abc",
        module_name: "Scene Widgets",
        version: "1.0.0",
        widgets: [
          {
            id: "uuid-w1",
            canonical_id: "scene_widgets:widget:raid_counter",
            projection_key: "scene_widgets:1.0.0:abc:widget:raid_counter",
            manifest_id: "raid_counter",
            name: "Raid Counter",
            directory: "widgets/raid_counter",
            alert_types: ["raid"],
            settings_schema: "[]",
            created_by_type: "MODULE",
            created_by_ref: "scene_widgets",
          },
        ],
      },
      client_id: "client-x",
    };

    const result = parseModuleWidgetDeregistered(ce);

    expect(result.clientId).toBe("client-x");
    expect(result.event.type).toBe("module.widget.deregistered");
    expect(result.event.moduleKey).toBe("scene_widgets:1.0.0:abc");
    expect(result.event.moduleName).toBe("Scene Widgets");
    expect(result.event.version).toBe("1.0.0");
    expect(result.event.widgets).toHaveLength(1);
    expect(result.event.widgets[0]?.manifestId).toBe("raid_counter");
    expect(result.event.widgets[0]?.canonicalId).toBe("scene_widgets:widget:raid_counter");
  });
});

describe("parseModuleInstalled", () => {
  test("maps snake_case NATS payload to the ModuleInstalledEvent shape", () => {
    const ce = {
      data: {
        module_name: "Twitch",
        module_key: "twitch:1.0.0:abcdef1",
        version: "1.0.0",
        author: "woofx3",
        taxonomy: ["platform.twitch"],
        description: "Twitch integration",
      },
      client_id: "client-x",
    };

    const result = parseModuleInstalled(ce);

    expect(result.clientId).toBe("client-x");
    expect(result.event.type).toBe("module.installed");
    expect(result.event.moduleName).toBe("Twitch");
    expect(result.event.moduleKey).toBe("twitch:1.0.0:abcdef1");
    expect(result.event.version).toBe("1.0.0");
    expect(result.event.author).toBe("woofx3");
    expect(result.event.taxonomy).toEqual(["platform.twitch"]);
    expect(result.event.description).toBe("Twitch integration");
  });

  test("defaults missing fields to empty string/array", () => {
    const result = parseModuleInstalled({ data: {} });
    expect(result.event.moduleName).toBe("");
    expect(result.event.taxonomy).toEqual([]);
    expect(result.event).not.toHaveProperty("source");
  });

  test("carries where the module came from", () => {
    const upload = parseModuleInstalled({ data: { source: "upload", upload_resource_id: "res-1" } });
    expect(upload.event).toMatchObject({ source: "upload", uploadResourceId: "res-1" });

    const marketplace = parseModuleInstalled({ data: { source: "marketplace" } });
    expect(marketplace.event.source).toBe("marketplace");
    expect(marketplace.event).not.toHaveProperty("uploadResourceId");

    for (const data of [{ source: "upload" }, { source: "somewhere" }]) {
      expect(parseModuleInstalled({ data }).event).not.toHaveProperty("source");
    }
  });
});

describe("parseModuleDeleted", () => {
  test("maps snake_case NATS payload to the ModuleDeletedEvent shape", () => {
    const result = parseModuleDeleted({
      data: { module_name: "Twitch", module_key: "twitch:1.0.0:abcdef1" },
      client_id: "client-x",
    });
    expect(result.clientId).toBe("client-x");
    expect(result.event.type).toBe("module.deleted");
    expect(result.event.moduleName).toBe("Twitch");
    expect(result.event.moduleKey).toBe("twitch:1.0.0:abcdef1");
  });
});

describe("parseModuleDeleteFailed", () => {
  test("maps in_use_resources including nested used_by refs", () => {
    const result = parseModuleDeleteFailed({
      data: {
        module_name: "Twitch",
        module_key: "twitch:1.0.0:abcdef1",
        error: "resource in use",
        in_use_resources: [
          {
            resource_id: "res-1",
            resource_type: "trigger",
            resource_name: "twitch.channel.cheer",
            resource_display_name: "Channel Cheer",
            used_by: [{ source_type: "workflow", source_id: "wf-1", source_name: "My Workflow", context: "trigger" }],
          },
        ],
      },
    });

    expect(result.event.type).toBe("module.delete_failed");
    expect(result.event.error).toBe("resource in use");
    expect(result.event.inUseResources).toHaveLength(1);
    expect(result.event.inUseResources[0]?.resourceDisplayName).toBe("Channel Cheer");
    expect(result.event.inUseResources[0]?.usedBy[0]?.sourceName).toBe("My Workflow");
  });

  test("defaults error to 'Unknown error' when absent", () => {
    const result = parseModuleDeleteFailed({ data: {} });
    expect(result.event.error).toBe("Unknown error");
    expect(result.event.inUseResources).toEqual([]);
  });
});

describe("parseModuleInstallFailed", () => {
  test("maps snake_case NATS payload to the ModuleInstallFailedEvent shape", () => {
    const result = parseModuleInstallFailed({
      data: { module_name: "Twitch", module_key: "twitch:1.0.0:abcdef1", version: "1.0.0", error: "manifest invalid" },
    });
    expect(result.event.type).toBe("module.install_failed");
    expect(result.event.error).toBe("manifest invalid");
  });

  test("maps the command conflicts an install stopped for", () => {
    const raw = { manifest_id: "sr", name: "Song request", command: "song", command_id: "c-1", owner_module_id: "" };
    const { event } = parseModuleInstallFailed({ data: { command_conflicts: [raw] } });
    expect(event.commandConflicts).toEqual([
      { manifestId: "sr", name: "Song request", command: "song", commandId: "c-1", ownerModuleId: "" },
    ]);
    expect(parseModuleInstallFailed({ data: {} }).event).not.toHaveProperty("commandConflicts");
  });

  test("defaults error to 'Unknown error' when absent", () => {
    const result = parseModuleInstallFailed({ data: {} });
    expect(result.event.error).toBe("Unknown error");
  });
});

// ---------------------------------------------------------------------------
// initModuleHandlers — end-to-end subscribe -> parse -> webhook wiring,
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
        // module-event-handlers.ts reads via msg.json(), not
        // TextDecoder(msg.data) — provide both so either style works.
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
  if (patternParts.length !== subjectParts.length) {
    return false;
  }
  for (let i = 0; i < patternParts.length; i++) {
    if (patternParts[i] !== "*" && patternParts[i] !== subjectParts[i]) {
      return false;
    }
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

describe("initModuleHandlers", () => {
  test("db.module_action.registered dispatches to the webhook client", async () => {
    const nats = new FakeNatsClient();
    const webhook = new FakeWebhookClient();
    await initModuleHandlers(nats as any, webhook as any, noopLogger);

    await nats.dispatch("db.module_action.registered", {
      module_key: "twitch:1.0.0:abc",
      module_name: "Twitch",
      version: "1.0.0",
      actions: [],
    });

    expect(webhook.sentEvents).toHaveLength(1);
    expect(webhook.sentEvents[0]?.type).toBe("module.action.registered");
  });

  test("db.module.installed dispatches a ModuleInstalledEvent", async () => {
    const nats = new FakeNatsClient();
    const webhook = new FakeWebhookClient();
    await initModuleHandlers(nats as any, webhook as any, noopLogger);

    await nats.dispatch("db.module.installed", {
      module_name: "Twitch",
      module_key: "twitch:1.0.0:abc",
      version: "1.0.0",
      author: "woofx3",
    });

    expect(webhook.sentEvents).toHaveLength(1);
    expect(webhook.sentEvents[0]?.type).toBe("module.installed");
    expect(webhook.sentEvents[0]?.moduleName).toBe("Twitch");
  });

  test("db.module.delete_failed dispatches a ModuleDeleteFailedEvent with in-use resources", async () => {
    const nats = new FakeNatsClient();
    const webhook = new FakeWebhookClient();
    await initModuleHandlers(nats as any, webhook as any, noopLogger);

    await nats.dispatch("db.module.delete_failed", {
      module_name: "Twitch",
      module_key: "twitch:1.0.0:abc",
      error: "resource in use",
      in_use_resources: [{ resource_id: "res-1", resource_type: "trigger", resource_name: "twitch.channel.cheer" }],
    });

    expect(webhook.sentEvents).toHaveLength(1);
    const event = webhook.sentEvents[0]!;
    expect(event.type).toBe("module.delete_failed");
    expect((event.inUseResources as unknown[]).length).toBe(1);
  });

  test("db.module_resource_instance.created dispatches to the webhook client", async () => {
    const nats = new FakeNatsClient();
    const webhook = new FakeWebhookClient();
    await initModuleHandlers(nats as any, webhook as any, noopLogger);

    await nats.dispatch("db.module_resource_instance.created", {
      id: "res-1",
      module_id: "mod-1",
      kind: "counter",
      instance_id: "inst-1",
    });

    expect(webhook.sentEvents).toHaveLength(1);
    expect(webhook.sentEvents[0]?.type).toBe("module.resource.instance.created");
  });
});

describe("module event addressing", () => {
  // Definition events used to identify the module only by its bare manifest
  // id, while module.installed / module.deleted used the composite key. A
  // consumer keying modules off the lifecycle events could not match the
  // definitions, so installs showed no triggers and uninstalls left them
  // behind. Every module event must now carry both.
  const prefix = "twitch_platform";
  const key = "twitch_platform:1.0.0:075ab4d";

  test("registration events carry both modulePrefix and moduleKey", () => {
    const base = { module_prefix: prefix, module_key: key, module_name: "Twitch Platform", version: "1.0.0" };
    const cases = [
      parseModuleTriggerRegistered({ data: { ...base, triggers: [] } }),
      parseModuleActionRegistered({ data: { ...base, actions: [] } }),
      parseModuleFunctionRegistered({ data: { ...base, functions: [] } }),
      parseModuleWidgetRegistered({ data: { ...base, widgets: [] } }),
    ];
    for (const { event } of cases) {
      expect(event.modulePrefix).toBe(prefix);
      expect(event.moduleKey).toBe(key);
    }
  });

  test("deregistration events carry both modulePrefix and moduleKey", () => {
    const base = { module_prefix: prefix, module_key: key };
    const cases = [
      parseModuleTriggerDeregistered({ data: { ...base, triggers: [] } }),
      parseModuleActionDeregistered({ data: { ...base, actions: [] } }),
      parseModuleWidgetDeregistered({ data: { ...base, widgets: [] } }),
    ];
    for (const { event } of cases) {
      expect(event.modulePrefix).toBe(prefix);
      expect(event.moduleKey).toBe(key);
    }
  });

  test("lifecycle events expose the same modulePrefix as the definition events", () => {
    const { event: installed } = parseModuleInstalled({
      data: {
        module_prefix: prefix,
        module_key: key,
        module_name: "Twitch Platform",
        version: "1.0.0",
        status: "completed",
      },
    });
    expect(installed.modulePrefix).toBe(prefix);
    expect(installed.moduleKey).toBe(key);

    const { event: deleted } = parseModuleDeleted({
      data: { module_prefix: prefix, module_key: key, module_name: "Twitch Platform" },
    });
    expect(deleted.modulePrefix).toBe(prefix);
    expect(deleted.moduleKey).toBe(key);
  });
});
