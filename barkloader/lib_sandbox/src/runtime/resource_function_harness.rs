//! Runs one of the bundled woofx3 module's resource-kind functions in the real
//! QuickJS runtime, against an in-memory store that honours compare-and-set
//! and a resource client that knows one instance. What a function returns goes
//! through the same `ctx.result` checks the engine applies, against the
//! triggers the real manifest declares, and the events it would publish are
//! kept for the test to read.
//!
//! Lives here rather than beside the module's JS because the module directory
//! is zipped into the binary whole, and because what these tests prove is the
//! pairing of that JS with this crate's `ctx.storage` and `ctx.resources`
//! bindings — which only exist in here.

use crate::function_result::{ModuleEvent, resolve_function_result};
use crate::host::noop::noop_host_context;
use crate::host::recording::RecordingSchedule;
use crate::host::{
    CompareAndSetOutcome, InvocationContext, ResourceClient, ResourceInstance, StorageClient,
    StorageSetOptions, StreamClient,
};
use crate::runtime::RuntimeAdapter;
use crate::runtime::quickjs::QuickJSAdapter;
use serde_json::{Value, json};
use std::collections::{HashMap, HashSet};
use std::sync::{Arc, Mutex};

/// One value per (namespace, key), plus a record of each write's options. When
/// `lose_next_race` is set, the next compare-and-set is refused as though
/// another writer had just stored the value it holds.
#[derive(Default)]
pub struct MemoryStorage {
    values: Mutex<HashMap<(String, String), Value>>,
    pub write_options: Mutex<Vec<StorageSetOptions>>,
    pub lose_next_race: Mutex<Option<Value>>,
}

impl StorageClient for MemoryStorage {
    fn get(&self, namespace: &str, key: &str) -> Result<Option<Value>, String> {
        Ok(self
            .values
            .lock()
            .unwrap()
            .get(&(namespace.into(), key.into()))
            .cloned())
    }

    fn set(
        &self,
        namespace: &str,
        key: &str,
        value: Value,
        options: StorageSetOptions,
    ) -> Result<(), String> {
        self.write_options.lock().unwrap().push(options);
        self.values
            .lock()
            .unwrap()
            .insert((namespace.into(), key.into()), value);
        Ok(())
    }

    fn compare_and_set(
        &self,
        namespace: &str,
        key: &str,
        expected: Option<&Value>,
        value: Value,
        options: StorageSetOptions,
    ) -> Result<CompareAndSetOutcome, String> {
        let address = (namespace.to_string(), key.to_string());
        let mut values = self.values.lock().unwrap();
        if let Some(raced) = self.lose_next_race.lock().unwrap().take() {
            values.insert(address, raced.clone());
            return Ok(CompareAndSetOutcome {
                swapped: false,
                current: Some(raced),
            });
        }
        if values.get(&address) != expected {
            return Ok(CompareAndSetOutcome {
                swapped: false,
                current: values.get(&address).cloned(),
            });
        }
        self.write_options.lock().unwrap().push(options);
        values.insert(address, value.clone());
        Ok(CompareAndSetOutcome {
            swapped: true,
            current: Some(value),
        })
    }
}

/// Knows the instances a test gave it.
struct KnownInstances(Mutex<Vec<ResourceInstance>>);

impl ResourceClient for KnownInstances {
    fn create(
        &self,
        _: &str,
        _: &str,
        _: &str,
        _: &str,
        _: &Value,
    ) -> Result<ResourceInstance, String> {
        Err("not used".into())
    }
    fn delete(&self, _: &str) -> Result<(), String> {
        Err("not used".into())
    }
    fn get(&self, canonical_id: &str) -> Result<Option<ResourceInstance>, String> {
        Ok(self
            .0
            .lock()
            .unwrap()
            .iter()
            .find(|instance| instance.canonical_id == canonical_id)
            .cloned())
    }
    fn list_by_kind(&self, _: &str) -> Result<Vec<ResourceInstance>, String> {
        Ok(self.0.lock().unwrap().clone())
    }
}

/// A stream whose state the test sets; offline until it does.
pub struct FakeStream(pub Mutex<Result<bool, String>>);

impl StreamClient for FakeStream {
    fn is_live(&self) -> Result<bool, String> {
        self.0.lock().unwrap().clone()
    }
}

/// One function file and the resource instances it is run against.
pub struct Harness {
    source: &'static str,
    target: String,
    pub storage: Arc<MemoryStorage>,
    resources: Arc<KnownInstances>,
    /// Every `ctx.schedule` call the functions run so far made.
    pub schedule: Arc<RecordingSchedule>,
    pub stream: Arc<FakeStream>,
    /// Every event the functions run so far asked to publish, in order.
    pub events: Mutex<Vec<ModuleEvent>>,
}

impl Harness {
    /// `target` is the instance's canonical id, `{module}:{kind}:{instance}`;
    /// `kind` is what the instance claims to be, which a test may set to
    /// something else to check the function refuses it.
    pub fn new(source: &'static str, target: &str, kind: &str, settings: Value) -> Self {
        Self {
            source,
            target: target.to_string(),
            storage: Arc::new(MemoryStorage::default()),
            resources: Arc::new(KnownInstances(Mutex::new(vec![instance_at(
                target, kind, settings,
            )]))),
            schedule: Arc::new(RecordingSchedule::default()),
            stream: Arc::new(FakeStream(Mutex::new(Ok(false)))),
            events: Mutex::new(Vec::new()),
        }
    }

    /// Makes a second instance known, for a function that reaches two.
    pub fn with_instance(self, target: &str, kind: &str, settings: Value) -> Self {
        self.resources
            .0
            .lock()
            .unwrap()
            .push(instance_at(target, kind, settings));
        self
    }

    pub fn run(&self, entry_point: &str, parameters: Value) -> Result<Value, String> {
        let mut host = noop_host_context();
        host.storage = self.storage.clone();
        host.resources = self.resources.clone();
        host.schedule = self.schedule.clone();
        host.stream = self.stream.clone();
        let invocation = InvocationContext {
            event: json!({ "parameters": parameters }),
            user: Value::Null,
            host,
            module_id: "woofx3".to_string(),
            module_name: "woofx3".to_string(),
            module_version: "0.7.0".to_string(),
            permissions: Default::default(),
            protected_settings: Default::default(),
            local_endpoints: Default::default(),
            resource_link_settings: Default::default(),
            deadline: std::time::Instant::now() + crate::host::MAX_INVOCATION_TIMEOUT,
        };
        let returned = QuickJSAdapter::new(crate::runtime::limits::SandboxLimits::default())
            .unwrap()
            .execute(self.source, entry_point, &invocation)
            .map_err(|err| err.to_string())?;
        let (value, events) = resolve_function_result(returned, &manifest_event_types())?;
        self.events.lock().unwrap().extend(events);
        Ok(value)
    }

    /// The events published so far, as `(type, data)`, emptying the record.
    pub fn take_events(&self) -> Vec<(String, Value)> {
        self.events
            .lock()
            .unwrap()
            .drain(..)
            .map(|event| (event.event_type, event.data))
            .collect()
    }

    /// The `ctx.schedule` calls made so far, as the recording client formats
    /// them, emptying the record.
    pub fn take_schedule_calls(&self) -> Vec<String> {
        self.schedule.params.lock().unwrap().clear();
        self.schedule.calls.lock().unwrap().drain(..).collect()
    }

    /// The target's value, at the key every resource kind keeps it under.
    pub fn stored(&self) -> Option<Value> {
        self.stored_at(&self.target)
    }

    pub fn stored_at(&self, target: &str) -> Option<Value> {
        self.storage
            .get("woofx3", &format!("state:{target}"))
            .unwrap()
    }

    pub fn store(&self, value: Value) {
        self.storage
            .set(
                "woofx3",
                &format!("state:{}", self.target),
                value,
                StorageSetOptions::default(),
            )
            .unwrap();
        self.storage.write_options.lock().unwrap().clear();
    }
}

fn instance_at(target: &str, kind: &str, settings: Value) -> ResourceInstance {
    let instance_id = target.rsplit(':').next().unwrap_or_default().to_string();
    ResourceInstance {
        canonical_id: target.to_string(),
        module_name: "woofx3".to_string(),
        kind: kind.to_string(),
        display_name: instance_id.clone(),
        instance_id,
        settings,
    }
}

/// The canonical `event` of every eventbus trigger the bundled woofx3 manifest declares.
fn manifest_event_types() -> HashSet<String> {
    let manifest: Value =
        serde_json::from_str(include_str!("../../../../modules/woofx3/manifest.json"))
            .expect("bundled woofx3 manifest parses");
    manifest["triggers"]
        .as_array()
        .into_iter()
        .flatten()
        .filter(|trigger| trigger["type"] == "eventbus")
        .filter_map(|trigger| {
            trigger["event"]
                .as_str()
                .map(woofx3_eventrules::canonical_name)
        })
        .collect()
}
