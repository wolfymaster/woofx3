//! Hydrate the in-memory sandbox registry from db-proxy module rows and
//! function source bytes from the configured repository (file or S3).

use crate::db_proxy::{
    BackgroundTaskJson, ModuleRecord, fetch_module_by_name, list_background_tasks, list_modules,
};
use crate::engine_version::EngineVersion;
use crate::local_endpoint::LocalProtocol;
use crate::manifest_validate::{InstallProvenance, SYSTEM_MODULE_ID, declared_event_reservation};
use crate::module_manifest::{ManifestBackgroundTask, ManifestDeadline, ModuleManifest};
use async_trait::async_trait;
use lib_repository::Repository;
use lib_sandbox::models::function::Function;
use lib_sandbox::protected_settings::{
    LocalEndpointProtocol, ProtectedReason, ProtectedSettings, RegisteredLocalEndpoint,
};
use lib_sandbox::{ModuleMetadata, ModuleRegistry, ModuleState, RegisteredModule};
use std::collections::{HashMap, HashSet};
use tracing::{error, info, warn};
use woofx3_eventrules::may_publish_as_module;

/// Everything a module declares for the scheduler: cron background tasks
/// and the deadlines its functions may schedule.
#[derive(Debug, Clone, Default)]
pub struct ModuleSchedule {
    pub background_tasks: Vec<ManifestBackgroundTask>,
    pub deadlines: Vec<ManifestDeadline>,
}

impl ModuleSchedule {
    pub fn is_empty(&self) -> bool {
        self.background_tasks.is_empty() && self.deadlines.is_empty()
    }
}

/// Host-owned schedule registration. Implemented by the barkloader app's
/// `ModuleScheduler` so `lib_module` does not depend on Actix or the
/// scheduler loop itself.
///
/// `register` replaces whatever the module had: every pending entry is
/// dropped, including deadlines its functions scheduled. A module that needs
/// them back re-arms them from a `runOnLoad` task.
pub trait ScheduleRegistrar: Send + Sync {
    fn register(&self, module_key: &str, schedule: &ModuleSchedule);
    fn unregister(&self, module_key: &str);
}

impl<T: ScheduleRegistrar + ?Sized> ScheduleRegistrar for std::sync::Arc<T> {
    fn register(&self, module_key: &str, schedule: &ModuleSchedule) {
        (**self).register(module_key, schedule);
    }

    fn unregister(&self, module_key: &str) {
        (**self).unregister(module_key);
    }
}

pub async fn hydrate_registry_from_db<R: Repository, S: ScheduleRegistrar>(
    registry: &ModuleRegistry,
    db_proxy_url: &str,
    repository: &R,
    scheduler: &S,
    engine: &EngineVersion,
) -> Result<(), String> {
    let modules = list_modules(db_proxy_url, Some("active"))
        .await
        .map_err(|e| e.to_string())?;

    if modules.is_empty() {
        info!("No active modules in db; sandbox registry is empty");
        return Ok(());
    }

    // Fetch all registered background tasks once and group by stable module id.
    // Tasks are keyed on module_id (first segment of created_by_ref) so they
    // match the registry_key used below.
    let all_tasks = match list_background_tasks(db_proxy_url).await {
        Ok(tasks) => tasks,
        Err(e) => {
            warn!(
                "Failed to fetch background tasks from db; no tasks will be scheduled: {}",
                e
            );
            Vec::new()
        }
    };
    let mut tasks_by_module: HashMap<String, Vec<BackgroundTaskJson>> = HashMap::new();
    for task in all_tasks {
        tasks_by_module
            .entry(task.module_id.clone())
            .or_default()
            .push(task);
    }

    let mut loaded = 0usize;
    for module in modules {
        let registry_key = registry_key_for_module(&module);
        if registry_key.is_empty() {
            warn!(
                "Skipping module row {}: empty module_id and cannot derive registry key",
                module.name
            );
            continue;
        }
        match build_registered_module(&module, repository, engine).await {
            // Declared functions that all failed to load is a broken install;
            // declaring none at all is a legitimate module (actions, triggers
            // and widgets need no sandbox code). `module.functions` is what the
            // manifest declared, so the two cases are distinguishable here -
            // `registered.functions` alone cannot tell them apart.
            Ok(registered)
                if functions_failed_to_load(module.functions.len(), registered.functions.len()) =>
            {
                warn!(
                    "Module {} (id={}) declared {} function(s) but none could be loaded from the repository; skipping registry entry",
                    module.name,
                    registry_key,
                    module.functions.len()
                );
            }
            Ok(registered) => {
                let function_count = registered.functions.len();
                let state = module.state.clone();
                if let Err(err) = registry.register_module(registry_key.clone(), registered) {
                    error!("Failed to register module {}: {}", registry_key, err);
                } else {
                    loaded += 1;
                    info!(
                        "Loaded module {} display_name={} ({} function(s), state={})",
                        registry_key, module.name, function_count, state
                    );
                    let tasks = tasks_by_module
                        .get(&registry_key)
                        .map(Vec::as_slice)
                        .unwrap_or_default();
                    let schedule = module_schedule(&module, tasks);
                    if !schedule.is_empty() {
                        scheduler.register(&registry_key, &schedule);
                    }
                }
            }
            Err(err) => {
                error!(
                    "Failed to build sandbox module {} (display_name={}): {}",
                    registry_key, module.name, err
                );
            }
        }
    }

    info!(
        "Boot complete: {} active module(s) registered in sandbox",
        loaded
    );
    Ok(())
}

/// Reloads one module into the sandbox registry. An install finishes through
/// this rather than the registry itself, so the finishing sequence
/// (`ModuleService::finish_install`) runs against a fake in tests.
// async-trait marks each method it rewrites `#[must_use]`, and its boxed
// future already is; clippy 1.99 flags that pairing in the generated code.
#[allow(clippy::double_must_use)]
#[async_trait]
pub trait RegistryRefresher: Send + Sync {
    async fn refresh_module(&self, module_name: &str) -> Result<(), String>;
}

/// The live sandbox registry, refreshed with `refresh_module_in_registry`.
pub struct SandboxRegistryRefresher<'a, R, S> {
    pub registry: &'a ModuleRegistry,
    pub db_proxy_url: &'a str,
    pub repository: &'a R,
    pub scheduler: &'a S,
    pub engine: &'a EngineVersion,
}

#[async_trait]
impl<R, S> RegistryRefresher for SandboxRegistryRefresher<'_, R, S>
where
    R: Repository + Sync,
    S: ScheduleRegistrar,
{
    async fn refresh_module(&self, module_name: &str) -> Result<(), String> {
        refresh_module_in_registry(
            self.registry,
            self.db_proxy_url,
            module_name,
            self.repository,
            self.scheduler,
            self.engine,
        )
        .await
    }
}

/// Reload one module into the registry after install, register, or rollback.
pub async fn refresh_module_in_registry<R: Repository, S: ScheduleRegistrar>(
    registry: &ModuleRegistry,
    db_proxy_url: &str,
    module_name: &str,
    repository: &R,
    scheduler: &S,
    engine: &EngineVersion,
) -> Result<(), String> {
    let module = fetch_module_by_name(db_proxy_url, module_name)
        .await
        .map_err(|e| e.to_string())?
        .ok_or_else(|| format!("module '{}' not found in db", module_name))?;

    let registry_key = registry_key_for_module(&module);
    if registry_key.is_empty() {
        return Err(format!(
            "module '{}' has no module_id in db (reinstall to populate)",
            module_name
        ));
    }

    let registered = build_registered_module(&module, repository, engine).await?;
    // A declarations-only module registers with an empty function map. Only a
    // module that declared functions and loaded none of them is an error -
    // invoking an absent function id already fails cleanly as "not found".
    if functions_failed_to_load(module.functions.len(), registered.functions.len()) {
        return Err(format!(
            "module '{}' (id={}) declared {} function(s) but none could be loaded (check file_key rows and repository)",
            module_name,
            registry_key,
            module.functions.len()
        ));
    }

    let function_count = registered.functions.len();
    registry
        .register_module(registry_key.clone(), registered)
        .map_err(|e| e.to_string())?;

    // Fetch all background tasks and pick the ones for this module. The task
    // count is small enough that a full fetch is cheaper than a dedicated RPC.
    match list_background_tasks(db_proxy_url).await {
        Ok(all_tasks) => {
            let tasks: Vec<BackgroundTaskJson> = all_tasks
                .into_iter()
                .filter(|t| t.module_id == registry_key)
                .collect();
            scheduler.register(&registry_key, &module_schedule(&module, &tasks));
        }
        Err(e) => {
            warn!(
                "Failed to fetch background tasks for module {}; no tasks scheduled: {}",
                registry_key, e
            );
        }
    }

    info!(
        "Refreshed in-memory sandbox registry for id={} ({} function(s))",
        registry_key, function_count
    );
    Ok(())
}

/// Whether a module's function set means the install is broken.
///
/// A module that declares no sandboxed functions is a first-class module, not
/// a degraded one: actions, triggers and widgets need no sandbox code, and the
/// bundled system modules are entirely declarations. It registers with an
/// empty function map, and invoking a function id on it fails as "not found"
/// like any other unknown id.
///
/// What is broken is declaring functions and loading none of them - a missing
/// `file_key` row or an empty repository. `RegisteredModule::functions` alone
/// cannot tell the two apart, which is why both counts are passed in.
fn functions_failed_to_load(declared: usize, loaded: usize) -> bool {
    declared > 0 && loaded == 0
}

/// Manifest-local module id used as the in-memory registry key (matches
/// canonical id prefix, e.g. twitch_platform).
fn registry_key_for_module(module: &ModuleRecord) -> String {
    if !module.module_id.is_empty() {
        return module.module_id.clone();
    }
    // Legacy rows before module_id column: first segment of module_key.
    module
        .module_key
        .split(':')
        .next()
        .filter(|s| !s.is_empty())
        .map(|s| s.to_string())
        .unwrap_or_default()
}

/// The scheduler's input for one module.
///
/// Background tasks come from their db rows, as they always have; `runOnLoad`
/// and `deadlines` are read from the stored manifest, which already carries
/// them, rather than widening the background task table for a flag and
/// adding a table for declarations only this process reads. A module with no
/// readable manifest schedules its cron tasks and nothing else.
fn module_schedule(module: &ModuleRecord, tasks: &[BackgroundTaskJson]) -> ModuleSchedule {
    let manifest = stored_manifest(module);
    let run_on_load: HashSet<&str> = manifest
        .iter()
        .flat_map(|m| m.background_tasks.iter())
        .filter(|task| task.run_on_load)
        .map(|task| task.id.as_str())
        .collect();
    let background_tasks = tasks
        .iter()
        .map(|task| ManifestBackgroundTask {
            id: task.manifest_id.clone(),
            function: task.function.clone(),
            schedule: task.schedule.clone(),
            description: task.description.clone(),
            run_on_load: run_on_load.contains(task.manifest_id.as_str()),
        })
        .collect();
    let deadlines = manifest
        .as_ref()
        .map(|m| m.deadlines.clone())
        .unwrap_or_default();
    ModuleSchedule {
        background_tasks,
        deadlines,
    }
}

/// The module's manifest as stored at install, or `None` when it is missing
/// or unreadable.
fn stored_manifest(module: &ModuleRecord) -> Option<ModuleManifest> {
    let raw = module
        .manifest_json
        .as_deref()
        .filter(|raw| !raw.is_empty())?;
    match serde_json::from_str::<ModuleManifest>(raw) {
        Ok(manifest) => Some(manifest),
        Err(err) => {
            warn!("Module {} has an unreadable manifest: {}", module.name, err);
            None
        }
    }
}

async fn build_registered_module<R: Repository>(
    module: &ModuleRecord,
    repository: &R,
    engine: &EngineVersion,
) -> Result<RegisteredModule, String> {
    let registry_key = registry_key_for_module(module);
    // An installed module can outlive the engine that accepted it (an engine
    // rollback), so the minimum is held at load as well as at install.
    if let Some(manifest) = stored_manifest(module) {
        engine
            .check(&manifest.id, manifest.min_engine_version.as_deref())
            .map_err(|e| e.to_string())?;
    }
    let mut functions = HashMap::new();

    for row in &module.functions {
        let function_id = function_manifest_id(row);
        if function_id.is_empty() {
            warn!(
                "Skipping function on module {}: no manifest_id (file_key={})",
                module.name, row.file_key
            );
            continue;
        }
        match load_sandbox_function(repository, &registry_key, row, &function_id).await {
            Ok(function) => {
                info!(
                    "Registered sandbox function module={} id={} entry_point={} file_key={}",
                    registry_key,
                    function_id,
                    function.resolved_entry_point(),
                    row.file_key
                );
                functions.insert(function_id, function);
            }
            Err(err) => {
                warn!(
                    "Skipping function {} on module {}: {}",
                    function_id, module.name, err
                );
            }
        }
    }

    let now = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap_or_default()
        .as_secs();

    Ok(RegisteredModule {
        metadata: ModuleMetadata {
            name: registry_key.clone(),
            version: module.version.clone(),
            installed_at: now,
            updated_at: now,
        },
        functions,
        state: registry_state_from_db(&module.state),
        event_types: eventbus_event_types(module),
        permissions: declared_permissions(module),
        protected_settings: protected_settings(module),
        local_endpoints: local_endpoints(module),
        resource_link_settings: resource_link_setting_ids(module),
        oauth: stored_manifest(module)
            .map(|manifest| manifest.oauth)
            .unwrap_or_default(),
        actions: function_actions(module),
    })
}

/// Action id to the function it runs, for the module's function actions, read
/// from its stored manifest: what `ctx.resources.run` may run. A cross-module
/// function reference is left out, since `run` runs only the code the
/// providing module ships, and so is a `systemOnly` action, which module code
/// may not reach by any route (see docs/contracts/engine-integrity.md).
fn function_actions(module: &ModuleRecord) -> HashMap<String, String> {
    stored_manifest(module)
        .map(|manifest| {
            manifest
                .actions
                .into_iter()
                .filter(|action| !action.system_only)
                .filter_map(|action| match action.implementation {
                    crate::module_manifest::ManifestActionImpl::Function { function }
                        if !function.contains(':') =>
                    {
                        Some((action.id, function))
                    }
                    _ => None,
                })
                .collect()
        })
        .unwrap_or_default()
}

/// The events of the module's eventbus triggers, read from its stored
/// manifest, under their canonical names so a function may announce either
/// spelling of one it declares. A manifest that is missing or unreadable yields none, so the
/// module's functions can publish nothing rather than anything.
///
/// The stored manifest is held to the current event rules, not the ones in
/// force when it was installed: an event it declares that the rules now
/// reserve is left out, so a module installed before a subject was reserved
/// cannot publish it. Only the bundled system module, the one
/// manifest whose id is `SYSTEM_MODULE_ID` (uploads cannot claim it), is held
/// to the system rules.
///
/// A trigger on an engine-declared event (`bits.cheered`) is a subscription,
/// not a licence to produce it: the event rules refuse a module's functions
/// publishing it, so it is left out here. A user module's own `module.<id>.`
/// events stay publishable, and the system module is exempt, as it is above.
///
/// Each event maps to the platform its trigger declares, if any.
fn eventbus_event_types(module: &ModuleRecord) -> HashMap<String, Option<String>> {
    let Some(manifest) = stored_manifest(module) else {
        return HashMap::new();
    };
    let provenance = if manifest.id == SYSTEM_MODULE_ID {
        InstallProvenance::System
    } else {
        InstallProvenance::User
    };
    manifest
        .triggers
        .into_iter()
        .filter(|trigger| trigger.trigger_type == "eventbus" && !trigger.event.is_empty())
        .filter(|trigger| {
            let reservation = declared_event_reservation(&trigger.event, &manifest.id, provenance);
            if let Some(prefix) = &reservation {
                warn!(
                    "Module {} declares event {:?} under reserved subject {:?}; its functions may not publish it",
                    module.name, trigger.event, prefix
                );
            }
            reservation.is_none()
        })
        .filter(|trigger| {
            let producible =
                may_publish_as_module(&manifest.id, provenance.into(), &trigger.event).is_ok();
            if !producible {
                warn!(
                    "Module {} listens to engine event {:?}; its functions may not publish it",
                    module.name, trigger.event
                );
            }
            producible
        })
        .map(|trigger| (trigger.event.clone(), trigger.platform.clone()))
        .collect()
}

/// The permissions the module's stored manifest declares, with each of its
/// `hosts` as the `net:<host>` permission it stands for. A manifest that is
/// missing or unreadable grants none, so its privileged calls are refused.
fn declared_permissions(module: &ModuleRecord) -> HashSet<String> {
    stored_manifest(module)
        .map(|manifest| {
            let hosts = manifest
                .hosts
                .iter()
                .map(|host| format!("{}{host}", lib_sandbox::net::NET_PERMISSION_PREFIX));
            manifest.permissions.iter().cloned().chain(hosts).collect()
        })
        .unwrap_or_default()
}

/// The settings the module's code may not write, read from its stored
/// manifest: its `url` settings, whose values' origins its `ctx.http` may
/// reach, and the host, port and password settings of its `local[]`
/// endpoints, which decide where the engine connects. A manifest that is
/// missing or unreadable declares neither, so there is nothing to protect.
fn protected_settings(module: &ModuleRecord) -> ProtectedSettings {
    stored_manifest(module)
        .map(|manifest| manifest_protected_settings(&manifest))
        .unwrap_or_default()
}

fn manifest_protected_settings(manifest: &ModuleManifest) -> ProtectedSettings {
    let mut protected: ProtectedSettings = manifest
        .settings
        .iter()
        .filter(|setting| setting.setting_type == crate::module_manifest::URL_SETTING_TYPE)
        .map(|setting| (setting.id.clone(), ProtectedReason::Url))
        .collect();
    for endpoint in &manifest.local {
        let address = ProtectedReason::LocalEndpointAddress {
            endpoint_id: endpoint.id.clone(),
        };
        protected.insert(endpoint.host_setting.clone(), address.clone());
        protected.insert(endpoint.port_setting.clone(), address);
        if let Some(password) = &endpoint.password_setting {
            protected.insert(
                password.clone(),
                ProtectedReason::LocalEndpointSecret {
                    endpoint_id: endpoint.id.clone(),
                },
            );
        }
    }
    protected
}

/// The module's `local[]` endpoints, read from its stored manifest; none for
/// a manifest that is missing or unreadable.
fn local_endpoints(module: &ModuleRecord) -> Vec<RegisteredLocalEndpoint> {
    stored_manifest(module)
        .map(|manifest| {
            manifest
                .local
                .iter()
                .map(|endpoint| RegisteredLocalEndpoint {
                    id: endpoint.id.clone(),
                    protocol: registered_protocol(endpoint.protocol),
                })
                .collect()
        })
        .unwrap_or_default()
}

fn registered_protocol(protocol: LocalProtocol) -> LocalEndpointProtocol {
    match protocol {
        LocalProtocol::Websocket => LocalEndpointProtocol::Websocket,
        LocalProtocol::Http => LocalEndpointProtocol::Http,
    }
}

/// The ids of the module's `resource_ref` settings, whose values are the
/// resource instances the streamer linked to it.
fn resource_link_setting_ids(module: &ModuleRecord) -> HashSet<String> {
    setting_ids_of_type(module, crate::module_manifest::RESOURCE_REF_SETTING_TYPE)
}

fn setting_ids_of_type(module: &ModuleRecord, setting_type: &str) -> HashSet<String> {
    stored_manifest(module)
        .map(|manifest| {
            manifest
                .settings
                .into_iter()
                .filter(|setting| setting.setting_type == setting_type)
                .map(|setting| setting.id)
                .collect()
        })
        .unwrap_or_default()
}

fn function_manifest_id(row: &crate::db_proxy::ModuleFunctionRecord) -> String {
    if !row.manifest_id.is_empty() {
        return row.manifest_id.clone();
    }
    if !row.name.is_empty() {
        return row.name.clone();
    }
    row.file_name
        .rsplit_once('.')
        .map(|(stem, _)| stem.to_string())
        .unwrap_or_else(|| row.file_name.clone())
}

async fn load_sandbox_function<R: Repository>(
    repository: &R,
    module_name: &str,
    row: &crate::db_proxy::ModuleFunctionRecord,
    function_id: &str,
) -> Result<Function, String> {
    if row.file_key.is_empty() {
        return Err("file_key is empty".to_string());
    }

    let bytes = repository
        .read_file(&row.file_key)
        .await
        .map_err(|e| format!("repository read {}: {}", row.file_key, e))?;

    let entry_point = if row.entry_point.is_empty() {
        function_id.to_string()
    } else {
        row.entry_point.clone()
    };

    if entry_point.is_empty() {
        return Err(format!(
            "function {} on module {} has no entry_point",
            function_id, module_name
        ));
    }

    Ok(Function::new_with_entry_point(
        function_id.to_string(),
        row.file_name.clone(),
        String::from_utf8_lossy(&bytes).to_string(),
        false,
        Some(entry_point),
    ))
}

fn registry_state_from_db(state: &str) -> ModuleState {
    if state == "disabled" {
        ModuleState::Disabled
    } else {
        ModuleState::Active
    }
}

/// Drop everything a module has scheduled. Call this when the module is
/// uninstalled so stale tasks and deadlines don't keep firing.
pub fn unregister_schedule<S: ScheduleRegistrar>(scheduler: &S, module_key: &str) {
    scheduler.unregister(module_key);
}

#[cfg(test)]
mod tests {
    use std::collections::HashSet;

    use super::{
        BackgroundTaskJson, ModuleRecord, declared_permissions, eventbus_event_types,
        function_actions, functions_failed_to_load, local_endpoints, module_schedule,
        protected_settings, resource_link_setting_ids,
    };
    use lib_sandbox::protected_settings::{
        LocalEndpointProtocol, ProtectedReason, RegisteredLocalEndpoint,
    };

    fn event_names(module: &ModuleRecord) -> HashSet<String> {
        eventbus_event_types(module).into_keys().collect()
    }

    fn module_with_manifest(manifest_json: Option<&str>) -> ModuleRecord {
        ModuleRecord {
            id: "row-1".into(),
            module_id: "woofx3".into(),
            module_key: String::new(),
            name: "woofx3".into(),
            version: "1.0.0".into(),
            state: "active".into(),
            functions: Vec::new(),
            manifest_json: manifest_json.map(String::from),
        }
    }

    #[test]
    fn a_module_may_publish_the_events_of_its_eventbus_triggers_only() {
        let manifest = r#"{ "id": "woofx3", "name": "woofx3", "triggers": [
            { "id": "a", "name": "A", "type": "eventbus", "event": "counter.changed" },
            { "id": "b", "name": "B", "type": "webhook", "handler": "h" }
        ] }"#;
        let events = event_names(&module_with_manifest(Some(manifest)));
        assert_eq!(
            events,
            ["counter.changed".to_string()].into_iter().collect()
        );
    }

    #[test]
    fn an_event_announces_the_platform_its_trigger_declares() {
        let manifest = r#"{ "id": "woofx3", "name": "woofx3", "triggers": [
            { "id": "a", "name": "A", "type": "eventbus", "event": "kofi.donation.received", "platform": "kofi" },
            { "id": "b", "name": "B", "type": "eventbus", "event": "counter.changed" }
        ] }"#;
        let events = eventbus_event_types(&module_with_manifest(Some(manifest)));
        assert_eq!(
            events.get("kofi.donation.received"),
            Some(&Some("kofi".to_string()))
        );
        assert_eq!(events.get("counter.changed"), Some(&None));
    }

    // What `ctx.resources.run` may run: the module's own function actions,
    // never a `systemOnly` one or another module's function.
    #[test]
    fn a_manifest_announces_its_names_as_written_and_is_not_rewritten() {
        let manifest = r#"{ "id": "kofi", "name": "kofi", "triggers": [
            { "id": "a", "name": "A", "type": "eventbus", "event": "kofi.donation.received" },
            { "id": "b", "name": "B", "type": "eventbus", "event": "kofi.order.placed" }
        ] }"#;
        let module = module_with_manifest(Some(manifest));
        let events = event_names(&module);
        assert_eq!(
            events,
            [
                "kofi.donation.received".to_string(),
                "kofi.order.placed".to_string()
            ]
            .into_iter()
            .collect()
        );
        assert_eq!(module.manifest_json.as_deref(), Some(manifest));
    }

    // Platform roots are subscriptions and engine roots are reserved, and
    // neither may be announced by a module.
    #[test]
    fn a_module_cannot_announce_under_a_platform_or_an_engine_root() {
        let roots = [
            "chat",
            "follow",
            "bits",
            "subscription",
            "raid",
            "hype_train",
            "reward",
            "charity",
            "watch_streak",
            "ad_break",
            "shared",
            "command",
            "db",
            "connectors",
            "service",
            "bus",
            "engine",
            "barkloader",
            "workflow",
            "module",
        ];
        for root in roots {
            let manifest = format!(
                r#"{{ "id": "mymod", "name": "mymod", "triggers": [
                    {{ "id": "a", "name": "A", "type": "eventbus", "event": "{root}.zzz.happened" }}
                ] }}"#
            );
            let events = event_names(&module_with_manifest(Some(&manifest)));
            assert!(events.is_empty(), "{root}: {events:?}");
        }
    }

    #[test]
    fn runnable_actions_are_the_modules_own_function_actions_but_not_system_only_ones() {
        let manifest = r#"{ "id": "woofx3", "name": "woofx3",
            "functions": [{ "id": "timer.add", "name": "Add", "runtime": "js", "path": "functions/f.js" }],
            "actions": [
                { "id": "timer.add", "name": "Add", "type": "function", "function": "timer.add" },
                { "id": "danger", "name": "Danger", "type": "function", "function": "timer.add", "systemOnly": true },
                { "id": "borrowed", "name": "Borrowed", "type": "function", "function": "other:function:x" },
                { "id": "alert", "name": "Alert", "type": "native", "handler": "alert" }
            ] }"#;
        let actions = function_actions(&module_with_manifest(Some(manifest)));
        assert_eq!(
            actions,
            [("timer.add".to_string(), "timer.add".to_string())]
                .into_iter()
                .collect()
        );
    }

    #[test]
    fn a_stored_manifest_is_held_to_the_current_event_rules() {
        let manifest = r#"{ "id": "mymod", "name": "mymod", "triggers": [
            { "id": "a", "name": "A", "type": "eventbus", "event": "db.command.created" },
            { "id": "b", "name": "B", "type": "eventbus", "event": "session.started" },
            { "id": "c", "name": "C", "type": "eventbus", "event": "module.other.x" },
            { "id": "d", "name": "D", "type": "eventbus", "event": "module.mymod.x" },
            { "id": "e", "name": "E", "type": "eventbus", "event": "counter.changed" }
        ] }"#;
        let events = event_names(&module_with_manifest(Some(manifest)));
        assert_eq!(
            events,
            ["module.mymod.x".to_string(), "counter.changed".to_string()]
                .into_iter()
                .collect()
        );
    }

    #[test]
    fn listening_to_an_engine_event_does_not_license_publishing_it() {
        let manifest = r#"{ "id": "mymod", "name": "mymod", "triggers": [
            { "id": "a", "name": "A", "type": "eventbus", "event": "bits.cheered" },
            { "id": "b", "name": "B", "type": "eventbus", "event": "stream.started" },
            { "id": "c", "name": "C", "type": "eventbus", "event": "module.mymod.x" },
            { "id": "d", "name": "D", "type": "eventbus", "event": "mymod.order.created" }
        ] }"#;
        let events = event_names(&module_with_manifest(Some(manifest)));
        assert_eq!(
            events,
            [
                "module.mymod.x".to_string(),
                "mymod.order.created".to_string()
            ]
            .into_iter()
            .collect()
        );
    }

    #[test]
    fn a_stored_manifest_is_not_held_to_the_claim_rules_of_a_new_install() {
        let manifest = r#"{ "id": "kofi_mod", "name": "kofi", "triggers": [
            { "id": "a", "name": "A", "type": "eventbus", "event": "kofi.donation.received" }
        ] }"#;
        let events = event_names(&module_with_manifest(Some(manifest)));
        assert!(events.contains("kofi.donation.received"));
    }

    #[test]
    fn the_system_module_keeps_the_triggers_it_binds() {
        let manifest = r#"{ "id": "woofx3", "name": "woofx3", "triggers": [
            { "id": "a", "name": "A", "type": "eventbus", "event": "command.sr.invoked" }
        ] }"#;
        let events = event_names(&module_with_manifest(Some(manifest)));
        assert!(events.contains("command.sr.invoked"));
    }

    #[test]
    fn a_missing_or_unreadable_manifest_allows_no_events() {
        assert!(event_names(&module_with_manifest(None)).is_empty());
        assert!(event_names(&module_with_manifest(Some("not json"))).is_empty());
    }

    #[test]
    fn a_module_holds_the_permissions_its_stored_manifest_declares() {
        let manifest =
            r#"{ "id": "woofx3", "name": "woofx3", "permissions": ["twitch.moderation"] }"#;
        assert_eq!(
            declared_permissions(&module_with_manifest(Some(manifest))),
            ["twitch.moderation".to_string()].into_iter().collect()
        );
        assert!(declared_permissions(&module_with_manifest(None)).is_empty());
    }

    #[test]
    fn a_declared_host_is_held_as_the_net_permission_it_stands_for() {
        let manifest = r#"{ "id": "woofx3", "name": "woofx3",
            "permissions": ["twitch.moderation"], "hosts": ["i.scdn.co"] }"#;
        assert_eq!(
            declared_permissions(&module_with_manifest(Some(manifest))),
            ["twitch.moderation".to_string(), "net:i.scdn.co".to_string()]
                .into_iter()
                .collect()
        );
    }

    #[test]
    fn link_and_url_settings_are_read_by_their_declared_type() {
        let manifest = r#"{ "id": "woofx3", "name": "woofx3", "settings": [
            { "id": "timer", "label": "Timer", "type": "resource_ref", "resourceKind": "woofx3:timer" },
            { "id": "server", "label": "Server", "type": "url" },
            { "id": "note", "label": "Note", "type": "text" }
        ] }"#;
        let module = module_with_manifest(Some(manifest));
        assert_eq!(
            resource_link_setting_ids(&module),
            ["timer".to_string()].into_iter().collect()
        );
        assert_eq!(
            protected_settings(&module),
            [("server".to_string(), ProtectedReason::Url)].into()
        );
        assert!(resource_link_setting_ids(&module_with_manifest(None)).is_empty());
    }

    #[test]
    fn test_protected_settings_cover_local_endpoint_settings() {
        let manifest = r#"{ "id": "obs", "name": "obs",
            "settings": [
                { "id": "server", "label": "Server", "type": "url" },
                { "id": "obs_host", "label": "Host", "type": "text" },
                { "id": "obs_port", "label": "Port", "type": "number" },
                { "id": "obs_password", "label": "Password", "type": "secret" },
                { "id": "scene", "label": "Scene", "type": "text" }
            ],
            "local": [{ "id": "obs", "name": "OBS", "protocol": "websocket",
                "hostSetting": "obs_host", "portSetting": "obs_port",
                "passwordSetting": "obs_password" }]
        }"#;
        let module = module_with_manifest(Some(manifest));
        let address = || ProtectedReason::LocalEndpointAddress {
            endpoint_id: "obs".into(),
        };
        assert_eq!(
            protected_settings(&module),
            [
                ("server".to_string(), ProtectedReason::Url),
                ("obs_host".to_string(), address()),
                ("obs_port".to_string(), address()),
                (
                    "obs_password".to_string(),
                    ProtectedReason::LocalEndpointSecret {
                        endpoint_id: "obs".into()
                    }
                ),
            ]
            .into()
        );
        assert_eq!(
            local_endpoints(&module),
            vec![RegisteredLocalEndpoint {
                id: "obs".into(),
                protocol: LocalEndpointProtocol::Websocket,
            }]
        );
        assert!(protected_settings(&module_with_manifest(None)).is_empty());
        assert!(local_endpoints(&module_with_manifest(Some("not json"))).is_empty());
    }

    fn task_row(manifest_id: &str) -> BackgroundTaskJson {
        BackgroundTaskJson {
            id: format!("row-{manifest_id}"),
            module_id: "woofx3".into(),
            manifest_id: manifest_id.into(),
            name: manifest_id.into(),
            description: String::new(),
            function: "timer.reconcile".into(),
            schedule: "* * * * *".into(),
        }
    }

    #[test]
    fn the_schedule_takes_run_on_load_and_deadlines_from_the_stored_manifest() {
        let manifest = r#"{ "id": "woofx3", "name": "woofx3",
            "backgroundTasks": [
                { "id": "reconcile", "function": "timer.reconcile", "schedule": "* * * * *", "runOnLoad": true },
                { "id": "sweep", "function": "timer.reconcile", "schedule": "* * * * *" }
            ],
            "deadlines": [{ "id": "timer_end", "function": "timer.expire", "maxPending": 8 }]
        }"#;
        let schedule = module_schedule(
            &module_with_manifest(Some(manifest)),
            &[task_row("reconcile"), task_row("sweep")],
        );
        let flags: Vec<(&str, bool)> = schedule
            .background_tasks
            .iter()
            .map(|t| (t.id.as_str(), t.run_on_load))
            .collect();
        assert_eq!(flags, vec![("reconcile", true), ("sweep", false)]);
        assert_eq!(schedule.deadlines.len(), 1);
        assert_eq!(schedule.deadlines[0].max_pending, 8);
    }

    #[test]
    fn without_a_manifest_the_schedule_is_the_cron_rows_alone() {
        let schedule = module_schedule(&module_with_manifest(None), &[task_row("sweep")]);
        assert_eq!(schedule.background_tasks.len(), 1);
        assert!(!schedule.background_tasks[0].run_on_load);
        assert!(schedule.deadlines.is_empty());
    }

    #[test]
    fn a_module_declaring_no_functions_is_not_broken() {
        // The bundled system modules are declarations only.
        assert!(!functions_failed_to_load(0, 0));
    }

    #[test]
    fn declaring_functions_and_loading_none_is_broken() {
        // A missing file_key row or an empty repository.
        assert!(functions_failed_to_load(3, 0));
    }

    #[test]
    fn loading_some_of_what_was_declared_is_not_fatal() {
        // Individual load failures are already warned about per function; the
        // module still has runnable code, so it registers.
        assert!(!functions_failed_to_load(3, 1));
    }

    #[test]
    fn loading_everything_declared_is_not_broken() {
        assert!(!functions_failed_to_load(2, 2));
    }
}
