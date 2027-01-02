import { describe, expect, test } from "bun:test";
import { ENGINE_SCOPES, formatApiKey, isEngineScope, parseApiKey } from "../api-keys";
import { isAuthenticationRefused, isScopeRefused, refusalReason, scopeRefusedMessage } from "../rpc";

const CLIENT_ID = "0f8fad5b-d9cb-469f-a165-70867728950e";
const ID_HEX = "0f8fad5bd9cb469fa16570867728950e";
const SECRET = "0123456789abcdef".repeat(4);

describe("API key strings", () => {
  test("a formatted key reads back as the same credentials", () => {
    const key = formatApiKey(CLIENT_ID, SECRET);

    expect(key).toBe(`wx3_${ID_HEX}_${SECRET}`);
    expect(parseApiKey(key)).toEqual({ ok: true, value: { clientId: CLIENT_ID, clientSecret: SECRET } });
  });

  test.each([
    ["empty", ""],
    ["another prefix", `wx4_${ID_HEX}_${SECRET}`],
    ["no prefix", `${ID_HEX}_${SECRET}`],
    ["a hyphenated id", `wx3_${CLIENT_ID}_${SECRET}`],
    ["a short id", `wx3_${ID_HEX.slice(1)}_${SECRET}`],
    ["a short secret", `wx3_${ID_HEX}_${SECRET.slice(1)}`],
    ["a long secret", `wx3_${ID_HEX}_${SECRET}0`],
    ["upper case", `wx3_${ID_HEX.toUpperCase()}_${SECRET}`],
    ["a character that is not hex", `wx3_${ID_HEX}_${SECRET.slice(1)}g`],
    ["a trailing newline", `wx3_${ID_HEX}_${SECRET}\n`],
    ["surrounding spaces", ` wx3_${ID_HEX}_${SECRET} `],
  ])("refuses %s without quoting it", (_, key) => {
    const parsed = parseApiKey(key);

    expect(parsed.ok).toBe(false);
    if (!parsed.ok) {
      expect(parsed.error).not.toContain(SECRET.slice(1));
    }
  });

  test.each([
    ["a client id that is not a UUID", "client-1", SECRET],
    ["a client id without hyphens", ID_HEX, SECRET],
    ["a malformed secret", CLIENT_ID, "not-a-secret"],
  ])("does not format %s", (_, clientId, secret) => {
    expect(() => formatApiKey(clientId, secret)).toThrow("formatApiKey");
  });
});

describe("scopes", () => {
  test("are named <area>:<access>, each once", () => {
    const scopes = Object.values(ENGINE_SCOPES);
    expect(new Set(scopes).size).toBe(scopes.length);
    for (const scope of scopes) {
      expect(scope).toMatch(/^[a-z]+:(read|write|admin|control|moderate)$/);
    }
  });

  test.each([
    ["stream:read", true],
    ["stream:write", false],
    ["STREAM_READ", false],
    ["", false],
    [null, false],
  ])("%p is a scope: %p", (value, expected) => {
    expect(isEngineScope(value)).toBe(expected);
  });
});

describe("isScopeRefused", () => {
  test("recognises the engine's refusal, which names the scope and is no credential refusal", () => {
    const err = new Error(scopeRefusedMessage("skipCurrentAlert", "stream:control"));

    expect(err.message).toBe("ScopeRefused: skipCurrentAlert requires the scope stream:control");
    expect(isScopeRefused(err)).toBe(true);
    expect(isAuthenticationRefused(err)).toBe(false);
    expect(refusalReason(err)).toBeNull();
  });

  test.each([
    [new Error("requires the scope stream:control")],
    ["ScopeRefused: x"],
    [undefined],
  ])("does not take %p for one", (err) => {
    expect(isScopeRefused(err)).toBe(false);
  });
});
