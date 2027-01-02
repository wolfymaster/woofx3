import { afterEach, describe, expect, test } from "bun:test";
import type { Woofx3EngineApi } from "@woofx3/api";
import { type EngineScope, parseApiKey } from "@woofx3/api/api-keys";
import { type ApiGatewayContract, isAuthenticationRefused, isScopeRefused } from "@woofx3/api/rpc";
import type { SharedLogger } from "@woofx3/common/logging";
import { newWebSocketRpcSession } from "capnweb";
import { Api } from "../src/api";
import { ApiSession, RPC_METHODS } from "../src/api-session";
import { ClientAuth, DEFAULT_AUTH_CACHE_TTL_MS } from "../src/auth";
import { ClientRevoker, ClientSessions, SessionLease } from "../src/client-sessions";
import { EngineEventStream } from "../src/engine-event-stream";
import { ApiGateway } from "../src/gateway";
import type { ConnectionInfo } from "../src/gateway-connection";
import { createHttpServer } from "../src/http";
import { EGRESS_ACTION_SCOPES, METHOD_SCOPES } from "../src/method-scopes";
import { resolveRegistrationPolicy } from "../src/registration";
import { DEFAULT_WEBHOOK_CLIENT_CONFIG, WebhookClient } from "../src/webhook-client";

const CONNECTION: ConnectionInfo = { origin: null, remoteAddress: "127.0.0.1", close: null, onEnd() {} };
const DASHBOARD = { clientId: "11111111-1111-4111-8111-111111111111", clientSecret: "d".repeat(64) };

interface StoredClient {
  id: string;
  clientId: string;
  clientSecret: string;
  description: string;
  kind: string;
  origin: string;
  scopes: string[];
  callbackUrl: string;
  createdAt: { seconds: bigint; nanos: number };
  lastAuthenticatedAt: { seconds: bigint; nanos: number };
}

/** An engine over an in-memory clients table holding the dashboard, wired as application.ts wires it. */
function engine() {
  const logged: string[] = [];
  const record = (...args: unknown[]) => void logged.push(JSON.stringify(args));
  const logger = { debug: record, info: record, warn: record, error: record } as unknown as SharedLogger;
  const clients = new Map<string, StoredClient>();
  const store = (client: Partial<StoredClient> & Pick<StoredClient, "clientId" | "clientSecret" | "kind">) => {
    const row: StoredClient = {
      id: String(clients.size + 1),
      description: "",
      origin: "",
      scopes: [],
      callbackUrl: "",
      createdAt: { seconds: BigInt(1_700_000_000 + clients.size), nanos: 0 },
      lastAuthenticatedAt: { seconds: 0n, nanos: 0 },
      ...client,
    };
    clients.set(row.clientId, row);
    return row;
  };
  store({ ...DASHBOARD, kind: "CLIENT_KIND_REGISTERED", description: "dashboard" });
  const withoutSecret = ({ clientSecret: _, ...client }: StoredClient) => ({ ...client, clientSecret: "" });
  const db = {
    async validateClient(clientId: string, clientSecret: string) {
      const found = clients.get(clientId);
      return found?.clientSecret === clientSecret
        ? { status: { code: "OK" }, client: withoutSecret(found) }
        : { status: { code: "NOT_FOUND" } };
    },
    async recordClientAuthentication(clientId: string) {
      const found = clients.get(clientId);
      if (found) {
        found.lastAuthenticatedAt = { seconds: 1_800_000_000n, nanos: 0 };
      }
    },
    async createClient(request: { description: string; kind: string; scopes: string[] }) {
      const n = clients.size + 1;
      const client = store({
        ...request,
        clientId: `${String(n).repeat(8)}-aaaa-4aaa-8aaa-aaaaaaaaaaaa`,
        clientSecret: String(n).repeat(64),
      });
      return { status: { code: "OK" }, client };
    },
    async getSetting() {
      return null;
    },
    async listClients() {
      return { clients: [...clients.values()].reverse().map(withoutSecret) };
    },
    async getClientByClientID(clientId: string) {
      const found = clients.get(clientId);
      // As the generated client decodes an answer without a client.
      const absent = { id: "", clientId: "", kind: "CLIENT_KIND_UNSPECIFIED", scopes: [] };
      return found ? { client: withoutSecret(found) } : { status: { code: "NOT_FOUND" }, client: absent };
    },
    async deleteClient(id: string) {
      for (const client of clients.values()) {
        if (client.id === id) {
          clients.delete(client.clientId);
        }
      }
      return { code: "OK" };
    },
  };
  const api = new Api({
    db: db as never,
    nats: null,
    functions: null,
    barkloaderUrl: "http://b",
    barkloaderKey: "test-barkloader-key-0123456789abcdef",
    sceneManagerUrl: "http://scene.test",
    apiUrl: "http://api.test",
    logger,
  });
  const auth = new ClientAuth(db as never, logger, { ttlMs: DEFAULT_AUTH_CACHE_TTL_MS });
  const sessions = new ClientSessions(logger);
  const stream = new EngineEventStream(logger);
  const webhooks = new WebhookClient(db as never, logger, stream, DEFAULT_WEBHOOK_CLIENT_CONFIG, {
    ship() {},
  } as never);
  api.setWebhookClient(webhooks);
  api.setClientRevocation(new ClientRevoker(auth, sessions, stream, webhooks, api, { withdrawApprovals() {} }));
  const gateway = new ApiGateway(api, auth, db as never, logger, resolveRegistrationPolicy({}), sessions, null);
  const signIn = async (clientId: string, clientSecret: string) =>
    (await gateway.authenticate(clientId, clientSecret, CONNECTION)) as unknown as Woofx3EngineApi;
  return {
    logger,
    logged,
    clients,
    store,
    gateway,
    signIn,
    dashboard: () => signIn(DASHBOARD.clientId, DASHBOARD.clientSecret),
    async signInWithKey(apiKey: string) {
      const parsed = parseApiKey(apiKey);
      if (!parsed.ok) {
        throw new Error(parsed.error);
      }
      return signIn(parsed.value.clientId, parsed.value.clientSecret);
    },
  };
}

async function rejectionOf(promise: Promise<unknown>): Promise<Error> {
  return promise.then(
    () => {
      throw new Error("expected a rejection");
    },
    (err: unknown) => err as Error
  );
}

/** A session over an Api that answers every call with its name. */
function sessionWith(scopes: EngineScope[] | null) {
  const api = new Proxy({}, { get: (_, prop: string) => async () => prop });
  const session = new ApiSession(api as never, "c1", new SessionLease(() => {}), scopes);
  return session as unknown as Record<string, (...args: unknown[]) => Promise<unknown>>;
}

describe("the scope check", () => {
  test("lets a key call exactly the methods its scope covers", async () => {
    const session = sessionWith(["stream:read"]);
    for (const method of RPC_METHODS) {
      const needed = METHOD_SCOPES[method];
      if (needed === null || needed === "stream:read") {
        expect(await session[method]()).toBe(method);
        continue;
      }
      const err = await rejectionOf(session[method]());
      expect(isScopeRefused(err)).toBe(true);
      expect(err.message).toBe(`ScopeRefused: ${method} requires the scope ${needed}`);
    }
  });

  test("lets a client without scopes call every method", async () => {
    const session = sessionWith(null);
    for (const method of RPC_METHODS) {
      expect(await session[method]()).toBe(method);
    }
  });

  test("only ping needs no scope", () => {
    expect(RPC_METHODS.filter((method) => METHOD_SCOPES[method] === null)).toEqual(["ping"]);
  });

  test("a key that may post to chat may not moderate it through sendToPlatforms", async () => {
    const poster = sessionWith(["stream:control"]);
    const moderator = sessionWith(["stream:control", "chat:moderate"]);
    for (const [action, scope] of Object.entries(EGRESS_ACTION_SCOPES)) {
      expect(await moderator.sendToPlatforms({ action })).toBe("sendToPlatforms");
      if (scope === "stream:control") {
        expect(await poster.sendToPlatforms({ action })).toBe("sendToPlatforms");
      } else {
        const err = await rejectionOf(poster.sendToPlatforms({ action }));
        expect(err.message).toBe(`ScopeRefused: sendToPlatforms ${action} requires the scope chat:moderate`);
      }
    }
  });
});

describe("createApiKey", () => {
  test("answers with a key that authenticates with its scopes only", async () => {
    const e = engine();
    const created = await (await e.dashboard()).createApiKey({
      name: " stream deck ",
      scopes: ["engine:read", "engine:read", "stream:control"],
    });

    expect(created).toMatchObject({ name: "stream deck", scopes: ["engine:read", "stream:control"] });
    const key = await e.signInWithKey(created.apiKey);
    expect((await key.getEngineCapabilities()).capabilities).toContain("clients.apiKeys");
    expect(isScopeRefused(await rejectionOf(key.listApiKeys()))).toBe(true);
  });

  test("refuses a key any scope it does not have itself", async () => {
    const e = engine();
    const admin = await (await e.dashboard()).createApiKey({ name: "admin", scopes: ["clients:admin", "stream:read"] });
    const session = await e.signInWithKey(admin.apiKey);

    expect((await session.createApiKey({ name: "same", scopes: ["stream:read"] })).scopes).toEqual(["stream:read"]);
    const before = e.clients.size;
    const err = await rejectionOf(session.createApiKey({ name: "more", scopes: ["stream:read", "modules:write"] }));

    expect(isScopeRefused(err)).toBe(true);
    expect(err.message).toEndWith("requires the scope modules:write");
    expect(e.clients.size).toBe(before);
  });

  test.each([
    ["nothing", undefined],
    ["no name", { scopes: ["stream:read"] }],
    ["a blank name", { name: "  ", scopes: ["stream:read"] }],
    ["a long name", { name: "x".repeat(101), scopes: ["stream:read"] }],
    ["no scopes", { name: "x" }],
    ["empty scopes", { name: "x", scopes: [] }],
    ["an unknown scope", { name: "x", scopes: ["stream:read", "stream:everything"] }],
    ["a scope that is not a string", { name: "x", scopes: [null] }],
  ])("refuses %s", async (_, request) => {
    const e = engine();
    await rejectionOf((await e.dashboard()).createApiKey(request as never));
    expect(e.clients.size).toBe(1);
  });
});

describe("authenticating an API key", () => {
  test.each([
    ["no scopes", []],
    ["scopes left out", undefined],
    ["a scope this build does not know", ["stream:read", "future:scope"]],
  ])("is refused with %s", async (_, scopes) => {
    const e = engine();
    const secret = "e".repeat(64);
    e.store({ clientId: "broken", clientSecret: secret, kind: "CLIENT_KIND_API_KEY", scopes: scopes as never });

    expect(isAuthenticationRefused(await rejectionOf(e.signIn("broken", secret)))).toBe(true);
    expect(e.logged.join("\n")).toContain("without usable scopes");
    expect(e.logged.join("\n")).not.toContain(secret);
  });

  test("keeps its scopes when the check is answered from the cache", async () => {
    const e = engine();
    const { apiKey } = await (await e.dashboard()).createApiKey({ name: "x", scopes: ["stream:read"] });
    await e.signInWithKey(apiKey);

    const cached = await e.signInWithKey(apiKey);
    expect(isScopeRefused(await rejectionOf(cached.getEngineInfo()))).toBe(true);
  });
});

describe("listApiKeys", () => {
  test("lists only keys, oldest first, with their last use and no secret", async () => {
    const e = engine();
    const dashboard = await e.dashboard();
    const used = await dashboard.createApiKey({ name: "used", scopes: ["stream:read"] });
    const unused = await dashboard.createApiKey({ name: "unused", scopes: ["files:read"] });
    await e.signInWithKey(used.apiKey);

    const listed = await dashboard.listApiKeys();

    expect(listed).toEqual([
      {
        clientId: used.clientId,
        name: "used",
        scopes: ["stream:read"],
        createdAt: used.createdAt,
        lastUsedAt: "2027-01-15T08:00:00.000Z",
      },
      {
        clientId: unused.clientId,
        name: "unused",
        scopes: ["files:read"],
        createdAt: unused.createdAt,
        lastUsedAt: null,
      },
    ]);
  });
});

describe("revokeApiKey", () => {
  let server: ReturnType<typeof createHttpServer> | null = null;
  afterEach(() => {
    server?.stop(true);
    server = null;
  });

  test("ends the key's live session and refuses it afterwards", async () => {
    const e = engine();
    const dashboard = await e.dashboard();
    const { apiKey, clientId } = await dashboard.createApiKey({ name: "x", scopes: ["engine:read"] });
    const { clientSecret } = e.clients.get(clientId) as StoredClient;
    server = createHttpServer({
      port: 0,
      hostname: "127.0.0.1",
      readiness: async () => ({}) as never,
      health: () => ({}) as never,
      logger: e.logger,
      gateway: e.gateway,
      requestGuard: { allowedHosts: null, allowedOrigins: null, listedOrigins: null },
      onProcessingCallback: async () => {},
      barkloaderWebhookSecret: null,
    });
    const socket = new WebSocket(`ws://127.0.0.1:${server.port}/api`);
    const closed = new Promise<number>((resolve) => {
      socket.addEventListener("close", (event) => resolve(event.code));
    });
    const live = newWebSocketRpcSession<ApiGatewayContract>(socket).authenticate(
      clientId,
      clientSecret
    ) as unknown as Woofx3EngineApi;
    expect((await live.getEngineInfo()).version).toBeString();
    const held = await e.signInWithKey(apiKey);

    expect(await dashboard.revokeApiKey(clientId)).toEqual({ revoked: true });

    expect(await closed).toBe(4401);
    expect(isAuthenticationRefused(await rejectionOf(held.getEngineInfo()))).toBe(true);
    expect(isAuthenticationRefused(await rejectionOf(e.signInWithKey(apiKey)))).toBe(true);
    expect(await dashboard.revokeApiKey(clientId)).toEqual({ revoked: false });
    expect(e.logged.join("\n")).toContain("API key revoked");
    expect(e.logged.join("\n")).not.toContain(clientSecret);
  });

  test("deleteClient answers for a client that is already gone too", async () => {
    const e = engine();
    const missing = "22222222-2222-4222-8222-222222222222";
    expect(await (await e.dashboard()).deleteClient(missing)).toEqual({ success: false, message: "Client not found" });
  });

  test("never deletes a client that is not an API key", async () => {
    const e = engine();
    const err = await rejectionOf((await e.dashboard()).revokeApiKey(DASHBOARD.clientId));

    expect(err.message).toContain("is not an API key");
    expect(e.clients.has(DASHBOARD.clientId)).toBe(true);
  });
});
