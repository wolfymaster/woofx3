import { describe, expect, test } from "bun:test";
import { TWITCH_DEFAULTS, type TwitchConfig, TwitchEnvSchema, twitchConfig } from "./twitch";

function shaped(env: Record<string, unknown>): TwitchConfig {
  return twitchConfig(TwitchEnvSchema.parse(env));
}

const PROXY_ENV = {
  woofx3TwitchProxyUrl: "wss://proxy.example/v1/engine/connect",
  woofx3TwitchProxyToken: "eng1.s3cret",
};

describe("twitchConfig", () => {
  test("needs nothing: no channel, no app of its own, enrichment on with its named defaults", () => {
    expect(shaped({})).toEqual({
      channel: undefined,
      app: undefined,
      membership: {
        ttlMs: TWITCH_DEFAULTS.membershipTtlMs,
        deadlineMs: TWITCH_DEFAULTS.membershipDeadlineMs,
        loadTimeoutMs: TWITCH_DEFAULTS.membershipLoadTimeoutMs,
        failureTtlMs: TWITCH_DEFAULTS.membershipFailureTtlMs,
        maxEntries: TWITCH_DEFAULTS.membershipMaxEntries,
      },
      transport: TWITCH_DEFAULTS.transport,
      proxy: undefined,
      sendQueueCap: TWITCH_DEFAULTS.sendQueueCap,
      selfSent: { capacity: TWITCH_DEFAULTS.selfSentCapacity, ttlMs: TWITCH_DEFAULTS.selfSentTtlMs },
    });
  });

  const transports: Array<[name: string, env: Record<string, unknown>, expected: string | "rejected"]> = [
    ["direct", { woofx3TwitchTransport: "direct" }, "direct"],
    ["unset", {}, "direct"],
    ["proxy with its url and token", { woofx3TwitchTransport: "proxy", ...PROXY_ENV }, "proxy"],
    ["an unknown id", { woofx3TwitchTransport: "bogus" }, "rejected"],
    ["a blank value", { woofx3TwitchTransport: "" }, "rejected"],
  ];

  test.each(transports)("transport: %s", (_name, env, expected) => {
    if (expected === "rejected") {
      expect(() => shaped(env)).toThrow(/direct/);
      return;
    }
    expect(shaped(env).transport).toBe(expected as TwitchConfig["transport"]);
  });

  const proxyEnvs: Array<[name: string, env: Record<string, unknown>, error: RegExp]> = [
    ["proxy transport without url or token", { woofx3TwitchTransport: "proxy" }, /needs WOOFX3_TWITCH_PROXY_URL/],
    ["a url without a token", { woofx3TwitchProxyUrl: PROXY_ENV.woofx3TwitchProxyUrl }, /set together/],
    ["a token without a url", { woofx3TwitchProxyToken: PROXY_ENV.woofx3TwitchProxyToken }, /set together/],
    ["a blank token beside a url", { ...PROXY_ENV, woofx3TwitchProxyToken: "  " }, /set together/],
    [
      "a blank url under the proxy transport",
      { woofx3TwitchTransport: "proxy", woofx3TwitchProxyToken: "e.s", woofx3TwitchProxyUrl: "" },
      /set together/,
    ],
    ["an http url", { ...PROXY_ENV, woofx3TwitchProxyUrl: "https://proxy.example" }, /ws:\/\/ or wss:\/\//],
    ["a token without an engine id", { ...PROXY_ENV, woofx3TwitchProxyToken: "secret" }, /<engineId>\.<secret>/],
  ];

  test.each(proxyEnvs)("refuses %s", (_name, env, error) => {
    expect(() => shaped(env)).toThrow(error);
  });

  test("takes the proxy url and token with named tunables", () => {
    expect(shaped(PROXY_ENV).proxy).toEqual({
      url: PROXY_ENV.woofx3TwitchProxyUrl,
      token: PROXY_ENV.woofx3TwitchProxyToken,
      connectTimeoutMs: TWITCH_DEFAULTS.proxyConnectTimeoutMs,
      reconnectBackoff: TWITCH_DEFAULTS.proxyReconnectBackoff,
      publishedIdsCapacity: TWITCH_DEFAULTS.proxyPublishedIdsCapacity,
      heartbeatIntervalMs: TWITCH_DEFAULTS.proxyHeartbeatIntervalMs,
      publishTimeoutMs: TWITCH_DEFAULTS.proxyPublishTimeoutMs,
    });
    expect(shaped(PROXY_ENV).transport).toBe("direct");
  });

  test("takes a send queue cap, zero included", () => {
    expect(shaped({ woofx3TwitchSendQueueCap: 5 }).sendQueueCap).toBe(5);
    expect(shaped({ woofx3TwitchSendQueueCap: 0 }).sendQueueCap).toBe(0);
  });

  test("takes the own-line echo bounds", () => {
    expect(shaped({ woofx3TwitchSelfSentCapacity: 8, woofx3TwitchSelfSentTtlMs: 5_000 }).selfSent).toEqual({
      capacity: 8,
      ttlMs: 5_000,
    });
  });

  const apps: Array<[name: string, env: Record<string, unknown>, app: TwitchConfig["app"]]> = [
    [
      "both id and secret",
      { woofx3TwitchClientId: "cid", woofx3TwitchClientSecret: "sec" },
      { clientId: "cid", clientSecret: "sec", redirectUri: TWITCH_DEFAULTS.redirectUrl },
    ],
    [
      "a redirect url override",
      { woofx3TwitchClientId: "cid", woofx3TwitchClientSecret: "sec", woofx3TwitchRedirectUrl: "http://x/cb" },
      { clientId: "cid", clientSecret: "sec", redirectUri: "http://x/cb" },
    ],
    [
      "a blank redirect url",
      { woofx3TwitchClientId: "cid", woofx3TwitchClientSecret: "sec", woofx3TwitchRedirectUrl: "  " },
      { clientId: "cid", clientSecret: "sec", redirectUri: TWITCH_DEFAULTS.redirectUrl },
    ],
    ["an id without a secret (the api's own client id)", { woofx3TwitchClientId: "cid" }, undefined],
    ["a blank secret", { woofx3TwitchClientId: "cid", woofx3TwitchClientSecret: "  " }, undefined],
  ];
  for (const [name, env, app] of apps) {
    test(`app credentials from ${name}`, () => {
      expect(shaped(env).app).toEqual(app);
    });
  }

  test("a blank channel means whoever links Twitch", () => {
    expect(shaped({ woofx3TwitchChannelName: " " }).channel).toBeUndefined();
    expect(shaped({ woofx3TwitchChannelName: "mychannel" }).channel).toBe("mychannel");
  });

  test("enrichment switched off leaves no membership settings", () => {
    expect(shaped({ woofx3TwitchMembershipEnrichmentEnabled: false }).membership).toBeUndefined();
  });

  const invalid: Array<[name: string, env: Record<string, unknown>]> = [
    ["a zero membership TTL", { woofx3TwitchMembershipTtlMs: 0 }],
    ["a non-numeric membership deadline", { woofx3TwitchMembershipDeadlineMs: "soon" }],
    ["a non-boolean enrichment switch", { woofx3TwitchMembershipEnrichmentEnabled: "maybe" }],
    ["a negative send queue cap", { woofx3TwitchSendQueueCap: -1 }],
    ["a fractional send queue cap", { woofx3TwitchSendQueueCap: 1.5 }],
    ["a zero own-line capacity", { woofx3TwitchSelfSentCapacity: 0 }],
    ["a redirect url that is not a URL", { woofx3TwitchRedirectUrl: "not a url" }],
    ["a zero own-line TTL", { woofx3TwitchSelfSentTtlMs: 0 }],
  ];
  for (const [name, env] of invalid) {
    test(`refuses ${name}`, () => {
      expect(TwitchEnvSchema.safeParse(env).success).toBe(false);
    });
  }
});
