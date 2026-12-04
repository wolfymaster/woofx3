import { afterAll, beforeEach, describe, expect, test } from "bun:test";
import { parseMarketplaceCatalogError } from "@woofx3/api";
import { MarketplaceClient, MarketplaceError } from "../src/marketplace-client";
import { withMarketplaceErrors } from "../src/routes/marketplace-catalog";

const seen: string[] = [];
const SHA = "a".repeat(64);

const server = Bun.serve({
  port: 0,
  hostname: "127.0.0.1",
  fetch(req): Response {
    const url = new URL(req.url);
    seen.push(`${req.method} ${url.pathname}${url.search}`);
    if (url.searchParams.get("engineVersion") === "0.1.0" && url.pathname !== "/catalog") {
      return Response.json(
        {
          error: {
            code: "engine_too_old",
            message: 'module "mod" requires engine 0.90.0 or newer, but the engine is 0.1.0',
          },
        },
        { status: 409 }
      );
    }
    if (url.pathname.endsWith("/acquire")) {
      return Response.json({ entitled: true, source: "free" }, { status: 201 });
    }
    if (url.pathname.endsWith("/download")) {
      return Response.json({ url: "http://127.0.0.1/x.zip", sha256: SHA });
    }
    return Response.json({ listings: [], total: 0 });
  },
});
afterAll(() => server.stop(true));
beforeEach(() => {
  seen.length = 0;
});

const BASE = `http://127.0.0.1:${server.port}`;
const credentials = { license: { key: "W3X-1", installId: "install-1" } };
const clientFor = (engineVersion?: string) =>
  new MarketplaceClient({ baseUrl: BASE, downloadHosts: [BASE], engineVersion });

describe("MarketplaceClient engine version", () => {
  const cases: Array<{ name: string; engineVersion: string | undefined; query: string }> = [
    { name: "a release is sent", engineVersion: "0.88.0", query: "?engineVersion=0.88.0" },
    { name: "a non-semver build is sent as is", engineVersion: "dev", query: "?engineVersion=dev" },
    { name: "a blank version sends nothing", engineVersion: "", query: "" },
    { name: "an absent version sends nothing", engineVersion: undefined, query: "" },
  ];
  for (const { name, engineVersion, query } of cases) {
    test(`${name} on search, acquire and download`, async () => {
      const client = clientFor(engineVersion);
      await client.searchCatalog(new URLSearchParams({ q: "cat" }), undefined);
      await client.acquire("mod");
      await client.getModuleDownload("mod", credentials);
      const joiner = query === "" ? "" : "&";
      expect(seen).toEqual([
        `GET /catalog?q=cat${joiner}${query.slice(1)}`,
        `POST /catalog/mod/acquire${query}`,
        `GET /modules/mod/download${query}`,
      ]);
    });
  }

  test("engine_too_old reaches the caller with its code, status and both versions", async () => {
    const client = clientFor("0.1.0");
    const calls: Array<() => Promise<unknown>> = [
      () => client.acquire("mod"),
      () => client.getModuleDownload("mod", credentials),
    ];
    for (const call of calls) {
      const err = await call().catch((e: unknown) => e);
      expect(err).toBeInstanceOf(MarketplaceError);
      expect(err).toMatchObject({ status: 409, code: "engine_too_old" });
      const wire = await withMarketplaceErrors(call).catch((e: Error) => e.message);
      expect(parseMarketplaceCatalogError(wire)).toMatchObject({ kind: "http", status: 409, code: "engine_too_old" });
      expect(wire).toContain("0.90.0");
      expect(wire).toContain("0.1.0");
    }
  });
});
