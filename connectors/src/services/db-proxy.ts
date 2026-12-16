import { getMeter } from "@woofx3/common/logging";
import type { Service } from "@woofx3/common/runtime";
import { Ping } from "@woofx3/db/common.pb";
import { dbProxyClientConfig as serviceAuthConfig } from "@woofx3/db/service-auth";

export type DbProxyClientConfig = NonNullable<Parameters<typeof Ping>[1]>;

/**
 * Client config for every db-proxy call connectors makes, the adapters' included.
 * Each call carries the service token and is aborted after `timeoutMs`:
 * twirpscript's default transport is a bare fetch, which waits for as long as
 * the server holds the connection.
 */
export function dbProxyClientConfig(baseURL: string, token: string, timeoutMs: number): DbProxyClientConfig {
  if (!(Number.isInteger(timeoutMs) && timeoutMs > 0)) {
    throw new Error(`the db-proxy timeout must be a whole number of milliseconds above 0, got ${timeoutMs}`);
  }
  return serviceAuthConfig(baseURL, token, "connectors", getMeter(), (url, { method, headers, body }) =>
    fetch(url, {
      method,
      headers,
      // fetch's types take only ArrayBuffer-backed views; twirpscript's body may sit on any buffer.
      body: body instanceof Uint8Array ? new Uint8Array(body) : body,
      signal: AbortSignal.timeout(timeoutMs),
    })
  );
}

/**
 * db-proxy over HTTP. Connecting pings it, so the runtime waits for it before
 * the host starts, and the runtime's health check pings it again so a db-proxy
 * that stays away restarts the host instead of leaving it running blind.
 */
export default class DbProxyService implements Service<DbProxyClientConfig> {
  readonly name = "dbProxy";
  readonly type = "db";
  readonly client: DbProxyClientConfig;
  connected = false;
  private failedPings = 0;

  /** `unhealthyAfterFailures` is how many failed health pings in a row make the check fail. */
  constructor(
    baseURL: string,
    token: string,
    timeoutMs: number,
    private readonly unhealthyAfterFailures: number
  ) {
    if (!(Number.isInteger(unhealthyAfterFailures) && unhealthyAfterFailures > 0)) {
      throw new Error(
        `the db-proxy health failure count must be a whole number above 0, got ${unhealthyAfterFailures}`
      );
    }
    this.client = dbProxyClientConfig(baseURL, token, timeoutMs);
  }

  async connect(): Promise<void> {
    if (this.connected) {
      return;
    }
    await Ping({}, this.client);
    this.connected = true;
  }

  /**
   * Pings db-proxy, and fails only once `unhealthyAfterFailures` pings in a
   * row have failed; a ping that succeeds resets the count. The client aborts
   * each ping after its timeout, so the check is bounded.
   */
  async healthcheck(): Promise<boolean> {
    try {
      await Ping({}, this.client);
      this.failedPings = 0;
      return true;
    } catch {
      // The runtime only needs the verdict: a failed check disconnects and reconnects, and connect's ping reports why.
      this.failedPings++;
      return this.failedPings < this.unhealthyAfterFailures;
    }
  }

  async disconnect(): Promise<void> {
    this.connected = false;
    this.failedPings = 0;
  }
}
