/**
 * The event rules runtime: what kind of event this is, whether it counts
 * toward a metric, alerts, is logged, wakes an engine, how long it is kept,
 * whether it is fresh, and who may publish or declare it.
 *
 * rules.gen.ts is generated from shared/common/contracts/event-rules.json;
 * this file is the hand-written runtime. The Go and Rust runtimes expose the
 * same functions and pass the same vectors in
 * shared/common/contracts/testdata/event-rules. See docs/contracts/event-rules.md.
 */
import {
  type Actor,
  type ActorPaths,
  ALERT_TAXONOMY_NOT_DEFAULT,
  ALERT_TAXONOMY_ROOT,
  type AmountPath,
  AUDIENCES,
  type DeclaredBy,
  DOMAINS,
  EVENT_SOURCES,
  type Facts,
  FRESHNESS_DEFAULT_MAX_AGE_MS,
  freshnessApplies,
  KINDS,
  type KindEntry,
  LIFECYCLES,
  NAMESPACES,
  type Namespace,
  ORIGINS,
  type Publisher,
  proxySubscription,
  RETENTION_CLASSES,
  RETENTION_MAX_AGE_MS,
  type RetentionClass,
  STATIC_ENTRIES,
  UNITS,
} from "./rules.gen";

export * from "./rules.gen";

export type RulesErrorCode =
  | "malformedEnvelope"
  | "unknownType"
  | "pattern"
  | "duplicateEntry"
  | "invalidEntry"
  | "malformedEmits";

export interface RulesError {
  readonly code: RulesErrorCode;
  readonly message: string;
}

export type RulesResult<T> =
  | { readonly ok: true; readonly value: T }
  | { readonly ok: false; readonly error: RulesError };

function ok<T>(value: T): RulesResult<T> {
  return { ok: true, value };
}

function fail<T>(code: RulesErrorCode, message: string): RulesResult<T> {
  return { ok: false, error: { code, message } };
}

type Payload = Record<string, unknown>;

function isPayload(value: unknown): value is Payload {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isOneOf<T extends string>(values: readonly T[], value: unknown): value is T {
  return typeof value === "string" && (values as readonly string[]).includes(value);
}

/** JavaScript's Number.MAX_SAFE_INTEGER bounds amounts in every runtime, so all three read the same amounts. */
function quantity(value: unknown): number | null {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0 ? value : null;
}

function text(value: unknown): string | null {
  return typeof value === "string" && value.length > 0 ? value : null;
}

/** The value at a dotted path of the payload, or undefined. */
function valueAt(data: Payload | null, path: string): unknown {
  let value: unknown = data;
  for (const key of path.split(".")) {
    if (!isPayload(value)) {
      return undefined;
    }
    value = value[key];
  }
  return value;
}

/**
 * The kind entries classify looks types up in: the static ones from the
 * rules and any added at run time, such as a module's own events.
 */
export class Catalog {
  private constructor(private readonly entries: ReadonlyMap<string, KindEntry>) {}

  /** The catalog of the rules this file was generated from; the generator refuses duplicates, so it cannot fail. */
  static static(): Catalog {
    return new Catalog(new Map(STATIC_ENTRIES.map((e) => [e.type, e])));
  }

  /**
   * This catalog with entries added. A type it already holds, or one listed
   * twice, is duplicateEntry: a second answer for one type must stop whoever
   * builds the catalog rather than shadow the first.
   */
  with(entries: readonly KindEntry[]): RulesResult<Catalog> {
    const next = new Map(this.entries);
    for (const entry of entries) {
      const problem = entryProblem(entry);
      if (problem !== null) {
        return fail("invalidEntry", problem);
      }
      if (next.has(entry.type)) {
        return fail("duplicateEntry", `duplicate kind entry ${JSON.stringify(entry.type)}`);
      }
      next.set(entry.type, entry);
    }
    return ok(new Catalog(next));
  }

  lookup(eventType: string): KindEntry | null {
    return this.entries.get(eventType) ?? null;
  }
}

function entryProblem(entry: KindEntry): string | null {
  if (entry.type === "" || isPattern(entry.type)) {
    return `type ${JSON.stringify(entry.type)} must name one event type`;
  }
  const axes: readonly [readonly string[], unknown][] = [
    [DOMAINS, entry.domain],
    [KINDS, entry.kind],
    [AUDIENCES, entry.audience],
    [UNITS, entry.unit],
    [ORIGINS, entry.origin],
    [RETENTION_CLASSES, entry.retention],
  ];
  if (axes.some(([values, value]) => !isOneOf(values, value))) {
    return `${JSON.stringify(entry.type)} has an axis value the rules do not define`;
  }
  if (entry.lifecycle !== null && !isOneOf(LIFECYCLES, entry.lifecycle)) {
    return `${JSON.stringify(entry.type)} has lifecycle ${JSON.stringify(entry.lifecycle)}`;
  }
  return null;
}

function optionalText(raw: Payload, key: string): string | null | undefined {
  const value = raw[key];
  if (value === undefined || value === null) {
    return null;
  }
  return typeof value === "string" ? value : undefined;
}

function parseActorPaths(raw: unknown): ActorPaths | null | undefined {
  if (raw === undefined || raw === null) {
    return null;
  }
  if (!isPayload(raw) || typeof raw.id !== "string") {
    return undefined;
  }
  const login = optionalText(raw, "login");
  const anonymousWhen = optionalText(raw, "anonymousWhen");
  if (login === undefined || anonymousWhen === undefined) {
    return undefined;
  }
  return { id: raw.id, login, anonymousWhen };
}

function parseAmountPath(raw: unknown): AmountPath | null | undefined {
  if (raw === undefined || raw === null) {
    return null;
  }
  return isPayload(raw) && typeof raw.path === "string" ? { path: raw.path } : undefined;
}

/** A kind entry from its JSON form, as the rules file and a module manifest write it. */
export function parseKindEntry(raw: unknown): RulesResult<KindEntry> {
  if (!isPayload(raw) || typeof raw.type !== "string") {
    return fail("invalidEntry", "a kind entry is an object with a string type");
  }
  const { domain, kind, audience, unit, origin, retention } = raw;
  const lifecycle = raw.lifecycle ?? null;
  const tallyPlatform = optionalText(raw, "tallyPlatform");
  const actor = parseActorPaths(raw.actor);
  const amount = parseAmountPath(raw.amount);
  const metricUnless = optionalText(raw, "metricUnless");
  const highVolume = raw.highVolume ?? false;
  if (
    !isOneOf(DOMAINS, domain) ||
    !isOneOf(KINDS, kind) ||
    !isOneOf(AUDIENCES, audience) ||
    !isOneOf(UNITS, unit) ||
    !isOneOf(ORIGINS, origin) ||
    !isOneOf(RETENTION_CLASSES, retention) ||
    (lifecycle !== null && !isOneOf(LIFECYCLES, lifecycle)) ||
    tallyPlatform === undefined ||
    metricUnless === undefined ||
    typeof highVolume !== "boolean" ||
    actor === undefined ||
    amount === undefined
  ) {
    return fail("invalidEntry", `${JSON.stringify(raw.type)} is not a valid kind entry`);
  }
  return ok({
    type: raw.type,
    domain,
    kind,
    audience,
    unit,
    origin,
    lifecycle,
    tallyPlatform,
    actor,
    amount,
    metricUnless,
    highVolume,
    retention,
  });
}

/** The entry of the one type a trigger names. */
export function kindFromTrigger(catalog: Catalog, trigger: string): RulesResult<KindEntry> {
  if (isPattern(trigger)) {
    return fail("pattern", `${JSON.stringify(trigger)} is a pattern`);
  }
  const entry = catalog.lookup(trigger);
  if (entry === null) {
    return fail("unknownType", `unknown event type ${JSON.stringify(trigger)}`);
  }
  return ok(entry);
}

const RFC3339 = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.(\d{1,9}))?(?:Z|([+-])(\d{2}):(\d{2}))$/;

function daysInMonth(year: number, month: number): number {
  return new Date(Date.UTC(year, month, 0)).getUTCDate();
}

/**
 * An RFC 3339 timestamp as Unix milliseconds, or null. Parsed by hand rather
 * than with Date.parse, which accepts other formats and overflows impossible
 * dates; the fraction is truncated to milliseconds, as the Go and Rust
 * runtimes do.
 */
function parseRFC3339(value: string): number | null {
  const m = RFC3339.exec(value);
  if (m === null) {
    return null;
  }
  const [year, month, day, hour, minute, second] = m.slice(1, 7).map(Number);
  if (month < 1 || month > 12 || day < 1 || day > daysInMonth(year, month) || hour > 23 || minute > 59 || second > 59) {
    return null;
  }
  let ms = Date.UTC(year, month - 1, day, hour, minute, second) + Number((m[7] ?? "").padEnd(3, "0").slice(0, 3));
  if (m[8] !== undefined) {
    const offsetHours = Number(m[9]);
    const offsetMinutes = Number(m[10]);
    if (offsetHours > 23 || offsetMinutes > 59) {
      return null;
    }
    const sign = m[8] === "+" ? 1 : -1;
    ms -= sign * (offsetHours * 60 + offsetMinutes) * 60_000;
  }
  return ms;
}

/** The actor `paths` names in `data`, or null when it names none: the id is missing or empty, or anonymousWhen is true. */
export function actorAt(paths: ActorPaths | null, data: unknown): Actor | null {
  return actorOf(paths, isPayload(data) ? data : null);
}

function actorOf(paths: ActorPaths | null, data: Payload | null): Actor | null {
  if (paths === null) {
    return null;
  }
  if (paths.anonymousWhen !== null && valueAt(data, paths.anonymousWhen) === true) {
    return null;
  }
  const id = text(valueAt(data, paths.id));
  if (id === null) {
    return null;
  }
  return { id, login: paths.login === null ? null : text(valueAt(data, paths.login)) };
}

function optionalString(envelope: Payload, key: string): string | null | undefined {
  const value = envelope[key];
  if (value === undefined || value === null) {
    return null;
  }
  return typeof value === "string" ? value : undefined;
}

/**
 * What the rules need to know about one CloudEvent envelope. An unknown type
 * is not an error: its facts have no entry and every policy answers false,
 * so a consumer never fails on an event it does not know. Whether the event
 * is simulated is the envelope's own `simulated` extension.
 */
export function classify(catalog: Catalog, envelope: unknown): RulesResult<Facts> {
  if (!isPayload(envelope) || typeof envelope.type !== "string" || envelope.type === "") {
    return fail("malformedEnvelope", "an envelope is an object with a non-empty string type");
  }
  const source = optionalString(envelope, "source");
  const platform = optionalString(envelope, "platform");
  const time = optionalString(envelope, "time");
  const data = envelope.data ?? null;
  if (source === undefined || platform === undefined || time === undefined || (data !== null && !isPayload(data))) {
    return fail("malformedEnvelope", "source, platform and time are strings and data an object");
  }
  let timeMs: number | null = null;
  if (time !== null && time !== "") {
    timeMs = parseRFC3339(time);
    if (timeMs === null) {
      return fail("malformedEnvelope", `time ${JSON.stringify(time)} is not an RFC 3339 timestamp`);
    }
  }
  const origin = optionalString(envelope, "origin");
  if (origin === undefined || (origin !== null && origin !== "" && !isOneOf(ENVELOPE_ORIGINS, origin))) {
    return fail("malformedEnvelope", "origin is a string naming an envelope origin");
  }
  const entry = catalog.lookup(envelope.type);
  return ok({
    entry,
    type: envelope.type,
    platform: platform === "" ? null : platform,
    simulated: envelope.simulated === true,
    exempt: entry?.metricUnless != null && valueAt(data, entry.metricUnless) === true,
    actor: entry === null ? null : actorOf(entry.actor, data),
    amount: entry?.amount ? quantity(valueAt(data, entry.amount.path)) : null,
    timeMs,
  });
}

/** Who produced an event: the `origin` envelope extension. Not `Origin`, which is who asserts a kind of event in the rules. */
export const ENVELOPE_ORIGINS = ["platform", "module", "engine", "dashboard", "workflow", "schedule"] as const;

export type EnvelopeOrigin = (typeof ENVELOPE_ORIGINS)[number];

export interface RetentionRule {
  readonly class: RetentionClass;
  /** null when the class keeps events forever. */
  readonly maxAgeMs: number | null;
}

/** How long the event log keeps the event; an unknown type is kept as a log event. */
export function retention(f: Facts): RetentionRule {
  const cls: RetentionClass = f.entry?.retention ?? "log";
  return { class: cls, maxAgeMs: RETENTION_MAX_AGE_MS[cls] };
}

/**
 * Whether an event is recent enough to act on at nowMs. Only events the
 * freshness rule applies to are judged, and one with no time cannot be.
 * maxAgeMs overrides the rules' default.
 */
export function isFresh(f: Facts, nowMs: number, maxAgeMs?: number): boolean {
  if (f.timeMs === null || !freshnessApplies(f)) {
    return true;
  }
  return nowMs - f.timeMs <= (maxAgeMs ?? FRESHNESS_DEFAULT_MAX_AGE_MS);
}

/**
 * Whether a taxonomy entry of a module trigger makes its event an alert that
 * is on by default: an entry under the alert root, except the not-default
 * entries and everything under them.
 */
export function isDefaultAlertTaxonomy(entry: string): boolean {
  if (!entry.startsWith(`${ALERT_TAXONOMY_ROOT}.`)) {
    return false;
  }
  return !ALERT_TAXONOMY_NOT_DEFAULT.some((off) => entry === off || entry.startsWith(`${off}.`));
}

/** Whether subject is a NATS subscription pattern: one of its tokens is a "*" or ">" wildcard. */
export function isPattern(subject: string): boolean {
  return subject.split(".").some((token) => token === "*" || token === ">");
}

/** The static types a platform proxy subscribes to on a sleeping engine's behalf, in catalog order. */
export function proxySubscriptions(): string[] {
  return staticTypes(proxySubscription);
}

/** The platform's own subscription types that can produce eventType; empty for an unknown type or platform. */
export function sources(eventType: string, platform: string): string[] {
  const source = EVENT_SOURCES.find((entry) => entry.type === eventType && entry.platform === platform);
  return source === undefined ? [] : [...source.natives];
}

/** The event types the platform's subscription type nativeType can produce, in catalog order. */
export function eventsFrom(platform: string, nativeType: string): string[] {
  return EVENT_SOURCES.filter((entry) => entry.platform === platform && entry.natives.includes(nativeType)).map(
    (entry) => entry.type
  );
}

/**
 * The platform's native subscription types a platform proxy relays: those
 * every event of which is in `proxySubscriptions()`, in catalog order. A
 * native that can also produce an event the proxy does not deliver, such as
 * Twitch's chat notifications, is left to the engine's own connection.
 */
export function proxyNatives(platform: string): string[] {
  const delivered = new Set(proxySubscriptions());
  const natives = [
    ...new Set(EVENT_SOURCES.filter((entry) => entry.platform === platform).flatMap((entry) => entry.natives)),
  ];
  return natives.filter((native) => eventsFrom(platform, native).every((eventType) => delivered.has(eventType)));
}

/**
 * The static types a policy answers true for, in catalog order, as it answers
 * for an event of the type with no platform that is not simulated: the type
 * lists consumers derive from a policy, such as the session total types.
 */
export function staticTypes(policy: (f: Facts) => boolean): string[] {
  return STATIC_ENTRIES.filter((entry) =>
    policy({
      entry,
      type: entry.type,
      platform: null,
      simulated: false,
      exempt: false,
      actor: null,
      amount: null,
      timeMs: null,
    })
  ).map((entry) => entry.type);
}

/** Where an installed module came from: uploaded or installed by a user, or bundled with the engine. */
export type Provenance = "user" | "system";

/**
 * Why a publish or declaration is refused: a subject no subject can be
 * (malformed), a command, a platform event (fired through a simulation
 * instead), an event the engine asserts itself, a new event outside every
 * namespace the module may declare in (unclaimed), or a claimed namespace that
 * is not one snake_case segment (claimMalformed) or that the engine already
 * uses (claimReserved).
 */
export type RefusalCode =
  | "malformed"
  | "command"
  | "platformEvent"
  | "reserved"
  | "unclaimed"
  | "claimMalformed"
  | "claimReserved";

export type Verdict =
  | { readonly ok: true }
  | { readonly ok: false; readonly code: RefusalCode; readonly namespace: string | null };

const ALLOWED: Verdict = { ok: true };

function refusalOf(ns: Namespace): Verdict {
  if (ns.kind === "command") {
    return { ok: false, code: "command", namespace: ns.prefix };
  }
  if (ns.origin === "platform") {
    return { ok: false, code: "platformEvent", namespace: ns.prefix };
  }
  return { ok: false, code: "reserved", namespace: ns.prefix };
}

/** Must refuse what isMalformedSubject in the Go runtime and is_malformed_subject in the Rust runtime refuse. */
function isMalformedSubject(subject: string): boolean {
  return /[*>\s\p{Cc}]/u.test(subject);
}

function namespaceHolds(prefix: string, eventType: string): boolean {
  return prefix.endsWith(".") ? eventType.startsWith(prefix) : eventType === prefix;
}

/**
 * Whether publisher may publish eventType. A namespace ending in "." holds
 * every name it starts, any other exactly its name, so "workflow.command.execute"
 * leaves "workflow.command.executed" open.
 */
export function mayPublish(publisher: Publisher, eventType: string): Verdict {
  if (isMalformedSubject(eventType)) {
    return { ok: false, code: "malformed", namespace: null };
  }
  const refusing = NAMESPACES.find((ns) => namespaceHolds(ns.prefix, eventType) && !ns.publishers.includes(publisher));
  return refusing === undefined ? ALLOWED : refusalOf(refusing);
}

/**
 * Whether function code of the module moduleId, of provenance, may publish
 * eventType. A system module may publish anything well-formed; any other module
 * may publish into its own namespace and into every namespace that lists the
 * "module" publisher.
 */
export function mayPublishAsModule(moduleId: string, provenance: Provenance, eventType: string): Verdict {
  if (isMalformedSubject(eventType)) {
    return { ok: false, code: "malformed", namespace: null };
  }
  if (provenance === "system") {
    return ALLOWED;
  }
  const refusing = NAMESPACES.find(
    (ns) =>
      namespaceHolds(ns.prefix, eventType) &&
      !ns.publishers.includes("module") &&
      !inOwnNamespace(ns, moduleId, eventType)
  );
  return refusing === undefined ? ALLOWED : refusalOf(refusing);
}

/**
 * Whether trigger lies in <prefix><moduleId>., the namespace a module
 * declares its own events in. A dotted id has none, or module "a" could
 * speak for module "a.b"; nor does an id the engine publishes under itself.
 */
function inOwnNamespace(ns: Namespace, moduleId: string, trigger: string): boolean {
  if (ns.ownNamespace === null || moduleId === "" || moduleId.includes(".")) {
    return false;
  }
  if (ns.ownNamespace.reservedSegments.includes(moduleId)) {
    return false;
  }
  const own = `${ns.prefix}${moduleId}.`;
  return trigger.startsWith(own) && trigger.length > own.length;
}

function mayDeclareIn(ns: Namespace, moduleId: string, trigger: string, provenance: Provenance): boolean {
  const declaredBy: DeclaredBy = ns.declaredBy;
  switch (declaredBy) {
    case "anyModule":
      return true;
    case "systemModule":
      return provenance === "system" || inOwnNamespace(ns, moduleId, trigger);
    case "noModule":
      return false;
  }
}

/**
 * Whether an already installed module of provenance with id moduleId may keep
 * trigger among the events it publishes. Every namespace matches as a prefix
 * here, stricter than mayPublish, since a manifest has no reason to declare a
 * near-twin of a reserved name. A module installed before declarations were
 * deny-by-default is held to this and nothing more.
 */
export function mayKeep(moduleId: string, trigger: string, provenance: Provenance): Verdict {
  const refusing = NAMESPACES.find(
    (ns) => trigger.startsWith(ns.prefix) && !mayDeclareIn(ns, moduleId, trigger, provenance)
  );
  return refusing === undefined ? ALLOWED : refusalOf(refusing);
}

/**
 * Whether a module of provenance with id moduleId that claims the namespace
 * claimed (if any) may declare trigger in a manifest it is installing.
 *
 * Deny by default: past what mayKeep allows, a name must lie in a namespace
 * the engine already holds (a listen on an engine event, or the module's own
 * "module.<id>.") or in "<claimed>.". A system module is exempt, as it is
 * everywhere. A malformed or engine-owned claim is refused whatever the
 * trigger.
 */
export function mayDeclare(moduleId: string, trigger: string, provenance: Provenance, claimed?: string): Verdict {
  if (claimed !== undefined) {
    const claim = mayClaim(claimed);
    if (!claim.ok) {
      return claim;
    }
  }
  const kept = mayKeep(moduleId, trigger, provenance);
  if (!kept.ok) {
    return kept;
  }
  if (
    provenance === "system" ||
    NAMESPACES.some((ns) => trigger.startsWith(ns.prefix)) ||
    (claimed !== undefined && trigger.startsWith(`${claimed}.`) && trigger.length > claimed.length + 1)
  ) {
    return ALLOWED;
  }
  return { ok: false, code: "unclaimed", namespace: trigger.split(".")[0] };
}

const SNAKE_SEGMENT = /^[a-z][a-z0-9]*(_[a-z0-9]+)*$/;

function rootOf(name: string): string {
  return name.split(".")[0];
}

function isEngineRoot(word: string): boolean {
  return (
    word === ALERT_TAXONOMY_ROOT ||
    NAMESPACES.some((ns) => rootOf(ns.prefix) === word) ||
    STATIC_ENTRIES.some((entry) => rootOf(entry.type) === word)
  );
}

/**
 * Whether a module may claim namespace: one lowercase snake_case segment that
 * no engine namespace, event type, axis value or alert root already starts
 * with. Uniqueness among installed modules is the host's to enforce.
 */
export function mayClaim(namespace: string): Verdict {
  if (!SNAKE_SEGMENT.test(namespace)) {
    return { ok: false, code: "claimMalformed", namespace };
  }
  if (isEngineRoot(namespace)) {
    return { ok: false, code: "claimReserved", namespace };
  }
  return ALLOWED;
}

/** The identity annotation on an emits field that names the viewer an event is about. */
const EMITS_IDENTITY_VIEWER = "viewer";

/** One field of a trigger's emits annotated as naming a viewer; `type` is the data shape type, "string" for one viewer. */
export interface ViewerField {
  readonly path: string;
  readonly type: string | null;
  readonly anonymousWhen: string | null;
  readonly displayName: string | null;
}

/**
 * The fields of a trigger's emits, a data shape in JSON, annotated
 * `"identity": "viewer"`, in order. Blank emits has none. A field that is not
 * an object with a non-empty string path is skipped, as the data shape parser
 * skips it.
 */
export function emitsViewerFields(emits: string): RulesResult<ViewerField[]> {
  if (emits.trim() === "") {
    return ok([]);
  }
  let shape: unknown;
  try {
    shape = JSON.parse(emits);
  } catch (err) {
    return fail("malformedEmits", `emits is not JSON: ${err instanceof Error ? err.message : String(err)}`);
  }
  if (!isPayload(shape) || !Array.isArray(shape.fields)) {
    return fail("malformedEmits", "emits is an object with a fields list");
  }
  const viewers: ViewerField[] = [];
  for (const field of shape.fields) {
    if (!isPayload(field) || field.identity !== EMITS_IDENTITY_VIEWER) {
      continue;
    }
    const path = text(field.path);
    if (path === null) {
      continue;
    }
    viewers.push({
      path,
      type: typeof field.type === "string" ? field.type : null,
      anonymousWhen: typeof field.anonymousWhen === "string" && field.anonymousWhen !== "" ? field.anonymousWhen : null,
      displayName: typeof field.displayName === "string" && field.displayName !== "" ? field.displayName : null,
    });
  }
  return ok(viewers);
}

/**
 * Where a trigger's events name their actor, read from its emits. `marked` is
 * false when no field is annotated as a viewer. A marked trigger names one
 * actor only through exactly one viewer field of type string; with several
 * viewer fields, or an array of viewers, `actor` is null: the trigger is about
 * viewers but names no single one to attribute to.
 */
export function emitsActor(emits: string): RulesResult<{ marked: boolean; actor: ActorPaths | null }> {
  const fields = emitsViewerFields(emits);
  if (!fields.ok) {
    return fields;
  }
  const [field, ...rest] = fields.value;
  if (field === undefined) {
    return ok({ marked: false, actor: null });
  }
  if (rest.length > 0 || field.type !== "string") {
    return ok({ marked: true, actor: null });
  }
  return ok({ marked: true, actor: { id: field.path, login: field.displayName, anonymousWhen: field.anonymousWhen } });
}
