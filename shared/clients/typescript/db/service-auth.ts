import { getMeter, type Meter } from "@woofx3/common/logging";
import { client, type RpcTransport } from "twirpscript";
import { instrumentTransport } from "./rpc-metrics";

/**
 * The .woofx3.json key of the service token db-proxy requires of every
 * caller; its variable is WOOFX3_DB_PROXY_TOKEN.
 */
export const DB_PROXY_TOKEN_CONFIG_KEY = "dbProxyToken";

/**
 * The header in which a client names itself to db-proxy. db-proxy puts the
 * name on its query logs and request spans, so a noisy query can be traced to
 * the component behind it. It is attribution, not authentication.
 */
export const DB_PROXY_CALLER_HEADER = "X-Woofx3-Caller";

/** The TypeScript components that call db-proxy. */
export type DbProxyCaller = "api" | "connectors" | "scene-manager";

/**
 * How a TypeScript service reaches db-proxy: its base URL and the
 * `Authorization: Bearer <token>` header db-proxy refuses requests without, plus
 * a transport that reports `rpc.client.duration` for every call.
 * The shape is a twirpscript ClientConfiguration, so it is passed as-is to the
 * generated RPC functions.
 */
export interface DbProxyClientConfig {
  baseURL: string;
  headers: Record<string, string>;
  rpcTransport: RpcTransport;
}

/**
 * The one place a TypeScript db-proxy client configuration is built. The
 * token is trimmed, the same as db-proxy and the Go and Rust clients do.
 * Throws on a blank URL or token: callers validate both at startup, so either
 * one being blank here is a wiring bug.
 */
export function dbProxyClientConfig(
  baseURL: string,
  token: string,
  caller: DbProxyCaller,
  meter: Meter = getMeter(),
  transport: RpcTransport = client.rpcTransport
): DbProxyClientConfig {
  if (baseURL.trim() === "") {
    throw new Error("db proxy base URL is empty");
  }
  const trimmed = token.trim();
  if (trimmed === "") {
    throw new Error("db proxy service token is empty");
  }
  return {
    baseURL,
    headers: { Authorization: `Bearer ${trimmed}`, [DB_PROXY_CALLER_HEADER]: caller },
    rpcTransport: instrumentTransport(meter, transport),
  };
}
