import type { CreateApiKeyRequest, CreatedApiKey } from "@woofx3/api";
import { type EngineScope, formatApiKey, isEngineScope } from "@woofx3/api/api-keys";
import type { DbClient } from "./db-client";
import { timestampToIso } from "./routes/helpers";

export type ReadScopesResult = { ok: true; scopes: EngineScope[] } | { ok: false; error: string };

/** The scopes a client asks a key to have, without repeats: at least one, all known to this engine. */
export function readRequestedScopes(value: unknown): ReadScopesResult {
  if (!Array.isArray(value) || value.length === 0) {
    return { ok: false, error: "An API key needs at least one scope." };
  }
  const scopes: EngineScope[] = [];
  for (const scope of new Set<unknown>(value)) {
    if (!isEngineScope(scope)) {
      return { ok: false, error: `This engine has no scope ${JSON.stringify(scope)}.` };
    }
    scopes.push(scope);
  }
  return { ok: true, scopes };
}

/**
 * The `requested` scopes a client holding `held` may not hand out, because it
 * lacks them itself. Null `held` is full access.
 */
export function scopesNotHeld(requested: readonly EngineScope[], held: readonly EngineScope[] | null): EngineScope[] {
  return held === null ? [] : requested.filter((scope) => !held.includes(scope));
}

/** Creates an API key through db-proxy, which owns clients. The answer holds the only copy of the key. */
export async function createApiKeyClient(
  db: Pick<DbClient, "createClient">,
  { name, scopes }: CreateApiKeyRequest
): Promise<CreatedApiKey> {
  const resp = await db.createClient({
    description: name,
    callbackUrl: "",
    callbackToken: "",
    kind: "CLIENT_KIND_API_KEY",
    origin: "",
    eventsUrl: "",
    eventsToken: "",
    scopes,
  });
  if (!resp.client) {
    throw new Error(`db-proxy created no API key: ${resp.status?.message ?? "no client in its answer"}`);
  }
  const { clientId, clientSecret, createdAt } = resp.client;
  return {
    clientId,
    name,
    scopes,
    createdAt: timestampToIso(createdAt),
    apiKey: formatApiKey(clientId, clientSecret),
  };
}
