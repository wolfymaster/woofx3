import { describe, expect, test } from "bun:test";
import type { ModuleCommandDecision } from "@woofx3/api";
import type { SharedLogger } from "@woofx3/common/logging";
import { handArchiveToBarkloader, parseCommandDecisions } from "../src/module-install";

const silent = { info: () => {}, error: () => {}, warn: () => {}, debug: () => {} } as unknown as SharedLogger;

async function uploadedDecisions(commandDecisions?: ModuleCommandDecision[]): Promise<unknown> {
  let form = new FormData();
  await handArchiveToBarkloader(
    async (_path, init) => {
      form = init?.body as FormData;
      return Response.json({});
    },
    silent,
    { bytes: new Uint8Array(), fileName: "m.zip", clientId: "c", moduleKey: "m:1:a", commandDecisions }
  );
  return form.get("command_decisions");
}

describe("command decisions", () => {
  test("reach barkloader under the names it reads", async () => {
    const sent = await uploadedDecisions([
      { manifestId: "sr", commandId: "c-1", action: "append" },
      { manifestId: "skip", commandId: "c-2", action: "rename", renameTo: "next" },
    ]);
    expect(JSON.parse(sent as string)).toEqual([
      { manifest_id: "sr", command_id: "c-1", action: "append" },
      { manifest_id: "skip", command_id: "c-2", action: "rename", rename_to: "next" },
    ]);
  });

  test("an empty list is sent, and no list is not: only the first says the caller can ask", async () => {
    expect(await uploadedDecisions([])).toBe("[]");
    expect(await uploadedDecisions()).toBeNull();
  });

  test.each([
    ["not a list", {}],
    ["an empty entry", [null]],
    ["no command", [{ manifestId: "sr", action: "append" }]],
    ["an unknown action", [{ manifestId: "sr", commandId: "c-1", action: "merge" }]],
    ["a rename to nothing", [{ manifestId: "sr", commandId: "c-1", action: "rename" }]],
  ])("refuses %s", (_name, value) => {
    expect(() => parseCommandDecisions("install", value)).toThrow("install:");
  });
});
