import { afterAll, beforeEach, describe, expect, test } from "bun:test";
import type { EngineHosting } from "@woofx3/api";
import { MarketplaceClient } from "../src/marketplace-client";

const seen: Array<string | null> = [];

const server = Bun.serve({
  port: 0,
  hostname: "127.0.0.1",
  fetch(req): Response {
    seen.push(req.headers.get("X-Engine-Hosting"));
    return Response.json({ url: "http://127.0.0.1/x.zip", sha256: "a".repeat(64), bundle: {} });
  },
});
afterAll(() => server.stop(true));
beforeEach(() => {
  seen.length = 0;
});

const BASE = `http://127.0.0.1:${server.port}`;
const credentials = { license: { key: "W3X-1", installId: "install-1" } };

describe("MarketplaceClient hosting header", () => {
  const cases: Array<{ name: string; hosting: EngineHosting | null | undefined; sent: string | null }> = [
    { name: "managed", hosting: "managed", sent: "managed" },
    { name: "self", hosting: "self", sent: "self" },
    { name: "local", hosting: "local", sent: "local" },
    { name: "null sends nothing", hosting: null, sent: null },
    { name: "absent sends nothing", hosting: undefined, sent: null },
  ];
  for (const { name, hosting, sent } of cases) {
    test(`${name} on module download and bundle`, async () => {
      const client = new MarketplaceClient({ baseUrl: BASE, downloadHosts: [BASE], hosting });
      await client.getModuleDownload("mod", credentials);
      await client.getBundle("mod", credentials);
      expect(seen).toEqual([sent, sent]);
    });
  }
});
