/** The `maxEventAge` text that accepts events of any age. */
export const MAX_EVENT_AGE_NEVER = "never";

/** A trigger's parsed freshness override: no limit, or the oldest an event may be on arrival. */
export type MaxEventAge = { readonly kind: "never" } | { readonly kind: "limit"; readonly ms: number };

export type MaxEventAgeResult =
  | { readonly ok: true; readonly value: MaxEventAge }
  | { readonly ok: false; readonly error: string };

// The days-to-seconds subset of ISO 8601 durations the event rules file uses
// for its default window. Months and years are refused: their length depends
// on the calendar. Must accept what ParseMaxEventAge in
// workflow/internal/types/max_event_age.go accepts.
const ISO_DURATION = /^P(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?$/;
const UNIT_MS = [86_400_000, 3_600_000, 60_000, 1000] as const;

/**
 * Reads a trigger's `maxEventAge`: an ISO 8601 duration such as `PT5M`, or
 * `never`. Garbage, zero and negative durations are errors, never a default.
 */
export function parseMaxEventAge(text: string): MaxEventAgeResult {
  if (text === MAX_EVENT_AGE_NEVER) {
    return { ok: true, value: { kind: "never" } };
  }
  const match = ISO_DURATION.exec(text);
  if (match === null || text === "P" || text.endsWith("T")) {
    return { ok: false, error: `must be an ISO 8601 duration such as PT5M, or "${MAX_EVENT_AGE_NEVER}"` };
  }
  let ms = 0;
  for (const [i, unitMs] of UNIT_MS.entries()) {
    ms += Number(match[i + 1] ?? 0) * unitMs;
  }
  if (!Number.isSafeInteger(ms)) {
    return { ok: false, error: "is too long a duration" };
  }
  if (ms <= 0) {
    return { ok: false, error: "must be longer than zero" };
  }
  return { ok: true, value: { kind: "limit", ms } };
}
