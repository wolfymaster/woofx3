import {
  type ApiExecuteReply,
  type ApiReplyCode,
  PLATFORM_GATEWAY_REPLY_TYPES,
  PLATFORM_GATEWAY_SUBJECTS,
} from "@woofx3/api/platform-gateway";
import { TWITCHAPI_ERROR_TYPE, type TwitchApiReplyCode } from "@woofx3/common/cloudevents/Twitch/commands";
import type { TwitchReplyDeps } from "./application";
import { isTwitchApiCommand } from "./lib/twitch";

const TWITCH_PLATFORM = "twitch";

const decoder = new TextDecoder();
const encoder = new TextEncoder();

/** A request read off `platform.gateway.api.execute`, or why it cannot be answered. */
export type GatewayApiRequest =
  | { kind: "twitch"; legacyBody: Uint8Array; command: string }
  | { kind: "refused"; reply: ApiExecuteReply };

/**
 * Reads an api.execute request and turns it into the body the `twitchapi`
 * handler takes, so both subjects run one handler. Like `field_options`, the
 * api relays a module field's request wrapped in a CloudEvent, so
 * `{ data: { platform, command, args } }` is read the same way.
 */
export function readGatewayApiRequest(raw: Uint8Array): GatewayApiRequest {
  let value: unknown;
  try {
    value = JSON.parse(decoder.decode(raw));
  } catch {
    return refused("Invalid request payload", "invalid_arguments");
  }
  const body = unwrap(value);
  if (body === undefined) {
    return refused("Missing platform", "invalid_arguments");
  }
  const { platform, command, args } = body;
  if (typeof platform !== "string" || platform === "") {
    return refused("Missing platform", "invalid_arguments");
  }
  if (platform !== TWITCH_PLATFORM) {
    return refused(`Unsupported platform: ${platform}`, "unsupported_platform", platform);
  }
  if (typeof command !== "string" || command === "") {
    return refused("Missing command", "invalid_arguments", platform);
  }
  if (!isTwitchApiCommand(command)) {
    return refused(`Unsupported command: ${command}`, "unsupported_command", platform);
  }
  return { kind: "twitch", command, legacyBody: encoder.encode(JSON.stringify({ command, args })) };
}

/**
 * Re-wraps what the `twitchapi` handler answered as an api.execute reply:
 * a `twitchapi.error` becomes `{ ok: false }`, any other type is the
 * command's result. `command` is absent for the host's own unavailable reply.
 */
export function toGatewayApiReply(legacy: Uint8Array, command: string | undefined, deps: TwitchReplyDeps): Uint8Array {
  const { type, data } = JSON.parse(decoder.decode(legacy)) as { type: string; data: Record<string, unknown> };
  if (type === TWITCHAPI_ERROR_TYPE) {
    return reply(
      {
        ok: false,
        platform: TWITCH_PLATFORM,
        error: String(data.error),
        code: data.code as TwitchApiReplyCode | undefined,
      },
      deps
    );
  }
  if (command === undefined) {
    throw new Error(`api.execute: a ${type} reply needs the command it answers`);
  }
  return reply({ ok: true, platform: TWITCH_PLATFORM, command, result: data }, deps);
}

/** The reply for a request `readGatewayApiRequest` refused. */
export function gatewayApiRefusal(refusal: ApiExecuteReply, deps: TwitchReplyDeps): Uint8Array {
  return reply(refusal, deps);
}

function reply(data: ApiExecuteReply, deps: TwitchReplyDeps): Uint8Array {
  return encoder.encode(
    JSON.stringify({
      id: deps.ids.next(),
      type: PLATFORM_GATEWAY_REPLY_TYPES.apiExecute,
      source: PLATFORM_GATEWAY_SUBJECTS.apiExecute,
      time: new Date(deps.clock.now()).toISOString(),
      data,
    })
  );
}

function refused(error: string, code: ApiReplyCode, platform?: string): GatewayApiRequest {
  return { kind: "refused", reply: { ok: false, ...(platform === undefined ? {} : { platform }), error, code } };
}

function unwrap(value: unknown): Record<string, unknown> | undefined {
  const record = asRecord(value);
  if (record === undefined) {
    return undefined;
  }
  return "platform" in record ? record : asRecord(record.data);
}

function asRecord(value: unknown): Record<string, unknown> | undefined {
  return typeof value === "object" && value !== null && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : undefined;
}
