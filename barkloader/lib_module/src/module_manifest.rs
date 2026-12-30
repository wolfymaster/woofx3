use anyhow::{Result, anyhow};
use lib_repository::{CreateFileRequest, Repository};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::collections::{BTreeMap, HashMap};
use tracing::{info, warn};

use super::db_proxy::CommandAccess;
use super::module_file::ModuleFile;
use super::module_layout::ModuleDirectory;

/// A trigger's or action's `topic`: what it is, never where it is shown.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(try_from = "serde_json::Value", into = "serde_json::Value")]
pub enum ManifestTopic {
    /// An id from `shared/common/contracts/categories.json`. One this engine
    /// does not know is kept, so a module can name a newer topic.
    Named(String),
    /// `false`: never offered to the user.
    NotOffered,
}

impl TryFrom<serde_json::Value> for ManifestTopic {
    type Error = String;

    fn try_from(value: serde_json::Value) -> std::result::Result<Self, Self::Error> {
        match value {
            serde_json::Value::String(id) if !id.trim().is_empty() => Ok(Self::Named(id)),
            serde_json::Value::Bool(false) => Ok(Self::NotOffered),
            other => Err(format!("`topic` must be a topic id or false, not {other}")),
        }
    }
}

impl From<ManifestTopic> for serde_json::Value {
    fn from(topic: ManifestTopic) -> Self {
        match topic {
            ManifestTopic::Named(id) => Self::String(id),
            ManifestTopic::NotOffered => Self::Bool(false),
        }
    }
}

/// How the UI offers a trigger or action. Flattened into both.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ManifestOffer {
    /// Absent means the entry is only found under its module.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub topic: Option<ManifestTopic>,
    /// Also list the entry in the shared category of its topic. An installed
    /// module's entry is under its module either way.
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub in_category: bool,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub icon: Option<String>,
    /// A short name for tight places, starting with the word that tells the
    /// entry apart from its neighbours. Absent means `name`.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub label: Option<String>,
}

impl ManifestOffer {
    fn to_input(&self) -> super::db_proxy::OfferJson {
        let (topic, not_offered) = match &self.topic {
            Some(ManifestTopic::Named(id)) => (id.clone(), false),
            Some(ManifestTopic::NotOffered) => (String::new(), true),
            None => (String::new(), false),
        };
        super::db_proxy::OfferJson {
            topic,
            not_offered,
            in_category: self.in_category,
            icon: self.icon.clone().unwrap_or_default(),
            label: self.label.clone().unwrap_or_default(),
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ManifestTrigger {
    pub id: String,
    pub name: String,
    #[serde(default)]
    pub description: String,
    /// Trigger transport / category (e.g. `eventbus`, `webhook`,
    /// `schedule`). Determines how the trigger is wired up at install
    /// time. Distinct from `event` (which is the NATS subject the
    /// trigger fires on for `eventbus` triggers).
    #[serde(rename = "type", default)]
    pub trigger_type: String,
    /// The NATS subject this trigger fires on (for `eventbus`-type
    /// triggers). Persisted as `triggers.event`. The trigger's `id` is
    /// the manifest-local identifier and is **not** the same as the
    /// subject — the two were conflated in earlier versions.
    #[serde(default)]
    pub event: String,
    /// Legacy UX / registry grouping (e.g. `platform.twitch`). Superseded by
    /// `taxonomy`; still accepted from older manifests and folded into
    /// `taxonomy` at registration time (see `resolve_taxonomy`).
    #[serde(default)]
    pub category: Option<String>,
    /// Open, multi-valued classification for the UI catalog — each entry a
    /// dotted hierarchical path (e.g. `platform.twitch.chat`,
    /// `function.chat`). Multiple entries express independent
    /// classification axes on the same trigger. Not validated against any
    /// fixed vocabulary; module authors are free to introduce new terms.
    #[serde(default)]
    pub taxonomy: Vec<String>,
    /// The fields a user fills in when wiring this trigger to a workflow.
    /// A bare array - see `ManifestConfigField`.
    #[serde(default)]
    pub schema: Option<Vec<ManifestConfigField>>,
    /// What `trigger.data` carries when this trigger fires:
    /// `{ "fields": [{ "path": "user_name", "type": "string" }] }`.
    ///
    /// Distinct from `schema`, which is the trigger's *configuration form*.
    /// Only config fields carrying an `eventPath` become workflow variables,
    /// so a trigger emitting payload keys it does not also expose as config
    /// fields has no way to advertise them without this. Absent means the
    /// builder falls back to deriving variables from `schema`, exactly as it
    /// does today.
    ///
    /// Not called a schema on purpose: nothing validates an event payload
    /// against it. It answers "which paths can be referenced".
    #[serde(default)]
    pub emits: Option<ManifestDataShape>,
    /// The platform the events of an eventbus trigger come from (`kofi`),
    /// stamped on each one the module publishes. Viewers are identified by
    /// `(platform, id)`, so naming one makes the event about a viewer of that
    /// platform. Absent publishes the event with no platform.
    #[serde(default)]
    pub platform: Option<String>,
    /// A one-line English template the UI renders for a configured instance
    /// of this trigger, e.g. `"{reward} is redeemed"`. Each `{fieldId}` names
    /// a field in `schema`; the UI substitutes the configured value, that
    /// field's `anyText`, or its `missingText`. Absent means the UI falls back
    /// to the trigger's name.
    #[serde(default)]
    pub sentence: Option<String>,
    /// When true, the UI lets the user create multiple bound instances ("variants")
    /// of this trigger, each with its own values for the `schema` fields. Used for
    /// triggers like cheer/subscribe/subscription.gift where the same event class
    /// fans out into per-tier or per-threshold workflows.
    #[serde(default)]
    pub allow_variants: bool,
    /// Manifest-local id of the function that handles inbound HTTP requests
    /// for a `type: "webhook"` trigger. Required for webhook triggers and
    /// rejected on every other type.
    #[serde(default)]
    pub handler: String,
    #[serde(flatten)]
    pub offer: ManifestOffer,
}

/// `ManifestTrigger::trigger_type` of a trigger fired by inbound HTTP through
/// its handler function rather than by an event on the bus.
pub const WEBHOOK_TRIGGER_TYPE: &str = "webhook";

/// Prefix of the reserved event every webhook trigger row carries. Nothing
/// publishes it; it keeps the row out of the eventbus namespace.
pub const WEBHOOK_EVENT_PREFIX: &str = "webhook.";

/// `ManifestSetting::setting_type` of a value the end user enters as a secret.
/// db-proxy seals it at rest and never returns it to the UI.
pub const SECRET_SETTING_TYPE: &str = "secret";

/// `ManifestSetting::setting_type` of a URL the end user enters. Its origin is
/// a destination the module's `ctx.http` may reach (`lib_sandbox::net`), so
/// the manifest cannot ship a value for it and module code cannot write it.
pub const URL_SETTING_TYPE: &str = "url";

/// `ManifestSetting::setting_type` of a link to a resource instance the end
/// user picks. Its value lets the module read and run that instance
/// (`lib_sandbox::resource_access`), so module code cannot write it.
pub const RESOURCE_REF_SETTING_TYPE: &str = "resource_ref";

/// Action implementation — discriminated by `type` (matches an engine
/// action handler). Each variant carries the handler-specific config at
/// the same JSON object level as `type`, mirroring how `TaskDefinition`
/// puts `wait`/`workflow`/etc. configs at the top level next to `type`.
///
/// New variants are added when new built-in action handlers ship in the
/// engine; modules don't add new variants — they instantiate existing
/// ones with module-specific config (e.g. a different function id).
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(tag = "type", rename_all = "snake_case")]
pub enum ManifestActionImpl {
    /// `type: "function"` — invokes a sandboxed module function via
    /// barkloader. The `function` field is the manifest-local function
    /// id; install resolves it to the function's canonical id.
    Function {
        /// Manifest-local function id, or a full canonical id for
        /// cross-module function references.
        function: String,
    },
    /// `type: "native"` — dispatches to a handler compiled into the
    /// workflow engine (`alert`, `print`), with no sandboxed function
    /// behind it. This is what lets those handlers be *declared* by a
    /// manifest instead of hand-registered in `workflow/app.go`.
    ///
    /// Restricted to system-provenance installs: an upload that could
    /// name an engine handler would be a way to bind workflow steps to
    /// arbitrary engine internals. Enforced in `manifest_validate`.
    Native {
        /// Engine action handler name, matching a `RegisterAction` call in
        /// the workflow engine.
        handler: String,
    },
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ManifestAction {
    pub id: String,
    pub name: String,
    #[serde(default)]
    pub description: String,
    /// Action handler + its handler-specific config. Flattened so the
    /// JSON has `{ "type": "function", "function": "..." }` rather than
    /// nesting under an `implementation` key.
    #[serde(flatten)]
    pub implementation: ManifestActionImpl,
    /// The fields a user fills in when wiring this action into a workflow
    /// step. A bare array - see `ManifestConfigField`. Distinct from a
    /// workflow step's `parameters`, which are the values a user supplies per
    /// invocation.
    #[serde(default)]
    pub schema: Vec<ManifestConfigField>,
    /// Open, multi-valued classification for the UI catalog. See
    /// `ManifestTrigger::taxonomy` for the shape/convention.
    #[serde(default)]
    pub taxonomy: Vec<String>,
    /// What this action's function hands back:
    /// `{ "fields": [{ "path": "next", "type": "number" }] }`. Feeds the
    /// workflow builder's `${stepId.field}` autocomplete.
    ///
    /// Replaces the older `outputs` key, which said the same thing in
    /// `ConfigField` shape — form vocabulary (`label`, `placeholder`,
    /// `options`) that means nothing for a returned value, and no way to
    /// express a nested path or an example.
    ///
    /// Not called a schema on purpose: the engine treats a function result as
    /// an opaque map and never validates it against this.
    #[serde(default)]
    pub returns: Option<ManifestDataShape>,
    /// A one-line English template the UI renders for a configured step that
    /// runs this action, e.g. `"Add {amount} to {counter}"`. Each `{fieldId}`
    /// names a field in `schema`; the UI substitutes the configured value or
    /// that field's `missingText` while it has none. Absent means the UI
    /// builds a sentence from the setting labels.
    #[serde(default)]
    pub sentence: Option<String>,
    /// Only a system module may use this action in a workflow or command.
    /// For actions that do what module code is not allowed to ask for through
    /// a sandbox capability, so an uploaded module cannot reach the same
    /// effect by shipping a workflow instead. Enforced by
    /// `manifest_validate::refuse_system_only_references`; declarable only by
    /// a system module.
    #[serde(default)]
    pub system_only: bool,
    #[serde(flatten)]
    pub offer: ManifestOffer,
}

/// One field a user fills in.
///
/// The same shape for a trigger's `schema`, an action's `schema`, a widget's
/// `settingsSchema` and a module's `settings` - all four mean "render this
/// input, collect this value", and described a field differently only because
/// they were built at different times. There are no accepted aliases: `key`,
/// `fieldType`, `name` and `default` are rejected, so every consumer handles
/// exactly one spelling.
///
/// Unknown properties are rejected rather than ignored, so a typo is reported
/// at install instead of silently rendering a control that misses half its
/// configuration.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct ManifestConfigField {
    /// Stable field id; the key the collected value is stored under.
    pub id: String,
    pub label: String,
    /// One of `CONFIG_FIELD_TYPES`. Validated at install rather than as a
    /// serde enum so an unrecognised token reports the offending field and
    /// the accepted set, instead of a bare "unknown variant".
    #[serde(rename = "type")]
    pub field_type: String,
    #[serde(default)]
    pub required: Option<bool>,
    #[serde(default)]
    pub placeholder: Option<String>,
    #[serde(default)]
    pub unit: Option<String>,
    #[serde(default)]
    pub options: Option<Vec<ManifestConfigFieldOption>>,
    /// Dynamic option source, e.g. a NATS request/reply descriptor. Opaque
    /// here and forwarded for the consumer to interpret.
    #[serde(default)]
    pub source: Option<serde_json::Value>,
    #[serde(default)]
    pub min: Option<f64>,
    #[serde(default)]
    pub max: Option<f64>,
    #[serde(default)]
    pub default_value: Option<serde_json::Value>,
    #[serde(default)]
    pub media_type: Option<String>,
    /// For `type: "asset"` - filter the picker by `ManifestAsset.kind`.
    #[serde(default)]
    pub kinds: Option<Vec<String>>,
    /// Required for `type: "resource_ref"` - which resource kind to list.
    #[serde(default)]
    pub resource_kind: Option<String>,
    /// Required for `type: "layout"` - the `WIDGET_SURFACES` token whose
    /// widgets the layout places.
    #[serde(default)]
    pub surface: Option<String>,
    /// Present only on `type: "button"`, which collects no value and instead
    /// fires a request. Opaque here.
    #[serde(default)]
    pub action: Option<serde_json::Value>,
    /// Required for `type: "list"` - the fields of one row. The collected
    /// value is an array of objects, each keyed by these fields' ids.
    #[serde(default)]
    pub item_fields: Option<Vec<ManifestConfigField>>,
    /// Trigger config only - binds this field to a path in the event payload.
    #[serde(default)]
    pub event_path: Option<String>,
    /// Trigger config only - what `eventPath` reads. Absent means the event's
    /// data; `EVENT_ENVELOPE_SCOPE` means the envelope around it, which holds
    /// what every event carries. Only `ENVELOPE_PATHS` can be read there.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub scope: Option<String>,
    /// Trigger config only - the comparison emitted with this field's value.
    #[serde(default)]
    pub operator: Option<String>,
    /// Trigger config only, `number` fields only - the comparisons the user
    /// chooses between (`["gte", "eq"]` offers "at least" and "exactly"). The
    /// chosen one is emitted instead of `operator`, which names the default
    /// and must be one of these. Each is one of `COMPARISON_OPERATORS`.
    #[serde(default)]
    pub operators: Option<Vec<String>>,
    #[serde(default)]
    pub description: Option<String>,
    #[serde(default)]
    pub hint: Option<String>,
    /// A JSON-encoded example of the event payload this field reads from,
    /// rendered in the field's info popover. An illustration, not a
    /// declaration - see `ManifestTrigger::emits` for the machine-readable one.
    #[serde(default)]
    pub example_payload: Option<String>,
    /// Trigger config only - the words a trigger `sentence` shows in place of
    /// this field when it is set to "any". An empty string drops that part of
    /// the sentence, which is distinct from absent: absent leaves the wording
    /// to the UI. Refused on an action field, which is never "any".
    #[serde(default)]
    pub any_text: Option<String>,
    /// The words a `sentence` shows in place of this field while it has no
    /// value: for a required field, until one is set; for an optional action
    /// field, whenever the step leaves it empty, so the words say what the
    /// action does then (`"the counter's step"`). Absent leaves the wording
    /// to the UI.
    #[serde(default)]
    pub missing_text: Option<String>,
    /// Trigger config only - the words a `sentence` puts before this field's
    /// value (`"on"` before a platform), left out with the value when the
    /// field is "any".
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub prefix: Option<String>,
    /// Shows the field only while a sibling holds one of the listed values.
    /// A consumer must drop a hidden field's value on save and skip its
    /// `required`. Not allowed inside `itemFields`.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub visible_when: Option<VisibleWhen>,
}

/// A `visibleWhen` condition: the field is shown while the top-level sibling
/// `field` holds one of the `one_of` values.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct VisibleWhen {
    /// The `id` of another top-level field of the same list.
    pub field: String,
    /// The values of that field that show this one; text, as a select's are.
    pub one_of: Vec<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct ManifestConfigFieldOption {
    pub value: String,
    pub label: String,
}

/// The accepted `type` tokens. Mirrors `CONFIG_FIELD_TYPES` in
/// `shared/clients/typescript/api/ui-schema.ts` - the two must not drift.
///
/// `text` and `toggle` rather than `string` and `boolean`: these name the
/// control, not the stored value, and the latter pair only ever appeared on
/// module settings.
///
/// `font` holds a CSS font-family list. A widget frame is told which of its
/// settings are fonts (`font_setting_ids`), so the scene manager can serve the
/// Google family the first entry names.
///
/// `theme` is in the list because consumers render it, but no manifest may
/// declare one: the engine adds it to a widget that declares a `theme`
/// contract (see `THEME_SETTING_ID`).
pub const CONFIG_FIELD_TYPES: [&str; 15] = [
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
];

/// The field type of an action parameter holding one value per column of a
/// database the action targets: `{ <columnId>: "<text or ${...}>" }`. Its
/// `source` names the sibling field choosing the database (see
/// `DATABASE_COLUMNS_SOURCE`).
pub const DATABASE_VALUES_FIELD_TYPE: &str = "database_values";

/// The `source` kind listing the columns of the database a sibling
/// `resource_ref` field holds: `{ "kind": "databaseColumns", "databaseField":
/// "<field id>" }`. Mirrors `DatabaseColumnsConfigFieldSource` in
/// `shared/clients/typescript/api/ui-schema.ts`.
pub const DATABASE_COLUMNS_SOURCE: &str = "databaseColumns";

/// The resource kind a `databaseColumns` source reads, declared by the
/// bundled woofx3 module.
pub const DATABASE_RESOURCE_KIND: &str = "database";

/// The comparisons a `number` field's `operators` may offer: the ones that
/// read as a phrase beside an amount ("at least 100 bits"). Mirrors
/// `COMPARISON_OPERATORS` in `shared/clients/typescript/api/ui-schema.ts` -
/// the two must not drift.
pub const COMPARISON_OPERATORS: [&str; 6] = ["eq", "ne", "gt", "gte", "lt", "lte"];

/// A config field's `scope` when its `eventPath` reads the event's envelope.
pub const EVENT_ENVELOPE_SCOPE: &str = "envelope";

/// The envelope attributes a trigger setting can filter on.
pub const ENVELOPE_PATHS: [&str; 1] = ["platform"];

/// The field type, and the settings key, of the theme picker the engine adds
/// to a widget that declares a `theme` contract. The stored value is a theme's
/// canonical id, or absent for the contract's defaults.
pub const THEME_FIELD_TYPE: &str = "theme";

/// The field type of a setting holding a CSS font-family list.
pub const FONT_FIELD_TYPE: &str = "font";
pub const THEME_SETTING_ID: &str = "theme";

/// The types a `list` field's `itemFields` may use: controls that fit in one
/// row and hold a plain value. A nested list, a picker that opens its own
/// dialog, or a button has no sensible place in a row.
pub const LIST_ITEM_FIELD_TYPES: [&str; 5] = ["number", "text", "select", "toggle", "color"];

/// The places a widget can be put. Mirrors `WIDGET_SURFACES` in
/// `shared/clients/typescript/api/ui-schema.ts` and `WidgetSurface` in the
/// module SDK.
pub const WIDGET_SURFACES: [&str; 2] = ["scene", "alert"];

/// The transition kinds the overlay plays on any widget's box. A widget may
/// not declare one of these as its own. Mirrors `HOST_TRANSITION_KINDS` in
/// @woofx3/scene's model/entity-types.ts.
pub const HOST_TRANSITION_KINDS: [&str; 7] =
    ["fade", "slide", "zoom", "bounce", "spin", "pop", "blur"];

/// The effect kinds the overlay plays on any widget's box. A widget may not
/// declare one of these as its own. Mirrors `HOST_EFFECT_KINDS` in
/// @woofx3/scene's model/entity-types.ts.
pub const HOST_EFFECT_KINDS: [&str; 6] = ["shake", "pulse", "float", "glow", "flash", "blur"];

/// The longest label a kind a widget declares for itself may carry.
pub const WIDGET_BEHAVIOR_LABEL_MAX: usize = 64;

/// A flat list of the paths a runtime value carries, with their types.
///
/// Deliberately not JSON Schema: it matches `${trigger.data.X}` /
/// `${tasks.<id>.<key>}` access exactly and renders straight into a variable
/// picker, which is the only question anything asks of it. Nothing validates a
/// payload or a function result against it, so it carries no `required`, no
/// nesting and no constraints — those would all be promises the engine does
/// not keep.
///
/// Unknown keys are rejected at parse, here and on each field: a misspelt
/// annotation such as `anonymouswhen` would otherwise be dropped and the
/// install would succeed without the behaviour the author asked for.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct ManifestDataShape {
    /// How one event reads as an alert, as a template of `{path}` placeholders
    /// naming paths in `fields`, e.g. `"{userName} redeemed {rewardTitle}"`.
    /// Only on a trigger's `emits`: a function result is never shown as an
    /// alert. Stored verbatim; the UI fills it from the event's data.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub summary: Option<String>,
    /// Up to `DATA_SHAPE_DETAILS_MAX` secondary templates shown under
    /// `summary`, same grammar. Each must hold a placeholder: the UI drops a
    /// detail whose values are missing, which is what lets a detail name an
    /// optional field, so a constant one would show on every alert.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub details: Option<Vec<String>>,
    #[serde(default)]
    pub fields: Vec<ManifestDataShapeField>,
}

/// The most `details` one shape may declare. An alert row has room for a
/// few short lines under its summary, not a payload dump.
pub const DATA_SHAPE_DETAILS_MAX: usize = 4;

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct ManifestDataShapeField {
    /// Dot path into the value, e.g. `"bits"` or `"channel.title"`.
    pub path: String,
    /// One of `DATA_SHAPE_FIELD_TYPES`. Validated at install time rather than
    /// as a serde enum so an unrecognised token reports the offending field
    /// and the accepted set, instead of a bare "unknown variant".
    #[serde(rename = "type")]
    pub field_type: String,
    /// A short plain name. A picker offers a field without one only among its
    /// further details.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub label: Option<String>,
    #[serde(default)]
    pub description: Option<String>,
    #[serde(default)]
    pub example: Option<serde_json::Value>,
    /// Marks this field as naming who the value is about, from
    /// `DATA_SHAPE_IDENTITIES`. Per-viewer facts take their subject from a
    /// field carrying `"viewer"`; an `array` field is a list of string ids
    /// naming several viewers.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub identity: Option<String>,
    /// Path of a `boolean` field in the same shape that is true when the
    /// identity is withheld (an anonymous cheer or gift), so nothing is
    /// attributed to whatever placeholder id the platform sends instead. On an
    /// `array` identity it applies to the whole event.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub anonymous_when: Option<String>,
    /// Path of a `string` field in the same shape carrying the identity's
    /// human-readable name. Only on a `string` identity: one name cannot name
    /// each viewer of an `array`.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub display_name: Option<String>,
    /// Every value the field can hold, each with the words a person reads for
    /// it, when the set is known and closed (a subscription tier, who made a
    /// workflow). Only on a `string` or `number` field, each value of that
    /// type. A condition editor offers these instead of a free-text box.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub options: Option<Vec<ManifestDataShapeFieldOption>>,
}

/// One value a data-shape field can hold. `value` is what the payload
/// carries, so it is a JSON string or number matching the field's `type`.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct ManifestDataShapeFieldOption {
    pub value: serde_json::Value,
    pub label: String,
}

/// The `type` tokens a field may carry alongside `options`: a closed set is
/// a set of scalars a condition can compare with `eq` or `in`.
pub const DATA_SHAPE_OPTION_FIELD_TYPES: [&str; 2] = ["string", "number"];

/// The accepted `identity` tokens for a data-shape field. Closed: each token
/// is something the engine keys state by, so a new one needs engine support
/// before a manifest can usefully name it.
pub const DATA_SHAPE_IDENTITIES: [&str; 1] = ["viewer"];

/// The `type` tokens a field may carry alongside `identity`: one string id, or
/// an array of string ids naming several subjects of the same event.
pub const DATA_SHAPE_IDENTITY_FIELD_TYPES: [&str; 2] = ["string", "array"];

/// The accepted `type` tokens for a data-shape field. Closed on purpose: this
/// drives a picker's rendering, so an unrecognised token is an author mistake
/// worth reporting rather than an extension point.
pub const DATA_SHAPE_FIELD_TYPES: [&str; 6] =
    ["string", "number", "boolean", "array", "object", "unknown"];

/// Serialize a declared shape for the wire, or `"{}"` when the manifest
/// declared none.
///
/// `"{}"` rather than `"null"`: the db column is NOT NULL and every consumer
/// parses this as an object, so "declared nothing" needs no null branch
/// anywhere. The gateway drops the `"{}"` again rather than forwarding it, so
/// an undeclared shape never reads as one declaring zero fields.
/// Serialize a field list for the wire, or `"[]"` when none was declared.
///
/// Always a bare array: the contract has one container shape, and re-emitting
/// what serde parsed is what guarantees it — an author cannot smuggle a
/// different one through, because anything else failed to deserialize.
fn encode_field_list(fields: Option<&[ManifestConfigField]>) -> String {
    match fields {
        Some(fields) => serde_json::to_string(fields).unwrap_or_else(|_| "[]".to_string()),
        None => "[]".to_string(),
    }
}

fn theme_setting_field() -> ManifestConfigField {
    ManifestConfigField {
        id: THEME_SETTING_ID.to_string(),
        label: "Theme".to_string(),
        field_type: THEME_FIELD_TYPE.to_string(),
        required: Some(false),
        placeholder: None,
        unit: None,
        options: None,
        source: None,
        min: None,
        max: None,
        default_value: None,
        media_type: None,
        kinds: None,
        resource_kind: None,
        surface: None,
        action: None,
        item_fields: None,
        event_path: None,
        scope: None,
        operator: None,
        operators: None,
        description: Some(
            "How this widget looks. Lists the installed themes made for it; none uses its own look."
                .to_string(),
        ),
        hint: None,
        example_payload: None,
        any_text: None,
        missing_text: None,
        prefix: None,
        visible_when: None,
    }
}

fn encode_data_shape(shape: Option<&ManifestDataShape>) -> String {
    match shape {
        Some(shape) => serde_json::to_string(shape).unwrap_or_else(|_| "{}".to_string()),
        None => "{}".to_string(),
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ManifestFunction {
    pub id: String,
    pub name: String,
    pub runtime: String,
    pub path: String,
    #[serde(default)]
    pub entry_point: Option<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ManifestCommand {
    pub id: String,
    pub name: String,
    pub pattern: String,
    #[serde(rename = "type")]
    pub pattern_type: String,
    /// A workflow the command runs as its one action. Mutually exclusive with
    /// `actions`.
    #[serde(default)]
    pub workflow: Option<String>,
    /// The actions the command runs, in order, stored as the command's
    /// actions exactly as declared. Same shape as a workflow's steps.
    /// Mutually exclusive with `workflow`.
    #[serde(default)]
    pub actions: Vec<ManifestWorkflowStep>,
    /// The least chat role that may invoke the command. A command without
    /// one is open to everyone in chat.
    #[serde(default)]
    pub required_role: Option<RequiredRole>,
}

/// The least chat role a viewer needs to invoke a module command. Roles form
/// a ladder, highest first: a role admits itself and every role above it, so
/// a moderator command is open to the broadcaster too. An unknown role fails
/// to parse, so a manifest can never ask for a role the engine would not
/// enforce.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum RequiredRole {
    Broadcaster,
    /// `mod` is the spelling the module docs once gave as an example.
    #[serde(alias = "mod")]
    Moderator,
    Vip,
    Subscriber,
    Follower,
    /// `public` is the spelling the module docs once gave as an example.
    #[serde(alias = "public")]
    Everyone,
}

impl RequiredRole {
    /// The access the command is registered with: the built-in groups whose
    /// members may invoke it, or public for `Everyone`. Group names must match
    /// the built-in groups seeded by db (db/database/models/builtin_groups.go).
    pub fn command_access(self) -> CommandAccess {
        match self {
            RequiredRole::Broadcaster => CommandAccess::Groups(&["broadcaster"]),
            RequiredRole::Moderator => CommandAccess::Groups(&["moderator", "broadcaster"]),
            RequiredRole::Vip => CommandAccess::Groups(&["vip", "moderator", "broadcaster"]),
            RequiredRole::Subscriber => {
                CommandAccess::Groups(&["subscriber", "vip", "moderator", "broadcaster"])
            }
            RequiredRole::Follower => CommandAccess::Groups(&[
                "follower",
                "subscriber",
                "vip",
                "moderator",
                "broadcaster",
            ]),
            RequiredRole::Everyone => CommandAccess::Public,
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(try_from = "RawWorkflowStep", rename_all = "camelCase")]
pub struct ManifestWorkflowStep {
    /// Optional explicit step id. When omitted, install generates
    /// `{moduleId}-{workflowId}-{index}`.
    pub id: Option<String>,
    /// Step ids this step must run after. Without it the engine is free to
    /// run adjacent steps concurrently, so a step that needs another's
    /// output has to say so rather than rely on array order.
    pub depends_on: Vec<String>,
    #[serde(flatten)]
    pub kind: ManifestStepKind,
}

/// The step types a manifest can declare. Field names are the ones the
/// workflow engine reads (`types.TaskDefinition`).
#[derive(Debug, Clone, Serialize)]
#[serde(tag = "type", rename_all = "lowercase")]
pub enum ManifestStepKind {
    Action {
        /// Manifest-local action id (or full canonical id for cross-module
        /// references). Resolved at install.
        action: String,
        /// Author-supplied values that flow to the action handler at
        /// runtime. Schema is action-handler defined.
        parameters: serde_json::Value,
    },
    #[serde(rename_all = "camelCase")]
    Condition {
        conditions: Vec<ManifestCondition>,
        condition_logic: ConditionLogic,
        on_true: Vec<String>,
        on_false: Vec<String>,
    },
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ManifestCondition {
    pub field: String,
    /// Passed through; the accepted spellings are owned by
    /// shared/common/golang/conditions.
    pub operator: String,
    /// Absent for `exists` and `not_exists`.
    #[serde(default)]
    pub value: serde_json::Value,
}

/// How a condition step combines its `conditions`.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum ConditionLogic {
    #[default]
    And,
    Or,
}

impl ManifestWorkflowStep {
    /// The action reference of an action step; `None` for other step types.
    pub fn action(&self) -> Option<&str> {
        match &self.kind {
            ManifestStepKind::Action { action, .. } => Some(action),
            ManifestStepKind::Condition { .. } => None,
        }
    }
}

/// A step as written, before its fields are checked against its `type`.
#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct RawWorkflowStep {
    id: Option<String>,
    #[serde(rename = "type")]
    step_type: Option<String>,
    #[serde(default)]
    depends_on: Vec<String>,
    action: Option<String>,
    #[serde(default)]
    parameters: serde_json::Value,
    conditions: Option<Vec<ManifestCondition>>,
    condition_logic: Option<ConditionLogic>,
    on_true: Option<Vec<String>>,
    on_false: Option<Vec<String>>,
}

impl TryFrom<RawWorkflowStep> for ManifestWorkflowStep {
    type Error = String;

    fn try_from(raw: RawWorkflowStep) -> std::result::Result<Self, String> {
        let label = match &raw.id {
            Some(id) => format!("step {id:?}"),
            None => "step without an id".to_string(),
        };
        let kind = match raw.step_type.as_deref().unwrap_or("action") {
            "action" => {
                if raw.conditions.is_some()
                    || raw.condition_logic.is_some()
                    || raw.on_true.is_some()
                    || raw.on_false.is_some()
                {
                    return Err(format!(
                        "{label}: `conditions`, `conditionLogic`, `onTrue` and `onFalse` belong on a step of type \"condition\""
                    ));
                }
                ManifestStepKind::Action {
                    action: raw
                        .action
                        .ok_or_else(|| format!("{label}: an action step needs `action`"))?,
                    parameters: raw.parameters,
                }
            }
            "condition" => {
                if raw.action.is_some() || !raw.parameters.is_null() {
                    return Err(format!(
                        "{label}: a condition step takes no `action` or `parameters`"
                    ));
                }
                let conditions = raw.conditions.unwrap_or_default();
                if conditions.is_empty() {
                    return Err(format!("{label}: a condition step needs `conditions`"));
                }
                ManifestStepKind::Condition {
                    conditions,
                    condition_logic: raw.condition_logic.unwrap_or_default(),
                    on_true: raw.on_true.unwrap_or_default(),
                    on_false: raw.on_false.unwrap_or_default(),
                }
            }
            other => {
                return Err(format!(
                    "{label}: unknown step type {other:?} (a manifest step is \"action\" or \"condition\")"
                ));
            }
        };
        Ok(Self {
            id: raw.id,
            depends_on: raw.depends_on,
            kind,
        })
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ManifestWorkflow {
    pub id: String,
    pub name: String,
    pub trigger: String,
    #[serde(default)]
    pub steps: Vec<ManifestWorkflowStep>,
    /// Open, multi-valued classification for the UI catalog. See
    /// `ManifestTrigger::taxonomy` for the shape/convention.
    #[serde(default)]
    pub taxonomy: Vec<String>,
}

/// A retired manifest surface, parsed only so that validation can reject it
/// by name.
///
/// `overlays[]` uploaded an entry file and wrote a ledger row, but no catalog
/// registration or serving route exists for it, so nothing can render one. What the field was reaching for is now
/// scenes -- a scene composes module-provided widgets and is addressed by an
/// overlay token minted in the UI, so a module contributes the widgets and the
/// operator composes the overlay.
///
/// Dropping the field outright would make serde ignore it silently, which is
/// how an author ends up depending on something that never resolves. Keeping
/// it parseable costs one struct and turns that silence into an error naming
/// the replacement.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct RetiredOverlay {
    #[serde(default)]
    pub id: String,
}

/// A static asset bundled with a module — typically image / audio /
/// video / font files that workflow authors reference from action
/// parameters. The engine uploads each declared asset into the
/// configured repository at install time (mirroring the function and
/// widget upload paths) and emits a `module.asset.registered` event so
/// the workflow editor can present an asset picker for actions whose
/// schema declares an `"asset"`-typed field.
///
/// Asset URL resolution (repository key → public CDN URL) is the
/// deployer's concern; the engine only declares "this file exists in
/// my repository at this path."
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ManifestAsset {
    /// Manifest-local id, scoped to this module. Combined with the
    /// module id at install to form `{moduleId}:asset:{id}`. Workflow
    /// definitions reference assets by canonical id, never by raw path.
    pub id: String,
    /// Display name for the asset picker.
    pub name: String,
    #[serde(default)]
    pub description: Option<String>,
    /// Relative path inside the module zip, e.g. `assets/bell.mp3`
    /// (the module root, not a directory implicitly named `assets/`).
    /// Resolved via `resolve_zip_file` at install time; the resulting
    /// bytes are written into the repository under
    /// `modules/{module_key}/{path}` — do not prepend another
    /// `assets/` segment, since `path` already carries it.
    pub path: String,
    /// Optional broad-category hint for the editor's UI filter:
    /// `"image" | "audio" | "video" | "font" | "data"`. Free-form;
    /// the engine doesn't validate values.
    #[serde(default)]
    pub kind: Option<String>,
    /// Optional MIME type override. When omitted, the deployer / CDN
    /// derives one from the file extension.
    #[serde(default)]
    pub content_type: Option<String>,
}

/// Resource-kind declaration. Lists the kinds of runtime instances this
/// module is the controller for — the K8s CRD analog. Each declared
/// kind enables `resource_ref(kind=...)` config fields elsewhere in the
/// system to pick instances of this kind, and lets the engine attribute
/// instance ownership at uninstall time.
///
/// The engine learns identity (kind name, owning module) but never
/// learns what the kind *means*. Mutation operations, value storage,
/// and validation all live in the owning module's functions / commands.
///
/// `schema` is the form shown when creating an instance of this kind - the
/// same `ManifestConfigField` list every other surface uses. The engine never
/// renders it and never validates an instance's value against it; it forwards
/// the declaration so the UI can build the form.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ManifestResourceKind {
    /// Open kind string. Validates per `validate_segment`
    /// (`[A-Za-z0-9._-]+`). Forms the middle segment of instance
    /// canonical ids: `{moduleId}:{kind}:{instanceId}`.
    pub kind: String,
    /// Display name (singular) shown in pickers and management UIs.
    pub name: String,
    #[serde(default)]
    pub description: Option<String>,
    /// Optional asset-or-icon canonical id for picker UX.
    #[serde(default)]
    pub icon: Option<String>,
    /// The fields a user fills in to create an instance of this kind.
    ///
    /// Was `valueSchema`, a JSON-Schema-ish blob describing the stored
    /// *value* (`{"type":"number","default":0}`). Its documented purpose was
    /// always to drive a create-form, but nothing could render it: a form
    /// needs an id, a label and a control type per input, none of which that
    /// shape carries. Declaring it as fields makes the stated purpose
    /// achievable and removes the last vocabulary that was not
    /// `ManifestConfigField`.
    #[serde(default)]
    pub schema: Vec<ManifestConfigField>,
    /// How the dashboard shows an instance's value at a glance.
    #[serde(default)]
    pub display: Option<ResourceKindDisplay>,
}

/// Hints for showing an instance of a kind. The engine never reads an
/// instance's value; these only tell the dashboard where to look in it.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct ResourceKindDisplay {
    /// The part of the value shown beside an instance's name: a dot-separated
    /// path of object keys and list indexes (`items`, `spin.item`). A list is
    /// shown as how many entries it holds. Absent means the whole value.
    #[serde(default)]
    pub summary: Option<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ModuleWidget {
    pub id: String,
    pub name: String,
    #[serde(default)]
    pub description: Option<String>,
    #[serde(default)]
    pub entry: Option<String>,
    #[serde(default)]
    pub assets: Option<String>,
    /// The fields a user fills in when placing this widget on a scene. A bare
    /// array - see `ManifestConfigField`. Values come back to the widget at
    /// render time as `widgetHost.settings`.
    #[serde(default)]
    pub settings_schema: Option<Vec<ManifestConfigField>>,
    /// Retired: parsed only so validation can reject a non-empty list by name
    /// rather than serde ignoring it. Scenes are only ever sent alerts, and
    /// alerts reach alert widgets by name, so an event type here routes
    /// nothing.
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub accepted_events: Vec<String>,
    /// Alert type strings the widget renders (e.g. `["follow"]`,
    /// `["raid"]`, `["follow", "cheer", "raid"]`). What the Convex scene
    /// manager filters on when wiring widgets to slot pipelines.
    #[serde(default)]
    pub alert_types: Vec<String>,
    /// Where this widget may be placed: `WIDGET_SURFACES` tokens. Omitted
    /// means a scene widget.
    #[serde(default = "default_widget_surfaces")]
    pub surfaces: Vec<String>,
    /// The surface this widget's placements host. An `"alert"` widget on a
    /// scene is the area alert layouts play in; the scene manager draws it,
    /// so it has no entry of its own.
    #[serde(default)]
    pub hosts_surface: Option<String>,
    /// Open, multi-valued UI classification, one dotted path per axis. See
    /// `ManifestTrigger::taxonomy` for the shape/convention. A catalog groups
    /// widgets on this rather than on the module that shipped them, so an
    /// author's `media.video` sits beside another module's.
    #[serde(default)]
    pub taxonomy: Vec<String>,
    /// Single-value UI grouping. Superseded by `taxonomy`; still accepted
    /// from older manifests and folded into `taxonomy` at registration time
    /// (see `resolve_taxonomy`).
    #[serde(default)]
    pub category: Option<String>,
    /// Transition kinds the widget plays on its own content (a text widget
    /// typing its letters in), offered beside the overlay's own kinds when a
    /// composition picks how the widget enters and leaves. The overlay hands
    /// them to the frame and the widget's CSS animates them from the marks
    /// the shim sets (`data-transition`, see the module SDK's
    /// widget-behaviors.ts). The overlay hands a widget only the kinds it
    /// declares here.
    #[serde(default)]
    pub transitions: Vec<ManifestWidgetBehaviorKind>,
    /// Effect kinds the widget plays on its own content while it is shown,
    /// offered beside the overlay's own effects. Played the same way as
    /// `transitions`, from the `data-effect` mark.
    #[serde(default)]
    pub effects: Vec<ManifestWidgetBehaviorKind>,
    /// Opts the widget into themes. Absent means the widget cannot be themed
    /// and nothing about it changes.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub theme: Option<WidgetThemeContract>,
}

/// A transition or effect kind a widget declares for its own content.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct ManifestWidgetBehaviorKind {
    /// What a behavior's `kind` names, and what the frame's `data-transition`
    /// or `data-effect` attribute is set to: a lowercase token.
    pub id: String,
    /// What an editor shows for it.
    pub label: String,
}

/// What a theme may change about a widget: named CSS variables and named
/// asset slots, each with a default. The defaults are the widget's own look,
/// so rendering with no theme selected and rendering with a theme that sets
/// nothing are the same.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct WidgetThemeContract {
    /// The compatibility key for themes, independent of the module version.
    /// Bumped only when a variable or slot changes incompatibly; a theme built
    /// for another version renders as the defaults.
    pub contract_version: u32,
    #[serde(default)]
    pub variables: Vec<ThemeVariable>,
    #[serde(default)]
    pub asset_slots: Vec<ThemeAssetSlot>,
}

/// One CSS custom property a theme may set, exposed to the widget as
/// `--theme-{id}`.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct ThemeVariable {
    pub id: String,
    /// One of `THEME_VARIABLE_TYPES`.
    #[serde(rename = "type")]
    pub variable_type: String,
    pub default: serde_json::Value,
}

/// A named place a theme may supply a file, exposed to the widget as
/// `--theme-asset-{id}: url(...)` and `host.theme.assets[id]`.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct ThemeAssetSlot {
    pub id: String,
    /// `THEME_ASSET_KINDS` tokens a file for this slot may be.
    pub kinds: Vec<String>,
    /// Module-root path of the file used when no theme fills the slot. Must
    /// lie inside the widget's `assets` directory, so it is served from the
    /// same place as the widget itself.
    #[serde(default)]
    pub default: Option<String>,
}

/// The value types a theme variable may take. A subset of the field
/// vocabulary: each one has an unambiguous CSS rendering.
pub const THEME_VARIABLE_TYPES: [&str; 3] = ["color", "text", "number"];

/// The kinds of file an asset slot may take, told apart by file extension.
pub const THEME_ASSET_KINDS: [&str; 4] = ["image", "video", "audio", "font"];

/// A theme for another widget (or one of this module's own): data only.
///
/// Unknown properties are rejected, which is what keeps a theme from carrying
/// functions, scripts or markup: there is nowhere to put them.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct ManifestTheme {
    pub id: String,
    pub name: String,
    #[serde(default)]
    pub description: Option<String>,
    /// The widget this theme is for, as `{moduleId}:widget:{id}`.
    pub target: String,
    /// Must equal the target contract's `contractVersion`.
    pub contract_version: u32,
    /// Contract variable id to value.
    #[serde(default)]
    pub variables: BTreeMap<String, serde_json::Value>,
    /// Contract asset slot id to the module-root path of a file in this zip.
    #[serde(default)]
    pub assets: BTreeMap<String, String>,
    /// Module-root path of a CSS file injected after the widget's own styles.
    #[serde(default)]
    pub stylesheet: Option<String>,
    /// Module-root path of an image the picker shows for this theme.
    #[serde(default)]
    pub preview: Option<String>,
}

impl ManifestTheme {
    /// Every file this theme ships, as module-root paths: what install
    /// uploads and what must be present in the zip.
    pub fn files(&self) -> Vec<&str> {
        let mut files: Vec<&str> = Vec::new();
        if let Some(stylesheet) = &self.stylesheet {
            files.push(stylesheet);
        }
        if let Some(preview) = &self.preview {
            files.push(preview);
        }
        files.extend(self.assets.values().map(String::as_str));
        files
    }

    /// Repository key a theme file is stored under. Theme files keep their
    /// module-root path beneath a per-theme directory, which `routes::assets`
    /// serves from the engine itself so a widget frame's CSP can hold.
    pub fn repository_key(
        &self,
        module_key: &str,
        version_dir: &str,
        rel_path: &str,
    ) -> Result<String> {
        let rel = normalize_rel_path(rel_path)?;
        ModuleDirectory::Themes.repository_key(
            module_key,
            version_dir,
            &format!("{}/{rel}", self.id),
        )
    }

    pub async fn upload_files<R: Repository>(
        &self,
        module_key: &str,
        version_dir: &str,
        files: &[ModuleFile],
        repository: &R,
    ) -> Result<()> {
        for rel in self.files() {
            let file = resolve_zip_file(files, rel).ok_or_else(|| {
                anyhow!(
                    "theme {}: file '{}' not found in module archive",
                    self.id,
                    rel
                )
            })?;
            let repo_key = self.repository_key(module_key, version_dir, rel)?;
            upload_content_addressed(
                repository,
                &repo_key,
                &file.contents,
                extension_for_path(rel),
            )
            .await?;
        }
        info!("Stored theme {} files for {}", self.id, module_key);
        Ok(())
    }
}

/// The kind of file a theme asset is, from its extension, or `None` for an
/// extension that is no `THEME_ASSET_KINDS` kind.
pub fn theme_asset_kind(path: &str) -> Option<&'static str> {
    let ext = std::path::Path::new(path)
        .extension()
        .and_then(|e| e.to_str())?
        .to_ascii_lowercase();
    match ext.as_str() {
        "png" | "jpg" | "jpeg" | "gif" | "webp" | "avif" | "svg" => Some("image"),
        "webm" | "mp4" | "m4v" | "mov" => Some("video"),
        "mp3" | "ogg" | "oga" | "wav" | "m4a" | "flac" | "aac" => Some("audio"),
        "woff" | "woff2" | "ttf" | "otf" => Some("font"),
        _ => None,
    }
}

fn default_widget_surfaces() -> Vec<String> {
    vec!["scene".to_string()]
}

/// Background task declared in the module manifest. Barkloader's internal
/// scheduler picks these up at module install / reload and fires the named
/// function on the given cron schedule for the lifetime of the module.
/// Tasks are purely runtime-managed — they are not persisted as workflow,
/// action, or trigger rows in the system database.
#[derive(Debug, Clone, Serialize, Deserialize, Default)]
#[serde(rename_all = "camelCase")]
pub struct ManifestBackgroundTask {
    pub id: String,
    /// Manifest-local function id to invoke (e.g. `"poll_current_track"`).
    pub function: String,
    /// Cron expression controlling the fire rate (e.g. `"*/30 * * * * *"`).
    pub schedule: String,
    #[serde(default)]
    pub description: String,
    /// Also fire once whenever the module is registered: boot, install,
    /// upgrade, enable. Cron alone never fires at startup, and a module that
    /// keeps deadlines needs a moment to re-arm them from its own storage,
    /// since the scheduler holds them only in memory.
    #[serde(default, alias = "run_on_load")]
    pub run_on_load: bool,
}

/// Upper bound on a deadline's `maxPending`. Deadlines live in memory, so
/// each declaration's budget is bounded at install rather than trusted.
pub const DEADLINES_MAX_PENDING_CAP: u32 = 1024;

/// A one-shot, point-in-time invocation a module may schedule from its own
/// functions with `ctx.schedule.at(id, key, whenMs, params)`. Only functions
/// declared here can be scheduled, so what a module can make the engine run
/// later is reviewable at install and bounded by `max_pending`.
#[derive(Debug, Clone, Serialize, Deserialize, Default)]
#[serde(rename_all = "camelCase")]
pub struct ManifestDeadline {
    pub id: String,
    /// Manifest-local function id invoked when an entry comes due.
    pub function: String,
    /// Most entries this deadline may hold at once. Zero, the value when the
    /// field is missing, fails validation: it is required.
    #[serde(default, alias = "max_pending")]
    pub max_pending: u32,
    #[serde(default)]
    pub description: String,
}

/// A module-level setting. `type` must be one of `CONFIG_FIELD_TYPES`.
///
/// Carries the same field vocabulary as every other surface but stays its own
/// struct, because the storage differs: these values persist engine-side in
/// `module_settings` keyed by `module_id` + `id`, read by sandboxed functions
/// as `ctx.module.settings`, where a trigger's or widget's values live
/// UI-side.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct ManifestSetting {
    pub id: String,
    pub label: String,
    #[serde(default)]
    pub description: String,
    #[serde(rename = "type")]
    pub setting_type: String,
    #[serde(default)]
    pub required: bool,
    #[serde(default)]
    pub default_value: Option<String>,
    /// Present only when `type: "button"` — `{ kind: "internal", request: {...},
    /// timeoutMs? } | { kind: "integration", integration: "..." }`. Opaque to
    /// the engine and forwarded verbatim so the UI can interpret it.
    /// `RegisterModuleSettings` skips settings with this present — buttons
    /// have no stored value.
    #[serde(default)]
    pub action: serde_json::Value,
    /// Required for `type: "resource_ref"`, and only allowed there: the kind
    /// of resource instance the setting links to (`timer`). The value is the
    /// linked instance's canonical id.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub resource_kind: Option<String>,
    /// Optional on a `resource_ref` setting: the instance install creates and
    /// links when the setting is still empty, so the module works without the
    /// streamer making one first. Created under the module that declares
    /// `resourceKind`, and reused when it already exists.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub create: Option<SettingResourceCreate>,
    /// Required for `type: "list"`, and only allowed there: the fields of one
    /// row, as on any other `list` field. The value is stored as a JSON array
    /// of objects keyed by these fields' ids, and read by functions as that
    /// array.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub item_fields: Option<Vec<ManifestConfigField>>,
}

/// The instance a `resource_ref` setting links at install when it is empty.
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct SettingResourceCreate {
    /// The instance id segment; the canonical id is
    /// `{declaring module}:{resourceKind}:{instanceId}`.
    pub instance_id: String,
    pub display_name: String,
    /// The instance's settings, in the shape the kind's `schema` describes.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub settings: Option<serde_json::Value>,
}

impl ManifestSetting {
    /// Returns the value to insert when no user value exists yet.
    pub fn resolved_default(&self) -> String {
        if let Some(v) = &self.default_value {
            return v.clone();
        }
        match self.setting_type.as_str() {
            "number" => "0".to_string(),
            "toggle" => "false".to_string(),
            "list" => "[]".to_string(),
            _ => String::new(),
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ModuleManifest {
    pub id: String,
    pub name: String,
    #[serde(default)]
    pub version: String,
    #[serde(default)]
    pub description: Option<String>,
    /// The one event namespace this module claims: its new events are named
    /// `<eventNamespace>.<name>`. One lowercase snake_case word no engine
    /// namespace, event type or axis value starts with, and unique among
    /// installed modules (the database enforces that). Without it a module
    /// declares new events only under `module.<id>.`. Top level only: nested
    /// structs refuse unknown fields, the manifest itself ignores them, which
    /// is what lets an engine that predates the field install the module.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub event_namespace: Option<String>,
    /// The oldest engine release that runs this module version: one exact
    /// semver version (`"0.88.0"`). The install and the boot load refuse the
    /// module on an older engine. Absent means no requirement; an engine that
    /// predates the field ignores it, like any other top-level field.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub min_engine_version: Option<String>,
    /// Manifest-declared author / publisher of the module. Preserved through
    /// the install round-trip so the UI catalog can surface it; absent for
    /// modules whose author predates this field.
    #[serde(default)]
    pub author: Option<String>,
    /// Legacy UI catalog grouping for the module as a whole (e.g.
    /// `platform`, `automation`). Superseded by `taxonomy`; still accepted
    /// from older manifests and folded into `taxonomy` at registration time
    /// (see `resolve_taxonomy`).
    #[serde(default)]
    pub category: Option<String>,
    /// Open, multi-valued classification for the UI catalog. See
    /// `ManifestTrigger::taxonomy` for the shape/convention.
    #[serde(default)]
    pub taxonomy: Vec<String>,
    #[serde(default)]
    pub triggers: Vec<ManifestTrigger>,
    #[serde(default)]
    pub actions: Vec<ManifestAction>,
    #[serde(default)]
    pub functions: Vec<ManifestFunction>,
    #[serde(default)]
    pub commands: Vec<ManifestCommand>,
    #[serde(default)]
    pub workflows: Vec<ManifestWorkflow>,
    #[serde(default)]
    pub widgets: Vec<ModuleWidget>,
    #[serde(default)]
    pub overlays: Vec<RetiredOverlay>,
    /// Static media bundled with the module — see [`ManifestAsset`]. The
    /// engine treats these as opaque blobs: writes them to the
    /// repository at install, lists them in the
    /// `module.asset.registered` webhook event, then steps out of the
    /// way. Action schemas reference them via `"asset"`-typed fields.
    #[serde(default)]
    pub assets: Vec<ManifestAsset>,
    /// Runtime-instance kind declarations — the K8s CRD analog. Other
    /// parts of the system (pickers, workflows, widgets) reference
    /// instances of these kinds by canonical id; the engine relies on
    /// the owning module to provide create / mutate / delete operations
    /// (typically as `commands` and `actions`).
    #[serde(default)]
    pub resources: Vec<ManifestResourceKind>,
    /// Background tasks declared by the module. The scheduler registers
    /// these at module install/reload and fires the referenced function on
    /// the given cron schedule until the module is unloaded or uninstalled.
    /// Accept both camelCase ("backgroundTasks") and snake_case ("background_tasks")
    /// since module authors commonly use either form.
    #[serde(default, alias = "background_tasks")]
    pub background_tasks: Vec<ManifestBackgroundTask>,
    /// One-shot invocations the module's functions may schedule; see
    /// [`ManifestDeadline`].
    #[serde(default)]
    pub deadlines: Vec<ManifestDeadline>,
    /// Module-level settings declared in the manifest. Registered into the
    /// `module_settings` table at install time. Values survive upgrades.
    #[serde(default)]
    pub settings: Vec<ManifestSetting>,
    /// Other modules this one needs installed: module id to a semver range
    /// (`"^1.2.0"`). Install fails when one is missing or out of range, and
    /// uninstalling a required module is refused while this one is installed.
    #[serde(default, skip_serializing_if = "BTreeMap::is_empty")]
    pub requires: BTreeMap<String, String>,
    /// Themes for widgets that declare a `theme` contract - see
    /// [`ManifestTheme`].
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub themes: Vec<ManifestTheme>,
    /// Privileged host functions this module's code may call, by permission
    /// id (`lib_sandbox::permissions`). Only known ids install; a call to a
    /// privileged function the module did not declare is refused.
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub permissions: Vec<String>,
    /// The hosts the module expects to use: DNS names, reached over `https`.
    /// A host is granted to the module's `ctx.http` like a `net:<host>`
    /// permission, shown for approval with the permissions, and allowed for
    /// images, media and fonts in the module's widget frames.
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub hosts: Vec<String>,
    /// OAuth providers the module's code calls through `ctx.oauth`; the
    /// engine keeps their tokens (`lib_sandbox::oauth`).
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub oauth: Vec<lib_sandbox::oauth::OAuthIntegration>,
    /// Things on the streamer's network the module reaches. Stored with the
    /// manifest (it is re-serialized at install), so the dashboard and
    /// sceneManager read it from `modules.manifest`.
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub local: Vec<crate::local_endpoint::LocalEndpoint>,
}

impl ModuleManifest {
    pub fn module_key(&self) -> &str {
        &self.id
    }

    /// The ID component used in the composite module_id.
    /// Uses the manifest `id` field if non-empty, otherwise falls back to
    /// lowercase snake_case of the module name.
    #[allow(dead_code)]
    pub fn id_component(&self) -> String {
        let trimmed = self.id.trim();
        if !trimmed.is_empty() {
            return trimmed.to_string();
        }
        to_snake_case(&self.name)
    }

    /// Compute the composite module_key: `{id}:{version}:{hash}` where hash is
    /// the first 7 characters of the SHA-256 hex digest of the zip bytes.
    #[allow(dead_code)]
    pub fn compute_module_key(&self, zip_bytes: &[u8]) -> String {
        let mut hasher = Sha256::new();
        hasher.update(zip_bytes);
        let hash = format!("{:x}", hasher.finalize());
        let short_hash = &hash[..7];
        format!("{}:{}:{}", self.id_component(), self.version, short_hash)
    }
}

#[allow(dead_code)]
fn dedup_preserve_order(items: &[String]) -> Vec<String> {
    let mut out: Vec<String> = Vec::with_capacity(items.len());
    let mut seen: std::collections::HashSet<String> = std::collections::HashSet::new();
    for s in items {
        if seen.insert(s.clone()) {
            out.push(s.clone());
        }
    }
    out
}

#[allow(dead_code)]
fn to_snake_case(s: &str) -> String {
    let mut result = String::new();
    for (i, c) in s.chars().enumerate() {
        if c.is_uppercase() {
            if i > 0 {
                result.push('_');
            }
            result.push(c.to_ascii_lowercase());
        } else if c.is_whitespace() || c == '-' {
            result.push('_');
        } else {
            result.push(c);
        }
    }
    result
}

/// Normalize a manifest- or zip-declared relative path and reject any `..`
/// segment. Every repository key derived from a manifest/zip path funnels
/// through here — rejecting traversal at this single point (rather than only
/// at the manifest-string validation layer) means a crafted zip *member
/// name* (not just a declared `entry`/`assets`/`path` config string) can
/// never produce a `..`-containing repository key, which `lib_repository`'s
/// file backend would otherwise honor via `PathBuf::join`, writing outside
/// the configured storage root.
pub fn normalize_rel_path(s: &str) -> Result<String> {
    let normalized = s
        .trim_start_matches("./")
        .replace('\\', "/")
        .trim_start_matches('/')
        .to_string();
    if normalized.split('/').any(|segment| segment == "..") {
        return Err(anyhow!("path must not contain `..` segments, got {:?}", s));
    }
    Ok(normalized)
}

pub fn resolve_zip_file<'a>(files: &'a [ModuleFile], rel_path: &str) -> Option<&'a ModuleFile> {
    let rel = normalize_rel_path(rel_path).ok()?;
    if rel.is_empty() {
        return None;
    }
    files.iter().find(|f| {
        let n = match normalize_rel_path(&f.name) {
            Ok(n) => n,
            Err(_) => return false,
        };
        n == rel || n.ends_with(&format!("/{rel}")) || rel.ends_with(&n)
    })
}

fn extension_for_path(path: &str) -> String {
    std::path::Path::new(path)
        .extension()
        .and_then(|e| e.to_str())
        .unwrap_or("bin")
        .to_string()
}

/// Writes `contents` to `repository` at `repo_key`, skipping the write
/// entirely if that exact key already exists.
///
/// `repo_key` is expected to already carry a version-scoped directory
/// segment (see `run_install`'s `version_dir`) ahead of the file's
/// relative path, so this is content-addressed at the *version* level:
/// re-running an install with byte-identical content (a retry, or a
/// rollback to a version whose files are still present) is a no-op
/// here, while a genuine version bump always writes to a fresh
/// directory rather than overwriting the previous version's bytes —
/// which is what makes rollback possible.
async fn upload_content_addressed<R: Repository>(
    repository: &R,
    repo_key: &str,
    contents: &[u8],
    extension: String,
) -> Result<()> {
    if repository.exists(repo_key).await.unwrap_or(false) {
        return Ok(());
    }
    let req = CreateFileRequest {
        content: Some(contents.to_vec()),
        extension: Some(extension),
        file_name: repo_key.to_string(),
    };
    let mut failed = Vec::new();
    repository.create([req], &mut failed).await?;
    if failed.is_empty() {
        Ok(())
    } else {
        Err(anyhow!("Failed to store file at {}", repo_key))
    }
}

impl ManifestFunction {
    pub async fn upload_to_repository<R: Repository>(
        &self,
        module_key: &str,
        version_dir: &str,
        files: &[ModuleFile],
        repository: &R,
    ) -> Result<String> {
        let file = resolve_zip_file(files, &self.path).ok_or_else(|| {
            anyhow!(
                "Function {}: path '{}' not found in module archive",
                self.id,
                self.path
            )
        })?;
        // Manifest paths are relative to the module root (e.g.
        // `functions/sendChatMessage.js`). Do not prepend another
        // `functions/` segment — that produced `functions/functions/...`.
        ModuleDirectory::Functions
            .require_path_inside(&self.path, &format!("function {}: `path`", self.id))?;
        let rel_in_module = normalize_rel_path(&self.path)?;
        let repo_key = format!("modules/{module_key}/{version_dir}/{rel_in_module}");
        let ext = extension_for_path(&self.path);
        upload_content_addressed(repository, &repo_key, &file.contents, ext).await?;
        info!("Stored function {} at {}", self.id, repo_key);
        Ok(repo_key)
    }
}

impl ManifestAsset {
    /// Resolve the asset's path inside the module zip and write the
    /// bytes into the engine's repository under
    /// `modules/{module_key}/{version_dir}/{rel_in_module}`. Mirror of
    /// `ManifestFunction::upload_to_repository` — same failure modes,
    /// same key shape. `rel_in_module` (== `self.path`, normalized)
    /// already carries whatever directory the author put the file
    /// under in the zip (conventionally `assets/`, e.g.
    /// `assets/bell.mp3`) — do not prepend another `assets/` segment
    /// here, that produces `assets/assets/...`.
    pub async fn upload_to_repository<R: Repository>(
        &self,
        module_key: &str,
        version_dir: &str,
        files: &[ModuleFile],
        repository: &R,
    ) -> Result<String> {
        let file = resolve_zip_file(files, &self.path).ok_or_else(|| {
            anyhow!(
                "Asset {}: path '{}' not found in module archive",
                self.id,
                self.path
            )
        })?;
        ModuleDirectory::Assets
            .require_path_inside(&self.path, &format!("asset {}: `path`", self.id))?;
        let rel_in_module = normalize_rel_path(&self.path)?;
        let repo_key = format!("modules/{module_key}/{version_dir}/{rel_in_module}");
        let ext = extension_for_path(&self.path);
        upload_content_addressed(repository, &repo_key, &file.contents, ext).await?;
        info!("Stored asset {} at {}", self.id, repo_key);
        Ok(repo_key)
    }

    /// Build the Twirp `AssetInput` JSON for bulk registration. Pairs
    /// the manifest fields with the engine-side `repository_key`
    /// produced by `upload_to_repository`.
    pub fn to_input(&self, repository_key: String) -> super::db_proxy::AssetInputJson {
        super::db_proxy::AssetInputJson {
            manifest_id: self.id.clone(),
            name: self.name.clone(),
            description: self.description.clone().unwrap_or_default(),
            manifest_path: self.path.clone(),
            repository_key,
            kind: self.kind.clone().unwrap_or_default(),
            content_type: self.content_type.clone().unwrap_or_default(),
        }
    }
}

/// Declared kinds as the db-proxy stores them, labels trimmed as validation
/// measured them.
fn behavior_kinds_input(
    kinds: &[ManifestWidgetBehaviorKind],
) -> Vec<super::db_proxy::WidgetBehaviorKindJson> {
    kinds
        .iter()
        .map(|kind| super::db_proxy::WidgetBehaviorKindJson {
            id: kind.id.clone(),
            label: kind.label.trim().to_string(),
        })
        .collect()
}

impl ManifestTrigger {
    /// Taxonomy for `RegisterTrigger` and install-time grouping: manifest
    /// `taxonomy` when non-empty, otherwise the legacy `category` (trimmed,
    /// wrapped in a single-element list) when set, otherwise transport/type
    /// (`type` field, e.g. `eventbus`) as a last resort.
    pub fn resolve_taxonomy(&self) -> Vec<String> {
        if !self.taxonomy.is_empty() {
            return self.taxonomy.clone();
        }
        match self
            .category
            .as_ref()
            .map(|s| s.trim())
            .filter(|s| !s.is_empty())
        {
            Some(category) => vec![category.to_owned()],
            None => vec![self.trigger_type.clone()],
        }
    }

    /// Build the Twirp TriggerInput JSON for bulk registration.
    ///
    /// The trigger row's `event` field is the actual NATS subject the
    /// trigger fires on — that's what publishers (Twitch adapter, etc.)
    /// emit on the bus and what workflows subscribe to. By today's
    /// manifest convention the `id` field also serves as that event
    /// subject; if we ever split the two we'll thread the separate event
    /// subject in here.
    ///
    /// Note: the trigger's *canonical id* (`{moduleId}:trigger:{id}`) is
    /// a separate concept used for reference tracking — it lives on the
    /// `module_resources` ledger and in workflow `$ref` fields, never on
    /// the trigger row itself.
    pub fn to_input(&self, module_id: &str) -> super::db_proxy::TriggerInputJson {
        let config_schema = encode_field_list(self.schema.as_deref());
        let transport = if self.trigger_type.is_empty() {
            "eventbus".to_string()
        } else {
            self.trigger_type.clone()
        };
        let handler = if self.trigger_type == WEBHOOK_TRIGGER_TYPE {
            format!("{module_id}:function:{}", self.handler.trim())
        } else {
            String::new()
        };
        super::db_proxy::TriggerInputJson {
            taxonomy: self.resolve_taxonomy(),
            name: self.name.clone(),
            description: self.description.clone(),
            event: self.event_subject(module_id),
            config_schema,
            emits: encode_data_shape(self.emits.as_ref()),
            sentence: self.sentence.clone().unwrap_or_default(),
            offer: self.offer.to_input(),
            allow_variants: self.allow_variants,
            manifest_id: self.id.clone(),
            transport,
            handler,
        }
    }

    /// The `event` stored on the trigger row. A webhook trigger gets a
    /// reserved placeholder that nothing publishes: it keeps the row off the
    /// `id` fallback below and out of the eventbus namespace.
    ///
    /// An eventbus trigger is stored under the name the manifest declares.
    pub fn event_subject(&self, module_id: &str) -> String {
        if self.trigger_type == WEBHOOK_TRIGGER_TYPE {
            return format!("{WEBHOOK_EVENT_PREFIX}{module_id}.{}", self.id);
        }
        // Older manifests put the subject in `id` and left `event` empty.
        let declared = if self.event.is_empty() {
            &self.id
        } else {
            &self.event
        };
        declared.clone()
    }
}

fn widget_asset_prefix(assets: &str) -> Result<String> {
    Ok(normalize_rel_path(assets)?
        .trim_end_matches('/')
        .to_string()
        + "/")
}

impl ModuleWidget {
    /// The wire-format alert_types this widget exposes to the Convex scene
    /// manager: the manifest's `alert_types`, order preserved, duplicates
    /// removed.
    pub fn resolved_alert_types(&self) -> Vec<String> {
        dedup_preserve_order(&self.alert_types)
    }

    /// The ids of the widget's `font` settings, in declaration order: the
    /// settings whose first family the scene manager offers to serve.
    pub fn font_setting_ids(&self) -> Vec<String> {
        self.settings_schema
            .iter()
            .flatten()
            .filter(|field| field.field_type == FONT_FIELD_TYPE)
            .map(|field| field.id.clone())
            .collect()
    }

    /// Normalize the manifest `entry` path relative to the widget asset
    /// root (the `assets` directory). The registered widget row and the
    /// repository both use this assets-relative form, so
    /// `modules/{module_key}/widgets/{id}/{entry}` is always a valid
    /// repository key for the entry file (design 5.2.5).
    ///
    /// Returns `Ok(None)` when no entry is declared. Errors when an
    /// entry is declared without an `assets` directory or points
    /// outside it — authoring constraint: `entry` must live inside
    /// `assets`.
    pub fn entry_relative_to_assets(&self) -> Result<Option<String>> {
        let Some(entry) = &self.entry else {
            return Ok(None);
        };
        let normalized = normalize_rel_path(entry)?;
        if normalized.is_empty() {
            return Err(anyhow!(
                "widget {}: `entry` must be a non-empty relative path",
                self.id
            ));
        }
        let Some(assets) = &self.assets else {
            return Err(anyhow!(
                "widget {}: `entry` {:?} requires an `assets` directory that contains it",
                self.id,
                entry
            ));
        };
        let prefix = widget_asset_prefix(assets)?;
        let rel = normalized.strip_prefix(&prefix).unwrap_or_default();
        if rel.is_empty() {
            return Err(anyhow!(
                "widget {}: `entry` {:?} must live inside the `assets` directory {:?}",
                self.id,
                entry,
                assets
            ));
        }
        Ok(Some(rel.to_string()))
    }

    /// Build the Twirp WidgetInput JSON for bulk registration. The engine
    /// db-proxy persists rows in `widgets` and emits the NATS outbox event
    /// that the api/ service forwards to Convex as `module.widget.registered`.
    ///
    /// `directory` is the manifest's `assets` bundle path (trimmed) — that's
    /// what sceneManager / Convex use to address widget files via the asset route.
    /// `entry` is assets-relative (see `entry_relative_to_assets`); empty
    /// means the consumer falls back to `index.html`.
    /// `settings_schema` is the manifest's `settingsSchema` value serialized;
    /// engine treats it opaquely.
    pub fn to_input(&self) -> super::db_proxy::WidgetInputJson {
        let description = self.description.clone().unwrap_or_default();
        let directory = self
            .assets
            .as_ref()
            .map(|a| {
                normalize_rel_path(a)
                    .map(|n| n.trim_end_matches('/').to_string())
                    .unwrap_or_else(|_| {
                        debug_assert!(
                            false,
                            "widget assets dir failed normalization after validation"
                        );
                        String::new()
                    })
            })
            .unwrap_or_default();
        let settings_schema = encode_field_list(Some(&self.settings_fields()));
        // Manifest validation rejects unnormalizable entries before any
        // registration runs, so the error arm is unreachable on the
        // install path; registering an empty entry there keeps this
        // projection infallible.
        let entry = match self.entry_relative_to_assets() {
            Ok(Some(rel)) => rel,
            Ok(None) => String::new(),
            Err(_) => {
                debug_assert!(false, "widget entry failed normalization after validation");
                String::new()
            }
        };
        super::db_proxy::WidgetInputJson {
            manifest_id: self.id.clone(),
            name: self.name.clone(),
            description,
            directory,
            alert_types: self.resolved_alert_types(),
            settings_schema,
            surfaces: self.surfaces.clone(),
            hosts_surface: self.hosts_surface.clone().unwrap_or_default(),
            taxonomy: self.resolve_taxonomy(),
            behavior_kinds: super::db_proxy::WidgetBehaviorKindsJson {
                transitions: behavior_kinds_input(&self.transitions),
                effects: behavior_kinds_input(&self.effects),
            },
            entry,
        }
    }

    /// The fields a placement of this widget collects: the declared
    /// `settingsSchema`, plus the theme picker when the widget declares a
    /// `theme` contract. Only a contract adds the picker, so a widget that
    /// never opted in never shows one.
    pub fn settings_fields(&self) -> Vec<ManifestConfigField> {
        let mut fields = self.settings_schema.clone().unwrap_or_default();
        if self.theme.is_some() {
            fields.push(theme_setting_field());
        }
        fields
    }

    /// Taxonomy for `RegisterWidgets`: manifest `taxonomy` when non-empty,
    /// otherwise the legacy `category` wrapped in a single-element list.
    ///
    /// Unlike a trigger's, this has no last-resort fallback: a widget has no
    /// transport or type to stand in for a classification, and an invented
    /// one would group widgets under a term no author wrote. An undeclared
    /// widget is left unclassified for the catalog to place.
    pub fn resolve_taxonomy(&self) -> Vec<String> {
        if !self.taxonomy.is_empty() {
            return self.taxonomy.clone();
        }
        match self
            .category
            .as_ref()
            .map(|s| s.trim())
            .filter(|s| !s.is_empty())
        {
            Some(category) => vec![category.to_owned()],
            None => Vec::new(),
        }
    }

    async fn upload_one_file<R: Repository>(
        &self,
        module_key: &str,
        version_dir: &str,
        file: &ModuleFile,
        rel_under_widget: &str,
        repository: &R,
    ) -> Result<String> {
        let rel = normalize_rel_path(rel_under_widget)?;
        let repo_key = ModuleDirectory::Widgets.repository_key(
            module_key,
            version_dir,
            &format!("{}/{rel}", self.id),
        )?;
        let ext = extension_for_path(&file.name);
        upload_content_addressed(repository, &repo_key, &file.contents, ext).await?;
        Ok(repo_key)
    }

    pub async fn upload_assets<R: Repository>(
        &self,
        module_key: &str,
        version_dir: &str,
        files: &[ModuleFile],
        repository: &R,
    ) -> Result<Vec<String>> {
        let mut keys = Vec::new();

        // The entry is stored at its assets-relative key — the same key
        // shape the assets-dir walk below produces — so the registered
        // `entry` always resolves as
        // `modules/{module_key}/{version_dir}/widgets/{id}/{entry}`
        // (design 5.2.5, extended with the version-scoped directory so a
        // module upgrade never overwrites a previous version's widget
        // files — every file belonging to one version shares the same
        // `version_dir`, so relative references between sibling files,
        // e.g. `index.html` linking `style.css`, keep resolving
        // correctly). Manifest validation already guarantees the entry
        // normalizes; failing here means upload ran without validation.
        let entry_rel = self.entry_relative_to_assets()?;
        let mut entry_uploaded = false;
        if let (Some(entry), Some(rel)) = (&self.entry, &entry_rel) {
            if let Some(f) = resolve_zip_file(files, entry) {
                keys.push(
                    self.upload_one_file(module_key, version_dir, f, rel, repository)
                        .await?,
                );
                entry_uploaded = true;
            } else {
                warn!("Widget {} entry '{}' not found in archive", self.id, entry);
            }
        }

        if let Some(assets_dir) = &self.assets {
            let prefix = widget_asset_prefix(assets_dir)?;
            for file in files {
                // Reject rather than skip: a `..`-containing zip member name
                // anywhere in the archive is never legitimate (no tool
                // produces one), so treat it as a corrupt/malicious archive
                // and fail the whole widget upload rather than silently
                // dropping the offending file.
                let n = normalize_rel_path(&file.name).map_err(|e| {
                    anyhow!("widget {}: invalid file name in archive: {e}", self.id)
                })?;
                if !n.starts_with(&prefix) {
                    continue;
                }
                let rel_under = n.strip_prefix(&prefix).unwrap_or(&n).to_string();
                if rel_under.is_empty() {
                    continue;
                }
                if entry_uploaded && Some(&rel_under) == entry_rel.as_ref() {
                    // Already stored by the entry pass above.
                    continue;
                }
                keys.push(
                    self.upload_one_file(module_key, version_dir, file, &rel_under, repository)
                        .await?,
                );
            }
        }

        Ok(keys)
    }
}

impl ManifestAction {
    /// Build the Twirp ActionInput JSON for bulk registration.
    ///
    /// `action_type` names the engine handler the row dispatches through and
    /// `resolved_call` is its invocation target; the install path derives both
    /// from the resolved `ManifestActionImpl`. A `function` action carries
    /// `type: "function"` and the canonical function id; a `native` action
    /// carries the handler name and an empty call, which is the shape
    /// `workflow/app.go` writes for the handlers it registers by hand.
    ///
    /// `type` is always written explicitly: the column default only fits
    /// `function` actions, so relying on it mislabels every other variant.
    pub fn to_input(
        &self,
        action_type: &str,
        resolved_call: &str,
    ) -> super::db_proxy::ActionInputJson {
        super::db_proxy::ActionInputJson {
            name: self.name.clone(),
            description: self.description.clone(),
            action_type: action_type.to_string(),
            call: resolved_call.to_string(),
            params_schema: encode_field_list(Some(&self.schema)),
            returns: encode_data_shape(self.returns.as_ref()),
            sentence: self.sentence.clone().unwrap_or_default(),
            offer: self.offer.to_input(),
            taxonomy: self.taxonomy.clone(),
            manifest_id: self.id.clone(),
        }
    }
}

/// A command as typed, `!` included or not, as the name db-proxy stores.
pub fn stored_command_name(typed: &str) -> String {
    typed.strip_prefix('!').unwrap_or(typed).to_lowercase()
}

impl ManifestCommand {
    /// The name the command is stored and matched under: its pattern without
    /// the leading `!`, in lowercase as db-proxy stores it.
    pub fn command_name(&self) -> String {
        stored_command_name(&self.pattern)
    }

    /// Who may invoke the command when it is first registered. A command
    /// without a `requiredRole` is public, so a manifest that never named a
    /// role keeps working for everyone in chat.
    pub fn command_access(&self) -> CommandAccess {
        self.required_role
            .map_or(CommandAccess::Public, RequiredRole::command_access)
    }

    /// The actions the manifest declared for the command, as db-proxy stores
    /// them.
    ///
    /// `resolved_workflow` is the canonical id of the workflow the command
    /// runs, when it declared `workflow`. `resolved_steps` holds the resolution
    /// of each of its `actions`, index for index. A command declaring neither
    /// runs nothing: it still matches and still announces itself on
    /// `command.<slug>.invoked` for workflows listening to it.
    pub fn actions_json(
        &self,
        module_name: &str,
        resolved_workflow: Option<&str>,
        resolved_steps: &[Option<ResolvedWorkflowStep>],
        asset_repo_keys: &HashMap<String, String>,
    ) -> Result<String> {
        if resolved_steps.len() != self.actions.len() {
            return Err(anyhow!(
                "command {} register: resolved_steps ({}) does not match actions ({})",
                self.id,
                resolved_steps.len(),
                self.actions.len(),
            ));
        }

        let actions = match resolved_workflow {
            Some(workflow) => serde_json::json!([{
                "id": "action-1",
                "type": "workflow",
                "workflow": { "workflowId": workflow, "waitUntilCompletion": false },
            }]),
            None => {
                let step_id_prefix = format!("{}-{}-", module_name, self.id);
                let tasks = self
                    .actions
                    .iter()
                    .enumerate()
                    .map(|(i, step)| {
                        step_to_task_json(
                            &step_id_prefix,
                            i,
                            step,
                            resolved_steps[i].as_ref(),
                            asset_repo_keys,
                        )
                    })
                    .collect::<Result<Vec<_>>>()?;
                serde_json::Value::Array(tasks)
            }
        };
        Ok(serde_json::to_string(&actions)?)
    }

    /// Registers the command as `command`, running `actions_json`.
    pub async fn register(
        &self,
        module_name: &str,
        db_proxy: &dyn super::db_proxy_client::ModuleDbProxy,
        command: &str,
        actions_json: &str,
    ) -> Result<()> {
        let access = self.command_access();
        db_proxy
            .register_command(&self.id, command, actions_json, module_name, access)
            .await?;

        info!(
            "Registered command: {} [{}] (command={}, access={:?})",
            self.name, self.id, command, access,
        );
        Ok(())
    }

    #[allow(dead_code)]
    pub async fn process(&self) -> Result<()> {
        info!(
            "command stub: id={} pattern={} (use register() instead)",
            self.id, self.pattern
        );
        Ok(())
    }
}

/// Resolution context for a single bundled workflow step.
///
/// `engine_action` names the workflow engine's registered action
/// handler (today always `"function"`, since that's the only handler
/// modules can target). `function_call` is the canonical function id
/// the handler invokes — emitted as the step's top-level `function`
/// field. `action_ref` is the source module action's canonical id —
/// emitted as `$ref` for the reference graph.
pub struct ResolvedWorkflowStep {
    pub action_ref: String,
    pub engine_action: String,
    pub function_call: Option<String>,
}

/// Prefix an author writes inside a workflow step's `parameters` to
/// reference one of this module's own declared assets, e.g.
/// `${asset:pleasure_sound}` where `pleasure_sound` matches an
/// `assets[].id` in the same manifest.
const ASSET_MARKER_PREFIX: &str = "${asset:";

/// Rewrite every `${asset:<id>}` marker in `value` (recursively, through
/// objects and arrays) into `${woofx3_asset_url:<repositoryKey>}`, baking
/// the module-qualified repository key directly into the persisted
/// workflow JSON at install time.
///
/// This exists because a workflow step's parameters can reach a widget
/// whose own `<base href>` belongs to a *different* module (e.g. the
/// bundled Audio widget playing a sound declared by the module that
/// triggered the alert) — a bare relative filename has no way to carry
/// "this belongs to module X" through to the browser. Baking the full
/// repository key in at install time, with a recognizable
/// `woofx3_asset_url:` prefix the workflow engine resolves via simple
/// string concatenation against `storage.baseUrl` (see
/// `workflow/internal/expression/resolver.go`), fixes that without
/// requiring the workflow engine to do a DB lookup at execution time.
///
/// Fails loudly — rather than leaving an unresolved `${asset:...}` marker
/// to break silently at runtime — if a marker references an asset id not
/// declared in this manifest's `assets[]`.
fn encode_asset_url_markers(
    value: &serde_json::Value,
    asset_repo_keys: &HashMap<String, String>,
) -> Result<serde_json::Value> {
    match value {
        serde_json::Value::String(s) => Ok(serde_json::Value::String(rewrite_asset_markers(
            s,
            asset_repo_keys,
        )?)),
        serde_json::Value::Array(items) => {
            let rewritten = items
                .iter()
                .map(|v| encode_asset_url_markers(v, asset_repo_keys))
                .collect::<Result<Vec<_>>>()?;
            Ok(serde_json::Value::Array(rewritten))
        }
        serde_json::Value::Object(map) => {
            let rewritten = map
                .iter()
                .map(|(k, v)| Ok((k.clone(), encode_asset_url_markers(v, asset_repo_keys)?)))
                .collect::<Result<serde_json::Map<String, serde_json::Value>>>()?;
            Ok(serde_json::Value::Object(rewritten))
        }
        other => Ok(other.clone()),
    }
}

fn rewrite_asset_markers(s: &str, asset_repo_keys: &HashMap<String, String>) -> Result<String> {
    if !s.contains(ASSET_MARKER_PREFIX) {
        return Ok(s.to_string());
    }
    let mut result = String::with_capacity(s.len());
    let mut rest = s;
    while let Some(start) = rest.find(ASSET_MARKER_PREFIX) {
        result.push_str(&rest[..start]);
        let after_prefix = &rest[start + ASSET_MARKER_PREFIX.len()..];
        let end = after_prefix.find('}').ok_or_else(|| {
            anyhow!(
                "unterminated ${{asset:...}} marker in workflow parameters: {:?}",
                s
            )
        })?;
        let asset_id = &after_prefix[..end];
        let repo_key = asset_repo_keys.get(asset_id).ok_or_else(|| {
            anyhow!(
                "workflow parameters reference ${{asset:{}}}, but no assets[] entry with that id exists in this manifest",
                asset_id
            )
        })?;
        result.push_str("${woofx3_asset_url:");
        result.push_str(repo_key);
        result.push('}');
        rest = &after_prefix[end + 1..];
    }
    result.push_str(rest);
    Ok(result)
}

/// Build the JSON for a single bundled workflow step. Output shape matches
/// `types.TaskDefinition` (workflow/internal/types/types.go). An action step:
///
/// ```json
/// {
///   "id": "...",
///   "type": "action",
///   "action": "function",                                    // engine handler
///   "function": "twitch_platform:function:play_alert",        // canonical fn id
///   "parameters": { ...author-supplied... },
///   "$ref": "twitch_platform:action:play_alert"               // graph metadata
/// }
/// ```
///
/// `function` lives at the top level (next to `action`), the same pattern as
/// `wait` / `workflow` configs on other step types. The resource_reference
/// extractor reads `$ref` (action) and `function` (function).
///
/// A condition step carries `conditions`, `conditionLogic`, `onTrue` and
/// `onFalse` as declared, and has nothing to resolve.
fn step_to_task_json(
    step_id_prefix: &str,
    step_index: usize,
    step: &ManifestWorkflowStep,
    resolved: Option<&ResolvedWorkflowStep>,
    asset_repo_keys: &HashMap<String, String>,
) -> Result<serde_json::Value> {
    // A declared id is what the author's own `${id.field}` references name, so
    // overwriting it silently breaks every cross-step reference in the
    // workflow. Generate one only when none was given.
    let step_id = match step.id.as_deref().map(str::trim).filter(|s| !s.is_empty()) {
        Some(declared) => declared.to_string(),
        None => format!("{step_id_prefix}{step_index}"),
    };

    // Serializing the kind yields `type` and the declared fields under the
    // names the engine reads.
    let serde_json::Value::Object(mut task) = serde_json::to_value(&step.kind)? else {
        return Err(anyhow!(
            "step {step_id}: kind did not serialize to an object"
        ));
    };
    match (&step.kind, resolved) {
        (ManifestStepKind::Action { parameters, .. }, Some(resolved)) => {
            task.insert("action".to_string(), resolved.engine_action.clone().into());
            if let Some(function) = &resolved.function_call {
                task.insert("function".to_string(), function.clone().into());
            }
            task.insert(
                "parameters".to_string(),
                encode_asset_url_markers(parameters, asset_repo_keys)?,
            );
            task.insert("$ref".to_string(), resolved.action_ref.clone().into());
        }
        (ManifestStepKind::Condition { .. }, None) => {
            if let Some(conditions) = task.get_mut("conditions") {
                *conditions = encode_asset_url_markers(conditions, asset_repo_keys)?;
            }
        }
        _ => {
            return Err(anyhow!(
                "step {step_id}: action resolution does not match the step type"
            ));
        }
    }
    task.insert("id".to_string(), step_id.into());
    if !step.depends_on.is_empty() {
        task.insert("dependsOn".to_string(), step.depends_on.clone().into());
    }
    Ok(serde_json::Value::Object(task))
}

/// Resolution context for a bundled workflow's trigger.
pub struct ResolvedWorkflowTrigger {
    /// Canonical id of the trigger declaration this workflow references —
    /// recorded as the trigger's `$ref` field for the reference graph.
    pub trigger_ref: String,
    /// The actual NATS subject the trigger fires on — baked into the
    /// persisted workflow's `trigger.event` so the workflow engine
    /// subscribes to the right subject without a runtime lookup.
    pub event_subject: String,
}

impl ManifestWorkflow {
    /// Register the workflow with the workflow service.
    ///
    /// The persisted workflow definition is self-contained for execution
    /// (engine reads `event` to subscribe and each step's `call` to
    /// invoke — no DB lookups at runtime) and carries `$ref` metadata on
    /// the trigger and each step so the `resource_references` extractor
    /// can build the workflow → trigger / action edges deterministically.
    pub async fn register(
        &self,
        module_name: &str,
        db_proxy: &dyn super::db_proxy_client::ModuleDbProxy,
        resolved_trigger: &ResolvedWorkflowTrigger,
        resolved_steps: &[Option<ResolvedWorkflowStep>],
        asset_repo_keys: &HashMap<String, String>,
    ) -> Result<()> {
        if resolved_steps.len() != self.steps.len() {
            return Err(anyhow!(
                "workflow {} register: resolved_steps ({}) does not match steps ({})",
                self.id,
                resolved_steps.len(),
                self.steps.len(),
            ));
        }

        let step_id_prefix = format!("{}-{}-", module_name, self.id);

        // Build the canonical step JSON used by every consumer of this
        // workflow: the workflow engine (via `_definition`), the
        // workflow_definitions.steps column (via `_steps`, which the
        // resource_reference extractor reads), and any future reader.
        // This is the single source of truth for what a step looks like
        // on the wire — keep it in sync with `types.TaskDefinition`
        // (workflow/internal/types/types.go) and with the `$ref` /
        // `call` reads in `resource_reference/extractor.go`.
        let tasks_json: Vec<serde_json::Value> = self
            .steps
            .iter()
            .enumerate()
            .map(|(i, s)| {
                step_to_task_json(
                    &step_id_prefix,
                    i,
                    s,
                    resolved_steps[i].as_ref(),
                    asset_repo_keys,
                )
            })
            .collect::<Result<Vec<_>>>()?;

        // Trigger JSON. `$ref` is reference metadata for the graph;
        // `type` and `event` are what the workflow engine consumes
        // to subscribe.
        let trigger_json = serde_json::json!({
            "$ref": resolved_trigger.trigger_ref,
            "type": "event",
            "event": resolved_trigger.event_subject,
        });

        // Single canonical workflow shape: `steps_json` and
        // `trigger_json` go directly to CreateWorkflowRequest. The
        // db service stores them verbatim into the workflow_definitions
        // columns; the engine reads them back via Workflow's
        // `steps_json` / `trigger_json` getters. The legacy typed
        // `WorkflowStep` proto field was removed.
        let steps_json_string = serde_json::to_string(&serde_json::Value::Array(tasks_json))
            .map_err(|e| anyhow!("marshal steps_json: {}", e))?;
        let trigger_json_string = serde_json::to_string(&trigger_json)
            .map_err(|e| anyhow!("marshal trigger_json: {}", e))?;

        // `created_by_ref` carries the stable manifest module id (not the
        // composite `{id}:{version}:{hash}` key) so upgrades upsert this
        // workflow in place instead of duplicating it on every version
        // bump — symmetric with the trigger / action / widget rows, which
        // upsert on `(created_by_type, created_by_ref, manifest_id)`.
        // `manifest_id` is the workflow's manifest-local id (e.g.
        // `follow-workflow`).
        let request = woofx3::db::workflow::CreateWorkflowRequest {
            name: format!("{}/{}", module_name, self.name),
            description: format!(
                "Module workflow: {} (trigger: {}, steps: {})",
                self.name,
                self.trigger,
                self.steps.len()
            ),
            enabled: true,
            variables: std::collections::HashMap::new(),
            on_success: String::new(),
            on_failure: String::new(),
            max_retries: 0,
            timeout_seconds: 0,
            created_by_type: "MODULE".to_string(),
            created_by_ref: module_name.to_string(),
            steps_json: steps_json_string,
            trigger_json: trigger_json_string,
            manifest_id: self.id.clone(),
            taxonomy: self.taxonomy.clone(),
        };

        db_proxy.register_workflow(request).await.map_err(|e| {
            anyhow!(
                "Failed to create workflow {}: {} (trigger={})",
                self.id,
                e,
                self.trigger
            )
        })?;

        info!(
            "Registered workflow: {} [{}] (trigger={}, steps={})",
            self.name,
            self.id,
            self.trigger,
            self.steps.len()
        );
        Ok(())
    }

    pub async fn process(&self) -> Result<()> {
        info!(
            "workflow stub: id={} trigger={} steps={} (use register() instead)",
            self.id,
            self.trigger,
            self.steps.len()
        );
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::db_proxy_client::FakeDbProxyClient;

    fn eventbus_trigger(id: &str, event: &str) -> ManifestTrigger {
        serde_json::from_value(serde_json::json!({
            "id": id, "name": id, "type": "eventbus", "event": event
        }))
        .expect("trigger")
    }

    #[test]
    fn test_event_subject_is_the_declared_name() {
        let cases = [
            ("named", "kofi.donation.received", "kofi.donation.received"),
            ("unknown", "mymod.thing.happened", "mymod.thing.happened"),
            ("wildcard", "kofi.*", "kofi.*"),
        ];
        for (case, declared, stored) in cases {
            let trigger = eventbus_trigger("t", declared);
            assert_eq!(trigger.event_subject("kofi"), stored, "{case}");
        }
    }

    #[test]
    fn test_event_subject_falls_back_to_the_id_and_keeps_the_webhook_placeholder() {
        assert_eq!(
            eventbus_trigger("kofi.donation.received", "").event_subject("kofi"),
            "kofi.donation.received"
        );
        let webhook: ManifestTrigger = serde_json::from_value(serde_json::json!({
            "id": "hook", "name": "Hook", "type": "webhook", "handler": "h"
        }))
        .expect("trigger");
        assert_eq!(webhook.event_subject("kofi"), "webhook.kofi.hook");
    }

    fn asset_map(pairs: &[(&str, &str)]) -> HashMap<String, String> {
        pairs
            .iter()
            .map(|(k, v)| (k.to_string(), v.to_string()))
            .collect()
    }

    #[test]
    fn encode_asset_url_markers_rewrites_a_bare_string() {
        let map = asset_map(&[(
            "pleasure_sound",
            "modules/wolfy_profile/assets/pleasure.mp3",
        )]);
        let value = serde_json::json!("${asset:pleasure_sound}");
        let result = encode_asset_url_markers(&value, &map).expect("rewrite");
        assert_eq!(
            result,
            serde_json::json!("${woofx3_asset_url:modules/wolfy_profile/assets/pleasure.mp3}")
        );
    }

    #[test]
    fn encode_asset_url_markers_leaves_unrelated_strings_untouched() {
        let map = asset_map(&[]);
        let value = serde_json::json!("<3 {primary}${trigger.data.userName}{primary} followed <3");
        let result = encode_asset_url_markers(&value, &map).expect("rewrite");
        assert_eq!(result, value);
    }

    #[test]
    fn encode_asset_url_markers_recurses_through_arrays_and_objects() {
        let map = asset_map(&[
            ("overlay", "modules/wm/assets/bit_overlay.json"),
            ("confetti", "modules/wm/assets/confetti2.gif"),
        ]);
        let value = serde_json::json!({
            "widget": "MediaWidget",
            "mediaUrl": ["${asset:overlay}", "${asset:confetti}"],
            "duration": 10,
        });
        let result = encode_asset_url_markers(&value, &map).expect("rewrite");
        assert_eq!(
            result,
            serde_json::json!({
                "widget": "MediaWidget",
                "mediaUrl": [
                    "${woofx3_asset_url:modules/wm/assets/bit_overlay.json}",
                    "${woofx3_asset_url:modules/wm/assets/confetti2.gif}"
                ],
                "duration": 10,
            })
        );
    }

    #[test]
    fn encode_asset_url_markers_rejects_unknown_asset_id() {
        let map = asset_map(&[]);
        let value = serde_json::json!("${asset:does_not_exist}");
        let err = encode_asset_url_markers(&value, &map).expect_err("must fail");
        assert!(err.to_string().contains("does_not_exist"));
    }

    #[test]
    fn encode_asset_url_markers_rejects_unterminated_marker() {
        let map = asset_map(&[]);
        let value = serde_json::json!("${asset:pleasure_sound");
        let err = encode_asset_url_markers(&value, &map).expect_err("must fail");
        assert!(err.to_string().contains("unterminated"));
    }

    #[test]
    fn parses_spec_manifest_json() {
        let j = r#"{
            "id": "test-mod",
            "name": "Test Mod",
            "version": "1.0.0",
            "triggers": [{ "id": "twitch.foo", "name": "Foo", "description": "d", "type": "eventbus" }],
            "functions": [{ "id": "f1", "name": "F1", "runtime": "lua", "path": "functions/f1.lua" }],
            "widgets": [{ "id": "w1", "name": "W", "entry": "widgets/w1/index.html" }]
        }"#;
        let m: ModuleManifest = serde_json::from_str(j).expect("parse");
        assert_eq!(m.module_key(), "test-mod");
        assert_eq!(m.functions.len(), 1);
        assert_eq!(m.functions[0].id, "f1");
    }

    #[test]
    fn manifest_preserves_author_and_category_through_round_trip() {
        let j = r#"{
            "id": "wolfy_profile",
            "name": "Wolfy profile",
            "version": "1.0.0",
            "author": "WolfyMaster LLC",
            "category": "platform"
        }"#;
        let m: ModuleManifest = serde_json::from_str(j).expect("parse");
        assert_eq!(m.author.as_deref(), Some("WolfyMaster LLC"));
        assert_eq!(m.category.as_deref(), Some("platform"));

        let s = serde_json::to_string(&m).expect("serialize");
        let reparsed: serde_json::Value = serde_json::from_str(&s).expect("reparse");
        assert_eq!(
            reparsed.get("author").and_then(|v| v.as_str()),
            Some("WolfyMaster LLC")
        );
        assert_eq!(
            reparsed.get("category").and_then(|v| v.as_str()),
            Some("platform")
        );
    }

    #[test]
    fn manifest_author_and_category_are_optional() {
        let j = r#"{
            "id": "m",
            "name": "M",
            "version": "1.0.0"
        }"#;
        let m: ModuleManifest = serde_json::from_str(j).expect("parse");
        assert!(m.author.is_none());
        assert!(m.category.is_none());
    }

    #[test]
    fn trigger_resolve_taxonomy_prefers_taxonomy_over_category() {
        let t: ManifestTrigger = serde_json::from_value(serde_json::json!({
            "id": "twitch.foo",
            "name": "Foo",
            "description": "d",
            "type": "eventbus",
            "category": "platform.twitch",
            "taxonomy": ["platform.twitch.chat", "function.chat"]
        }))
        .expect("parse");
        assert_eq!(
            t.resolve_taxonomy(),
            vec![
                "platform.twitch.chat".to_string(),
                "function.chat".to_string()
            ]
        );
    }

    #[test]
    fn trigger_resolve_taxonomy_falls_back_to_legacy_category() {
        let t: ManifestTrigger = serde_json::from_value(serde_json::json!({
            "id": "twitch.foo",
            "name": "Foo",
            "description": "d",
            "type": "eventbus",
            "category": "platform.twitch"
        }))
        .expect("parse");
        assert_eq!(t.resolve_taxonomy(), vec!["platform.twitch".to_string()]);
    }

    #[test]
    fn trigger_resolve_taxonomy_falls_back_to_type() {
        let t: ManifestTrigger = serde_json::from_value(serde_json::json!({
            "id": "twitch.foo",
            "name": "Foo",
            "description": "d",
            "type": "eventbus"
        }))
        .expect("parse");
        assert_eq!(t.resolve_taxonomy(), vec!["eventbus".to_string()]);
    }

    #[test]
    fn trigger_resolve_taxonomy_ignores_blank_category() {
        let t: ManifestTrigger = serde_json::from_value(serde_json::json!({
            "id": "twitch.foo",
            "name": "Foo",
            "description": "d",
            "type": "eventbus",
            "category": "   "
        }))
        .expect("parse");
        assert_eq!(t.resolve_taxonomy(), vec!["eventbus".to_string()]);
    }

    #[test]
    fn trigger_resolve_taxonomy_ignores_empty_taxonomy_array() {
        let t: ManifestTrigger = serde_json::from_value(serde_json::json!({
            "id": "twitch.foo",
            "name": "Foo",
            "description": "d",
            "type": "eventbus",
            "category": "platform.twitch",
            "taxonomy": []
        }))
        .expect("parse");
        assert_eq!(t.resolve_taxonomy(), vec!["platform.twitch".to_string()]);
    }

    #[test]
    fn trigger_to_input_projects_resolved_taxonomy() {
        let t: ManifestTrigger = serde_json::from_value(serde_json::json!({
            "id": "twitch.foo",
            "name": "Foo",
            "description": "d",
            "type": "eventbus",
            "taxonomy": ["platform.twitch.chat", "function.chat"]
        }))
        .expect("parse");
        assert_eq!(
            t.to_input("test_mod").taxonomy,
            vec![
                "platform.twitch.chat".to_string(),
                "function.chat".to_string()
            ]
        );
    }

    #[test]
    fn action_to_input_projects_taxonomy() {
        let a: ManifestAction = serde_json::from_value(serde_json::json!({
            "id": "play_alert",
            "name": "Play Alert",
            "type": "function",
            "function": "play_alert",
            "taxonomy": ["platform.govee", "function.lighting"]
        }))
        .expect("parse");
        assert_eq!(
            a.to_input("function", "play_alert").taxonomy,
            vec![
                "platform.govee".to_string(),
                "function.lighting".to_string()
            ]
        );
    }

    #[test]
    fn action_to_input_defaults_taxonomy_to_empty() {
        let a: ManifestAction = serde_json::from_value(serde_json::json!({
            "id": "play_alert",
            "name": "Play Alert",
            "type": "function",
            "function": "play_alert"
        }))
        .expect("parse");
        assert!(a.to_input("function", "play_alert").taxonomy.is_empty());
    }

    #[test]
    fn action_to_input_projects_returns() {
        let a: ManifestAction = serde_json::from_value(serde_json::json!({
            "id": "increment",
            "name": "Increment Counter",
            "type": "function",
            "function": "increment",
            "returns": {
                "fields": [
                    { "path": "next", "type": "number", "description": "New value" },
                    { "path": "previous", "type": "number" }
                ]
            }
        }))
        .expect("parse");
        let returns = a.to_input("function", "increment").returns;
        let parsed: serde_json::Value = serde_json::from_str(&returns).expect("valid json");
        assert_eq!(parsed["fields"][0]["path"], "next");
        assert_eq!(parsed["fields"][0]["type"], "number");
        assert_eq!(parsed["fields"][1]["path"], "previous");
    }

    #[test]
    fn action_to_input_defaults_returns_to_empty_object() {
        let a: ManifestAction = serde_json::from_value(serde_json::json!({
            "id": "play_alert",
            "name": "Play Alert",
            "type": "function",
            "function": "play_alert"
        }))
        .expect("parse");
        assert_eq!(a.to_input("function", "play_alert").returns, "{}");
    }

    // The old ConfigField-shaped `outputs` key is gone. A manifest still
    // carrying one parses fine and simply declares nothing, so an unmigrated
    // module installs rather than failing on a key it cannot know is dead.
    #[test]
    fn action_ignores_the_removed_outputs_key() {
        let a: ManifestAction = serde_json::from_value(serde_json::json!({
            "id": "increment",
            "name": "Increment Counter",
            "type": "function",
            "function": "increment",
            "outputs": [{ "id": "next", "label": "New value", "type": "number" }]
        }))
        .expect("parse");
        assert_eq!(a.to_input("function", "increment").returns, "{}");
    }

    #[test]
    fn trigger_to_input_projects_emits() {
        let t: ManifestTrigger = serde_json::from_value(serde_json::json!({
            "id": "channel_cheer",
            "name": "Cheer",
            "event": "bits.cheered",
            "emits": {
                "fields": [
                    { "path": "bits", "type": "number", "description": "Bits cheered" },
                    { "path": "user_name", "type": "string" }
                ]
            }
        }))
        .expect("parse");
        let emits = t.to_input("test_mod").emits;
        let parsed: serde_json::Value = serde_json::from_str(&emits).expect("valid json");
        assert_eq!(parsed["fields"][0]["path"], "bits");
        assert_eq!(parsed["fields"][0]["type"], "number");
        assert_eq!(parsed["fields"][1]["path"], "user_name");
    }

    #[test]
    fn trigger_to_input_keeps_identity_annotations_in_emits() {
        let t: ManifestTrigger = serde_json::from_value(serde_json::json!({
            "id": "channel_cheer",
            "name": "Cheer",
            "event": "bits.cheered",
            "emits": {
                "fields": [
                    {
                        "path": "userId",
                        "type": "string",
                        "identity": "viewer",
                        "anonymousWhen": "isAnonymous",
                        "displayName": "userName"
                    },
                    { "path": "isAnonymous", "type": "boolean" },
                    { "path": "userName", "type": "string" }
                ]
            }
        }))
        .expect("parse");
        let emits = t.to_input("test_mod").emits;
        let parsed: serde_json::Value = serde_json::from_str(&emits).expect("valid json");
        assert_eq!(parsed["fields"][0]["identity"], "viewer");
        assert_eq!(parsed["fields"][0]["anonymousWhen"], "isAnonymous");
        assert_eq!(parsed["fields"][0]["displayName"], "userName");
        let unannotated = parsed["fields"][1].as_object().expect("field is an object");
        assert!(!unannotated.contains_key("identity"), "{emits}");
        assert!(!unannotated.contains_key("anonymousWhen"), "{emits}");
        assert!(!unannotated.contains_key("displayName"), "{emits}");

        let reparsed: ManifestDataShape = serde_json::from_str(&emits).expect("round-trips");
        assert_eq!(reparsed.fields[0].identity.as_deref(), Some("viewer"));
        assert_eq!(
            reparsed.fields[0].anonymous_when.as_deref(),
            Some("isAnonymous")
        );
        assert_eq!(reparsed.fields[0].display_name.as_deref(), Some("userName"));
    }

    #[test]
    fn trigger_to_input_keeps_summary_and_details_in_emits() {
        let t: ManifestTrigger = serde_json::from_value(serde_json::json!({
            "id": "channel_redeem",
            "name": "Redeem",
            "event": "channel.redeem",
            "emits": {
                "summary": "{userName} redeemed {rewardTitle}",
                "details": ["\u{201c}{message}\u{201d}"],
                "fields": [
                    { "path": "userName", "type": "string" },
                    { "path": "rewardTitle", "type": "string" },
                    { "path": "message", "type": "string" }
                ]
            }
        }))
        .expect("parse");
        let emits = t.to_input("test_mod").emits;
        let reparsed: ManifestDataShape = serde_json::from_str(&emits).expect("round-trips");
        assert_eq!(
            reparsed.summary.as_deref(),
            Some("{userName} redeemed {rewardTitle}")
        );
        assert_eq!(
            reparsed.details,
            Some(vec!["\u{201c}{message}\u{201d}".to_string()])
        );
    }

    #[test]
    fn trigger_to_input_omits_absent_summary_and_details_from_emits() {
        let t: ManifestTrigger = serde_json::from_value(serde_json::json!({
            "id": "channel_cheer",
            "name": "Cheer",
            "event": "bits.cheered",
            "emits": { "fields": [{ "path": "bits", "type": "number" }] }
        }))
        .expect("parse");
        let emits = t.to_input("test_mod").emits;
        let parsed: serde_json::Value = serde_json::from_str(&emits).expect("valid json");
        let shape = parsed.as_object().expect("shape is an object");
        assert!(!shape.contains_key("summary"), "{emits}");
        assert!(!shape.contains_key("details"), "{emits}");
    }

    #[test]
    fn trigger_to_input_defaults_emits_to_empty_object() {
        let t: ManifestTrigger = serde_json::from_value(serde_json::json!({
            "id": "channel_cheer",
            "name": "Cheer",
            "event": "bits.cheered"
        }))
        .expect("parse");
        // "{}" rather than "null": the column is NOT NULL and every consumer
        // parses this as an object, so an undeclared shape reads as "declared
        // nothing" with no null branch anywhere. A trigger that never declares
        // one keeps deriving its variables from `schema`.
        assert_eq!(t.to_input("test_mod").emits, "{}");
    }

    #[test]
    fn trigger_to_input_projects_sentence_and_field_wording() {
        let t: ManifestTrigger = serde_json::from_value(serde_json::json!({
            "id": "channel_subscribe",
            "name": "Subscribe",
            "event": "subscription.started",
            "sentence": "Someone subs at {tier}",
            "schema": [{
                "id": "tier",
                "label": "Tier",
                "type": "text",
                "anyText": "any tier",
                "missingText": "a tier"
            }]
        }))
        .expect("parse");
        let input = t.to_input("test_mod");
        assert_eq!(input.sentence, "Someone subs at {tier}");
        let fields: serde_json::Value =
            serde_json::from_str(&input.config_schema).expect("valid json");
        assert_eq!(fields[0]["anyText"], "any tier");
        assert_eq!(fields[0]["missingText"], "a tier");
    }

    #[test]
    fn trigger_to_input_defaults_sentence_to_empty() {
        let t: ManifestTrigger = serde_json::from_value(serde_json::json!({
            "id": "channel_cheer",
            "name": "Cheer",
            "event": "bits.cheered"
        }))
        .expect("parse");
        assert_eq!(t.to_input("test_mod").sentence, "");
    }

    #[test]
    fn test_to_input_keeps_every_offer_state() {
        let cases = [
            (
                serde_json::json!({}),
                serde_json::json!({ "topic": "", "notOffered": false, "inCategory": false, "icon": "", "label": "" }),
            ),
            (
                serde_json::json!({ "topic": false }),
                serde_json::json!({ "topic": "", "notOffered": true, "inCategory": false, "icon": "", "label": "" }),
            ),
            (
                serde_json::json!({ "topic": "chat.send", "inCategory": true, "icon": "message", "label": "Send" }),
                serde_json::json!({ "topic": "chat.send", "notOffered": false, "inCategory": true, "icon": "message", "label": "Send" }),
            ),
        ];
        for (offer, want) in cases {
            let mut trigger = serde_json::json!({ "id": "t", "name": "T", "event": "e" });
            let mut action = serde_json::json!({
                "id": "a", "name": "A", "type": "native", "handler": "alert"
            });
            for entry in [&mut trigger, &mut action] {
                let entry = entry.as_object_mut().expect("object");
                entry.extend(offer.as_object().expect("object").clone());
            }
            let trigger: ManifestTrigger = serde_json::from_value(trigger).expect("parse trigger");
            let action: ManifestAction = serde_json::from_value(action).expect("parse action");
            let trigger = serde_json::to_value(trigger.to_input("mod")).expect("serialize");
            let action = serde_json::to_value(action.to_input("alert", "")).expect("serialize");
            assert_eq!(trigger["offer"], want, "trigger with {offer}");
            assert_eq!(action["offer"], want, "action with {offer}");
        }
    }

    #[test]
    fn action_to_input_projects_sentence() {
        let a: ManifestAction = serde_json::from_value(serde_json::json!({
            "id": "increment",
            "name": "Increment",
            "type": "function",
            "function": "increment",
            "sentence": "Add {amount} to {counter}",
            "schema": [
                { "id": "counter", "label": "Counter", "type": "text" },
                { "id": "amount", "label": "Amount", "type": "number" }
            ]
        }))
        .expect("parse");
        let input = a.to_input("function", "mod:function:increment");
        assert_eq!(input.sentence, "Add {amount} to {counter}");
    }

    #[test]
    fn action_to_input_defaults_sentence_to_empty() {
        let a: ManifestAction = serde_json::from_value(serde_json::json!({
            "id": "alert",
            "name": "Alert",
            "type": "native",
            "handler": "alert"
        }))
        .expect("parse");
        assert_eq!(a.to_input("alert", "").sentence, "");
    }

    #[test]
    fn parses_widget_with_entry_assets_and_settings_schema() {
        // Mirrors the shape used by the bundled `scene_widgets` reference
        // module: entry + assets directory + a structured settingsSchema
        // with field descriptors.
        let j = r##"{
            "id": "scene_widgets",
            "name": "Scene Widgets",
            "version": "0.1.0",
            "widgets": [
                {
                    "id": "raid_counter",
                    "name": "Raid Counter",
                    "description": "Counts incoming raids.",
                    "entry": "widgets/raid_counter/index.html",
                    "assets": "widgets/raid_counter",
                    "settingsSchema": [
                        {
                            "id": "minViewers",
                            "type": "number",
                            "label": "Minimum viewers",
                            "defaultValue": 1
                        },
                        {
                            "id": "accentColor",
                            "type": "color",
                            "label": "Accent color",
                            "defaultValue": "#ff5e3a"
                        }
                    ]
                }
            ]
        }"##;
        let m: ModuleManifest = serde_json::from_str(j).expect("parse");
        assert_eq!(m.widgets.len(), 1);
        let w = &m.widgets[0];
        assert_eq!(w.id, "raid_counter");
        assert_eq!(w.entry.as_deref(), Some("widgets/raid_counter/index.html"));
        assert_eq!(w.assets.as_deref(), Some("widgets/raid_counter"));
        let fields = w.settings_schema.as_ref().expect("settings_schema present");
        assert_eq!(fields.len(), 2);
        assert_eq!(fields[0].id, "minViewers");
        assert_eq!(fields[0].field_type, "number");
    }

    #[test]
    fn font_setting_ids_lists_only_font_settings_in_order() {
        let w: ModuleWidget = serde_json::from_value(serde_json::json!({
            "id": "x",
            "name": "X",
            "settingsSchema": [
                { "id": "headline", "label": "Headline", "type": "font" },
                { "id": "color", "label": "Color", "type": "color" },
                { "id": "body", "label": "Body", "type": "font" }
            ]
        }))
        .expect("parse");
        assert_eq!(w.font_setting_ids(), vec!["headline", "body"]);
    }

    #[test]
    fn font_setting_ids_is_empty_without_a_schema() {
        let w: ModuleWidget =
            serde_json::from_value(serde_json::json!({ "id": "x", "name": "X" })).expect("parse");
        assert!(w.font_setting_ids().is_empty());
    }

    #[test]
    fn resolved_alert_types_uses_explicit_field_when_set() {
        let w: ModuleWidget = serde_json::from_value(serde_json::json!({
            "id": "x",
            "name": "X",
            "alertTypes": ["follow", "raid"]
        }))
        .expect("parse");
        assert_eq!(w.resolved_alert_types(), vec!["follow", "raid"]);
    }

    #[test]
    fn resolved_alert_types_deduplicates() {
        let w: ModuleWidget = serde_json::from_value(serde_json::json!({
            "id": "x",
            "name": "X",
            "alertTypes": ["follow", "follow"]
        }))
        .expect("parse");
        assert_eq!(w.resolved_alert_types(), vec!["follow"]);
    }

    #[test]
    fn webhook_trigger_writes_its_transport_handler_and_reserved_event() {
        let t: ManifestTrigger = serde_json::from_value(serde_json::json!({
            "id": "orders",
            "name": "Orders",
            "type": "webhook",
            "handler": "handle_order"
        }))
        .expect("parse");
        let input = t.to_input("example_store");
        assert_eq!(input.event, "webhook.example_store.orders");
        assert_eq!(input.transport, "webhook");
        assert_eq!(input.handler, "example_store:function:handle_order");
    }

    #[test]
    fn test_manifest_event_namespace_round_trips_and_is_optional() {
        let claimed: ModuleManifest = serde_json::from_value(serde_json::json!({
            "id": "kofi_mod", "name": "Ko-fi", "eventNamespace": "kofi"
        }))
        .expect("parse");
        assert_eq!(claimed.event_namespace.as_deref(), Some("kofi"));
        let stored = serde_json::to_value(&claimed).expect("serialize");
        assert_eq!(stored["eventNamespace"], "kofi");

        let plain: ModuleManifest =
            serde_json::from_value(serde_json::json!({ "id": "m", "name": "M" })).expect("parse");
        assert_eq!(plain.event_namespace, None);
        assert!(
            serde_json::to_value(&plain)
                .expect("serialize")
                .get("eventNamespace")
                .is_none()
        );
    }

    #[test]
    fn eventbus_trigger_writes_no_handler() {
        let t: ManifestTrigger = serde_json::from_value(serde_json::json!({
            "id": "order_created",
            "name": "Order created",
            "event": "store.order.created"
        }))
        .expect("parse");
        let input = t.to_input("example_store");
        assert_eq!(input.event, "store.order.created");
        assert_eq!(input.transport, "eventbus");
        assert_eq!(input.handler, "");
    }

    #[test]
    fn to_input_projects_manifest_into_wire_format() {
        let w: ModuleWidget = serde_json::from_value(serde_json::json!({
            "id": "raid_counter",
            "name": "Raid Counter",
            "description": "Counts incoming raids.",
            "entry": "widgets/raid_counter/index.html",
            "assets": "widgets/raid_counter",
            "settingsSchema": [
                { "id": "minViewers", "type": "number", "label": "Minimum viewers", "defaultValue": 1 }
            ]
        }))
        .expect("parse");
        let input = w.to_input();
        assert_eq!(input.manifest_id, "raid_counter");
        assert_eq!(input.name, "Raid Counter");
        assert_eq!(input.description, "Counts incoming raids.");
        assert_eq!(input.directory, "widgets/raid_counter");
        // Registered entry is assets-relative (design 5.2.5).
        assert_eq!(input.entry, "index.html");
        assert!(input.alert_types.is_empty());
        // Re-emitted from the parsed fields, so always the canonical array.
        assert!(input.settings_schema.starts_with('['));
        assert!(input.settings_schema.contains("minViewers"));
    }

    #[test]
    fn to_input_falls_back_to_empty_strings_for_omitted_optional_fields() {
        let w: ModuleWidget = serde_json::from_value(serde_json::json!({
            "id": "raid_counter",
            "name": "Raid Counter"
        }))
        .expect("parse");
        let input = w.to_input();
        assert_eq!(input.description, "");
        assert_eq!(input.directory, "");
        // No entry -> empty string; consumers fall back to index.html.
        assert_eq!(input.entry, "");
        // No settings_schema -> an empty list, not an empty object: the
        // contract has one container shape and it is an array.
        assert_eq!(input.settings_schema, "[]");
        assert!(input.alert_types.is_empty());
    }

    #[test]
    fn entry_normalizes_relative_to_assets_dir() {
        // spotify_sr-style manifest: entry inside the assets directory.
        let w: ModuleWidget = serde_json::from_value(serde_json::json!({
            "id": "now_playing",
            "name": "Now Playing",
            "entry": "widgets/now_playing/index.html",
            "assets": "widgets/now_playing"
        }))
        .expect("parse");
        assert_eq!(
            w.entry_relative_to_assets().expect("normalize").as_deref(),
            Some("index.html")
        );
        assert_eq!(w.to_input().entry, "index.html");

        // Nested entry keeps its assets-relative subpath.
        let w: ModuleWidget = serde_json::from_value(serde_json::json!({
            "id": "w1",
            "name": "W",
            "entry": "./widgets/w1/pages/main.html",
            "assets": "widgets/w1/"
        }))
        .expect("parse");
        assert_eq!(
            w.entry_relative_to_assets().expect("normalize").as_deref(),
            Some("pages/main.html")
        );
    }

    #[test]
    fn entry_outside_assets_dir_is_an_error() {
        let w: ModuleWidget = serde_json::from_value(serde_json::json!({
            "id": "w1",
            "name": "W",
            "entry": "elsewhere/index.html",
            "assets": "widgets/w1"
        }))
        .expect("parse");
        let err = w.entry_relative_to_assets().expect_err("outside assets");
        assert!(
            err.to_string()
                .contains("must live inside the `assets` directory"),
            "unexpected error: {err}"
        );
    }

    #[test]
    fn entry_without_assets_dir_is_an_error() {
        let w: ModuleWidget = serde_json::from_value(serde_json::json!({
            "id": "w1",
            "name": "W",
            "entry": "widgets/w1/index.html"
        }))
        .expect("parse");
        let err = w.entry_relative_to_assets().expect_err("missing assets");
        assert!(
            err.to_string().contains("requires an `assets` directory"),
            "unexpected error: {err}"
        );
    }

    #[test]
    fn no_entry_normalizes_to_none() {
        let w: ModuleWidget = serde_json::from_value(serde_json::json!({
            "id": "w1",
            "name": "W"
        }))
        .expect("parse");
        assert_eq!(w.entry_relative_to_assets().expect("ok"), None);
    }

    #[test]
    fn widget_round_trips_through_serialization() {
        let j = r#"{
            "id": "raid_counter",
            "name": "Raid Counter",
            "entry": "widgets/raid_counter/index.html",
            "assets": "widgets/raid_counter",
            "hostsSurface": "alert"
        }"#;
        let w: ModuleWidget = serde_json::from_str(j).expect("parse");
        let s = serde_json::to_string(&w).expect("serialize");
        let reparsed: serde_json::Value = serde_json::from_str(&s).expect("reparse");
        // Confirm the camelCase rename survives the round trip.
        assert_eq!(
            reparsed.get("hostsSurface").and_then(|v| v.as_str()),
            Some("alert")
        );
        assert!(reparsed.get("hosts_surface").is_none());
    }

    #[test]
    fn parses_manifest_settings() {
        let j = r#"
    {
        "id": "mymod",
        "name": "My Module",
        "settings": [
            {"id": "clientId", "label": "Client ID", "description": "OAuth client ID", "type": "text", "required": true},
            {"id": "maxRetries", "label": "Max Retries", "description": "Retry count", "type": "number", "required": false, "defaultValue": "5"},
            {"id": "enabled", "label": "Enabled", "description": "Toggle feature", "type": "toggle", "required": false, "defaultValue": "true"}
        ]
    }"#;
        let m: ModuleManifest = serde_json::from_str(j).expect("parse");
        assert_eq!(m.settings.len(), 3);
        let s0 = &m.settings[0];
        assert_eq!(s0.id, "clientId");
        assert_eq!(s0.setting_type, "text");
        assert!(s0.required);
        assert!(s0.default_value.is_none());

        let s1 = &m.settings[1];
        assert_eq!(s1.id, "maxRetries");
        assert_eq!(s1.setting_type, "number");
        assert_eq!(s1.default_value.as_deref(), Some("5"));

        let s2 = &m.settings[2];
        assert_eq!(s2.setting_type, "toggle");
        assert_eq!(s2.default_value.as_deref(), Some("true"));
    }

    #[test]
    fn button_setting_action_survives_manifest_storage_round_trip() {
        // Regression test: modules.manifest is stored as serde_json::to_string(manifest),
        // not the raw uploaded bytes, so any field ManifestSetting doesn't declare is
        // silently dropped before it's ever persisted. `action` must round-trip intact.
        let j = r#"
    {
        "id": "spotify",
        "name": "Spotify Song Request",
        "settings": [
            {
                "id": "authorizeSpotify",
                "label": "Authorize Spotify",
                "type": "button",
                "action": { "kind": "integration", "integration": "spotify" }
            },
            {
                "id": "someInternalButton",
                "label": "Do something",
                "type": "button",
                "action": {
                    "kind": "internal",
                    "request": { "event": "$SUBJECT", "payload": { "moduleId": "spotify", "functionId": "get_devices" } },
                    "timeoutMs": 10000
                }
            },
            {"id": "clientId", "label": "Spotify Client ID", "type": "text", "required": false}
        ]
    }"#;
        let subject = woofx3_cloudevents::messages_gen::ModuleFieldOptionsRequestType::BarkloaderFieldOptionsGet
            .to_string();
        let m: ModuleManifest =
            serde_json::from_str(&j.replace("$SUBJECT", &subject)).expect("parse");
        assert_eq!(m.settings.len(), 3);
        assert_eq!(m.settings[0].action["kind"], "integration");
        assert_eq!(m.settings[0].action["integration"], "spotify");
        assert_eq!(m.settings[1].action["kind"], "internal");
        assert_eq!(m.settings[1].action["request"]["event"], subject.as_str());
        // clientId has no action at all — must not gain one from a missing-field default.
        assert!(m.settings[2].action.is_null());

        let reserialized = serde_json::to_string(&m).expect("serialize");
        let reparsed: ModuleManifest = serde_json::from_str(&reserialized).expect("reparse");
        assert_eq!(reparsed.settings[0].action["integration"], "spotify");
        assert_eq!(
            reparsed.settings[1].action["request"]["payload"]["functionId"],
            "get_devices"
        );
        assert!(reparsed.settings[2].action.is_null());
    }

    #[test]
    fn realistic_manifest_parses_and_round_trips() {
        // A committed copy of a real first-party manifest, exercising the
        // whole struct against something an author actually wrote rather than
        // the minimum each test needs. Committed rather than read from the
        // modules checkout so the crate's tests compile without it - a missing
        // `include_str!` target fails the whole test binary, not one test.
        let j = include_str!("../fixtures/spotify_manifest.json");
        let m: ModuleManifest = serde_json::from_str(j).expect("parse spotify fixture");
        assert_eq!(m.settings.len(), 2);
        assert_eq!(m.settings[0].id, "authorizeSpotify");
        assert_eq!(m.settings[0].setting_type, "button");
        assert_eq!(m.settings[0].action["kind"], "integration");
        assert_eq!(m.settings[0].action["integration"], "spotify");
        assert_eq!(m.settings[1].id, "clientId");
        assert_eq!(m.settings[1].setting_type, "text");
        assert!(m.settings[1].action.is_null());
        assert_eq!(m.commands[0].actions[0].action(), Some("song_request"));
        assert!(m.commands[0].workflow.is_none());

        let resolved =
            super::super::manifest_validate::validate(&m).expect("validate spotify fixture");
        assert_eq!(
            resolved.commands[0].step_actions[0]
                .as_ref()
                .expect("action step")
                .to_string(),
            "woofx3_spotify:action:song_request"
        );

        let reserialized = serde_json::to_string(&m).expect("serialize");
        let reparsed: ModuleManifest = serde_json::from_str(&reserialized).expect("reparse");
        assert_eq!(reparsed.settings[0].action["integration"], "spotify");
    }

    /// The tokens of `export const {name} = [...] as const;` in the
    /// TypeScript mirror. Read at run time rather than with `include_str!`, so
    /// a checkout without the TypeScript clients fails the mirror tests
    /// instead of the whole test binary.
    fn typescript_mirror(name: &str) -> Vec<String> {
        let path = std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../../shared/clients/typescript/api/ui-schema.ts");
        let source = std::fs::read_to_string(&path)
            .unwrap_or_else(|e| panic!("read {}: {e}", path.display()));
        let start = source
            .find(&format!("export const {name} = ["))
            .unwrap_or_else(|| panic!("ui-schema.ts declares {name}"));
        let body = &source[start..];
        let end = body
            .find("] as const;")
            .unwrap_or_else(|| panic!("{name} ends"));
        let body = &body[body.find('[').expect("array opens") + 1..end];
        body.split(',')
            .map(|entry| entry.trim().trim_matches('"').to_string())
            .filter(|entry| !entry.is_empty())
            .collect()
    }

    /// `CONFIG_FIELD_TYPES` and its TypeScript mirror must list the same
    /// tokens in the same order.
    #[test]
    fn config_field_types_match_the_typescript_mirror() {
        assert_eq!(
            typescript_mirror("CONFIG_FIELD_TYPES"),
            CONFIG_FIELD_TYPES.to_vec()
        );
    }

    #[test]
    fn comparison_operators_match_the_typescript_mirror() {
        assert_eq!(
            typescript_mirror("COMPARISON_OPERATORS"),
            COMPARISON_OPERATORS.to_vec()
        );
    }

    fn command_with_role(role: Option<&str>) -> ManifestCommand {
        let role = role.map_or(String::new(), |r| format!(r#", "requiredRole": "{r}""#));
        serde_json::from_str(&format!(
            r#"{{ "id": "c1", "name": "C1", "pattern": "!vanish", "type": "prefix", "workflow": "w1"{role} }}"#
        ))
        .expect("command parses")
    }

    #[test]
    fn required_role_admits_its_role_and_every_role_above() {
        let cases = [
            ("broadcaster", CommandAccess::Groups(&["broadcaster"])),
            (
                "moderator",
                CommandAccess::Groups(&["moderator", "broadcaster"]),
            ),
            ("mod", CommandAccess::Groups(&["moderator", "broadcaster"])),
            (
                "vip",
                CommandAccess::Groups(&["vip", "moderator", "broadcaster"]),
            ),
            (
                "subscriber",
                CommandAccess::Groups(&["subscriber", "vip", "moderator", "broadcaster"]),
            ),
            (
                "follower",
                CommandAccess::Groups(&[
                    "follower",
                    "subscriber",
                    "vip",
                    "moderator",
                    "broadcaster",
                ]),
            ),
            ("everyone", CommandAccess::Public),
            ("public", CommandAccess::Public),
        ];
        for (role, want) in cases {
            assert_eq!(
                command_with_role(Some(role)).command_access(),
                want,
                "{role}"
            );
        }
    }

    #[test]
    fn a_command_without_a_required_role_is_public() {
        assert_eq!(
            command_with_role(None).command_access(),
            CommandAccess::Public
        );
    }

    #[tokio::test]
    async fn register_sends_the_access_its_required_role_names() {
        let db_proxy = super::super::db_proxy_client::FakeDbProxyClient::new();
        command_with_role(Some("moderator"))
            .register("modtools", &db_proxy, "vanish", "[]")
            .await
            .expect("register");
        command_with_role(None)
            .register("modtools", &db_proxy, "vanish", "[]")
            .await
            .expect("register");

        assert_eq!(
            db_proxy.registered_access(),
            vec![
                (
                    "vanish".to_string(),
                    CommandAccess::Groups(&["moderator", "broadcaster"])
                ),
                ("vanish".to_string(), CommandAccess::Public),
            ]
        );
    }

    /// The condition-step shapes published modules ship, reduced to the
    /// workflows that carry one.
    #[tokio::test]
    async fn test_register_published_condition_step_manifests_as_written() {
        let fixtures: Vec<serde_json::Value> =
            serde_json::from_str(include_str!("../fixtures/condition_step_manifests.json"))
                .expect("fixtures");
        assert_eq!(fixtures.len(), 6);
        for fixture in fixtures {
            let manifest: ModuleManifest =
                serde_json::from_value(fixture.clone()).expect("manifest parses");
            let resolved =
                crate::manifest_validate::validate(&manifest).expect("manifest is valid");
            // The stored manifest is this serialization, and is read back.
            let stored = serde_json::to_string(&manifest).expect("serializes");
            serde_json::from_str::<ModuleManifest>(&stored).expect("stored manifest parses");

            let db_proxy = FakeDbProxyClient::new();
            for (workflow, resolved_workflow) in manifest.workflows.iter().zip(&resolved.workflows)
            {
                let steps: Vec<Option<ResolvedWorkflowStep>> = resolved_workflow
                    .step_actions
                    .iter()
                    .map(|action| {
                        action.as_ref().map(|action| ResolvedWorkflowStep {
                            action_ref: action.to_string(),
                            engine_action: "function".to_string(),
                            function_call: None,
                        })
                    })
                    .collect();
                let trigger = ResolvedWorkflowTrigger {
                    trigger_ref: workflow.trigger.clone(),
                    event_subject: workflow.trigger.clone(),
                };
                workflow
                    .register(&manifest.id, &db_proxy, &trigger, &steps, &HashMap::new())
                    .await
                    .expect("registers");
            }

            let registered = db_proxy.registered_workflows();
            for (i, request) in registered.iter().enumerate() {
                let tasks: Vec<serde_json::Value> =
                    serde_json::from_str(&request.steps_json).expect("steps_json");
                let written = fixture["workflows"][i]["steps"].as_array().expect("steps");
                assert_eq!(tasks.len(), written.len());
                for (task, step) in tasks.iter().zip(written) {
                    assert_eq!(task["id"], step["id"]);
                    assert_eq!(task["dependsOn"], step["dependsOn"]);
                    if step["type"] == "condition" {
                        assert_eq!(task["type"], "condition");
                        assert_eq!(task["conditions"], step["conditions"]);
                        assert_eq!(task["conditionLogic"], "and");
                        assert_eq!(task["onTrue"], step["onTrue"]);
                        assert!(task.get("action").is_none());
                    } else {
                        assert_eq!(task["type"], "action");
                        assert_eq!(task["action"], "function");
                    }
                }
            }
        }
    }

    #[test]
    fn test_step_parse_rejects_malformed_steps_with_the_reason() {
        for (step, reason) in [
            (
                serde_json::json!({ "id": "s", "type": "loop" }),
                "unknown step type \"loop\"",
            ),
            (serde_json::json!({ "id": "s" }), "needs `action`"),
            (
                serde_json::json!({ "id": "s", "type": "condition" }),
                "needs `conditions`",
            ),
            (
                serde_json::json!({ "id": "s", "type": "condition", "conditions": [] }),
                "needs `conditions`",
            ),
            (
                serde_json::json!({ "id": "s", "type": "condition", "action": "a" }),
                "takes no `action`",
            ),
            (
                serde_json::json!({ "id": "s", "action": "a", "onTrue": ["x"] }),
                "belong on a step of type",
            ),
        ] {
            let err = serde_json::from_value::<ManifestWorkflowStep>(step.clone())
                .expect_err("must not parse");
            assert!(err.to_string().contains(reason), "{step}: {err}");
        }
    }
}
