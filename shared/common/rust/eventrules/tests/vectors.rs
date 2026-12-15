//! The Rust runtime against the vectors the Go and TypeScript runtimes are
//! tested with (shared/common/golang/eventrules/runtime_test.go and
//! api/tests/event-rules-contract.test.ts), so all three answer every rule
//! the same way.

use std::path::PathBuf;

use serde_json::{Value, json};
use woofx3_eventrules::{
    Catalog, Envelope, Facts, KindEntry, Provenance, Publisher, RULES_VERSION, RulesError,
    always_logged, browser_default, classify, emits_actor, events_from, is_default_alert_taxonomy,
    is_fresh, is_pattern, kind_from_trigger, log_withheld, may_claim, may_declare, may_keep,
    may_publish, may_publish_as_module, metric, proxy_natives, proxy_subscription,
    proxy_subscriptions, retention, session_total, sources, static_types, stream_tally,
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
fn test_vectors_policies() {
    let vectors = read_vectors("policies.json");
    let policies: [NamedPolicy; 8] = [
        ("alwaysLogged", always_logged),
        ("browserDefault", browser_default),
        ("logWithheld", log_withheld),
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
    let mut failures = Vec::new();
    for case in cases(&vectors, "sources") {
        let got = json!(sources(
            case["type"].as_str().unwrap(),
            case["platform"].as_str().unwrap()
        ));
        if got != case["want"] {
            failures.push(format!("sources {}: {got}", case["name"]));
        }
    }
    for case in cases(&vectors, "proxyNatives") {
        let got = json!(proxy_natives(case["platform"].as_str().unwrap()));
        if got != case["want"] {
            failures.push(format!("proxyNatives {}: {got}", case["name"]));
        }
    }
    for case in cases(&vectors, "eventsFrom") {
        let got = json!(events_from(
            case["platform"].as_str().unwrap(),
            case["native"].as_str().unwrap()
        ));
        if got != case["want"] {
            failures.push(format!("eventsFrom {}: {got}", case["name"]));
        }
    }
    assert!(failures.is_empty(), "{}", failures.join("\n"));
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
            case["claimed"].as_str(),
        ));
        if verdict != case["verdict"] {
            failures.push(format!("{}: {verdict}", case["name"]));
        }
    }
    for case in cases(&vectors, "keep") {
        let provenance: Provenance = case["provenance"].as_str().unwrap().parse().unwrap();
        let verdict = verdict_view(may_keep(
            case["moduleId"].as_str().unwrap(),
            case["trigger"].as_str().unwrap(),
            provenance,
        ));
        if verdict != case["verdict"] {
            failures.push(format!("keep {}: {verdict}", case["name"]));
        }
    }
    for case in cases(&vectors, "claim") {
        let verdict = verdict_view(may_claim(case["namespace"].as_str().unwrap()));
        if verdict != case["verdict"] {
            failures.push(format!("claim {}: {verdict}", case["name"]));
        }
    }
    for case in cases(&vectors, "publish") {
        let publisher: Publisher = case["publisher"].as_str().unwrap().parse().unwrap();
        let verdict = verdict_view(may_publish(publisher, case["type"].as_str().unwrap()));
        if verdict != case["verdict"] {
            failures.push(format!("{}: {verdict}", case["name"]));
        }
    }
    for case in cases(&vectors, "publishAsModule") {
        let provenance: Provenance = case["provenance"].as_str().unwrap().parse().unwrap();
        let verdict = verdict_view(may_publish_as_module(
            case["moduleId"].as_str().unwrap(),
            provenance,
            case["type"].as_str().unwrap(),
        ));
        if verdict != case["verdict"] {
            failures.push(format!("{}: {verdict}", case["name"]));
        }
    }
    for case in cases(&vectors, "alertTaxonomy") {
        let entry = case["entry"].as_str().unwrap();
        if json!(is_default_alert_taxonomy(entry)) != case["default"] {
            failures.push(format!("alert taxonomy {entry}"));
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
