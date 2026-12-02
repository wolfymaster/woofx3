import { describe, expect, test } from "bun:test";
import { subjectSpellings } from "@woofx3/contracts/eventrules";

describe("subjectSpellings", () => {
  const cases: Array<[string, string[]]> = [
    ["engine.obs.command", ["engine.obs.command", "engine.obs.execute"]],
    ["engine.obs.execute", ["engine.obs.command", "engine.obs.execute"]],
    ["engine.obs.options", ["engine.obs.options", "engine.obs_options.get"]],
    ["engine.obs.status", ["engine.obs.status", "engine.obs_status.get"]],
    ["engine.obs.browser_source.refresh", ["engine.obs.browser_source.refresh", "engine.browser_source.refresh"]],
    ["engine.companion.module.request", ["engine.companion.module.request", "engine.companion_module.request"]],
    ["engine.companion.relay_config.set", ["engine.companion.relay_config.set", "engine.relay_config.set"]],
    ["platform.gateway.capabilities", ["platform.gateway.capabilities", "platform.capabilities.get"]],
    ["platform.gateway.field_options", ["platform.gateway.field_options", "platform.field_options.get"]],
    ["stream.status.requested", ["stream.status.requested", "connectors.stream_status.refresh"]],
    ["platform.gateway.send", ["platform.gateway.send"]],
  ];
  test.each(cases)("%s", (subject, expected) => {
    expect(subjectSpellings(subject).sort()).toEqual([...expected].sort());
  });
});
