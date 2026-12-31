use anyhow::{Result, anyhow};

use super::command_conflicts::{CommandConflict, CommandDecisionJson};
use super::manifest_validate::InstallProvenance;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::collections::HashMap;
use std::sync::OnceLock;
use std::time::Duration;

/// Connect limit for db-proxy calls; it is a local service, so a slow connect
/// means it is down.
const DB_PROXY_CONNECT_TIMEOUT: Duration = Duration::from_secs(5);

/// Whole-request limit, just above db-proxy's 60s server write timeout so the
/// server gives up first and the client sees its error.
const DB_PROXY_REQUEST_TIMEOUT: Duration = Duration::from_secs(65);

/// Shared, pooled HTTP client for every call barkloader makes to db-proxy.
/// `reqwest::Client` is cheap to clone (it's Arc-backed internally) but
/// expensive to construct, so one process-lifetime client is cloned at each
/// call site and keep-alive connections are reused. It carries db-proxy's
/// service token as a default header, so no call can leave it out. Set once
/// at startup by `configure_service_auth`.
static HTTP_CLIENT: OnceLock<reqwest::Client> = OnceLock::new();

/// Header in which a client names itself to db-proxy, which puts the name on its
/// query logs and request spans. Attribution, not authentication.
const CALLER_HEADER: &str = "x-woofx3-caller";

/// How barkloader names itself to db-proxy.
const CALLER_NAME: &str = "barkloader";

/// Builds the shared db-proxy client with `Authorization: Bearer <token>` and
/// the caller name on every request. Called once at startup, after the token has passed the
/// shared secret rule; a second call is an error rather than a silent swap.
pub fn configure_service_auth(token: &str) -> Result<()> {
    let token = token.trim();
    if token.is_empty() {
        return Err(anyhow!("db proxy service token is empty"));
    }
    let mut authorization = reqwest::header::HeaderValue::from_str(&format!("Bearer {token}"))
        .map_err(|e| anyhow!("db proxy service token is not a valid header value: {}", e))?;
    authorization.set_sensitive(true);
    let mut headers = reqwest::header::HeaderMap::new();
    headers.insert(reqwest::header::AUTHORIZATION, authorization);
    headers.insert(
        reqwest::header::HeaderName::from_static(CALLER_HEADER),
        reqwest::header::HeaderValue::from_static(CALLER_NAME),
    );
    let client = reqwest::Client::builder()
        .default_headers(headers)
        .connect_timeout(DB_PROXY_CONNECT_TIMEOUT)
        .timeout(DB_PROXY_REQUEST_TIMEOUT)
        .build()
        .map_err(|e| anyhow!("build db proxy client: {}", e))?;
    HTTP_CLIENT
        .set(client)
        .map_err(|_| anyhow!("db proxy service auth is already configured"))
}

/// The shared db-proxy client. Every caller that dials db-proxy goes through
/// this (or `twirp_client`), so every request carries the service token.
pub fn http_client() -> Result<reqwest::Client> {
    HTTP_CLIENT
        .get()
        .cloned()
        .ok_or_else(|| anyhow!("db proxy client used before configure_service_auth"))
}

/// A generated Twirp client for db-proxy at `base_url`, on the shared client.
pub fn twirp_client(base_url: &str) -> Result<woofx3_twirp::TwirpClient> {
    Ok(woofx3_twirp::TwirpClient::with_client(
        http_client()?,
        base_url,
    ))
}

fn parse_module_response(text: &str) -> Result<Option<ModuleRecord>> {
    let body: ModuleResponseBody =
        serde_json::from_str(text).map_err(|e| anyhow!("parse module response: {}", e))?;
    Ok(body.module)
}

/// Standard metadata that travels through service boundaries so downstream
/// services know who initiated the operation (mirrors common.RequestContext proto).
#[derive(Debug, Clone, Serialize)]
pub struct RequestContext {
    pub client_id: String,
    pub module_key: String,
}

#[derive(Debug, Serialize)]
pub struct CreateModuleFunctionJson {
    /// Stable manifest-local function id (e.g. "play_alert"). Forms
    /// the canonical id `{moduleId}:function:{manifest_id}`. Renamed
    /// from `function_name` to align with the triggers / actions
    /// `manifest_id` columns.
    pub manifest_id: String,
    /// Display name from the manifest (`functions[].name`); presentation only.
    pub name: String,
    pub file_name: String,
    pub file_key: String,
    pub entry_point: String,
    pub runtime: String,
}

/// How the UI offers a trigger or action. Matches `Offer` in
/// db/proto/v1/module_offer.proto; see `ManifestOffer`.
#[derive(Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct OfferJson {
    /// "" when the manifest declared none.
    pub category: String,
    /// `{module}:{kind}`, or "" when the manifest declared none.
    pub resource_kind: String,
    pub internal: bool,
    pub lookup: bool,
    pub also_outside_app: bool,
    pub icon: String,
    pub label: String,
}

#[derive(Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct TriggerInputJson {
    /// Open, multi-valued classification (dotted hierarchical strings, e.g.
    /// `platform.twitch.chat`). Resolved from the manifest's `taxonomy`
    /// (falling back to legacy `category`, then `type`) before reaching
    /// this DTO — see `ManifestTrigger::resolve_taxonomy`.
    pub taxonomy: Vec<String>,
    pub name: String,
    pub description: String,
    pub event: String,
    pub config_schema: String,
    /// JSON-encoded `DataShape` naming what `trigger.data` carries. "{}" when
    /// the manifest declared none — see `ManifestTrigger::emits`.
    pub emits: String,
    /// The trigger's sentence template. "" when the manifest declared none -
    /// see `ManifestTrigger::sentence`.
    pub sentence: String,
    pub offer: OfferJson,
    pub allow_variants: bool,
    /// Stable manifest-local id (e.g. "channel_subscribe"). Forms the
    /// canonical id `{moduleId}:trigger:{manifest_id}` together with the
    /// moduleId segment of the row's `created_by_ref`. Required for the
    /// dedupe/upsert key on the triggers table.
    pub manifest_id: String,
    /// The manifest `type`, `eventbus` when omitted.
    pub transport: String,
    /// Canonical id of a webhook trigger's handler function; empty for every
    /// other transport.
    pub handler: String,
}

#[derive(Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ActionInputJson {
    pub name: String,
    pub description: String,
    /// Engine action handler the row dispatches through (`function`,
    /// `alert`, `print`). Serialized as `type`; named `action_type` because
    /// `type` is a Rust keyword.
    #[serde(rename = "type")]
    pub action_type: String,
    pub call: String,
    pub params_schema: String,
    /// JSON-encoded `DataShape` naming what the function hands back. "{}" when
    /// the manifest declared none — see `ManifestAction::returns`.
    pub returns: String,
    /// The action's sentence template. "" when the manifest declared none -
    /// see `ManifestAction::sentence`.
    pub sentence: String,
    pub offer: OfferJson,
    /// Open, multi-valued classification (dotted hierarchical strings, e.g.
    /// `platform.govee`, `function.lighting`). See
    /// `TriggerInputJson::taxonomy`.
    pub taxonomy: Vec<String>,
    /// Stable manifest-local id (e.g. "play_alert"). Forms the canonical
    /// id `{moduleId}:action:{manifest_id}`. Required for the
    /// dedupe/upsert key on the actions table.
    pub manifest_id: String,
}

#[derive(Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct RegisterTriggersJson {
    /// Version-free manifest id (`manifest.id`). This is what the db-proxy
    /// stores as `created_by_ref`, so a module upgrade upserts its resources
    /// in place rather than orphaning every reference to them.
    pub module_id: String,
    pub module_key: String,
    pub module_name: String,
    pub version: String,
    pub triggers: Vec<TriggerInputJson>,
}

#[derive(Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct RegisterActionsJson {
    /// Version-free manifest id (`manifest.id`). This is what the db-proxy
    /// stores as `created_by_ref`, so a module upgrade upserts its resources
    /// in place rather than orphaning every reference to them.
    pub module_id: String,
    pub module_key: String,
    pub module_name: String,
    pub version: String,
    pub actions: Vec<ActionInputJson>,
    // Optional (MODULE, module_key) override. Both empty -> db-proxy falls
    // back to (MODULE, module_key). Both set -> non-module namespace
    // (e.g. SYSTEM:woofx3) upsert key.
    #[serde(skip_serializing_if = "String::is_empty")]
    pub created_by_type: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub created_by_ref: String,
}

#[derive(Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct DeleteByModuleIdJson {
    pub module_id: String,
    /// Composite `{id}:{version}:{hash}`. Not used for row matching — carried
    /// so the deregistration event can name the exact version being removed.
    #[serde(skip_serializing_if = "String::is_empty")]
    pub module_key: String,
}

#[derive(Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct AssetInputJson {
    /// Stable manifest-local id (e.g. "victory_sound"). Forms the
    /// canonical id `{moduleId}:asset:{manifest_id}`.
    pub manifest_id: String,
    pub name: String,
    pub description: String,
    /// Original path declared in `manifest.json`. Preserved for
    /// diagnostics and the editor's asset picker display.
    pub manifest_path: String,
    /// Repository key the engine wrote the bytes to (e.g.
    /// `modules/<moduleKey>/assets/<path>`). Resolving this to a
    /// public URL is the deployer's concern.
    pub repository_key: String,
    /// Free-form category hint: `image` | `audio` | `video` | `font`
    /// | `data`. Optional.
    #[serde(skip_serializing_if = "String::is_empty")]
    pub kind: String,
    /// Optional MIME type override declared in the manifest.
    #[serde(skip_serializing_if = "String::is_empty")]
    pub content_type: String,
}

#[derive(Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct RegisterAssetsJson {
    /// Version-free manifest id (`manifest.id`). This is what the db-proxy
    /// stores as `created_by_ref`, so a module upgrade upserts its resources
    /// in place rather than orphaning every reference to them.
    pub module_id: String,
    pub module_key: String,
    pub module_name: String,
    pub version: String,
    pub assets: Vec<AssetInputJson>,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub created_by_type: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub created_by_ref: String,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct WidgetInputJson {
    pub manifest_id: String,
    pub name: String,
    pub description: String,
    pub directory: String,
    pub alert_types: Vec<String>,
    pub settings_schema: String,
    pub surfaces: Vec<String>,
    /// Empty for an ordinary widget; see `ModuleWidget::hosts_surface`.
    pub hosts_surface: String,
    /// Open, multi-valued classification; see `ModuleWidget::taxonomy`.
    pub taxonomy: Vec<String>,
    /// The transition and effect kinds the widget plays itself; see
    /// `ModuleWidget::transitions` and `ModuleWidget::effects`.
    pub behavior_kinds: WidgetBehaviorKindsJson,
    /// Entry path relative to the widget asset root (assets-relative,
    /// matching the prefix-stripped repository keys). Empty means the
    /// consumer falls back to `index.html`.
    pub entry: String,
}

/// Kinds a widget declares, by behavior type. Matches `WidgetBehaviorKinds`
/// in db/proto/v1/module_widget.proto.
#[derive(Debug, Clone, Default, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct WidgetBehaviorKindsJson {
    pub transitions: Vec<WidgetBehaviorKindJson>,
    pub effects: Vec<WidgetBehaviorKindJson>,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct WidgetBehaviorKindJson {
    pub id: String,
    pub label: String,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct RegisterWidgetsJson {
    /// Version-free manifest id (`manifest.id`). This is what the db-proxy
    /// stores as `created_by_ref`, so a module upgrade upserts its resources
    /// in place rather than orphaning every reference to them.
    pub module_id: String,
    pub module_key: String,
    pub module_name: String,
    pub version: String,
    pub widgets: Vec<WidgetInputJson>,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub created_by_type: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub created_by_ref: String,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct BackgroundTaskInputJson {
    pub manifest_id: String,
    pub name: String,
    pub description: String,
    pub function: String,
    pub schedule: String,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct RegisterBackgroundTasksJson {
    /// Version-free manifest id (`manifest.id`). This is what the db-proxy
    /// stores as `created_by_ref`, so a module upgrade upserts its resources
    /// in place rather than orphaning every reference to them.
    pub module_id: String,
    pub module_key: String,
    pub module_name: String,
    pub version: String,
    pub tasks: Vec<BackgroundTaskInputJson>,
}

#[derive(Debug, Clone, Deserialize)]
#[serde(rename_all = "snake_case")]
pub struct BackgroundTaskJson {
    pub id: String,
    pub module_id: String,
    pub manifest_id: String,
    pub name: String,
    pub description: String,
    pub function: String,
    pub schedule: String,
}

#[derive(Debug, Clone, Deserialize)]
#[serde(rename_all = "camelCase")]
struct ListBackgroundTasksResponseJson {
    #[serde(default)]
    pub tasks: Vec<BackgroundTaskJson>,
}

/// Twirp JSON for `module.ModuleService/RegisterTriggers`.
pub async fn register_triggers(
    db_proxy_url: &str,
    module_id: &str,
    module_key: &str,
    module_name: &str,
    version: &str,
    triggers: Vec<TriggerInputJson>,
) -> Result<()> {
    let url = format!(
        "{}/twirp/module.ModuleService/RegisterTriggers",
        db_proxy_url
    );
    let body = RegisterTriggersJson {
        module_id: module_id.to_string(),
        module_key: module_key.to_string(),
        module_name: module_name.to_string(),
        version: version.to_string(),
        triggers,
    };
    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("RegisterTriggers request failed: {}", e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("RegisterTriggers failed {}: {}", status, text));
    }
    Ok(())
}

/// Twirp JSON for `module.ModuleService/RegisterActions`.
pub async fn register_actions(
    db_proxy_url: &str,
    module_id: &str,
    module_key: &str,
    module_name: &str,
    version: &str,
    actions: Vec<ActionInputJson>,
) -> Result<()> {
    register_actions_with(
        db_proxy_url,
        module_id,
        module_key,
        module_name,
        version,
        actions,
        "",
        "",
    )
    .await
}

/// Twirp JSON for `module.ModuleService/RegisterActions` with an explicit
/// (created_by_type, created_by_ref) override. When both overrides are
/// empty, the db-proxy falls back to the default (MODULE, module_key)
/// pairing — behaviorally identical to the non-`_with` variant.
#[allow(clippy::too_many_arguments)]
pub async fn register_actions_with(
    db_proxy_url: &str,
    module_id: &str,
    module_key: &str,
    module_name: &str,
    version: &str,
    actions: Vec<ActionInputJson>,
    created_by_type: &str,
    created_by_ref: &str,
) -> Result<()> {
    let url = format!(
        "{}/twirp/module.ModuleService/RegisterActions",
        db_proxy_url
    );
    let body = RegisterActionsJson {
        module_id: module_id.to_string(),
        module_key: module_key.to_string(),
        module_name: module_name.to_string(),
        version: version.to_string(),
        actions,
        created_by_type: created_by_type.to_string(),
        created_by_ref: created_by_ref.to_string(),
    };
    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("RegisterActions request failed: {}", e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("RegisterActions failed {}: {}", status, text));
    }
    Ok(())
}

/// Twirp JSON for `module.ModuleService/DeleteTriggersByModuleId`.
/// Server-side prefix match on `created_by_ref LIKE '{module_id}:%'`.
pub async fn delete_triggers_by_module_id(
    db_proxy_url: &str,
    module_id: &str,
    module_key: &str,
) -> Result<()> {
    let url = format!(
        "{}/twirp/module.ModuleService/DeleteTriggersByModuleId",
        db_proxy_url
    );
    let body = DeleteByModuleIdJson {
        module_id: module_id.to_string(),
        module_key: module_key.to_string(),
    };
    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("DeleteTriggersByModuleId request failed: {}", e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!(
            "DeleteTriggersByModuleId failed {}: {}",
            status,
            text
        ));
    }
    Ok(())
}

/// Twirp JSON for `module.ModuleService/DeleteActionsByModuleId`.
pub async fn delete_actions_by_module_id(
    db_proxy_url: &str,
    module_id: &str,
    module_key: &str,
) -> Result<()> {
    let url = format!(
        "{}/twirp/module.ModuleService/DeleteActionsByModuleId",
        db_proxy_url
    );
    let body = DeleteByModuleIdJson {
        module_id: module_id.to_string(),
        module_key: module_key.to_string(),
    };
    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("DeleteActionsByModuleId request failed: {}", e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!(
            "DeleteActionsByModuleId failed {}: {}",
            status,
            text
        ));
    }
    Ok(())
}

#[derive(Debug, Serialize)]
pub struct GetModuleByNameJson {
    pub name: String,
}

/// Runtime view of a module row returned by db-proxy (install-time metadata).
/// Twirp protojson uses proto field names (`manifest_id`, `file_key`, …) by default.
#[derive(Debug, Clone, Deserialize)]
#[serde(rename_all = "snake_case")]
pub struct ModuleFunctionRecord {
    #[serde(alias = "manifestId", default)]
    pub manifest_id: String,
    #[serde(alias = "fileName", default)]
    pub file_name: String,
    #[serde(alias = "fileKey", default)]
    pub file_key: String,
    #[serde(alias = "entryPoint", default)]
    pub entry_point: String,
    #[serde(default)]
    pub runtime: String,
    #[serde(default)]
    pub name: String,
}

#[derive(Debug, Clone, Deserialize)]
#[serde(rename_all = "snake_case")]
pub struct ModuleRecord {
    pub id: String,
    /// Manifest-local module id (e.g. twitch_platform). Sandbox registry key.
    #[serde(alias = "moduleId", default)]
    pub module_id: String,
    #[serde(alias = "moduleKey", default)]
    pub module_key: String,
    pub name: String,
    pub version: String,
    pub state: String,
    #[serde(default)]
    pub functions: Vec<ModuleFunctionRecord>,
    /// Full manifest JSON from the `modules.manifest` column. Populated at
    /// install time and returned by GetModuleByName / ListModules. Used by
    /// the registry loader to extract background task definitions.
    #[serde(alias = "manifest", default)]
    pub manifest_json: Option<String>,
}

#[derive(Debug, Deserialize)]
struct ModuleResponseBody {
    #[serde(default)]
    module: Option<ModuleRecord>,
}

#[derive(Debug, Deserialize)]
struct ListModulesResponseBody {
    #[serde(default)]
    modules: Vec<ModuleRecord>,
}

#[derive(Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct CreateCommandJson {
    pub command: String,
    pub enabled: bool,
    pub cooldown: i32,
    pub actions_json: String,
    pub priority: i32,
    pub created_by_type: String,
    pub created_by_ref: String,
    pub manifest_id: String,
    pub visibility: String,
    pub group_ids: Vec<String>,
}

/// Who may invoke a command a module registers.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum CommandAccess {
    /// Everyone in chat.
    Public,
    /// Members of these built-in groups, by name. Resolved to the groups'
    /// ids when the command is created; a name with no built-in group fails
    /// the registration rather than storing a command nobody can use.
    Groups(&'static [&'static str]),
}

#[derive(Debug, Deserialize)]
struct ListGroupsBody {
    #[serde(default)]
    groups: Vec<GroupJson>,
}

#[derive(Debug, Deserialize)]
struct GroupJson {
    id: String,
    name: String,
    #[serde(default, alias = "isBuiltIn")]
    is_built_in: bool,
}

/// The ids of the built-in groups named by `names`, in the same order.
/// Fails when any of them is missing: db seeds every built-in group at
/// start, so a missing one means the two disagree about which exist.
async fn built_in_group_ids(db_proxy_url: &str, names: &[&str]) -> Result<Vec<String>> {
    let url = format!("{}/twirp/group.GroupService/ListGroups", db_proxy_url);
    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&serde_json::json!({}))
        .send()
        .await
        .map_err(|e| anyhow!("ListGroups request failed: {}", e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("ListGroups failed {}: {}", status, text));
    }

    let text = response
        .text()
        .await
        .map_err(|e| anyhow!("read ListGroups response: {}", e))?;
    let body: ListGroupsBody =
        serde_json::from_str(&text).map_err(|e| anyhow!("parse ListGroups response: {}", e))?;
    resolve_built_in_group_ids(&body.groups, names)
}

fn resolve_built_in_group_ids(groups: &[GroupJson], names: &[&str]) -> Result<Vec<String>> {
    names
        .iter()
        .map(|name| {
            groups
                .iter()
                .find(|group| group.is_built_in && group.name == *name)
                .map(|group| group.id.clone())
                .ok_or_else(|| anyhow!("db has no built-in group named {:?}", name))
        })
        .collect()
}

/// The marketplace listing an install came from, and that listing's
/// edition. Stored on the module row because its key cannot say: the key's
/// first segment is the manifest id, which every edition of a listing shares.
/// `license_key` is the key the listing was downloaded with, when there was
/// one; the db seals it at rest.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct MarketplaceOrigin {
    pub listing_id: String,
    pub edition: i32,
    pub license_key: Option<LicenseKey>,
}

/// A marketplace license key: a credential that downloads the listing, so
/// its `Debug` form is redacted and it never reaches a log through one.
#[derive(Clone, PartialEq, Eq, Deserialize)]
#[serde(transparent)]
pub struct LicenseKey(String);

impl LicenseKey {
    pub fn new(key: String) -> Self {
        Self(key)
    }

    /// The key itself, for the one place it is sent: the db proxy.
    pub fn expose(&self) -> &str {
        &self.0
    }
}

impl std::fmt::Debug for LicenseKey {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str("LicenseKey(<redacted>)")
    }
}

/// Where an install's archive came from, recorded on the module row. An
/// install has at most one origin; one with none (a direct upload, a
/// bundled module) keeps whatever the row already records.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum InstallOrigin {
    Marketplace(MarketplaceOrigin),
    /// A module archive the user stored as an engine resource, by the
    /// resource's id.
    Upload {
        resource_id: String,
    },
}

/// `created_by_type` of a module row a bundled module installed.
pub const CREATED_BY_SYSTEM: &str = "SYSTEM";
/// `created_by_type` of a module row a client installed.
pub const CREATED_BY_CLIENT: &str = "CLIENT";
/// `created_by_type` the db gives a module row written without one.
pub const CREATED_BY_USER: &str = "USER";

/// The provenance a module row's `created_by_type` records. A value no
/// install writes is an error, so a row is never restamped as a type it
/// was not installed with.
pub fn provenance_from_created_by_type(created_by_type: &str) -> Result<InstallProvenance> {
    match created_by_type {
        CREATED_BY_SYSTEM => Ok(InstallProvenance::System),
        CREATED_BY_CLIENT | CREATED_BY_USER => Ok(InstallProvenance::User),
        other => Err(anyhow!("unknown module created_by_type {:?}", other)),
    }
}

/// Twirp JSON for `module.ModuleService/CreateModule`.
/// Returns the module ID from the created record.
///
/// `module_key` is the composite `{id}:{version}:{hash}` idempotency key
/// stored on the row — it is what the UI receives as `moduleKey` in
/// callbacks.
///
/// `client_id` is the CLIENT (UI instance) that initiated the install; it
/// is persisted as `created_by_ref` with `created_by_type = "CLIENT"` so we
/// can always trace a module back to the caller that installed it. A module
/// is owned by the client that installed it, not by another module.
///
/// `origin` is sent only when the install came from the marketplace or a
/// stored upload; without it the db keeps whatever an existing row of the
/// same name holds.
#[allow(clippy::too_many_arguments)]
pub async fn create_module(
    db_proxy_url: &str,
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
    let url = format!("{}/twirp/module.ModuleService/CreateModule", db_proxy_url);
    // A bundled module has no installing client to attribute to, and the
    // uninstall guard keys on this pair (`ResolvedModule::is_system`), so
    // provenance is what decides it rather than an absent client id.
    let (created_by_type, created_by_ref) = match provenance {
        InstallProvenance::System => (CREATED_BY_SYSTEM, module_id),
        InstallProvenance::User => (CREATED_BY_CLIENT, client_id),
    };
    let mut body = serde_json::json!({
        "name": display_name,
        "module_id": module_id,
        "version": version,
        "manifest": manifest_json,
        "archive_key": archive_key,
        "functions": functions,
        "created_by_type": created_by_type,
        "created_by_ref": created_by_ref,
        "module_key": module_key,
        "event_namespace": event_namespace,
    });
    match origin {
        Some(InstallOrigin::Marketplace(listing)) => {
            body["marketplace_listing_id"] = serde_json::json!(listing.listing_id);
            body["marketplace_edition"] = serde_json::json!(listing.edition);
            if let Some(key) = &listing.license_key {
                body["marketplace_license_key"] = serde_json::json!(key.expose());
            }
        }
        Some(InstallOrigin::Upload { resource_id }) => {
            body["upload_resource_id"] = serde_json::json!(resource_id);
        }
        None => {}
    }

    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("CreateModule request failed: {}", e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("CreateModule failed {}: {}", status, text));
    }

    let text = response.text().await.unwrap_or_default();
    let value: serde_json::Value =
        serde_json::from_str(&text).map_err(|e| anyhow!("parse CreateModule response: {}", e))?;

    let module_id = value
        .get("module")
        .and_then(|m| m.get("id"))
        .and_then(|v| v.as_str())
        .unwrap_or("")
        .to_string();

    Ok(module_id)
}

/// Twirp JSON for `command.CommandService/CreateCommand`.
pub async fn create_command(
    db_proxy_url: &str,
    manifest_id: &str,
    command: &str,
    actions_json: &str,
    module_name: &str,
    access: CommandAccess,
) -> Result<()> {
    let url = format!(
        "{}/twirp/command.CommandService/CreateCommand",
        db_proxy_url
    );
    let (visibility, group_ids) = match access {
        CommandAccess::Public => ("public", Vec::new()),
        CommandAccess::Groups(names) => {
            ("restricted", built_in_group_ids(db_proxy_url, names).await?)
        }
    };
    let body = CreateCommandJson {
        command: command.to_string(),
        enabled: true,
        cooldown: 0,
        actions_json: actions_json.to_string(),
        priority: 0,
        created_by_type: "MODULE".to_string(),
        created_by_ref: module_name.to_string(),
        manifest_id: manifest_id.to_string(),
        visibility: visibility.to_string(),
        group_ids,
    };

    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("CreateCommand request failed: {}", e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("CreateCommand failed {}: {}", status, text));
    }

    Ok(())
}

/// A command as `ListCommands` answers it, as far as an install needs it.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub struct CommandRow {
    pub id: String,
    pub command: String,
    #[serde(default)]
    pub created_by_type: String,
    #[serde(default)]
    pub created_by_ref: String,
    /// Empty for a row registered before manifest ids were recorded.
    #[serde(default)]
    pub manifest_id: String,
    #[serde(default)]
    pub additions: Vec<CommandAdditionRow>,
}

/// A module's command whose steps were added to the command it is listed on.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub struct CommandAdditionRow {
    pub module_id: String,
    pub manifest_id: String,
}

#[derive(Deserialize)]
struct ListCommandsBody {
    #[serde(default)]
    commands: Vec<CommandRow>,
}

/// Every command the engine has, disabled ones included.
pub async fn list_commands(db_proxy_url: &str) -> Result<Vec<CommandRow>> {
    let url = format!("{}/twirp/command.CommandService/ListCommands", db_proxy_url);
    let response = http_client()?
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&serde_json::json!({ "include_disabled": true }))
        .send()
        .await
        .map_err(|e| anyhow!("ListCommands request failed: {}", e))?;

    let status = response.status();
    let text = response
        .text()
        .await
        .map_err(|e| anyhow!("read ListCommands response: {}", e))?;
    if !status.is_success() {
        return Err(anyhow!("ListCommands failed {}: {}", status, text));
    }
    let body: ListCommandsBody =
        serde_json::from_str(&text).map_err(|e| anyhow!("parse ListCommands response: {}", e))?;
    Ok(body.commands)
}

/// One command a module registered, as far as install bookkeeping needs it.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ModuleCommandRow {
    pub id: String,
    /// Empty for a row registered before manifest ids were recorded.
    pub manifest_id: String,
    pub command: String,
}

/// Every command registered by `module_name`. Module commands are
/// instance-global; they are matched on `(created_by_type, created_by_ref)`.
pub async fn list_commands_by_module(
    db_proxy_url: &str,
    module_name: &str,
) -> Result<Vec<ModuleCommandRow>> {
    let rows = list_commands(db_proxy_url).await?;
    Ok(rows
        .into_iter()
        .filter(|row| row.created_by_type == "MODULE" && row.created_by_ref == module_name)
        .map(|row| ModuleCommandRow {
            id: row.id,
            manifest_id: row.manifest_id,
            command: row.command,
        })
        .collect())
}

/// Twirp JSON for `command.CommandService/ApplyCommandDecisions`. The db
/// applies every decision or none.
pub async fn apply_command_decisions(
    db_proxy_url: &str,
    module_id: &str,
    decisions: &[CommandDecisionJson],
) -> Result<()> {
    let url = format!(
        "{}/twirp/command.CommandService/ApplyCommandDecisions",
        db_proxy_url
    );
    let response = http_client()?
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&serde_json::json!({ "module_id": module_id, "decisions": decisions }))
        .send()
        .await
        .map_err(|e| anyhow!("ApplyCommandDecisions request failed: {}", e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("ApplyCommandDecisions failed {}: {}", status, text));
    }
    Ok(())
}

/// Twirp JSON for `command.CommandService/DeleteCommand`.
pub async fn delete_command(db_proxy_url: &str, id: &str) -> Result<()> {
    let delete_url = format!(
        "{}/twirp/command.CommandService/DeleteCommand",
        db_proxy_url
    );
    let response = http_client()?
        .post(&delete_url)
        .header("Content-Type", "application/json")
        .json(&serde_json::json!({ "id": id }))
        .send()
        .await
        .map_err(|e| anyhow!("DeleteCommand request failed for {}: {}", id, e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!(
            "DeleteCommand failed for {} {}: {}",
            id,
            status,
            text
        ));
    }
    Ok(())
}

/// Deletes every command registered by `module_name`.
pub async fn delete_commands_by_module(db_proxy_url: &str, module_name: &str) -> Result<()> {
    for row in list_commands_by_module(db_proxy_url, module_name).await? {
        delete_command(db_proxy_url, &row.id).await?;
    }
    Ok(())
}

/// Twirp JSON for finding workflows by module and deleting them.
/// Deletes the module's workflow with this manifest-local id. A workflow already
/// gone is success, so an upgrade run twice converges.
pub async fn delete_module_workflow(
    db_proxy_url: &str,
    module_name: &str,
    manifest_id: &str,
) -> Result<()> {
    let client = http_client()?;
    let list_url = format!(
        "{}/twirp/workflow.WorkflowService/ListWorkflows",
        db_proxy_url
    );
    let response = client
        .post(&list_url)
        .header("Content-Type", "application/json")
        .json(&serde_json::json!({}))
        .send()
        .await
        .map_err(|e| anyhow!("ListWorkflows request failed: {}", e))?;
    let status = response.status();
    if !status.is_success() {
        return Err(anyhow!("ListWorkflows failed: {}", status));
    }
    let listed: serde_json::Value = response
        .json()
        .await
        .map_err(|e| anyhow!("ListWorkflows returned unreadable JSON: {}", e))?;

    let text_of = |wf: &serde_json::Value, key: &str| {
        wf.get(key)
            .and_then(|v| v.as_str())
            .unwrap_or_default()
            .to_string()
    };
    let found = listed
        .get("workflows")
        .and_then(|w| w.as_array())
        .into_iter()
        .flatten()
        .find(|wf| {
            text_of(wf, "created_by_type") == "MODULE"
                && text_of(wf, "created_by_ref") == module_name
                && text_of(wf, "manifest_id") == manifest_id
        });
    let Some(workflow) = found else {
        return Ok(());
    };

    let id = text_of(workflow, "id");
    let delete_url = format!(
        "{}/twirp/workflow.WorkflowService/DeleteWorkflow",
        db_proxy_url
    );
    let response = client
        .post(&delete_url)
        .header("Content-Type", "application/json")
        .json(&serde_json::json!({ "id": id }))
        .send()
        .await
        .map_err(|e| anyhow!("DeleteWorkflow request failed for {}: {}", id, e))?;
    let status = response.status();
    if !status.is_success() {
        return Err(anyhow!("DeleteWorkflow failed for {}: {}", id, status));
    }
    Ok(())
}

pub async fn delete_workflows_by_module(db_proxy_url: &str, module_name: &str) -> Result<()> {
    let list_url = format!(
        "{}/twirp/workflow.WorkflowService/ListWorkflows",
        db_proxy_url
    );
    let body = serde_json::json!({});

    let client = http_client()?;
    let response = client
        .post(&list_url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("ListWorkflows request failed: {}", e))?;

    if !response.status().is_success() {
        return Ok(());
    }

    let text = response.text().await.unwrap_or_default();
    let value: serde_json::Value = match serde_json::from_str(&text) {
        Ok(v) => v,
        Err(_) => return Ok(()),
    };

    let workflows = value.get("workflows").and_then(|w| w.as_array());

    if let Some(wflows) = workflows {
        for wf in wflows {
            let created_by_type = wf
                .get("created_by_type")
                .and_then(|v| v.as_str())
                .unwrap_or("");
            let created_by_ref = wf
                .get("created_by_ref")
                .and_then(|v| v.as_str())
                .unwrap_or("");
            if created_by_type != "MODULE" || created_by_ref != module_name {
                continue;
            }
            let id = match wf.get("id").and_then(|v| v.as_str()) {
                Some(id) => id,
                None => continue,
            };

            let delete_url = format!(
                "{}/twirp/workflow.WorkflowService/DeleteWorkflow",
                db_proxy_url
            );
            let delete_body = serde_json::json!({ "id": id });
            let delete_response = client
                .post(&delete_url)
                .header("Content-Type", "application/json")
                .json(&delete_body)
                .send()
                .await
                .map_err(|e| anyhow!("DeleteWorkflow request failed for {}: {}", id, e))?;

            if !delete_response.status().is_success() {
                let status = delete_response.status();
                let text = delete_response.text().await.unwrap_or_default();
                return Err(anyhow!(
                    "DeleteWorkflow failed for {} {}: {}",
                    id,
                    status,
                    text
                ));
            }
        }
    }

    Ok(())
}

/// Twirp JSON for `module.ModuleService/CreateModuleResource`.
pub async fn create_module_resource(
    db_proxy_url: &str,
    module_id: &str,
    resource_type: &str,
    resource_id: &str,
    manifest_id: &str,
    resource_name: &str,
    version: &str,
) -> Result<()> {
    let url = format!(
        "{}/twirp/module.ModuleService/CreateModuleResource",
        db_proxy_url
    );
    let body = serde_json::json!({
        "module_id": module_id,
        "resource_type": resource_type,
        "resource_id": resource_id,
        "manifest_id": manifest_id,
        "resource_name": resource_name,
        "version": version,
    });

    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("CreateModuleResource request failed: {}", e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("CreateModuleResource failed {}: {}", status, text));
    }

    Ok(())
}

/// Twirp JSON for `module.ModuleService/DeleteModuleResources`.
pub async fn delete_module_resources(db_proxy_url: &str, module_id: &str) -> Result<()> {
    let url = format!(
        "{}/twirp/module.ModuleService/DeleteModuleResources",
        db_proxy_url
    );
    let body = serde_json::json!({
        "module_id": module_id,
    });

    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("DeleteModuleResources request failed: {}", e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("DeleteModuleResources failed {}: {}", status, text));
    }

    Ok(())
}

/// Twirp JSON for `module.ModuleService/DeleteResourceByManifestId`.
///
/// Selective single-resource hard delete used by the diff-based upgrade
/// path in `module_install.rs`, for the one resource kind where that's
/// safe on removal: nothing resolves a background task by canonical id
/// at runtime the way workflows resolve triggers/actions/functions, so
/// there's no existing reference that would break. `resource_type` must
/// be "background_task" — `module_id` is the stable manifest module id,
/// matching `DeleteByModuleIdRequest`.
pub async fn delete_resource_by_manifest_id(
    db_proxy_url: &str,
    module_id: &str,
    resource_type: &str,
    manifest_id: &str,
) -> Result<()> {
    let url = format!(
        "{}/twirp/module.ModuleService/DeleteResourceByManifestId",
        db_proxy_url
    );
    let body = serde_json::json!({
        "module_id": module_id,
        "resource_type": resource_type,
        "manifest_id": manifest_id,
    });

    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("DeleteResourceByManifestId request failed: {}", e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!(
            "DeleteResourceByManifestId failed {}: {}",
            status,
            text
        ));
    }

    Ok(())
}

/// Twirp JSON for `module.ModuleService/ArchiveResourceByManifestId`.
///
/// Selective single-resource archive (soft delete) used by the
/// diff-based upgrade path in `module_install.rs`: when a resource id
/// present in the previously installed manifest is absent from the
/// newly installed one, this archives just that resource instead of
/// deleting it or nuking everything the module owns. Archived rows stay
/// resolvable by canonical id (a workflow/command that already
/// references one keeps working) but are excluded from catalog listings
/// going forward. `resource_type` is one of "trigger", "action",
/// "widget", "function" — `module_id` is the stable manifest module id,
/// matching `DeleteByModuleIdRequest`.
pub async fn archive_resource_by_manifest_id(
    db_proxy_url: &str,
    module_id: &str,
    resource_type: &str,
    manifest_id: &str,
) -> Result<()> {
    let url = format!(
        "{}/twirp/module.ModuleService/ArchiveResourceByManifestId",
        db_proxy_url
    );
    let body = serde_json::json!({
        "module_id": module_id,
        "resource_type": resource_type,
        "manifest_id": manifest_id,
    });

    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("ArchiveResourceByManifestId request failed: {}", e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!(
            "ArchiveResourceByManifestId failed {}: {}",
            status,
            text
        ));
    }

    Ok(())
}

/// A single external reference to a module resource, mirrored from the
/// CheckModuleResourceUsage RPC response.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct UsageRef {
    #[serde(default)]
    pub source_type: String,
    #[serde(default, alias = "source_id")]
    pub source_id: String,
    #[serde(default)]
    pub source_name: String,
    #[serde(default)]
    pub context: String,
}

/// Grouping of every external reference to a single target resource.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ResourceUsage {
    #[serde(default)]
    pub resource_id: String,
    #[serde(default)]
    pub resource_type: String,
    #[serde(default)]
    pub resource_name: String,
    #[serde(default)]
    pub used_by: Vec<UsageRef>,
}

/// Twirp JSON for `module.ModuleService/CheckModuleResourceUsage`.
pub async fn check_module_resource_usage(
    db_proxy_url: &str,
    module_id: &str,
) -> Result<Vec<ResourceUsage>> {
    let url = format!(
        "{}/twirp/module.ModuleService/CheckModuleResourceUsage",
        db_proxy_url
    );
    let body = serde_json::json!({
        "module_id": module_id,
    });

    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("CheckModuleResourceUsage request failed: {}", e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!(
            "CheckModuleResourceUsage failed {}: {}",
            status,
            text
        ));
    }

    let text = response.text().await.unwrap_or_default();
    let value: serde_json::Value = serde_json::from_str(&text)
        .map_err(|e| anyhow!("parse CheckModuleResourceUsage response: {}", e))?;

    let in_use = value
        .get("in_use")
        .cloned()
        .unwrap_or(serde_json::Value::Array(vec![]));
    let list: Vec<ResourceUsage> =
        serde_json::from_value(in_use).map_err(|e| anyhow!("parse in_use array: {}", e))?;
    Ok(list)
}

/// Twirp JSON for `module.ModuleService/CompleteModuleDelete`.
pub async fn complete_module_delete(
    db_proxy_url: &str,
    module_id: &str,
    module_name: &str,
    status: &str,
    error_msg: &str,
    in_use: &[ResourceUsage],
    request_context: Option<&RequestContext>,
) -> Result<()> {
    let url = format!(
        "{}/twirp/module.ModuleService/CompleteModuleDelete",
        db_proxy_url
    );
    let mut body = serde_json::json!({
        "module_id": module_id,
        "module_name": module_name,
        "status": status,
        "error": error_msg,
        "in_use_resources": in_use,
    });
    if let Some(ctx) = request_context {
        body["request_context"] = serde_json::json!({
            "client_id": ctx.client_id,
            "module_key": ctx.module_key,
        });
    }

    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("CompleteModuleDelete request failed: {}", e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("CompleteModuleDelete failed {}: {}", status, text));
    }
    Ok(())
}

/// Twirp JSON for `module.ModuleService/DeleteModule`. Removes the module
/// row itself; functions cascade via FK, but triggers/actions/workflows/
/// commands and on-disk assets must be cleaned up before this is called.
pub async fn delete_module(db_proxy_url: &str, module_name: &str) -> Result<()> {
    let url = format!("{}/twirp/module.ModuleService/DeleteModule", db_proxy_url);
    let body = serde_json::json!({ "name": module_name });

    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("DeleteModule request failed: {}", e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("DeleteModule failed {}: {}", status, text));
    }
    Ok(())
}

/// Twirp JSON for `module.ModuleService/CompleteModuleInstall`.
/// `status` should be "completed" or "failed". `error_msg` is included for failures.
#[allow(clippy::too_many_arguments)]
pub async fn complete_module_install(
    db_proxy_url: &str,
    module_id: &str,
    module_name: &str,
    version: &str,
    status: &str,
    error_msg: &str,
    command_conflicts: &[CommandConflict],
    request_context: Option<&RequestContext>,
) -> Result<()> {
    let url = format!(
        "{}/twirp/module.ModuleService/CompleteModuleInstall",
        db_proxy_url
    );
    let mut body = serde_json::json!({
        "module_id": module_id,
        "module_name": module_name,
        "version": version,
        "status": status,
        "error": error_msg,
        "command_conflicts": command_conflicts,
    });
    if let Some(ctx) = request_context {
        body["request_context"] = serde_json::json!({
            "client_id": ctx.client_id,
            "module_key": ctx.module_key,
        });
    }

    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("CompleteModuleInstall request failed: {}", e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("CompleteModuleInstall failed {}: {}", status, text));
    }

    Ok(())
}

/// Twirp JSON for `module.ModuleService/GetModuleByName`.
#[allow(dead_code)]
/// Resolve a cross-module trigger reference. Returns the trigger row's
/// `event` field (the NATS subject the engine must subscribe to when a
/// workflow names this trigger via `$ref`). Used by the install path
/// when a bundled workflow's `trigger` is a canonical id pointing at
/// another module.
pub async fn get_trigger_event_by_canonical_id(
    db_proxy_url: &str,
    canonical_id: &str,
) -> Result<String> {
    let url = format!(
        "{}/twirp/module.ModuleService/GetTriggerByCanonicalId",
        db_proxy_url
    );
    let body = serde_json::json!({ "canonical_id": canonical_id });
    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("GetTriggerByCanonicalId request failed: {}", e))?;
    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!(
            "GetTriggerByCanonicalId({canonical_id}) failed {}: {}",
            status,
            text
        ));
    }
    let value: serde_json::Value = response
        .json()
        .await
        .map_err(|e| anyhow!("parse GetTriggerByCanonicalId response: {}", e))?;
    value
        .get("trigger")
        .and_then(|t| t.get("event"))
        .and_then(|e| e.as_str())
        .map(str::to_owned)
        .ok_or_else(|| {
            anyhow!("GetTriggerByCanonicalId({canonical_id}) response missing trigger.event")
        })
}

/// Resolved cross-module action: the engine handler the action
/// dispatches to (`type` column), and the canonical function id when
/// `type == "function"` (the `call` column). For non-function
/// handlers (e.g. `alert`) `function_call` is `None`.
pub struct ResolvedActionRef {
    pub action_type: String,
    pub function_call: Option<String>,
}

/// Resolve a cross-module action reference. Reads the action row's
/// `type` (engine handler) and `call` (canonical function id, when
/// type is `function`). Used by the install path when a bundled
/// workflow step references an action from another module.
pub async fn get_action_ref_by_canonical_id(
    db_proxy_url: &str,
    canonical_id: &str,
) -> Result<ResolvedActionRef> {
    let url = format!(
        "{}/twirp/module.ModuleService/GetActionByCanonicalId",
        db_proxy_url
    );
    let body = serde_json::json!({ "canonical_id": canonical_id });
    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("GetActionByCanonicalId request failed: {}", e))?;
    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!(
            "GetActionByCanonicalId({canonical_id}) failed {}: {}",
            status,
            text
        ));
    }
    let value: serde_json::Value = response
        .json()
        .await
        .map_err(|e| anyhow!("parse GetActionByCanonicalId response: {}", e))?;
    let action = value.get("action").ok_or_else(|| {
        anyhow!("GetActionByCanonicalId({canonical_id}) response missing `action`")
    })?;
    // `type` defaults to "function" when absent — covers older db
    // rows that predate the type column.
    let action_type = action
        .get("type")
        .and_then(|t| t.as_str())
        .filter(|s| !s.is_empty())
        .unwrap_or("function")
        .to_string();
    let call = action
        .get("call")
        .and_then(|c| c.as_str())
        .filter(|s| !s.is_empty())
        .map(str::to_owned);
    let function_call = if action_type == "function" {
        Some(call.ok_or_else(|| {
            anyhow!("action {canonical_id} has type=function but `call` is empty")
        })?)
    } else {
        None
    };
    Ok(ResolvedActionRef {
        action_type,
        function_call,
    })
}

pub async fn fetch_module_by_name(db_proxy_url: &str, name: &str) -> Result<Option<ModuleRecord>> {
    let text = fetch_module_by_name_raw(db_proxy_url, name).await?;
    let Some(text) = text else {
        return Ok(None);
    };
    parse_module_response(&text)
}

/// Raw Twirp JSON body for callers that only need a few fields.
pub async fn get_module_by_name(db_proxy_url: &str, name: &str) -> Result<Option<String>> {
    fetch_module_by_name_raw(db_proxy_url, name).await
}

async fn fetch_module_by_name_raw(db_proxy_url: &str, name: &str) -> Result<Option<String>> {
    let url = format!(
        "{}/twirp/module.ModuleService/GetModuleByName",
        db_proxy_url
    );
    let body = GetModuleByNameJson {
        name: name.to_string(),
    };

    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("GetModuleByName request failed: {}", e))?;

    if response.status() == 404 {
        return Ok(None);
    }

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("GetModuleByName failed {}: {}", status, text));
    }

    let text = response.text().await.unwrap_or_default();
    Ok(Some(text))
}

/// Look up a module by its stable manifest module id (manifest.json
/// `id`) rather than its display `name` — the two commonly differ (e.g.
/// id `twitch_platform`, name `"Twitch Platform"`), so `get_module_by_name`
/// cannot be used to find "the currently installed version of this
/// manifest" during an upgrade. Returns `Ok(None)` on 404 (fresh install,
/// nothing previously installed).
pub async fn get_module_by_module_id(
    db_proxy_url: &str,
    module_id: &str,
) -> Result<Option<String>> {
    let url = format!(
        "{}/twirp/module.ModuleService/GetModuleByModuleId",
        db_proxy_url
    );
    let body = serde_json::json!({ "module_id": module_id });

    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("GetModuleByModuleId request failed: {}", e))?;

    if response.status() == 404 {
        return Ok(None);
    }

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("GetModuleByModuleId failed {}: {}", status, text));
    }

    let text = response.text().await.unwrap_or_default();
    Ok(Some(text))
}

/// The installed module row for a manifest-local module id, or `Ok(None)`
/// when nothing is installed under it. `Ok(None)` is "not installed", not a
/// transport error — the reconciler needs to tell those apart.
pub async fn get_module_record_by_module_id(
    db_proxy_url: &str,
    module_id: &str,
) -> Result<Option<ModuleRecord>> {
    let Some(body) = get_module_by_module_id(db_proxy_url, module_id).await? else {
        return Ok(None);
    };
    let parsed: ModuleResponseBody = serde_json::from_str(&body)
        .map_err(|e| anyhow!("parse GetModuleByModuleId response: {}", e))?;
    Ok(parsed.module)
}

/// Resolve a stable manifest module id (e.g. "spotify") to its current
/// version-scoped storage directory — the trailing hash segment of the
/// composite `module_key` (`{id}:{version}:{hash}`), same derivation
/// `run_install` uses when writing files (see `module_install.rs`).
/// `Ok(None)` means the module id has no installed row (never resolved
/// to a version directory, not a transport error).
pub async fn resolve_module_version_dir(
    db_proxy_url: &str,
    module_id: &str,
) -> Result<Option<String>> {
    let Some(module) = get_module_record_by_module_id(db_proxy_url, module_id).await? else {
        return Ok(None);
    };
    let version_dir = module
        .module_key
        .rsplit(':')
        .next()
        .filter(|s| !s.is_empty())
        .unwrap_or(&module.module_key)
        .to_string();
    Ok(Some(version_dir))
}

/// Look up a registered widget's entry document path by canonical id
/// (`{module_id}:widget:{manifest_id}`). Falls back to "index.html"
/// when the row exists but has no explicit `entry` (same fallback
/// convention as the widget catalog everywhere else). `Ok(None)` means
/// no widget is registered under that canonical id.
pub async fn get_widget_entry(
    db_proxy_url: &str,
    module_id: &str,
    manifest_id: &str,
) -> Result<Option<String>> {
    #[derive(Debug, Deserialize)]
    struct WidgetRecord {
        #[serde(default)]
        entry: String,
    }
    #[derive(Debug, Deserialize)]
    struct WidgetResponseBody {
        #[serde(default)]
        widget: Option<WidgetRecord>,
    }

    let canonical_id = format!("{module_id}:widget:{manifest_id}");
    let url = format!(
        "{}/twirp/module.ModuleService/GetWidgetByCanonicalId",
        db_proxy_url
    );
    let body = serde_json::json!({ "canonical_id": canonical_id });

    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("GetWidgetByCanonicalId request failed: {}", e))?;

    if response.status() == 404 {
        return Ok(None);
    }
    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!(
            "GetWidgetByCanonicalId failed {}: {}",
            status,
            text
        ));
    }

    let text = response.text().await.unwrap_or_default();
    let parsed: WidgetResponseBody = serde_json::from_str(&text)
        .map_err(|e| anyhow!("parse GetWidgetByCanonicalId response: {}", e))?;
    let Some(widget) = parsed.widget else {
        return Ok(None);
    };
    Ok(Some(if widget.entry.is_empty() {
        "index.html".to_string()
    } else {
        widget.entry
    }))
}

pub async fn list_modules(db_proxy_url: &str, state: Option<&str>) -> Result<Vec<ModuleRecord>> {
    let url = format!("{}/twirp/module.ModuleService/ListModules", db_proxy_url);
    let body = serde_json::json!({
        "state": state.unwrap_or(""),
    });

    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("ListModules request failed: {}", e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("ListModules failed {}: {}", status, text));
    }

    let text = response.text().await.unwrap_or_default();
    let body: ListModulesResponseBody =
        serde_json::from_str(&text).map_err(|e| anyhow!("parse ListModules response: {}", e))?;
    Ok(body.modules)
}

/// Twirp JSON for `module.ModuleService/RegisterWidgets`. Mirrors
/// `register_triggers` / `register_actions` — idempotent upsert keyed on
/// (created_by_type, created_by_ref, manifest_id) in the `widgets` table.
pub async fn register_widgets(
    db_proxy_url: &str,
    module_id: &str,
    module_key: &str,
    module_name: &str,
    version: &str,
    widgets: Vec<WidgetInputJson>,
) -> Result<()> {
    let url = format!(
        "{}/twirp/module.ModuleService/RegisterWidgets",
        db_proxy_url
    );
    let body = RegisterWidgetsJson {
        module_id: module_id.to_string(),
        module_key: module_key.to_string(),
        module_name: module_name.to_string(),
        version: version.to_string(),
        widgets,
        created_by_type: String::new(),
        created_by_ref: String::new(),
    };
    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("RegisterWidgets request failed: {}", e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("RegisterWidgets failed {}: {}", status, text));
    }
    Ok(())
}

/// Twirp JSON for `module.ModuleService/DeleteWidgetsByModuleId`.
pub async fn delete_widgets_by_module_id(
    db_proxy_url: &str,
    module_id: &str,
    module_key: &str,
) -> Result<()> {
    let url = format!(
        "{}/twirp/module.ModuleService/DeleteWidgetsByModuleId",
        db_proxy_url
    );
    let body = DeleteByModuleIdJson {
        module_id: module_id.to_string(),
        module_key: module_key.to_string(),
    };
    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("DeleteWidgetsByModuleId request failed: {}", e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!(
            "DeleteWidgetsByModuleId failed {}: {}",
            status,
            text
        ));
    }
    Ok(())
}

/// Twirp JSON for `module.ModuleService/RegisterAssets`. Mirrors
/// `register_actions` — idempotent upsert keyed on
/// (created_by_type, created_by_ref, manifest_id) on the server side.
pub async fn register_assets(
    db_proxy_url: &str,
    module_id: &str,
    module_key: &str,
    module_name: &str,
    version: &str,
    assets: Vec<AssetInputJson>,
) -> Result<()> {
    let url = format!("{}/twirp/module.ModuleService/RegisterAssets", db_proxy_url);
    let body = RegisterAssetsJson {
        module_id: module_id.to_string(),
        module_key: module_key.to_string(),
        module_name: module_name.to_string(),
        version: version.to_string(),
        assets,
        created_by_type: String::new(),
        created_by_ref: String::new(),
    };
    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("RegisterAssets request failed: {}", e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("RegisterAssets failed {}: {}", status, text));
    }
    Ok(())
}

// -----------------------------------------------------------------------
// Resource-instance lifecycle.
//
// The runtime-instance kind system (see `module_resource_instance.proto`).
// Modules call these from sandbox host primitives (`ctx.resources.*`)
// when their commands create or delete instances of declared kinds. The
// engine learns identity (canonical id, owning module); semantics live in
// the calling module.
// -----------------------------------------------------------------------

/// Brief view of a resource instance returned by list/get RPCs. Mirrors
/// the proto `ModuleResourceInstance` message but only deserializes the
/// fields the sandbox actually needs (canonical_id and the parts that
/// reconstruct it). Extra fields on the wire are ignored.
#[allow(dead_code)]
#[derive(Debug, Clone, Deserialize)]
pub struct ResourceInstanceJson {
    pub id: String,
    pub module_id: String,
    pub module_name: String,
    pub kind: String,
    pub instance_id: String,
    pub display_name: String,
    pub canonical_id: String,
    /// The instance's settings as a JSON object string; "{}" when none.
    #[serde(default)]
    pub settings_json: String,
}

#[derive(Debug, Deserialize)]
struct ResourceInstanceResponseJson {
    instance: Option<ResourceInstanceJson>,
}

#[derive(Debug, Deserialize)]
struct ListResourceInstancesResponseJson {
    #[serde(default)]
    instances: Vec<ResourceInstanceJson>,
}

/// Twirp JSON for `module.ModuleService/CreateResourceInstance`. Returns
/// the persisted row including its derived canonical id, which callers
/// typically use as the storage key for the instance's value.
///
/// Pass either `module_id` (UUID, when known) or `module_name` (manifest
/// id, when known) — server resolves whichever is non-empty. Sandbox
/// callers (`ctx.resources.create`) typically only know the manifest id;
/// install-time callers usually have the UUID. Pass empty strings for
/// the unused argument.
#[allow(clippy::too_many_arguments)]
pub async fn create_resource_instance(
    db_proxy_url: &str,
    module_id: &str,
    module_name: &str,
    kind: &str,
    instance_id: &str,
    display_name: &str,
    settings_json: &str,
    request_context: Option<&RequestContext>,
) -> Result<ResourceInstanceJson> {
    let url = format!(
        "{}/twirp/module.ModuleService/CreateResourceInstance",
        db_proxy_url
    );
    let body = serde_json::json!({
        "module_id": module_id,
        "module_name": module_name,
        "kind": kind,
        "instance_id": instance_id,
        "display_name": display_name,
        "settings_json": settings_json,
        "request_context": request_context,
    });
    let response = http_client()?
        .clone()
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("CreateResourceInstance request failed: {}", e))?;
    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!(
            "CreateResourceInstance failed {}: {}",
            status,
            text
        ));
    }
    let parsed: ResourceInstanceResponseJson = response
        .json()
        .await
        .map_err(|e| anyhow!("parse CreateResourceInstance response: {}", e))?;
    parsed
        .instance
        .ok_or_else(|| anyhow!("CreateResourceInstance returned no instance"))
}

/// Twirp JSON for `module.ModuleService/DeleteResourceInstance`. Idempotent
/// from the caller's perspective — a NotFound from the server is surfaced
/// as a normal error since a missing instance usually indicates a bug in
/// the calling code.
pub async fn delete_resource_instance(
    db_proxy_url: &str,
    canonical_id: &str,
    request_context: Option<&RequestContext>,
) -> Result<()> {
    let url = format!(
        "{}/twirp/module.ModuleService/DeleteResourceInstance",
        db_proxy_url
    );
    let body = serde_json::json!({
        "canonical_id": canonical_id,
        "request_context": request_context,
    });
    let response = http_client()?
        .clone()
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("DeleteResourceInstance request failed: {}", e))?;
    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!(
            "DeleteResourceInstance failed {}: {}",
            status,
            text
        ));
    }
    Ok(())
}

/// Twirp JSON for `module.ModuleService/GetResourceInstance`. `None` when no
/// instance has the id, which is an answer rather than a failure: a workflow
/// can name an instance that was deleted after it was configured.
pub async fn get_resource_instance(
    db_proxy_url: &str,
    canonical_id: &str,
) -> Result<Option<ResourceInstanceJson>> {
    let url = format!(
        "{}/twirp/module.ModuleService/GetResourceInstance",
        db_proxy_url
    );
    let body = serde_json::json!({ "canonical_id": canonical_id });
    let response = http_client()?
        .clone()
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("GetResourceInstance request failed: {}", e))?;
    if response.status() == reqwest::StatusCode::NOT_FOUND {
        return Ok(None);
    }
    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("GetResourceInstance failed {}: {}", status, text));
    }
    let parsed: ResourceInstanceResponseJson = response
        .json()
        .await
        .map_err(|e| anyhow!("parse GetResourceInstance response: {}", e))?;
    Ok(parsed.instance)
}

#[derive(Debug, Deserialize)]
pub struct CompareAndSetResourceInstanceSettingResponseJson {
    #[serde(default)]
    pub swapped: bool,
    /// JSON text of the setting after the call; empty when the instance does
    /// not hold the key.
    #[serde(default)]
    pub current_json: String,
}

/// Twirp JSON for `module.ModuleService/CompareAndSetResourceInstanceSetting`.
/// `module_name` is the invoking module's manifest id; db-proxy refuses the
/// write unless that module owns the instance. `expected_json` of `null`
/// matches a key the instance does not hold.
pub async fn compare_and_set_resource_instance_setting(
    db_proxy_url: &str,
    module_name: &str,
    canonical_id: &str,
    key: &str,
    expected_json: &str,
    value_json: &str,
    request_context: Option<&RequestContext>,
) -> Result<CompareAndSetResourceInstanceSettingResponseJson> {
    let url = format!(
        "{}/twirp/module.ModuleService/CompareAndSetResourceInstanceSetting",
        db_proxy_url
    );
    let body = serde_json::json!({
        "canonical_id": canonical_id,
        "module_name": module_name,
        "key": key,
        "expected_json": expected_json,
        "value_json": value_json,
        "request_context": request_context,
    });
    let response = http_client()?
        .clone()
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("CompareAndSetResourceInstanceSetting request failed: {}", e))?;
    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!(
            "CompareAndSetResourceInstanceSetting failed {}: {}",
            status,
            text
        ));
    }
    response
        .json()
        .await
        .map_err(|e| anyhow!("parse CompareAndSetResourceInstanceSetting response: {}", e))
}

/// Twirp JSON for `stream_session.StreamSessionService/EnsureCurrentStreamSession`,
/// read for whether a segment is open, which is what "the stream is live" means.
/// The session itself is always present, so ensuring it changes nothing in practice.
pub async fn is_stream_live(db_proxy_url: &str) -> Result<bool> {
    #[derive(serde::Deserialize)]
    struct StreamSessionState {
        // Twirp JSON leaves out a proto3 field at its default.
        #[serde(default)]
        is_segment_open: bool,
    }
    let url = format!(
        "{}/twirp/stream_session.StreamSessionService/EnsureCurrentStreamSession",
        db_proxy_url
    );
    let response = http_client()?
        .clone()
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&serde_json::json!({}))
        .send()
        .await
        .map_err(|e| anyhow!("EnsureCurrentStreamSession request failed: {}", e))?;
    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!(
            "EnsureCurrentStreamSession failed {}: {}",
            status,
            text
        ));
    }
    let state: StreamSessionState = response
        .json()
        .await
        .map_err(|e| anyhow!("parse EnsureCurrentStreamSession response: {}", e))?;
    Ok(state.is_segment_open)
}

/// Twirp JSON for `module.ModuleService/ListResourceInstancesByKind`.
/// Returns every instance of the kind across every installed module — the
/// flat list the UI picker for `resource_ref(kind=...)` ConfigField
/// values consumes.
pub async fn list_resource_instances_by_kind(
    db_proxy_url: &str,
    kind: &str,
) -> Result<Vec<ResourceInstanceJson>> {
    let url = format!(
        "{}/twirp/module.ModuleService/ListResourceInstancesByKind",
        db_proxy_url
    );
    let body = serde_json::json!({ "kind": kind });
    let response = http_client()?
        .clone()
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("ListResourceInstancesByKind request failed: {}", e))?;
    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!(
            "ListResourceInstancesByKind failed {}: {}",
            status,
            text
        ));
    }
    let parsed: ListResourceInstancesResponseJson = response
        .json()
        .await
        .map_err(|e| anyhow!("parse ListResourceInstancesByKind response: {}", e))?;
    Ok(parsed.instances)
}

/// Twirp JSON for `module.ModuleService/ListResourceInstancesByModule`.
/// Used at uninstall time to surface or cascade-delete the instances a
/// module owns.
pub async fn list_resource_instances_by_module(
    db_proxy_url: &str,
    module_id: &str,
) -> Result<Vec<ResourceInstanceJson>> {
    let url = format!(
        "{}/twirp/module.ModuleService/ListResourceInstancesByModule",
        db_proxy_url
    );
    let body = serde_json::json!({ "module_id": module_id });
    let response = http_client()?
        .clone()
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("ListResourceInstancesByModule request failed: {}", e))?;
    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!(
            "ListResourceInstancesByModule failed {}: {}",
            status,
            text
        ));
    }
    let parsed: ListResourceInstancesResponseJson = response
        .json()
        .await
        .map_err(|e| anyhow!("parse ListResourceInstancesByModule response: {}", e))?;
    Ok(parsed.instances)
}

// -----------------------------------------------------------------------
// Module storage (`ctx.storage.*`).
//
// Backs the CtxStorage sandbox host surface: a persistent KV store addressed
// by (namespace, key), where the namespace is the owning module's manifest id,
// so two modules using one key never share a value.
// `value` here is always the JSON-encoded form of whatever the module stored;
// encoding/decoding to/from serde_json::Value happens in the
// HttpStorageClient bridge, not here.
// -----------------------------------------------------------------------

#[derive(Debug, Clone, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct StorageItemJson {
    #[serde(default)]
    pub value: String,
}

#[derive(Debug, Deserialize)]
#[serde(rename_all = "camelCase")]
struct GetStorageResponseJson {
    #[serde(default)]
    item: Option<StorageItemJson>,
}

/// Where a stored value lives, and how it is kept.
pub struct StorageAddress<'a> {
    pub namespace: &'a str,
    pub key: &'a str,
}

async fn post_storage(db_proxy_url: &str, method: &str, body: Value) -> Result<reqwest::Response> {
    let url = format!("{}/twirp/storage.StorageService/{}", db_proxy_url, method);
    let response = http_client()?
        .clone()
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("Storage {} request failed: {}", method, e))?;

    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("Storage {} failed {}: {}", method, status, text));
    }
    Ok(response)
}

/// Twirp JSON for `storage.StorageService/Get`.
pub async fn storage_get(
    db_proxy_url: &str,
    address: &StorageAddress<'_>,
) -> Result<Option<StorageItemJson>> {
    let body = serde_json::json!({
        "key": address.key,
        "namespace": address.namespace,
    });
    let parsed: GetStorageResponseJson = post_storage(db_proxy_url, "Get", body)
        .await?
        .json()
        .await
        .map_err(|e| anyhow!("parse Storage Get response: {}", e))?;
    Ok(parsed.item)
}

/// Twirp JSON for `storage.StorageService/Set`.
pub async fn storage_set(
    db_proxy_url: &str,
    address: &StorageAddress<'_>,
    value: &str,
    clear_on_session_end: bool,
) -> Result<()> {
    let body = serde_json::json!({
        "item": {
            "key": address.key,
            "namespace": address.namespace,
            "value": value,
            "clear_on_session_end": clear_on_session_end,
        }
    });
    post_storage(db_proxy_url, "Set", body).await?;
    Ok(())
}

#[derive(Debug, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct CompareAndSetResponseJson {
    #[serde(default)]
    pub swapped: bool,
    #[serde(default)]
    pub current: Option<StorageItemJson>,
}

/// Twirp JSON for `storage.StorageService/CompareAndSet`. `expected` is the
/// JSON-encoded value the key must hold for the write to happen, or `None` to
/// write only when the key holds nothing.
pub async fn storage_compare_and_set(
    db_proxy_url: &str,
    address: &StorageAddress<'_>,
    expected: Option<&str>,
    value: &str,
    clear_on_session_end: bool,
) -> Result<CompareAndSetResponseJson> {
    let body = serde_json::json!({
        "item": {
            "key": address.key,
            "namespace": address.namespace,
            "value": value,
            "clear_on_session_end": clear_on_session_end,
        },
        "expected_value": expected.unwrap_or_default(),
        "expect_absent": expected.is_none(),
    });
    post_storage(db_proxy_url, "CompareAndSet", body)
        .await?
        .json()
        .await
        .map_err(|e| anyhow!("parse Storage CompareAndSet response: {}", e))
}

pub async fn register_background_tasks(
    db_proxy_url: &str,
    module_id: &str,
    module_key: &str,
    module_name: &str,
    version: &str,
    tasks: Vec<BackgroundTaskInputJson>,
) -> Result<()> {
    let url = format!(
        "{}/twirp/module.ModuleService/RegisterBackgroundTasks",
        db_proxy_url
    );
    let body = RegisterBackgroundTasksJson {
        module_id: module_id.to_string(),
        module_key: module_key.to_string(),
        module_name: module_name.to_string(),
        version: version.to_string(),
        tasks,
    };
    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("RegisterBackgroundTasks request failed: {}", e))?;
    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!(
            "RegisterBackgroundTasks failed {}: {}",
            status,
            text
        ));
    }
    Ok(())
}

pub async fn list_background_tasks(db_proxy_url: &str) -> Result<Vec<BackgroundTaskJson>> {
    let url = format!(
        "{}/twirp/module.ModuleService/ListBackgroundTasks",
        db_proxy_url
    );
    let body = serde_json::json!({ "createdByType": "", "createdByRef": "" });
    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("ListBackgroundTasks request failed: {}", e))?;
    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("ListBackgroundTasks failed {}: {}", status, text));
    }
    let parsed: ListBackgroundTasksResponseJson = response
        .json()
        .await
        .map_err(|e| anyhow!("parse ListBackgroundTasks response: {}", e))?;
    Ok(parsed.tasks)
}

pub async fn delete_background_tasks_by_module_id(
    db_proxy_url: &str,
    module_id: &str,
    module_key: &str,
) -> Result<()> {
    let url = format!(
        "{}/twirp/module.ModuleService/DeleteBackgroundTasksByModuleId",
        db_proxy_url
    );
    let body = DeleteByModuleIdJson {
        module_id: module_id.to_string(),
        module_key: module_key.to_string(),
    };
    let client = http_client()?;
    let response = client
        .post(&url)
        .header("Content-Type", "application/json")
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("DeleteBackgroundTasksByModuleId request failed: {}", e))?;
    if !response.status().is_success() {
        let status = response.status();
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!(
            "DeleteBackgroundTasksByModuleId failed {}: {}",
            status,
            text
        ));
    }
    Ok(())
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub struct ModuleSettingJson {
    pub id: String,
    pub module_id: String,
    pub key: String,
    pub value: String,
    pub value_type: String,
}

#[derive(Debug, Clone, Serialize)]
pub struct SettingInputJson {
    pub key: String,
    pub value: String,
    pub value_type: String,
}

#[derive(Debug, Clone, Serialize)]
struct RegisterModuleSettingsBody {
    module_id: String,
    settings: Vec<SettingInputJson>,
}

#[derive(Debug, Clone, Deserialize)]
#[serde(rename_all = "snake_case")]
struct ListModuleSettingsResponse {
    settings: Vec<ModuleSettingJson>,
}

pub async fn register_module_settings(
    url: &str,
    module_id: &str,
    settings: Vec<SettingInputJson>,
) -> Result<()> {
    let body = RegisterModuleSettingsBody {
        module_id: module_id.to_string(),
        settings,
    };
    let endpoint = format!(
        "{}/twirp/module_setting.ModuleSettingService/RegisterModuleSettings",
        url
    );
    let client = http_client()?;
    let response = client
        .post(&endpoint)
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("register_module_settings request: {}", e))?;
    if !response.status().is_success() {
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("register_module_settings failed: {}", text));
    }
    Ok(())
}

pub async fn get_module_settings(url: &str, module_id: &str) -> Result<Vec<ModuleSettingJson>> {
    let body = serde_json::json!({ "module_id": module_id });
    let endpoint = format!(
        "{}/twirp/module_setting.ModuleSettingService/ListModuleSettings",
        url
    );
    let client = http_client()?;
    let response = client
        .post(&endpoint)
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("get_module_settings request: {}", e))?;
    if !response.status().is_success() {
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("get_module_settings failed: {}", text));
    }
    let resp: ListModuleSettingsResponse = response
        .json()
        .await
        .map_err(|e| anyhow!("parse ListModuleSettings response: {}", e))?;
    Ok(resp.settings)
}

#[derive(Debug, Deserialize)]
struct GetModuleSecretValuesResponse {
    #[serde(default)]
    values: HashMap<String, String>,
}

/// Opened `secret` settings for one module, by key. Only the sandbox's
/// settings client calls this, for the owning module's own invocations.
pub async fn get_module_secret_values(
    url: &str,
    module_id: &str,
) -> Result<HashMap<String, String>> {
    let body = serde_json::json!({ "module_id": module_id });
    let endpoint = format!(
        "{}/twirp/module_setting.ModuleSettingService/GetModuleSecretValues",
        url
    );
    let client = http_client()?;
    let response = client
        .post(&endpoint)
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("get_module_secret_values request: {}", e))?;
    if !response.status().is_success() {
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("get_module_secret_values failed: {}", text));
    }
    let resp: GetModuleSecretValuesResponse = response
        .json()
        .await
        .map_err(|e| anyhow!("parse GetModuleSecretValues response: {}", e))?;
    Ok(resp.values)
}

#[derive(Debug, Clone, Serialize)]
struct SetModuleSettingBody {
    module_id: String,
    key: String,
    value: String,
    value_type: String,
}

/// Sets a single module setting value, e.g. from a sandboxed function's
/// `ctx.module.setSetting(key, value)`. `value_type` is re-derived from the
/// setting's current stored type (defaulting to "string" if no row exists
/// yet) — callers can change `value` but not `valueType`, the same rule the
/// Node engine's `updateModuleSetting` RPC applies. Does not require the key
/// to have been registered via `register_module_settings` first.
/// Writes a module setting the engine keeps for itself, such as the tokens
/// `ctx.oauth` holds (`lib_sandbox::oauth`). Written as `secret`, so db-proxy
/// seals it at rest and the settings API reports only whether it is set; a
/// row that already exists keeps its type, which for these keys is `secret`
/// from the first write because module code and manifests cannot create them.
pub async fn set_secret_module_setting(
    url: &str,
    module_id: &str,
    key: &str,
    value: &str,
) -> Result<()> {
    let body = SetModuleSettingBody {
        module_id: module_id.to_string(),
        key: key.to_string(),
        value: value.to_string(),
        value_type: "secret".to_string(),
    };
    let endpoint = format!(
        "{}/twirp/module_setting.ModuleSettingService/SetModuleSetting",
        url
    );
    let response = http_client()?
        .clone()
        .post(&endpoint)
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("set_secret_module_setting request: {}", e))?;
    if !response.status().is_success() {
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("set_secret_module_setting failed: {}", text));
    }
    Ok(())
}

#[derive(Debug, Deserialize)]
pub struct CompareAndSetModuleSettingResponseJson {
    #[serde(default)]
    pub swapped: bool,
    #[serde(default)]
    pub current: Option<ModuleSettingJson>,
}

/// Writes `value` only while the setting's stored text is exactly
/// `expected`, in one statement on db-proxy. `current` is the row after the
/// call, `None` when the module has no such setting.
pub async fn compare_and_set_module_setting(
    url: &str,
    module_id: &str,
    key: &str,
    expected: &str,
    value: &str,
) -> Result<CompareAndSetModuleSettingResponseJson> {
    let body = serde_json::json!({
        "module_id": module_id,
        "key": key,
        "expected_value": expected,
        "value": value,
    });
    let endpoint = format!(
        "{}/twirp/module_setting.ModuleSettingService/CompareAndSetModuleSetting",
        url
    );
    let response = http_client()?
        .clone()
        .post(&endpoint)
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("compare_and_set_module_setting request: {}", e))?;
    if !response.status().is_success() {
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("compare_and_set_module_setting failed: {}", text));
    }
    response
        .json()
        .await
        .map_err(|e| anyhow!("parse CompareAndSetModuleSetting response: {}", e))
}

pub async fn set_module_setting(url: &str, module_id: &str, key: &str, value: &str) -> Result<()> {
    let existing = get_module_settings(url, module_id)
        .await
        .unwrap_or_default();
    let value_type = existing
        .iter()
        .find(|s| s.key == key)
        .map(|s| s.value_type.clone())
        .unwrap_or_else(|| "string".to_string());

    let body = SetModuleSettingBody {
        module_id: module_id.to_string(),
        key: key.to_string(),
        value: value.to_string(),
        value_type,
    };
    let endpoint = format!(
        "{}/twirp/module_setting.ModuleSettingService/SetModuleSetting",
        url
    );
    let client = http_client()?;
    let response = client
        .post(&endpoint)
        .json(&body)
        .send()
        .await
        .map_err(|e| anyhow!("set_module_setting request: {}", e))?;
    if !response.status().is_success() {
        let text = response.text().await.unwrap_or_default();
        return Err(anyhow!("set_module_setting failed: {}", text));
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn group(id: &str, name: &str, is_built_in: bool) -> GroupJson {
        GroupJson {
            id: id.to_string(),
            name: name.to_string(),
            is_built_in,
        }
    }

    #[test]
    fn resolves_built_in_groups_by_name_in_order() {
        let groups = [
            group("g-mod", "moderator", true),
            group("g-fake-broadcaster", "broadcaster", false),
            group("g-broadcaster", "broadcaster", true),
        ];
        let ids = resolve_built_in_group_ids(&groups, &["broadcaster", "moderator"])
            .expect("both groups exist");
        assert_eq!(ids, vec!["g-broadcaster", "g-mod"]);
    }

    #[test]
    fn a_missing_built_in_group_fails_the_lookup() {
        let groups = [group("g-custom", "vip", false)];
        let err = resolve_built_in_group_ids(&groups, &["vip"]).expect_err("vip is not built in");
        assert!(err.to_string().contains("vip"), "{err}");
    }

    #[test]
    fn reads_a_twirp_group_list() {
        let body: ListGroupsBody = serde_json::from_str(
            r#"{"status":{"code":"OK"},"groups":[{"id":"g1","name":"moderator","description":"","is_built_in":true}]}"#,
        )
        .expect("parse");
        assert_eq!(
            resolve_built_in_group_ids(&body.groups, &["moderator"]).expect("found"),
            vec!["g1"]
        );
    }
}
