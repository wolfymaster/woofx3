import { describe, expect, test } from "bun:test";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import { Catalog, NAMESPACES } from "@woofx3/contracts/eventrules";

const REPO_ROOT = join(import.meta.dir, "..", "..");
const SKIPPED_DIRS = new Set(["node_modules", "target", ".git", ".stylegate", "docs", "gen", "dist"]);
const SOURCE_FILE = /\.(ts|go|rs)$/;
const TEST_OR_GENERATED = /(_test\.go|\.test\.ts|\.gen\.ts|_gen\.go|_gen\.rs|\.pb\.go|\/tests\/|\/testdata\/)/;
const DOTTED_SUBJECT = /^[a-z][a-z0-9_]*(\.[a-z0-9_*>]+)+$/;
const LITERAL_SUBJECT_CALL =
  /\b(?:publish|Publish|PublishContext|publishEvent|publishBytes|request|requestEvent|requestJson)\(\s*"([^"]+)"/g;

function sourceFiles(dir: string): string[] {
  const found: string[] = [];
  for (const entry of readdirSync(dir)) {
    if (SKIPPED_DIRS.has(entry)) {
      continue;
    }
    const full = join(dir, entry);
    if (statSync(full).isDirectory()) {
      found.push(...sourceFiles(full));
    } else if (SOURCE_FILE.test(entry)) {
      found.push(relative(REPO_ROOT, full));
    }
  }
  return found;
}

function read(path: string): string {
  return readFileSync(join(REPO_ROOT, path), "utf8");
}

const catalog = Catalog.static();

function ruleKnows(subject: string): boolean {
  return (
    catalog.lookup(subject) !== null ||
    NAMESPACES.some((ns) => (ns.prefix.endsWith(".") ? subject.startsWith(ns.prefix) : subject === ns.prefix))
  );
}

describe("every literal subject a source publishes or requests is one the rules name", () => {
  test("a literal subject is a catalog entry or lies in a namespace", () => {
    const unknown: string[] = [];
    for (const path of sourceFiles(REPO_ROOT).filter((file) => !TEST_OR_GENERATED.test(file))) {
      for (const match of read(path).matchAll(LITERAL_SUBJECT_CALL)) {
        const subject = match[1] as string;
        if (DOTTED_SUBJECT.test(subject) && !ruleKnows(subject)) {
          unknown.push(`${path}: ${subject}`);
        }
      }
    }
    expect(unknown).toEqual([]);
  });
});
