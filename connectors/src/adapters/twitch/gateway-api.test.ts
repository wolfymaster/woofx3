import { describe, expect, test } from "bun:test";
import { PLATFORM_API_COMMANDS } from "@woofx3/api/platform-gateway";
import { TWITCHAPI_COMMANDS } from "@woofx3/common/cloudevents/Twitch/commands";
import { countingIds, FakeTime } from "../../host/testing";
import { gatewayApiRefusal, readGatewayApiRequest, toGatewayApiReply } from "./gateway-api";

const encoder = new TextEncoder();
const decoder = new TextDecoder();
const deps = { clock: new FakeTime(Date.parse("2026-12-02T10:00:00.000Z")), ids: countingIds() };

function bytesOf(value: unknown): Uint8Array {
  return encoder.encode(JSON.stringify(value));
}

describe("the contract's twitch api commands", () => {
  test("are the commands the adapter serves", () => {
    expect([...PLATFORM_API_COMMANDS.twitch]).toEqual([...TWITCHAPI_COMMANDS]);
  });
});

describe("readGatewayApiRequest", () => {
  const cases: Array<[name: string, body: Uint8Array, want: Record<string, unknown>]> = [
    [
      "a bare request",
      bytesOf({ platform: "twitch", command: "getUser", args: { userName: "pup" } }),
      { kind: "twitch", command: "getUser", legacy: { command: "getUser", args: { userName: "pup" } } },
    ],
    [
      "a CloudEvent-wrapped request",
      bytesOf({ type: "x", data: { platform: "twitch", command: "listChannelPointRewards", args: {} } }),
      { kind: "twitch", command: "listChannelPointRewards", legacy: { command: "listChannelPointRewards", args: {} } },
    ],
    [
      "a request without args",
      bytesOf({ platform: "twitch", command: "getStreamInfo" }),
      { kind: "twitch", command: "getStreamInfo", legacy: { command: "getStreamInfo" } },
    ],
    [
      "an unknown platform",
      bytesOf({ platform: "kick", command: "getUser" }),
      { kind: "refused", code: "unsupported_platform", platform: "kick" },
    ],
    [
      "an unknown command",
      bytesOf({ platform: "twitch", command: "resolveUser" }),
      { kind: "refused", code: "unsupported_command", platform: "twitch" },
    ],
    ["no platform", bytesOf({ command: "getUser" }), { kind: "refused", code: "invalid_arguments" }],
    ["no command", bytesOf({ platform: "twitch" }), { kind: "refused", code: "invalid_arguments", platform: "twitch" }],
    ["a body that is not JSON", encoder.encode("{"), { kind: "refused", code: "invalid_arguments" }],
    ["a body that is not an object", bytesOf(42), { kind: "refused", code: "invalid_arguments" }],
  ];
  for (const [name, body, want] of cases) {
    test(name, () => {
      const read = readGatewayApiRequest(body);
      const got: unknown =
        read.kind === "twitch"
          ? { kind: read.kind, command: read.command, legacy: JSON.parse(decoder.decode(read.legacyBody)) }
          : {
              kind: read.kind,
              code: read.reply.ok ? undefined : read.reply.code,
              ...(read.reply.ok || read.reply.platform === undefined ? {} : { platform: read.reply.platform }),
            };
      expect(got).toEqual(want);
    });
  }
});

describe("toGatewayApiReply", () => {
  function legacy(type: string, data: unknown): Uint8Array {
    return bytesOf({ id: "1", type, source: "twitchapi", time: "t", data });
  }
  function dataOf(reply: Uint8Array): unknown {
    const event = JSON.parse(decoder.decode(reply)) as { type: string; source: string; data: unknown };
    expect(event.type).toBe("platform.gateway.api.execute.result");
    expect(event.source).toBe("platform.gateway.api.execute");
    return event.data;
  }

  test("wraps a command result", () => {
    const reply = toGatewayApiReply(legacy("twitchapi.getUser.result", { id: "7" }), "getUser", deps);
    expect(dataOf(reply)).toEqual({ ok: true, platform: "twitch", command: "getUser", result: { id: "7" } });
  });

  test("keeps a non-2xx Helix answer a result, apart from a refusal", () => {
    const helix = { ok: false, status: 404, body: { message: "gone" } };
    const reply = toGatewayApiReply(legacy("twitchapi.helix.result", helix), "helix", deps);
    expect(dataOf(reply)).toEqual({ ok: true, platform: "twitch", command: "helix", result: helix });
  });

  test("turns a twitchapi.error into a coded refusal", () => {
    const reply = toGatewayApiReply(
      legacy("twitchapi.error", { error: "relink", code: "missing_scope" }),
      undefined,
      deps
    );
    expect(dataOf(reply)).toEqual({ ok: false, platform: "twitch", error: "relink", code: "missing_scope" });
  });

  test("leaves the code off an uncoded refusal", () => {
    const reply = toGatewayApiReply(legacy("twitchapi.error", { error: "boom" }), "getUser", deps);
    expect(dataOf(reply)).toEqual({ ok: false, platform: "twitch", error: "boom" });
  });

  test("refuses to guess the command of a result", () => {
    expect(() => toGatewayApiReply(legacy("twitchapi.getUser.result", {}), undefined, deps)).toThrow(
      "needs the command"
    );
  });

  test("answers a refused request", () => {
    const refused = readGatewayApiRequest(bytesOf({ platform: "kick", command: "getUser" }));
    expect(refused.kind).toBe("refused");
    if (refused.kind === "refused") {
      expect(dataOf(gatewayApiRefusal(refused.reply, deps))).toEqual({
        ok: false,
        platform: "kick",
        error: "Unsupported platform: kick",
        code: "unsupported_platform",
      });
    }
  });
});
