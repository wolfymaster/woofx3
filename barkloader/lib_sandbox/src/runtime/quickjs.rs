use crate::error::Error;
use crate::host::{HostError, InvocationContext};
use crate::runtime::RuntimeAdapter;
use crate::runtime::limits::{Budget, ConversionLimits, SandboxLimits, Trip};
use rquickjs::{
    Array, Context, Ctx, Function as JsFunction, Object, Runtime, Value as JsValue, function::Opt,
    object::Accessor,
};
use serde_json::Value;
use std::cell::RefCell;
use std::collections::HashMap;
use std::rc::Rc;
use std::sync::Arc;
use std::sync::atomic::{AtomicU64, Ordering};
use std::time::Instant;

const DEFAULT_MAX_STACK_SIZE: usize = 1024 * 1024;

fn host_err(msg: impl Into<String>) -> rquickjs::Error {
    rquickjs::Error::new_from_js_message("host", "value", msg.into())
}

/// Throw `err` into the script as an `Error` whose `message` is the host's
/// message and whose `code` is set when the host gave one, so module code can
/// `catch (e) { if (e.code === "timeout") ... }`.
fn throw_host_error(ctx: &Ctx<'_>, err: &HostError) -> rquickjs::Error {
    let exception = match rquickjs::Exception::from_message(ctx.clone(), &err.message) {
        Ok(exception) => exception,
        Err(e) => return e,
    };
    if let Some(code) = &err.code
        && let Err(e) = exception.set("code", code.as_str())
    {
        return e;
    }
    ctx.throw(exception.into_value())
}

/// What one invocation has spent of its interrupt budget, and when it must
/// end. The interrupt handler outlives any one invocation, so `execute`
/// resets this before each run.
struct InterruptBudget {
    /// Fixed reference point: the deadline is stored as an offset from it so
    /// it fits an atomic.
    epoch: Instant,
    max_interrupts: u64,
    interrupts: AtomicU64,
    deadline_nanos: AtomicU64,
}

impl InterruptBudget {
    fn new(max_interrupts: u64) -> Self {
        Self {
            epoch: Instant::now(),
            max_interrupts,
            interrupts: AtomicU64::new(0),
            deadline_nanos: AtomicU64::new(0),
        }
    }

    fn reset(&self, deadline: Instant) {
        let offset = deadline.saturating_duration_since(self.epoch).as_nanos();
        self.deadline_nanos
            .store(u64::try_from(offset).unwrap_or(u64::MAX), Ordering::Relaxed);
        self.interrupts.store(0, Ordering::Relaxed);
    }

    /// Called by QuickJS; `true` stops the script with an uncatchable error.
    fn interrupt(&self) -> bool {
        self.interrupts.fetch_add(1, Ordering::Relaxed);
        self.trip().is_some()
    }

    /// Which budget, if any, the current invocation has run out of. Both only
    /// ever grow, so once tripped it stays tripped until the next `reset`.
    fn trip(&self) -> Option<Trip> {
        if self.interrupts.load(Ordering::Relaxed) > self.max_interrupts {
            return Some(Trip::Instructions);
        }
        let elapsed = u64::try_from(self.epoch.elapsed().as_nanos()).unwrap_or(u64::MAX);
        if elapsed >= self.deadline_nanos.load(Ordering::Relaxed) {
            return Some(Trip::Deadline);
        }
        None
    }
}

pub struct QuickJSAdapter {
    runtime: Runtime,
    budget: Arc<InterruptBudget>,
    limits: SandboxLimits,
}

impl QuickJSAdapter {
    pub fn new(limits: SandboxLimits) -> Result<Self, Error> {
        let runtime = Runtime::new()
            .map_err(|e| Error::RuntimeError(format!("QuickJS runtime init: {e}")))?;
        runtime.set_memory_limit(limits.memory_bytes);
        runtime.set_max_stack_size(DEFAULT_MAX_STACK_SIZE);

        let budget = Arc::new(InterruptBudget::new(limits.quickjs_max_interrupts));
        let handler_budget = budget.clone();
        runtime.set_interrupt_handler(Some(Box::new(move || handler_budget.interrupt())));

        Ok(Self {
            runtime,
            budget,
            limits,
        })
    }
}

impl RuntimeAdapter for QuickJSAdapter {
    fn execute(
        &self,
        code: &str,
        entry_point: &str,
        invocation: &InvocationContext,
    ) -> Result<Value, Error> {
        self.budget.reset(invocation.deadline);

        let context = Context::full(&self.runtime)
            .map_err(|e| Error::RuntimeError(format!("context creation: {e}")))?;

        let budget = &self.budget;
        let limits = self.limits.conversion;

        context.with(|ctx| {
            ctx.eval::<(), _>(code)
                .map_err(|e| to_sandbox_error(&ctx, budget, limits, e))?;

            let globals = ctx.globals();
            let func: JsFunction = globals.get(entry_point).map_err(|e| {
                Error::RuntimeError(format!("entry point '{entry_point}' not found: {e}"))
            })?;

            let ctx_obj = build_ctx_object(&ctx, invocation, limits)?;

            let result: JsValue = func
                .call((ctx_obj,))
                .map_err(|e| to_sandbox_error(&ctx, budget, limits, e))?;

            // The job queue is never run, so a Promise would never settle;
            // read as an object it has no own properties and would pass for
            // an empty result.
            if result.is_promise() {
                return Err(Error::AsyncEntryUnsupported);
            }
            if result.is_null() || result.is_undefined() {
                return Err(Error::RuntimeError(format!(
                    "entry point '{entry_point}' returned no value (expected an object)"
                )));
            }

            js_to_json(&result, &mut Budget::new(limits))
        })
    }
}

fn to_sandbox_error(
    ctx: &Ctx<'_>,
    budget: &InterruptBudget,
    limits: ConversionLimits,
    e: rquickjs::Error,
) -> Error {
    if let Some(trip) = budget.trip() {
        return trip.into();
    }
    // rquickjs reports a thrown value only as "Exception generated by QuickJS";
    // the value itself waits in the context. Without it, a module that throws a
    // clear message -- "counter: woofx3:counter:x does not exist" -- reaches the
    // workflow log as nothing anyone can act on.
    if matches!(e, rquickjs::Error::Exception) {
        return Error::RuntimeError(describe_thrown(&ctx.catch(), limits));
    }
    Error::RuntimeError(e.to_string())
}

/// What a module threw, as text: an Error's message, or the value itself.
/// A value too large to convert is described by the reason it was refused.
fn describe_thrown(thrown: &JsValue<'_>, limits: ConversionLimits) -> String {
    if let Some(exception) = thrown.as_exception()
        && let Some(message) = exception.message()
    {
        return message;
    }
    if let Some(text) = thrown.as_string().and_then(|s| s.to_string().ok()) {
        return text;
    }
    match js_to_json(thrown, &mut Budget::new(limits)) {
        Ok(value) => value.to_string(),
        Err(err) => format!("a module function threw a value that could not be read: {err}"),
    }
}

/// Converts a value a module passed to a host binding. A refusal is thrown
/// back into the script, where module code can catch it.
fn binding_arg(value: &JsValue<'_>, limits: ConversionLimits) -> rquickjs::Result<Value> {
    js_to_json(value, &mut Budget::new(limits)).map_err(|e| host_err(e.to_string()))
}

/// Converts a host binding's answer into a value for the script.
fn binding_return<'js>(
    ctx: &Ctx<'js>,
    value: &Value,
    limits: ConversionLimits,
) -> rquickjs::Result<JsValue<'js>> {
    json_to_js(ctx, value, &mut Budget::new(limits)).map_err(|e| host_err(e.to_string()))
}

fn json_to_js<'js>(
    ctx: &Ctx<'js>,
    value: &Value,
    budget: &mut Budget,
) -> Result<JsValue<'js>, Error> {
    budget.charge_node()?;
    match value {
        Value::Null => Ok(JsValue::new_undefined(ctx.clone())),
        Value::Bool(b) => Ok(JsValue::new_bool(ctx.clone(), *b)),
        Value::Number(n) => {
            if let Some(i) = n.as_i64() {
                if i >= i32::MIN as i64 && i <= i32::MAX as i64 {
                    Ok(JsValue::new_int(ctx.clone(), i as i32))
                } else {
                    Ok(JsValue::new_float(ctx.clone(), i as f64))
                }
            } else {
                Ok(JsValue::new_float(ctx.clone(), n.as_f64().unwrap_or(0.0)))
            }
        }
        Value::String(s) => {
            budget.charge_text(s.len())?;
            let js_str = rquickjs::String::from_str(ctx.clone(), s)
                .map_err(|e| Error::RuntimeError(e.to_string()))?;
            Ok(js_str.into())
        }
        Value::Array(arr) => budget.nested(|budget| {
            let js_arr = Array::new(ctx.clone()).map_err(|e| Error::RuntimeError(e.to_string()))?;
            for (i, v) in arr.iter().enumerate() {
                let js_v = json_to_js(ctx, v, budget)?;
                js_arr
                    .set(i, js_v)
                    .map_err(|e| Error::RuntimeError(e.to_string()))?;
            }
            Ok(js_arr.into())
        }),
        Value::Object(map) => budget.nested(|budget| {
            let obj = Object::new(ctx.clone()).map_err(|e| Error::RuntimeError(e.to_string()))?;
            for (k, v) in map {
                budget.charge_text(k.len())?;
                let js_v = json_to_js(ctx, v, budget)?;
                obj.set(k.as_str(), js_v)
                    .map_err(|e| Error::RuntimeError(e.to_string()))?;
            }
            Ok(obj.into())
        }),
    }
}

/// Converts a script value to JSON within `budget`. Recursion happens only
/// inside [`Budget::nested`], so depth is bounded and a cyclic value is
/// refused as too deep.
fn js_to_json(value: &JsValue<'_>, budget: &mut Budget) -> Result<Value, Error> {
    budget.charge_node()?;
    if value.is_null() || value.is_undefined() {
        Ok(Value::Null)
    } else if let Some(b) = value.as_bool() {
        Ok(Value::Bool(b))
    } else if let Some(i) = value.as_int() {
        Ok(Value::Number(i.into()))
    } else if let Some(f) = value.as_float() {
        Ok(serde_json::json!(f))
    } else if value.is_string() {
        let s = value
            .clone()
            .into_string()
            .ok_or_else(|| Error::RuntimeError("string conversion failed".into()))?;
        let rs = s
            .to_string()
            .map_err(|e| Error::RuntimeError(e.to_string()))?;
        budget.charge_text(rs.len())?;
        Ok(Value::String(rs))
    } else if value.is_function() || value.is_promise() {
        Err(Error::UnsupportedValue {
            type_name: format!("{:?}", value.type_of()),
        })
    } else if value.is_array() {
        let arr = value
            .clone()
            .into_array()
            .ok_or_else(|| Error::RuntimeError("array conversion failed".into()))?;
        budget.nested(|budget| {
            let mut result = Vec::new();
            for i in 0..arr.len() {
                let v: JsValue = arr.get(i).map_err(|e| Error::RuntimeError(e.to_string()))?;
                result.push(js_to_json(&v, budget)?);
            }
            Ok(Value::Array(result))
        })
    } else if value.is_object() {
        let obj = value
            .clone()
            .into_object()
            .ok_or_else(|| Error::RuntimeError("object conversion failed".into()))?;
        budget.nested(|budget| {
            let mut map = serde_json::Map::new();
            for entry in obj.props::<String, JsValue>() {
                let (k, v) = entry.map_err(|e| Error::RuntimeError(e.to_string()))?;
                budget.charge_text(k.len())?;
                map.insert(k, js_to_json(&v, budget)?);
            }
            Ok(Value::Object(map))
        })
    } else {
        Err(Error::UnsupportedValue {
            type_name: format!("{:?}", value.type_of()),
        })
    }
}

fn build_ctx_object<'js>(
    ctx: &Ctx<'js>,
    invocation: &InvocationContext,
    limits: ConversionLimits,
) -> Result<Object<'js>, Error> {
    let map = |e: rquickjs::Error| Error::RuntimeError(e.to_string());

    let ctx_obj = Object::new(ctx.clone()).map_err(map)?;

    let event_js = json_to_js(ctx, &invocation.event, &mut Budget::new(limits))?;
    ctx_obj.set("event", event_js).map_err(map)?;

    let user_js = json_to_js(ctx, &invocation.user, &mut Budget::new(limits))?;
    ctx_obj.set("user", user_js).map_err(map)?;

    build_crypto_namespace(ctx, &ctx_obj)?;
    build_storage_namespace(ctx, &ctx_obj, invocation, limits)?;
    build_http_namespace(ctx, &ctx_obj, invocation, limits)?;
    build_resources_namespace(ctx, &ctx_obj, invocation, limits)?;
    build_schedule_namespace(ctx, &ctx_obj, invocation, limits)?;
    build_stream_namespace(ctx, &ctx_obj, invocation)?;
    build_module_namespace(ctx, &ctx_obj, invocation, limits)?;
    build_log_namespace(ctx, &ctx_obj, invocation, limits)?;
    build_response_fn(ctx, &ctx_obj, limits)?;
    build_result_fn(ctx, &ctx_obj, limits)?;
    bind_extensions(ctx, &ctx_obj, invocation, limits)?;

    Ok(ctx_obj)
}

fn ensure_namespace_object<'js>(
    ctx: &Ctx<'js>,
    parent: &Object<'js>,
    namespace: &str,
) -> Result<Object<'js>, Error> {
    let map = |e: rquickjs::Error| Error::RuntimeError(e.to_string());
    let mut current = parent.clone();
    for segment in namespace.split('.') {
        let existing: Option<Object<'js>> = current.get(segment).ok();
        let next = match existing {
            Some(obj) => obj,
            None => {
                let obj = Object::new(ctx.clone()).map_err(map)?;
                current.set(segment, obj.clone()).map_err(map)?;
                obj
            }
        };
        current = next;
    }
    Ok(current)
}

fn bind_extensions<'js>(
    ctx: &Ctx<'js>,
    ctx_obj: &Object<'js>,
    invocation: &InvocationContext,
    limits: ConversionLimits,
) -> Result<(), Error> {
    let map = |e: rquickjs::Error| Error::RuntimeError(e.to_string());
    let scope = Arc::new(invocation.call_scope());
    for ext in invocation.host.extensions.iter() {
        let target = ensure_namespace_object(ctx, ctx_obj, ext.namespace())?;
        for func in ext.functions() {
            let name = func.name.clone();
            let func = func.clone();
            let namespace = ext.namespace().to_string();
            let scope = scope.clone();
            let js_func = JsFunction::new(ctx.clone(), move |ctx, arg: Opt<JsValue<'_>>| {
                let value = match arg.0 {
                    Some(v) => binding_arg(&v, limits)?,
                    None => Value::Null,
                };
                match func.call(&namespace, &scope, value) {
                    Ok(result) => binding_return(&ctx, &result, limits),
                    Err(err) => Err(throw_host_error(&ctx, &err)),
                }
            })
            .map_err(map)?;
            target.set(name.as_str(), js_func).map_err(map)?;
        }
    }
    Ok(())
}

/// `ctx.crypto` — see `runtime::crypto`. Pure computation: no host state.
fn build_crypto_namespace<'js>(ctx: &Ctx<'js>, ctx_obj: &Object<'js>) -> Result<(), Error> {
    let map = |e: rquickjs::Error| Error::RuntimeError(e.to_string());
    let crypto = Object::new(ctx.clone()).map_err(map)?;

    let hmac = JsFunction::new(
        ctx.clone(),
        |algorithm: String,
         key: String,
         data: String,
         encoding: Opt<String>|
         -> rquickjs::Result<String> {
            let encoding =
                super::crypto::Encoding::parse(encoding.0.as_deref()).map_err(host_err)?;
            super::crypto::hmac(&algorithm, &key, &data, encoding).map_err(host_err)
        },
    )
    .map_err(map)?;
    crypto.set("hmac", hmac).map_err(map)?;

    let verify_ed25519 = JsFunction::new(
        ctx.clone(),
        |public_key: String,
         signature: String,
         message: String,
         encoding: Opt<String>|
         -> rquickjs::Result<bool> {
            let encoding =
                super::crypto::Encoding::parse(encoding.0.as_deref()).map_err(host_err)?;
            super::crypto::verify_ed25519(&public_key, &signature, &message, encoding)
                .map_err(host_err)
        },
    )
    .map_err(map)?;
    crypto.set("verifyEd25519", verify_ed25519).map_err(map)?;

    let timing_safe_equal = JsFunction::new(ctx.clone(), |a: String, b: String| -> bool {
        super::crypto::timing_safe_equal(&a, &b)
    })
    .map_err(map)?;
    crypto
        .set("timingSafeEqual", timing_safe_equal)
        .map_err(map)?;

    ctx_obj.set("crypto", crypto).map_err(map)?;
    Ok(())
}

fn build_storage_namespace<'js>(
    ctx: &Ctx<'js>,
    ctx_obj: &Object<'js>,
    invocation: &InvocationContext,
    limits: ConversionLimits,
) -> Result<(), Error> {
    let map = |e: rquickjs::Error| Error::RuntimeError(e.to_string());
    let storage = Object::new(ctx.clone()).map_err(map)?;

    let store = invocation.host.storage.clone();
    let namespace = invocation.module_id.clone();
    let get_fn = JsFunction::new(ctx.clone(), move |ctx, key: String| {
        match store.get(&namespace, &key) {
            Ok(Some(v)) => binding_return(&ctx, &v, limits),
            Ok(None) => Ok(rquickjs::Value::new_null(ctx)),
            Err(e) => Err(host_err(e)),
        }
    })
    .map_err(map)?;
    storage.set("get", get_fn).map_err(map)?;

    let host = invocation.host.clone();
    let module_id = invocation.module_id.clone();
    let set_fn = JsFunction::new(
        ctx.clone(),
        move |_ctx: Ctx<'_>,
              key: String,
              value: JsValue<'_>,
              options: Opt<JsValue<'_>>|
              -> rquickjs::Result<()> {
            let json_val = binding_arg(&value, limits)?;
            let json_options = options
                .0
                .as_ref()
                .map(|v| binding_arg(v, limits))
                .transpose()?;
            super::host_bindings::storage_set(
                &host,
                &module_id,
                &key,
                json_val,
                super::host_bindings::parse_storage_set_options(json_options.as_ref()),
            )
            .map_err(host_err)?;
            Ok(())
        },
    )
    .map_err(map)?;
    storage.set("set", set_fn).map_err(map)?;

    let host = invocation.host.clone();
    let module_id = invocation.module_id.clone();
    let compare_and_set_fn = JsFunction::new(
        ctx.clone(),
        move |ctx, key: String, expected: JsValue, value: JsValue, options: Opt<JsValue>| {
            let json_expected = binding_arg(&expected, limits)?;
            let json_val = binding_arg(&value, limits)?;
            let json_options = options
                .0
                .as_ref()
                .map(|v| binding_arg(v, limits))
                .transpose()?;
            let outcome = super::host_bindings::storage_compare_and_set(
                &host,
                &module_id,
                &key,
                Some(json_expected),
                json_val,
                super::host_bindings::parse_storage_set_options(json_options.as_ref()),
            )
            .map_err(host_err)?;
            binding_return(&ctx, &outcome, limits)
        },
    )
    .map_err(map)?;
    storage
        .set("compareAndSet", compare_and_set_fn)
        .map_err(map)?;

    ctx_obj.set("storage", storage).map_err(map)?;
    Ok(())
}

fn build_http_namespace<'js>(
    ctx: &Ctx<'js>,
    ctx_obj: &Object<'js>,
    invocation: &InvocationContext,
    limits: ConversionLimits,
) -> Result<(), Error> {
    let map = |e: rquickjs::Error| Error::RuntimeError(e.to_string());
    let http = Object::new(ctx.clone()).map_err(map)?;

    let client = invocation.host.http.clone();
    let module_id = invocation.module_id.clone();
    let grants = invocation.permissions.clone();
    let deadline = invocation.deadline;
    let request_fn = JsFunction::new(
        ctx.clone(),
        move |ctx, url: String, method: String, opts: rquickjs::Value<'_>| {
            let json_opts = binding_arg(&opts, limits)?;
            let response = client
                .request(crate::host::HttpRequest {
                    module_id: &module_id,
                    grants: &grants,
                    url: &url,
                    method: &method,
                    opts: json_opts,
                    enforcement: crate::host::Enforcement::Policy,
                    deadline: Some(deadline),
                })
                .map_err(host_err)?;
            binding_return(&ctx, &response, limits)
        },
    )
    .map_err(map)?;
    http.set("request", request_fn).map_err(map)?;

    ctx_obj.set("http", http).map_err(map)?;
    Ok(())
}

/// `ctx.resources` — runtime-instance lifecycle for kinds the calling
/// module declared in its manifest's `resources[]` block.
///
///   - `ctx.resources.create(kind, instanceId, displayName?)` →
///     `{ canonicalId, moduleName, kind, instanceId, displayName }`
///   - `ctx.resources.delete(canonicalId)` → no return; owning module only
///   - `ctx.resources.get(canonicalId)` → the instance or null; owning module,
///     or one the streamer linked it to
///   - `ctx.resources.list(kind)` → array of the same instance objects; a
///     bare kind lists the calling module's own (`crate::resource_access`)
///   - `ctx.resources.compareAndSetSetting(canonicalId, key, expected, value)`
///     → `{ swapped, current }`; owning module only
///
/// `owning_module_name` is bound from `invocation.module_id` (the
/// manifest-local id baked into the function's canonical path) so JS
/// callers don't need to thread it explicitly.
fn build_resources_namespace<'js>(
    ctx: &Ctx<'js>,
    ctx_obj: &Object<'js>,
    invocation: &InvocationContext,
    limits: ConversionLimits,
) -> Result<(), Error> {
    let map = |e: rquickjs::Error| Error::RuntimeError(e.to_string());
    let resources = Object::new(ctx.clone()).map_err(map)?;

    let host = invocation.host.clone();
    let module_name = invocation.module_id.clone();
    let create_fn = JsFunction::new(
        ctx.clone(),
        move |ctx,
              kind: String,
              instance_id: String,
              display_name: Option<String>,
              settings: Opt<JsValue>| {
            let display = display_name.unwrap_or_default();
            let json_settings = settings
                .0
                .as_ref()
                .map(|v| binding_arg(v, limits))
                .transpose()?;
            match super::host_bindings::resources_create(
                &host,
                &module_name,
                &kind,
                &instance_id,
                &display,
                json_settings,
            ) {
                Ok(v) => binding_return(&ctx, &v, limits),
                Err(e) => Err(host_err(e)),
            }
        },
    )
    .map_err(map)?;
    resources.set("create", create_fn).map_err(map)?;

    let host = invocation.host.clone();
    let module_id = invocation.module_id.clone();
    let delete_fn = JsFunction::new(
        ctx.clone(),
        move |_ctx: Ctx<'_>, canonical_id: String| -> rquickjs::Result<()> {
            super::host_bindings::resources_delete(&host, &module_id, &canonical_id)
                .map_err(host_err)?;
            Ok(())
        },
    )
    .map_err(map)?;
    resources.set("delete", delete_fn).map_err(map)?;

    let host = invocation.host.clone();
    let module_id = invocation.module_id.clone();
    let link_settings = invocation.resource_link_settings.clone();
    let get_fn = JsFunction::new(ctx.clone(), move |ctx, canonical_id: String| {
        match super::host_bindings::resources_get(&host, &module_id, &link_settings, &canonical_id)
        {
            Ok(v) => binding_return(&ctx, &v, limits),
            Err(e) => Err(host_err(e)),
        }
    })
    .map_err(map)?;
    resources.set("get", get_fn).map_err(map)?;

    let host = invocation.host.clone();
    let module_id = invocation.module_id.clone();
    let link_settings = invocation.resource_link_settings.clone();
    let list_fn = JsFunction::new(ctx.clone(), move |ctx, kind: String| {
        match super::host_bindings::resources_list(&host, &module_id, &link_settings, &kind) {
            Ok(v) => binding_return(&ctx, &v, limits),
            Err(e) => Err(host_err(e)),
        }
    })
    .map_err(map)?;
    resources.set("list", list_fn).map_err(map)?;

    let host = invocation.host.clone();
    let module_id = invocation.module_id.clone();
    let permissions = invocation.permissions.clone();
    let link_settings = invocation.resource_link_settings.clone();
    let deadline = invocation.deadline;
    let simulated = invocation.is_simulated();
    let run_fn = JsFunction::new(
        ctx.clone(),
        move |ctx, canonical_id: String, verb: String, params: Opt<JsValue>| {
            let json_params = params
                .0
                .as_ref()
                .map(|v| binding_arg(v, limits))
                .transpose()?;
            match super::host_bindings::resources_run(
                &host,
                &crate::host::RunCaller {
                    module_id: &module_id,
                    permissions: &permissions,
                    resource_link_settings: &link_settings,
                    deadline,
                    simulated,
                },
                &canonical_id,
                &verb,
                json_params,
            ) {
                Ok(v) => binding_return(&ctx, &v, limits),
                Err(e) => Err(host_err(e)),
            }
        },
    )
    .map_err(map)?;
    resources.set("run", run_fn).map_err(map)?;

    // `ctx.resources.compareAndSetSetting(canonicalId, key, expected, value)`
    // -- write one setting of an instance this module owns, only while it
    // still holds `expected`; answers `{ swapped, current }`.
    let host = invocation.host.clone();
    let module_id = invocation.module_id.clone();
    let compare_and_set_setting_fn = JsFunction::new(
        ctx.clone(),
        move |ctx, canonical_id: String, key: String, expected: JsValue, value: JsValue| {
            // A function would otherwise read as an empty object and be
            // stored as one, a setting nobody meant to write.
            if value.is_function() {
                return Err(host_err(
                    "ctx.resources.compareAndSetSetting: value must be JSON, not a function",
                ));
            }
            let json_expected = binding_arg(&expected, limits)?;
            let json_val = binding_arg(&value, limits)?;
            let outcome = super::host_bindings::resources_compare_and_set_setting(
                &host,
                &module_id,
                &canonical_id,
                &key,
                &json_expected,
                &json_val,
            )
            .map_err(host_err)?;
            binding_return(&ctx, &outcome, limits)
        },
    )
    .map_err(map)?;
    resources
        .set("compareAndSetSetting", compare_and_set_setting_fn)
        .map_err(map)?;

    ctx_obj.set("resources", resources).map_err(map)?;
    Ok(())
}

/// `ctx.schedule` -- one-shot invocations of a function the module declared
/// under `deadlines`.
///
///   - `ctx.schedule.at(deadlineId, key, whenMs, params?)` -> no return; upsert
///   - `ctx.schedule.cancel(deadlineId, key)` -> no return; no-op when absent
///
/// Both throw on a refused request; see `host_bindings::schedule_at`.
fn build_schedule_namespace<'js>(
    ctx: &Ctx<'js>,
    ctx_obj: &Object<'js>,
    invocation: &InvocationContext,
    limits: ConversionLimits,
) -> Result<(), Error> {
    let map = |e: rquickjs::Error| Error::RuntimeError(e.to_string());
    let schedule = Object::new(ctx.clone()).map_err(map)?;

    let host = invocation.host.clone();
    let module_id = invocation.module_id.clone();
    let at_fn = JsFunction::new(
        ctx.clone(),
        move |_ctx: Ctx<'_>,
              deadline_id: String,
              key: String,
              when_ms: f64,
              params: Opt<JsValue<'_>>|
              -> rquickjs::Result<()> {
            let json_params = params
                .0
                .as_ref()
                .map(|v| binding_arg(v, limits))
                .transpose()?;
            super::host_bindings::schedule_at(
                &host,
                &module_id,
                &deadline_id,
                &key,
                when_ms,
                json_params,
            )
            .map_err(host_err)
        },
    )
    .map_err(map)?;
    schedule.set("at", at_fn).map_err(map)?;

    let host = invocation.host.clone();
    let module_id = invocation.module_id.clone();
    let cancel_fn = JsFunction::new(
        ctx.clone(),
        move |_ctx: Ctx<'_>, deadline_id: String, key: String| -> rquickjs::Result<()> {
            super::host_bindings::schedule_cancel(&host, &module_id, &deadline_id, &key)
                .map_err(host_err)
        },
    )
    .map_err(map)?;
    schedule.set("cancel", cancel_fn).map_err(map)?;

    ctx_obj.set("schedule", schedule).map_err(map)?;
    Ok(())
}

/// `ctx.stream.isLive()` -> boolean; throws when the answer is not known.
fn build_stream_namespace<'js>(
    ctx: &Ctx<'js>,
    ctx_obj: &Object<'js>,
    invocation: &InvocationContext,
) -> Result<(), Error> {
    let map = |e: rquickjs::Error| Error::RuntimeError(e.to_string());
    let stream = Object::new(ctx.clone()).map_err(map)?;
    let host = invocation.host.clone();
    let is_live_fn = JsFunction::new(ctx.clone(), move || -> rquickjs::Result<bool> {
        host.stream.is_live().map_err(host_err)
    })
    .map_err(map)?;
    stream.set("isLive", is_live_fn).map_err(map)?;
    ctx_obj.set("stream", stream).map_err(map)?;
    Ok(())
}

fn build_module_namespace<'js>(
    ctx: &Ctx<'js>,
    ctx_obj: &Object<'js>,
    invocation: &InvocationContext,
    limits: ConversionLimits,
) -> Result<(), Error> {
    let map = |e: rquickjs::Error| Error::RuntimeError(e.to_string());
    let module = Object::new(ctx.clone()).map_err(map)?;

    let id_str = rquickjs::String::from_str(ctx.clone(), &invocation.module_id).map_err(map)?;
    module.set("id", id_str).map_err(map)?;

    let name_str = rquickjs::String::from_str(ctx.clone(), &invocation.module_name).map_err(map)?;
    module.set("name", name_str).map_err(map)?;

    let version_str =
        rquickjs::String::from_str(ctx.clone(), &invocation.module_version).map_err(map)?;
    module.set("version", version_str).map_err(map)?;

    // `ctx.module.settings` is fetched lazily, on first property access,
    // rather than unconditionally before the function body runs — most
    // invocations never read it, and the fetch is a synchronous host round
    // trip (a Twirp call to db-proxy). The result is cached in `settings_cache`
    // after the first access so repeated reads within this invocation
    // (`ctx.module.settings.a`, then `.b`) only pay for one fetch.
    let host = invocation.host.clone();
    let module_id_for_settings = invocation.module_id.clone();
    let settings_cache: Rc<RefCell<Option<HashMap<String, Value>>>> = Rc::new(RefCell::new(None));
    module
        .prop(
            "settings",
            Accessor::from(move |ctx| {
                let mut cache = settings_cache.borrow_mut();
                if cache.is_none() {
                    *cache = Some(super::host_bindings::module_settings_snapshot(
                        &host,
                        &module_id_for_settings,
                    ));
                }
                let settings_map = cache.as_ref().expect("populated above");
                let settings_obj =
                    Object::new(Ctx::clone(&ctx)).map_err(|e| host_err(e.to_string()))?;
                for (k, v) in settings_map {
                    let js_val = binding_return(&ctx, v, limits)?;
                    settings_obj
                        .set(k.as_str(), js_val)
                        .map_err(|e| host_err(e.to_string()))?;
                }
                Ok::<_, rquickjs::Error>(settings_obj)
            })
            .enumerable(),
        )
        .map_err(map)?;

    // `ctx.module.setSetting(key, value)` — write-through to the module's own
    // settings store. Unlike `ctx.module.settings` (a snapshot taken once per
    // invocation), this takes effect immediately; a value set mid-invocation
    // is not reflected back into the already-built `settings` object. Does
    // not require `key` to be manifest-declared.
    let host_for_set = invocation.host.clone();
    let module_id_for_set = invocation.module_id.clone();
    let protected_settings = invocation.protected_settings.clone();
    let link_settings = invocation.resource_link_settings.clone();
    let set_setting_fn = JsFunction::new(
        ctx.clone(),
        move |_ctx: Ctx<'_>, key: String, value: String| -> rquickjs::Result<()> {
            super::host_bindings::set_module_setting(
                &host_for_set,
                &module_id_for_set,
                &protected_settings,
                &link_settings,
                &key,
                &value,
            )
            .map_err(host_err)?;
            Ok(())
        },
    )
    .map_err(map)?;
    module.set("setSetting", set_setting_fn).map_err(map)?;

    // `ctx.module.compareAndSetSetting(key, expected, value)` — write only
    // while the setting still holds `expected`; answers `{ swapped, current }`.
    let host_for_cas = invocation.host.clone();
    let module_id_for_cas = invocation.module_id.clone();
    let protected_settings_for_cas = invocation.protected_settings.clone();
    let link_settings_for_cas = invocation.resource_link_settings.clone();
    let compare_and_set_setting_fn = JsFunction::new(
        ctx.clone(),
        move |ctx, key: String, expected: JsValue, value: JsValue| {
            let json_expected = binding_arg(&expected, limits)?;
            let json_val = binding_arg(&value, limits)?;
            let outcome = super::host_bindings::compare_and_set_module_setting(
                &host_for_cas,
                &module_id_for_cas,
                &protected_settings_for_cas,
                &link_settings_for_cas,
                &key,
                &json_expected,
                &json_val,
            )
            .map_err(host_err)?;
            binding_return(&ctx, &outcome, limits)
        },
    )
    .map_err(map)?;
    module
        .set("compareAndSetSetting", compare_and_set_setting_fn)
        .map_err(map)?;

    ctx_obj.set("module", module).map_err(map)?;
    Ok(())
}

/// Stringifies a value for the `ctx.log.*` functions: strings are logged
/// verbatim, everything else is JSON-encoded — the encoding rule lives in
/// `host_bindings::format_log_value`, shared with the Lua adapter; only
/// the JS-native string fast path stays here.
fn format_log_value(value: &JsValue<'_>, limits: ConversionLimits) -> String {
    if value.is_string() {
        return value
            .clone()
            .into_string()
            .and_then(|s| s.to_string().ok())
            .unwrap_or_else(|| "<unprintable string>".to_string());
    }
    match js_to_json(value, &mut Budget::new(limits)) {
        Ok(json) => super::host_bindings::format_log_value(&json),
        Err(err) => format!("<unloggable value: {:?}: {err}>", value.type_of()),
    }
}

/// `ctx.log` — forwards a module's log calls to the host's `log` crate,
/// prefixed with the calling module's id so multi-module log output stays
/// attributable. There is no `console` global in this sandbox (QuickJS
/// doesn't provide one, and none is bound here) — `ctx.log.*` is the only
/// way for a module function to emit a log line.
fn build_log_namespace<'js>(
    ctx: &Ctx<'js>,
    ctx_obj: &Object<'js>,
    invocation: &InvocationContext,
    limits: ConversionLimits,
) -> Result<(), Error> {
    let map = |e: rquickjs::Error| Error::RuntimeError(e.to_string());
    let log = Object::new(ctx.clone()).map_err(map)?;

    let module_id = invocation.module_id.clone();
    let info_fn = JsFunction::new(
        ctx.clone(),
        move |_ctx: Ctx<'_>, value: JsValue<'_>| -> rquickjs::Result<()> {
            tracing::info!(
                "[module:{}] {}",
                module_id,
                format_log_value(&value, limits)
            );
            Ok(())
        },
    )
    .map_err(map)?;
    log.set("info", info_fn).map_err(map)?;

    let module_id = invocation.module_id.clone();
    let warn_fn = JsFunction::new(
        ctx.clone(),
        move |_ctx: Ctx<'_>, value: JsValue<'_>| -> rquickjs::Result<()> {
            tracing::warn!(
                "[module:{}] {}",
                module_id,
                format_log_value(&value, limits)
            );
            Ok(())
        },
    )
    .map_err(map)?;
    log.set("warn", warn_fn).map_err(map)?;

    let module_id = invocation.module_id.clone();
    let error_fn = JsFunction::new(
        ctx.clone(),
        move |_ctx: Ctx<'_>, value: JsValue<'_>| -> rquickjs::Result<()> {
            tracing::error!(
                "[module:{}] {}",
                module_id,
                format_log_value(&value, limits)
            );
            Ok(())
        },
    )
    .map_err(map)?;
    log.set("error", error_fn).map_err(map)?;

    ctx_obj.set("log", log).map_err(map)?;
    Ok(())
}

/// `ctx.response`, `ctx.success` and `ctx.failure` — the standard shape a
/// module function returns to report an outcome and a message, which becomes
/// the calling step's output. Pure data constructors (no host state, unlike
/// the other `build_*` functions): each only builds and returns `{ proto:
/// "woofx3.response", v: 1, success, message, ...fields }`; the sandboxed
/// function still has to actually `return` the result for it to reach the
/// step. `ctx.success`/`ctx.failure` accept extra fields, validated by
/// `build_outcome_value`. Tagged with `proto`/`v` (mirroring the
/// `woofx3.widget`/`woofx3.overlay-events` envelope convention) so a caller
/// can reliably distinguish "this is a deliberate response" from any other
/// object a function might return for its own purposes.
fn build_response_fn<'js>(
    ctx: &Ctx<'js>,
    ctx_obj: &Object<'js>,
    limits: ConversionLimits,
) -> Result<(), Error> {
    let map = |e: rquickjs::Error| Error::RuntimeError(e.to_string());
    let response_fn = JsFunction::new(ctx.clone(), move |ctx, success: bool, message: String| {
        let value = super::host_bindings::build_response_value(success, message);
        binding_return(&ctx, &value, limits)
    })
    .map_err(map)?;
    ctx_obj.set("response", response_fn).map_err(map)?;

    // success/failure share one constructor: `fields` is converted to JSON
    // and validated host-side, so the sandbox cannot bypass the reserved names.
    for (name, success) in [("success", true), ("failure", false)] {
        let outcome_fn = JsFunction::new(
            ctx.clone(),
            move |ctx, message: String, fields: Opt<JsValue<'_>>| {
                let fields = fields.0.map(|v| binding_arg(&v, limits)).transpose()?;
                let value = super::host_bindings::build_outcome_value(success, message, fields)
                    .map_err(host_err)?;
                binding_return(&ctx, &value, limits)
            },
        )
        .map_err(map)?;
        ctx_obj.set(name, outcome_fn).map_err(map)?;
    }
    Ok(())
}

/// `ctx.result(value, events)` — a function's result together with events
/// it asks the engine to publish. A pure data constructor like
/// `ctx.response`: the engine checks and publishes the events once the
/// function returns the envelope (see `function_result.rs`).
fn build_result_fn<'js>(
    ctx: &Ctx<'js>,
    ctx_obj: &Object<'js>,
    limits: ConversionLimits,
) -> Result<(), Error> {
    let map = |e: rquickjs::Error| Error::RuntimeError(e.to_string());
    let result_fn = JsFunction::new(
        ctx.clone(),
        move |ctx, value: Opt<JsValue<'_>>, events: Opt<JsValue<'_>>| {
            let to_json = |arg: Opt<JsValue<'_>>| match arg.0 {
                Some(v) => binding_arg(&v, limits),
                None => Ok(Value::Null),
            };
            let envelope =
                crate::function_result::build_result_value(to_json(value)?, to_json(events)?);
            binding_return(&ctx, &envelope, limits)
        },
    )
    .map_err(map)?;
    ctx_obj.set("result", result_fn).map_err(map)?;
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::host::{InvocationContext, noop::noop_host_context};
    use crate::runtime::RuntimeAdapter;
    use std::sync::atomic::AtomicUsize;

    /// The engine's environment holds its own credentials, and module code is
    /// end-user code: nothing in `ctx` may read it.
    #[test]
    fn quickjs_ctx_has_no_env_namespace() {
        let invocation = InvocationContext {
            event: serde_json::Value::Null,
            user: serde_json::Value::Null,
            host: noop_host_context(),
            module_id: "mymod".to_string(),
            module_name: "My Module".to_string(),
            module_version: "1.0.0".to_string(),
            permissions: Default::default(),
            protected_settings: Default::default(),
            local_endpoints: Default::default(),
            resource_link_settings: Default::default(),
            deadline: std::time::Instant::now() + crate::host::MAX_INVOCATION_TIMEOUT,
        };
        let adapter = QuickJSAdapter::new(SandboxLimits::default()).unwrap();
        let code = r#"
            function run(ctx) {
                return { env: typeof ctx.env };
            }
        "#;
        let result = adapter.execute(code, "run", &invocation).unwrap();
        assert_eq!(result, serde_json::json!({ "env": "undefined" }));
    }

    #[test]
    fn quickjs_ctx_schedule_reaches_the_scheduler_and_throws_a_refusal() {
        let schedule = std::sync::Arc::new(crate::host::recording::RecordingSchedule::default());
        let mut host = noop_host_context();
        host.schedule = schedule.clone();
        let invocation = InvocationContext {
            event: serde_json::Value::Null,
            user: serde_json::Value::Null,
            host,
            module_id: "mymod".to_string(),
            module_name: "My Module".to_string(),
            module_version: "1.0.0".to_string(),
            permissions: Default::default(),
            protected_settings: Default::default(),
            local_endpoints: Default::default(),
            resource_link_settings: Default::default(),
            deadline: std::time::Instant::now() + crate::host::MAX_INVOCATION_TIMEOUT,
        };
        let adapter = QuickJSAdapter::new(SandboxLimits::default()).unwrap();
        let code = r#"
            function run(ctx) {
                ctx.schedule.at("timer_end", "t1", 2000, { target: "t1" });
                ctx.schedule.cancel("timer_end", "t2");
                return { ok: true };
            }
        "#;
        adapter.execute(code, "run", &invocation).unwrap();
        assert_eq!(
            *schedule.calls.lock().unwrap(),
            vec!["at mymod/timer_end/t1@2000", "cancel mymod/timer_end/t2"]
        );
        assert_eq!(
            schedule.params.lock().unwrap()[0],
            serde_json::json!({ "target": "t1" })
        );

        *schedule.refusal.lock().unwrap() = Some("deadline not declared".to_string());
        let err = adapter
            .execute(
                r#"function run(ctx) { ctx.schedule.at("nope", "t1", 0); return {}; }"#,
                "run",
                &invocation,
            )
            .unwrap_err()
            .to_string();
        assert!(err.contains("deadline not declared"), "{err}");
    }

    #[test]
    fn a_thrown_error_reports_its_message() {
        let adapter = QuickJSAdapter::new(SandboxLimits::default()).unwrap();
        let invocation = InvocationContext {
            event: serde_json::Value::Null,
            user: serde_json::Value::Null,
            host: noop_host_context(),
            module_id: "mymod".to_string(),
            module_name: "My Module".to_string(),
            module_version: "1.0.0".to_string(),
            permissions: Default::default(),
            protected_settings: Default::default(),
            local_endpoints: Default::default(),
            resource_link_settings: Default::default(),
            deadline: std::time::Instant::now() + crate::host::MAX_INVOCATION_TIMEOUT,
        };
        for (code, expected) in [
            (
                "function run() { throw new Error('counter: no counter chosen'); }",
                "counter: no counter chosen",
            ),
            (
                "function run() { throw 'a plain string'; }",
                "a plain string",
            ),
        ] {
            let err = adapter
                .execute(code, "run", &invocation)
                .unwrap_err()
                .to_string();
            assert!(err.contains(expected), "{err}");
        }
    }

    #[test]
    fn quickjs_ctx_module_exposed() {
        let adapter = QuickJSAdapter::new(SandboxLimits::default()).unwrap();
        let invocation = InvocationContext {
            event: serde_json::Value::Null,
            user: serde_json::Value::Null,
            host: noop_host_context(),
            module_id: "mymod".to_string(),
            module_name: "My Module".to_string(),
            module_version: "2.0.0".to_string(),
            permissions: Default::default(),
            protected_settings: Default::default(),
            local_endpoints: Default::default(),
            resource_link_settings: Default::default(),
            deadline: std::time::Instant::now() + crate::host::MAX_INVOCATION_TIMEOUT,
        };
        let code = "function run(ctx) { return { id: ctx.module.id, name: ctx.module.name, version: ctx.module.version }; }";
        let result = adapter.execute(code, "run", &invocation).unwrap();
        assert_eq!(result["id"], "mymod");
        assert_eq!(result["name"], "My Module");
        assert_eq!(result["version"], "2.0.0");
    }

    #[test]
    fn quickjs_ctx_log_accepts_strings_and_objects() {
        let adapter = QuickJSAdapter::new(SandboxLimits::default()).unwrap();
        let invocation = InvocationContext {
            event: serde_json::Value::Null,
            user: serde_json::Value::Null,
            host: noop_host_context(),
            module_id: "mymod".to_string(),
            module_name: "My Module".to_string(),
            module_version: "2.0.0".to_string(),
            permissions: Default::default(),
            protected_settings: Default::default(),
            local_endpoints: Default::default(),
            resource_link_settings: Default::default(),
            deadline: std::time::Instant::now() + crate::host::MAX_INVOCATION_TIMEOUT,
        };
        // Exercises all three levels and both a string and an object
        // argument; the assertion is just that none of these throw and the
        // function still returns normally — actual log output isn't
        // captured here, that's the `log` crate's job.
        let code = "function run(ctx) { \
            ctx.log.info('testing'); \
            ctx.log.warn({ code: 42 }); \
            ctx.log.error('oops'); \
            return { ok: true }; \
        }";
        let result = adapter.execute(code, "run", &invocation).unwrap();
        assert_eq!(result["ok"], true);
    }

    #[test]
    fn quickjs_ctx_log_ignores_arguments_past_the_first() {
        // ctx.log.* binds a single-parameter Rust closure; rquickjs
        // silently drops any JS-side arguments beyond what the closure
        // declares rather than erroring. Guards the documented "one value
        // per call" contract — if rquickjs's calling convention ever
        // changes to error instead, this is the test that should catch it.
        let adapter = QuickJSAdapter::new(SandboxLimits::default()).unwrap();
        let invocation = InvocationContext {
            event: serde_json::Value::Null,
            user: serde_json::Value::Null,
            host: noop_host_context(),
            module_id: "mymod".to_string(),
            module_name: "My Module".to_string(),
            module_version: "2.0.0".to_string(),
            permissions: Default::default(),
            protected_settings: Default::default(),
            local_endpoints: Default::default(),
            resource_link_settings: Default::default(),
            deadline: std::time::Instant::now() + crate::host::MAX_INVOCATION_TIMEOUT,
        };
        let code = "function run(ctx) { ctx.log.info('data', { foo: 1 }); return { ok: true }; }";
        let result = adapter.execute(code, "run", &invocation).unwrap();
        assert_eq!(result["ok"], true);
    }

    #[test]
    fn quickjs_ctx_response_builds_the_standard_shape() {
        let adapter = QuickJSAdapter::new(SandboxLimits::default()).unwrap();
        let invocation = InvocationContext {
            event: serde_json::Value::Null,
            user: serde_json::Value::Null,
            host: noop_host_context(),
            module_id: "mymod".to_string(),
            module_name: "My Module".to_string(),
            module_version: "2.0.0".to_string(),
            permissions: Default::default(),
            protected_settings: Default::default(),
            local_endpoints: Default::default(),
            resource_link_settings: Default::default(),
            deadline: std::time::Instant::now() + crate::host::MAX_INVOCATION_TIMEOUT,
        };
        let code = "function run(ctx) { return ctx.response(false, 'nope'); }";
        let result = adapter.execute(code, "run", &invocation).unwrap();
        assert_eq!(result["proto"], "woofx3.response");
        assert_eq!(result["v"], 1);
        assert_eq!(result["success"], false);
        assert_eq!(result["message"], "nope");
    }

    fn outcome_test_invocation() -> InvocationContext {
        InvocationContext {
            event: serde_json::Value::Null,
            user: serde_json::Value::Null,
            host: noop_host_context(),
            module_id: "mymod".to_string(),
            module_name: "My Module".to_string(),
            module_version: "2.0.0".to_string(),
            permissions: Default::default(),
            protected_settings: Default::default(),
            local_endpoints: Default::default(),
            resource_link_settings: Default::default(),
            deadline: std::time::Instant::now() + crate::host::MAX_INVOCATION_TIMEOUT,
        }
    }

    #[test]
    fn quickjs_ctx_success_and_failure_build_the_response_with_fields() {
        let adapter = QuickJSAdapter::new(SandboxLimits::default()).unwrap();
        let invocation = InvocationContext {
            event: serde_json::Value::Null,
            user: serde_json::Value::Null,
            host: noop_host_context(),
            module_id: "mymod".to_string(),
            module_name: "My Module".to_string(),
            module_version: "2.0.0".to_string(),
            permissions: Default::default(),
            protected_settings: Default::default(),
            local_endpoints: Default::default(),
            resource_link_settings: Default::default(),
            deadline: std::time::Instant::now() + crate::host::MAX_INVOCATION_TIMEOUT,
        };
        // (call, success, message, extra field name, extra field value)
        let cases = [
            ("ctx.success('ok')", true, "ok", "", serde_json::Value::Null),
            (
                "ctx.success('ok', {})",
                true,
                "ok",
                "",
                serde_json::Value::Null,
            ),
            (
                "ctx.failure('bad', { code: 7 })",
                false,
                "bad",
                "code",
                serde_json::json!(7),
            ),
            (
                "ctx.success('hi', { who: 'ann' })",
                true,
                "hi",
                "who",
                serde_json::json!("ann"),
            ),
        ];
        for (call, success, message, extra, extra_value) in cases {
            let code = format!("function run(ctx) {{ return {call}; }}");
            let result = adapter.execute(&code, "run", &invocation).unwrap();
            assert_eq!(result["proto"], "woofx3.response", "{call}");
            assert_eq!(result["v"], 1, "{call}");
            assert_eq!(result["success"], success, "{call}");
            assert_eq!(result["message"], message, "{call}");
            if !extra.is_empty() {
                assert_eq!(result[extra], extra_value, "{call}");
            }
        }
    }

    #[test]
    fn quickjs_ctx_success_and_failure_refuse_bad_fields() {
        let adapter = QuickJSAdapter::new(SandboxLimits::default()).unwrap();
        let invocation = outcome_test_invocation();
        // (fields argument source, expected error substring)
        let cases = [
            ("{ proto: 1 }", "reserved name 'proto'"),
            ("{ v: 1 }", "reserved name 'v'"),
            ("{ success: 1 }", "reserved name 'success'"),
            ("{ message: 1 }", "reserved name 'message'"),
            ("5", "fields must be an object"),
            ("'text'", "fields must be an object"),
            ("[1, 2]", "fields must be an object"),
        ];
        for (fields, want) in cases {
            for func in ["success", "failure"] {
                let code = format!("function run(ctx) {{ return ctx.{func}('x', {fields}); }}");
                let err = adapter.execute(&code, "run", &invocation).unwrap_err();
                assert!(err.to_string().contains(want), "{func} {fields}: {err}");
            }
        }
    }

    struct CountingSettingsClient {
        calls: Arc<AtomicUsize>,
        data: std::collections::HashMap<String, serde_json::Value>,
    }

    impl crate::host::SettingsClient for CountingSettingsClient {
        fn list_by_module(
            &self,
            _module_id: &str,
        ) -> Result<std::collections::HashMap<String, serde_json::Value>, String> {
            self.calls.fetch_add(1, Ordering::SeqCst);
            Ok(self.data.clone())
        }
        fn set(&self, _module_id: &str, _key: &str, _value: &str) -> Result<(), String> {
            Ok(())
        }
    }

    #[test]
    fn quickjs_ctx_module_settings_not_fetched_when_unused() {
        let calls = Arc::new(AtomicUsize::new(0));
        let mut host = noop_host_context();
        host.settings = Arc::new(CountingSettingsClient {
            calls: calls.clone(),
            data: std::collections::HashMap::new(),
        });
        let adapter = QuickJSAdapter::new(SandboxLimits::default()).unwrap();
        let invocation = InvocationContext {
            event: serde_json::Value::Null,
            user: serde_json::Value::Null,
            host,
            module_id: "mymod".to_string(),
            module_name: "My Module".to_string(),
            module_version: "2.0.0".to_string(),
            permissions: Default::default(),
            protected_settings: Default::default(),
            local_endpoints: Default::default(),
            resource_link_settings: Default::default(),
            deadline: std::time::Instant::now() + crate::host::MAX_INVOCATION_TIMEOUT,
        };
        // Never touches ctx.module.settings.
        let code = "function run(ctx) { return { id: ctx.module.id }; }";
        adapter.execute(code, "run", &invocation).unwrap();
        assert_eq!(calls.load(Ordering::SeqCst), 0);
    }

    #[test]
    fn quickjs_ctx_module_settings_fetched_once_and_cached_per_invocation() {
        let calls = Arc::new(AtomicUsize::new(0));
        let mut data = std::collections::HashMap::new();
        data.insert("apiKey".to_string(), serde_json::json!("secret"));
        let mut host = noop_host_context();
        host.settings = Arc::new(CountingSettingsClient {
            calls: calls.clone(),
            data,
        });
        let adapter = QuickJSAdapter::new(SandboxLimits::default()).unwrap();
        let invocation = InvocationContext {
            event: serde_json::Value::Null,
            user: serde_json::Value::Null,
            host,
            module_id: "mymod".to_string(),
            module_name: "My Module".to_string(),
            module_version: "2.0.0".to_string(),
            permissions: Default::default(),
            protected_settings: Default::default(),
            local_endpoints: Default::default(),
            resource_link_settings: Default::default(),
            deadline: std::time::Instant::now() + crate::host::MAX_INVOCATION_TIMEOUT,
        };
        // Reads ctx.module.settings twice — should still be one host fetch.
        let code = "function run(ctx) { \
            const a = ctx.module.settings.apiKey; \
            const b = ctx.module.settings.apiKey; \
            return { a, b }; \
        }";
        let result = adapter.execute(code, "run", &invocation).unwrap();
        assert_eq!(result["a"], "secret");
        assert_eq!(result["b"], "secret");
        assert_eq!(calls.load(Ordering::SeqCst), 1);
    }

    /// One list setting, `items`, compared and set the way the real client
    /// does: by meaning, not bytes.
    struct ListSettings {
        items: std::sync::Mutex<serde_json::Value>,
    }

    impl crate::host::SettingsClient for ListSettings {
        fn list_by_module(
            &self,
            _module_id: &str,
        ) -> Result<std::collections::HashMap<String, serde_json::Value>, String> {
            let items = self.items.lock().unwrap().clone();
            Ok(std::collections::HashMap::from([(
                "items".to_string(),
                items,
            )]))
        }
        fn set(&self, _module_id: &str, _key: &str, _value: &str) -> Result<(), String> {
            Ok(())
        }
        fn compare_and_set(
            &self,
            _module_id: &str,
            key: &str,
            expected: &serde_json::Value,
            value: &serde_json::Value,
        ) -> Result<crate::host::CompareAndSetOutcome, String> {
            if key != "items" {
                return Ok(crate::host::CompareAndSetOutcome {
                    swapped: false,
                    current: None,
                });
            }
            let mut items = self.items.lock().unwrap();
            let swapped = crate::host::setting_values_equal(&items, expected);
            if swapped {
                *items = value.clone();
            }
            Ok(crate::host::CompareAndSetOutcome {
                swapped,
                current: Some(items.clone()),
            })
        }
    }

    fn list_settings_invocation(
        items: serde_json::Value,
        protected_settings: crate::protected_settings::ProtectedSettings,
    ) -> (InvocationContext, Arc<ListSettings>) {
        let protected_settings =
            crate::protected_settings::LiveProtectedSettings::new(protected_settings);
        let settings = Arc::new(ListSettings {
            items: std::sync::Mutex::new(items),
        });
        let mut host = noop_host_context();
        host.settings = settings.clone();
        let invocation = InvocationContext {
            event: serde_json::Value::Null,
            user: serde_json::Value::Null,
            host,
            module_id: "mymod".to_string(),
            module_name: "My Module".to_string(),
            module_version: "2.0.0".to_string(),
            permissions: Default::default(),
            protected_settings,
            local_endpoints: Default::default(),
            resource_link_settings: Default::default(),
            deadline: std::time::Instant::now() + crate::host::MAX_INVOCATION_TIMEOUT,
        };
        (invocation, settings)
    }

    #[test]
    fn quickjs_ctx_module_compare_and_set_setting_writes_from_what_was_read() {
        let (invocation, settings) = list_settings_invocation(
            serde_json::json!([{ "label": "first" }]),
            Default::default(),
        );
        let adapter = QuickJSAdapter::new(SandboxLimits::default()).unwrap();
        let code = "function run(ctx) { \
            const items = ctx.module.settings.items; \
            const next = items.concat([{ label: 'second' }]); \
            const won = ctx.module.compareAndSetSetting('items', items, next); \
            const lost = ctx.module.compareAndSetSetting('items', items, []); \
            return { won, lost }; \
        }";
        let result = adapter.execute(code, "run", &invocation).unwrap();
        assert_eq!(result["won"]["swapped"], true);
        assert_eq!(result["lost"]["swapped"], false);
        let both = serde_json::json!([{ "label": "first" }, { "label": "second" }]);
        assert_eq!(result["lost"]["current"], both);
        assert_eq!(*settings.items.lock().unwrap(), both);
    }

    #[test]
    fn quickjs_ctx_module_compare_and_set_setting_refuses_a_url_setting() {
        let (invocation, _) = list_settings_invocation(
            serde_json::json!([]),
            [(
                "items".to_string(),
                crate::protected_settings::ProtectedReason::Url,
            )]
            .into(),
        );
        let adapter = QuickJSAdapter::new(SandboxLimits::default()).unwrap();
        let code = "function run(ctx) { return ctx.module.compareAndSetSetting('items', [], []); }";
        let err = adapter.execute(code, "run", &invocation).unwrap_err();
        assert!(err.to_string().contains("url setting"), "{err}");
    }

    fn instance_settings_invocation(
        module_id: &str,
        settings: serde_json::Value,
    ) -> (
        InvocationContext,
        Arc<crate::host::recording::InstanceSettings>,
    ) {
        let instance = Arc::new(crate::host::recording::InstanceSettings::new(
            "mymod:list:main",
            settings,
        ));
        let mut host = noop_host_context();
        host.resources = instance.clone();
        let invocation = InvocationContext {
            event: serde_json::Value::Null,
            user: serde_json::Value::Null,
            host,
            module_id: module_id.to_string(),
            module_name: "My Module".to_string(),
            module_version: "1.0.0".to_string(),
            permissions: Default::default(),
            protected_settings: Default::default(),
            local_endpoints: Default::default(),
            resource_link_settings: Default::default(),
            deadline: std::time::Instant::now() + crate::host::MAX_INVOCATION_TIMEOUT,
        };
        (invocation, instance)
    }

    // An instance the streamer never saved `items` on has no `items` key; the
    // function reads undefined, and handing that back must match.
    #[test]
    fn quickjs_ctx_resources_compare_and_set_setting_writes_from_what_was_read() {
        let (invocation, instance) =
            instance_settings_invocation("mymod", serde_json::json!({ "limit": 5 }));
        let adapter = QuickJSAdapter::new(SandboxLimits::default()).unwrap();
        let code = "function run(ctx) { \
            const id = 'mymod:list:main'; \
            const items = ctx.resources.get(id).settings.items; \
            const next = (items || []).concat([{ label: 'first' }]); \
            const won = ctx.resources.compareAndSetSetting(id, 'items', items, next); \
            const lost = ctx.resources.compareAndSetSetting(id, 'items', items, []); \
            return { won, lost }; \
        }";
        let result = adapter.execute(code, "run", &invocation).unwrap();
        let first = serde_json::json!([{ "label": "first" }]);
        assert_eq!(result["won"]["swapped"], true);
        assert_eq!(result["won"]["current"], first);
        assert_eq!(result["lost"]["swapped"], false);
        assert_eq!(result["lost"]["current"], first);
        let settings = instance.settings.lock().unwrap();
        assert_eq!(settings["items"], first);
        assert_eq!(settings["limit"], 5);
    }

    #[test]
    fn quickjs_ctx_resources_compare_and_set_setting_refuses_another_modules_instance() {
        let (invocation, instance) =
            instance_settings_invocation("intruder", serde_json::json!({}));
        let adapter = QuickJSAdapter::new(SandboxLimits::default()).unwrap();
        let code = "function run(ctx) { \
            return ctx.resources.compareAndSetSetting('mymod:list:main', 'items', undefined, []); \
        }";
        let err = adapter.execute(code, "run", &invocation).unwrap_err();
        assert!(
            err.to_string().contains("only the module that owns"),
            "{err}"
        );
        assert!(instance.writes.lock().unwrap().is_empty());
    }

    #[test]
    fn quickjs_ctx_resources_compare_and_set_setting_refuses_a_value_json_cannot_hold() {
        let (invocation, instance) = instance_settings_invocation("mymod", serde_json::json!({}));
        let adapter = QuickJSAdapter::new(SandboxLimits::default()).unwrap();
        let code = "function run(ctx) { \
            return ctx.resources.compareAndSetSetting('mymod:list:main', 'items', undefined, function () {}); \
        }";
        assert!(adapter.execute(code, "run", &invocation).is_err());
        assert!(instance.writes.lock().unwrap().is_empty());
    }
}
