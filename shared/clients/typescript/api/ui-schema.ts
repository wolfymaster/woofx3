// The one field-declaration vocabulary.
//
// A trigger's `schema`, an action's `schema`, a widget's `settingsSchema` and
// a module's `settings` all mean the same thing: "render these inputs, collect
// these values". They are therefore the same shape — a bare array of
// ConfigField — and there is exactly one spelling for every property.
//
// This was not always true. The four surfaces grew independently and diverged
// on every core property (`id`/`key`, `type`/`fieldType`, `label`/`name`,
// `defaultValue`/`default`), and the trigger/action parser accreted four
// accepted container shapes, three of which were never produced by anything.
// The cost was not theoretical: a widget declaring `{fields:[...]}` — the
// shape its author had learned from trigger schemas — silently rendered no
// settings at all.
//
// So there are no aliases here on purpose. An alias layer is what let those
// shapes coexist unnoticed; barkloader rejects anything else at install, which
// keeps this the only shape any consumer has to handle.
//
// What differs per surface is where the *value* is stored — module settings
// persist engine-side in `module_settings` and are read by sandboxed
// functions; trigger, action and widget values live UI-side in workflow
// definitions and scene instances. That difference is real and stays. It is
// not a reason to describe a field differently.

import type { ConditionOperator } from "./workflow-definition";

/**
 * Every accepted `type` token, in one place so the engine, the SDK and the
 * docs cannot drift. Closed: an unrecognised token is an author mistake worth
 * reporting, not an extension point.
 *
 * `text` and `toggle` are the spellings — not `string` and `boolean`, which
 * described the stored value rather than the control and only ever appeared on
 * module settings.
 *
 * `font` holds a CSS font-family list whose first family is the one asked for;
 * see google-fonts.ts for how a Google family in it reaches a widget.
 *
 * `theme` is never declared by a manifest: barkloader adds it, as the field
 * `THEME_SETTING_ID`, to a widget that declares a theme contract. Its value is
 * a theme's canonical id (`{moduleId}:theme:{id}`), or absent for the widget's
 * own look.
 *
 * `database_values` is an action parameter holding one value per column of
 * the database a sibling `resource_ref` field chooses, as
 * `{ <columnId>: "<text or ${...}>" }`. Its `source` is a
 * `databaseColumns` one naming that sibling.
 *
 * Mirrors `CONFIG_FIELD_TYPES` in barkloader's module_manifest.rs, which
 * checks the two lists match.
 */
export const CONFIG_FIELD_TYPES = [
  "number",
  "range",
  "text",
  "select",
  "media",
  "toggle",
  "color",
  "font",
  "asset",
  "resource_ref",
  "button",
  "layout",
  "list",
  "theme",
  "database_values",
] as const;

export type ConfigFieldType = (typeof CONFIG_FIELD_TYPES)[number];

/** The settings key of the theme picker barkloader adds to a themeable widget.
 *  Must match `THEME_SETTING_ID` in barkloader's module_manifest.rs. */
export const THEME_SETTING_ID = "theme";

/**
 * The types a `list` field's `itemFields` may use: controls that fit in one
 * row and hold a plain value. Mirrors `LIST_ITEM_FIELD_TYPES` in barkloader's
 * module_manifest.rs.
 */
export const LIST_ITEM_FIELD_TYPES = ["number", "text", "select", "toggle", "color"] as const;

/**
 * The places a widget can be put. A `layout` field places widgets of one
 * surface, and only widgets that list it. Mirrors `WIDGET_SURFACES` in
 * barkloader's module_manifest.rs.
 */
export const WIDGET_SURFACES = ["scene", "alert"] as const;

export type WidgetSurface = (typeof WIDGET_SURFACES)[number];

export function isWidgetSurface(raw: unknown): raw is WidgetSurface {
  return typeof raw === "string" && (WIDGET_SURFACES as readonly string[]).includes(raw);
}

/**
 * The comparisons a `number` field's `operators` may offer: the ones that read
 * as a phrase beside an amount ("at least 100 bits"). Mirrors
 * `COMPARISON_OPERATORS` in barkloader's module_manifest.rs, which checks the
 * two lists match.
 */
export const COMPARISON_OPERATORS = ["eq", "ne", "gt", "gte", "lt", "lte"] as const;

export type ComparisonOperator = (typeof COMPARISON_OPERATORS)[number];

export function isComparisonOperator(raw: unknown): raw is ComparisonOperator {
  return typeof raw === "string" && (COMPARISON_OPERATORS as readonly string[]).includes(raw);
}

export interface ConfigFieldOption {
  value: string;
  label: string;
}

export interface InternalConfigFieldSource {
  kind: "internal";
  request: {
    event: string;
    payload?: Record<string, unknown>;
  };
  timeoutMs?: number;
}

/** The names of the alert widgets placed on the user's scenes. */
export interface AlertWidgetsConfigFieldSource {
  kind: "alertWidgets";
}

/** The user's scenes; the value is the scene id. */
export interface ScenesConfigFieldSource {
  kind: "scenes";
}

/**
 * The widgets placed on one of the user's scenes; the value is the
 * placement id. Which scene is read from another field of the same form,
 * named by `sceneField`, whose source is `scenes`: a placement id means
 * nothing without its scene.
 */
export interface ScenePlacementsConfigFieldSource {
  kind: "scenePlacements";
  sceneField: string;
}

/**
 * The columns of the database a sibling `resource_ref` field of kind
 * `database` holds, named by `databaseField`; the value is a column id. On a
 * `select` it picks one column, on a `database_values` field it lays out one
 * input per column. Top-level fields only. Mirrors `DATABASE_COLUMNS_SOURCE`
 * in barkloader's module_manifest.rs.
 */
export interface DatabaseColumnsConfigFieldSource {
  kind: "databaseColumns";
  databaseField: string;
}

/** The streaming platforms; the value is a platform id. */
export interface PlatformsConfigFieldSource {
  kind: "platforms";
}

export type ConfigFieldSource =
  | { kind: "commands" }
  | PlatformsConfigFieldSource
  | InternalConfigFieldSource
  | AlertWidgetsConfigFieldSource
  | ScenesConfigFieldSource
  | ScenePlacementsConfigFieldSource
  | DatabaseColumnsConfigFieldSource;

/**
 * Shows a field only while the top-level sibling `field` holds one of the
 * `oneOf` values. Conditions go one level only: the sibling is itself always
 * shown, and a list row's `itemFields` take none.
 */
export interface VisibleWhen {
  field: string;
  oneOf: string[];
}

export interface ConfigField {
  /** Stable field id; the key the collected value is stored under. */
  id: string;
  label: string;
  type: ConfigFieldType;
  required?: boolean;
  placeholder?: string;
  unit?: string;
  /**
   * Required for `type: "select"` unless a `source` supplies the choices — a
   * select with nothing to select is a dead control. Beside an `internal`
   * source the options are pinned: the form lists them first and the fetched
   * options after, `mergePinnedOptions` dropping a fetched value a pinned one
   * already names. Values are distinct. Without a source the `defaultValue`
   * is one of them; with a source it is a string, since it may name a value
   * only the source knows.
   */
  options?: ConfigFieldOption[];
  source?: ConfigFieldSource;
  min?: number;
  max?: number;
  defaultValue?: unknown;
  mediaType?: "image" | "audio" | "video";
  /** For `type: "asset"` — filter the picker by `ManifestAsset.kind`. */
  kinds?: string[];
  /** Required for `type: "resource_ref"` — which resource kind the picker lists. */
  resourceKind?: string;
  /** Required for `type: "layout"` — whose widgets the layout places. */
  surface?: WidgetSurface;
  /**
   * Required for `type: "list"` — the fields of one row. The collected value
   * is an array of objects, each keyed by these fields' ids.
   */
  itemFields?: ConfigField[];
  /**
   * Present only on `type: "button"`, which collects no value and instead
   * fires a request: `{ kind: "internal", request: {...}, timeoutMs? }` or
   * `{ kind: "integration", integration: "..." }`. Opaque here and forwarded
   * for the consumer to interpret.
   */
  action?: unknown;
  /** Trigger config only — binds this field to a path in the event payload. */
  eventPath?: string;
  /**
   * Trigger config only — `"envelope"` when `eventPath` reads the envelope
   * around the event's data (`platform`), so the condition is saved on
   * `${trigger.platform}`. Absent means the data. Engines that predate this
   * property refuse the manifest at install.
   */
  scope?: "envelope";
  /** Trigger config only — the comparison emitted with this field's value. */
  operator?: ConditionOperator;
  /**
   * Trigger config only, `number` fields only — the comparisons the user
   * chooses between, e.g. `["gte", "eq"]` for "at least" or "exactly". The
   * chosen one is emitted instead of `operator`, which names the default and
   * is one of these. Barkloader requires at least two.
   */
  operators?: ComparisonOperator[];
  description?: string;
  hint?: string;
  /**
   * A JSON-encoded **example** of the event payload this field reads from,
   * rendered with syntax highlighting in the field's info popover so a user
   * authoring a path-style input can see what the data looks like.
   *
   * It is an illustration, not a declaration: nothing reads its keys, and it
   * may be partial or elided. The machine-readable answer to "which paths
   * exist" is the trigger's `emits` / the action's `returns` (see `DataShape`).
   */
  examplePayload?: string;
  /**
   * Trigger config only — the words a trigger `sentence` shows in place of
   * this field when it is set to "any". `""` drops that part of the sentence;
   * absent (or `null`) leaves the wording to the UI.
   */
  anyText?: string;
  /**
   * The words a trigger or action `sentence` shows in place of this field
   * while it is required and has no value yet. Non-empty when present.
   */
  missingText?: string;
  /**
   * Trigger config only — the words a `sentence` puts before this field's
   * value (`"on"` before a platform), left out with it when the field is "any".
   */
  prefix?: string;
  /**
   * Shown only while a sibling holds one of the listed values. A consumer
   * must drop a hidden field's value on save and skip its `required`.
   * Stored field lists carry `null` for an absent condition.
   * Engines that predate this property refuse the manifest at install.
   */
  visibleWhen?: VisibleWhen | null;
}

/**
 * Whether the form shows `field` given the form's current `values`. A field
 * with no condition is always shown; one with a condition is shown only when
 * the named sibling's value is a string listed in `oneOf`, so an unset sibling
 * hides it.
 */
export function isFieldVisible(field: ConfigField, values: Readonly<Record<string, unknown>>): boolean {
  const condition = field.visibleWhen;
  if (condition == null) {
    return true;
  }
  const current = values[condition.field];
  return typeof current === "string" && condition.oneOf.includes(current);
}

function isConfigFieldType(raw: unknown): raw is ConfigFieldType {
  return typeof raw === "string" && (CONFIG_FIELD_TYPES as readonly string[]).includes(raw);
}

/**
 * Parse a stored field-declaration JSON string into ConfigFields.
 *
 * Barkloader validates these at install, so anything stored should already be
 * well-formed; this stays defensive because a config form must render rather
 * than throw. An entry missing `id`, `label` or a recognised `type` is dropped
 * rather than repaired — a half-built control is worse than an absent one.
 *
 * Accepts only a bare array. An object is not unwrapped: `{fields:[...]}` and
 * friends were exactly the ambiguity this contract removes, and silently
 * accepting them again would let the divergence back in through the consumer.
 */
export function parseFieldList(raw: string | undefined | null): ConfigField[] {
  if (!raw) {
    return [];
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return [];
  }
  return Array.isArray(parsed) ? parseFieldEntries(parsed) : [];
}

/** `parseFieldList` for entries already parsed from JSON, such as a manifest's. */
export function parseFieldEntries(entries: unknown[]): ConfigField[] {
  const fields: ConfigField[] = [];
  for (const entry of entries) {
    if (typeof entry !== "object" || entry === null) {
      continue;
    }
    const candidate = entry as Partial<ConfigField>;
    if (
      typeof candidate.id !== "string" ||
      candidate.id.length === 0 ||
      typeof candidate.label !== "string" ||
      !isConfigFieldType(candidate.type)
    ) {
      continue;
    }
    if (candidate.type === "list") {
      // A list whose rows hold nothing it can render is a half-built control.
      const itemFields = Array.isArray(candidate.itemFields)
        ? parseFieldEntries(candidate.itemFields).filter((item) =>
            (LIST_ITEM_FIELD_TYPES as readonly string[]).includes(item.type)
          )
        : [];
      if (itemFields.length === 0) {
        continue;
      }
      fields.push({ ...(candidate as ConfigField), itemFields });
      continue;
    }
    fields.push(candidate as ConfigField);
  }
  return fields;
}

// ---------------------------------------------------------------------------
// Data shapes — what an event payload or an action result actually carries.
//
// Note the word: this is not a schema, and nothing is ever validated against
// it. It answers one question — "which paths can a workflow reference?" — for
// the variable picker. Calling it a schema would promise enforcement the
// engine does not perform, and would put it in the same bucket as
// configSchema / paramsSchema / settingsSchema, which are something else
// entirely: definitions of a form a user fills in.
//
// A ConfigField describes a form control; a DataShapeField describes a value
// that exists at runtime. Keeping them apart is the point:
//
//   - A trigger's configFields only become variables when they carry an
//     `eventPath`, so a trigger that emits payload keys it does not also
//     expose as config fields cannot advertise them at all.
//   - An action's result had no declaration that was not form-shaped, so it
//     inherited `label`, `placeholder` and `options` — vocabulary that means
//     nothing for a returned value — and could express neither a nested path
//     nor an example.
//
// Deliberately a flat list of path strings rather than full JSON Schema: it
// matches `${trigger.data.X}` / `${tasks.<id>.<key>}` access exactly, and is
// trivial to render.
// ---------------------------------------------------------------------------

export type DataShapeFieldType = "string" | "number" | "boolean" | "array" | "object" | "unknown";

export interface DataShapeField {
  /** Dot path into the value, e.g. `"user_name"` or `"channel.title"`. */
  path: string;
  type: DataShapeFieldType;
  /** A short plain name. A field without one belongs among further details. */
  label?: string;
  description?: string;
  example?: unknown;
  /** Marks the field as naming who the event is about. Only `"viewer"` exists. */
  identity?: string;
  /** Path of a boolean field that is true when the identity is withheld. */
  anonymousWhen?: string;
  /** Path of a string field holding the identity's human-readable name. */
  displayName?: string;
  /**
   * Every value the field can hold, when the set is closed. Only on a
   * `string` or `number` field, each value of that type; barkloader checks
   * both at install.
   */
  options?: DataShapeFieldOption[];
}

export interface DataShapeFieldOption {
  /** What the payload carries. */
  value: string | number;
  /** The words a person reads for it. */
  label: string;
}

export interface DataShape {
  /**
   * How one event reads as an alert: a template of `{path}` placeholders
   * naming paths in `fields`. Only on a trigger's `emits`.
   */
  summary?: string;
  /**
   * Secondary templates shown under `summary`, same grammar. A consumer drops
   * a detail whose placeholder values are missing, so one may name an
   * optional field.
   */
  details?: string[];
  fields: DataShapeField[];
}

function isDataShapeFieldOption(raw: unknown): raw is DataShapeFieldOption {
  if (typeof raw !== "object" || raw === null) {
    return false;
  }
  const { value, label } = raw as { value?: unknown; label?: unknown };
  return (typeof value === "string" || typeof value === "number") && typeof label === "string" && label.length > 0;
}

/**
 * A field with its `options` kept only when each one is well formed. A list
 * holding one malformed entry is dropped whole: offering the rest would hide
 * a value the field can hold, and a picker missing a value is worse than a
 * free-text box.
 */
function withWellFormedOptions(field: DataShapeField): DataShapeField {
  if (field.options === undefined) {
    return field;
  }
  const { options, ...rest } = field;
  if (Array.isArray(options) && options.length > 0 && options.every(isDataShapeFieldOption)) {
    return { ...rest, options: options.map(({ value, label }) => ({ value, label })) };
  }
  return rest;
}

/**
 * Parse a trigger's `emits` / an action's `returns` JSON string.
 *
 * Returns undefined for anything without a usable `fields` array — absent,
 * empty, or malformed. Undefined means "declared nothing", and callers fall
 * back to deriving variables from configFields exactly as they do today, so a
 * module that never declares a shape keeps working unchanged.
 *
 * Barkloader rejects a malformed shape at install time, so a stored value
 * should always be well-formed. This stays defensive anyway: it also parses
 * rows written before that validation existed, and a variable picker must
 * never throw.
 */
export function parseDataShape(raw: string | undefined | null): DataShape | undefined {
  if (!raw) {
    return undefined;
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return undefined;
  }
  if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) {
    return undefined;
  }
  const fields = (parsed as { fields?: unknown }).fields;
  if (!Array.isArray(fields)) {
    return undefined;
  }
  const valid = fields.filter(
    (field): field is DataShapeField =>
      typeof field === "object" &&
      field !== null &&
      typeof (field as DataShapeField).path === "string" &&
      (field as DataShapeField).path.length > 0
  );
  if (valid.length === 0) {
    return undefined;
  }
  const shape: DataShape = { fields: valid.map(withWellFormedOptions) };
  const { summary, details } = parsed as { summary?: unknown; details?: unknown };
  if (typeof summary === "string" && summary.length > 0) {
    shape.summary = summary;
  }
  if (Array.isArray(details)) {
    const kept = details.filter((detail): detail is string => typeof detail === "string" && detail.length > 0);
    if (kept.length > 0) {
      shape.details = kept;
    }
  }
  return shape;
}

/**
 * A select's pinned options followed by the fetched ones. A fetched option
 * whose value a pinned one already names is dropped, so the pinned label wins
 * and no value appears twice; a repeat within `fetched` keeps its first entry.
 */
export function mergePinnedOptions(
  pinned: readonly ConfigFieldOption[],
  fetched: readonly ConfigFieldOption[]
): ConfigFieldOption[] {
  const seen = new Set<string>();
  const merged: ConfigFieldOption[] = [];
  for (const option of [...pinned, ...fetched]) {
    if (seen.has(option.value)) {
      continue;
    }
    seen.add(option.value);
    merged.push(option);
  }
  return merged;
}
