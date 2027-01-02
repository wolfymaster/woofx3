import { describe, expect, test } from "bun:test";
import { type CreateApiKeyRequest, ENGINE_SCOPES, formatApiKey } from "@woofx3/api/api-keys";
import {
  type ClaimPairingResponse,
  newPairingVerifier,
  normalizePairingCode,
  PAIRING_CODE_ALPHABET,
  pairingVerifierHash,
  type StartPairingResponse,
} from "@woofx3/api/pairing";
import type { ClientPairingStartedEvent } from "@woofx3/api/webhooks";
import type { SharedLogger } from "@woofx3/common/logging";
import {
  admitPairingOrigin,
  announcePairing,
  type CreatePairedClient,
  type PairingApprover,
  PairingRegistry,
} from "../src/pairing";
import { DEFAULT_PAIRING_CONFIG, type PairingConfig, validatePairingConfig } from "../src/pairing-config";

const ORIGIN = "http://localhost:5173";
const OTHER = "https://other.example";
/** A registered client, which may approve anything. */
const DESKTOP: PairingApprover = { clientId: "desktop", scopes: null };
const API_KEY = formatApiKey("11111111-1111-4111-8111-111111111111", "a".repeat(64));

/** A logger that keeps every line, for asserting what is logged. */
function recordingLogger() {
  const lines: { level: string; message: string; fields: Record<string, unknown> }[] = [];
  const at =
    (level: string) =>
    (message: string, fields: Record<string, unknown> = {}) => {
      lines.push({ level, message, fields });
    };
  const logger = { debug: at("debug"), info: at("info"), warn: at("warn"), error: at("error") };
  return { logger: logger as unknown as SharedLogger, lines };
}

/**
 * A registry on a clock the test moves, with db-proxy's client creation
 * recorded. Every origin counts as listed unless `listed` says otherwise, and
 * loopback origins pair unlisted, as on a desktop engine, unless
 * `loopbackPairsUnlisted` is false.
 */
function registry(
  overrides: Partial<PairingConfig> = {},
  create?: CreatePairedClient,
  listed: (origin: string) => boolean = () => true,
  loopbackPairsUnlisted = true,
  offersBrowserPairing = true
) {
  let now = Date.UTC(2026, 9, 23, 12, 0, 0);
  let ids = 0;
  const created: { description: string; origin: string }[] = [];
  const createdKeys: CreateApiKeyRequest[] = [];
  const events: ClientPairingStartedEvent[] = [];
  const { logger, lines } = recordingLogger();
  const pairings = new PairingRegistry({
    config: { ...DEFAULT_PAIRING_CONFIG, ...overrides },
    logger,
    offersBrowserPairing,
    createPairedClient:
      create ??
      (async (request) => {
        created.push(request);
        return { clientId: `client-${created.length}`, clientSecret: `secret-${created.length}` };
      }),
    createApiKey: async (request) => {
      createdKeys.push(request);
      return { ...request, clientId: "key-client", createdAt: "2026-10-23T12:00:00.000Z", apiKey: API_KEY };
    },
    emit: (event) => events.push(event),
    isListedOrigin: listed,
    loopbackPairsUnlisted,
    now: () => now,
    newId: () => `pairing-${++ids}`,
  });
  return {
    pairings,
    created,
    createdKeys,
    events,
    lines,
    advance(ms: number) {
      now += ms;
    },
  };
}

let peers = 0;

/** A peer address no other start in the run used, so the per-address limit stays out of the way. */
function freshPeer(): string {
  peers++;
  return `198.51.${Math.floor(peers / 250)}.${peers % 250}`;
}

/** A browser's side of one pairing: its verifier, and its start from `peer`. */
async function startFrom(
  pairings: PairingRegistry,
  origin: string | null = ORIGIN,
  description = "Chrome on Windows",
  peer: string | null = freshPeer()
) {
  const verifier = newPairingVerifier();
  const response = await pairings.start(
    { description, verifierHash: await pairingVerifierHash(verifier) },
    origin,
    peer
  );
  return { verifier, response };
}

function started(response: StartPairingResponse) {
  if (!response.ok) {
    throw new Error(`pairing did not start: ${response.code}`);
  }
  return response.pairing;
}

describe("admitPairingOrigin", () => {
  const LISTED = new Set(["https://app.example.com"]);
  const listed = (origin: string) => LISTED.has(origin);

  test.each([
    ["a page on this computer", "http://localhost:5173", "http://localhost:5173"],
    ["a page on 127.0.0.1", "http://127.0.0.1:8080", "http://127.0.0.1:8080"],
    ["a page on [::1]", "http://[::1]:3000", "http://[::1]:3000"],
    ["https on this computer", "https://localhost:8443", "https://localhost:8443"],
    ["a listed https origin", "https://app.example.com", "https://app.example.com"],
    ["a listed origin written differently", "HTTPS://App.Example.com:443", "https://app.example.com"],
  ])("admits %s", (_, origin, expected) => {
    expect(admitPairingOrigin(origin, listed, true)).toEqual({ ok: true, origin: expected });
  });

  test.each([
    ["no Origin", null, "no Origin"],
    ["the opaque origin", "null", "cannot pair"],
    ["an https origin nobody listed", "https://hosted.example", "WOOFX3_ALLOWED_ORIGINS"],
    ["plain http on another host", "http://192.168.1.20:5173", "in clear"],
    ["plain http on a listed name", "http://app.example.com", "in clear"],
    ["the desktop window", "tauri://localhost", "registers rather than pairs"],
    ["the desktop window on Windows", "http://tauri.localhost", "registers rather than pairs"],
    ["the desktop window on Windows over https", "https://tauri.localhost", "registers rather than pairs"],
    ["a file page", "file:///home/me/index.html", "cannot pair"],
    ["not a URL", "localhost:5173", "cannot pair"],
  ])("refuses %s, saying why", (_, origin, reason) => {
    const admission = admitPairingOrigin(origin, listed, true);
    expect(admission.ok).toBe(false);
    expect(admission.ok ? "" : admission.error).toContain(reason);
  });

  test("on a desktop engine, refuses every origin but loopback when no list is set", () => {
    expect(admitPairingOrigin("https://app.example.com", () => false, true)).toMatchObject({ ok: false });
    expect(admitPairingOrigin("http://localhost:5173", () => false, true)).toMatchObject({ ok: true });
  });

  test.each([
    ["http://localhost:5173"],
    ["http://127.0.0.1:8080"],
    ["https://[::1]:8443"],
  ])("on any other engine, refuses an unlisted loopback origin (%s), which names the browser's machine", (origin) => {
    const admission = admitPairingOrigin(origin, () => false, false);
    expect(admission.ok).toBe(false);
    expect(admission.ok ? "" : admission.error).toContain("WOOFX3_ALLOWED_ORIGINS");
  });

  test("on any other engine, admits a listed loopback origin, http included", () => {
    const listedLoopback = (origin: string) => origin === "http://localhost:5173";
    expect(admitPairingOrigin("http://localhost:5173", listedLoopback, false)).toEqual({
      ok: true,
      origin: "http://localhost:5173",
    });
    expect(admitPairingOrigin("http://localhost:3000", listedLoopback, false)).toMatchObject({ ok: false });
  });
});

describe("validatePairingConfig", () => {
  test("accepts the defaults", () => {
    expect(validatePairingConfig(DEFAULT_PAIRING_CONFIG)).toEqual(DEFAULT_PAIRING_CONFIG);
  });

  test.each([
    ["a zero limit", { maxPending: 0 }],
    ["a fractional limit", { ttlMs: 1.5 }],
    ["no denials remembered", { maxDeniedRemembered: 0 }],
    ["more per origin than in total", { maxPendingPerOrigin: 6 }],
    ["more starts per origin than in total", { startsPerOriginPerMinute: 21 }],
    ["more starts per address than in total", { startsPerAddressPerMinute: 21 }],
    ["devices able to fill every slot", { maxPendingDevices: 5 }],
    ["devices able to use every start of an address", { deviceStartsPerMinute: 10 }],
  ])("refuses %s", (_, override) => {
    expect(() => validatePairingConfig({ ...DEFAULT_PAIRING_CONFIG, ...override })).toThrow();
  });
});

describe("starting a pairing", () => {
  test("binds it to the origin, gives a code, announces it without the code, and logs the code", async () => {
    const { pairings, events, lines } = registry();

    const pairing = started((await startFrom(pairings, "HTTP://LOCALHOST:5173")).response);

    expect(pairing.pairingId).toBe("pairing-1");
    expect(normalizePairingCode(pairing.userCode)).toBe(pairing.userCode);
    expect([...pairing.userCode].every((char) => PAIRING_CODE_ALPHABET.includes(char))).toBe(true);
    expect(pairing.expiresAt).toBe("2026-10-23T12:10:00.000Z");
    expect(pairing.pollIntervalMs).toBe(5_000);
    expect(events).toEqual([
      {
        type: "client.pairing.started",
        pairingId: "pairing-1",
        kind: "browser",
        origin: ORIGIN,
        description: "Chrome on Windows",
        expiresAt: pairing.expiresAt,
      },
    ]);
    expect(JSON.stringify(events)).not.toContain(pairing.userCode);
    expect(lines.find((line) => line.message === "Pairing started")?.fields.userCode).toBe(pairing.userCode);
  });

  test.each([
    ["an empty description", { description: "  " }],
    ["a description over 64 characters", { description: "x".repeat(65) }],
    ["a control character", { description: "Chrome\u0007" }],
    ["a bidi override", { description: "Chrome \u202Eswodni" }],
    ["a bidi isolate", { description: "Chrome \u2066x\u2069" }],
    ["a zero-width space", { description: "Chr\u200Bome" }],
    ["a malformed verifier hash", { verifierHash: "not-a-hash" }],
    ["no description", { description: undefined }],
  ])("refuses %s", async (_, override) => {
    const { pairings, events } = registry();
    const request = {
      description: "Chrome",
      verifierHash: await pairingVerifierHash(newPairingVerifier()),
      ...override,
    };

    const response = await pairings.start(request as never, ORIGIN, freshPeer());

    expect(response).toMatchObject({ ok: false, code: "invalid_request" });
    expect(events).toEqual([]);
  });

  test("refuses an origin that may not pair", async () => {
    const { pairings } = registry();

    expect((await startFrom(pairings, "http://192.168.1.20:5173")).response).toMatchObject({
      ok: false,
      code: "origin_refused",
    });
  });

  test("on a self-hosted engine, refuses an unlisted localhost page", async () => {
    const { pairings } = registry({}, undefined, () => false, false);

    const refused = (await startFrom(pairings, ORIGIN)).response;

    expect(refused).toMatchObject({ ok: false, code: "origin_refused" });
    expect(refused.ok ? "" : refused.error).toContain("WOOFX3_ALLOWED_ORIGINS");
  });

  test("refuses a hosted web app until the operator lists its origin, and names the setting", async () => {
    const { pairings } = registry({}, undefined, () => false);

    const refused = (await startFrom(pairings, "https://hosted.example")).response;

    expect(refused).toMatchObject({ ok: false, code: "origin_refused" });
    expect(refused.ok ? "" : refused.error).toContain("WOOFX3_ALLOWED_ORIGINS");
    expect((await startFrom(pairings, ORIGIN)).response.ok).toBe(true);
  });

  test("denying a pairing frees its slot at once", async () => {
    const { pairings } = registry();
    const pairingIds: string[] = [];
    for (const origin of ["https://a.example", "https://a.example", "https://b.example", "https://b.example", ORIGIN]) {
      pairingIds.push(started((await startFrom(pairings, origin)).response).pairingId);
    }
    expect((await startFrom(pairings, "https://c.example")).response).toMatchObject({ code: "too_many_pending" });
    expect((await startFrom(pairings, "https://a.example")).response).toMatchObject({ code: "too_many_pending" });

    pairings.decide({ pairingId: pairingIds[0], decision: "deny" }, DESKTOP);

    expect((await startFrom(pairings, "https://a.example")).response.ok).toBe(true);
  });

  test("holds at most two waiting pairings per origin and five in all", async () => {
    const { pairings } = registry();
    const origins = ["https://a.example", "https://b.example", "https://c.example"];

    const results = [];
    for (const origin of [origins[0], origins[0], origins[0], origins[1], origins[1], origins[2], origins[2]]) {
      results.push((await startFrom(pairings, origin)).response);
    }

    expect(results.map((result) => (result.ok ? "ok" : result.code))).toEqual([
      "ok",
      "ok",
      "too_many_pending",
      "ok",
      "ok",
      "ok",
      "too_many_pending",
    ]);
  });

  test("limits starts from one origin per minute, and says when to retry", async () => {
    const { pairings, advance } = registry({ maxPending: 10, maxPendingPerOrigin: 10 });
    for (let i = 0; i < 6; i++) {
      started((await startFrom(pairings)).response);
      advance(1_000);
    }

    const limited = (await startFrom(pairings)).response;
    expect(limited).toMatchObject({ ok: false, code: "rate_limited", retryAfterMs: 54_000 });

    advance(54_000);
    expect((await startFrom(pairings)).response.ok).toBe(true);
  });

  test("limits starts from one peer address per minute, whatever Origin it sends", async () => {
    const { pairings, advance } = registry({ maxPending: 20, maxPendingPerOrigin: 2 });
    for (let i = 0; i < 10; i++) {
      started((await startFrom(pairings, `https://forged-${i}.example`, "x", "203.0.113.7")).response);
    }

    expect((await startFrom(pairings, "https://forged-10.example", "x", "203.0.113.7")).response).toMatchObject({
      ok: false,
      code: "rate_limited",
      retryAfterMs: 60_000,
    });
    expect((await startFrom(pairings, "https://forged-11.example", "x", "203.0.113.8")).response.ok).toBe(true);

    advance(60_000);
    expect((await startFrom(pairings, "https://forged-12.example", "x", "203.0.113.7")).response.ok).toBe(true);
  });

  test("peers the transport could not name share one window", async () => {
    const { pairings } = registry({ maxPending: 20, maxPendingPerOrigin: 2 });
    for (let i = 0; i < 10; i++) {
      started((await startFrom(pairings, `https://unnamed-${i}.example`, "x", null)).response);
    }

    expect((await startFrom(pairings, "https://unnamed-10.example", "x", null)).response).toMatchObject({
      code: "rate_limited",
    });
  });

  test("limits starts from every origin together per minute", async () => {
    const { pairings } = registry({ maxPending: 30, maxPendingPerOrigin: 2 });
    for (let i = 0; i < 20; i++) {
      started((await startFrom(pairings, `https://site-${i}.example`)).response);
    }

    expect((await startFrom(pairings, "https://site-20.example")).response).toMatchObject({
      ok: false,
      code: "rate_limited",
    });
  });

  test("frees a slot when a waiting pairing expires", async () => {
    const { pairings, advance } = registry();
    started((await startFrom(pairings)).response);
    started((await startFrom(pairings)).response);
    expect((await startFrom(pairings)).response).toMatchObject({ code: "too_many_pending" });

    advance(10 * 60_000);

    expect((await startFrom(pairings)).response.ok).toBe(true);
  });

  test("never gives two waiting pairings the same code, whatever the random source draws", async () => {
    let draw = 0;
    // The first two codes drawn are the same; the third differs.
    const streams = [new Uint8Array(8).fill(0), new Uint8Array(8).fill(0), new Uint8Array(8).fill(1)];
    const pairings = new PairingRegistry({
      config: DEFAULT_PAIRING_CONFIG,
      logger: recordingLogger().logger,
      offersBrowserPairing: true,
      createPairedClient: async () => ({ clientId: "c", clientSecret: "s" }),
      createApiKey: async () => {
        throw new Error("no device logs in here");
      },
      emit: () => {},
      isListedOrigin: () => true,
      loopbackPairsUnlisted: true,
      randomBytes: () => streams[Math.min(draw++, streams.length - 1)],
    });

    const first = started((await startFrom(pairings, "https://a.example")).response);
    const second = started((await startFrom(pairings, "https://b.example")).response);

    expect(first.userCode).toBe("BBBBBBBB");
    expect(second.userCode).toBe("CCCCCCCC");
  });

  test("draws only bytes that keep every code character equally likely", async () => {
    const pairings = new PairingRegistry({
      config: DEFAULT_PAIRING_CONFIG,
      logger: recordingLogger().logger,
      offersBrowserPairing: true,
      createPairedClient: async () => ({ clientId: "c", clientSecret: "s" }),
      createApiKey: async () => {
        throw new Error("no device logs in here");
      },
      emit: () => {},
      isListedOrigin: () => true,
      loopbackPairsUnlisted: true,
      // 243 and above would make the first alphabet letters likelier; they are skipped.
      randomBytes: () => new Uint8Array([255, 243, 250, 27, 28, 29, 30, 31]),
    });

    const pairing = started((await startFrom(pairings)).response);

    expect(pairing.userCode).toBe("BCDFGBCD");
  });
});

describe("claiming a pairing", () => {
  test("is pending until approved, then returns the credentials exactly once", async () => {
    const { pairings, created, advance } = registry();
    const { verifier, response } = await startFrom(pairings);
    const pairing = started(response);

    expect(await pairings.claim({ pairingId: pairing.pairingId, verifier }, ORIGIN)).toEqual({ status: "pending" });
    expect(pairings.decide({ pairingId: pairing.pairingId, decision: "approve" }, DESKTOP)).toEqual({ ok: true });
    advance(5_000);

    expect(await pairings.claim({ pairingId: pairing.pairingId, verifier }, ORIGIN)).toEqual({
      status: "approved",
      credentials: { clientId: "client-1", clientSecret: "secret-1" },
    });
    expect(created).toEqual([{ description: "Chrome on Windows", origin: ORIGIN }]);
    advance(5_000);
    expect(await pairings.claim({ pairingId: pairing.pairingId, verifier }, ORIGIN)).toEqual({ status: "not_found" });
  });

  test("a denied pairing is not listed, and an old denial is forgotten past the bound", async () => {
    const { pairings, advance } = registry({ maxDeniedRemembered: 1 });
    const first = await startFrom(pairings);
    const second = await startFrom(pairings);
    const firstId = started(first.response).pairingId;
    const secondId = started(second.response).pairingId;

    pairings.decide({ pairingId: firstId, decision: "deny" }, DESKTOP);
    pairings.decide({ pairingId: secondId, decision: "deny" }, DESKTOP);

    expect(pairings.listPending()).toEqual({ ok: true, pairings: [] });
    expect(await pairings.claim({ pairingId: firstId, verifier: first.verifier }, ORIGIN)).toEqual({
      status: "not_found",
    });
    expect(await pairings.claim({ pairingId: secondId, verifier: second.verifier }, ORIGIN)).toEqual({
      status: "denied",
    });
    advance(5_000);
    expect(await pairings.claim({ pairingId: secondId, verifier: second.verifier }, ORIGIN)).toEqual({
      status: "not_found",
    });
  });

  test("a denial tells only its own browser", async () => {
    const { pairings } = registry();
    const { verifier, response } = await startFrom(pairings);
    const { pairingId } = started(response);
    pairings.decide({ pairingId, decision: "deny" }, DESKTOP);

    expect(await pairings.claim({ pairingId, verifier: newPairingVerifier() }, ORIGIN)).toEqual({
      status: "not_found",
    });
    expect(await pairings.claim({ pairingId, verifier }, OTHER)).toEqual({ status: "not_found" });
    expect(await pairings.claim({ pairingId, verifier }, ORIGIN)).toEqual({ status: "denied" });
  });

  test("answers a denied pairing once, then forgets it", async () => {
    const { pairings, created, advance } = registry();
    const { verifier, response } = await startFrom(pairings);
    const { pairingId } = started(response);

    pairings.decide({ pairingId, decision: "deny" }, DESKTOP);

    expect(await pairings.claim({ pairingId, verifier }, ORIGIN)).toEqual({ status: "denied" });
    advance(5_000);
    expect(await pairings.claim({ pairingId, verifier }, ORIGIN)).toEqual({ status: "not_found" });
    expect(created).toEqual([]);
  });

  test("tells a browser that polls too soon to slow down, by five seconds each time", async () => {
    const { pairings, advance } = registry();
    const { verifier, response } = await startFrom(pairings);
    const { pairingId } = started(response);

    await pairings.claim({ pairingId, verifier }, ORIGIN);
    advance(1_000);
    expect(await pairings.claim({ pairingId, verifier }, ORIGIN)).toEqual({
      status: "slow_down",
      pollIntervalMs: 10_000,
    });
    advance(5_000);
    expect(await pairings.claim({ pairingId, verifier }, ORIGIN)).toEqual({
      status: "slow_down",
      pollIntervalMs: 15_000,
    });
    advance(15_000);
    expect(await pairings.claim({ pairingId, verifier }, ORIGIN)).toEqual({ status: "pending" });
  });

  test("answers a wrong verifier as a pairing that does not exist, and ends it after three from its origin", async () => {
    const { pairings, created } = registry();
    const { verifier, response } = await startFrom(pairings);
    const { pairingId } = started(response);
    pairings.decide({ pairingId, decision: "approve" }, DESKTOP);

    const wrongs: ClaimPairingResponse[] = [
      await pairings.claim({ pairingId, verifier: newPairingVerifier() }, ORIGIN),
      await pairings.claim({ pairingId, verifier: newPairingVerifier() }, ORIGIN),
      await pairings.claim({ pairingId, verifier: "not a verifier" }, ORIGIN),
    ];

    expect(wrongs).toEqual([{ status: "not_found" }, { status: "not_found" }, { status: "not_found" }]);
    expect(await pairings.claim({ pairingId, verifier }, ORIGIN)).toEqual({ status: "not_found" });
    expect(created).toEqual([]);
  });

  test("calls from another origin learn nothing and cannot end someone else's pairing", async () => {
    const { pairings, advance } = registry();
    const { verifier, response } = await startFrom(pairings);
    const { pairingId } = started(response);
    pairings.decide({ pairingId, decision: "approve" }, DESKTOP);

    for (let i = 0; i < 5; i++) {
      expect(await pairings.claim({ pairingId, verifier }, OTHER)).toEqual({ status: "not_found" });
      expect(await pairings.cancel({ pairingId, verifier: newPairingVerifier() }, null)).toEqual({
        ok: false,
        code: "not_found",
      });
    }
    advance(5_000);

    expect(await pairings.claim({ pairingId, verifier }, ORIGIN)).toMatchObject({ status: "approved" });
  });

  test("does not reveal that an unknown caller's pairing expired", async () => {
    const { pairings, advance } = registry();
    const { verifier, response } = await startFrom(pairings);
    const { pairingId } = started(response);
    advance(10 * 60_000);

    expect(await pairings.claim({ pairingId, verifier: newPairingVerifier() }, ORIGIN)).toEqual({
      status: "not_found",
    });
    expect(await pairings.claim({ pairingId, verifier }, ORIGIN)).toEqual({ status: "expired" });
  });

  test("of two claims at once, only one creates a client", async () => {
    let finish: () => void = () => {};
    const creating = new Promise<void>((resolve) => {
      finish = resolve;
    });
    let creates = 0;
    const { pairings, advance } = registry({}, async () => {
      creates++;
      await creating;
      return { clientId: "only", clientSecret: "once" };
    });
    const { verifier, response } = await startFrom(pairings);
    const { pairingId } = started(response);
    pairings.decide({ pairingId, decision: "approve" }, DESKTOP);

    const first = pairings.claim({ pairingId, verifier }, ORIGIN);
    // A poll interval apart, so the second is not merely told to slow down.
    advance(5_000);
    const second = pairings.claim({ pairingId, verifier }, ORIGIN);
    await Bun.sleep(5);
    finish();
    const answers = await Promise.all([first, second]);

    expect(creates).toBe(1);
    expect(answers).toEqual([
      { status: "approved", credentials: { clientId: "only", clientSecret: "once" } },
      { status: "pending" },
    ]);
  });

  test("keeps the pairing approved when db-proxy fails, so the next poll retries", async () => {
    let fail = true;
    const { pairings, advance } = registry({}, async () => {
      if (fail) {
        throw new Error("db-proxy unavailable");
      }
      return { clientId: "c", clientSecret: "s" };
    });
    const { verifier, response } = await startFrom(pairings);
    const { pairingId } = started(response);
    pairings.decide({ pairingId, decision: "approve" }, DESKTOP);

    const failed = await pairings.claim({ pairingId, verifier }, ORIGIN);
    expect(failed).toMatchObject({ status: "failed", retryable: true });
    expect(JSON.stringify(failed)).not.toContain("db-proxy unavailable");
    fail = false;
    advance(5_000);
    expect(await pairings.claim({ pairingId, verifier }, ORIGIN)).toMatchObject({ status: "approved" });
  });

  test("an approval that is never claimed expires without creating a client", async () => {
    const { pairings, created, advance } = registry();
    const { verifier, response } = await startFrom(pairings);
    const { pairingId } = started(response);
    pairings.decide({ pairingId, decision: "approve" }, DESKTOP);

    advance(10 * 60_000);

    expect(await pairings.claim({ pairingId, verifier }, ORIGIN)).toEqual({ status: "expired" });
    expect(created).toEqual([]);
  });
});

describe("deciding a pairing", () => {
  test("an approval that lands after expiry is refused, and the pairing never becomes a client", async () => {
    const { pairings, created, advance } = registry();
    const { verifier, response } = await startFrom(pairings);
    const { pairingId } = started(response);
    advance(10 * 60_000);

    expect(pairings.decide({ pairingId, decision: "approve" }, DESKTOP)).toEqual({ ok: false, code: "expired" });
    expect(await pairings.claim({ pairingId, verifier }, ORIGIN)).toEqual({ status: "not_found" });
    expect(created).toEqual([]);
  });

  test("one approval just before expiry is claimed if the claim is just before it too", async () => {
    const { pairings, advance } = registry();
    const { verifier, response } = await startFrom(pairings);
    const { pairingId } = started(response);

    advance(10 * 60_000 - 2);
    expect(pairings.decide({ pairingId, decision: "approve" }, DESKTOP)).toEqual({ ok: true });
    advance(1);
    expect(await pairings.claim({ pairingId, verifier }, ORIGIN)).toMatchObject({ status: "approved" });
  });

  test.each([
    ["an unknown pairing", "pairing-9", "approve", "not_found"],
    ["an unknown decision", "pairing-1", "maybe", "not_found"],
  ])("refuses %s", async (_, pairingId, decision, code) => {
    const { pairings } = registry();
    started((await startFrom(pairings)).response);

    expect<unknown>(pairings.decide({ pairingId, decision } as never, DESKTOP)).toEqual({ ok: false, code });
  });

  test("a second decision is refused", async () => {
    const { pairings } = registry();
    const { pairingId } = started((await startFrom(pairings)).response);
    pairings.decide({ pairingId, decision: "deny" }, DESKTOP);

    expect(pairings.decide({ pairingId, decision: "approve" }, { clientId: "other-approver", scopes: null })).toEqual({
      ok: false,
      code: "already_decided",
    });
  });

  test("denying an approved pairing withdraws the approval; approving it again is refused", async () => {
    const { pairings, created, advance } = registry();
    const { verifier, response } = await startFrom(pairings);
    const { pairingId } = started(response);
    pairings.decide({ pairingId, decision: "approve" }, DESKTOP);

    expect(pairings.decide({ pairingId, decision: "approve" }, DESKTOP)).toEqual({
      ok: false,
      code: "already_decided",
    });
    expect(pairings.decide({ pairingId, decision: "deny" }, { clientId: "other", scopes: null })).toEqual({ ok: true });

    advance(5_000);
    expect(await pairings.claim({ pairingId, verifier }, ORIGIN)).toEqual({ status: "denied" });
    expect(created).toEqual([]);
  });

  test("logs who decided", async () => {
    const { pairings, lines } = registry();
    const { pairingId } = started((await startFrom(pairings)).response);

    pairings.decide({ pairingId, decision: "approve" }, DESKTOP);

    expect(lines.find((line) => line.message === "Pairing approved")?.fields).toMatchObject({
      pairingId,
      origin: ORIGIN,
      approverClientId: "desktop",
    });
  });
});

describe("looking up and listing pairings", () => {
  test("finds a pairing by its code as typed, with the origin to show", async () => {
    const { pairings } = registry();
    const pairing = started((await startFrom(pairings)).response);
    const typed = `${pairing.userCode.slice(0, 4).toLowerCase()}-${pairing.userCode.slice(4)}`;

    expect(pairings.lookup({ userCode: typed })).toEqual({
      ok: true,
      pairing: {
        pairingId: pairing.pairingId,
        kind: "browser",
        origin: ORIGIN,
        description: "Chrome on Windows",
        startedAt: "2026-10-23T12:00:00.000Z",
        expiresAt: "2026-10-23T12:10:00.000Z",
        status: "pending",
      },
    });
  });

  test.each([
    ["a malformed code", "ABC", "invalid_code"],
    ["no code", undefined, "invalid_code"],
    ["a code nobody shows", "BCDF-GHJK", "not_found"],
  ])("answers %s", async (_, userCode, code) => {
    const { pairings } = registry({}, undefined);
    expect<unknown>(pairings.lookup({ userCode } as never)).toEqual({ ok: false, code });
  });

  test("lists pairings waiting for a decision or a claim, not denied or expired ones", async () => {
    const { pairings, advance } = registry({ maxPendingPerOrigin: 3 });
    const waiting = started((await startFrom(pairings)).response);
    const approved = started((await startFrom(pairings)).response);
    const denied = started((await startFrom(pairings, "https://other.example")).response);
    pairings.decide({ pairingId: approved.pairingId, decision: "approve" }, DESKTOP);
    pairings.decide({ pairingId: denied.pairingId, decision: "deny" }, DESKTOP);

    const listed = pairings.listPending();
    expect(listed.ok && listed.pairings.map((pairing) => [pairing.pairingId, pairing.status])).toEqual([
      [waiting.pairingId, "pending"],
      [approved.pairingId, "approved"],
    ]);

    advance(10 * 60_000);
    expect(pairings.listPending()).toEqual({ ok: true, pairings: [] });
  });
});

describe("cancelling a pairing", () => {
  test("its browser can give it up", async () => {
    const { pairings } = registry();
    const { verifier, response } = await startFrom(pairings);
    const { pairingId } = started(response);

    expect(await pairings.cancel({ pairingId, verifier }, ORIGIN)).toEqual({ ok: true });
    expect(pairings.lookup({ userCode: started(response).userCode })).toEqual({ ok: false, code: "not_found" });
  });

  test("a stranger cannot", async () => {
    const { pairings } = registry();
    const { response } = await startFrom(pairings);
    const { pairingId } = started(response);

    expect(await pairings.cancel({ pairingId, verifier: newPairingVerifier() }, ORIGIN)).toEqual({
      ok: false,
      code: "not_found",
    });
    expect(pairings.listPending()).toMatchObject({ ok: true, pairings: [{ pairingId }] });
  });
});

/** A device's side of one login: its verifier, and its start, with no Origin unless one is given. */
async function startDevice(
  pairings: PairingRegistry,
  override: Record<string, unknown> = {},
  origin: string | null = null,
  peer: string | null = freshPeer()
) {
  const verifier = newPairingVerifier();
  const request = {
    kind: "device",
    description: "Terminal on laptop",
    verifierHash: await pairingVerifierHash(verifier),
    scopes: ["engine:read", "stream:read"],
    ...override,
  };
  return { verifier, response: await pairings.start(request as never, origin, peer) };
}

describe("device login", () => {
  test("shows the approver its scopes, and returns the key exactly once", async () => {
    const { pairings, created, createdKeys, events, lines, advance } = registry();
    const { verifier, response } = await startDevice(pairings);
    const { pairingId, userCode, expiresAt, pollIntervalMs } = started(response);
    const scopes = ["engine:read", "stream:read"];

    expect(pollIntervalMs).toBe(5_000);
    expect(events).toEqual([
      {
        type: "client.pairing.started",
        pairingId,
        kind: "device",
        scopes,
        description: "Terminal on laptop",
        expiresAt,
      },
    ]);
    const shown = { pairingId, kind: "device", scopes, description: "Terminal on laptop", status: "pending" };
    expect(pairings.lookup({ userCode })).toMatchObject({ ok: true, pairing: shown });
    expect(pairings.listPending()).toMatchObject({ ok: true, pairings: [shown] });

    expect(await pairings.claim({ pairingId, verifier }, null)).toEqual({ status: "pending" });
    expect(pairings.decide({ pairingId, decision: "approve" }, DESKTOP)).toEqual({ ok: true });
    advance(5_000);
    expect(await pairings.claim({ pairingId, verifier }, null)).toEqual({
      status: "approved",
      kind: "device",
      apiKey: API_KEY,
    });
    advance(5_000);
    expect(await pairings.claim({ pairingId, verifier }, null)).toEqual({ status: "not_found" });

    expect<unknown>(createdKeys).toEqual([{ name: "Terminal on laptop", scopes }]);
    expect(created).toEqual([]);
    const logged = JSON.stringify(lines);
    expect(logged).toContain(userCode);
    expect(logged).not.toContain(verifier);
    expect(logged).not.toContain(API_KEY);
    expect(JSON.stringify(events)).not.toContain(userCode);
  });

  test("starts where browser pairing is not offered, and only without an Origin", async () => {
    const { pairings, lines } = registry({}, undefined, () => true, false, false);

    expect((await startDevice(pairings)).response.ok).toBe(true);
    expect((await startFrom(pairings)).response).toMatchObject({ ok: false, code: "not_available" });
    expect(await pairings.cancel({ pairingId: "pairing-1", verifier: newPairingVerifier() }, ORIGIN)).toEqual({
      ok: false,
      code: "not_available",
    });
    for (const origin of [ORIGIN, "null"]) {
      expect((await startDevice(pairings, {}, origin)).response).toMatchObject({ ok: false, code: "origin_refused" });
    }
    expect(lines.filter((line) => line.level === "warn")).toHaveLength(2);
  });

  test.each([
    ["no scopes", { scopes: [] }],
    ["scopes left out", { scopes: undefined }],
    ["scopes that are not a list", { scopes: "engine:read" }],
    ["an unknown scope", { scopes: ["engine:read", "engine:everything"] }],
    ["an empty description", { description: " " }],
    ["a malformed verifier hash", { verifierHash: "x" }],
    ["an unknown kind", { kind: "toaster" }],
  ])("refuses %s", async (_, override) => {
    const { pairings, events } = registry();
    expect((await startDevice(pairings, override)).response).toMatchObject({ ok: false, code: "invalid_request" });
    expect(events).toEqual([]);
  });

  test("an approver cannot approve scopes it lacks, but may deny them, and one that has them may approve", async () => {
    const { pairings, createdKeys, advance } = registry();
    const { verifier, response } = await startDevice(pairings, { scopes: ["engine:read", "logs:read", "files:read"] });
    const { pairingId } = started(response);
    const limited: PairingApprover = {
      clientId: "limited-key",
      scopes: [ENGINE_SCOPES.CLIENTS_ADMIN, ENGINE_SCOPES.ENGINE_READ],
    };

    expect(pairings.decide({ pairingId, decision: "approve" }, limited)).toEqual({
      ok: false,
      code: "scope_not_held",
      missingScopes: ["logs:read", "files:read"],
    });
    expect(await pairings.claim({ pairingId, verifier }, null)).toEqual({ status: "pending" });
    expect(createdKeys).toEqual([]);
    expect(pairings.decide({ pairingId, decision: "approve" }, DESKTOP)).toEqual({ ok: true });
    advance(5_000);
    expect(await pairings.claim({ pairingId, verifier }, null)).toMatchObject({ status: "approved" });

    const second = started((await startDevice(pairings, { scopes: ["logs:read"] })).response);
    expect(pairings.decide({ pairingId: second.pairingId, decision: "deny" }, limited)).toEqual({ ok: true });
  });

  test("a page cannot claim or cancel one, whatever it knows, and does not end it by trying", async () => {
    const { pairings, advance } = registry();
    const { verifier, response } = await startDevice(pairings);
    const { pairingId } = started(response);
    pairings.decide({ pairingId, decision: "approve" }, DESKTOP);

    for (let i = 0; i < 5; i++) {
      expect(await pairings.claim({ pairingId, verifier }, ORIGIN)).toEqual({ status: "not_found" });
      expect(await pairings.cancel({ pairingId, verifier }, ORIGIN)).toEqual({ ok: false, code: "not_found" });
    }
    advance(5_000);
    expect(await pairings.claim({ pairingId, verifier }, null)).toMatchObject({ status: "approved" });
  });

  test("three wrong verifiers end it", async () => {
    const { pairings } = registry();
    const { verifier, response } = await startDevice(pairings);
    const { pairingId } = started(response);
    for (let i = 0; i < 3; i++) {
      await pairings.claim({ pairingId, verifier: newPairingVerifier() }, null);
    }
    expect(await pairings.claim({ pairingId, verifier }, null)).toEqual({ status: "not_found" });
  });

  test("learns that it was denied, or expired, and can be cancelled", async () => {
    const { pairings, createdKeys, advance } = registry();
    const denied = await startDevice(pairings);
    const cancelled = await startDevice(pairings);
    const expired = await startDevice(pairings);
    const claimOf = (login: typeof denied) => ({
      pairingId: started(login.response).pairingId,
      verifier: login.verifier,
    });

    pairings.decide({ pairingId: claimOf(denied).pairingId, decision: "deny" }, DESKTOP);
    expect(await pairings.claim(claimOf(denied), ORIGIN)).toEqual({ status: "not_found" });
    expect(await pairings.claim(claimOf(denied), null)).toEqual({ status: "denied" });

    expect(await pairings.cancel(claimOf(cancelled), null)).toEqual({ ok: true });
    expect(await pairings.claim(claimOf(cancelled), null)).toEqual({ status: "not_found" });

    pairings.decide({ pairingId: claimOf(expired).pairingId, decision: "approve" }, DESKTOP);
    advance(10 * 60_000);
    expect(await pairings.claim(claimOf(expired), null)).toEqual({ status: "expired" });
    expect(createdKeys).toEqual([]);
  });

  test("devices share three slots, and leave the rest to browsers", async () => {
    const { pairings } = registry();
    for (let i = 0; i < 3; i++) {
      started((await startDevice(pairings)).response);
    }

    expect((await startDevice(pairings)).response).toMatchObject({ ok: false, code: "too_many_pending" });
    expect((await startFrom(pairings)).response.ok).toBe(true);
  });

  test("devices share six starts a minute, and leave the proxy's address some for browsers", async () => {
    const { pairings, advance } = registry({ maxPending: 20, maxPendingDevices: 10 });
    const proxy = "10.0.0.1";
    for (let i = 0; i < 6; i++) {
      started((await startDevice(pairings, {}, null, proxy)).response);
    }

    expect((await startDevice(pairings)).response).toMatchObject({ code: "rate_limited", retryAfterMs: 60_000 });
    expect((await startFrom(pairings, ORIGIN, "Chrome", proxy)).response.ok).toBe(true);
    advance(60_000);
    expect((await startDevice(pairings, {}, null, proxy)).response.ok).toBe(true);
  });

  test("revoking the approver denies what it approved and nobody claimed, and nothing else", async () => {
    const { pairings, createdKeys, advance } = registry();
    const leaked: PairingApprover = { clientId: "leaked-key", scopes: null };
    const doomed = await startDevice(pairings);
    const kept = await startDevice(pairings);
    const undecided = await startDevice(pairings);
    const claimOf = (login: typeof doomed) => ({
      pairingId: started(login.response).pairingId,
      verifier: login.verifier,
    });
    pairings.decide({ pairingId: claimOf(doomed).pairingId, decision: "approve" }, leaked);
    pairings.decide({ pairingId: claimOf(kept).pairingId, decision: "approve" }, DESKTOP);

    pairings.withdrawApprovals("leaked-key");

    expect(await pairings.claim(claimOf(doomed), null)).toEqual({ status: "denied" });
    expect(createdKeys).toEqual([]);
    expect(await pairings.claim(claimOf(kept), null)).toMatchObject({ status: "approved" });
    expect(await pairings.claim(claimOf(undecided), null)).toEqual({ status: "pending" });
    advance(5_000);
    expect(await pairings.claim(claimOf(doomed), null)).toEqual({ status: "not_found" });
  });

  test("a claim whose approver is revoked while it fails cannot be retried", async () => {
    let fail = (_: Error) => {};
    const create: CreatePairedClient = () => new Promise((_, reject) => (fail = reject));
    const { pairings, advance } = registry({}, create);
    const { verifier, response } = await startFrom(pairings);
    const { pairingId } = started(response);
    pairings.decide({ pairingId, decision: "approve" }, DESKTOP);
    const claim = pairings.claim({ pairingId, verifier }, ORIGIN);
    await new Promise((resolve) => setTimeout(resolve, 0));

    expect(pairings.decide({ pairingId, decision: "deny" }, DESKTOP)).toEqual({ ok: false, code: "already_decided" });
    pairings.withdrawApprovals("desktop");
    fail(new Error("db-proxy is down"));

    expect(await claim).toEqual({ status: "denied" });
    advance(5_000);
    expect(await pairings.claim({ pairingId, verifier }, ORIGIN)).toEqual({ status: "not_found" });
  });

  test("a cancelled login still counts as one of the six starts a minute", async () => {
    const { pairings } = registry();
    for (let i = 0; i < 6; i++) {
      const { verifier, response } = await startDevice(pairings);
      await pairings.cancel({ pairingId: started(response).pairingId, verifier }, null);
    }

    expect(pairings.listPending()).toEqual({ ok: true, pairings: [] });
    expect((await startDevice(pairings)).response).toMatchObject({ code: "rate_limited", retryAfterMs: 60_000 });
  });
});

describe("announcePairing", () => {
  test("pushes a device login to connected clients only, and sends a browser's to every client", async () => {
    const calls: string[] = [];
    const webhooks = {
      send: async (event: { type: string }) => void calls.push(`send ${(event as ClientPairingStartedEvent).kind}`),
      pushToStream: (event: { type: string }) => void calls.push(`push ${(event as ClientPairingStartedEvent).kind}`),
    };
    const { pairings, events } = registry();
    await startDevice(pairings);
    await startFrom(pairings);

    for (const event of events) {
      announcePairing(event, webhooks, recordingLogger().logger);
    }

    expect(calls).toEqual(["push device", "send browser"]);
  });
});
