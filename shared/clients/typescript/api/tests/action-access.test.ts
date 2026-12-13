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
    version: 1,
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
    { name: "platform stopped", action: "moderation.ban", facts: facts({ state: "stopped" }), want: "unavailable" },
  ];
  for (const c of cases) {
    test(c.name, () => {
      expect(resolveAccess(c.facts, "twitch", c.action)).toBe(c.want);
    });
  }

  test("a platform the facts do not list is unsupported", () => {
    const empty: AccessFacts = { version: 1, role: "owner", platforms: [] };
    expect(resolveAccess(empty, "twitch", "moderation.ban")).toBe("unsupported");
  });

  test("resolveAllAccess covers every action", () => {
    expect(resolveAllAccess(facts({ role: "member" }), "twitch")).toEqual({
      "moderation.timeout": "ready",
      "moderation.ban": "not-allowed",
      "chat.shoutout": "ready",
    });
  });
});
