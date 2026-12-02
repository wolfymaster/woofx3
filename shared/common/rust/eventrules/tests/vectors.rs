//! The Rust runtime against the vectors the Go and TypeScript runtimes are
//! tested with (shared/common/golang/eventrules/runtime_test.go and
//! api/tests/event-rules-contract.test.ts), so all three answer every rule
//! the same way.

use std::path::PathBuf;

use serde_json::{Value, json};
use woofx3_eventrules::{
    BUS_NAMES, BusNames, Catalog, Envelope, Facts, KindEntry, Provenance, Publisher, RULES_VERSION,
    RefusalCode, RulesError, alert_default_on, alertable, always_logged, browser_default, bus_name,
    canonical_name, canonical_pattern, classify, emits_actor, from_legacy, is_fresh, is_pattern,
    kind_from_trigger, legacy_name, log_offered, may_declare, may_publish, metric,
    proxy_subscription, proxy_subscriptions, retention, session_total, static_types, stream_tally,
    wakes_engine,
};

/// A policy and the name the vectors give it.
type NamedPolicy = (&'static str, fn(&Facts) -> bool);

fn read_vectors(name: &str) -> Value {
    let path = PathBuf::from(env!("CARGO_MANIFEST_DIR"))
        .join("../../contracts/testdata/event-rules")
        .join(name);
    let raw = std::fs::read(&path).unwrap_or_else(|e| panic!("reading {path:?}: {e}"));
    let vectors: Value =
        serde_json::from_slice(&raw).unwrap_or_else(|e| panic!("parsing {path:?}: {e}"));
    assert_eq!(
        vectors["rulesVersion"],
        json!(RULES_VERSION),
        "{name} is for another rulesVersion"
    );
    vectors
}

fn cases<'a>(vectors: &'a Value, key: &str) -> &'a Vec<Value> {
    let cases = vectors[key]
        .as_array()
        .unwrap_or_else(|| panic!("the vectors have no {key}"));
    assert!(!cases.is_empty(), "the vectors have no {key}");
    cases
}

fn catalog_with(entries: &Value) -> Catalog {
    let entries: Vec<KindEntry> = match entries {
        Value::Null => Vec::new(),
        entries => serde_json::from_value(entries.clone()).expect("vector entries"),
    };
    Catalog::static_catalog()
        .with(entries)
        .expect("vector entries join the catalog")
}

/// Deserializing is how a Rust caller reads an envelope; a field of the wrong
/// JSON type fails there, the same refusal as a malformed envelope.
fn classify_raw(catalog: &Catalog, envelope: &Value) -> Result<Facts, RulesError> {
    let envelope: Envelope = serde_json::from_value(envelope.clone())
        .map_err(|e| RulesError::MalformedEnvelope(e.to_string()))?;
    classify(catalog, &envelope)
}

fn facts_view(f: &Facts) -> Value {
    json!({
        "known": f.entry.is_some(),
        "type": f.r#type,
        "platform": f.platform,
        "simulated": f.simulated,
        "actor": f.actor.as_ref().map(|a| json!({ "id": a.id, "login": a.login })),
        "amount": f.amount,
        "timeMs": f.time_ms,
    })
}

fn error_code(err: &RulesError) -> &'static str {
    match err {
        RulesError::MalformedEnvelope(_) => "malformedEnvelope",
        RulesError::UnknownType(_) => "unknownType",
        RulesError::Pattern(_) => "pattern",
        RulesError::DuplicateEntry(_) => "duplicateEntry",
        RulesError::InvalidEntry(_) => "invalidEntry",
        RulesError::MalformedEmits(_) => "malformedEmits",
        RulesError::UnknownValue { .. } => "unknownValue",
        RulesError::Refused { .. } => "refused",
    }
}

#[test]
fn test_vectors_classify() {
    let vectors = read_vectors("classify.json");
    let mut failures = Vec::new();
    for case in cases(&vectors, "cases") {
        let name = case["name"].as_str().unwrap();
        let outcome = classify_raw(&catalog_with(&case["entries"]), &case["envelope"]);
        match (&case["error"], outcome) {
            (Value::String(code), Err(err)) if error_code(&err) == code => {}
            (Value::Null, Ok(facts)) if facts_view(&facts) == case["facts"] => {}
            (_, outcome) => failures.push(format!("{name}: got {outcome:?}")),
        }
    }
    for case in cases(&vectors, "triggers") {
        let trigger = case["trigger"].as_str().unwrap();
        let outcome = kind_from_trigger(&Catalog::static_catalog(), trigger);
        match (&case["error"], &outcome) {
            (Value::String(code), Err(err)) if error_code(err) == code => {}
            (Value::Null, Ok(entry)) if json!(entry.r#type) == case["type"] => {}
            _ => failures.push(format!("trigger {trigger}: got {outcome:?}")),
        }
    }
    for case in cases(&vectors, "catalogs") {
        let name = case["name"].as_str().unwrap();
        let entries: Vec<KindEntry> = serde_json::from_value(case["entries"].clone()).unwrap();
        let outcome = Catalog::static_catalog().with(entries);
        let code = outcome.as_ref().err().map(error_code);
        if json!(code) != case["error"] {
            failures.push(format!("{name}: got {code:?}"));
        }
    }
    assert!(failures.is_empty(), "{}", failures.join("\n"));
}

#[test]
fn test_vectors_legacy() {
    let vectors = read_vectors("legacy.json");
    let mut failures = Vec::new();
    for case in cases(&vectors, "cases") {
        let name = case["name"].as_str().unwrap();
        let envelope: Envelope = serde_json::from_value(case["envelope"].clone()).unwrap();
        let got = from_legacy(&envelope).map(|stamp| {
            let origin = format!("{:?}", stamp.origin).to_lowercase();
            json!({ "origin": origin, "simulated": stamp.simulated })
        });
        if got.as_ref().ok() != Some(&case["want"]) {
            failures.push(format!("{name}: got {got:?}"));
        }
    }
    for case in cases(&vectors, "errors") {
        let name = case["name"].as_str().unwrap();
        let envelope: Envelope = serde_json::from_value(case["envelope"].clone()).unwrap();
        let code = from_legacy(&envelope).err().map(|e| error_code(&e));
        if json!(code) != case["error"] {
            failures.push(format!("{name}: got {code:?}"));
        }
    }
    assert!(failures.is_empty(), "{}", failures.join("\n"));
}

#[test]
fn test_vectors_policies() {
    let vectors = read_vectors("policies.json");
    let policies: [NamedPolicy; 10] = [
        ("alertDefaultOn", alert_default_on),
        ("alertable", alertable),
        ("alwaysLogged", always_logged),
        ("browserDefault", browser_default),
        ("logOffered", log_offered),
        ("metric", metric),
        ("proxySubscription", proxy_subscription),
        ("sessionTotal", session_total),
        ("streamTally", stream_tally),
        ("wakesEngine", wakes_engine),
    ];
    let mut failures = Vec::new();
    for case in cases(&vectors, "cases") {
        let name = case["name"].as_str().unwrap();
        let facts = classify_raw(&catalog_with(&case["entries"]), &case["envelope"])
            .unwrap_or_else(|e| panic!("{name}: {e}"));
        let answers: serde_json::Map<String, Value> = policies
            .iter()
            .map(|(policy, answer)| (policy.to_string(), json!(answer(&facts))))
            .collect();
        if Value::Object(answers.clone()) != case["policies"] {
            failures.push(format!("{name}: policies {answers:?}"));
        }
        let rule = retention(&facts);
        let rule = json!({ "class": rule.class, "maxAgeMs": rule.max_age_ms });
        if rule != case["retention"] {
            failures.push(format!("{name}: retention {rule}"));
        }
        let now_ms = case["nowMs"].as_i64().unwrap();
        let fresh = is_fresh(&facts, now_ms, case["maxAgeMs"].as_i64());
        if json!(fresh) != case["fresh"] {
            failures.push(format!("{name}: fresh {fresh}"));
        }
    }
    assert!(failures.is_empty(), "{}", failures.join("\n"));
    assert_eq!(json!(proxy_subscriptions()), vectors["proxySubscriptions"]);
    let lists: serde_json::Map<String, Value> = policies
        .iter()
        .map(|(name, policy)| (name.to_string(), json!(static_types(*policy))))
        .collect();
    assert_eq!(Value::Object(lists), vectors["staticTypes"]);
}

fn verdict_view(outcome: Result<(), RulesError>) -> Value {
    match outcome {
        Ok(()) => json!({ "ok": true }),
        Err(RulesError::Refused { code, namespace }) => {
            json!({ "code": code.to_string(), "namespace": namespace })
        }
        Err(err) => json!({ "error": err.to_string() }),
    }
}

#[test]
fn test_vectors_declare_and_publish() {
    let vectors = read_vectors("declare.json");
    let mut failures = Vec::new();
    for case in cases(&vectors, "declare") {
        let provenance: Provenance = case["provenance"].as_str().unwrap().parse().unwrap();
        let verdict = verdict_view(may_declare(
            case["moduleId"].as_str().unwrap(),
            case["trigger"].as_str().unwrap(),
            provenance,
        ));
        if verdict != case["verdict"] {
            failures.push(format!("{}: {verdict}", case["name"]));
        }
    }
    for case in cases(&vectors, "publish") {
        let publisher: Publisher = case["publisher"].as_str().unwrap().parse().unwrap();
        let verdict = verdict_view(may_publish(publisher, case["type"].as_str().unwrap()));
        if verdict != case["verdict"] {
            failures.push(format!("{}: {verdict}", case["name"]));
        }
    }
    for case in cases(&vectors, "patterns") {
        let subject = case["subject"].as_str().unwrap();
        if json!(is_pattern(subject)) != case["pattern"] {
            failures.push(format!("pattern {subject}"));
        }
    }
    for case in cases(&vectors, "emits") {
        let got = match emits_actor(case["emits"].as_str().unwrap()) {
            Ok((marked, actor)) => json!({
                "want": {
                    "marked": marked,
                    "actor": actor.map(|a| json!({
                        "id": a.id,
                        "login": a.login,
                        "anonymousWhen": a.anonymous_when,
                    })),
                }
            }),
            Err(err) => json!({ "error": error_code(&err) }),
        };
        let want = if case.get("error").is_some() {
            json!({ "error": case["error"] })
        } else {
            json!({ "want": case["want"] })
        };
        if got != want {
            failures.push(format!("emits {}: {got}", case["name"]));
        }
    }
    assert!(failures.is_empty(), "{}", failures.join("\n"));
}

fn string_of<'a>(case: &'a Value, key: &str) -> &'a str {
    case[key]
        .as_str()
        .unwrap_or_else(|| panic!("{case}: no {key}"))
}

#[test]
fn test_vectors_canonical_name() {
    let vectors = read_vectors("renames.json");
    for case in cases(&vectors, "canonicalName") {
        assert_eq!(
            canonical_name(string_of(case, "name")),
            string_of(case, "want")
        );
    }
}

#[test]
fn test_vectors_legacy_name() {
    let vectors = read_vectors("renames.json");
    for case in cases(&vectors, "legacyName") {
        assert_eq!(
            legacy_name(string_of(case, "name")),
            string_of(case, "want")
        );
    }
}

#[test]
fn test_vectors_canonical_pattern() {
    let vectors = read_vectors("renames.json");
    for case in cases(&vectors, "canonicalPattern") {
        assert_eq!(
            json!(canonical_pattern(string_of(case, "pattern"))),
            case["want"],
            "{}",
            case["pattern"]
        );
    }
}

#[test]
fn test_vectors_bus_name_in_both_eras() {
    let vectors = read_vectors("renames.json");
    for case in cases(&vectors, "busName") {
        for era in [BusNames::Legacy, BusNames::Canonical] {
            assert_eq!(
                bus_name(string_of(case, "name"), era),
                string_of(case, &era.to_string()),
                "{} in the {era} era",
                case["name"]
            );
        }
    }
    assert_eq!(BUS_NAMES, BusNames::Legacy);
    assert_eq!(bus_name("follow.received", BUS_NAMES), "channel.follow");
}

#[test]
fn test_vectors_grammar_names_are_canonical() {
    let vectors = read_vectors("renames.json");
    for name in cases(&vectors, "grammar") {
        let name = name.as_str().unwrap();
        assert_eq!(canonical_name(name), name);
    }
}

#[test]
fn test_bus_names_parses_only_its_two_spellings() {
    assert_eq!("legacy".parse::<BusNames>(), Ok(BusNames::Legacy));
    assert_eq!("canonical".parse::<BusNames>(), Ok(BusNames::Canonical));
    assert!(matches!(
        "Legacy".parse::<BusNames>(),
        Err(RulesError::UnknownValue {
            axis: "BusNames",
            ..
        })
    ));
}

#[test]
fn test_vectors_legacy_spelling_meets_canonical_rules() {
    let vectors = read_vectors("renames.json");
    let guards = &vectors["guards"];
    let mut failures = Vec::new();
    for case in guards["declare"].as_array().unwrap() {
        let provenance: Provenance = string_of(case, "provenance").parse().unwrap();
        let outcome = may_declare(
            string_of(case, "moduleId"),
            string_of(case, "trigger"),
            provenance,
        );
        if code_view(outcome) != case["verdict"] {
            failures.push(format!("declare {}", case["trigger"]));
        }
    }
    for case in guards["publish"].as_array().unwrap() {
        let outcome = may_publish(Publisher::Workflow, string_of(case, "type"));
        if code_view(outcome) != case["verdict"] {
            failures.push(format!("publish {}", case["type"]));
        }
    }
    assert!(failures.is_empty(), "{}", failures.join("\n"));
}

/// The verdict as renames.json spells it: the refusal code only.
fn code_view(outcome: Result<(), RulesError>) -> Value {
    match outcome {
        Ok(()) => json!({ "ok": true }),
        Err(RulesError::Refused { code, .. }) => json!({ "code": code.to_string() }),
        Err(err) => json!({ "error": err.to_string() }),
    }
}

#[test]
fn test_may_publish_refuses_legacy_and_canonical_alike() {
    for name in ["channel.follow", "follow.received"] {
        assert!(matches!(
            may_publish(Publisher::Workflow, name),
            Err(RulesError::Refused {
                code: RefusalCode::PlatformEvent,
                ..
            })
        ));
    }
}

#[test]
fn test_may_declare_refuses_legacy_and_canonical_alike() {
    for name in ["chat.command.sr", "command.sr.invoked"] {
        assert!(matches!(
            may_declare("acme", name, Provenance::User),
            Err(RulesError::Refused {
                code: RefusalCode::PlatformEvent | RefusalCode::Reserved,
                ..
            })
        ));
    }
}

#[test]
fn test_slug_names_survive_unicode_and_digits() {
    assert_eq!(canonical_name("chat.command.1up"), "command.1up.invoked");
    assert_eq!(
        canonical_name("chat.command.so-cool"),
        "command.so-cool.invoked"
    );
    assert_eq!(canonical_name("chat.command.café"), "command.café.invoked");
    assert_eq!(canonical_name("command.1up.invoked"), "command.1up.invoked");
    assert_eq!(legacy_name("command.1up.invoked"), "chat.command.1up");
}

#[test]
fn test_unknown_names_pass_through() {
    for name in [
        "acme.thing.happened",
        "",
        "chat.command.",
        "chat.command.a.b",
    ] {
        assert_eq!(canonical_name(name), name);
        assert_eq!(legacy_name(name), name);
    }
}
