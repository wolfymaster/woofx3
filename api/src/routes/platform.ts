import type { PlatformAccess, PlatformAccessInfo } from "@woofx3/api/action-access";
import type { GatewayRequest, PlatformGatewayResult, SendToPlatformsParams } from "@woofx3/api/platform-gateway";
import { routeModule } from "./context";

export const platformRoutes = routeModule({
  /**
   * Send one chat action to the named platforms through the platform
   * gateway. The caller never names who is asking: the request is attributed
   * to the calling session's client id (`context.clientId`).
   */
  async sendToPlatforms(params: SendToPlatformsParams, context?: { clientId: string }): Promise<PlatformGatewayResult> {
    const clientId = context?.clientId;
    if (!clientId) {
      throw new Error("sendToPlatforms needs the session's client id to attribute the request");
    }
    if (typeof params !== "object" || params === null) {
      return { ok: false, code: "invalid", error: "params must be an object" };
    }
    return this.platformGateway.send({
      action: params.action,
      target: { kind: "platforms", ids: params.platforms },
      payload: params.payload,
      options: params.options,
      idempotencyKey: params.idempotencyKey,
      requestedBy: { kind: "api", ref: clientId },
      // The cast is safe to hold: send() validates the request with parseGatewayRequest before it goes out.
    } as GatewayRequest);
  },

  /**
   * What each platform can do and what the caller's link on it was granted,
   * for a client to decide which user actions to offer. The platform half
   * comes from the gateway, the link half from the stored account; the
   * caller's role is the host's to add. A client treats a refusal as "keep
   * what you have".
   */
  async getPlatformAccess(): Promise<PlatformAccessInfo> {
    const capabilities = await this.platformGateway.capabilities();
    if (!capabilities.ok) {
      throw new Error(capabilities.error);
    }
    const twitch = await this.twitchToken.link();
    const platforms: PlatformAccess[] = capabilities.platforms.map((platform) => {
      // Twitch is the only platform with a stored link; a stale link grants nothing until it is renewed.
      const account = platform.id === "twitch" ? twitch.account : null;
      return {
        id: platform.id,
        state: platform.state,
        linked: account !== null,
        scopes: account === null || account.authFailedAt !== null ? [] : account.scopes,
        actions: platform.actions,
      };
    });
    return { platforms };
  },
});
