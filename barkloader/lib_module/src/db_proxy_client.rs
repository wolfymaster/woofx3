//! A narrow, injectable seam over the db-proxy calls the module install,
//! delete, and HTTP-facing route paths make, replacing direct calls into
//! the free-function `db_proxy` module with a small trait those callers
//! depend on instead. `HttpDbProxyClient` delegates to the existing
//! `db_proxy` functions unchanged; `FakeDbProxyClient` (test-only) lets
//! install/delete tests fault-inject at any step without a live db-proxy.
//!
//! Scoped to the calls `module_install.rs`, `module_delete.rs`, and the
//! `barkloader` app's `routes/functions.rs` / `routes/widgets.rs` actually
//! make — not the full `db_proxy` surface. A handful of internal-service
//! callers (`main.rs`, `sandbox_resources.rs`, `module_settings_client.rs`,
//! `http_storage_client.rs`, `registry_loader.rs`) still call `db_proxy::`
//! directly; widening this seam to cover those too is a separate, lower-
//! urgency change (they aren't HTTP-facing, so a wire-format bug there
//! doesn't reach a caller directly).

use anyhow::{Result, anyhow};
use async_trait::async_trait;

use super::command_conflicts::{CommandConflict, CommandDecisionJson};
use super::manifest_validate::InstallProvenance;
use super::module_removal::{self, RemovalPlan, RemoveModuleRequest};

use super::db_proxy::{
    self, ActionInputJson, AssetInputJson, BackgroundTaskInputJson, CommandAccess, CommandRow,
    CreateModuleFunctionJson, InstallOrigin, ModuleCommandRow, ModuleRecord, ModuleSettingJson,
    RequestContext, ResolvedActionRef, ResourceInstanceJson, ResourceUsage, SettingInputJson,
    TriggerInputJson, WidgetInputJson,
};

// async-trait marks each method it rewrites `#[must_use]`, and its boxed
// future already is; clippy 1.99 flags that pairing in the generated code.
#[allow(clippy::double_must_use)]
#[async_trait]
pub trait ModuleDbProxy: Send + Sync {
    // module lifecycle
    #[allow(clippy::too_many_arguments)]
    async fn create_module(
        &self,
        display_name: &str,
        module_id: &str,
        version: &str,
        manifest_json: &str,
        archive_key: &str,
        functions: &[CreateModuleFunctionJson],
        module_key: &str,
        client_id: &str,
        event_namespace: &str,
        provenance: InstallProvenance,
        origin: Option<&InstallOrigin>,
    ) -> Result<String>;
    async fn delete_module(&self, module_name: &str) -> Result<()>;
    async fn get_module_by_module_id(&self, module_id: &str) -> Result<Option<String>>;
    async fn get_module_by_name(&self, name: &str) -> Result<Option<String>>;

    // bulk registration (one call per kind, matching today's batching)
    async fn register_triggers(
        &self,
        module_id: &str,
        module_key: &str,
        module_name: &str,
        version: &str,
        triggers: Vec<TriggerInputJson>,
    ) -> Result<()>;
    async fn register_actions(
        &self,
        module_id: &str,
        module_key: &str,
        module_name: &str,
        version: &str,
        actions: Vec<ActionInputJson>,
    ) -> Result<()>;
    async fn register_widgets(
        &self,
        module_id: &str,
        module_key: &str,
        module_name: &str,
        version: &str,
        widgets: Vec<WidgetInputJson>,
    ) -> Result<()>;
    async fn register_background_tasks(
        &self,
        module_id: &str,
        module_key: &str,
        module_name: &str,
        version: &str,
        tasks: Vec<BackgroundTaskInputJson>,
    ) -> Result<()>;
    async fn register_module_settings(
        &self,
        module_id: &str,
        settings: Vec<SettingInputJson>,
    ) -> Result<()>;
    async fn register_assets(
        &self,
        module_id: &str,
        module_key: &str,
        module_name: &str,
        version: &str,
        assets: Vec<AssetInputJson>,
    ) -> Result<()>;

    // cleanup / delete-by-module-id (used by a failed fresh install's rollback)
    async fn delete_triggers_by_module_id(&self, module_id: &str, module_key: &str) -> Result<()>;
    async fn delete_actions_by_module_id(&self, module_id: &str, module_key: &str) -> Result<()>;
    async fn delete_widgets_by_module_id(&self, module_id: &str, module_key: &str) -> Result<()>;
    async fn delete_background_tasks_by_module_id(
        &self,
        module_id: &str,
        module_key: &str,
    ) -> Result<()>;
    async fn delete_workflows_by_module(&self, module_name: &str) -> Result<()>;
    async fn delete_commands_by_module(&self, module_name: &str) -> Result<()>;
    async fn list_commands(&self) -> Result<Vec<CommandRow>>;
    async fn list_commands_by_module(&self, module_name: &str) -> Result<Vec<ModuleCommandRow>>;
    async fn apply_command_decisions(
        &self,
        module_id: &str,
        decisions: &[CommandDecisionJson],
    ) -> Result<()>;
    async fn delete_command(&self, id: &str) -> Result<()>;

    // resource ledger
    async fn create_module_resource(
        &self,
        module_id: &str,
        resource_type: &str,
        resource_id: &str,
        manifest_id: &str,
        resource_name: &str,
        version: &str,
    ) -> Result<()>;
    async fn archive_resource_by_manifest_id(
        &self,
        module_id: &str,
        resource_type: &str,
        manifest_id: &str,
    ) -> Result<()>;
    async fn delete_resource_by_manifest_id(
        &self,
        module_id: &str,
        resource_type: &str,
        manifest_id: &str,
    ) -> Result<()>;

    // cross-module lookups
    async fn get_trigger_event_by_canonical_id(&self, canonical_id: &str) -> Result<String>;
    async fn get_action_ref_by_canonical_id(&self, canonical_id: &str)
    -> Result<ResolvedActionRef>;

    // module removal (module_delete.rs); see module_removal.proto
    /// Unlike the methods below, by the module row's id.
    async fn check_module_resource_usage(&self, module_id: &str) -> Result<Vec<ResourceUsage>>;
    async fn plan_module_removal(&self, module_id: &str) -> Result<RemovalPlan>;
    async fn remove_module(&self, request: &RemoveModuleRequest) -> Result<()>;
    async fn retire_module_workflow(&self, module_id: &str, manifest_id: &str) -> Result<()>;
    async fn restore_module_items(&self, module_id: &str) -> Result<()>;
    async fn complete_module_delete(
        &self,
        module_id: &str,
        module_name: &str,
        status: &str,
        error_msg: &str,
        in_use: &[ResourceUsage],
        request_context: Option<&RequestContext>,
    ) -> Result<()>;

    // bundled workflow / command registration (module_manifest.rs's
    // ManifestWorkflow::register / ManifestCommand::register). Callers
    // build the wire-shaped request the same way they build every other
    // *InputJson here; this method owns the actual client call plus
    // status-code check, matching every other method's contract of
    // "returns Err for both transport and application failures."
    async fn register_workflow(
        &self,
        request: woofx3::db::workflow::CreateWorkflowRequest,
    ) -> Result<()>;
    /// `actions_json` is the JSON array of actions the command runs, in order
    /// -- the same shape a workflow's steps have. `access` applies only when
    /// the command is new; a command the module registered before keeps the
    /// access the streamer gave it.
    async fn register_command(
        &self,
        manifest_id: &str,
        command: &str,
        actions_json: &str,
        module_name: &str,
        access: CommandAccess,
    ) -> Result<()>;
    /// Records what `register_command` would store as the module's own version
    /// of a command an earlier install registered, without changing it.
    async fn record_command(
        &self,
        manifest_id: &str,
        command: &str,
        actions_json: &str,
        module_name: &str,
        access: CommandAccess,
    ) -> Result<()>;

    // install-status notification + read queries the HTTP routes need
    // (routes/functions.rs, routes/widgets.rs)
    #[allow(clippy::too_many_arguments)]
    async fn complete_module_install(
        &self,
        module_id: &str,
        module_name: &str,
        version: &str,
        status: &str,
        error_msg: &str,
        command_conflicts: &[CommandConflict],
        request_context: Option<&RequestContext>,
    ) -> Result<()>;
    async fn fetch_module_by_name(&self, name: &str) -> Result<Option<ModuleRecord>>;
    async fn get_widget_entry(&self, module_id: &str, manifest_id: &str) -> Result<Option<String>>;
    async fn resolve_module_version_dir(&self, module_id: &str) -> Result<Option<String>>;
    /// Every installed module, in any state, with its stored manifest.
    async fn list_modules(&self) -> Result<Vec<ModuleRecord>>;

    // Linking a `resource_ref` setting to an instance at install.
    async fn get_module_settings(&self, module_id: &str) -> Result<Vec<ModuleSettingJson>>;
    async fn set_module_setting(&self, module_id: &str, key: &str, value: &str) -> Result<()>;
    /// `None` when no instance has the id.
    async fn get_resource_instance(
        &self,
        canonical_id: &str,
    ) -> Result<Option<ResourceInstanceJson>>;
    /// Creates an instance owned by the module named `module_name` (its
    /// manifest id).
    async fn create_resource_instance(
        &self,
        module_name: &str,
        kind: &str,
        instance_id: &str,
        display_name: &str,
        settings_json: &str,
    ) -> Result<ResourceInstanceJson>;
}

/// Real adapter: delegates to the existing free functions in `db_proxy`,
/// unchanged. Keeps this PR to introducing the seam, not rewriting the
/// wire-level implementation.
pub struct HttpDbProxyClient {
    base_url: String,
}

impl HttpDbProxyClient {
    pub fn new(base_url: impl Into<String>) -> Self {
        Self {
            base_url: base_url.into(),
        }
    }
}

#[async_trait]
impl ModuleDbProxy for HttpDbProxyClient {
    async fn create_module(
        &self,
        display_name: &str,
        module_id: &str,
        version: &str,
        manifest_json: &str,
        archive_key: &str,
        functions: &[CreateModuleFunctionJson],
        module_key: &str,
        client_id: &str,
        event_namespace: &str,
        provenance: InstallProvenance,
        origin: Option<&InstallOrigin>,
    ) -> Result<String> {
        db_proxy::create_module(
            &self.base_url,
            display_name,
            module_id,
            version,
            manifest_json,
            archive_key,
            functions,
            module_key,
            client_id,
            event_namespace,
            provenance,
            origin,
        )
        .await
    }

    async fn delete_module(&self, module_name: &str) -> Result<()> {
        db_proxy::delete_module(&self.base_url, module_name).await
    }

    async fn get_module_by_module_id(&self, module_id: &str) -> Result<Option<String>> {
        db_proxy::get_module_by_module_id(&self.base_url, module_id).await
    }

    async fn get_module_by_name(&self, name: &str) -> Result<Option<String>> {
        db_proxy::get_module_by_name(&self.base_url, name).await
    }

    async fn register_triggers(
        &self,
        module_id: &str,
        module_key: &str,
        module_name: &str,
        version: &str,
        triggers: Vec<TriggerInputJson>,
    ) -> Result<()> {
        db_proxy::register_triggers(
            &self.base_url,
            module_id,
            module_key,
            module_name,
            version,
            triggers,
        )
        .await
    }

    async fn register_actions(
        &self,
        module_id: &str,
        module_key: &str,
        module_name: &str,
        version: &str,
        actions: Vec<ActionInputJson>,
    ) -> Result<()> {
        db_proxy::register_actions(
            &self.base_url,
            module_id,
            module_key,
            module_name,
            version,
            actions,
        )
        .await
    }

    async fn register_widgets(
        &self,
        module_id: &str,
        module_key: &str,
        module_name: &str,
        version: &str,
        widgets: Vec<WidgetInputJson>,
    ) -> Result<()> {
        db_proxy::register_widgets(
            &self.base_url,
            module_id,
            module_key,
            module_name,
            version,
            widgets,
        )
        .await
    }

    async fn register_background_tasks(
        &self,
        module_id: &str,
        module_key: &str,
        module_name: &str,
        version: &str,
        tasks: Vec<BackgroundTaskInputJson>,
    ) -> Result<()> {
        db_proxy::register_background_tasks(
            &self.base_url,
            module_id,
            module_key,
            module_name,
            version,
            tasks,
        )
        .await
    }

    async fn register_module_settings(
        &self,
        module_id: &str,
        settings: Vec<SettingInputJson>,
    ) -> Result<()> {
        db_proxy::register_module_settings(&self.base_url, module_id, settings).await
    }

    async fn register_assets(
        &self,
        module_id: &str,
        module_key: &str,
        module_name: &str,
        version: &str,
        assets: Vec<AssetInputJson>,
    ) -> Result<()> {
        db_proxy::register_assets(
            &self.base_url,
            module_id,
            module_key,
            module_name,
            version,
            assets,
        )
        .await
    }

    async fn delete_triggers_by_module_id(&self, module_id: &str, module_key: &str) -> Result<()> {
        db_proxy::delete_triggers_by_module_id(&self.base_url, module_id, module_key).await
    }

    async fn delete_actions_by_module_id(&self, module_id: &str, module_key: &str) -> Result<()> {
        db_proxy::delete_actions_by_module_id(&self.base_url, module_id, module_key).await
    }

    async fn delete_widgets_by_module_id(&self, module_id: &str, module_key: &str) -> Result<()> {
        db_proxy::delete_widgets_by_module_id(&self.base_url, module_id, module_key).await
    }

    async fn delete_background_tasks_by_module_id(
        &self,
        module_id: &str,
        module_key: &str,
    ) -> Result<()> {
        db_proxy::delete_background_tasks_by_module_id(&self.base_url, module_id, module_key).await
    }

    async fn delete_workflows_by_module(&self, module_name: &str) -> Result<()> {
        db_proxy::delete_workflows_by_module(&self.base_url, module_name).await
    }

    async fn delete_commands_by_module(&self, module_name: &str) -> Result<()> {
        db_proxy::delete_commands_by_module(&self.base_url, module_name).await
    }

    async fn list_commands(&self) -> Result<Vec<CommandRow>> {
        db_proxy::list_commands(&self.base_url).await
    }

    async fn apply_command_decisions(
        &self,
        module_id: &str,
        decisions: &[CommandDecisionJson],
    ) -> Result<()> {
        db_proxy::apply_command_decisions(&self.base_url, module_id, decisions).await
    }

    async fn list_commands_by_module(&self, module_name: &str) -> Result<Vec<ModuleCommandRow>> {
        db_proxy::list_commands_by_module(&self.base_url, module_name).await
    }

    async fn delete_command(&self, id: &str) -> Result<()> {
        db_proxy::delete_command(&self.base_url, id).await
    }

    async fn create_module_resource(
        &self,
        module_id: &str,
        resource_type: &str,
        resource_id: &str,
        manifest_id: &str,
        resource_name: &str,
        version: &str,
    ) -> Result<()> {
        db_proxy::create_module_resource(
            &self.base_url,
            module_id,
            resource_type,
            resource_id,
            manifest_id,
            resource_name,
            version,
        )
        .await
    }

    async fn archive_resource_by_manifest_id(
        &self,
        module_id: &str,
        resource_type: &str,
        manifest_id: &str,
    ) -> Result<()> {
        db_proxy::archive_resource_by_manifest_id(
            &self.base_url,
            module_id,
            resource_type,
            manifest_id,
        )
        .await
    }

    async fn delete_resource_by_manifest_id(
        &self,
        module_id: &str,
        resource_type: &str,
        manifest_id: &str,
    ) -> Result<()> {
        db_proxy::delete_resource_by_manifest_id(
            &self.base_url,
            module_id,
            resource_type,
            manifest_id,
        )
        .await
    }

    async fn get_trigger_event_by_canonical_id(&self, canonical_id: &str) -> Result<String> {
        db_proxy::get_trigger_event_by_canonical_id(&self.base_url, canonical_id).await
    }

    async fn get_action_ref_by_canonical_id(
        &self,
        canonical_id: &str,
    ) -> Result<ResolvedActionRef> {
        db_proxy::get_action_ref_by_canonical_id(&self.base_url, canonical_id).await
    }

    async fn check_module_resource_usage(&self, module_id: &str) -> Result<Vec<ResourceUsage>> {
        db_proxy::check_module_resource_usage(&self.base_url, module_id).await
    }

    async fn plan_module_removal(&self, module_id: &str) -> Result<RemovalPlan> {
        let body = serde_json::json!({ "module_id": module_id });
        module_removal::call(&self.base_url, "PlanModuleRemoval", &body).await
    }

    async fn remove_module(&self, request: &RemoveModuleRequest) -> Result<()> {
        module_removal::call(&self.base_url, "RemoveModule", request)
            .await
            .map(|_: serde_json::Value| ())
    }

    async fn retire_module_workflow(&self, module_id: &str, manifest_id: &str) -> Result<()> {
        let body = serde_json::json!({ "module_id": module_id, "manifest_id": manifest_id });
        module_removal::call(&self.base_url, "RetireModuleWorkflow", &body)
            .await
            .map(|_: serde_json::Value| ())
    }

    async fn restore_module_items(&self, module_id: &str) -> Result<()> {
        let body = serde_json::json!({ "module_id": module_id });
        module_removal::call(&self.base_url, "RestoreModuleItems", &body)
            .await
            .map(|_: serde_json::Value| ())
    }

    async fn complete_module_delete(
        &self,
        module_id: &str,
        module_name: &str,
        status: &str,
        error_msg: &str,
        in_use: &[ResourceUsage],
        request_context: Option<&RequestContext>,
    ) -> Result<()> {
        db_proxy::complete_module_delete(
            &self.base_url,
            module_id,
            module_name,
            status,
            error_msg,
            in_use,
            request_context,
        )
        .await
    }

    async fn register_workflow(
        &self,
        request: woofx3::db::workflow::CreateWorkflowRequest,
    ) -> Result<()> {
        let client = woofx3_twirp::WorkflowServiceClient::with_client(db_proxy::twirp_client(
            &self.base_url,
        )?);
        let response = client
            .create_workflow(request)
            .await
            .map_err(|e| anyhow!("CreateWorkflow request failed: {}", e))?;
        if let Some(status) = response.status
            && status.code != 0
        {
            return Err(anyhow!("CreateWorkflow failed: {}", status.message));
        }
        Ok(())
    }

    async fn register_command(
        &self,
        manifest_id: &str,
        command: &str,
        actions_json: &str,
        module_name: &str,
        access: CommandAccess,
    ) -> Result<()> {
        db_proxy::create_command(
            &self.base_url,
            manifest_id,
            command,
            actions_json,
            module_name,
            access,
            db_proxy::CommandWrite::Register,
        )
        .await
    }

    async fn record_command(
        &self,
        manifest_id: &str,
        command: &str,
        actions_json: &str,
        module_name: &str,
        access: CommandAccess,
    ) -> Result<()> {
        db_proxy::create_command(
            &self.base_url,
            manifest_id,
            command,
            actions_json,
            module_name,
            access,
            db_proxy::CommandWrite::RecordOnly,
        )
        .await
    }

    async fn complete_module_install(
        &self,
        module_id: &str,
        module_name: &str,
        version: &str,
        status: &str,
        error_msg: &str,
        command_conflicts: &[CommandConflict],
        request_context: Option<&RequestContext>,
    ) -> Result<()> {
        db_proxy::complete_module_install(
            &self.base_url,
            module_id,
            module_name,
            version,
            status,
            error_msg,
            command_conflicts,
            request_context,
        )
        .await
    }

    async fn fetch_module_by_name(&self, name: &str) -> Result<Option<ModuleRecord>> {
        db_proxy::fetch_module_by_name(&self.base_url, name).await
    }

    async fn get_widget_entry(&self, module_id: &str, manifest_id: &str) -> Result<Option<String>> {
        db_proxy::get_widget_entry(&self.base_url, module_id, manifest_id).await
    }

    async fn resolve_module_version_dir(&self, module_id: &str) -> Result<Option<String>> {
        db_proxy::resolve_module_version_dir(&self.base_url, module_id).await
    }

    async fn list_modules(&self) -> Result<Vec<ModuleRecord>> {
        db_proxy::list_modules(&self.base_url, None).await
    }

    async fn get_module_settings(&self, module_id: &str) -> Result<Vec<ModuleSettingJson>> {
        db_proxy::get_module_settings(&self.base_url, module_id).await
    }

    async fn set_module_setting(&self, module_id: &str, key: &str, value: &str) -> Result<()> {
        db_proxy::set_module_setting(&self.base_url, module_id, key, value).await
    }

    async fn get_resource_instance(
        &self,
        canonical_id: &str,
    ) -> Result<Option<ResourceInstanceJson>> {
        db_proxy::get_resource_instance(&self.base_url, canonical_id).await
    }

    async fn create_resource_instance(
        &self,
        module_name: &str,
        kind: &str,
        instance_id: &str,
        display_name: &str,
        settings_json: &str,
    ) -> Result<ResourceInstanceJson> {
        db_proxy::create_resource_instance(
            &self.base_url,
            "",
            module_name,
            kind,
            instance_id,
            display_name,
            settings_json,
            None,
        )
        .await
    }
}

#[cfg(test)]
pub use test_support::FakeDbProxyClient;

#[cfg(test)]
mod test_support {
    use super::*;
    use anyhow::anyhow;
    use serde_json::Value;
    use std::collections::HashSet;
    use std::sync::Mutex;

    /// The row id the fake's `create_module` gives a new module row.
    pub const FAKE_DB_RECORD_ID: &str = "fake-db-record-id";

    /// In-memory `ModuleDbProxy` for install-saga tests: records every
    /// call in order, and fails whichever calls are named in `fail_on` —
    /// letting a test fault-inject at any single step and assert what the
    /// executor did before and after (including rollback).
    #[derive(Default)]
    pub struct FakeDbProxyClient {
        calls: Mutex<Vec<String>>,
        fail_on: HashSet<&'static str>,
        /// Provenance the last `create_module` was called with, so tests can
        /// assert what the module row would be stamped with.
        provenance: Mutex<Option<InstallProvenance>>,
        /// The origin the last `create_module` was called with.
        origin: Mutex<Option<InstallOrigin>>,
        /// The manifest JSON the last `create_module` stored.
        stored_manifest: Mutex<Option<String>>,
        /// The event namespace the last `create_module` claimed.
        claimed_namespace: Mutex<Option<String>>,
        /// The module's commands as the db would hold them.
        commands: Mutex<Vec<ModuleCommandRow>>,
        /// What `list_commands` answers: commands that are not the module's.
        other_commands: Vec<CommandRow>,
        /// Every decision `apply_command_decisions` was given, in order.
        applied_decisions: Mutex<Vec<CommandDecisionJson>>,
        /// A command whose `register_command` fails, for failing an install
        /// after some of its commands are already registered.
        failing_command: Option<&'static str>,
        /// `(command, actions_json)` for every `register_command`, in order.
        registered_commands: Mutex<Vec<(String, String)>>,
        recorded_commands: Mutex<Vec<(String, String)>>,
        /// `(command, access)` for every `register_command`, in order.
        registered_access: Mutex<Vec<(String, CommandAccess)>>,
        /// Every `register_workflow` request, in order.
        registered_workflows: Mutex<Vec<woofx3::db::workflow::CreateWorkflowRequest>>,
        /// What `list_modules` answers: the modules already installed.
        installed: Mutex<Vec<ModuleRecord>>,
        /// The module's settings as the db would hold them, key to value.
        settings: Mutex<std::collections::BTreeMap<String, String>>,
        /// Resource instances as the db would hold them.
        instances: Mutex<Vec<ResourceInstanceJson>>,
        /// What `get_module_by_module_id` answers: the installed version's
        /// `GetModuleByModuleId` response body, if any.
        installed_version: Mutex<Option<String>>,
        /// `(module_key, version)` for every `create_module`, in order.
        created_modules: Mutex<Vec<(String, String)>>,
        /// `(resource_type, manifest_id)` for every archive or delete by
        /// manifest id, in order.
        removed_resources: Mutex<Vec<(String, String)>>,
        /// Module rows as the db would hold them, oldest first, as the
        /// `module` of a `GetModuleByName` response: seeded ones and the one
        /// `create_module` writes.
        module_rows: Mutex<Vec<Value>>,
        /// What `check_module_resource_usage` answers.
        usage: Vec<ResourceUsage>,
        /// What `plan_module_removal` answers.
        removal_plan: RemovalPlan,
        /// Every `remove_module` request, in order.
        removals: Mutex<Vec<RemoveModuleRequest>>,
    }

    impl FakeDbProxyClient {
        pub fn new() -> Self {
            Self::default()
        }

        pub fn failing_on(methods: impl IntoIterator<Item = &'static str>) -> Self {
            Self {
                fail_on: methods.into_iter().collect(),
                ..Self::default()
            }
        }

        pub fn failing_on_command(command: &'static str) -> Self {
            Self {
                failing_command: Some(command),
                ..Self::default()
            }
        }

        /// Seeds the commands an earlier install of the module left behind.
        pub fn with_commands(self, rows: impl IntoIterator<Item = ModuleCommandRow>) -> Self {
            self.commands
                .lock()
                .expect("commands mutex poisoned")
                .extend(rows);
            self
        }

        pub fn with_usage(self, usage: Vec<ResourceUsage>) -> Self {
            Self { usage, ..self }
        }

        pub fn with_removal_plan(self, removal_plan: RemovalPlan) -> Self {
            Self {
                removal_plan,
                ..self
            }
        }

        pub fn removals(&self) -> Vec<RemoveModuleRequest> {
            self.removals
                .lock()
                .expect("removals mutex poisoned")
                .clone()
        }

        /// Seeds the commands `list_commands` answers.
        pub fn with_other_commands(self, rows: Vec<CommandRow>) -> Self {
            Self {
                other_commands: rows,
                ..self
            }
        }

        pub fn applied_decisions(&self) -> Vec<CommandDecisionJson> {
            self.applied_decisions
                .lock()
                .expect("applied_decisions mutex poisoned")
                .clone()
        }

        /// Seeds the modules `list_modules` reports as installed.
        pub fn with_installed(self, modules: impl IntoIterator<Item = ModuleRecord>) -> Self {
            self.installed
                .lock()
                .expect("installed mutex poisoned")
                .extend(modules);
            self
        }

        /// Seeds the installed version `get_module_by_module_id` reports, as
        /// a `GetModuleByModuleId` response body.
        pub fn with_installed_version(self, response_body: String) -> Self {
            self.installed_version
                .lock()
                .expect("installed_version mutex poisoned")
                .replace(response_body);
            self
        }

        /// Seeds a module row an earlier install left, as the `module` of a
        /// `GetModuleByName` response.
        pub fn with_module_row(self, row: Value) -> Self {
            self.module_rows
                .lock()
                .expect("module_rows mutex poisoned")
                .push(row);
            self
        }

        pub fn created_modules(&self) -> Vec<(String, String)> {
            self.created_modules
                .lock()
                .expect("created_modules mutex poisoned")
                .clone()
        }

        pub fn removed_resources(&self) -> Vec<(String, String)> {
            self.removed_resources
                .lock()
                .expect("removed_resources mutex poisoned")
                .clone()
        }

        /// Seeds a setting value an earlier install or the streamer left.
        pub fn with_setting(self, key: &str, value: &str) -> Self {
            self.settings
                .lock()
                .expect("settings mutex poisoned")
                .insert(key.to_string(), value.to_string());
            self
        }

        /// Seeds an existing resource instance, by canonical id.
        pub fn with_instance(self, canonical_id: &str) -> Self {
            let mut parts = canonical_id.splitn(3, ':');
            let (module, kind, instance) = (
                parts.next().unwrap_or_default(),
                parts.next().unwrap_or_default(),
                parts.next().unwrap_or_default(),
            );
            self.instances
                .lock()
                .expect("instances mutex poisoned")
                .push(fake_instance(module, kind, instance, instance, "{}"));
            self
        }

        pub fn settings(&self) -> std::collections::BTreeMap<String, String> {
            self.settings
                .lock()
                .expect("settings mutex poisoned")
                .clone()
        }

        pub fn instances(&self) -> Vec<ResourceInstanceJson> {
            self.instances
                .lock()
                .expect("instances mutex poisoned")
                .clone()
        }

        pub fn recorded_commands(&self) -> Vec<(String, String)> {
            self.recorded_commands
                .lock()
                .expect("recorded_commands mutex poisoned")
                .clone()
        }

        pub fn registered_commands(&self) -> Vec<(String, String)> {
            self.registered_commands
                .lock()
                .expect("registered_commands mutex poisoned")
                .clone()
        }

        pub fn registered_access(&self) -> Vec<(String, CommandAccess)> {
            self.registered_access
                .lock()
                .expect("registered_access mutex poisoned")
                .clone()
        }

        pub fn registered_workflows(&self) -> Vec<woofx3::db::workflow::CreateWorkflowRequest> {
            self.registered_workflows
                .lock()
                .expect("registered_workflows mutex poisoned")
                .clone()
        }

        pub fn commands(&self) -> Vec<ModuleCommandRow> {
            self.commands
                .lock()
                .expect("commands mutex poisoned")
                .clone()
        }

        pub fn calls(&self) -> Vec<String> {
            self.calls.lock().expect("calls mutex poisoned").clone()
        }

        pub fn stored_manifest(&self) -> Option<String> {
            self.stored_manifest
                .lock()
                .expect("stored_manifest mutex poisoned")
                .clone()
        }

        pub fn claimed_namespace(&self) -> Option<String> {
            self.claimed_namespace
                .lock()
                .expect("claimed_namespace mutex poisoned")
                .clone()
        }

        pub fn create_module_provenance(&self) -> Option<InstallProvenance> {
            *self.provenance.lock().expect("provenance mutex poisoned")
        }

        pub fn create_module_origin(&self) -> Option<InstallOrigin> {
            self.origin.lock().expect("origin mutex poisoned").clone()
        }

        fn record_removed(&self, resource_type: &str, manifest_id: &str) {
            self.removed_resources
                .lock()
                .expect("removed_resources mutex poisoned")
                .push((resource_type.to_string(), manifest_id.to_string()));
        }

        fn record(&self, method: &'static str) -> Result<()> {
            self.calls
                .lock()
                .expect("calls mutex poisoned")
                .push(method.to_string());
            if self.fail_on.contains(method) {
                return Err(anyhow!("FakeDbProxyClient: injected failure at {}", method));
            }
            Ok(())
        }
    }

    #[async_trait]
    impl ModuleDbProxy for FakeDbProxyClient {
        async fn create_module(
            &self,
            display_name: &str,
            module_id: &str,
            version: &str,
            manifest_json: &str,
            _archive_key: &str,
            _functions: &[CreateModuleFunctionJson],
            module_key: &str,
            _client_id: &str,
            event_namespace: &str,
            provenance: InstallProvenance,
            origin: Option<&InstallOrigin>,
        ) -> Result<String> {
            self.record("create_module")?;
            self.created_modules
                .lock()
                .expect("created_modules mutex poisoned")
                .push((module_key.to_string(), version.to_string()));
            *self.origin.lock().expect("origin mutex poisoned") = origin.cloned();
            *self
                .claimed_namespace
                .lock()
                .expect("claimed_namespace mutex poisoned") = Some(event_namespace.to_string());
            self.stored_manifest
                .lock()
                .expect("stored_manifest mutex poisoned")
                .replace(manifest_json.to_string());
            self.provenance
                .lock()
                .expect("provenance mutex poisoned")
                .replace(provenance);
            let mut rows = self.module_rows.lock().expect("module_rows mutex poisoned");
            let row_id = match rows.iter_mut().find(|row| row["module_id"] == module_id) {
                Some(row) => {
                    row["name"] = Value::from(display_name);
                    row["version"] = Value::from(version);
                    row["module_key"] = Value::from(module_key);
                    row["id"].as_str().unwrap_or_default().to_string()
                }
                None => {
                    rows.push(serde_json::json!({
                        "id": FAKE_DB_RECORD_ID,
                        "module_id": module_id,
                        "name": display_name,
                        "version": version,
                        "module_key": module_key,
                        "created_by_type": "CLIENT",
                    }));
                    FAKE_DB_RECORD_ID.to_string()
                }
            };
            Ok(row_id)
        }

        async fn delete_module(&self, _module_name: &str) -> Result<()> {
            self.record("delete_module")
        }

        async fn get_module_by_module_id(&self, _module_id: &str) -> Result<Option<String>> {
            self.record("get_module_by_module_id")?;
            Ok(self
                .installed_version
                .lock()
                .expect("installed_version mutex poisoned")
                .clone())
        }

        /// Resolves `name` like the db's GetModuleByName: against the
        /// module_id or the name column, oldest row first.
        async fn get_module_by_name(&self, name: &str) -> Result<Option<String>> {
            self.record("get_module_by_name")?;
            let rows = self.module_rows.lock().expect("module_rows mutex poisoned");
            Ok(rows
                .iter()
                .find(|row| row["module_id"] == name || row["name"] == name)
                .map(|row| serde_json::json!({ "module": row }).to_string()))
        }

        async fn register_triggers(
            &self,
            _module_id: &str,
            _module_key: &str,
            _module_name: &str,
            _version: &str,
            _triggers: Vec<TriggerInputJson>,
        ) -> Result<()> {
            self.record("register_triggers")
        }

        async fn register_actions(
            &self,
            _module_id: &str,
            _module_key: &str,
            _module_name: &str,
            _version: &str,
            _actions: Vec<ActionInputJson>,
        ) -> Result<()> {
            self.record("register_actions")
        }

        async fn register_widgets(
            &self,
            _module_id: &str,
            _module_key: &str,
            _module_name: &str,
            _version: &str,
            _widgets: Vec<WidgetInputJson>,
        ) -> Result<()> {
            self.record("register_widgets")
        }

        async fn register_background_tasks(
            &self,
            _module_id: &str,
            _module_key: &str,
            _module_name: &str,
            _version: &str,
            _tasks: Vec<BackgroundTaskInputJson>,
        ) -> Result<()> {
            self.record("register_background_tasks")
        }

        async fn register_module_settings(
            &self,
            _module_id: &str,
            settings: Vec<SettingInputJson>,
        ) -> Result<()> {
            self.record("register_module_settings")?;
            // Like the db: a new key takes its default, an existing one keeps
            // its value.
            let mut stored = self.settings.lock().expect("settings mutex poisoned");
            for s in settings {
                stored.entry(s.key).or_insert(s.value);
            }
            Ok(())
        }

        async fn register_assets(
            &self,
            _module_id: &str,
            _module_key: &str,
            _module_name: &str,
            _version: &str,
            _assets: Vec<AssetInputJson>,
        ) -> Result<()> {
            self.record("register_assets")
        }

        async fn delete_triggers_by_module_id(
            &self,
            _module_id: &str,
            _module_key: &str,
        ) -> Result<()> {
            self.record("delete_triggers_by_module_id")
        }

        async fn delete_actions_by_module_id(
            &self,
            _module_id: &str,
            _module_key: &str,
        ) -> Result<()> {
            self.record("delete_actions_by_module_id")
        }

        async fn delete_widgets_by_module_id(
            &self,
            _module_id: &str,
            _module_key: &str,
        ) -> Result<()> {
            self.record("delete_widgets_by_module_id")
        }

        async fn delete_background_tasks_by_module_id(
            &self,
            _module_id: &str,
            _module_key: &str,
        ) -> Result<()> {
            self.record("delete_background_tasks_by_module_id")
        }

        async fn delete_workflows_by_module(&self, _module_name: &str) -> Result<()> {
            self.record("delete_workflows_by_module")
        }

        async fn delete_commands_by_module(&self, _module_name: &str) -> Result<()> {
            self.record("delete_commands_by_module")
        }

        async fn list_commands(&self) -> Result<Vec<CommandRow>> {
            self.record("list_commands")?;
            Ok(self.other_commands.clone())
        }

        async fn apply_command_decisions(
            &self,
            _module_id: &str,
            decisions: &[CommandDecisionJson],
        ) -> Result<()> {
            self.record("apply_command_decisions")?;
            self.applied_decisions
                .lock()
                .expect("applied_decisions mutex poisoned")
                .extend_from_slice(decisions);
            Ok(())
        }

        async fn list_commands_by_module(
            &self,
            _module_name: &str,
        ) -> Result<Vec<ModuleCommandRow>> {
            self.record("list_commands_by_module")?;
            Ok(self
                .commands
                .lock()
                .expect("commands mutex poisoned")
                .clone())
        }

        async fn delete_command(&self, id: &str) -> Result<()> {
            self.record("delete_command")?;
            self.commands
                .lock()
                .expect("commands mutex poisoned")
                .retain(|row| row.id != id);
            Ok(())
        }

        async fn create_module_resource(
            &self,
            _module_id: &str,
            _resource_type: &str,
            _resource_id: &str,
            _manifest_id: &str,
            _resource_name: &str,
            _version: &str,
        ) -> Result<()> {
            self.record("create_module_resource")
        }

        async fn archive_resource_by_manifest_id(
            &self,
            _module_id: &str,
            resource_type: &str,
            manifest_id: &str,
        ) -> Result<()> {
            self.record("archive_resource_by_manifest_id")?;
            self.record_removed(resource_type, manifest_id);
            Ok(())
        }

        async fn delete_resource_by_manifest_id(
            &self,
            _module_id: &str,
            resource_type: &str,
            manifest_id: &str,
        ) -> Result<()> {
            self.record("delete_resource_by_manifest_id")?;
            self.record_removed(resource_type, manifest_id);
            Ok(())
        }

        async fn get_trigger_event_by_canonical_id(&self, _canonical_id: &str) -> Result<String> {
            self.record("get_trigger_event_by_canonical_id")?;
            Ok("fake.trigger.event".to_string())
        }

        async fn get_action_ref_by_canonical_id(
            &self,
            _canonical_id: &str,
        ) -> Result<ResolvedActionRef> {
            self.record("get_action_ref_by_canonical_id")?;
            Ok(ResolvedActionRef {
                action_type: "function".to_string(),
                function_call: Some("fake:function:fake".to_string()),
            })
        }

        async fn check_module_resource_usage(
            &self,
            _module_id: &str,
        ) -> Result<Vec<ResourceUsage>> {
            self.record("check_module_resource_usage")?;
            Ok(self.usage.clone())
        }

        async fn plan_module_removal(&self, _module_id: &str) -> Result<RemovalPlan> {
            self.record("plan_module_removal")?;
            Ok(self.removal_plan.clone())
        }

        async fn remove_module(&self, request: &RemoveModuleRequest) -> Result<()> {
            self.record("remove_module")?;
            self.removals
                .lock()
                .expect("removals mutex poisoned")
                .push(request.clone());
            Ok(())
        }

        async fn retire_module_workflow(&self, _module_id: &str, manifest_id: &str) -> Result<()> {
            self.record("retire_module_workflow")?;
            self.record_removed("workflow", manifest_id);
            Ok(())
        }

        async fn restore_module_items(&self, _module_id: &str) -> Result<()> {
            self.record("restore_module_items")
        }

        async fn complete_module_delete(
            &self,
            _module_id: &str,
            _module_name: &str,
            _status: &str,
            _error_msg: &str,
            _in_use: &[ResourceUsage],
            _request_context: Option<&RequestContext>,
        ) -> Result<()> {
            self.record("complete_module_delete")
        }

        async fn register_workflow(
            &self,
            request: woofx3::db::workflow::CreateWorkflowRequest,
        ) -> Result<()> {
            self.record("register_workflow")?;
            self.registered_workflows
                .lock()
                .expect("registered_workflows mutex poisoned")
                .push(request);
            Ok(())
        }

        async fn record_command(
            &self,
            _manifest_id: &str,
            command: &str,
            actions_json: &str,
            _module_name: &str,
            _access: CommandAccess,
        ) -> Result<()> {
            self.record("record_command")?;
            self.recorded_commands
                .lock()
                .expect("recorded_commands mutex poisoned")
                .push((command.to_string(), actions_json.to_string()));
            Ok(())
        }

        async fn register_command(
            &self,
            manifest_id: &str,
            command: &str,
            actions_json: &str,
            _module_name: &str,
            access: CommandAccess,
        ) -> Result<()> {
            self.record("register_command")?;
            self.registered_commands
                .lock()
                .expect("registered_commands mutex poisoned")
                .push((command.to_string(), actions_json.to_string()));
            self.registered_access
                .lock()
                .expect("registered_access mutex poisoned")
                .push((command.to_string(), access));
            if self.failing_command == Some(command) {
                return Err(anyhow!(
                    "FakeDbProxyClient: injected failure registering command {}",
                    command
                ));
            }
            // Mirrors the db service: a module command that already exists is
            // kept, id and all.
            let mut commands = self.commands.lock().expect("commands mutex poisoned");
            if let Some(row) = commands.iter_mut().find(|row| {
                row.manifest_id == manifest_id
                    || (row.manifest_id.is_empty() && row.command == command)
            }) {
                row.manifest_id = manifest_id.to_string();
            } else {
                commands.push(ModuleCommandRow {
                    id: format!("new-{}", command),
                    manifest_id: manifest_id.to_string(),
                    command: command.to_string(),
                });
            }
            Ok(())
        }

        async fn complete_module_install(
            &self,
            _module_id: &str,
            _module_name: &str,
            _version: &str,
            _status: &str,
            _error_msg: &str,
            _command_conflicts: &[CommandConflict],
            _request_context: Option<&RequestContext>,
        ) -> Result<()> {
            self.record("complete_module_install")
        }

        async fn fetch_module_by_name(&self, _name: &str) -> Result<Option<ModuleRecord>> {
            self.record("fetch_module_by_name")?;
            Ok(None)
        }

        async fn get_widget_entry(
            &self,
            _module_id: &str,
            _manifest_id: &str,
        ) -> Result<Option<String>> {
            self.record("get_widget_entry")?;
            Ok(None)
        }

        async fn resolve_module_version_dir(&self, _module_id: &str) -> Result<Option<String>> {
            self.record("resolve_module_version_dir")?;
            Ok(None)
        }

        async fn list_modules(&self) -> Result<Vec<ModuleRecord>> {
            self.record("list_modules")?;
            Ok(self
                .installed
                .lock()
                .expect("installed mutex poisoned")
                .clone())
        }

        async fn get_module_settings(&self, module_id: &str) -> Result<Vec<ModuleSettingJson>> {
            self.record("get_module_settings")?;
            Ok(self
                .settings
                .lock()
                .expect("settings mutex poisoned")
                .iter()
                .map(|(key, value)| ModuleSettingJson {
                    id: key.clone(),
                    module_id: module_id.to_string(),
                    key: key.clone(),
                    value: value.clone(),
                    value_type: String::new(),
                })
                .collect())
        }

        async fn set_module_setting(&self, _module_id: &str, key: &str, value: &str) -> Result<()> {
            self.record("set_module_setting")?;
            self.settings
                .lock()
                .expect("settings mutex poisoned")
                .insert(key.to_string(), value.to_string());
            Ok(())
        }

        async fn get_resource_instance(
            &self,
            canonical_id: &str,
        ) -> Result<Option<ResourceInstanceJson>> {
            self.record("get_resource_instance")?;
            Ok(self
                .instances
                .lock()
                .expect("instances mutex poisoned")
                .iter()
                .find(|i| i.canonical_id == canonical_id)
                .cloned())
        }

        async fn create_resource_instance(
            &self,
            module_name: &str,
            kind: &str,
            instance_id: &str,
            display_name: &str,
            settings_json: &str,
        ) -> Result<ResourceInstanceJson> {
            self.record("create_resource_instance")?;
            let instance =
                fake_instance(module_name, kind, instance_id, display_name, settings_json);
            let mut instances = self.instances.lock().expect("instances mutex poisoned");
            // Like the db's unique index on (module, kind, instance_id).
            if instances
                .iter()
                .any(|i| i.canonical_id == instance.canonical_id)
            {
                return Err(anyhow!(
                    "FakeDbProxyClient: {} already exists",
                    instance.canonical_id
                ));
            }
            instances.push(instance.clone());
            Ok(instance)
        }
    }

    fn fake_instance(
        module: &str,
        kind: &str,
        instance_id: &str,
        display_name: &str,
        settings_json: &str,
    ) -> ResourceInstanceJson {
        ResourceInstanceJson {
            id: format!("id-{module}-{kind}-{instance_id}"),
            module_id: module.to_string(),
            module_name: module.to_string(),
            kind: kind.to_string(),
            instance_id: instance_id.to_string(),
            display_name: display_name.to_string(),
            canonical_id: format!("{module}:{kind}:{instance_id}"),
            settings_json: settings_json.to_string(),
        }
    }

    #[tokio::test]
    async fn records_calls_in_order() {
        let client = FakeDbProxyClient::new();
        client
            .create_module(
                "",
                "mod",
                "1.0.0",
                "{}",
                "archives/mod.zip",
                &[],
                "mod:1.0.0:abc",
                "",
                "",
                InstallProvenance::User,
                None,
            )
            .await
            .expect("create_module");
        client
            .register_triggers("mod", "mod:1.0.0:abc", "Mod", "1.0.0", vec![])
            .await
            .expect("register_triggers");

        assert_eq!(client.calls(), vec!["create_module", "register_triggers"]);
    }

    #[tokio::test]
    async fn fails_only_the_configured_call() {
        let client = FakeDbProxyClient::failing_on(["register_actions"]);
        client
            .register_triggers("mod", "mod:1.0.0:abc", "Mod", "1.0.0", vec![])
            .await
            .expect("register_triggers should succeed");
        let err = client
            .register_actions("mod", "mod:1.0.0:abc", "Mod", "1.0.0", vec![])
            .await
            .expect_err("register_actions should fail");
        assert!(err.to_string().contains("register_actions"));
        assert_eq!(
            client.calls(),
            vec!["register_triggers", "register_actions"]
        );
    }
}
