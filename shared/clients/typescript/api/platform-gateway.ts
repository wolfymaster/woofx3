/**
 * The platform gateway's wire contract for TypeScript: the generated catalog,
 * shapes and parsers (platform-gateway.gen.ts, from
 * shared/common/contracts/platform-gateway.json) plus the outcome policy that
 * turns per-platform results into a reply's `ok`. See
 * docs/contracts/platform-gateway.md.
 */
import type {
  ApiReplyCode,
  EgressActionId,
  EgressPayloads,
  GatewayReply,
  PlatformId,
  PlatformOptions,
  PlatformOutcome,
  PlatformResults,
  RequestedBy,
  Target,
} from "./platform-gateway.gen";

export * from "./platform-gateway.gen";

/**
 * Whether an outcome counts towards a reply's `ok`. Only `delivered` does:
 * `unconfirmed` may have posted, but a caller that treated it as success
 * would report a line nobody can confirm.
 */
export function outcomeCountsAsDelivered(outcome: PlatformOutcome | undefined): boolean {
  return outcome?.status === "delivered";
}

/**
 * The reply's `ok` for a target and its results. A request naming platforms
 * (directly, or through its origin) succeeds only if every one of them
 * delivered; a request for all platforms succeeds if at least one did, so a
 * platform that cannot do the action does not fail the rest. A target that
 * resolved to no platform is not ok.
 */
export function replyOk(target: Target, results: PlatformResults): boolean {
  switch (target.kind) {
    case "platforms": {
      return target.ids.length > 0 && target.ids.every((id) => outcomeCountsAsDelivered(results[id]));
    }
    case "origin": {
      return outcomeCountsAsDelivered(results[target.origin.platform]);
    }
    case "all": {
      return Object.values(results).some((outcome) => outcomeCountsAsDelivered(outcome));
    }
  }
}

/**
 * What `sendToPlatforms` asks for: one action to the named platforms.
 * Checking `action` narrows `payload`. The engine adds who is asking.
 */
export type SendToPlatformsParams = {
  [A in EgressActionId]: {
    action: A;
    platforms: PlatformId[];
    payload: EgressPayloads[A];
    options?: PlatformOptions;
    /**
     * Within the gateway's idempotency window, repeating a key replays a reply
     * that reached a platform; a reply where nothing did is not held.
     */
    idempotencyKey: string;
  };
}[EgressActionId];

/**
 * Why the gateway gave no reply. `timeout` and `failed` mean the message may
 * have been sent; `unavailable` and `invalid` mean it was not.
 */
export type PlatformGatewayFailureCode = "unavailable" | "timeout" | "invalid" | "failed";

/**
 * `sendToPlatforms`' answer. `ok: true` means the gateway replied; read the
 * reply's own `ok` and `results` for what each platform did.
 */
export type PlatformGatewayResult =
  | { ok: true; reply: GatewayReply }
  | { ok: false; code: PlatformGatewayFailureCode; error: string };

/**
 * A request on `PLATFORM_GATEWAY_SUBJECTS.apiExecute`: one platform API
 * command. `platform` is read as sent, so a platform the gateway does not
 * know is answered `unsupported_platform` rather than refused at parse time.
 * `command` and `args` are the platform's own (`PLATFORM_API_COMMANDS`).
 * `requestedBy` is logged, never authenticated.
 */
export interface ApiExecuteRequest {
  platform: string;
  command: string;
  args?: Record<string, unknown>;
  requestedBy?: RequestedBy;
}

/**
 * What an api.execute reply carries as its CloudEvent data. `result` is the
 * command's own result: a Helix answer that is not 2xx is still a result
 * (`{ ok: false, status, body }` inside it), distinct from a refusal here.
 * `platform` is absent from a refusal only when the request named none.
 */
export type ApiExecuteReply =
  | { ok: true; platform: PlatformId; command: string; result: unknown }
  | { ok: false; platform?: string; error: string; code?: ApiReplyCode };

/** A request on `PLATFORM_GATEWAY_SUBJECTS.tokenGet`. The reply is `{ token }` or `{ error }`, not a CloudEvent. */
export interface TokenGetRequest {
  platform: string;
  force: boolean;
}
