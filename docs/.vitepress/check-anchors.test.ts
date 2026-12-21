import { afterAll, describe, expect, test } from "bun:test";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { checkAnchors, extractLinks } from "./check-anchors.mts";

const roots: string[] = [];
afterAll(() => {
  for (const root of roots) {
    rmSync(root, { recursive: true, force: true });
  }
});

async function check(pages: Record<string, string>) {
  const root = mkdtempSync(join(tmpdir(), "anchors-"));
  roots.push(root);
  for (const [name, body] of Object.entries(pages)) {
    mkdirSync(dirname(join(root, name)), { recursive: true });
    writeFileSync(join(root, name), body);
  }
  return checkAnchors(root);
}

describe("checkAnchors", () => {
  const cases: Array<{ name: string; pages: Record<string, string>; broken: string[] }> = [
    {
      name: "valid anchor in another page",
      pages: { "a.md": "# A\n\n[x](./b.md#the-thing)", "b.md": "# B\n\n## The thing" },
      broken: [],
    },
    {
      name: "missing anchor",
      pages: { "a.md": "# A\n\n[x](./b.md#nope)", "b.md": "# B\n\n## The thing" },
      broken: ["a.md: ./b.md#nope (missing-anchor)"],
    },
    {
      name: "custom heading id",
      pages: { "a.md": "# A\n\n[x](./b.md#custom)", "b.md": "# B\n\n## The thing {#custom}" },
      broken: [],
    },
    {
      name: "same-page anchor, valid and missing",
      pages: { "a.md": "# A\n\n## Here\n\n[ok](#here) [bad](#gone)" },
      broken: ["a.md: #gone (missing-anchor)"],
    },
    {
      name: "link to a missing page",
      pages: { "a.md": "# A\n\n[x](./gone.md)" },
      broken: ["a.md: ./gone.md (missing-page)"],
    },
    {
      name: "directory link resolves to its index",
      pages: { "a.md": "# A\n\n[x](/d/#top)", "d/index.md": "# D\n\n## Top" },
      broken: [],
    },
    {
      name: "links inside code fences and external links are ignored",
      pages: { "a.md": "# A\n\n```md\n[x](./gone.md#no)\n```\n\n[e](https://example.com/#x)" },
      broken: [],
    },
  ];

  for (const c of cases) {
    test(c.name, async () => {
      const broken = await check(c.pages);
      expect(broken.map((b) => `${b.page}: ${b.link} (${b.reason})`)).toEqual(c.broken);
    });
  }
});

test("extractLinks skips inline code", () => {
  expect(extractLinks("`[a](b.md)` and [c](d.md#e)")).toEqual(["d.md#e"]);
});
