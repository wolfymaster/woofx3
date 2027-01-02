import type { ApiKeySummary, CreateApiKeyRequest, CreatedApiKey, RevokeApiKeyResult } from "@woofx3/api";
import { API_KEY_NAME_MAX_LENGTH, type EngineScope, formatApiKey, isEngineScope } from "@woofx3/api/api-keys";
import { ScopeRefused } from "../scope-refused";
import { routeModule } from "./context";
import { timestampToIso } from "./helpers";

export const apiKeysRoutes = routeModule({
  /**
   * `ApiSession` passes the session's client and scopes as `caller`: a key
   * may only hand out scopes it has itself. Null scopes are full access.
   */
  async createApiKey(
    request: CreateApiKeyRequest,
    caller: { clientId: string; scopes: readonly EngineScope[] | null }
  ): Promise<CreatedApiKey> {
    const { name, scopes } = readCreateRequest(request);
    for (const scope of scopes) {
      if (caller.scopes !== null && !caller.scopes.includes(scope)) {
        throw new ScopeRefused("createApiKey with that scope", scope);
      }
    }
    const resp = await this.db.createClient({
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
    this.logger.info("API key created", { clientId, name, scopes, createdBy: caller.clientId });
    return {
      clientId,
      name,
      scopes,
      createdAt: timestampToIso(createdAt),
      apiKey: formatApiKey(clientId, clientSecret),
    };
  },

  async listApiKeys(): Promise<ApiKeySummary[]> {
    const resp = await this.db.listClients();
    return resp.clients
      .filter((client) => client.kind === "CLIENT_KIND_API_KEY")
      .map((client) => ({
        clientId: client.clientId,
        name: client.description,
        scopes: client.scopes,
        createdAt: timestampToIso(client.createdAt),
        // The generated client fills in a timestamp db-proxy left unset with zero.
        lastUsedAt: client.lastAuthenticatedAt?.seconds ? timestampToIso(client.lastAuthenticatedAt) : null,
      }))
      .sort((a, b) => a.createdAt.localeCompare(b.createdAt));
  },

  async revokeApiKey(clientId: string, caller: { clientId: string }): Promise<RevokeApiKeyResult> {
    if (typeof clientId !== "string" || clientId === "") {
      throw new Error("clientId must be a non-empty string");
    }
    const { client } = await this.db.getClientByClientID(clientId);
    // The generated client fills in the record db-proxy left out with empty fields.
    if (!client?.clientId) {
      return { revoked: false };
    }
    if (client.kind !== "CLIENT_KIND_API_KEY") {
      throw new Error(`client ${client.clientId} is not an API key`);
    }
    const status = await this.deleteClientAndRevoke(client);
    if (status.code !== "OK") {
      throw new Error(`API key not revoked: ${status.message || status.code}`);
    }
    this.logger.info("API key revoked", {
      clientId: client.clientId,
      name: client.description,
      scopes: client.scopes,
      revokedBy: caller.clientId,
    });
    return { revoked: true };
  },
});

/** The request as the contract types it, refusing anything else: it arrives from a client. */
function readCreateRequest(request: unknown): { name: string; scopes: EngineScope[] } {
  if (typeof request !== "object" || request === null) {
    throw new Error("createApiKey takes { name, scopes }");
  }
  const { name, scopes } = request as { name?: unknown; scopes?: unknown };
  const trimmed = typeof name === "string" ? name.trim() : "";
  if (trimmed === "" || trimmed.length > API_KEY_NAME_MAX_LENGTH) {
    throw new Error(`An API key needs a name of 1 to ${API_KEY_NAME_MAX_LENGTH} characters.`);
  }
  if (!Array.isArray(scopes) || scopes.length === 0) {
    throw new Error("An API key needs at least one scope.");
  }
  const known: EngineScope[] = [];
  for (const scope of new Set<unknown>(scopes)) {
    if (!isEngineScope(scope)) {
      throw new Error(`This engine has no scope ${JSON.stringify(scope)}.`);
    }
    known.push(scope);
  }
  return { name: trimmed, scopes: known };
}
