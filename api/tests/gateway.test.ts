import { describe, expect, it, mock } from "bun:test";
import {
  type ApiGatewayContract,
  AUTHENTICATION_REFUSED,
  isAuthenticationRefused,
  isRegistrationRefused,
} from "@woofx3/api/rpc";
import { newMessagePortRpcSession } from "capnweb";
import { Api } from "../src/api";
import { ApiSession } from "../src/api-session";
import { ClientAuth, DEFAULT_AUTH_CACHE_TTL_MS } from "../src/auth";
import { ClientSessions } from "../src/client-sessions";
import { EngineEventStream } from "../src/engine-event-stream";
import { ApiGateway, AuthenticationRefused, AuthUnavailable } from "../src/gateway";
import { type ConnectionInfo, GatewayConnection } from "../src/gateway-connection";
import { DEFAULT_WEBHOOK_CLIENT_CONFIG, WebhookClient } from "../src/webhook-client";

/** For clients without an events target, which never reach the shipper. */
const NO_SHIPPER = {
  ship: () => {
    throw new Error("no client in this test has an events target");
  },
};

const OPEN = { mode: "open", token: null } as const;

const BATCH: ConnectionInfo = { origin: null, remoteAddress: "127.0.0.1", close: null, onEnd() {} };

function fakeLogger() {
  return {
    debug: mock(() => {}),
    info: mock(() => {}),
    warn: mock(() => {}),
    error: mock(() => {}),
  } as any;
}

function newApi(
  db: ConstructorParameters<typeof Api>[0]["db"],
  logger: ConstructorParameters<typeof Api>[0]["logger"]
) {
  return new Api({
    db,
    nats: null,
    functions: null,
    barkloaderUrl: "http://b",
    barkloaderKey: "test-barkloader-key-0123456789abcdef",
    sceneManagerUrl: "http://scene.test",
    apiUrl: "http://api.test",
    logger,
  });
}

describe("ApiGateway.registerClient", () => {
  it("creates a client with the callback and returns its credentials", async () => {
    const createClient = mock(async () => ({ client: { clientId: "c1", clientSecret: "s1" } }));
    const listClients = mock(async () => ({
      clients: [{ clientId: "c1", description: "test-ui", callbackUrl: "https://cb.example", callbackToken: "tok" }],
    }));
    const db = { createClient, listClients } as any;
    const logger = fakeLogger();
    const api = newApi(db, logger);
    const webhook = new WebhookClient(
      db,
      logger,
      new EngineEventStream(logger),
      DEFAULT_WEBHOOK_CLIENT_CONFIG,
      NO_SHIPPER
    );
    api.setWebhookClient(webhook);
    const auth = {
      validate: mock(async () => ({ kind: "accepted", description: "test-ui", boundOrigin: null })),
    } as any;
    const gateway = new ApiGateway(api, auth, db, logger, OPEN, new ClientSessions(logger), null);
    gateway.setWebhookClient(webhook);

    const res = await gateway.registerClient("test-ui", {
      callbackUrl: "https://cb.example",
      callbackToken: "tok",
    });

    expect(res).toEqual({ clientId: "c1", clientSecret: "s1" });
    expect(createClient).toHaveBeenCalledWith({
      description: "test-ui",
      callbackUrl: "https://cb.example",
      callbackToken: "tok",
      kind: "CLIENT_KIND_REGISTERED",
      origin: "",
      eventsUrl: "",
      eventsToken: "",
      scopes: [],
    });
    // The new callback is picked up without a restart.
    expect(listClients).toHaveBeenCalledTimes(1);
  });

  it("does not refresh callbacks for a client registered without one", async () => {
    const listClients = mock(async () => ({ clients: [] }));
    const db = {
      createClient: mock(async () => ({ client: { clientId: "c2", clientSecret: "s2" } })),
      listClients,
    } as any;
    const logger = fakeLogger();
    const api = newApi(db, logger);
    const webhook = new WebhookClient(
      db,
      logger,
      new EngineEventStream(logger),
      DEFAULT_WEBHOOK_CLIENT_CONFIG,
      NO_SHIPPER
    );
    api.setWebhookClient(webhook);
    const gateway = new ApiGateway(
      api,
      { validate: mock(async () => ({ kind: "accepted", description: "test-ui", boundOrigin: null })) } as any,
      db,
      logger,
      OPEN,
      new ClientSessions(logger),
      null
    );
    gateway.setWebhookClient(webhook);

    const res = await gateway.registerClient("test", {});

    expect(res).toEqual({ clientId: "c2", clientSecret: "s2" });
    expect(listClients).not.toHaveBeenCalled();
  });

  it("stores an events target given at registration and picks it up at once", async () => {
    const createClient = mock(async () => ({ client: { clientId: "c3", clientSecret: "s3" } }));
    const listClients = mock(async () => ({ clients: [] }));
    const db = { createClient, listClients } as any;
    const logger = fakeLogger();
    const api = newApi(db, logger);
    const webhook = new WebhookClient(
      db,
      logger,
      new EngineEventStream(logger),
      DEFAULT_WEBHOOK_CLIENT_CONFIG,
      NO_SHIPPER
    );
    const gateway = new ApiGateway(api, {} as any, db, logger, OPEN, new ClientSessions(logger), null);
    gateway.setWebhookClient(webhook);

    await gateway.registerClient("test-ui", {
      callbackUrl: "https://cb.example",
      callbackToken: "tok",
      eventsUrl: "https://queue.example/v1/engine-events",
      eventsToken: "events-token",
    });

    expect(createClient).toHaveBeenCalledWith(
      expect.objectContaining({ eventsUrl: "https://queue.example/v1/engine-events", eventsToken: "events-token" })
    );
    expect(listClients).toHaveBeenCalledTimes(1);
  });

  const refusedTargets: [string, Record<string, string>, string][] = [
    ["a URL without a token", { eventsUrl: "https://queue.example" }, "must be given together"],
    ["a token without a URL", { eventsToken: "events-token" }, "must be given together"],
    [
      "a plain http URL to another host",
      { eventsUrl: "http://queue.example", eventsToken: "events-token" },
      "The events URL is refused",
    ],
  ];
  for (const [name, options, message] of refusedTargets) {
    it(`refuses ${name} without creating a client`, async () => {
      const createClient = mock(async () => ({ client: { clientId: "c4", clientSecret: "s4" } }));
      const db = { createClient, listClients: mock(async () => ({ clients: [] })) } as any;
      const logger = fakeLogger();
      const gateway = new ApiGateway(newApi(db, logger), {} as any, db, logger, OPEN, new ClientSessions(logger), null);

      const error = await gateway.registerClient("test-ui", options).then(
        () => null,
        (err: unknown) => err
      );

      expect(isRegistrationRefused(error)).toBe(true);
      expect(String(error)).toContain(message);
      expect(createClient).not.toHaveBeenCalled();
    });
  }

  it("fails when db-proxy returns no client", async () => {
    const db = { createClient: mock(async () => ({})) } as any;
    const logger = fakeLogger();
    const gateway = new ApiGateway(
      newApi(db, logger),
      { validate: mock(async () => ({ kind: "accepted", description: "test-ui", boundOrigin: null })) } as any,
      db,
      logger,
      OPEN,
      new ClientSessions(logger),
      null
    );

    await expect(gateway.registerClient("test", {})).rejects.toThrow("Failed to create client");
  });
});

/** What `promise` rejected with, or null when it resolved. */
async function rejectionOf(promise: Promise<unknown>): Promise<unknown> {
  return promise.then(
    () => null,
    (err: unknown) => err
  );
}

describe("ApiGateway.authenticate", () => {
  /** A gateway over the real ClientAuth, whose db-proxy answers `validateClient` with `answer`. */
  function gatewayOver(answer: () => Promise<unknown>) {
    const db = { validateClient: mock(answer) } as any;
    const logger = fakeLogger();
    return new ApiGateway(
      newApi(db, logger),
      new ClientAuth(db, logger, { ttlMs: DEFAULT_AUTH_CACHE_TTL_MS }),
      db,
      logger,
      OPEN,
      new ClientSessions(logger),
      null
    );
  }
  const ACCEPTED = async () => ({
    status: { code: "OK" },
    client: { description: "test-ui", kind: "CLIENT_KIND_REGISTERED", origin: "" },
  });
  const NOT_FOUND = async () => ({ status: { code: "NOT_FOUND", message: "Invalid credentials" } });

  it("returns a session for accepted credentials", async () => {
    const session = await gatewayOver(ACCEPTED).authenticate("c1", "s1", BATCH);

    expect(session).toBeInstanceOf(ApiSession);
  });

  it("rejects credentials db-proxy does not know with a named refusal", async () => {
    const err = await rejectionOf(gatewayOver(NOT_FOUND).authenticate("c1", "wrong", BATCH));

    expect(err).toBeInstanceOf(AuthenticationRefused);
    expect((err as Error).name).toBe(AUTHENTICATION_REFUSED);
    expect(isAuthenticationRefused(err)).toBe(true);
  });

  it("does not report a db-proxy failure as a refusal", async () => {
    const err = await rejectionOf(
      gatewayOver(async () => {
        throw new Error("fetch failed");
      }).authenticate("c1", "s1", BATCH)
    );

    expect(err).toBeInstanceOf(AuthUnavailable);
    expect(isAuthenticationRefused(err)).toBe(false);
    // The cause stays in the engine's log; the caller only learns to retry.
    expect((err as Error).message).not.toContain("fetch failed");
  });

  it("does not report a db-proxy answer without a verdict as a refusal", async () => {
    const err = await rejectionOf(
      gatewayOver(async () => ({ status: { code: "INTERNAL", message: "database is locked" } })).authenticate(
        "c1",
        "s1",
        BATCH
      )
    );

    expect(err).toBeInstanceOf(AuthUnavailable);
    expect(isAuthenticationRefused(err)).toBe(false);
  });

  it("keeps the refusal recognisable across a capnweb session", async () => {
    const channel = new MessageChannel();
    const server = newMessagePortRpcSession(channel.port1, new GatewayConnection(gatewayOver(NOT_FOUND), BATCH));
    const client = newMessagePortRpcSession<ApiGatewayContract>(channel.port2);
    try {
      const err = await rejectionOf(client.authenticate("c1", "wrong"));

      // capnweb rebuilds the error as a plain Error, so only the message carries the refusal.
      expect(err).toBeInstanceOf(Error);
      expect(isAuthenticationRefused(err)).toBe(true);
    } finally {
      client[Symbol.dispose]();
      server[Symbol.dispose]();
      channel.port1.close();
      channel.port2.close();
    }
  });
});
