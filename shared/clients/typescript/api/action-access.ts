import type { PlatformId, PlatformState } from "./platform-gateway.gen";

/**
 * Whether a caller may use one action on one platform right now, resolved
 * from a facts bundle with no I/O. The engine enforces every action itself;
 * this answer only decides what a client shows.
 *
 * Not to be confused with ENGINE_CAPABILITIES (./capabilities.ts), which says
 * which features an engine build has.
 */

export type InstanceRole = "owner" | "admin" | "member";

/** A user action a client may offer on a person. The id never changes meaning once shipped. */
export const ACTION_IDS = [
  "moderation.timeout",
  "moderation.ban",
  "chat.shoutout",
  "moderation.blockedTerms.add",
  "moderation.blockedTerms.remove",
  "moderation.chatSettings",
  "chat.announce",
  "chat.pin",
  "stream.info.manage",
  "stream.ads.manage",
] as const;
export type ActionId = (typeof ACTION_IDS)[number];

/**
 * - ready: offer it
 * - not-linked: the platform account is not connected; offer a way to connect
 * - needs-reconnect: the link lacks the scope; offer a reconnect
 * - unavailable: the platform is connected but not running now; show why
 * - not-allowed: the caller's role may not; hide
 * - unsupported: the platform cannot perform it; hide
 */
export type AccessStatus = "ready" | "not-linked" | "needs-reconnect" | "unavailable" | "not-allowed" | "unsupported";

/** What one platform reports, plus what the caller's link on it was granted. */
export interface PlatformAccess {
  id: PlatformId;
  state: PlatformState;
  /** The caller has a linked account on this platform. */
  linked: boolean;
  /** Scopes the link was granted; empty when not linked. */
  scopes: readonly string[];
  /** Actions the platform can perform whatever its state: the gateway's `actions` list. */
  actions: readonly string[];
}

/** What `getPlatformAccess` returns: the engine's half of the facts. The role comes from whoever hosts the caller. */
export interface PlatformAccessInfo {
  platforms: readonly PlatformAccess[];
}

/** Everything resolution reads. */
export interface AccessFacts extends PlatformAccessInfo {
  role: InstanceRole;
}

interface ActionRule {
  /**
   * The gateway action that performs it; must appear in `PlatformAccess.actions`. Null for what the
   * platform's own API performs with the linked account, which needs the link and its scopes but not
   * the gateway running; such an action is supported by the platforms that name a scope for it.
   */
  platformAction: string | null;
  roles: readonly InstanceRole[];
  /** The scopes a platform needs to have been granted, all of them, per platform; a platform not listed needs none. */
  scopes: Partial<Record<PlatformId, readonly string[]>>;
}

// Timeouts are open to every member (they expire); a ban lasts until lifted, so it stays with owners and admins.
export const ACTION_RULES: Readonly<Record<ActionId, ActionRule>> = {
  "moderation.timeout": {
    platformAction: "moderation.timeout",
    roles: ["owner", "admin", "member"],
    scopes: { twitch: ["moderator:manage:banned_users"] },
  },
  "moderation.ban": {
    platformAction: "moderation.ban",
    roles: ["owner", "admin"],
    scopes: { twitch: ["moderator:manage:banned_users"] },
  },
  "chat.shoutout": {
    platformAction: "chat.shoutout",
    roles: ["owner", "admin", "member"],
    scopes: { twitch: ["moderator:manage:shoutouts"] },
  },
  // Adding a term is open to every member and removal is not: removing one can silently unblock a slur.
  "moderation.blockedTerms.add": {
    platformAction: null,
    roles: ["owner", "admin", "member"],
    scopes: { twitch: ["moderator:manage:blocked_terms"] },
  },
  "moderation.blockedTerms.remove": {
    platformAction: null,
    roles: ["owner", "admin"],
    scopes: { twitch: ["moderator:manage:blocked_terms"] },
  },
  // A lockdown changes chat for everyone, so it stays with the people who run the channel.
  "moderation.chatSettings": {
    platformAction: null,
    roles: ["owner", "admin"],
    scopes: { twitch: ["moderator:manage:chat_settings"] },
  },
  // The streamer's own channel controls: no role split, as the dashboard widgets have none.
  "chat.announce": {
    platformAction: null,
    roles: ["owner", "admin", "member"],
    scopes: { twitch: ["moderator:manage:announcements"] },
  },
  "chat.pin": {
    platformAction: null,
    roles: ["owner", "admin", "member"],
    scopes: { twitch: ["moderator:manage:chat_messages"] },
  },
  "stream.info.manage": {
    platformAction: null,
    roles: ["owner", "admin", "member"],
    scopes: { twitch: ["channel:manage:broadcast"] },
  },
  "stream.ads.manage": {
    platformAction: null,
    roles: ["owner", "admin", "member"],
    scopes: { twitch: ["channel:read:ads", "channel:manage:ads"] },
  },
};

/** An unknown platform resolves to `unsupported`, as does a platform that lacks the action. */
export function resolveAccess(facts: AccessFacts, platform: PlatformId, action: ActionId): AccessStatus {
  const rule = ACTION_RULES[action];
  if (!rule.roles.includes(facts.role)) {
    return "not-allowed";
  }
  const entry = facts.platforms.find((candidate) => candidate.id === platform);
  const { platformAction } = rule;
  const viaLink = platformAction === null;
  const supported = entry !== undefined && (viaLink ? platform in rule.scopes : entry.actions.includes(platformAction));
  if (entry === undefined || !supported) {
    return "unsupported";
  }
  if (!entry.linked) {
    return "not-linked";
  }
  const required = rule.scopes[platform] ?? [];
  if (!required.every((scope) => entry.scopes.includes(scope))) {
    return "needs-reconnect";
  }
  return viaLink || entry.state === "connected" ? "ready" : "unavailable";
}

/** Every action's status on one platform, for a subject that offers several. */
export function resolveAllAccess(facts: AccessFacts, platform: PlatformId): Record<ActionId, AccessStatus> {
  const resolved = {} as Record<ActionId, AccessStatus>;
  for (const action of ACTION_IDS) {
    resolved[action] = resolveAccess(facts, platform, action);
  }
  return resolved;
}
