import { z } from "zod";
import { AVAILABLE_TRANSPORT_IDS, TRANSPORT_IDS, type TransportId } from "../adapters/twitch/lib/transport/types";
import { nonBlank, unsetWhenBlank } from "./env";

/** Defaults for the Twitch adapter's tunables. */
export const TWITCH_DEFAULTS = {
  /** Where EventSub notifications come from. */
  transport: TRANSPORT_IDS.Direct,
  /** Where Twitch sends the browser back after an authorization with the engine's own app. */
  redirectUrl: "http://localhost",
  /** Out-of-band chatter membership enrichment (follower, subscription tier). */
  membershipEnrichmentEnabled: true,
  /** Unfollows raise no event, so only a TTL expires a resolved answer. */
  membershipTtlMs: 600_000,
  /** How long a chat message may wait on a cache miss before publishing without the unresolved fields. */
  membershipDeadlineMs: 250,
  /** How long one membership lookup may run before it counts as failed and frees its in-flight slot. */
  membershipLoadTimeoutMs: 10_000,
  /** How long a failed membership lookup is remembered, so a missing scope does not mean one request per chat message. */
  membershipFailureTtlMs: 60_000,
  /** Cap on cached chatters, so a raid cannot grow the cache without bound. */
  membershipMaxEntries: 5000,
  /**
   * How many chat writes from the platform gateway may wait behind the one
   * being sent. One more is refused as rate limited rather than queued, which
   * bounds memory and pending handlers. A line whose caller stopped waiting is
   * dropped from the queue by its deadline, not by this cap.
   */
  sendQueueCap: 100,
  /**
   * How many of the engine's own chat lines are remembered while their echo
   * is awaited. Far above what the send queue lets through in `selfSentTtlMs`.
   */
  selfSentCapacity: 256,
  /** How long an own line waits for its echo; EventSub delivers one within a few seconds. */
  selfSentTtlMs: 30_000,
  /**
   * How often the ad schedule is read while the stream is live. The
   * announcement is armed as a timer from each read, so this bounds how late
   * a moved ad is noticed, not how late its announcement lands.
   */
  adSchedulePollIntervalMs: 60_000,
  /**
   * How long one ad schedule read may take before it counts as failed. Must
   * stay below `adSchedulePollIntervalMs`; the scheduler refuses to start otherwise.
   */
  adScheduleReadTimeoutMs: 15_000,
  /** How long the ad schedule is left alone after a missing scope, which only a relink fixes. */
  adScheduleMissingScopeBackoffMs: 15 * 60_000,
  /** How long the ad schedule is left alone after Twitch refuses the token. */
  adScheduleUnauthorizedBackoffMs: 5 * 60_000,
  /** The ad schedule's backoff after consecutive rate limits: jittered, doubling from base to max. */
  adScheduleRateLimitBackoff: { baseMs: 2 * 60_000, maxMs: 30 * 60_000 },
  /**
   * How long a connect waits for Twitch to confirm the EventSub
   * subscriptions before reporting what it has. Confirmations only start
   * after `session_welcome`, so this must comfortably exceed connect time.
   */
  subscriptionSettleTimeoutMs: 20_000,
  /**
   * How long a shoutout waits for the api service to queue it, which waits up
   * to 5s for the dashboard. Under the 10s a module's `ctx.twitch` call waits
   * for the twitch adapter, so a slow dashboard surfaces as this error rather
   * than as the sandbox's own timeout.
   */
  shoutoutEnqueueTimeoutMs: 8_000,
  /** How long one attempt to open the proxy socket may take. */
  proxyConnectTimeoutMs: 10_000,
  /** Wait between attempts to reach the proxy: jittered, doubling from base to max, reset by a connection. */
  proxyReconnectBackoff: { baseMs: 1_000, maxMs: 60_000 },
  /**
   * How many published event ids the proxy transport remembers to drop a
   * redelivery whose ack was lost. Several times the proxy's delivery window
   * (50 events), so one reconnect cannot push an unacked event out.
   */
  proxyPublishedIdsCapacity: 1_000,
  /**
   * How often the proxy socket is pinged. A link that dies silently (a NAT or load balancer dropping an idle
   * connection) raises no close event, so only a missing reply reveals it. Well under the proxy's own staleness
   * limit (90 s), which closes a socket whose pings stop.
   */
  proxyHeartbeatIntervalMs: 25_000,
  /** How long the bus may take to accept one proxy event before it is left unacked for redelivery. */
  proxyPublishTimeoutMs: 15_000,
} as const;

/** The proxy token is `<engineId>.<secret>`; the proxy refuses anything else. */
const PROXY_TOKEN_SHAPE = /^[^.\s]+\.\S+$/;

// loadRuntimeEnv coerces env strings to boolean/number before the schema sees
// them, so the membership keys are declared as the types they mean.
export const TwitchEnvSchema = z.object({
  // Optional: without it the channel is whoever links Twitch, so an engine
  // can start before its streamer has linked an account.
  woofx3TwitchChannelName: z.string().optional(),
  // An engine's own Twitch app, for refreshing tokens itself. Absent when its
  // Twitch token comes from a dashboard, which owns the app and refreshes.
  woofx3TwitchClientId: z.string().optional(),
  woofx3TwitchClientSecret: z.string().optional(),
  woofx3TwitchRedirectUrl: z.preprocess(unsetWhenBlank, z.url().default(TWITCH_DEFAULTS.redirectUrl)),
  woofx3TwitchMembershipEnrichmentEnabled: z.boolean().default(TWITCH_DEFAULTS.membershipEnrichmentEnabled),
  woofx3TwitchMembershipTtlMs: z.number().int().positive().default(TWITCH_DEFAULTS.membershipTtlMs),
  woofx3TwitchMembershipDeadlineMs: z.number().int().positive().default(TWITCH_DEFAULTS.membershipDeadlineMs),
  woofx3TwitchSendQueueCap: z.number().int().nonnegative().default(TWITCH_DEFAULTS.sendQueueCap),
  woofx3TwitchSelfSentCapacity: z.number().int().positive().default(TWITCH_DEFAULTS.selfSentCapacity),
  woofx3TwitchSelfSentTtlMs: z.number().int().positive().default(TWITCH_DEFAULTS.selfSentTtlMs),
  // No blank-as-unset: a blank transport is a mistake to surface, not a request for the default.
  woofx3TwitchTransport: z.enum(AVAILABLE_TRANSPORT_IDS).default(TWITCH_DEFAULTS.transport),
  // The PlatformProxy's engine socket, e.g. wss://proxy.example/v1/engine/connect, and this engine's bearer token.
  woofx3TwitchProxyUrl: z.preprocess(
    unsetWhenBlank,
    z
      .url()
      .refine((value) => /^wss?:$/.test(new URL(value).protocol), "must be a ws:// or wss:// URL")
      .optional()
  ),
  woofx3TwitchProxyToken: z.preprocess(
    unsetWhenBlank,
    z.string().regex(PROXY_TOKEN_SHAPE, "must look like <engineId>.<secret>").optional()
  ),
});

export type TwitchEnv = z.infer<typeof TwitchEnvSchema>;

/** The engine's own Twitch app, which refreshes the linked token itself. */
export interface TwitchAppCredentials {
  clientId: string;
  clientSecret: string;
  redirectUri: string;
}

/** Where the engine dials the PlatformProxy and with what. The token is a secret: never log it. */
export interface TwitchProxyConfig {
  url: string;
  token: string;
  connectTimeoutMs: number;
  reconnectBackoff: { baseMs: number; maxMs: number };
  publishedIdsCapacity: number;
  heartbeatIntervalMs: number;
  publishTimeoutMs: number;
}

export interface TwitchConfig {
  /** The channel to watch; undefined means the account that linked Twitch. */
  channel: string | undefined;
  /**
   * Set only when both the client id and secret are. The api reads the client
   * id alone for its own use, so an id without a secret is a dashboard-token
   * engine, not a mistake.
   */
  app: TwitchAppCredentials | undefined;
  /** Undefined when enrichment is switched off. */
  membership:
    | { ttlMs: number; deadlineMs: number; loadTimeoutMs: number; failureTtlMs: number; maxEntries: number }
    | undefined;
  /** Where EventSub notifications come from. */
  transport: TransportId;
  /** Set only when both the proxy URL and token are; required when `transport` is proxy. */
  proxy: TwitchProxyConfig | undefined;
  /** See TWITCH_DEFAULTS.sendQueueCap. */
  sendQueueCap: number;
  /** See TWITCH_DEFAULTS.selfSentCapacity and selfSentTtlMs. */
  selfSent: { capacity: number; ttlMs: number };
}

export function twitchConfig(env: TwitchEnv): TwitchConfig {
  const clientId = nonBlank(env.woofx3TwitchClientId);
  const clientSecret = nonBlank(env.woofx3TwitchClientSecret);
  const proxy = proxyConfig(env);
  if (env.woofx3TwitchTransport === TRANSPORT_IDS.Proxy && proxy === undefined) {
    throw new Error("twitch: the proxy transport needs WOOFX3_TWITCH_PROXY_URL and WOOFX3_TWITCH_PROXY_TOKEN");
  }
  return {
    channel: nonBlank(env.woofx3TwitchChannelName),
    app:
      clientId !== undefined && clientSecret !== undefined
        ? { clientId, clientSecret, redirectUri: env.woofx3TwitchRedirectUrl }
        : undefined,
    membership: env.woofx3TwitchMembershipEnrichmentEnabled
      ? {
          ttlMs: env.woofx3TwitchMembershipTtlMs,
          deadlineMs: env.woofx3TwitchMembershipDeadlineMs,
          loadTimeoutMs: TWITCH_DEFAULTS.membershipLoadTimeoutMs,
          failureTtlMs: TWITCH_DEFAULTS.membershipFailureTtlMs,
          maxEntries: TWITCH_DEFAULTS.membershipMaxEntries,
        }
      : undefined,
    transport: env.woofx3TwitchTransport,
    proxy,
    sendQueueCap: env.woofx3TwitchSendQueueCap,
    selfSent: { capacity: env.woofx3TwitchSelfSentCapacity, ttlMs: env.woofx3TwitchSelfSentTtlMs },
  };
}

function proxyConfig(env: TwitchEnv): TwitchProxyConfig | undefined {
  const url = env.woofx3TwitchProxyUrl;
  const token = env.woofx3TwitchProxyToken;
  if (url === undefined && token === undefined) {
    return undefined;
  }
  if (url === undefined || token === undefined) {
    throw new Error("twitch: WOOFX3_TWITCH_PROXY_URL and WOOFX3_TWITCH_PROXY_TOKEN must be set together");
  }
  return {
    url,
    token,
    connectTimeoutMs: TWITCH_DEFAULTS.proxyConnectTimeoutMs,
    reconnectBackoff: TWITCH_DEFAULTS.proxyReconnectBackoff,
    publishedIdsCapacity: TWITCH_DEFAULTS.proxyPublishedIdsCapacity,
    heartbeatIntervalMs: TWITCH_DEFAULTS.proxyHeartbeatIntervalMs,
    publishTimeoutMs: TWITCH_DEFAULTS.proxyPublishTimeoutMs,
  };
}
