//! Rewrites a dated manifest as an undated one, which is what the engine
//! stores and what every reader of a stored manifest expects.

use serde_json::{Map, Value, json};

use crate::ManifestError;

type Object = Map<String, Value>;

/// Where an undated trigger or action would carry what a dated one says about
/// itself. The undated `category` is free text with another meaning, so the
/// two cannot share a key.
pub const OFFER_KEY: &str = "offer";

/// The platform the engine integrates itself. Must match `TWITCH_PLATFORM` in
/// barkloader/lib_module/src/manifest_validate.rs.
const ENGINE_PLATFORM: &str = "twitch";

const OFFER_FIELDS: [&str; 7] = [
    "category",
    "resourceKind",
    "internal",
    "lookup",
    "alsoOutsideApp",
    "icon",
    "label",
];

/// What the screens that still group by `taxonomy` show for a trigger
/// category. A category left out is listed under its module there.
const TRIGGER_TAXONOMY: [(&str, &str); 25] = [
    ("ad_break", "stream.ads"),
    ("bits.badge_tier.reached", "alert.cheer"),
    ("bits.cheered", "alert.cheer"),
    ("charity.donation.received", "alert.donation"),
    ("chat.announcement.posted", "alert.chat"),
    ("chat.message.posted", "alert.chat"),
    ("command", "system.chat"),
    ("follow.received", "alert.follow"),
    ("gift", "alert.gift"),
    ("hype_train.started", "alert.hypetrain"),
    ("membership", "alert.subscription"),
    ("order", "alert.purchase"),
    ("raid.cancelled", "alert.raid"),
    ("raid.received", "alert.raid"),
    ("reward.redeemed", "alert.channelpoints"),
    ("shared.chat.announcement.posted", "alert.shared.chat"),
    ("shared.raid.received", "alert.shared.raid"),
    ("shared.subscription", "alert.shared.subscription"),
    ("stream", "alert.stream"),
    ("subscription", "alert.subscription"),
    ("subscription.gift_forwarded", "alert.subscription"),
    ("subscription.gift_upgraded", "alert.subscription"),
    ("subscription.prime_upgraded", "alert.subscription"),
    ("tip", "alert.donation"),
    ("watch_streak.shared", "alert.watchstreak"),
];

/// The same for an action category.
const ACTION_TAXONOMY: [(&str, &str); 5] = [
    ("alert.play", "overlay.alerts"),
    ("chat.send", "chat"),
    ("command.run", "workflow"),
    ("profile.read", "platform"),
    ("widget.show", "overlay.scenes"),
];

/// The same for the kinds of thing the bundled module declares, as a trigger
/// and as an action. Another package's entries on these kinds, and entries on
/// its own kinds, are listed under that package.
const RESOURCE_KIND_TAXONOMY: [(&str, &str, Option<&str>); 6] = [
    ("counter", "system.counter", Some("tools.counter")),
    ("database", "system.database", Some("tools.database")),
    ("form", "system.viewer", None),
    ("queue", "system.queue", Some("tools.queue")),
    ("schedule", "system.schedule", Some("tools.schedule")),
    ("timer", "system.timer", Some("tools.timer")),
];

/// Logged from the start although other events of a counter are not, and kept
/// off the Alerts menu by `platform.system`.
const GOAL_REACHED_EVENT: &str = "goal.reached";
const GOAL_REACHED_TAXONOMY: [&str; 3] = ["system.counter", "platform.system", "alert.counter"];

/// Rewrites `manifest`, which already follows the schema.
pub(crate) fn rewrite(mut manifest: Object) -> Result<Object, ManifestError> {
    refuse_what_cannot_install(&manifest)?;
    manifest.remove("manifestVersion");
    manifest.remove("downloads");

    let mut undated = Object::new();
    if let Some(Value::Object(meta)) = manifest.remove("meta") {
        undated.extend(meta);
    }
    // The app shows a module's stored taxonomy as its tags.
    rename(&mut undated, "tags", "taxonomy");
    if let Some(Value::Object(access)) = manifest.remove("access") {
        undated.extend(access);
    }
    let namespace = manifest
        .get("eventNamespace")
        .and_then(Value::as_str)
        .map(str::to_owned);
    let own_kinds: Vec<String> = manifest
        .get("resourceKinds")
        .and_then(Value::as_array)
        .into_iter()
        .flatten()
        .filter_map(|kind| kind.get("id").and_then(Value::as_str))
        .map(str::to_owned)
        .collect();

    for_each(&mut manifest, "triggers", |trigger| {
        rename(trigger, "settings", "schema");
        let taxonomy = trigger_taxonomy(trigger, namespace.as_deref(), &own_kinds);
        // The stored `platform` labels events the module sends. The engine labels
        // Twitch's itself, and refuses the label from any other module.
        if trigger.get("platform").and_then(Value::as_str) == Some(ENGINE_PLATFORM) {
            trigger.remove("platform");
        }
        finish_entry(trigger, taxonomy);
        Ok(())
    })?;
    for_each(&mut manifest, "actions", |action| {
        rename(action, "settings", "schema");
        let taxonomy = lookup(&ACTION_TAXONOMY, action)
            .or_else(|| own_kind(action, &own_kinds).and_then(|(_, _, shown)| shown));
        finish_entry(action, taxonomy.into_iter().map(str::to_owned).collect());
        Ok(())
    })?;
    for_each(&mut manifest, "widgets", |widget| {
        rename(widget, "settings", "settingsSchema");
        rename(widget, "path", "entry");
        rename(widget, "folder", "assets");
        if let Some(category) = widget.remove("category") {
            let shown = if category == "panel" {
                json!("overlay")
            } else {
                category
            };
            widget.insert("taxonomy".to_owned(), json!([shown]));
        }
        Ok(())
    })?;
    for_each(&mut manifest, "resourceKinds", |kind| {
        rename(kind, "id", "kind");
        rename(kind, "settings", "schema");
        Ok(())
    })?;
    rename(&mut manifest, "resourceKinds", "resources");
    for_each(&mut manifest, "functions", fill_function)?;
    for_each(&mut manifest, "commands", |command| {
        command.entry("type").or_insert_with(|| json!("prefix"));
        Ok(())
    })?;
    for_each(&mut manifest, "settings", setting_default_as_text)?;

    undated.extend(manifest);
    Ok(undated)
}

/// Overlays and alerts are refused rather than dropped: an install without
/// them would report success for a package that is missing its point.
fn refuse_what_cannot_install(manifest: &Object) -> Result<(), ManifestError> {
    for (list, what) in [("scenes", "overlays"), ("alerts", "alerts")] {
        if !is_empty(manifest.get(list)) {
            return Err(ManifestError::CannotInstall {
                reason: format!("this woofx3 cannot install {what} from a package yet"),
            });
        }
    }
    let describes_only = |key: &str| {
        matches!(
            key,
            "manifestVersion" | "meta" | "minEngineVersion" | "requires" | "access" | "downloads"
        )
    };
    let installs = manifest
        .iter()
        .any(|(key, value)| !describes_only(key) && !is_empty(Some(value)));
    if !installs && !is_empty(manifest.get("downloads")) {
        return Err(ManifestError::CannotInstall {
            reason: "this package only holds files to download, so there is nothing to install"
                .to_owned(),
        });
    }
    Ok(())
}

fn is_empty(value: Option<&Value>) -> bool {
    value
        .and_then(Value::as_array)
        .is_none_or(|list| list.is_empty())
}

fn for_each(
    manifest: &mut Object,
    list: &str,
    mut change: impl FnMut(&mut Object) -> Result<(), ManifestError>,
) -> Result<(), ManifestError> {
    let entries = manifest.get_mut(list).and_then(Value::as_array_mut);
    for entry in entries
        .into_iter()
        .flatten()
        .filter_map(Value::as_object_mut)
    {
        change(entry)?;
    }
    Ok(())
}

fn rename(object: &mut Object, from: &str, to: &str) {
    if let Some(value) = object.remove(from) {
        object.insert(to.to_owned(), value);
    }
}

fn own_kind(
    entry: &Object,
    own_kinds: &[String],
) -> Option<(&'static str, &'static str, Option<&'static str>)> {
    let kind = entry.get("resourceKind").and_then(Value::as_str)?;
    RESOURCE_KIND_TAXONOMY
        .into_iter()
        .find(|(id, _, _)| *id == kind && own_kinds.iter().any(|own| own == kind))
}

fn lookup(table: &[(&str, &'static str)], entry: &Object) -> Option<&'static str> {
    let category = entry.get("category").and_then(Value::as_str)?;
    table
        .iter()
        .find(|(id, _)| *id == category)
        .map(|(_, taxonomy)| *taxonomy)
}

fn finish_entry(entry: &mut Object, taxonomy: Vec<String>) {
    let offer: Object = OFFER_FIELDS
        .iter()
        .filter_map(|field| {
            entry
                .remove(*field)
                .map(|value| ((*field).to_owned(), value))
        })
        .collect();
    entry.insert(OFFER_KEY.to_owned(), Value::Object(offer));
    entry.insert("taxonomy".to_owned(), json!(taxonomy));
}

fn trigger_taxonomy(
    trigger: &Object,
    namespace: Option<&str>,
    own_kinds: &[String],
) -> Vec<String> {
    let event = trigger.get("event").and_then(Value::as_str).unwrap_or("");
    let kind = own_kind(trigger, own_kinds);
    if kind.is_some() && event == GOAL_REACHED_EVENT {
        return GOAL_REACHED_TAXONOMY.map(str::to_owned).to_vec();
    }
    let group = lookup(&TRIGGER_TAXONOMY, trigger).or_else(|| kind.map(|(_, shown, _)| shown));
    let named = trigger.get("platform").and_then(Value::as_str);
    let is_alert = group.is_some_and(|name| name.starts_with("alert."));
    // Without a namespace of its own, an alert is of an event several
    // platforms send, except one named after the module that sends it.
    let implied = (is_alert && !event.starts_with("module.")).then(|| namespace.unwrap_or("any"));
    named
        .or(implied)
        .map(|platform| format!("platform.{platform}"))
        .into_iter()
        .chain(group.map(str::to_owned))
        .collect()
}

fn fill_function(function: &mut Object) -> Result<(), ManifestError> {
    if !function.contains_key("runtime") {
        let path = function.get("path").and_then(Value::as_str).unwrap_or("");
        let runtime = match path.rsplit_once('.').map(|(_, extension)| extension) {
            Some("js") => "js",
            Some("lua") => "lua",
            _ => {
                return Err(ManifestError::CannotInstall {
                    reason: format!(
                        "function {path:?} does not end in .js or .lua, so it needs a `runtime`"
                    ),
                });
            }
        };
        function.insert("runtime".to_owned(), json!(runtime));
    }
    if !function.contains_key("entryPoint")
        && let Some(id) = function.get("id").cloned()
    {
        function.insert("entryPoint".to_owned(), id);
    }
    Ok(())
}

/// Stored settings are text. A default of the wrong kind is refused here,
/// because as text it could no longer be told apart from a right one.
fn setting_default_as_text(setting: &mut Object) -> Result<(), ManifestError> {
    let Some(default) = setting.get("defaultValue") else {
        return Ok(());
    };
    let kind = setting.get("type").and_then(Value::as_str).unwrap_or("");
    let text = match (kind, default) {
        ("toggle", Value::Bool(_)) | ("number", Value::Number(_)) | ("list", Value::Array(_)) => {
            default.to_string()
        }
        ("toggle" | "number" | "list", _) => {
            let id = setting.get("id").and_then(Value::as_str).unwrap_or("");
            return Err(ManifestError::CannotInstall {
                reason: format!(
                    "setting {id:?} is a {kind}, and its `defaultValue` {default} is not"
                ),
            });
        }
        (_, Value::String(text)) => text.clone(),
        (_, other) => other.to_string(),
    };
    setting.insert("defaultValue".to_owned(), Value::String(text));
    Ok(())
}
