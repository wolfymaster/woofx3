/**
 * API keys: clients of an engine that may call only what their scopes allow.
 * See docs/services/api/api-keys.md. Gated on the `clients.apiKeys`
 * capability.
 */

/**
 * What an API key may do. Every engine method but `ping` needs exactly one of
 * these. A client that is not an API key has them all.
 */
export const ENGINE_SCOPES = {
  /** Read what the engine is: version, capabilities, statistics, which accounts are linked. */
  ENGINE_READ: "engine:read",
  /** Change how the engine runs: storage, platform links, relay, analytics, config import and export. */
  ENGINE_ADMIN: "engine:admin",
  /** Create and revoke API keys, delete clients, approve browser pairings and device logins. */
  CLIENTS_ADMIN: "clients:admin",
  /** Read and export the engine's logs. */
  LOGS_READ: "logs:read",
  /** Read installed modules, their settings and resources, and the marketplace catalog. */
  MODULES_READ: "modules:read",
  /** Install, configure and uninstall modules, and change their resources. */
  MODULES_WRITE: "modules:write",
  /** Read workflows, their runs, commands, groups, triggers and actions. */
  AUTOMATION_READ: "automation:read",
  /** Change workflows, commands and groups. */
  AUTOMATION_WRITE: "automation:write",
  /** Read scenes, alert compositions and widgets. */
  SCENES_READ: "scenes:read",
  /** Change scenes and alert compositions, and read and manage overlay tokens. */
  SCENES_WRITE: "scenes:write",
  /** Read uploaded files and folders. */
  FILES_READ: "files:read",
  /** Upload, change and delete files and folders. */
  FILES_WRITE: "files:write",
  /** Read database records, dashboard settings and viewers. */
  DATA_READ: "data:read",
  /** Change database records, dashboard settings and viewers. */
  DATA_WRITE: "data:write",
  /** Read the stream, its sessions, events, alerts and chatters, and subscribe to events. */
  STREAM_READ: "stream:read",
  /** Act on the live stream: run workflows and actions, control alerts, send chat, change the title. */
  STREAM_CONTROL: "stream:control",
  /** Moderate chat: bans, blocked terms, chat settings, pins and the moderation config. */
  CHAT_MODERATE: "chat:moderate",
} as const;

export type EngineScope = (typeof ENGINE_SCOPES)[keyof typeof ENGINE_SCOPES];

const KNOWN_SCOPES: ReadonlySet<unknown> = new Set(Object.values(ENGINE_SCOPES));

export function isEngineScope(value: unknown): value is EngineScope {
  return KNOWN_SCOPES.has(value);
}

/** The longest name an API key may have, in characters. */
export const API_KEY_NAME_MAX_LENGTH = 100;

export interface CreateApiKeyRequest {
  /** What people see in the list of keys. 1 to `API_KEY_NAME_MAX_LENGTH` characters once trimmed. */
  name: string;
  /** At least one, and only scopes the caller has itself. */
  scopes: EngineScope[];
}

export interface CreatedApiKey {
  clientId: string;
  name: string;
  scopes: EngineScope[];
  /** ISO 8601. */
  createdAt: string;
  /** The key as `formatApiKey` writes it. Given only here: the engine keeps a hash. */
  apiKey: string;
}

export interface ApiKeySummary {
  clientId: string;
  name: string;
  /** `string[]`, not `EngineScope[]`: a newer engine may have scopes this contract does not declare. */
  scopes: string[];
  /** ISO 8601. */
  createdAt: string;
  /**
   * ISO 8601, or null for a key never used. The engine rechecks a key at most
   * once per authentication cache period (a minute by default), so this can
   * lag by that much.
   */
  lastUsedAt: string | null;
}

export interface RevokeApiKeyResult {
  /** False when there was no such key, as when it was already revoked. */
  revoked: boolean;
}

/** The client id and secret an API key stands for, as the gateway's `authenticate` takes them. */
export interface ApiKeyCredentials {
  clientId: string;
  clientSecret: string;
}

export type ParseApiKeyResult = { ok: true; value: ApiKeyCredentials } | { ok: false; error: string };

const API_KEY = /^wx3_([0-9a-f]{8})([0-9a-f]{4})([0-9a-f]{4})([0-9a-f]{4})([0-9a-f]{12})_([0-9a-f]{64})$/;

/**
 * Client credentials as the one string people copy: `wx3_`, the client id
 * without hyphens, `_`, the secret. Throws, without quoting them, on
 * credentials an engine never issues, which `parseApiKey` could not read back.
 */
export function formatApiKey(clientId: string, clientSecret: string): string {
  const key = `wx3_${clientId.replaceAll("-", "")}_${clientSecret}`;
  const parsed = parseApiKey(key);
  if (!parsed.ok || parsed.value.clientId !== clientId) {
    throw new Error("formatApiKey: not a client id and secret issued by an engine");
  }
  return key;
}

/** The credentials in an API key. The error never quotes the input, which may hold a secret. */
export function parseApiKey(key: string): ParseApiKeyResult {
  const match = API_KEY.exec(key);
  if (match === null) {
    return { ok: false, error: "not an API key: expected wx3_, 32 hex digits, _ and 64 hex digits, in lower case" };
  }
  return { ok: true, value: { clientId: match.slice(1, 6).join("-"), clientSecret: match[6] as string } };
}
