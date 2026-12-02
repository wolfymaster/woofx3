// Writes docs/services/renamed-events.md, the one place the documentation
// names an event by its pre-rename spelling. The table is rendered from the
// `renames` section of shared/common/contracts/event-rules.json, so it cannot
// drift from the rules; api/tests/docs-event-names.test.ts fails when the
// committed page differs from what this renders.
//
// Usage: bun .github/scripts/renamed-events.mts
//
// The page and this script are deleted together with the rename map, when the
// engine stops accepting the old spellings.

import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";

export const RULES = "shared/common/contracts/event-rules.json";
export const PAGE = "docs/services/renamed-events.md";

export interface Rename {
  old: string;
  new: string;
}

export interface Renames {
  names: Rename[];
  families: Rename[];
  retiredPrefixes: string[];
  outbox: { prefix: string; scope: string };
}

function row(rename: Rename): string {
  return `| \`${rename.old}\` | \`${rename.new}\` |`;
}

export function renderRenamedEvents(renames: Renames): string {
  const lines = [
    "# Renamed events",
    "",
    "Every event name follows one grammar (see [Event names](./cloudevents.md#event-names)). An engine that advertises `events.canonicalNames` publishes the names in the right-hand column; an older engine publishes the left-hand ones. A workflow, alert or module written against an old name keeps working while the engine accepts both spellings.",
    "",
    "This page is generated from the rename data in `shared/common/contracts/event-rules.json` by `.github/scripts/renamed-events.mts`, and it is deleted together with that data once the engine stops accepting the old names.",
    "",
    "## Events and commands",
    "",
    "| Old name | Name |",
    "|---|---|",
    ...renames.names.map(row),
    "",
    "## Families with a variable segment",
    "",
    "| Old name | Name |",
    "|---|---|",
    ...renames.families.map((rename) => row({ old: rename.old, new: rename.new })),
    `| \`${renames.outbox.prefix}.<entity>.<operation>.${renames.outbox.scope}\` | \`${renames.outbox.prefix}.<entity_snake>.<operation>\` |`,
    "",
    "In an outbox name the dots of a multi-word entity become underscores and the scope segment is dropped: `db.module.trigger.registered.system` is now `db.module_trigger.registered`.",
    "",
    `Every name under the retired prefixes ${renames.retiredPrefixes.map((prefix) => `\`${prefix}\``).join(", ")} has been renamed.`,
    "",
  ];
  return lines.join("\n");
}

export function readRenames(root: string): Renames {
  return JSON.parse(readFileSync(path.join(root, RULES), "utf8")).renames as Renames;
}

if (import.meta.main) {
  const root = path.resolve(import.meta.dirname, "../..");
  writeFileSync(path.join(root, PAGE), renderRenamedEvents(readRenames(root)));
}
