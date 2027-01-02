import { describe, expect, it, mock } from "bun:test";
import { Api, type ApiOptions } from "../src/api";
import { DbError } from "../src/db-client";

function fakeLogger() {
  return {
    debug: mock(() => {}),
    info: mock(() => {}),
    warn: mock(() => {}),
    error: mock(() => {}),
  } as any;
}

/**
 * NATS stand-in that records every publish. `executeCommand` must never reach
 * this for a denied command - that is the whole point of the assertion.
 */
function recordingNats() {
  const published: string[] = [];
  const payloads: Array<{ subject: string; data: any }> = [];
  const events: Array<{ subject: string; event: any }> = [];
  /** Subjects whose publish fails, as a dropped bus connection would. */
  const failing = new Set<string>();
  return {
    published,
    payloads,
    events,
    failing,
    client: {
      publish: mock(async (subject: string, payload?: Uint8Array) => {
        if (failing.has(subject)) {
          throw new Error("connection closed");
        }
        published.push(subject);
        const event = payload ? JSON.parse(new TextDecoder().decode(payload)) : undefined;
        events.push({ subject, event });
        payloads.push({ subject, data: event?.data });
      }),
    },
  };
}

function makeApi(db: any) {
  const nats = recordingNats();
  const api = new Api({
    db,
    // The fake only implements `publish`, which is all executeCommand
    // reaches for; standing up a real NATSClient would test the client.
    nats: nats.client as unknown as ApiOptions["nats"],
    functions: null,
    barkloaderUrl: "http://barkloader.local",
    barkloaderKey: "test-barkloader-key-0123456789abcdef",
    sceneManagerUrl: "http://scene.test",
    apiUrl: "http://api.test",
    logger: fakeLogger(),
  });
  return { api, nats };
}

function commandRow(overrides: Record<string, unknown> = {}) {
  return {
    id: "cmd-1",
    command: "song",
    type: "text",
    typeValue: "now playing",
    cooldown: 0,
    priority: 0,
    enabled: true,
    visibility: "restricted",
    groupIds: [] as string[],
    usernames: [] as string[],
    argumentPattern: "",
    ...overrides,
  };
}

describe("executeCommand permission enforcement", () => {
  // The no-regression case: a command with no group restriction must execute
  // for any user exactly as it did before group binding existed.
  it("executes a command that has no group restriction", async () => {
    const getCommand = mock(async (_req: any) => commandRow({ groupIds: [] }));
    const { api, nats } = makeApi({
      getCommand,
    });

    const result = await api.executeCommand("song", "randomchatter");

    expect(result.success).toBe(true);
    expect(nats.published).toContain("command.song.invoked");
    // The invoking username must be forwarded so db-proxy can make the call.
    expect(getCommand.mock.calls[0][0]).toMatchObject({
      command: "song",
      username: "randomchatter",
    });
  });

  it("executes a command whose required group the user belongs to", async () => {
    const { api, nats } = makeApi({
      // db-proxy already enforced the grant and returned the command, which is
      // exactly what an authorized call looks like from this side.
      getCommand: mock(async () => commandRow({ command: "vanish", groupIds: ["group-mods"] })),
    });

    const result = await api.executeCommand("vanish", "trustedmod");

    expect(result.success).toBe(true);
    expect(nats.published).toContain("command.vanish.invoked");
  });

  it("dispatches the command's actions with its argument pattern resolved from the text", async () => {
    const actions = [{ action: "chat.reply", parameters: { message: "queued" } }];
    const { api, nats } = makeApi({
      getCommand: mock(async () =>
        commandRow({ command: "sr", argumentPattern: "{songTitle}", actionsJson: JSON.stringify(actions) })
      ),
    });

    await api.executeCommand("sr", "wolfy", "  life is a highway ");

    const announced = nats.payloads.find((p) => p.subject === "command.sr.invoked");
    expect(announced?.data).toMatchObject({
      command: "sr",
      args: ["life", "is", "a", "highway"],
      text: "life is a highway",
      rawMessage: "!sr life is a highway",
      variables: { songTitle: "life is a highway" },
      chatter: "wolfy",
    });

    const dispatched = nats.payloads.find((p) => p.subject === "workflow.action.execute");
    expect(dispatched?.data.label).toBe("command:sr");
    expect(dispatched?.data.actions).toEqual(actions);
    expect(dispatched?.data.event.type).toBe("command.sr.invoked");
    expect(dispatched?.data.event.data.variables).toEqual({ songTitle: "life is a highway" });
  });

  it("runs a linked command's workflow by id, once, and none of its actions", async () => {
    const { api, nats } = makeApi({
      getCommand: mock(async () => commandRow({ command: "hug", actionsJson: "[]", workflowId: "wf-hug" })),
    });

    await api.executeCommand("hug", "wolfy", "bob");

    expect(nats.published).toEqual(["workflow.command.execute", "command.hug.invoked"]);
    const run = nats.payloads.find((p) => p.subject === "workflow.command.execute");
    expect(run?.data.workflowId).toBe("wf-hug");
    expect(run?.data.event.type).toBe("command.hug.invoked");
    expect(run?.data.event.data).toMatchObject({ command: "hug", chatter: "wolfy", text: "bob" });
  });

  // The run reads the announced event itself: same id, time and session, and
  // the slug as data.command even when the command's name has capitals.
  it("runs a mixed-case command's workflow on the exact event it announces", async () => {
    const { api, nats } = makeApi({
      getCommand: mock(async () => commandRow({ command: "Hug", actionsJson: "[]", workflowId: "wf-hug" })),
    });

    await api.executeCommand("Hug", "wolfy", "bob");

    const announced = nats.events.find((p) => p.subject === "command.hug.invoked")?.event;
    const run = nats.events.find((p) => p.subject === "workflow.command.execute")?.event;
    expect(announced).toBeDefined();
    expect(run?.data.event).toEqual(announced);
    expect(run?.data.event.data.command).toBe("hug");
  });

  it("announces nothing when the command's run cannot be published, so a retry announces once", async () => {
    const { api, nats } = makeApi({
      getCommand: mock(async () => commandRow({ command: "hug", actionsJson: "[]", workflowId: "wf-hug" })),
    });
    nats.failing.add("workflow.command.execute");

    await expect(api.executeCommand("hug", "wolfy")).rejects.toThrow(/connection closed/);
    expect(nats.published).toEqual([]);

    nats.failing.clear();
    await api.executeCommand("hug", "wolfy");
    expect(nats.published).toEqual(["workflow.command.execute", "command.hug.invoked"]);
  });

  it("says the steps already ran when only the announcement fails", async () => {
    const { api, nats } = makeApi({
      getCommand: mock(async () => commandRow({ command: "hug", actionsJson: "[]", workflowId: "wf-hug" })),
    });
    nats.failing.add("command.hug.invoked");

    await expect(api.executeCommand("hug", "wolfy")).rejects.toThrow(/ran its steps/);
    expect(nats.published).toEqual(["workflow.command.execute"]);
  });

  it("only announces a command that has no actions", async () => {
    const { api, nats } = makeApi({
      getCommand: mock(async () => commandRow({ command: "raid", actionsJson: "[]" })),
    });

    await api.executeCommand("raid", "wolfy");

    expect(nats.published).toEqual(["command.raid.invoked"]);
  });

  it("publishes nothing when db-proxy denies the user", async () => {
    const { api, nats } = makeApi({
      getCommand: mock(async () => {
        // The denial is data now, not a message template a test has to
        // match character for character.
        throw new DbError("getCommand", "unauthenticated", "unauthorized");
      }),
    });

    await expect(api.executeCommand("vanish", "randomchatter")).rejects.toThrow(/do not have permission/i);
    expect(nats.published).toEqual([]);
  });

  it("surfaces a transport failure as itself rather than as a denial", async () => {
    const { api, nats } = makeApi({
      getCommand: mock(async () => {
        throw new Error("db.getCommand: connection refused");
      }),
    });

    await expect(api.executeCommand("song", "randomchatter")).rejects.toThrow(/connection refused/);
    expect(nats.published).toEqual([]);
  });

  it("does not publish for a disabled command", async () => {
    const { api, nats } = makeApi({
      getCommand: mock(async () => commandRow({ enabled: false })),
    });

    await expect(api.executeCommand("song", "randomchatter")).rejects.toThrow(/disabled/i);
    expect(nats.published).toEqual([]);
  });
});

describe("group routes", () => {
  it("marks built-in groups on the snapshot so a UI can disable edit affordances", async () => {
    const { api } = makeApi({
      listGroups: mock(async () => [
        {
          id: "g-everyone",
          name: "everyone",
          description: "",
          createdAt: undefined,
          isBuiltIn: true,
        },
        {
          id: "g-regulars",
          name: "regulars",
          description: "",
          createdAt: undefined,
          isBuiltIn: false,
        },
      ]),
    });

    const groups = await api.listGroups();

    expect(groups).toHaveLength(2);
    expect(groups[0]).toMatchObject({ name: "everyone", isBuiltIn: true });
    expect(groups[1]).toMatchObject({ name: "regulars", isBuiltIn: false });
  });

  it("propagates the engine's refusal to delete a built-in group", async () => {
    const { api } = makeApi({
      deleteGroup: mock(async () => {
        throw new DbError("deleteGroup", "permission_denied", 'built-in group "moderator" cannot be deleted');
      }),
    });

    await expect(api.deleteGroup("g-moderator")).rejects.toThrow(/cannot be deleted/);
  });

  it("lists the groups a user belongs to", async () => {
    const listUserGroupsForUser = mock(async (_req: any) => [
      {
        id: "g-mods",
        name: "moderator",
        description: "",
        createdAt: undefined,
        isBuiltIn: true,
      },
    ]);
    const { api } = makeApi({
      listUserGroupsForUser,
    });

    const groups = await api.listGroupsForUser("TrustedMod");

    expect(groups).toHaveLength(1);
    expect(groups[0]).toMatchObject({ name: "moderator", isBuiltIn: true });
    expect(listUserGroupsForUser.mock.calls[0][0]).toMatchObject({ username: "TrustedMod" });
  });
});

describe("executeCommand envelope", () => {
  it("runs and announces the command as a real event from the dashboard", async () => {
    const { api, nats } = makeApi({
      getCommand: mock(async () => commandRow({ actionsJson: JSON.stringify([{ id: "s1", action: "log" }]) })),
    });

    await api.executeCommand("song", "streamer");

    const announced = nats.events.find((e) => e.subject.startsWith("command."));
    expect(announced?.event).toMatchObject({ origin: "dashboard", triggeredBy: "dashboard" });
    expect(announced?.event).not.toHaveProperty("simulated");
    const ran = nats.payloads.find((p) => p.subject === "workflow.action.execute");
    expect(ran?.data.event).not.toHaveProperty("simulated");
  });
});
