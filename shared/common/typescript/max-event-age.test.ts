import { describe, expect, test } from "bun:test";
import { type MaxEventAgeResult, parseMaxEventAge } from "./max-event-age";

const limit = (ms: number): MaxEventAgeResult => ({ ok: true, value: { kind: "limit", ms } });

describe("parseMaxEventAge", () => {
  test.each([
    ["never", { ok: true, value: { kind: "never" } }],
    ["PT5M", limit(300_000)],
    ["PT1M", limit(60_000)],
    ["PT30S", limit(30_000)],
    ["P1DT12H", limit(129_600_000)],
  ] as const)("accepts %s", (text, want) => {
    expect(parseMaxEventAge(text)).toEqual(want);
  });

  test.each([
    ["empty", ""],
    ["garbage", "soon"],
    ["plain number", "60"],
    ["bare P", "P"],
    ["dangling T", "P1DT"],
    ["months", "P1M"],
    ["zero", "PT0S"],
    ["negative", "-PT5M"],
    ["wrong case never", "Never"],
    ["too long to hold exactly", "P999999999999999999D"],
  ])("refuses %s", (_name, text) => {
    expect(parseMaxEventAge(text).ok).toBe(false);
  });
});
