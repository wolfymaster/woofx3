import { describe, expect, test } from "bun:test";
import { readdirSync, readFileSync } from "node:fs";
import { join, relative } from "node:path";
import { PAGE, readRenames, type Renames, renderRenamedEvents } from "../../.github/scripts/renamed-events.mjs";

const ROOT = join(import.meta.dir, "..", "..");
const SKIPPED_DIRS = new Set(["node_modules", ".vitepress", "dist"]);

function markdownFiles(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    if (entry.isDirectory()) {
      return SKIPPED_DIRS.has(entry.name) ? [] : markdownFiles(join(dir, entry.name));
    }
    return entry.name.endsWith(".md") ? [join(dir, entry.name)] : [];
  });
}

const escape = (text: string): string => text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");

/**
 * Old event names in `text`, as the rename data spells them. A name inside a
 * longer dotted path (`data.user.message`) or word is a different token and
 * does not count.
 */
function legacyNames(text: string, renames: Renames): string[] {
  const names = renames.names.map((rename) => escape(rename.old));
  const families = renames.families.map(
    (rename) => escape(rename.old.slice(0, rename.old.indexOf("{"))) + "[\\w<>*{}-]+"
  );
  const outbox = `${escape(renames.outbox.prefix)}\\.[a-z_.<>]+\\.${escape(renames.outbox.scope)}`;
  const alternatives = [...names, ...families, outbox].join("|");
  const token = new RegExp(`(?<![\\w.$/-])(?:${alternatives})(?![\\w])`, "g");
  return [...text.matchAll(token)].map((match) => match[0]);
}

const RENAMES = readRenames(ROOT);

describe("legacyNames", () => {
  const cases: { name: string; text: string; found: string[] }[] = [
    { name: "an old name in prose", text: "fires on `channel.follow` events", found: ["channel.follow"] },
    { name: "a canonical name", text: "fires on `follow.received` events", found: [] },
    { name: "an old name inside a payload path", text: "${trigger.data.user.message}", found: [] },
    { name: "an old name inside a longer word", text: "queue.nextUp and pre.stream.online", found: [] },
    { name: "an old family", text: "announced on `chat.command.hug`", found: ["chat.command.hug"] },
    { name: "an old family pattern", text: "subscribes to `chat.command.*`", found: ["chat.command.*"] },
    {
      name: "an old outbox subject",
      text: "publishes `db.module.setting.updated.system`",
      found: ["db.module.setting.updated.system"],
    },
    { name: "a new outbox subject", text: "publishes `db.module_setting.updated`", found: [] },
    {
      name: "an old command subject",
      text: "`workflow.execute` and `engine.obs.command`",
      found: ["workflow.execute", "engine.obs.command"],
    },
  ];

  for (const c of cases) {
    test(c.name, () => {
      expect(legacyNames(c.text, RENAMES)).toEqual(c.found);
    });
  }
});

describe("documentation event names", () => {
  const files = [...markdownFiles(join(ROOT, "docs")), join(ROOT, "README.md")].filter(
    (file) => relative(ROOT, file) !== PAGE
  );

  test("finds the documentation to check", () => {
    expect(files.length).toBeGreaterThan(20);
  });

  test("no page names an event by its old spelling outside the renamed events page", () => {
    const found = files.flatMap((file) =>
      legacyNames(readFileSync(file, "utf8"), RENAMES).map((name) => `${relative(ROOT, file)}: ${name}`)
    );
    expect(found).toEqual([]);
  });

  test("the renamed events page matches the rename data", () => {
    expect(readFileSync(join(ROOT, PAGE), "utf8")).toBe(renderRenamedEvents(RENAMES));
  });
});
