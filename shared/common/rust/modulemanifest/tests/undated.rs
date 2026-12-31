use serde_json::{Value, json};
use woofx3_modulemanifest::{ManifestError, to_undated};

fn dated(sections: Value) -> Value {
    let mut manifest = json!({
        "manifestVersion": "2026-12-31",
        "meta": {
            "id": "sample",
            "name": "Sample",
            "version": "1.0.0",
            "description": "A sample.",
            "category": "tools",
        },
    });
    let object = manifest.as_object_mut().expect("an object");
    object.extend(sections.as_object().expect("an object").clone());
    manifest
}

fn rewrite(sections: Value) -> Value {
    to_undated(dated(sections))
        .expect("accepted")
        .expect("was dated")
}

fn refusal(sections: Value) -> String {
    match to_undated(dated(sections)) {
        Err(ManifestError::CannotInstall { reason }) => reason,
        other => panic!("expected CannotInstall, got {other:?}"),
    }
}

fn trigger(fields: Value) -> Value {
    let mut trigger =
        json!({ "id": "t", "name": "T", "type": "eventbus", "event": "follow.received" });
    trigger
        .as_object_mut()
        .expect("an object")
        .extend(fields.as_object().expect("an object").clone());
    trigger
}

#[test]
fn test_to_undated_leaves_an_undated_manifest_to_the_caller() {
    let manifest = json!({ "id": "sample", "name": "Sample", "category": "chat" });
    assert_eq!(to_undated(manifest), Ok(None));
}

#[test]
fn test_to_undated_moves_every_renamed_part() {
    let mut manifest = dated(json!({
        "access": { "local": [], "oauth": [] },
        "triggers": [trigger(json!({ "category": "follow.received", "icon": "heart", "settings": [] }))],
        "widgets": [{
            "id": "w", "name": "W", "path": "w/index.html", "folder": "w",
            "surfaces": ["scene"], "category": "panel", "settings": [],
        }],
        "functions": [{ "id": "greet", "name": "Greet", "path": "functions/greet.lua" }],
    }));
    manifest["meta"]["tags"] = json!(["cozy"]);
    manifest["meta"]["minEngineVersion"] = json!("0.105.0");

    let undated = to_undated(manifest).expect("accepted").expect("was dated");
    assert_eq!(
        undated,
        json!({
            "id": "sample",
            "name": "Sample",
            "version": "1.0.0",
            "description": "A sample.",
            "category": "tools",
            "taxonomy": ["cozy"],
            "minEngineVersion": "0.105.0",
            "local": [],
            "oauth": [],
            "triggers": [{
                "id": "t", "name": "T", "type": "eventbus", "event": "follow.received", "schema": [],
                "offer": { "category": "follow.received", "icon": "heart" },
                "taxonomy": ["platform.any", "alert.follow"],
            }],
            "widgets": [{
                "id": "w", "name": "W", "entry": "w/index.html", "assets": "w",
                "surfaces": ["scene"], "taxonomy": ["overlay"], "settingsSchema": [],
            }],
            "functions": [{
                "id": "greet", "name": "Greet", "path": "functions/greet.lua",
                "runtime": "lua", "entryPoint": "greet",
            }],
        })
    );
}

#[test]
fn test_to_undated_lists_a_trigger_where_todays_screens_look() {
    let kofi = json!({ "eventNamespace": "kofi" });
    let counter = json!({ "resourceKinds": [{ "id": "counter", "name": "Counter" }] });
    let none = json!({});
    for (package, fields, taxonomy) in [
        (
            &none,
            json!({ "category": "follow.received", "platform": "twitch" }),
            json!(["platform.twitch", "alert.follow"]),
        ),
        (
            &kofi,
            json!({ "category": "tip", "event": "kofi.tip" }),
            json!(["platform.kofi", "alert.donation"]),
        ),
        (
            &none,
            json!({ "category": "gift", "event": "module.sample.gift" }),
            json!(["alert.gift"]),
        ),
        (&none, json!({ "category": "game" }), json!([])),
        (&none, json!({ "internal": true }), json!([])),
        (
            &counter,
            json!({ "resourceKind": "counter", "event": "counter.changed" }),
            json!(["system.counter"]),
        ),
        (
            &counter,
            json!({ "resourceKind": "counter", "event": "goal.reached" }),
            json!(["system.counter", "platform.system", "alert.counter"]),
        ),
        (
            &none,
            json!({ "resourceKind": "counter", "event": "goal.reached" }),
            json!([]),
        ),
    ] {
        let mut sections = package.clone();
        sections["triggers"] = json!([trigger(fields.clone())]);
        assert_eq!(
            rewrite(sections)["triggers"][0]["taxonomy"],
            taxonomy,
            "{fields}"
        );
    }
}

#[test]
fn test_to_undated_never_labels_a_modules_events_as_twitch() {
    let fields = json!({ "category": "follow.received", "platform": "twitch" });
    let undated = rewrite(json!({ "triggers": [trigger(fields)] }));
    assert_eq!(undated["triggers"][0].get("platform"), None);

    let fields = json!({ "category": "follow.received", "platform": "kofi" });
    let undated = rewrite(json!({ "triggers": [trigger(fields)] }));
    assert_eq!(undated["triggers"][0]["platform"], "kofi");
}

#[test]
fn test_to_undated_stores_a_setting_default_as_text() {
    for (kind, default, stored) in [
        ("toggle", json!(true), "true"),
        ("number", json!(7), "7"),
        ("text", json!("hello"), "hello"),
    ] {
        let setting = json!({ "id": "s", "label": "S", "type": kind, "defaultValue": default });
        let undated = rewrite(json!({ "settings": [setting] }));
        assert_eq!(undated["settings"][0]["defaultValue"], stored, "{kind}");
    }
    let setting = json!({ "id": "s", "label": "S", "type": "toggle", "defaultValue": "yes" });
    assert_eq!(
        refusal(json!({ "settings": [setting] })),
        r#"setting "s" is a toggle, and its `defaultValue` "yes" is not"#
    );
}

#[test]
fn test_to_undated_refuses_what_it_cannot_install() {
    let file = json!([{ "id": "a", "name": "A", "path": "a.json" }]);
    let download = json!([{ "id": "a", "name": "A", "kind": "file", "path": "a.png" }]);
    let function = json!([{ "id": "a", "name": "A", "path": "functions/a.py" }]);
    for (sections, reason) in [
        (json!({ "scenes": file }), "overlays"),
        (json!({ "alerts": file }), "alerts"),
        (json!({ "downloads": download }), "nothing to install"),
        (json!({ "functions": function }), "needs a `runtime`"),
    ] {
        let message = refusal(sections.clone());
        assert!(message.contains(reason), "{sections}: {message}");
    }
}
