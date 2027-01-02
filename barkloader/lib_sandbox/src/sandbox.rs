use crate::error::{Error, InvokeBlockingError};
use crate::function_executor::FunctionExecutor;
use crate::function_result::resolve_function_result;
use crate::host::{
    ActionRunner, HostContext, InvocationContext, MAX_INVOCATION_TIMEOUT, RunCaller,
};
use crate::metrics::{FunctionMetrics, Outcome};
use crate::models::request::InvokeRequest;
use crate::module_registry::ModuleRegistry;
use crate::resource_access::{InstanceId, ResourceAccess, parse_instance_id};
use crate::runtime::limits::{SandboxLimits, SandboxLimitsError};
use serde_json::Value;
use std::sync::Arc;
use std::time::{Duration, Instant};
use tokio::sync::Semaphore;
use tracing::{debug, error, warn};
use woofx3_cloudevents::{BaseEvent, EventOrigin, now_iso8601};

#[derive(Clone)]
pub struct SandboxFactory {
    registry: Arc<ModuleRegistry>,
    host_ctx: HostContext,
    limits: SandboxLimits,
    /// One permit per invocation slot, shared by every clone of the factory.
    permits: Arc<Semaphore>,
    metrics: FunctionMetrics,
}

impl SandboxFactory {
    pub fn new(
        registry: Arc<ModuleRegistry>,
        host_ctx: HostContext,
        limits: SandboxLimits,
    ) -> Result<Self, SandboxLimitsError> {
        limits.validate()?;
        Ok(Self {
            registry,
            host_ctx,
            limits,
            permits: Arc::new(Semaphore::new(limits.max_concurrent_invocations)),
            metrics: FunctionMetrics::global(),
        })
    }

    pub fn create(&self) -> Result<Sandbox, Error> {
        Sandbox::with_metrics(
            self.registry.clone(),
            self.host_ctx.clone(),
            self.limits,
            self.metrics.clone(),
        )
    }

    /// Creates a fresh `Sandbox` and invokes `request` on Tokio's blocking
    /// thread pool.
    ///
    /// `Sandbox::invoke` drives the QuickJS/Lua runtime synchronously, and
    /// host-side calls it makes along the way (module settings fetch via
    /// `ctx.module.settings`, `ctx.http.request`, ...) block on their own
    /// async I/O internally. Calling `Sandbox::invoke` directly from an
    /// async task panics with "Cannot start a runtime from within a
    /// runtime." This is the single sanctioned entry point for invoking a
    /// sandboxed function from async code — every caller (WebSocket
    /// invoke, the background-task scheduler, the field-options
    /// responder) should go through this rather than calling
    /// `Sandbox::invoke` directly, so the hazard can't be reintroduced by
    /// a future call site forgetting to offload it.
    ///
    /// At most `max_concurrent_invocations` run at once, so a burst or a few
    /// runaway modules cannot take every thread of the blocking pool. A call
    /// waits for a free slot for `permit_wait` or until its deadline, whichever
    /// comes first, and is refused with [`InvokeBlockingError::Busy`] after
    /// that. The wait counts against the invocation's deadline.
    pub async fn invoke_blocking(
        &self,
        request: InvokeRequest,
    ) -> Result<Value, InvokeBlockingError> {
        let deadline = Instant::now() + invocation_timeout(request.timeout_ms);
        let wait = self
            .limits
            .permit_wait
            .min(deadline.saturating_duration_since(Instant::now()));
        let permit = match tokio::time::timeout(wait, self.permits.clone().acquire_owned()).await {
            Ok(Ok(permit)) => permit,
            // The factory never closes its semaphore.
            Ok(Err(closed)) => {
                return Err(InvokeBlockingError::Invoke(format!(
                    "sandbox invocation slots are closed: {closed}"
                )));
            }
            Err(_) => {
                return Err(InvokeBlockingError::Busy {
                    max_concurrent: self.limits.max_concurrent_invocations,
                    waited_ms: u64::try_from(wait.as_millis()).unwrap_or(u64::MAX),
                });
            }
        };
        // Created here, not on the blocking thread, so it is a child of the
        // caller's span; the module itself never sees the trace context.
        let span = tracing::info_span!(
            "barkloader.function",
            function = %request.function,
        );
        let factory = self.clone();
        // The closure's return value has to cross back from the blocking
        // thread pool into this async task, so it has to be `Send`. `Error`
        // isn't (it wraps `mlua::Error`, which can box a non-`Sync` `dyn
        // StdError`) — flatten to a string on the blocking side rather than
        // requiring every error source in this crate to be thread-safe just
        // to satisfy `spawn_blocking`.
        match tokio::task::spawn_blocking(move || {
            // Held until the invocation ends, even when the caller stops
            // waiting for it.
            let _permit = permit;
            let _entered = span.enter();
            factory
                .create()
                .and_then(|mut sandbox| sandbox.invoke_until(request, deadline))
                .map_err(|e| e.to_string())
        })
        .await
        {
            Ok(Ok(value)) => Ok(value),
            Ok(Err(msg)) => Err(InvokeBlockingError::Invoke(msg)),
            Err(join_err) => Err(InvokeBlockingError::TaskJoin(join_err.to_string())),
        }
    }
}

pub struct Sandbox {
    registry: Arc<ModuleRegistry>,
    function_executor: FunctionExecutor,
    host_ctx: HostContext,
    metrics: FunctionMetrics,
}

/// How long an invocation may run: the requested `timeout_ms`, capped at
/// `MAX_INVOCATION_TIMEOUT`, which is also the default.
fn invocation_timeout(timeout_ms: Option<u64>) -> Duration {
    timeout_ms
        .map(Duration::from_millis)
        .unwrap_or(MAX_INVOCATION_TIMEOUT)
        .min(MAX_INVOCATION_TIMEOUT)
}

impl Sandbox {
    pub fn new(
        registry: Arc<ModuleRegistry>,
        host_ctx: HostContext,
        limits: SandboxLimits,
    ) -> Result<Self, Error> {
        Self::with_metrics(registry, host_ctx, limits, FunctionMetrics::global())
    }

    /// A sandbox that reports through `metrics`; the factory shares one set of
    /// instruments across every sandbox it creates.
    pub fn with_metrics(
        registry: Arc<ModuleRegistry>,
        host_ctx: HostContext,
        limits: SandboxLimits,
        metrics: FunctionMetrics,
    ) -> Result<Self, Error> {
        limits.validate()?;
        Ok(Self {
            registry,
            function_executor: FunctionExecutor::new(limits),
            host_ctx,
            metrics,
        })
    }

    /// Runs `request` with a deadline of its `timeout_ms` from now.
    pub fn invoke(&mut self, request: InvokeRequest) -> Result<Value, Error> {
        let deadline = Instant::now() + invocation_timeout(request.timeout_ms);
        self.invoke_until(request, deadline)
    }

    fn invoke_until(&mut self, request: InvokeRequest, deadline: Instant) -> Result<Value, Error> {
        debug!("Invoking function function={}", request.function);
        let function = self.registry.get_function(&request.function)?;
        debug!(
            "Executing sandbox function={} entry_point={}",
            request.function,
            function.resolved_entry_point()
        );

        // Canonical function path is `<module_id>:function:<func_id>`
        // (validated by `ModuleRegistry::get_function`). The leading
        // segment is the manifest-local module id, which the storage
        // namespace uses to scope auto-emitted change events.
        let module_id = request.function.split(':').next().unwrap_or("").to_string();

        let meta = self.registry.get_module_metadata(&module_id);
        let mut permissions = self.registry.permissions(&module_id);
        // A URL the streamer entered in a `url` setting is a destination they
        // chose, so its origin is granted for this invocation. Read per
        // invocation: the streamer can change it at any time.
        let url_settings = self.registry.url_settings(&module_id);
        if !url_settings.is_empty() {
            let values = self
                .host_ctx
                .settings
                .list_by_module(&module_id)
                .unwrap_or_default();
            for id in &url_settings {
                if let Some(grant) = values
                    .get(id)
                    .and_then(Value::as_str)
                    .and_then(crate::net::origin_grant)
                {
                    permissions.insert(grant);
                }
            }
        }
        let resource_link_settings = self.registry.resource_link_settings(&module_id);
        let protected_settings = self.registry.protected_settings(&module_id);
        let local_endpoints = self.registry.local_endpoints(&module_id);
        let invocation = InvocationContext {
            event: request.event,
            user: request.user.unwrap_or(Value::Null),
            host: self.host_ctx.clone(),
            module_id,
            module_name: meta.as_ref().map(|m| m.name.clone()).unwrap_or_default(),
            module_version: meta.as_ref().map(|m| m.version.clone()).unwrap_or_default(),
            permissions,
            protected_settings,
            local_endpoints,
            resource_link_settings,
            deadline,
        };

        let started = Instant::now();
        let executed = self.function_executor.execute(&function, &invocation);
        self.metrics.record(
            &invocation.module_id,
            &function.name,
            started.elapsed(),
            if executed.is_ok() {
                Outcome::Ok
            } else {
                Outcome::Error
            },
        );
        let result = executed.and_then(|value| {
            self.publish_requested_events(
                &invocation.module_id,
                request.workflow_chain.clone(),
                invocation.is_simulated(),
                value,
            )
        });

        match &result {
            Ok(value) => {
                if value.as_object().is_some_and(|o| o.is_empty()) {
                    warn!(
                        "Function invoke returned empty object function={} — check module source and ctx.event.parameters",
                        request.function
                    );
                }
                debug!(
                    "Function invoke succeeded function={} result={}",
                    request.function, value
                );
            }
            Err(err) => {
                error!(
                    "Function invoke failed function={} error={}",
                    request.function, err
                );
            }
        }

        result
    }

    /// Publishes the events a `ctx.result` asks for and returns the value the
    /// caller should see. An envelope that breaks the rules fails the
    /// invocation and publishes nothing.
    ///
    /// A publish that fails is logged, not returned: the function's own effects
    /// (a storage write) have already happened, and failing it would invite a
    /// retry that applies them twice.
    ///
    /// Each event carries `workflow_chain`, the chain of workflow runs the call
    /// was part of, so a loop that runs through a module function is still one
    /// the workflow engine can see, and `simulated` when the call was part of
    /// a simulation.
    fn publish_requested_events(
        &self,
        module_id: &str,
        workflow_chain: Option<String>,
        simulated: bool,
        value: Value,
    ) -> Result<Value, Error> {
        let (value, events) = resolve_function_result(value, &self.registry.event_types(module_id))
            .map_err(Error::RuntimeError)?;
        let source = format!("module/{module_id}");
        for event in events {
            let bus_type = event.event_type;
            let mut envelope = BaseEvent::new(&bus_type, &source, event.data)
                .with_origin(EventOrigin::Module)
                .with_time(now_iso8601())
                .with_workflow_chain(workflow_chain.clone())
                .with_simulated(simulated);
            if let Some(platform) = self.registry.event_platform(module_id, &bus_type) {
                envelope = envelope.with_platform(platform);
            }
            let envelope = envelope.to_value();
            let published = envelope
                .map_err(|err| err.to_string())
                .and_then(|envelope| self.host_ctx.nats.publish(&bus_type, envelope));
            if let Err(err) = published {
                error!(
                    "Publishing {} for module {} failed: {}",
                    bus_type, module_id, err
                );
            }
        }
        Ok(value)
    }
}

/// How deep `ctx.resources.run` may nest: an action that runs an action that
/// runs an action. Real chains are one level; the cap stops a loop between two
/// modules' actions from exhausting the stack.
const MAX_RUN_DEPTH: u32 = 4;

thread_local! {
    /// `ctx.resources.run` calls in flight on this thread. A nested run
    /// executes on the caller's thread, so this counts the chain.
    static RUN_DEPTH: std::cell::Cell<u32> = const { std::cell::Cell::new(0) };
    /// Why the deepest failed run in the current chain failed. Each level of
    /// a chain that fails would otherwise wrap the error below it, and the
    /// runtimes cut long messages short, losing the one reason that matters.
    static RUN_FAILURE: std::cell::RefCell<Option<String>> = const { std::cell::RefCell::new(None) };
}

/// The engine's `ActionRunner`: resolves the action from the providing
/// module's manifest and invokes its function in a fresh sandbox on the
/// caller's thread, as that module.
///
/// Built before the `HostContext` it runs with — which holds it — so the
/// context is bound afterwards with `bind`.
///
/// A nested run takes no invocation slot: its caller's thread already holds
/// one, and waiting for a second while every slot is held by such callers
/// would never end.
pub struct SandboxActionRunner {
    registry: Arc<ModuleRegistry>,
    limits: SandboxLimits,
    host: std::sync::OnceLock<HostContext>,
}

impl SandboxActionRunner {
    pub fn new(
        registry: Arc<ModuleRegistry>,
        limits: SandboxLimits,
    ) -> Result<Arc<Self>, SandboxLimitsError> {
        limits.validate()?;
        Ok(Arc::new(Self {
            registry,
            limits,
            host: std::sync::OnceLock::new(),
        }))
    }

    /// Hands the runner the context nested runs use. Only the first call
    /// takes effect.
    pub fn bind(&self, host: HostContext) {
        let _ = self.host.set(host);
    }
}

impl ActionRunner for SandboxActionRunner {
    fn run(
        &self,
        caller: &RunCaller<'_>,
        canonical_id: &str,
        verb: &str,
        params: Value,
    ) -> Result<Value, String> {
        let depth = RUN_DEPTH.with(|d| d.get());
        if depth == 0 {
            RUN_FAILURE.with(|f| f.replace(None));
        }
        let result = if depth >= MAX_RUN_DEPTH {
            Err(format!(
                "ctx.resources.run: actions nested more than {MAX_RUN_DEPTH} deep; is there a loop?"
            ))
        } else {
            RUN_DEPTH.with(|d| d.set(depth + 1));
            let result = self.run_inner(caller, canonical_id, verb, params);
            RUN_DEPTH.with(|d| d.set(depth));
            result
        };
        match result {
            Ok(value) => {
                // Whatever failed further down was handled on the way up.
                RUN_FAILURE.with(|f| f.replace(None));
                Ok(value)
            }
            Err(err) => {
                let reason = RUN_FAILURE.with(|f| f.borrow().clone()).unwrap_or(err);
                RUN_FAILURE.with(|f| f.replace(Some(reason.clone())));
                Err(reason)
            }
        }
    }
}

impl SandboxActionRunner {
    fn run_inner(
        &self,
        caller: &RunCaller<'_>,
        canonical_id: &str,
        verb: &str,
        params: Value,
    ) -> Result<Value, String> {
        let host = self
            .host
            .get()
            .ok_or_else(|| "ctx.resources.run: the engine is still starting".to_string())?;
        let Some(InstanceId { owner, kind, .. }) = parse_instance_id(canonical_id) else {
            return Err(format!(
                "ctx.resources.run: {canonical_id:?} is not a resource instance id"
            ));
        };
        if verb.is_empty() || verb.contains(':') {
            return Err(format!("ctx.resources.run: {verb:?} is not an action name"));
        }

        let access = ResourceAccess::new(
            caller.module_id,
            caller.resource_link_settings,
            host.settings.as_ref(),
        );
        if !access
            .may_read(canonical_id)
            .map_err(|e| format!("ctx.resources.run: {e}"))?
        {
            return Err(format!(
                "ctx.resources.run: {} may act only on a resource it owns or one its settings link to, and {canonical_id} is neither",
                caller.module_id
            ));
        }

        let found = host
            .resources
            .get(canonical_id)
            .map_err(|e| format!("ctx.resources.run: look up {canonical_id}: {e}"))?
            .ok_or_else(|| {
                format!(
                    "ctx.resources.run: {canonical_id} does not exist — it may have been deleted"
                )
            })?;
        if found.kind != kind {
            return Err(format!(
                "ctx.resources.run: {canonical_id} is a {}, not a {kind}",
                found.kind
            ));
        }

        let action = format!("{kind}.{verb}");
        let function = self
            .registry
            .action_function(owner, &action)
            .ok_or_else(|| format!("ctx.resources.run: {owner} has no `{action}` action"))?;

        // The action runs with the providing module's grants, so the caller
        // must already hold them: running it is no way to borrow them.
        let mut missing: Vec<String> = self
            .registry
            .permissions(owner)
            .into_iter()
            .filter(|p| !caller.permissions.contains(p))
            .collect();
        if !missing.is_empty() {
            missing.sort();
            return Err(format!(
                "ctx.resources.run: {owner}'s `{action}` needs {}, which {} does not declare",
                missing.join(", "),
                caller.module_id
            ));
        }

        let remaining = caller.deadline.saturating_duration_since(Instant::now());
        if remaining.is_zero() {
            return Err("ctx.resources.run: the invocation ran out of time".to_string());
        }

        let mut parameters = match params {
            Value::Object(map) => map,
            Value::Null => serde_json::Map::new(),
            _ => return Err("ctx.resources.run: params must be an object".to_string()),
        };
        parameters.insert(
            "target".to_string(),
            Value::String(canonical_id.to_string()),
        );
        let mut event = serde_json::json!({ "parameters": parameters });
        if caller.simulated {
            event["simulated"] = Value::Bool(true);
        }
        let request = InvokeRequest {
            function: format!("{owner}:function:{function}"),
            event,
            user: None,
            params: Value::Null,
            workflow_chain: None,
            timeout_ms: Some(remaining.as_millis() as u64),
        };

        Sandbox::new(self.registry.clone(), host.clone(), self.limits)
            .and_then(|mut sandbox| sandbox.invoke(request))
            .map_err(|e| format!("ctx.resources.run: {owner}'s `{action}` failed: {e}"))
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::host::NatsPublisher;
    use crate::host::noop::noop_host_context;
    use crate::module_registry::{ModuleMetadata, ModuleState, RegisteredModule};
    use serde_json::json;
    use std::sync::Mutex;

    #[derive(Default)]
    struct RecordingNats {
        subjects: Mutex<Vec<String>>,
        fail: bool,
    }

    impl NatsPublisher for RecordingNats {
        fn publish(&self, subject: &str, _data: Value) -> Result<(), String> {
            self.subjects.lock().unwrap().push(subject.to_string());
            if self.fail {
                return Err("bus down".to_string());
            }
            Ok(())
        }
    }

    fn sandbox_declaring(event: &str, nats: Arc<RecordingNats>) -> Sandbox {
        let registry = Arc::new(ModuleRegistry::new());
        registry
            .register_module(
                "kofi".to_string(),
                RegisteredModule {
                    metadata: ModuleMetadata {
                        name: "kofi".to_string(),
                        version: "1.0.0".to_string(),
                        installed_at: 0,
                        updated_at: 0,
                    },
                    functions: Default::default(),
                    state: ModuleState::Active,
                    event_types: [(event.to_string(), None)].into_iter().collect(),
                    permissions: Default::default(),
                    protected_settings: Default::default(),
                    local_endpoints: Default::default(),
                    resource_link_settings: Default::default(),
                    oauth: Default::default(),
                    actions: Default::default(),
                },
            )
            .unwrap();
        let mut host = noop_host_context();
        host.nats = nats;
        Sandbox::new(registry, host, SandboxLimits::default()).unwrap()
    }

    fn announcing(event: &str) -> Value {
        crate::function_result::build_result_value(json!(null), json!([{ "type": event }]))
    }

    #[test]
    fn test_publish_requested_events_publishes_the_declared_name() {
        let nats = Arc::new(RecordingNats::default());
        let sandbox = sandbox_declaring("kofi.donation.received", nats.clone());
        sandbox
            .publish_requested_events("kofi", None, false, announcing("kofi.donation.received"))
            .unwrap();
        assert_eq!(
            *nats.subjects.lock().unwrap(),
            ["kofi.donation.received".to_string()]
        );
    }

    #[test]
    fn test_publish_requested_events_logs_a_failed_publish_and_still_succeeds() {
        let nats = Arc::new(RecordingNats {
            fail: true,
            ..Default::default()
        });
        let sandbox = sandbox_declaring("kofi.donation.received", nats.clone());
        let outcome = sandbox.publish_requested_events(
            "kofi",
            None,
            false,
            announcing("kofi.donation.received"),
        );
        assert!(outcome.is_ok());
        assert_eq!(nats.subjects.lock().unwrap().len(), 1);
    }

    #[test]
    fn test_publish_requested_events_refuses_an_undeclared_event_and_publishes_nothing() {
        let nats = Arc::new(RecordingNats::default());
        let sandbox = sandbox_declaring("kofi.donation.received", nats.clone());
        let outcome = sandbox.publish_requested_events(
            "kofi",
            None,
            false,
            announcing("kofi.subscription.paid"),
        );
        assert!(outcome.is_err());
        assert!(nats.subjects.lock().unwrap().is_empty());
    }
}
