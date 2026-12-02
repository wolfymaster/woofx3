import { describe, expect, test } from "bun:test";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import { canonicalName } from "@woofx3/contracts/eventrules";

const REPO_ROOT = join(import.meta.dir, "..", "..");
const SKIPPED_DIRS = new Set(["node_modules", "target", ".git", ".stylegate", "docs", "gen", "dist"]);
const SOURCE_FILE = /\.(ts|go|rs)$/;
const TEST_OR_GENERATED = /(_test\.go|\.test\.ts|\.gen\.ts|_gen\.go|_gen\.rs|\.pb\.go|\/tests\/|\/testdata\/)/;
const PUBLISH_CALL = /\.(publish|Publish|publishBytes|publish_with_reply)\(/;
const LITERAL_SUBJECT_CALL =
  /\b(?:publish|Publish|PublishContext|publishEvent|publishBytes|request|requestEvent|requestJson)\(\s*"([^"]+)"/g;
const BUS_NAME_FUNCTION = /\b(busName|bus_name|BusName|busSubject|busSubjectFor)\(/;

interface Route {
  /** Files this route covers, as a path prefix or exact path from the repository root. */
  files: string;
  /** Where the spelling is chosen for the files this route covers. */
  routedBy?: { file: string; pattern: RegExp };
  /** Why the files need no bus-name call of their own. */
  reason?: string;
}

const OUTBOX_ROUTE = { file: "db/app/workers/publisher.go", pattern: /eventrules\.BusName\(/ };
const TWITCH_FACTORY_ROUTE = { file: "shared/common/typescript/cloudevents/Twitch/index.ts", pattern: /busName\(/ };

/**
 * Every file with a publish call is either covered by a route below or fails
 * the test, so a new publisher cannot skip the bus-name choice unnoticed. A
 * file that calls a bus-name function itself needs no route.
 */
const ROUTES: Route[] = [
  { files: "db/app/services/", routedBy: OUTBOX_ROUTE },
  { files: "db/app/workers/publisher_worker.go", routedBy: OUTBOX_ROUTE },
  { files: "connectors/src/adapters/twitch/", routedBy: TWITCH_FACTORY_ROUTE },
  { files: "shared/clients/golang/nats/client.go", reason: "transport: publishes the subject its caller chose" },
  {
    files: "shared/clients/typescript/nats/src/client.ts",
    reason: "transport: publishes the subject its caller chose",
  },
  { files: "connectors/src/host/scoped-bus.ts", reason: "transport: publishes the subject its caller chose" },
  { files: "connectors/src/host/host.ts", reason: "transport: publishes the subject its caller chose" },
  { files: "barkloader/app/src/services/nats.rs", reason: "transport: publishes the subject its caller chose" },
  { files: "workflow/app.go", reason: "transport: publishes the type or subject its caller chose" },
  { files: "shared/clients/typescript/servicediscovery/index.ts", reason: "mDNS advertisement, not the bus" },
  { files: "sceneManager/src/nats-subscriptions.ts", reason: "module state store call, not the bus" },
  { files: "api/src/event-log-selection.ts", reason: "re-publishes a selection to the UI, not the bus" },
  { files: "api/src/webhook-client.ts", reason: "pushes to the events-target stream, not the bus" },
  { files: "connectors/src/host/live-status.ts", reason: "stream.status.observed is not renamed" },
  { files: "connectors/src/moderation/service.ts", reason: "moderation subjects are not renamed" },
  {
    files: "shared/common/golang/runtime/monitor/nats.go",
    reason: "health ping and heartbeat; the heartbeat spelling is a constant",
  },
  {
    files: "shared/common/typescript/runtime/monitor/nats.ts",
    reason: "health ping and heartbeat; the heartbeat spelling is a constant",
  },
  { files: "shared/common/typescript/runtime/utils.ts", reason: "heartbeat; the spelling is a constant" },
  { files: "barkloader/app/src/services/heartbeat.rs", reason: "heartbeat; the spelling is a constant" },
  {
    files: "barkloader/app/src/services/field_options.rs",
    reason: "request-reply answers on the caller's inbox subject",
  },
  {
    files: "barkloader/lib_sandbox/src/runtime/storage_event.rs",
    reason: "module.storage.<id>.changed is a hand-built subject",
  },
  { files: "workflow/health.go", reason: "workflow engine events with fixed spellings" },
  { files: "workflow/command_run_action.go", reason: "workflow engine events with fixed spellings" },
  { files: "workflow/internal/engine/engine.go", reason: "workflow engine events with fixed spellings" },
  { files: "connectors/src/chat/dispatcher.ts", reason: "events come from factories with fixed spellings" },
  { files: "api/src/stream-session-resolver.ts", reason: "session and stream-status events with fixed spellings" },
];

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

function routeFor(path: string): Route | undefined {
  return ROUTES.find((route) => path === route.files || (route.files.endsWith("/") && path.startsWith(route.files)));
}

const publishers = sourceFiles(REPO_ROOT).filter(
  (path) => !TEST_OR_GENERATED.test(path) && PUBLISH_CALL.test(read(path))
);

describe("no publisher bypasses the bus-name choice", () => {
  test("every file with a publish call calls a bus-name function or has a route", () => {
    const unrouted = publishers.filter((path) => !BUS_NAME_FUNCTION.test(read(path)) && routeFor(path) === undefined);
    expect(unrouted).toEqual([]);
  });

  test("every route still covers a publisher", () => {
    const stale = ROUTES.filter((route) => !publishers.some((path) => routeFor(path) === route));
    expect(stale.map((route) => route.files)).toEqual([]);
  });

  test("every routedBy file really chooses the spelling", () => {
    for (const route of ROUTES) {
      if (route.routedBy !== undefined) {
        expect(read(route.routedBy.file)).toMatch(route.routedBy.pattern);
      }
    }
  });

  test("every route says why or who", () => {
    for (const route of ROUTES) {
      expect(route.routedBy !== undefined || (route.reason ?? "") !== "").toBe(true);
    }
  });
});

describe("no source names a legacy spelling as the subject it publishes or requests", () => {
  test("a literal subject is already canonical", () => {
    const legacy: string[] = [];
    for (const path of sourceFiles(REPO_ROOT).filter((file) => !TEST_OR_GENERATED.test(file))) {
      for (const match of read(path).matchAll(LITERAL_SUBJECT_CALL)) {
        const subject = match[1] as string;
        if (canonicalName(subject) !== subject) {
          legacy.push(`${path}: ${subject}`);
        }
      }
    }
    expect(legacy).toEqual([]);
  });
});
