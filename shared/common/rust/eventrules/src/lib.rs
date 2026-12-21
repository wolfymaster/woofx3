//! The event rules runtime: what kind of event this is, whether it counts
//! toward a metric, alerts, is logged, wakes an engine, how long it is kept,
//! whether it is fresh, and who may publish or declare it.
//!
//! `rules_gen.rs` is generated from `shared/common/contracts/event-rules.json`
//! by `shared/common/contracts/gen`; run `scripts/gen-contracts.sh` after
//! editing the rules. This file is the hand-written runtime. The Go and
//! TypeScript runtimes expose the same functions and pass the same vectors in
//! `shared/common/contracts/testdata/event-rules`. See
//! `docs/contracts/event-rules.md`.
//!
//! ```
//! use woofx3_eventrules::{Catalog, Envelope, Publisher, classify, is_fresh, may_publish, metric};
//!
//! let envelope: Envelope = serde_json::from_value(serde_json::json!({
//!     "type": "bits.cheered",
//!     "source": "twitch",
//!     "platform": "twitch",
//!     "time": "2026-01-02T03:04:05Z",
//!     "data": { "userId": "1001", "userName": "fan", "amount": 100 },
//! }))
//! .unwrap();
//! let facts = classify(&Catalog::static_catalog(), &envelope).unwrap();
//! assert_eq!(facts.amount, Some(100));
//! assert!(metric(&facts));
//! assert!(is_fresh(&facts, 1_767_323_075_000, None));
//! assert!(may_publish(Publisher::Workflow, "bits.cheered").is_err());
//! ```

use std::collections::HashMap;

use serde_json::{Map, Value};

include!("rules_gen.rs");

/// The platform gateway's subjects and reply types, generated from
/// `shared/common/contracts/platform-gateway.json`.
pub mod platform_gateway {
    include!("platform_gateway_gen.rs");
}

/// JavaScript's `Number.MAX_SAFE_INTEGER`. An amount above it is refused so
/// all three runtimes read the same amounts.
const MAX_SAFE_INTEGER: u64 = (1 << 53) - 1;

/// Everything this crate refuses, with the value it refused.
#[derive(Debug, Clone, PartialEq, Eq, thiserror::Error)]
pub enum RulesError {
    /// An envelope with no type or a time that is not an RFC 3339 timestamp.
    #[error("malformed event envelope: {0}")]
    MalformedEnvelope(String),
    /// A trigger naming a type the catalog does not hold.
    #[error("unknown event type {0:?}")]
    UnknownType(String),
    /// A trigger that is a subscription pattern, not one type.
    #[error("event type {0:?} is a pattern")]
    Pattern(String),
    /// A kind entry for a type the catalog already holds.
    #[error("duplicate kind entry {0:?}")]
    DuplicateEntry(String),
    /// A kind entry with an empty or pattern type.
    #[error("invalid kind entry {0:?}: its type must name one event type")]
    InvalidEntry(String),
    /// A trigger's emits that is not a data shape: not JSON, or not an object
    /// with a fields list.
    #[error("malformed emits: {0}")]
    MalformedEmits(String),
    /// A string that is no value of one of the rules' enums.
    #[error("{value:?} is not a {axis}")]
    UnknownValue { axis: &'static str, value: String },
    /// A publish or declaration the rules refuse; `namespace` is the prefix
    /// of the namespace that refused, `None` for a malformed subject.
    #[error("refused: {code} ({namespace:?})")]
    Refused {
        code: RefusalCode,
        namespace: Option<String>,
    },
}

/// Why a publish or a declaration is refused.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum RefusalCode {
    /// A subject with a wildcard, whitespace or a control character.
    Malformed,
    /// A subject the engine treats as a command.
    Command,
    /// A platform event, which a creator fires through a simulation instead.
    PlatformEvent,
    /// An event the engine asserts itself.
    Reserved,
    /// A new event outside every namespace the module may declare in: its own
    /// `module.<id>.` and the one it claims.
    Unclaimed,
    /// A claimed namespace that is not one lowercase snake_case segment.
    ClaimMalformed,
    /// A claimed namespace the engine already uses.
    ClaimReserved,
}

impl std::fmt::Display for RefusalCode {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str(match self {
            RefusalCode::Malformed => "malformed",
            RefusalCode::Command => "command",
            RefusalCode::PlatformEvent => "platformEvent",
            RefusalCode::Reserved => "reserved",
            RefusalCode::Unclaimed => "unclaimed",
            RefusalCode::ClaimMalformed => "claimMalformed",
            RefusalCode::ClaimReserved => "claimReserved",
        })
    }
}

impl std::str::FromStr for RefusalCode {
    type Err = RulesError;

    fn from_str(value: &str) -> Result<Self, Self::Err> {
        match value {
            "malformed" => Ok(RefusalCode::Malformed),
            "command" => Ok(RefusalCode::Command),
            "platformEvent" => Ok(RefusalCode::PlatformEvent),
            "reserved" => Ok(RefusalCode::Reserved),
            "unclaimed" => Ok(RefusalCode::Unclaimed),
            "claimMalformed" => Ok(RefusalCode::ClaimMalformed),
            "claimReserved" => Ok(RefusalCode::ClaimReserved),
            _ => Err(RulesError::UnknownValue {
                axis: "RefusalCode",
                value: value.to_string(),
            }),
        }
    }
}

/// Where an installed module came from.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Provenance {
    /// A module a user uploaded or installed.
    User,
    /// A module bundled with the engine.
    System,
}

impl std::str::FromStr for Provenance {
    type Err = RulesError;

    fn from_str(value: &str) -> Result<Self, Self::Err> {
        match value {
            "user" => Ok(Provenance::User),
            "system" => Ok(Provenance::System),
            _ => Err(RulesError::UnknownValue {
                axis: "Provenance",
                value: value.to_string(),
            }),
        }
    }
}

/// The part of a CloudEvent [`classify`] reads. Other attributes are ignored;
/// a field of the wrong JSON type fails deserializing, which is the same
/// refusal as a malformed envelope.
#[derive(Debug, Clone, PartialEq, serde::Deserialize)]
pub struct Envelope {
    pub r#type: String,
    #[serde(default)]
    pub source: Option<String>,
    #[serde(default)]
    pub platform: Option<String>,
    #[serde(default)]
    pub time: Option<String>,
    #[serde(default)]
    pub origin: Option<String>,
    #[serde(default)]
    pub simulated: Option<bool>,
    #[serde(default)]
    pub data: Option<Map<String, Value>>,
}

/// Who produced an event: the `origin` envelope extension. Not [`Origin`],
/// which is who asserts a kind of event in the rules.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum EnvelopeOrigin {
    Platform,
    Module,
    Engine,
    Dashboard,
    Workflow,
    Schedule,
}

impl std::str::FromStr for EnvelopeOrigin {
    type Err = RulesError;

    fn from_str(value: &str) -> Result<Self, Self::Err> {
        match value {
            "platform" => Ok(EnvelopeOrigin::Platform),
            "module" => Ok(EnvelopeOrigin::Module),
            "engine" => Ok(EnvelopeOrigin::Engine),
            "dashboard" => Ok(EnvelopeOrigin::Dashboard),
            "workflow" => Ok(EnvelopeOrigin::Workflow),
            "schedule" => Ok(EnvelopeOrigin::Schedule),
            _ => Err(RulesError::UnknownValue {
                axis: "EnvelopeOrigin",
                value: value.to_string(),
            }),
        }
    }
}

/// The kind entries [`classify`] looks types up in: the static ones from the
/// rules and any added at run time, such as a module's own events.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Catalog {
    entries: HashMap<String, KindEntry>,
}

impl Catalog {
    /// The catalog of the rules this crate was generated from. The generator
    /// refuses duplicate entries, so it cannot fail.
    pub fn static_catalog() -> Self {
        let entries = static_entries()
            .into_iter()
            .map(|entry| (entry.r#type.clone(), entry))
            .collect();
        Catalog { entries }
    }

    /// This catalog with `entries` added. A type it already holds, or one
    /// listed twice, is [`RulesError::DuplicateEntry`]: a second answer for
    /// one type must stop whoever builds the catalog rather than shadow the
    /// first.
    pub fn with(&self, entries: impl IntoIterator<Item = KindEntry>) -> Result<Self, RulesError> {
        let mut next = self.clone();
        for entry in entries {
            if entry.r#type.is_empty() || is_pattern(&entry.r#type) {
                return Err(RulesError::InvalidEntry(entry.r#type));
            }
            if next.entries.contains_key(&entry.r#type) {
                return Err(RulesError::DuplicateEntry(entry.r#type));
            }
            next.entries.insert(entry.r#type.clone(), entry);
        }
        Ok(next)
    }

    /// The entry of `event_type`, if the catalog holds it.
    pub fn lookup(&self, event_type: &str) -> Option<&KindEntry> {
        self.entries.get(event_type)
    }
}

/// The entry of the one type a trigger names.
pub fn kind_from_trigger(catalog: &Catalog, trigger: &str) -> Result<KindEntry, RulesError> {
    if is_pattern(trigger) {
        return Err(RulesError::Pattern(trigger.to_string()));
    }
    catalog
        .lookup(trigger)
        .cloned()
        .ok_or_else(|| RulesError::UnknownType(trigger.to_string()))
}

/// What the rules need to know about one event. An unknown type is not an
/// error: its facts have no entry and every policy answers false for it, so a
/// consumer never fails on an event it does not know. Whether the event is
/// simulated is the envelope's own `simulated` extension.
pub fn classify(catalog: &Catalog, envelope: &Envelope) -> Result<Facts, RulesError> {
    if envelope.r#type.is_empty() {
        return Err(RulesError::MalformedEnvelope("no type".to_string()));
    }
    if let Some(origin) = envelope.origin.as_deref().filter(|o| !o.is_empty()) {
        origin.parse::<EnvelopeOrigin>().map_err(|_| {
            RulesError::MalformedEnvelope(format!("origin {origin:?} is not an envelope origin"))
        })?;
    }
    let time_ms = match envelope.time.as_deref() {
        None | Some("") => None,
        Some(time) => Some(parse_rfc3339(time).ok_or_else(|| {
            RulesError::MalformedEnvelope(format!("time {time:?} is not an RFC 3339 timestamp"))
        })?),
    };
    let entry = catalog.lookup(&envelope.r#type).cloned();
    let data = envelope.data.as_ref();
    let actor = entry
        .as_ref()
        .and_then(|e| actor_of(e.actor.as_ref(), data));
    let exempt = entry
        .as_ref()
        .and_then(|e| e.metric_unless.as_deref())
        .is_some_and(|path| value_at(data, path) == Some(&Value::Bool(true)));
    let amount = entry
        .as_ref()
        .and_then(|e| e.amount.as_ref())
        .and_then(|amount| quantity(value_at(data, &amount.path)));
    Ok(Facts {
        entry,
        r#type: envelope.r#type.clone(),
        platform: envelope.platform.clone().filter(|p| !p.is_empty()),
        simulated: envelope.simulated.unwrap_or(false),
        exempt,
        actor,
        amount,
        time_ms,
    })
}

fn actor_of(paths: Option<&ActorPaths>, data: Option<&Map<String, Value>>) -> Option<Actor> {
    let paths = paths?;
    if let Some(anonymous_when) = &paths.anonymous_when
        && value_at(data, anonymous_when) == Some(&Value::Bool(true))
    {
        return None;
    }
    let id = text(value_at(data, &paths.id))?;
    let login = paths
        .login
        .as_ref()
        .and_then(|login| text(value_at(data, login)));
    Some(Actor { id, login })
}

/// The actor `paths` names in `data`, or `None` when it names none: the id is
/// missing or empty, or `anonymous_when` is true.
pub fn actor_at(paths: &ActorPaths, data: Option<&Map<String, Value>>) -> Option<Actor> {
    actor_of(Some(paths), data)
}

/// The identity annotation on an emits field that names the viewer an event
/// is about.
const EMITS_IDENTITY_VIEWER: &str = "viewer";

/// One field of a trigger's emits annotated as naming a viewer; `type` is the
/// data shape type, `"string"` for one viewer.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ViewerField {
    pub path: String,
    pub r#type: Option<String>,
    pub anonymous_when: Option<String>,
    pub display_name: Option<String>,
}

/// The fields of a trigger's emits, a data shape in JSON, annotated
/// `"identity": "viewer"`, in order. Blank emits has none. A field that is not
/// an object with a non-empty string path is skipped, as the data shape
/// parser skips it.
pub fn emits_viewer_fields(emits: &str) -> Result<Vec<ViewerField>, RulesError> {
    if emits.trim().is_empty() {
        return Ok(Vec::new());
    }
    let shape: Value = serde_json::from_str(emits)
        .map_err(|err| RulesError::MalformedEmits(format!("emits is not JSON: {err}")))?;
    let fields = shape
        .get("fields")
        .and_then(Value::as_array)
        .ok_or_else(|| {
            RulesError::MalformedEmits("emits is an object with a fields list".to_string())
        })?;
    Ok(fields
        .iter()
        .filter_map(Value::as_object)
        .filter(|field| {
            field.get("identity").and_then(Value::as_str) == Some(EMITS_IDENTITY_VIEWER)
        })
        .filter_map(|field| {
            Some(ViewerField {
                path: text(field.get("path"))?,
                r#type: field
                    .get("type")
                    .and_then(Value::as_str)
                    .map(str::to_string),
                anonymous_when: text(field.get("anonymousWhen")),
                display_name: text(field.get("displayName")),
            })
        })
        .collect())
}

/// Where a trigger's events name their actor, read from its emits:
/// `(marked, paths)`. `marked` is false when no field is annotated as a
/// viewer. A marked trigger names one actor only through exactly one viewer
/// field of type string; with several viewer fields, or an array of viewers,
/// `paths` is `None`: the trigger is about viewers but names no single one.
pub fn emits_actor(emits: &str) -> Result<(bool, Option<ActorPaths>), RulesError> {
    let fields = emits_viewer_fields(emits)?;
    match fields.as_slice() {
        [] => Ok((false, None)),
        [field] if field.r#type.as_deref() == Some("string") => Ok((
            true,
            Some(ActorPaths {
                id: field.path.clone(),
                login: field.display_name.clone(),
                anonymous_when: field.anonymous_when.clone(),
            }),
        )),
        _ => Ok((true, None)),
    }
}

/// The value at a dotted path of the payload.
fn value_at<'a>(data: Option<&'a Map<String, Value>>, path: &str) -> Option<&'a Value> {
    let mut keys = path.split('.');
    let mut value = data?.get(keys.next()?)?;
    for key in keys {
        value = value.as_object()?.get(key)?;
    }
    Some(value)
}

fn text(value: Option<&Value>) -> Option<String> {
    value
        .and_then(Value::as_str)
        .filter(|s| !s.is_empty())
        .map(str::to_string)
}

/// A non-negative whole number a payload carries.
fn quantity(value: Option<&Value>) -> Option<u64> {
    let number = value?.as_number()?;
    if let Some(n) = number.as_u64() {
        return (n <= MAX_SAFE_INTEGER).then_some(n);
    }
    let n = number.as_f64()?;
    // A whole float such as 5.0 is the integer 5 to the other runtimes too.
    let whole = n >= 0.0 && n.fract() == 0.0 && n <= MAX_SAFE_INTEGER as f64;
    whole.then_some(n as u64)
}

/// Unix days of a proleptic Gregorian date (Howard Hinnant's
/// days_from_civil), so the crate needs no date library.
fn days_from_civil(year: i64, month: i64, day: i64) -> i64 {
    let year = if month <= 2 { year - 1 } else { year };
    let era = year.div_euclid(400);
    let year_of_era = year - era * 400;
    let day_of_year = (153 * (month + if month > 2 { -3 } else { 9 }) + 2) / 5 + day - 1;
    let day_of_era = year_of_era * 365 + year_of_era / 4 - year_of_era / 100 + day_of_year;
    era * 146_097 + day_of_era - 719_468
}

fn days_in_month(year: i64, month: i64) -> i64 {
    match month {
        2 if year % 4 == 0 && (year % 100 != 0 || year % 400 == 0) => 29,
        2 => 28,
        4 | 6 | 9 | 11 => 30,
        _ => 31,
    }
}

/// Reads `len` ASCII digits at `at` as a number.
fn digits(bytes: &[u8], at: usize, len: usize) -> Option<i64> {
    let slice = bytes.get(at..at + len)?;
    slice.iter().try_fold(0_i64, |n, b| {
        b.is_ascii_digit().then(|| n * 10 + i64::from(b - b'0'))
    })
}

/// An RFC 3339 timestamp as Unix milliseconds, with the fraction truncated
/// to milliseconds as the Go and TypeScript runtimes do.
fn parse_rfc3339(value: &str) -> Option<i64> {
    let b = value.as_bytes();
    let separators = [(4, b'-'), (7, b'-'), (10, b'T'), (13, b':'), (16, b':')];
    if separators.iter().any(|&(at, c)| b.get(at) != Some(&c)) {
        return None;
    }
    let (year, month, day) = (digits(b, 0, 4)?, digits(b, 5, 2)?, digits(b, 8, 2)?);
    let (hour, minute, second) = (digits(b, 11, 2)?, digits(b, 14, 2)?, digits(b, 17, 2)?);
    let valid_date = (1..=12).contains(&month) && day >= 1 && day <= days_in_month(year, month);
    if !valid_date || hour > 23 || minute > 59 || second > 59 {
        return None;
    }
    let mut at = 19;
    let mut millis = 0;
    if b.get(at) == Some(&b'.') {
        let len = b[at + 1..]
            .iter()
            .take_while(|c| c.is_ascii_digit())
            .count();
        if !(1..=9).contains(&len) {
            return None;
        }
        let kept = len.min(3);
        millis = digits(b, at + 1, kept)? * 10_i64.pow((3 - kept) as u32);
        at += 1 + len;
    }
    let offset_minutes = match b.get(at..) {
        Some(b"Z") => 0,
        Some([sign @ (b'+' | b'-'), _, _, b':', _, _]) => {
            let (hours, minutes) = (digits(b, at + 1, 2)?, digits(b, at + 4, 2)?);
            if hours > 23 || minutes > 59 {
                return None;
            }
            let magnitude = hours * 60 + minutes;
            if *sign == b'+' { magnitude } else { -magnitude }
        }
        _ => return None,
    };
    let seconds = days_from_civil(year, month, day) * 86_400 + hour * 3_600 + minute * 60 + second;
    Some((seconds - offset_minutes * 60) * 1_000 + millis)
}

/// How long the event log keeps an event.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct RetentionRule {
    pub class: RetentionClass,
    /// `None` when the class keeps events forever.
    pub max_age_ms: Option<i64>,
}

/// The event's retention; an unknown type is kept as a log event.
pub fn retention(f: &Facts) -> RetentionRule {
    let class = f
        .entry
        .as_ref()
        .map_or(RetentionClass::Log, |e| e.retention);
    RetentionRule {
        class,
        max_age_ms: retention_max_age_ms(class),
    }
}

/// Whether an event is recent enough to act on at `now_ms`. Only events the
/// freshness rule applies to are judged, and one with no time cannot be.
/// `max_age_ms` overrides the rules' default.
pub fn is_fresh(f: &Facts, now_ms: i64, max_age_ms: Option<i64>) -> bool {
    let Some(time_ms) = f.time_ms else {
        return true;
    };
    if !freshness_applies(f) {
        return true;
    }
    now_ms - time_ms <= max_age_ms.unwrap_or(FRESHNESS_DEFAULT_MAX_AGE_MS)
}

/// Whether a taxonomy entry of a module trigger makes its event an alert that
/// is on by default: an entry under the alert root, except the not-default
/// entries and everything under them.
pub fn is_default_alert_taxonomy(entry: &str) -> bool {
    let under_root = entry
        .strip_prefix(ALERT_TAXONOMY_ROOT)
        .is_some_and(|rest| rest.starts_with('.'));
    under_root
        && !ALERT_TAXONOMY_NOT_DEFAULT.iter().any(|off| {
            entry == *off
                || entry
                    .strip_prefix(off)
                    .is_some_and(|rest| rest.starts_with('.'))
        })
}

/// Whether `subject` is a NATS subscription pattern: one of its tokens is a
/// `*` or `>` wildcard.
pub fn is_pattern(subject: &str) -> bool {
    subject.split('.').any(|token| token == "*" || token == ">")
}

/// The static types a platform proxy subscribes to on a sleeping engine's
/// behalf, in catalog order.
pub fn proxy_subscriptions() -> Vec<String> {
    static_types(proxy_subscription)
}

/// The platform's own subscription types that can produce `event_type`;
/// empty for an unknown type or platform.
pub fn sources(event_type: &str, platform: &str) -> Vec<String> {
    EVENT_SOURCES
        .iter()
        .find(|source| source.r#type == event_type && source.platform == platform)
        .map(|source| {
            source
                .natives
                .iter()
                .map(|native| native.to_string())
                .collect()
        })
        .unwrap_or_default()
}

/// The event types the platform's subscription type `native_type` can
/// produce, in catalog order.
pub fn events_from(platform: &str, native_type: &str) -> Vec<String> {
    EVENT_SOURCES
        .iter()
        .filter(|source| source.platform == platform && source.natives.contains(&native_type))
        .map(|source| source.r#type.to_string())
        .collect()
}

/// The platform's native subscription types a platform proxy relays: those
/// every event of which is in [`proxy_subscriptions`], in catalog order. A
/// native that can also produce an event the proxy does not deliver, such as
/// Twitch's chat notifications, is left to the engine's own connection.
pub fn proxy_natives(platform: &str) -> Vec<String> {
    let delivered = proxy_subscriptions();
    let mut natives: Vec<String> = Vec::new();
    for source in EVENT_SOURCES
        .iter()
        .filter(|source| source.platform == platform)
    {
        for native in source.natives {
            if natives.iter().any(|seen| seen == native) {
                continue;
            }
            if events_from(platform, native)
                .iter()
                .all(|event_type| delivered.contains(event_type))
            {
                natives.push(native.to_string());
            }
        }
    }
    natives
}

/// The static types `policy` answers true for, in catalog order, as it
/// answers for an event of the type with no platform that is not simulated:
/// the type lists consumers derive from a policy, such as the session total
/// types.
pub fn static_types(policy: fn(&Facts) -> bool) -> Vec<String> {
    static_entries()
        .into_iter()
        .filter_map(|entry| {
            let event_type = entry.r#type.clone();
            let facts = Facts {
                entry: Some(entry),
                r#type: event_type.clone(),
                platform: None,
                simulated: false,
                exempt: false,
                actor: None,
                amount: None,
                time_ms: None,
            };
            policy(&facts).then_some(event_type)
        })
        .collect()
}

fn refusal_of(ns: &Namespace) -> RulesError {
    let code = if ns.kind == Kind::Command {
        RefusalCode::Command
    } else if ns.origin == Origin::Platform {
        RefusalCode::PlatformEvent
    } else {
        RefusalCode::Reserved
    };
    RulesError::Refused {
        code,
        namespace: Some(ns.prefix.to_string()),
    }
}

/// Must refuse what isMalformedSubject in the Go and TypeScript runtimes
/// refuses. U+FEFF is listed because JavaScript's `\s` matches it and Rust's
/// `is_whitespace` does not.
fn is_malformed_subject(subject: &str) -> bool {
    subject
        .chars()
        .any(|c| c == '*' || c == '>' || c == '\u{FEFF}' || c.is_whitespace() || c.is_control())
}

fn namespace_holds(prefix: &str, event_type: &str) -> bool {
    if prefix.ends_with('.') {
        event_type.starts_with(prefix)
    } else {
        event_type == prefix
    }
}

/// Whether `publisher` may publish `event_type`; a refusal is
/// [`RulesError::Refused`]. A namespace ending in `.` holds every name it
/// starts, any other exactly its name, so `workflow.command.execute`
/// leaves `workflow.command.executed` open.
pub fn may_publish(publisher: Publisher, event_type: &str) -> Result<(), RulesError> {
    if is_malformed_subject(event_type) {
        return Err(RulesError::Refused {
            code: RefusalCode::Malformed,
            namespace: None,
        });
    }
    if let Some(ns) = NAMESPACES
        .iter()
        .find(|ns| namespace_holds(ns.prefix, event_type) && !ns.publishers.contains(&publisher))
    {
        return Err(refusal_of(ns));
    }
    Ok(())
}

/// Whether function code of the module `module_id`, of `provenance`, may
/// publish `event_type`; a refusal is [`RulesError::Refused`]. A system module
/// may publish anything well-formed; any other module may publish into its own
/// namespace and into every namespace that lists [`Publisher::Module`].
pub fn may_publish_as_module(
    module_id: &str,
    provenance: Provenance,
    event_type: &str,
) -> Result<(), RulesError> {
    if is_malformed_subject(event_type) {
        return Err(RulesError::Refused {
            code: RefusalCode::Malformed,
            namespace: None,
        });
    }
    if provenance == Provenance::System {
        return Ok(());
    }
    if let Some(ns) = NAMESPACES.iter().find(|ns| {
        namespace_holds(ns.prefix, event_type)
            && !ns.publishers.contains(&Publisher::Module)
            && !in_own_namespace(ns, module_id, event_type)
    }) {
        return Err(refusal_of(ns));
    }
    Ok(())
}

/// Whether `trigger` lies in `<prefix><module_id>.`, the namespace a module
/// declares its own events in. A dotted id has none, or module `a` could
/// speak for module `a.b`; nor does an id the engine publishes under itself.
fn in_own_namespace(ns: &Namespace, module_id: &str, trigger: &str) -> bool {
    let Some(own) = ns.own_namespace else {
        return false;
    };
    if module_id.is_empty() || module_id.contains('.') || own.reserved_segments.contains(&module_id)
    {
        return false;
    }
    trigger
        .strip_prefix(ns.prefix)
        .and_then(|rest| rest.strip_prefix(module_id))
        .and_then(|rest| rest.strip_prefix('.'))
        .is_some_and(|name| !name.is_empty())
}

fn may_declare_in(ns: &Namespace, module_id: &str, trigger: &str, provenance: Provenance) -> bool {
    match ns.declared_by {
        DeclaredBy::AnyModule => true,
        DeclaredBy::SystemModule => {
            provenance == Provenance::System || in_own_namespace(ns, module_id, trigger)
        }
        DeclaredBy::NoModule => false,
    }
}

/// Whether an already installed module of `provenance` with id `module_id`
/// may keep `trigger` among the events it publishes; a refusal is
/// [`RulesError::Refused`]. Every namespace matches as a prefix here, stricter
/// than [`may_publish`], since a manifest has no reason to declare a near-twin
/// of a reserved name. A module installed before declarations were
/// deny-by-default is held to this and nothing more.
pub fn may_keep(module_id: &str, trigger: &str, provenance: Provenance) -> Result<(), RulesError> {
    if let Some(ns) = NAMESPACES.iter().find(|ns| {
        trigger.starts_with(ns.prefix) && !may_declare_in(ns, module_id, trigger, provenance)
    }) {
        return Err(refusal_of(ns));
    }
    Ok(())
}

/// Whether a module of `provenance` with id `module_id` that claims the
/// namespace `claimed` (if any) may declare `trigger` in a manifest it is
/// installing; a refusal is [`RulesError::Refused`].
///
/// Deny by default: past what [`may_keep`] allows, a name must lie in a
/// namespace the engine already holds (a listen on an engine event, or the
/// module's own `module.<id>.`) or in `<claimed>.`. A system module is
/// exempt, as it is everywhere. A malformed or engine-owned claim is refused
/// whatever the trigger.
pub fn may_declare(
    module_id: &str,
    trigger: &str,
    provenance: Provenance,
    claimed: Option<&str>,
) -> Result<(), RulesError> {
    if let Some(claim) = claimed {
        may_claim(claim)?;
    }
    may_keep(module_id, trigger, provenance)?;
    if provenance == Provenance::System
        || NAMESPACES.iter().any(|ns| trigger.starts_with(ns.prefix))
        || claimed.is_some_and(|claim| in_claim(claim, trigger))
    {
        return Ok(());
    }
    Err(RulesError::Refused {
        code: RefusalCode::Unclaimed,
        namespace: Some(trigger.split('.').next().unwrap_or(trigger).to_string()),
    })
}

/// Whether `namespace` may be claimed by a module: one lowercase snake_case
/// segment that no engine namespace, event type, axis value or alert root
/// already starts with. Uniqueness among installed modules is the host's to
/// enforce.
pub fn may_claim(namespace: &str) -> Result<(), RulesError> {
    let refuse = |code| RulesError::Refused {
        code,
        namespace: Some(namespace.to_string()),
    };
    if !is_snake_segment(namespace) {
        return Err(refuse(RefusalCode::ClaimMalformed));
    }
    if is_engine_root(namespace) {
        return Err(refuse(RefusalCode::ClaimReserved));
    }
    Ok(())
}

/// Whether `trigger` names an event the engine or a platform declares, so a
/// trigger on it listens rather than produces. A module's own `module.<id>.`
/// events are new, not the engine's.
pub fn is_engine_event(trigger: &str) -> bool {
    NAMESPACES
        .iter()
        .any(|ns| ns.own_namespace.is_none() && trigger.starts_with(ns.prefix))
}

fn in_claim(claim: &str, trigger: &str) -> bool {
    trigger
        .strip_prefix(claim)
        .and_then(|rest| rest.strip_prefix('.'))
        .is_some_and(|name| !name.is_empty())
}

fn is_snake_segment(word: &str) -> bool {
    let mut parts = word.split('_');
    let is_part = |part: &str| {
        !part.is_empty()
            && part
                .chars()
                .all(|c| c.is_ascii_lowercase() || c.is_ascii_digit())
    };
    word.starts_with(|c: char| c.is_ascii_lowercase()) && parts.all(is_part)
}

fn root_of(name: &str) -> &str {
    name.split('.').next().unwrap_or(name)
}

fn is_engine_root(word: &str) -> bool {
    word == ALERT_TAXONOMY_ROOT
        || NAMESPACES.iter().any(|ns| root_of(ns.prefix) == word)
        || static_entries().iter().any(|e| root_of(&e.r#type) == word)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_parse_rfc3339_reads_offsets_and_fractions() {
        assert_eq!(parse_rfc3339("1970-01-01T00:00:00Z"), Some(0));
        assert_eq!(parse_rfc3339("1970-01-01T00:00:00.5Z"), Some(500));
        assert_eq!(parse_rfc3339("1970-01-01T00:00:00.123999Z"), Some(123));
        assert_eq!(parse_rfc3339("1970-01-01T01:00:00+01:00"), Some(0));
        assert_eq!(parse_rfc3339("1969-12-31T23:00:00-01:00"), Some(0));
    }

    #[test]
    fn test_parse_rfc3339_refuses_malformed_times() {
        for value in [
            "",
            "1970-01-01",
            "1970-01-01T00:00:00",
            "1970-01-01T00:00:00.Z",
            "1970-01-01T00:00:00.1234567890Z",
            "1970-02-30T00:00:00Z",
            "1970-01-01t00:00:00z",
            "1970-01-01T00:00:00+0100",
        ] {
            assert_eq!(parse_rfc3339(value), None, "{value}");
        }
    }

    #[test]
    fn test_catalog_with_refuses_duplicates() {
        let cheer = Catalog::static_catalog()
            .lookup("bits.cheered")
            .cloned()
            .unwrap();
        let err = Catalog::static_catalog().with([cheer]).unwrap_err();
        assert!(matches!(err, RulesError::DuplicateEntry(t) if t == "bits.cheered"));
    }

    #[test]
    fn test_enum_from_str_refuses_unknown_values() {
        let err = "weather".parse::<Domain>().unwrap_err();
        assert!(matches!(
            err,
            RulesError::UnknownValue { axis: "Domain", .. }
        ));
        assert_eq!(
            "otherChannel".parse::<Audience>(),
            Ok(Audience::OtherChannel)
        );
        assert_eq!(Audience::SelfAudience.to_string(), "self");
    }
}
