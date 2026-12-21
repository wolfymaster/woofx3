import type {
  EngineHosting,
  MarketplaceAuthorQuery,
  MarketplaceCatalogQuery,
  MarketplacePurchaseIntent,
} from "@woofx3/api";
import {
  DEFAULT_GUARDED_DOWNLOAD_CONFIG,
  type DownloadExpectation,
  type DownloadFetch,
  type GuardedDownloadConfig,
  GuardedDownloader,
} from "./guarded-download";

/**
 * A client for the woofx3 marketplace API: catalog reads, the free-claim and
 * purchase check (`acquire`), and module archive and bundle downloads.
 *
 * The engine holds no marketplace credential of its own. A caller acting for
 * a buyer passes that buyer's token, which this client forwards as an opaque
 * bearer. The marketplace accepts one on the install routes (acquire, quote,
 * module download, bundle) and on the catalog browse reads (search, counts,
 * a listing, an author), where a token with the dev claim reveals dev-tier
 * listings. On any other route it answers a buyer token with 401, so the
 * client never sends one there. Without a token every request is anonymous,
 * which is enough for a free, public listing.
 *
 * A module or bundle download carries a license key (`X-License-Key`) with
 * the engine's install id (`X-Install-Id`), which the marketplace counts the
 * key's installs by. They are headers rather than `Authorization: License`
 * because a key from a purchase also needs the buyer token, which already
 * holds `Authorization`.
 */

/** The public marketplace the engine uses unless `marketplaceUrl` says otherwise. */
export const DEFAULT_MARKETPLACE_URL = "https://marketplace.woofx3.tv";

/**
 * Hosts the public marketplace presigns archive downloads on: its Cloudflare
 * R2 account endpoint, which it addresses path-style
 * (`https://{account}.r2.cloudflarestorage.com/{bucket}/modules/{id}.zip`).
 * Must change with the marketplace's `R2_ACCOUNT_ID`.
 */
export const DEFAULT_MARKETPLACE_DOWNLOAD_HOSTS: readonly string[] = [
  "f35f44146e8730089a795954e32183e8.r2.cloudflarestorage.com",
];

/** How long a marketplace API request may take. */
const MARKETPLACE_REQUEST_TIMEOUT_MS = 10_000;

/** The listing types the marketplace serves. */
export type MarketplaceListingType = "module" | "theme" | "emote" | "overlay" | "alert";

const LISTING_TYPES: ReadonlySet<string> = new Set<MarketplaceListingType>([
  "module",
  "theme",
  "emote",
  "overlay",
  "alert",
]);

/** The fields of `GET /catalog/{id}` an install needs. */
export interface MarketplaceListing {
  id: string;
  type: MarketplaceListingType;
  name: string;
  description: string;
  version: string;
  /**
   * Which edition of its module the listing is. A new edition is a new
   * listing id; a listing that predates editions is edition 1.
   */
  edition: number;
  /**
   * The catalog's `moduleKey`: the manifest id every edition of the module
   * shares, and the id the module installs under, so a newer edition
   * replaces the installed one in place. For an edition 1 listing it equals
   * the listing id, which is also what a listing that predates the field
   * falls back to.
   */
  moduleId: string;
}

/** An archive to fetch, and what the caller already knows about it. */
export interface ArchiveDownload extends DownloadExpectation {
  url: string;
}

/** `GET /modules/{id}/download`, with its integrity fields checked. */
export interface MarketplaceDownload extends ArchiveDownload {
  url: string;
  /** Lowercase hex SHA-256 of the archive. Always present: a download without one is refused. */
  sha256: string;
  /** The archive's length in bytes, when the marketplace recorded one. */
  sizeBytes?: number;
}

/** The key a listing is downloaded with, as `acquire` hands it out. */
export interface MarketplaceLicense {
  key: string;
  listingId: string;
  edition: number;
}

/**
 * The outcome of `POST /catalog/{id}/acquire`. `license` is null when the
 * marketplace entitled the buyer but could not read the key it stored, and
 * `intent` is null when a 402 names no purchase.
 */
export type MarketplaceAcquireResult =
  | { status: "entitled"; source: string; license: MarketplaceLicense | null }
  | { status: "payment_required"; intent: MarketplacePurchaseIntent | null };

/**
 * How a module or bundle download proves the caller may have it: the
 * license key and the install id it is counted against. A key from a
 * purchase, an upgrade or a gift also needs the buyer's `buyerToken`.
 */
export interface MarketplaceDownloadCredentials {
  buyerToken?: string;
  license: { key: string; installId: string };
}

/**
 * A marketplace API answer that was not a 2xx. `code` is the marketplace's
 * error envelope code (`{"error": {"code", "message"}}`), or empty when the
 * body was not one, and `detail` is the envelope's message, which the
 * marketplace writes for people, or empty. `body` is the whole answer when it
 * was a JSON object, for the fields some refusals carry beside the envelope
 * (a 402's purchase intent), and empty otherwise.
 */
export class MarketplaceError extends Error {
  readonly status: number;
  readonly code: string;
  readonly detail: string;
  readonly body: Record<string, unknown>;

  constructor(message: string, status: number, code: string, detail = "", body: Record<string, unknown> = {}) {
    super(message);
    this.name = "MarketplaceError";
    this.status = status;
    this.code = code;
    this.detail = detail;
    this.body = body;
  }
}

/** The marketplace did not answer within the request timeout. */
export class MarketplaceTimeoutError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "MarketplaceTimeoutError";
  }
}

/** The request never reached the marketplace: DNS, a refused connection, TLS, or a redirect. */
export class MarketplaceUnreachableError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "MarketplaceUnreachableError";
  }
}

const CATALOG_QUERY_KEYS: ReadonlySet<string> = new Set<keyof MarketplaceCatalogQuery>([
  "q",
  "type",
  "category",
  "author",
  "featured",
  "sort",
  "limit",
  "offset",
]);

const AUTHOR_QUERY_KEYS: ReadonlySet<string> = new Set<keyof MarketplaceAuthorQuery>(["limit", "offset"]);

/**
 * Checks a query's keys against `allowed` and each value's shape, so that a
 * caller can only ever send the marketplace the parameters it reads. An
 * unknown key is refused rather than dropped, for the reason the marketplace
 * refuses an unknown `type`: a misspelt filter silently ignored returns the
 * whole catalog and looks like working software.
 */
function queryObject(caller: string, query: unknown, allowed: ReadonlySet<string>): Record<string, unknown> {
  if (query === undefined || query === null) {
    return {};
  }
  if (typeof query !== "object" || Array.isArray(query)) {
    throw new Error(`${caller}: query must be an object`);
  }
  const unknown = Object.keys(query).filter((key) => !allowed.has(key));
  if (unknown.length > 0) {
    throw new Error(
      `${caller}: unknown query parameter ${unknown.map((key) => JSON.stringify(key)).join(", ")}; expected ${[...allowed].join(", ")}`
    );
  }
  return query as Record<string, unknown>;
}

function optionalString(caller: string, field: string, value: unknown): string | undefined {
  if (value === undefined || value === null) {
    return undefined;
  }
  if (typeof value !== "string") {
    throw new Error(`${caller}: ${field} must be a string`);
  }
  return value === "" ? undefined : value;
}

function optionalInteger(caller: string, field: string, value: unknown): number | undefined {
  if (value === undefined || value === null) {
    return undefined;
  }
  if (typeof value !== "number" || !Number.isSafeInteger(value)) {
    throw new Error(`${caller}: ${field} must be an integer`);
  }
  return value;
}

function setParam(params: URLSearchParams, key: string, value: string | number | undefined): void {
  if (value !== undefined) {
    params.set(key, String(value));
  }
}

/**
 * `GET /catalog`'s query string for `query`. Values are checked for shape
 * only; whether a `type`, `sort` or page size is acceptable is the
 * marketplace's call, and it refuses one that is not with 400.
 */
export function catalogSearchParams(caller: string, query: unknown): URLSearchParams {
  const raw = queryObject(caller, query, CATALOG_QUERY_KEYS);
  const params = new URLSearchParams();
  setParam(params, "q", optionalString(caller, "q", raw.q));
  if (raw.type !== undefined && raw.type !== null) {
    if (!Array.isArray(raw.type) || !raw.type.every((entry) => typeof entry === "string" && entry !== "")) {
      throw new Error(`${caller}: type must be an array of listing types`);
    }
    setParam(params, "type", raw.type.length > 0 ? raw.type.join(",") : undefined);
  }
  setParam(params, "category", optionalString(caller, "category", raw.category));
  setParam(params, "author", optionalString(caller, "author", raw.author));
  if (raw.featured !== undefined && raw.featured !== null) {
    if (typeof raw.featured !== "boolean") {
      throw new Error(`${caller}: featured must be a boolean`);
    }
    // The marketplace reads `featured` as a filter switch, so false is sent
    // as no parameter at all: that is what not filtering means.
    setParam(params, "featured", raw.featured ? "true" : undefined);
  }
  setParam(params, "sort", optionalString(caller, "sort", raw.sort));
  setParam(params, "limit", optionalInteger(caller, "limit", raw.limit));
  setParam(params, "offset", optionalInteger(caller, "offset", raw.offset));
  return params;
}

/** `GET /authors/{slug}`'s query string for `query`: a page, nothing else. */
export function authorSearchParams(caller: string, query: unknown): URLSearchParams {
  const raw = queryObject(caller, query, AUTHOR_QUERY_KEYS);
  const params = new URLSearchParams();
  setParam(params, "limit", optionalInteger(caller, "limit", raw.limit));
  setParam(params, "offset", optionalInteger(caller, "offset", raw.offset));
  return params;
}

function withQuery(path: string, params: URLSearchParams): string {
  const encoded = params.toString();
  return encoded === "" ? path : `${path}?${encoded}`;
}

export interface MarketplaceClientOptions {
  /** The marketplace API's origin, e.g. `https://marketplace.woofx3.tv`. */
  baseUrl: string;
  /**
   * Where archive downloads may be fetched from. An entry is a host, meaning
   * that host over HTTPS on the default port, or an origin with its scheme
   * (`http://127.0.0.1:9000`). Must not be empty.
   */
  downloadHosts: readonly string[];
  requestTimeoutMs?: number;
  /** Archive download limits; `DEFAULT_GUARDED_DOWNLOAD_CONFIG` when absent. */
  download?: GuardedDownloadConfig;
  /** The fetch archive downloads go through; the global `fetch` when absent. */
  downloadFetch?: DownloadFetch;
  /**
   * This engine's release, sent as `engineVersion` on the routes that
   * hold back what the engine cannot run (search, acquire, module download).
   * A non-semver value such as `dev` is sent as is: the marketplace
   * filters nothing for it. Absent sends no parameter.
   */
  engineVersion?: string;
  /**
   * How this engine is run, sent as `X-Engine-Hosting` on licensed downloads.
   * The marketplace records it against the entitlement, and a refund reads it
   * to tell a hosted engine from a self-run one. Absent sends no header.
   */
  hosting?: EngineHosting | null;
}

function asObject(value: unknown): Record<string, unknown> {
  return value && typeof value === "object" && !Array.isArray(value) ? (value as Record<string, unknown>) : {};
}

function asString(value: unknown, fallback = ""): string {
  return typeof value === "string" ? value : fallback;
}

export class MarketplaceClient {
  readonly baseUrl: string;
  private readonly requestTimeoutMs: number;
  private readonly engineVersion: string | undefined;
  private readonly hosting: EngineHosting | null;
  private readonly downloader: GuardedDownloader;

  constructor(options: MarketplaceClientOptions) {
    const base = new URL(options.baseUrl);
    if (base.protocol !== "https:" && base.protocol !== "http:") {
      throw new Error(`Marketplace URL ${options.baseUrl} must be http or https`);
    }
    this.baseUrl = options.baseUrl.replace(/\/+$/, "");
    this.requestTimeoutMs = options.requestTimeoutMs ?? MARKETPLACE_REQUEST_TIMEOUT_MS;
    this.engineVersion = options.engineVersion === "" ? undefined : options.engineVersion;
    this.hosting = options.hosting ?? null;
    this.downloader = new GuardedDownloader({
      // Late-bound so the global fetch is resolved per call, not captured here.
      fetch: options.downloadFetch ?? ((url, init) => fetch(url, init)),
      downloadHosts: options.downloadHosts,
      config: options.download ?? DEFAULT_GUARDED_DOWNLOAD_CONFIG,
    });
  }

  // ---------- catalog reads, passed through unchanged ----------
  //
  // These return the marketplace's JSON exactly as it arrived. A caller that
  // already parses the marketplace's answers parses these the same way, so
  // moving its reads behind the engine changes where they come from and
  // nothing else.

  /** `GET /catalog`: one page of a search across every listing type. */
  async searchCatalog(params: URLSearchParams, buyerToken?: string): Promise<unknown> {
    return await this.request("GET", withQuery("/catalog", this.withEngineVersion(params)), { bearer: buyerToken });
  }

  /** `GET /catalog/counts`: how many listings of each type there are. */
  async catalogCounts(buyerToken?: string): Promise<unknown> {
    return await this.request("GET", "/catalog/counts", { bearer: buyerToken });
  }

  /** `GET /catalog/{id}`: one listing with everything its page shows. */
  async catalogListing(listingId: string, buyerToken?: string): Promise<unknown> {
    return await this.request("GET", `/catalog/${encodeURIComponent(listingId)}`, { bearer: buyerToken });
  }

  /** `GET /authors/{slug}`: an author's profile and one page of their listings. */
  async author(slug: string, params: URLSearchParams, buyerToken?: string): Promise<unknown> {
    return await this.request("GET", withQuery(`/authors/${encodeURIComponent(slug)}`, params), {
      bearer: buyerToken,
    });
  }

  /**
   * `GET /catalog/{id}/quote`: what the token's buyer must do to hold the
   * listing. No `buyerRef` is sent: the token names the buyer, and the
   * marketplace refuses a `buyerRef` that names anyone else.
   */
  async quote(listingId: string, buyerToken: string): Promise<unknown> {
    return await this.request("GET", `/catalog/${encodeURIComponent(listingId)}/quote`, { bearer: buyerToken });
  }

  // ---------- install ----------

  /**
   * One listing, with the fields an install needs. Read with the buyer token
   * when there is one, because only a token with the dev claim sees a
   * dev-tier listing; to anyone else it does not exist.
   */
  async getListing(listingId: string, buyerToken?: string): Promise<MarketplaceListing> {
    const payload = await this.request("GET", `/catalog/${encodeURIComponent(listingId)}`, { bearer: buyerToken });
    const raw = asObject(asObject(payload).listing);
    const id = asString(raw.id);
    if (id === "" || !LISTING_TYPES.has(asString(raw.type))) {
      throw new Error(`Marketplace listing ${listingId} response was malformed`);
    }
    const edition = raw.edition ?? 1;
    if (typeof edition !== "number" || !Number.isSafeInteger(edition) || edition < 1) {
      throw new Error(`Marketplace listing ${listingId} has an invalid edition`);
    }
    const moduleId = raw.moduleKey ?? id;
    if (typeof moduleId !== "string" || moduleId === "") {
      throw new Error(`Marketplace listing ${listingId} has an invalid moduleKey`);
    }
    return {
      id,
      type: raw.type as MarketplaceListingType,
      name: asString(raw.name, id),
      description: asString(raw.description),
      version: asString(raw.version, "0.0.0"),
      edition,
      moduleId,
    };
  }

  /**
   * Claims the listing for the token's buyer, or confirms they hold it, and
   * answers with the license key it downloads with. Without a token the claim
   * is anonymous, which the marketplace allows only for a free listing. An
   * anonymous claim sends the engine's install id (`X-Install-Id`), which the
   * marketplace keys the claim on: claiming the same listing again answers
   * with the same entitlement and key instead of a new one. A marketplace
   * from before ignores the header and makes a new entitlement each time.
   * The install id is not sent with a buyer token, whose account the claim
   * is for.
   *
   * 402 means the buyer has to pay first, and carries the purchase intent to
   * pay. Any other refusal throws a `MarketplaceError`: `account_required` (a
   * paid listing with no token), `entitlement_revoked`, `downloads_blocked`, `engine_too_old` (the listing needs a newer engine),
   * `rate_limited` (anonymous claims), `listing_unavailable` (unpriced,
   * unpublished, superseded or delisted).
   */
  async acquire(listingId: string, buyerToken?: string, installId?: string): Promise<MarketplaceAcquireResult> {
    const headers: Record<string, string> = {};
    if (!buyerToken && installId) {
      headers["X-Install-Id"] = installId;
    }
    try {
      const path = withQuery(`/catalog/${encodeURIComponent(listingId)}/acquire`, this.withEngineVersion());
      const payload = await this.request("POST", path, {
        bearer: buyerToken,
        body: {},
        headers,
      });
      const obj = asObject(payload);
      if (obj.entitled !== true) {
        throw new Error(`Marketplace acquire for ${listingId} did not entitle the buyer`);
      }
      return { status: "entitled", source: asString(obj.source), license: parseLicense(listingId, obj.license) };
    } catch (err) {
      if (err instanceof MarketplaceError && err.status === 402) {
        return { status: "payment_required", intent: parseIntent(listingId, err.body.intent) };
      }
      throw err;
    }
  }

  /**
   * A presigned download for a module's archive. Refused when the answer has
   * no SHA-256: an archive that cannot be checked is never installed. A
   * refusal throws a `MarketplaceError`, including `not_entitled` (the key does not unlock this listing, or is revoked),
   * `account_required` and `buyer_mismatch` (a bought key without its
   * buyer's token, or with another buyer's), `activation_limit` (the key is
   * on as many installs as it allows) and `downloads_blocked`.
   */
  async getModuleDownload(
    listingId: string,
    credentials: MarketplaceDownloadCredentials
  ): Promise<MarketplaceDownload> {
    const payload = asObject(
      await this.request(
        "GET",
        withQuery(`/modules/${encodeURIComponent(listingId)}/download`, this.withEngineVersion()),
        {
          bearer: credentials.buyerToken,
          headers: licenseHeaders(listingId, credentials, this.hosting),
        }
      )
    );
    const url = asString(payload.url);
    if (url === "") {
      throw new Error(`Marketplace did not return a download URL for ${listingId}`);
    }
    const sha256 = asString(payload.sha256).toLowerCase();
    if (!/^[0-9a-f]{64}$/.test(sha256)) {
      throw new Error(`Marketplace did not return a valid sha256 hash for ${listingId}; refusing to install it`);
    }
    const download: MarketplaceDownload = { url, sha256 };
    if (payload.sizeBytes !== undefined && payload.sizeBytes !== null) {
      const sizeBytes = payload.sizeBytes;
      if (typeof sizeBytes !== "number" || !Number.isSafeInteger(sizeBytes) || sizeBytes < 0) {
        throw new Error(`Marketplace returned an invalid sizeBytes for ${listingId}`);
      }
      download.sizeBytes = sizeBytes;
    }
    return download;
  }

  /**
   * An overlay or alert listing's bundle: the scene or alert-composition
   * document. It proves access the way a module download does, and the
   * marketplace refuses it the same ways.
   */
  async getBundle(listingId: string, credentials: MarketplaceDownloadCredentials): Promise<Record<string, unknown>> {
    const payload = await this.request("GET", `/catalog/${encodeURIComponent(listingId)}/bundle`, {
      bearer: credentials.buyerToken,
      headers: licenseHeaders(listingId, credentials, this.hosting),
    });
    const bundle = asObject(payload).bundle;
    if (!bundle || typeof bundle !== "object" || Array.isArray(bundle)) {
      throw new Error(`Marketplace listing ${listingId} carries no bundle to install`);
    }
    return bundle as Record<string, unknown>;
  }

  /**
   * The archive `download` points at, checked against whatever the caller
   * knows about it. Fetched only from an allowed download host, without
   * following redirects, capped in size as it streams in, and refused when
   * its length or SHA-256 differs from what `download` expects.
   */
  async fetchArchive(download: ArchiveDownload): Promise<Uint8Array> {
    const { url, ...expect } = download;
    const result = await this.downloader.download(url, expect);
    if (!result.ok) {
      throw new Error(`Marketplace archive refused: ${result.error.message}`);
    }
    return result.value;
  }

  private withEngineVersion(params = new URLSearchParams()): URLSearchParams {
    const withEngine = new URLSearchParams(params);
    setParam(withEngine, "engineVersion", this.engineVersion);
    return withEngine;
  }

  private async request(
    method: "GET" | "POST",
    path: string,
    options: { bearer?: string; body?: unknown; headers?: Record<string, string> } = {}
  ): Promise<unknown> {
    const headers: Record<string, string> = { ...options.headers, Accept: "application/json" };
    if (options.bearer) {
      headers.Authorization = `Bearer ${options.bearer}`;
    }
    if (options.body !== undefined) {
      headers["Content-Type"] = "application/json";
    }
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), this.requestTimeoutMs);
    const timedOut = () =>
      new MarketplaceTimeoutError(`Marketplace ${method} ${path} timed out after ${this.requestTimeoutMs}ms`);
    try {
      let res: Response;
      try {
        res = await fetch(`${this.baseUrl}${path}`, {
          method,
          headers,
          body: options.body === undefined ? undefined : JSON.stringify(options.body),
          signal: controller.signal,
          redirect: "error",
        });
      } catch (err) {
        // A rejection before any response is a transport failure, whatever
        // the runtime names it: Node throws a TypeError, Bun its own errors.
        if (controller.signal.aborted) {
          throw timedOut();
        }
        const reason = err instanceof Error ? err.message : String(err);
        throw new MarketplaceUnreachableError(`Marketplace ${method} ${path} could not be reached: ${reason}`);
      }
      let text: string;
      try {
        text = await res.text();
      } catch (err) {
        if (controller.signal.aborted) {
          throw timedOut();
        }
        throw err;
      }
      if (!res.ok) {
        throw marketplaceError(method, path, res.status, text);
      }
      try {
        return JSON.parse(text) as unknown;
      } catch {
        throw new Error(`Marketplace ${method} ${path} answered with a body that is not JSON`);
      }
    } finally {
      clearTimeout(timer);
    }
  }
}

/** The license headers of a download made with `credentials`, refusing a blank key or install id. */
function licenseHeaders(
  listingId: string,
  credentials: MarketplaceDownloadCredentials,
  hosting: EngineHosting | null
): Record<string, string> {
  const { key, installId } = credentials.license;
  if (key === "" || installId === "") {
    throw new Error(`A licensed download of ${listingId} needs both a license key and an install id`);
  }
  const headers = { "X-License-Key": key, "X-Install-Id": installId };
  return hosting === null ? headers : { ...headers, "X-Engine-Hosting": hosting };
}

/** A non-2xx answer as an error, reading the marketplace's JSON error envelope when there is one. */
function marketplaceError(method: string, path: string, status: number, body: string): MarketplaceError {
  let parsed: Record<string, unknown> = {};
  try {
    parsed = asObject(JSON.parse(body));
  } catch {
    // Not JSON; the status is all there is to report.
  }
  const envelope = asObject(parsed.error);
  const code = asString(envelope.code);
  const detail = asString(envelope.message);
  const reason = [code, detail].filter((part) => part !== "").join(": ");
  return new MarketplaceError(
    `Marketplace ${method} ${path} failed with ${status}${reason ? ` (${reason})` : ""}`,
    status,
    code,
    detail,
    parsed
  );
}

/**
 * `acquire`'s `license`, or null when the answer has none. One that is there but malformed, or for another listing,
 * is refused rather than dropped: installing with it would fail at download,
 * further from the cause.
 */
function parseLicense(listingId: string, raw: unknown): MarketplaceLicense | null {
  if (raw === undefined || raw === null) {
    return null;
  }
  const obj = asObject(raw);
  const key = asString(obj.key);
  const edition = obj.edition;
  if (key === "" || obj.listingId !== listingId) {
    throw new Error(`Marketplace acquire for ${listingId} answered with a malformed license`);
  }
  if (typeof edition !== "number" || !Number.isSafeInteger(edition) || edition < 1) {
    throw new Error(`Marketplace acquire for ${listingId} answered with a license of an invalid edition`);
  }
  return { key, listingId, edition };
}

/** A 402's purchase `intent`, or null when it has none; refused when malformed, as `parseLicense`. */
function parseIntent(listingId: string, raw: unknown): MarketplacePurchaseIntent | null {
  if (raw === undefined || raw === null) {
    return null;
  }
  const obj = asObject(raw);
  const { id, amountCents, currency, kind, expiresAt } = obj;
  const valid =
    typeof id === "string" &&
    id !== "" &&
    typeof amountCents === "number" &&
    Number.isSafeInteger(amountCents) &&
    amountCents >= 0 &&
    typeof currency === "string" &&
    currency !== "" &&
    (kind === "full" || kind === "upgrade") &&
    typeof expiresAt === "string" &&
    expiresAt !== "";
  if (!valid) {
    throw new Error(`Marketplace acquire for ${listingId} answered 402 with a malformed purchase intent`);
  }
  return { id, amountCents, currency, kind, expiresAt };
}
