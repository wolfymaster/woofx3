import { describe, expect, mock, test } from "bun:test";
import { PLATFORM_GATEWAY_SUBJECTS } from "@woofx3/api/platform-gateway";
import type { TwitchTokenGrant } from "@woofx3/api/webhooks";
import type { SharedLogger } from "@woofx3/common/logging";
import type NATSClient from "@woofx3/nats/src/client";
import type { Msg } from "@woofx3/nats/src/types";
import { serveTwitchToken, TWITCH_TOKEN_SUBJECT, type TwitchTokenSource } from "../src/twitch-token-source";

const GRANT: TwitchTokenGrant = {
  userId: "42",
  accessToken: "a",
  scope: [],
  expiresIn: 60,
  obtainmentTimestamp: 1,
  clientId: "app",
};

const logger = { warn: mock(() => {}) } as unknown as SharedLogger;

/** Serves the token subjects over a fake bus and returns what `ask` gets back from each. */
async function serve(servedToken: (force: boolean) => Promise<TwitchTokenGrant>) {
  const handlers = new Map<string, (msg: Msg) => void | Promise<void>>();
  const nats = {
    subscribe: async (subject: string, handler: (msg: Msg) => void | Promise<void>) => {
      handlers.set(subject, handler);
    },
  } as unknown as NATSClient;
  await serveTwitchToken(nats, { servedToken } as unknown as TwitchTokenSource, logger);
  return {
    subjects: [...handlers.keys()],
    async ask(subject: string, body: string): Promise<unknown> {
      let replied: Uint8Array | undefined;
      const msg = {
        json: () => JSON.parse(body),
        respond: (data: Uint8Array) => {
          replied = data;
        },
      } as unknown as Msg;
      await handlers.get(subject)?.(msg);
      return JSON.parse(new TextDecoder().decode(replied));
    },
  };
}

describe("serveTwitchToken", () => {
  test("answers the engine subject and the gateway's token.get", async () => {
    const forces: boolean[] = [];
    const bus = await serve(async (force) => {
      forces.push(force);
      return GRANT;
    });
    expect(bus.subjects).toEqual([TWITCH_TOKEN_SUBJECT, PLATFORM_GATEWAY_SUBJECTS.tokenGet]);
    expect(await bus.ask(TWITCH_TOKEN_SUBJECT, JSON.stringify({ force: true }))).toEqual({ token: GRANT });
    expect(
      await bus.ask(PLATFORM_GATEWAY_SUBJECTS.tokenGet, JSON.stringify({ platform: "twitch", force: true }))
    ).toEqual({ token: GRANT });
    expect(forces).toEqual([true, true]);
  });

  test("answers a platform other than twitch without asking for a token", async () => {
    const servedToken = mock(async () => GRANT);
    const bus = await serve(servedToken);
    const kick = JSON.stringify({ platform: "kick", force: false });
    expect(await bus.ask(PLATFORM_GATEWAY_SUBJECTS.tokenGet, kick)).toEqual({ error: "unsupported platform" });
    expect(await bus.ask(PLATFORM_GATEWAY_SUBJECTS.tokenGet, "{}")).toEqual({ error: "unsupported platform" });
    expect(servedToken).not.toHaveBeenCalled();
  });

  test("answers a failure to get a token with its message on both subjects", async () => {
    const bus = await serve(async () => {
      throw new Error("relink_required");
    });
    expect(await bus.ask(TWITCH_TOKEN_SUBJECT, "{}")).toEqual({ error: "relink_required" });
    expect(await bus.ask(PLATFORM_GATEWAY_SUBJECTS.tokenGet, JSON.stringify({ platform: "twitch" }))).toEqual({
      error: "relink_required",
    });
  });
});
