//! Module removal. db-proxy decides what is touched and writes it all in one
//! transaction (`module_removal.proto`). Files cannot be part of that, so the
//! copies kept items need are made before it and the module's own files are
//! deleted after it: a removal that fails at any point loses nothing.

use anyhow::{Result, anyhow};
use lib_repository::Repository;
use lib_sandbox::ModuleRegistry;
use tracing::{error, warn};

use super::db_proxy::{self, ResourceUsage, UsageRef};
use super::db_proxy_client::ModuleDbProxy;
use super::module_install::record_installed_content;
use super::module_removal::{
    RemovalAction, RemovalAnswers, RemovalDecision, RemovalItem, RemovalPlan, RemoveModuleRequest,
    copy_files,
};
use super::theme::{self, InstalledModule};

#[derive(Debug)]
pub enum DeleteError {
    /// One or more resources owned by the module are referenced externally.
    InUse(Vec<ResourceUsage>),
    /// The module ships with the engine. Not retryable and not a function of
    /// what currently references it - see `run_delete_resolved`.
    SystemModule,
    /// Any other failure while executing a step.
    Other(anyhow::Error),
}

impl From<anyhow::Error> for DeleteError {
    fn from(e: anyhow::Error) -> Self {
        DeleteError::Other(e)
    }
}

impl std::fmt::Display for DeleteError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            DeleteError::InUse(list) => write!(
                f,
                "{} resource(s) still in use by external references",
                list.len()
            ),
            DeleteError::SystemModule => write!(
                f,
                "system module cannot be uninstalled: it ships with the engine"
            ),
            DeleteError::Other(e) => write!(f, "{}", e),
        }
    }
}

impl std::error::Error for DeleteError {}

/// Identity for a module we have looked up, returned by `resolve_module`.
/// Callers use this to populate the `RequestContext` before any work that
/// could fail, so the completion callback always carries the module_key.
#[derive(Debug, Clone)]
pub struct ResolvedModule {
    pub module_id: String,
    pub module_key: String,
    /// Install provenance from the module row. `SYSTEM` marks a module that
    /// ships with the engine and may not be uninstalled.
    pub created_by_type: String,
    /// First segment of `module_key` ({id}:{version}:{hash}) — the manifest
    /// id used as `created_by_ref` on child resources (triggers, actions,
    /// commands, workflows) at install time.
    pub manifest_id: String,
}

impl ResolvedModule {
    /// Whether this module ships with the engine.
    ///
    /// Matches the `SYSTEM` value the db-proxy writes on the module row;
    /// compared case-insensitively so a differently-cased row cannot smuggle
    /// a system module past the guard.
    pub fn is_system(&self) -> bool {
        self.created_by_type.eq_ignore_ascii_case("SYSTEM")
    }
}

/// Extract the manifest id (first segment) from a composite module_key of
/// the form `{id}:{version}:{hash}`. Falls back to the whole key if it is
/// not colon-delimited (legacy rows written before the composite format).
pub fn manifest_id_from_module_key(module_key: &str) -> String {
    match module_key.split_once(':') {
        Some((id, _)) if !id.is_empty() => id.to_string(),
        _ => module_key.to_string(),
    }
}

/// Look up a module by name and return its id + module_key.
///
/// Returns `Ok(None)` when the module does not exist — deletion callers
/// should treat that as the desired end state (idempotent delete) rather
/// than an error. `Err` is reserved for genuine resolution failures
/// (malformed response, network error, empty id on an existing row).
///
/// Separated from the delete pipeline so the caller can set
/// `request_context.module_key` before running the usage check or executing
/// the plan — both of which can fail and still need the key in their
/// webhook callback.
pub async fn resolve_module(
    db_proxy: &dyn ModuleDbProxy,
    module_name: &str,
) -> Result<Option<ResolvedModule>> {
    let resolved = db_proxy.get_module_by_name(module_name).await?;
    let Some(body) = resolved else {
        return Ok(None);
    };

    let value: serde_json::Value =
        serde_json::from_str(&body).map_err(|e| anyhow!("parse module response: {}", e))?;

    let module_id = value
        .get("module")
        .and_then(|m| m.get("id"))
        .and_then(|v| v.as_str())
        .unwrap_or("")
        .to_string();
    let module_key = value
        .get("module")
        .and_then(|m| m.get("module_key"))
        .and_then(|v| v.as_str())
        .unwrap_or(module_name)
        .to_string();

    if module_id.is_empty() {
        return Err(anyhow!("module {} resolved but id is empty", module_name));
    }

    let created_by_type = value
        .get("module")
        .and_then(|m| m.get("created_by_type"))
        .and_then(|v| v.as_str())
        .unwrap_or("")
        .to_string();

    let manifest_id = manifest_id_from_module_key(&module_key);
    Ok(Some(ResolvedModule {
        module_id,
        module_key,
        manifest_id,
        created_by_type,
    }))
}

/// What removing a module would do. Changes nothing the streamer sees.
pub async fn plan_removal<R: Repository>(
    resolved: &ResolvedModule,
    module_name: &str,
    db_proxy: &dyn ModuleDbProxy,
    repository: &R,
) -> Result<RemovalPlan, DeleteError> {
    // Before anything is read: a fresh engine has nothing that uses the
    // built-in module, exactly when losing it does the most damage.
    if resolved.is_system() {
        return Err(DeleteError::SystemModule);
    }
    record_installed_content(db_proxy, &resolved.manifest_id, module_name, repository).await?;
    let mut plan = db_proxy.plan_module_removal(&resolved.manifest_id).await?;

    let installed: Vec<InstalledModule> = db_proxy
        .list_modules()
        .await?
        .into_iter()
        .filter_map(InstalledModule::from_record)
        .collect();
    for (module_id, _) in theme::dependents_of(&installed, &resolved.manifest_id) {
        if !plan.used_by_modules.contains(&module_id) {
            plan.used_by_modules.push(module_id);
        }
    }
    Ok(plan)
}

/// Removes a module whose identity has been resolved, which callers do first
/// so that any error here is reported with the module's key.
///
/// Without `answers`, as a dashboard that cannot ask sends it, a module that
/// something outside it uses is refused, and what the streamer edited is kept.
pub async fn run_delete_resolved<R: Repository>(
    resolved: &ResolvedModule,
    module_name: &str,
    answers: Option<RemovalAnswers>,
    db_proxy: &dyn ModuleDbProxy,
    repository: &R,
    registry: &ModuleRegistry,
) -> Result<(), DeleteError> {
    let plan = plan_removal(resolved, module_name, db_proxy, repository).await?;
    let mut in_use = match answers {
        Some(_) => Vec::new(),
        None => {
            db_proxy
                .check_module_resource_usage(&resolved.module_id)
                .await?
        }
    };
    if !plan.used_by_modules.is_empty() {
        in_use.push(dependents_to_usage(&resolved.manifest_id, &plan));
    }
    if !in_use.is_empty() {
        return Err(DeleteError::InUse(in_use));
    }
    let answers = answers.unwrap_or_else(|| RemovalAnswers {
        decisions: plan.items.iter().map(keep).collect(),
        delete_saved_data: false,
    });

    let mut file_keys = Vec::new();
    for item in &plan.items {
        let kept = answers.decisions.iter().any(|decision| {
            decision.item_type == item.item_type
                && decision.id == item.id
                && decision.action != RemovalAction::Remove
        });
        if kept {
            file_keys.extend_from_slice(&item.file_keys);
        }
    }
    let files = copy_files(repository, &file_keys).await?;
    let removal = db_proxy
        .remove_module(&RemoveModuleRequest {
            module_id: resolved.manifest_id.clone(),
            decisions: answers.decisions,
            files,
            delete_saved_data: answers.delete_saved_data,
        })
        .await;
    if let Err(e) = removal {
        // The answer can be lost after the module is gone. What of it still
        // runs has to stop then, and no second try would get this far.
        if !matches!(db_proxy.get_module_by_name(module_name).await, Ok(None)) {
            return Err(e.into());
        }
        warn!("module {module_name} was removed, but the answer was lost: {e}");
    }

    if let Err(e) = registry.unregister_module(&resolved.manifest_id) {
        // Not fatal: a module that never loaded is not registered.
        warn!("unregister_module({}): {}", resolved.manifest_id, e);
    }
    // The module is gone from here on. Files that stay behind cost space and
    // nothing else, so they do not turn the removal into a failure.
    if let Err(e) = delete_files(resolved, &plan.shown_file_keys, repository).await {
        error!("files of the removed module {module_name} stayed: {e}");
    }
    Ok(())
}

/// Deletes the files of every version of a module, all but the ones in `shown`.
async fn delete_files<R: Repository>(
    resolved: &ResolvedModule,
    shown: &[String],
    repository: &R,
) -> Result<()> {
    // The slash keeps `timer` from matching the files of `timerpro`.
    let root = format!("modules/{}/", resolved.manifest_id);
    let mut files = vec![format!("archives/{}.zip", resolved.module_key)];
    let mut failed = Vec::new();
    if shown.is_empty() {
        if let Err(e) = repository.delete_prefix(&root).await {
            failed.push(format!("{root}: {e}"));
        }
    } else {
        let stored = repository
            .list_prefix(&root)
            .await
            .map_err(|e| anyhow!("list {root}: {e}"))?;
        files.extend(stored.into_iter().filter(|key| !shown.contains(key)));
    }
    for key in files {
        if let Err(e) = repository.delete_file(&key).await {
            failed.push(format!("{key}: {e}"));
        }
    }
    if !failed.is_empty() {
        return Err(anyhow!("delete {}", failed.join("; ")));
    }
    Ok(())
}

fn keep(item: &RemovalItem) -> RemovalDecision {
    RemovalDecision {
        item_type: item.item_type,
        id: item.id.clone(),
        action: RemovalAction::Keep,
    }
}

/// The modules that need this one, as an in-use entry. `resource_type` is
/// `"module"` because the whole module is what they need.
fn dependents_to_usage(manifest_id: &str, plan: &RemovalPlan) -> ResourceUsage {
    ResourceUsage {
        resource_id: String::new(),
        resource_type: "module".to_string(),
        resource_name: manifest_id.to_string(),
        used_by: plan
            .used_by_modules
            .iter()
            .map(|module_id| UsageRef {
                source_type: "module".to_string(),
                source_id: module_id.clone(),
                source_name: module_id.clone(),
                context: String::new(),
            })
            .collect(),
    }
}

/// Send the completion callback. Wraps `complete_module_delete` so routes do
/// not need to know the Twirp details.
pub async fn notify_delete(
    db_proxy: &dyn ModuleDbProxy,
    module_id: &str,
    module_name: &str,
    status: &str,
    error: &str,
    in_use: &[ResourceUsage],
    request_context: Option<&db_proxy::RequestContext>,
) {
    if let Err(e) = db_proxy
        .complete_module_delete(
            module_id,
            module_name,
            status,
            error,
            in_use,
            request_context,
        )
        .await
    {
        warn!(
            "CompleteModuleDelete failed for {}/{}: {}",
            module_name, status, e
        );
    }
}

#[cfg(test)]
mod tests {
    use super::super::db_proxy_client::FakeDbProxyClient;
    use super::*;
    use lib_repository::{FileRepository, FileRepositoryConfig};
    use serde_json::json;

    const HORN: &str = "modules/hype/abc123/assets/horn.mp3";
    const GAUGE: &str = "modules/hype/abc123/assets/gauge.png";
    const OLD: &str = "modules/hype/old/main.lua";
    const OTHER: &str = "modules/hypertrain/abc123/main.lua";
    const ARCHIVE: &str = "archives/hype:1.0.0:abc123.zip";

    struct Fixture {
        dir: tempfile::TempDir,
        repository: FileRepository,
        registry: ModuleRegistry,
        module: ResolvedModule,
    }

    impl Fixture {
        fn new() -> Self {
            let dir = tempfile::tempdir().expect("tempdir");
            for key in [HORN, GAUGE, OLD, OTHER, ARCHIVE] {
                let path = dir.path().join(key);
                std::fs::create_dir_all(path.parent().expect("parent")).expect("create dir");
                std::fs::write(path, "file").expect("write file");
            }
            Self {
                repository: FileRepository::new(FileRepositoryConfig {
                    destination: dir.path().to_path_buf(),
                }),
                dir,
                registry: ModuleRegistry::new(),
                module: ResolvedModule {
                    module_id: "hype-record".to_string(),
                    module_key: "hype:1.0.0:abc123".to_string(),
                    manifest_id: "hype".to_string(),
                    created_by_type: "USER".to_string(),
                },
            }
        }

        fn has(&self, key: &str) -> bool {
            self.dir.path().join(key).exists()
        }

        async fn remove(
            &self,
            db_proxy: &FakeDbProxyClient,
            answers: Option<serde_json::Value>,
        ) -> Result<(), DeleteError> {
            let answers = answers.map(|a| serde_json::from_value(a).expect("answers"));
            run_delete_resolved(
                &self.module,
                "Hype Board",
                answers,
                db_proxy,
                &self.repository,
                &self.registry,
            )
            .await
        }
    }

    /// A plan with one item that plays the module's horn.
    fn plan_with_item() -> RemovalPlan {
        serde_json::from_value(json!({
            "items": [{
                "type": "MODULE_ITEM_TYPE_WORKFLOW", "id": "w1", "name": "Raid", "from_module": false,
                "uses_trigger": false, "module_steps": 0, "total_steps": 1, "module_widgets": 0,
                "can_keep_without_steps": false, "file_keys": [HORN],
            }],
            "untouched": 0, "overlays": [], "instances": [], "has_saved_values": false,
            "used_by_modules": [], "shown_file_keys": [],
        }))
        .expect("plan")
    }

    #[test]
    fn test_is_system_ignores_case() {
        for (created_by_type, want) in [
            ("SYSTEM", true),
            ("System", true),
            ("USER", false),
            ("", false),
        ] {
            let module = ResolvedModule {
                created_by_type: created_by_type.to_string(),
                ..Fixture::new().module
            };
            assert_eq!(module.is_system(), want, "{created_by_type:?}");
        }
    }

    #[tokio::test]
    async fn test_remove_refuses_the_built_in_module_before_reading_anything() {
        let mut fixture = Fixture::new();
        fixture.module.created_by_type = "SYSTEM".to_string();
        let db_proxy = FakeDbProxyClient::new();
        let err = fixture.remove(&db_proxy, None).await.expect_err("refused");
        assert!(matches!(err, DeleteError::SystemModule), "got {err:?}");
        assert!(db_proxy.calls().is_empty(), "{:?}", db_proxy.calls());
    }

    #[tokio::test]
    async fn test_remove_deletes_every_version_and_no_other_module() {
        let fixture = Fixture::new();
        let db_proxy = FakeDbProxyClient::new();
        fixture.remove(&db_proxy, None).await.expect("removed");
        assert_eq!(db_proxy.removals().len(), 1);
        for (key, left) in [(HORN, false), (OLD, false), (ARCHIVE, false), (OTHER, true)] {
            assert_eq!(fixture.has(key), left, "{key}");
        }
    }

    #[tokio::test]
    async fn test_remove_leaves_a_file_an_overlay_shows() {
        let fixture = Fixture::new();
        let db_proxy = FakeDbProxyClient::new().with_removal_plan(RemovalPlan {
            shown_file_keys: vec![GAUGE.to_string()],
            ..RemovalPlan::default()
        });
        fixture.remove(&db_proxy, None).await.expect("removed");
        assert!(fixture.has(GAUGE) && !fixture.has(HORN) && !fixture.has(OLD));
    }

    #[tokio::test]
    async fn test_remove_unasked_is_refused_for_what_outside_items_use() {
        let fixture = Fixture::new();
        let used: ResourceUsage = serde_json::from_value(json!({
            "resource_type": "trigger",
            "resource_name": "hype:trigger:full",
            "used_by": [{ "source_type": "workflow", "source_id": "w1", "context": "trigger" }],
        }))
        .expect("usage");
        let db_proxy = FakeDbProxyClient::new().with_usage(vec![used]);
        let err = fixture.remove(&db_proxy, None).await.expect_err("refused");
        let DeleteError::InUse(usage) = err else {
            panic!("got {err:?}");
        };
        assert_eq!(usage[0].used_by[0].context, "trigger");
        assert!(db_proxy.removals().is_empty() && fixture.has(HORN));
    }

    #[tokio::test]
    async fn test_remove_unasked_keeps_what_the_streamer_edited() {
        let fixture = Fixture::new();
        let db_proxy = FakeDbProxyClient::new().with_removal_plan(plan_with_item());
        fixture.remove(&db_proxy, None).await.expect("removed");
        let removal = &db_proxy.removals()[0];
        assert_eq!(removal.decisions[0].action, RemovalAction::Keep);
        assert_eq!(removal.files.len(), 1);
    }

    #[tokio::test]
    async fn test_remove_copies_the_files_of_what_is_kept() {
        for (action, copied) in [("keep", 1), ("remove", 0)] {
            let fixture = Fixture::new();
            let db_proxy = FakeDbProxyClient::new().with_removal_plan(plan_with_item());
            let answers =
                json!({ "decisions": [{ "type": "workflow", "id": "w1", "action": action }] });
            fixture
                .remove(&db_proxy, Some(answers))
                .await
                .expect("removed");
            let removal = &db_proxy.removals()[0];
            assert_eq!(removal.files.len(), copied, "{action}");
            assert!(!removal.delete_saved_data);
            for file in &removal.files {
                assert_eq!(
                    (file.kind, file.content_type.as_str(), file.size),
                    ("audio", "audio/mpeg", 4)
                );
                assert!(fixture.has(&file.repository_key), "{}", file.repository_key);
            }
        }
    }

    #[tokio::test]
    async fn test_remove_that_the_db_refuses_deletes_no_file() {
        let fixture = Fixture::new();
        let db_proxy = FakeDbProxyClient::failing_on(["remove_module"])
            .with_module_row(json!({ "module_id": "hype", "name": "Hype Board" }));
        let err = fixture
            .remove(&db_proxy, Some(json!({ "decisions": [] })))
            .await
            .expect_err("fails");
        assert!(matches!(err, DeleteError::Other(_)), "got {err:?}");
        assert!(fixture.has(HORN) && fixture.has(ARCHIVE));
    }

    #[tokio::test]
    async fn test_remove_finishes_when_the_answer_is_lost() {
        let fixture = Fixture::new();
        let db_proxy = FakeDbProxyClient::failing_on(["remove_module"]);
        fixture.remove(&db_proxy, None).await.expect("removed");
        assert!(!fixture.has(HORN) && !fixture.has(ARCHIVE));
    }

    #[tokio::test]
    async fn test_remove_refuses_a_module_another_one_requires() {
        let fixture = Fixture::new();
        let pack: db_proxy::ModuleRecord = serde_json::from_value(json!({
            "id": "row-2",
            "module_id": "neonpack",
            "module_key": "neonpack:1.0.0:def5678",
            "name": "Neon Pack",
            "version": "1.0.0",
            "state": "active",
            "manifest": r#"{"id":"neonpack","name":"Neon Pack","requires":{"hype":"^1.0.0"}}"#
        }))
        .expect("module record");
        let db_proxy = FakeDbProxyClient::new().with_installed([pack]);
        let err = fixture
            .remove(&db_proxy, Some(json!({ "decisions": [] })))
            .await
            .expect_err("refused");
        let DeleteError::InUse(usage) = err else {
            panic!("got {err:?}");
        };
        assert_eq!(usage[0].used_by[0].source_name, "neonpack");
        assert!(db_proxy.removals().is_empty());
    }
}
