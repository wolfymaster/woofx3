import {
  type ApiExecuteReply,
  type ApiReplyCode,
  PLATFORM_GATEWAY_REPLY_TYPES,
  PLATFORM_GATEWAY_SUBJECTS,
} from "@woofx3/api/platform-gateway";
import type { TwitchApiAnswer, TwitchApiRequest, TwitchReplyDeps } from "./application";
import { isTwitchApiCommand } from "./lib/twitch";

const TWITCH_PLATFORM = "twitch";

const decoder = new TextDecoder();
const encoder = new TextEncoder();

/** A request read off `platform.gateway.api.execute`, or why it cannot be answered. */
export type GatewayApiRequest =
  | { kind: "twitch"; request: TwitchApiRequest }
  | { kind: "refused"; reply: ApiExecuteReply };

/**
 * Reads an api.execute request. Like `field_options`, the api relays a module
 * field's request wrapped in a CloudEvent, so `{ data: { platform, command,
 * args } }` is read the same way. `args`, when present, has to be an object:
 * each command reads its fields by name.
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
  if (args === undefined) {
    return { kind: "twitch", request: { command } };
  }
  const argsRecord = asRecord(args);
  if (argsRecord === undefined) {
    return refused(`${command}: args must be an object`, "invalid_arguments", platform);
  }
  return { kind: "twitch", request: { command, args: argsRecord } };
}

/** An api.execute reply for what the adapter answered. */
export function toGatewayApiReply(answer: TwitchApiAnswer, deps: TwitchReplyDeps): Uint8Array {
  if (!answer.ok) {
    return reply(
      {
        ok: false,
        platform: TWITCH_PLATFORM,
        error: answer.error,
        ...(answer.code === undefined ? {} : { code: answer.code }),
      },
      deps
    );
  }
  return reply({ ok: true, platform: TWITCH_PLATFORM, command: answer.command, result: answer.value }, deps);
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
