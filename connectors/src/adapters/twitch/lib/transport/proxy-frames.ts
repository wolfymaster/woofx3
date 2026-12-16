import { z } from "zod";

/** Frame types on the proxy's engine socket. Must match `EventFrame` and the ack frame in platform-proxy of woofx3-maintenance. */
export const PROXY_FRAME_TYPES = {
  Event: "event",
  Ack: "ack",
} as const;

/**
 * The canonical envelope the proxy delivers, already stamped: `occurredat` is
 * when the proxy received the notification and `id` is Twitch's message id.
 * Other attributes are kept untouched so the bus sees what the proxy sent.
 */
const envelopeSchema = z.looseObject({
  id: z.string().min(1),
  type: z.string().min(1),
  source: z.string().min(1),
  time: z.string().min(1),
  occurredat: z.string().refine((value) => !Number.isNaN(Date.parse(value)), "not a timestamp"),
});

const eventFrameSchema = z.object({
  t: z.literal(PROXY_FRAME_TYPES.Event),
  id: z.string().min(1),
  attempt: z.number().int().positive(),
  envelope: envelopeSchema,
});

export type ProxyEnvelope = z.infer<typeof envelopeSchema>;
export type ProxyEventFrame = z.infer<typeof eventFrameSchema>;

/**
 * `ackId` is set when the frame is unusable but names its event, so the
 * caller can ack it: an event that can never be published must not be leased
 * again until the proxy dead-letters it.
 */
export type ProxyFrameResult = { ok: true; frame: ProxyEventFrame } | { ok: false; reason: string; ackId?: string };

export function parseProxyFrame(text: string): ProxyFrameResult {
  let raw: unknown;
  try {
    raw = JSON.parse(text);
  } catch {
    return { ok: false, reason: "frame is not JSON" };
  }
  const parsed = eventFrameSchema.safeParse(raw);
  if (parsed.success) {
    return { ok: true, frame: parsed.data };
  }
  return { ok: false, reason: z.prettifyError(parsed.error), ackId: ackIdOf(raw) };
}

function ackIdOf(raw: unknown): string | undefined {
  if (typeof raw !== "object" || raw === null) {
    return undefined;
  }
  const { t, id } = raw as { t?: unknown; id?: unknown };
  return t === PROXY_FRAME_TYPES.Event && typeof id === "string" && id !== "" ? id : undefined;
}

/** The liveness probe the engine sends and the reply the proxy gives. Must match the proxy's EngineProxy in platform-proxy of woofx3-maintenance. */
export const HEARTBEAT_PING = "ping";
export const HEARTBEAT_PONG = "pong";

export function ackFrame(ids: readonly string[]): string {
  return JSON.stringify({ t: PROXY_FRAME_TYPES.Ack, ids });
}
