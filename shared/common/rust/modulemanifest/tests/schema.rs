//! Checks the committed schema against the example manifests in
//! `shared/common/contracts/testdata/module-manifest`.

use serde_json::{Value, json};
use woofx3_modulemanifest::{
    ManifestError, ManifestFormat, format_of, min_engine_version, validate,
};

const VERSION: &str = "2026-12-31";

fn example(name: &str) -> Value {
    let path = format!(
        "{}/../../contracts/testdata/module-manifest/{name}.json",
        env!("CARGO_MANIFEST_DIR")
    );
    let text = std::fs::read_to_string(&path).unwrap_or_else(|e| panic!("{path}: {e}"));
    serde_json::from_str(&text).unwrap_or_else(|e| panic!("{path}: {e}"))
}

fn refusal(manifest: &Value) -> String {
    validate(manifest, VERSION)
        .expect_err("refused")
        .to_string()
}

#[test]
fn test_validate_accepts_an_example_of_every_store_category() {
    for (name, category) in [
        ("themes", "themes"),
        ("overlays", "overlays"),
        ("alerts", "alerts"),
        ("emotes", "emotes"),
        ("integrations", "integrations"),
        ("tools", "tools"),
        ("mixed", "overlays"),
    ] {
        let manifest = example(name);
        assert_eq!(manifest["meta"]["category"], category, "{name}");
        assert_eq!(
            format_of(&manifest),
            Ok(ManifestFormat::Dated(VERSION.to_owned())),
            "{name}"
        );
        validate(&manifest, VERSION).unwrap_or_else(|e| panic!("{name}: {e}"));
    }
}

#[test]
fn test_validate_refuses_an_unknown_name_at_every_level() {
    for (name, parent) in [
        ("tools", ""),
        ("tools", "/meta"),
        ("tools", "/functions/0"),
        ("tools", "/actions/0"),
        ("tools", "/actions/0/returns"),
        ("tools", "/actions/0/returns/fields/0"),
        ("tools", "/commands/0"),
        ("tools", "/commands/0/actions/0"),
        ("integrations", "/triggers/0"),
        ("integrations", "/settings/0"),
        ("overlays", "/widgets/0"),
        ("overlays", "/widgets/0/settings/0"),
        ("overlays", "/scenes/0"),
        ("overlays", "/assets/0"),
        ("alerts", "/alerts/0"),
        ("themes", "/themes/0"),
        ("emotes", "/downloads/0"),
    ] {
        let mut manifest = example(name);
        manifest
            .pointer_mut(parent)
            .and_then(Value::as_object_mut)
            .unwrap_or_else(|| panic!("{name}{parent} is an object"))
            .insert("comands".to_owned(), json!([]));
        let place = match parent.trim_start_matches('/') {
            "" => "the top level",
            path => path,
        };
        let message = refusal(&manifest);
        assert!(message.contains(&format!("{place}: ")), "{name}: {message}");
    }
}

#[test]
fn test_validate_refuses_names_of_the_undated_format() {
    for (pointer, key, value) in [
        ("", "id", json!("sample_dice")),
        ("", "category", json!("chat")),
        ("", "taxonomy", json!(["chat"])),
        ("", "permissions", json!([])),
        ("", "resources", json!([])),
        ("", "background_tasks", json!([])),
        ("/actions/0", "taxonomy", json!(["chat"])),
        ("/actions/0", "schema", json!([])),
    ] {
        let mut manifest = example("tools");
        manifest.pointer_mut(pointer).unwrap()[key] = value;
        assert!(
            refusal(&manifest).contains(&format!("unknown name {key}")),
            "{pointer}/{key}: {}",
            refusal(&manifest)
        );
    }
}

#[test]
fn test_validate_requires_exactly_one_way_of_grouping() {
    let grouped = |fields: Value| {
        let mut manifest = example("tools");
        let action = manifest["actions"][0].as_object_mut().unwrap();
        action.remove("category");
        action.extend(fields.as_object().unwrap().clone());
        validate(&manifest, VERSION)
    };
    for accepted in [
        json!({ "category": "other" }),
        json!({ "category": "other", "alsoOutsideApp": true }),
        json!({ "resourceKind": "counter" }),
        json!({ "resourceKind": "counter", "lookup": true }),
        json!({ "internal": true }),
    ] {
        assert_eq!(grouped(accepted.clone()), Ok(()), "{accepted}");
    }
    for refused in [
        json!({}),
        json!({ "category": "other", "internal": true }),
        json!({ "category": "other", "resourceKind": "counter" }),
        json!({ "internal": true, "alsoOutsideApp": true }),
    ] {
        let message = grouped(refused.clone()).expect_err("refused").to_string();
        assert!(
            message.contains("actions/0: needs exactly one of"),
            "{refused}: {message}"
        );
    }
    for refused in [
        json!({ "internal": false }),
        json!({ "category": "follow.received" }),
        json!({ "category": "dice" }),
    ] {
        let message = grouped(refused.clone()).expect_err("refused").to_string();
        assert!(message.contains("actions/0/"), "{refused}: {message}");
    }
}

#[test]
fn test_validate_requires_a_lookup_to_return_something() {
    let mut manifest = example("tools");
    let action = manifest["actions"][0].as_object_mut().unwrap();
    action.insert("lookup".to_owned(), json!(true));
    assert_eq!(validate(&manifest, VERSION), Ok(()));
    manifest["actions"][0]
        .as_object_mut()
        .unwrap()
        .remove("returns");
    assert!(refusal(&manifest).contains("returns"));
}

#[test]
fn test_format_of_matches_a_known_date_exactly() {
    let of = |version: Value| format_of(&json!({ "manifestVersion": version }));
    assert_eq!(
        format_of(&json!({ "id": "a" })),
        Ok(ManifestFormat::Undated)
    );
    assert_eq!(
        of(json!(VERSION)),
        Ok(ManifestFormat::Dated(VERSION.to_owned()))
    );
    for not_a_date in [
        json!(2),
        json!("2"),
        json!(""),
        json!(null),
        json!("2026-1-5"),
    ] {
        assert!(
            matches!(
                of(not_a_date.clone()),
                Err(ManifestError::VersionNotADate { .. })
            ),
            "{not_a_date}"
        );
    }
    for unknown in ["2020-01-01", "2026-12-30", "2027-01-01"] {
        assert!(
            matches!(
                of(json!(unknown)),
                Err(ManifestError::UnknownVersion { .. })
            ),
            "{unknown}"
        );
    }
}

#[test]
fn test_an_unknown_date_says_to_update_only_when_it_is_newer() {
    let message = |manifest: Value| format_of(&manifest).expect_err("refused").to_string();
    assert_eq!(
        message(json!({ "manifestVersion": "2020-01-01" })),
        "manifest format 2020-01-01 is not one this woofx3 reads (2026-12-31)"
    );
    assert!(
        message(json!({ "manifestVersion": "2030-01-01" }))
            .ends_with("; update woofx3 to install this module")
    );
    assert!(
        message(
            json!({ "manifestVersion": "2030-01-01", "meta": { "minEngineVersion": "2.0.0" } })
        )
        .ends_with("; update woofx3 to 2.0.0 or newer to install this module")
    );
}

#[test]
fn test_min_engine_version_is_read_from_meta_then_the_top() {
    for (manifest, expected) in [
        (
            json!({ "meta": { "minEngineVersion": "1.0.0" } }),
            Some("1.0.0"),
        ),
        (json!({ "minEngineVersion": "1.0.0" }), Some("1.0.0")),
        (
            json!({ "minEngineVersion": "1.0.0", "meta": { "minEngineVersion": "1.0.0" } }),
            Some("1.0.0"),
        ),
        (json!({}), None),
    ] {
        assert_eq!(min_engine_version(&manifest), Ok(expected), "{manifest}");
    }
    let mut manifest = example("tools");
    manifest["minEngineVersion"] = json!("0.90.0");
    assert!(matches!(
        validate(&manifest, VERSION),
        Err(ManifestError::MinEngineVersionDiffers { .. })
    ));
}
