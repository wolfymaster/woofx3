import { describe, expect, test } from "bun:test";
import {
  type AccessFacts,
  type AccessStatus,
  type ActionId,
  type InstanceRole,
  resolveAccess,
  resolveAllAccess,
} from "../action-access";
import type { PlatformState } from "../platform-gateway.gen";

const TWITCH_ACTIONS = ["moderation.timeout", "moderation.ban", "chat.shoutout"];
const TWITCH_SCOPES = ["moderator:manage:banned_users", "moderator:manage:shoutouts"];

function facts(over: {
  role?: InstanceRole;
  linked?: boolean;
  scopes?: string[];
  state?: PlatformState;
  actions?: string[];
}): AccessFacts {
  return {
    role: over.role ?? "owner",
    platforms: [
      {
        id: "twitch",
        state: over.state ?? "connected",
        linked: over.linked ?? true,
        scopes: over.scopes ?? TWITCH_SCOPES,
        actions: over.actions ?? TWITCH_ACTIONS,
      },
    ],
  };
}

describe("resolveAccess", () => {
  const cases: { name: string; action: ActionId; facts: AccessFacts; want: AccessStatus }[] = [
    { name: "owner with everything", action: "moderation.ban", facts: facts({}), want: "ready" },
    { name: "member may time out", action: "moderation.timeout", facts: facts({ role: "member" }), want: "ready" },
    { name: "member may not ban", action: "moderation.ban", facts: facts({ role: "member" }), want: "not-allowed" },
    {
      name: "role beats a missing link",
      action: "moderation.ban",
      facts: facts({ role: "member", linked: false }),
      want: "not-allowed",
    },
    {
      name: "platform lacks the action",
      action: "chat.shoutout",
      facts: facts({ actions: ["moderation.ban"] }),
      want: "unsupported",
    },
    {
      name: "not linked",
      action: "moderation.timeout",
      facts: facts({ linked: false, scopes: [] }),
      want: "not-linked",
    },
    {
      name: "scope missing",
      action: "chat.shoutout",
      facts: facts({ scopes: ["moderator:manage:banned_users"] }),
      want: "needs-reconnect",
    },
    { name: "platform degraded", action: "moderation.ban", facts: facts({ state: "degraded" }), want: "unavailable" },
    {
      name: "a link action ignores the gateway being down",
      action: "moderation.blockedTerms.add",
      facts: facts({ state: "stopped", actions: [], scopes: ["moderator:manage:blocked_terms"] }),
      want: "ready",
    },
    {
      name: "a link action still needs its scope",
      action: "moderation.chatSettings",
      facts: facts({}),
      want: "needs-reconnect",
    },
    {
      name: "member may add a blocked term but not remove one",
      action: "moderation.blockedTerms.remove",
      facts: facts({ role: "member", scopes: ["moderator:manage:blocked_terms"] }),
      want: "not-allowed",
    },
    {
      name: "a link action needs the account linked",
      action: "moderation.blockedTerms.add",
      facts: facts({ linked: false, scopes: [] }),
      want: "not-linked",
    },
    {
      name: "ads need both the read and the manage scope",
      action: "stream.ads.manage",
      facts: facts({ scopes: ["channel:read:ads"] }),
      want: "needs-reconnect",
    },
    {
      name: "ads with both scopes",
      action: "stream.ads.manage",
      facts: facts({ scopes: ["channel:read:ads", "channel:manage:ads"], actions: [] }),
      want: "ready",
    },
    {
      name: "announce needs its scope",
      action: "chat.announce",
      facts: facts({ role: "member" }),
      want: "needs-reconnect",
    },
    { name: "platform stopped", action: "moderation.ban", facts: facts({ state: "stopped" }), want: "unavailable" },
  ];
  for (const c of cases) {
    test(c.name, () => {
      expect(resolveAccess(c.facts, "twitch", c.action)).toBe(c.want);
    });
  }

  test("a platform the facts do not list is unsupported", () => {
    const empty: AccessFacts = { role: "owner", platforms: [] };
    expect(resolveAccess(empty, "twitch", "moderation.ban")).toBe("unsupported");
  });

  test("resolveAllAccess covers every action", () => {
    expect(resolveAllAccess(facts({ role: "member" }), "twitch")).toEqual({
      "moderation.timeout": "ready",
      "moderation.ban": "not-allowed",
      "chat.shoutout": "ready",
      "moderation.blockedTerms.add": "needs-reconnect",
      "moderation.blockedTerms.remove": "not-allowed",
      "moderation.chatSettings": "not-allowed",
      "chat.announce": "needs-reconnect",
      "chat.pin": "needs-reconnect",
      "stream.info.manage": "needs-reconnect",
      "stream.ads.manage": "needs-reconnect",
    });
  });
});
