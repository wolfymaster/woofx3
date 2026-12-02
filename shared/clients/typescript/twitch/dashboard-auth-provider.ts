import type { AccessTokenWithUserId, AuthProvider } from "@twurple/auth";

/**
 * A Twitch access token issued by a dashboard's Twitch app, with that app's
 * client id. It has no refresh token: the dashboard keeps it.
 */
export type DashboardToken = AccessTokenWithUserId & { clientId: string };

/**
 * Ask the dashboard for the linked account's token. `force` asks for a new one
 * even when the current one has not expired, because Twitch refused it.
 */
export type RequestDashboardToken = (force: boolean) => Promise<DashboardToken>;

type UserIdResolvable = Parameters<AuthProvider["getCurrentScopesForUser"]>[0];

/** A token this close to its expiry is replaced before use rather than after Twitch refuses it. */
const EXPIRY_MARGIN_MS = 60_000;

export interface DashboardAuthProviderOptions {
  /** Clock milliseconds; defaults to the wall clock. */
  now?: () => number;
  /**
   * Called once per failed request for a new token, whether the request
   * failed or the api service refused it, before the error reaches the
   * caller. Must not throw.
   */
  onRequestFailure?: (error: Error) => void;
}

/**
 * An auth provider for an engine whose Twitch token a dashboard owns.
 *
 * Refreshing a Twitch token takes the app's client secret, which a dashboard
 * never hands to an engine: a self-hosted engine is code its operator
 * controls. So where `RefreshingAuthProvider` refreshes, this one asks the
 * dashboard for a current token instead. It serves one account, the one that
 * linked Twitch, for every user and intent Twurple asks about.
 *
 * A token from the engine's public Twitch app is served the same way, by the
 * api service rather than a dashboard: its refresh tokens are single-use, so
 * only one process may refresh it.
 */
export class DashboardAuthProvider implements AuthProvider {
  private token: DashboardToken;
  private pending: Promise<DashboardToken> | null = null;
  private readonly now: () => number;
  private readonly onRequestFailure: ((error: Error) => void) | undefined;

  constructor(
    initial: DashboardToken,
    private readonly request: RequestDashboardToken,
    options: DashboardAuthProviderOptions = {}
  ) {
    this.token = initial;
    this.now = options.now ?? (() => Date.now());
    this.onRequestFailure = options.onRequestFailure;
  }

  get clientId(): string {
    return this.token.clientId;
  }

  get userId(): string {
    return this.token.userId;
  }

  /** Swap in a token the dashboard pushed, such as after the streamer relinks Twitch. */
  replace(token: DashboardToken): void {
    this.token = token;
  }

  getCurrentScopesForUser(user: UserIdResolvable): string[] {
    return this.isLinkedUser(user) ? this.token.scope : [];
  }

  async getAccessTokenForUser(user: UserIdResolvable): Promise<AccessTokenWithUserId | null> {
    if (!this.isLinkedUser(user)) {
      return null;
    }
    return this.current(false);
  }

  async getAccessTokenForIntent(): Promise<AccessTokenWithUserId | null> {
    return this.current(false);
  }

  async getAnyAccessToken(): Promise<AccessTokenWithUserId> {
    return this.current(false);
  }

  async refreshAccessTokenForUser(user: UserIdResolvable): Promise<AccessTokenWithUserId> {
    if (!this.isLinkedUser(user)) {
      throw new Error(`No Twitch token for user ${userIdOf(user)}: only the linked account has one`);
    }
    return this.current(true);
  }

  async refreshAccessTokenForIntent(): Promise<AccessTokenWithUserId> {
    return this.current(true);
  }

  private isLinkedUser(user: UserIdResolvable): boolean {
    return userIdOf(user) === this.token.userId;
  }

  private expiresSoon(): boolean {
    if (this.token.expiresIn === null) {
      return false;
    }
    return this.token.obtainmentTimestamp + this.token.expiresIn * 1000 - EXPIRY_MARGIN_MS <= this.now();
  }

  /**
   * The token to use now. Concurrent callers needing a new one share a single
   * request, so a burst of Helix calls at expiry asks the dashboard once, and
   * a failed request is reported once.
   */
  private async current(force: boolean): Promise<DashboardToken> {
    if (!force && !this.expiresSoon()) {
      return this.token;
    }
    if (!this.pending) {
      this.pending = this.request(force)
        .then(
          (token) => {
            this.token = token;
            return token;
          },
          (err: unknown) => {
            const error = err instanceof Error ? err : new Error(String(err));
            this.onRequestFailure?.(error);
            throw error;
          }
        )
        .finally(() => {
          this.pending = null;
        });
    }
    return this.pending;
  }
}

function userIdOf(user: UserIdResolvable): string {
  if (typeof user === "string") {
    return user;
  }
  if (typeof user === "number") {
    return String(user);
  }
  return user.id;
}

/**
 * NATS subject the api service answers with the linked account's token when
 * it renews it: a dashboard's, or the engine's public Twitch app's. Must match
 * `PLATFORM_GATEWAY_SUBJECTS.tokenGet` (platform-gateway.json).
 */
export const TOKEN_GET_SUBJECT = "platform.gateway.token.get";

/** The platform whose token is asked for; the subject names none. */
const TWITCH_PLATFORM = "twitch";

type NatsRequest = (subject: string, data: Uint8Array, opts?: { timeout?: number }) => Promise<{ data: Uint8Array }>;

/**
 * A `RequestDashboardToken` that asks the api service, the engine's one
 * connection to its dashboard, so no other service holds the dashboard's
 * address or credentials.
 */
export function requestTokenOverNats(request: NatsRequest, timeoutMs = 15_000): RequestDashboardToken {
  return async (force) => {
    const reply = await request(
      TOKEN_GET_SUBJECT,
      new TextEncoder().encode(JSON.stringify({ platform: TWITCH_PLATFORM, force })),
      {
        timeout: timeoutMs,
      }
    );
    const body: unknown = JSON.parse(new TextDecoder().decode(reply.data));
    if (typeof body !== "object" || body === null) {
      throw new Error("the api service's token reply is not an object");
    }
    const { token, error } = body as { token?: unknown; error?: unknown };
    if (typeof error === "string") {
      throw new Error(`the api service could not get a Twitch token: ${error}`);
    }
    const dashboardToken = asReplyToken(token);
    if (!dashboardToken) {
      throw new Error("the api service's token reply is malformed");
    }
    return dashboardToken;
  };
}

function asReplyToken(value: unknown): DashboardToken | null {
  if (typeof value !== "object" || value === null) {
    return null;
  }
  const { userId, accessToken, scope, expiresIn, obtainmentTimestamp, clientId } = value as Record<string, unknown>;
  if (
    typeof userId !== "string" ||
    typeof accessToken !== "string" ||
    typeof clientId !== "string" ||
    !Array.isArray(scope) ||
    !scope.every((s) => typeof s === "string") ||
    typeof expiresIn !== "number" ||
    typeof obtainmentTimestamp !== "number"
  ) {
    return null;
  }
  return { userId, accessToken, scope, expiresIn, obtainmentTimestamp, clientId, refreshToken: null };
}
