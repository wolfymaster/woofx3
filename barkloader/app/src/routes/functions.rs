use actix_multipart::Multipart;
use actix_web::web::Data;
use actix_web::{Error, HttpResponse, patch, post, web::ServiceConfig};
use lib_repository::{CreateFileRequest, Repository};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::fs;
use std::path::PathBuf;
use tokio::task;
use tracing::{debug, error, info, warn};

use crate::services::file_service::{FileMetadata, unpack_zip};
use crate::types::{AppContext, SafeTempDir};
use lib_module::command_conflicts::{CommandConflict, CommandConflictError, CommandDecision};
use lib_module::db_proxy;
use lib_module::db_proxy_client::{HttpDbProxyClient, ModuleDbProxy};
use lib_module::module_delete::{
    DeleteError, manifest_id_from_module_key, notify_delete, plan_removal, resolve_module,
    run_delete_resolved,
};
use lib_module::module_removal::RemovalAnswers;
use lib_module::registry_loader;
use lib_module::{
    InstallOrigin, LicenseKey, MarketplaceOrigin, ModuleFileKind, ModuleService,
    ModuleServiceConfig, SandboxRegistryRefresher,
};

#[derive(Serialize)]
struct UploadResponse {
    success: bool,
    original_filename: String,
    extension: Option<String>,
    message: String,
}

#[derive(Deserialize)]
struct StateRequest {
    state: String,
}

#[derive(Deserialize)]
struct RollbackQuery {
    version: String,
}

#[derive(Deserialize)]
struct UploadQuery {
    force: Option<bool>,
}

#[derive(Deserialize)]
struct DeleteQuery {
    client_id: Option<String>,
    module_key: Option<String>,
}

/// Where an uploaded archive is unpacked before it is installed, relative to
/// the working directory or, when set, the data directory.
const UPLOAD_DIR: &str = "./uploads";

pub(crate) fn upload_dir() -> PathBuf {
    woofx3_runtime::resolve_data_path(UPLOAD_DIR)
}

/// The marketplace listing an upload says it came from, from the
/// `marketplace_listing_id`, `marketplace_edition` and
/// `marketplace_license_key` form fields. A blank field counts as absent, and
/// a listing without an edition is edition 1. An edition or a key without a
/// listing, or an edition that is not a whole number of 1 or more, is refused
/// rather than dropped, so an install never records half of where it came
/// from.
fn marketplace_origin(
    listing_id: Option<&str>,
    edition: Option<&str>,
    license_key: Option<&str>,
) -> Result<Option<MarketplaceOrigin>, String> {
    let listing_id = listing_id.map(str::trim).filter(|s| !s.is_empty());
    let edition = edition.map(str::trim).filter(|s| !s.is_empty());
    let license_key = license_key.map(str::trim).filter(|s| !s.is_empty());
    let Some(listing_id) = listing_id else {
        if edition.is_some() {
            return Err("marketplace_edition was sent without marketplace_listing_id".to_string());
        }
        if license_key.is_some() {
            return Err(
                "marketplace_license_key was sent without marketplace_listing_id".to_string(),
            );
        }
        return Ok(None);
    };
    let edition = match edition {
        None => 1,
        Some(raw) => match raw.parse::<i32>() {
            Ok(n) if n >= 1 => n,
            _ => {
                return Err(format!(
                    "marketplace_edition must be a whole number of 1 or more, got '{raw}'"
                ));
            }
        },
    };
    Ok(Some(MarketplaceOrigin {
        listing_id: listing_id.to_string(),
        edition,
        license_key: license_key.map(|key| LicenseKey::new(key.to_string())),
    }))
}

/// Where an upload says its archive came from: the marketplace fields (see
/// `marketplace_origin`) or `upload_resource_id`, the stored resource the
/// engine read the archive from. A blank field counts as absent. Both at
/// once, or a resource id that is not a plain id, is refused: an install
/// records one origin, completely.
fn install_origin(
    listing_id: Option<&str>,
    edition: Option<&str>,
    license_key: Option<&str>,
    upload_resource_id: Option<&str>,
) -> Result<Option<InstallOrigin>, String> {
    let marketplace = marketplace_origin(listing_id, edition, license_key)?;
    let upload_resource_id = upload_resource_id.map(str::trim).filter(|s| !s.is_empty());
    match (marketplace, upload_resource_id) {
        (Some(_), Some(_)) => Err(
            "upload_resource_id was sent together with marketplace_listing_id; an install has one origin"
                .to_string(),
        ),
        (Some(listing), None) => Ok(Some(InstallOrigin::Marketplace(listing))),
        (None, Some(resource_id)) => {
            let plain = resource_id
                .chars()
                .all(|c| c.is_ascii_alphanumeric() || c == '-');
            if !plain {
                return Err(format!(
                    "upload_resource_id must be a resource id, got '{resource_id}'"
                ));
            }
            Ok(Some(InstallOrigin::Upload {
                resource_id: resource_id.to_string(),
            }))
        }
        (None, None) => Ok(None),
    }
}

/// The streamer's answers to command conflicts, from the `command_decisions`
/// form field. `None` without the field: the uploader cannot ask anyone.
fn command_decisions(raw: Option<&str>) -> Result<Option<Vec<CommandDecision>>, String> {
    raw.map(|json| {
        serde_json::from_str(json).map_err(|e| format!("command_decisions is not valid: {e}"))
    })
    .transpose()
}

#[post("/functions")]
#[tracing::instrument(name = "POST /functions", skip_all, fields(force = query.force.unwrap_or(false)))]
async fn upload_handler(
    _req: actix_web::HttpRequest,
    ctx: Data<AppContext>,
    multipart: Multipart,
    query: actix_web::web::Query<UploadQuery>,
) -> Result<HttpResponse, Error> {
    let force = query.force.unwrap_or(false);

    let file_service = ctx.file_service.clone();

    // upload the file to temporary location for processing;
    // multipart fields client_id and module_key are extracted alongside the file
    let metadata: FileMetadata = file_service.process_upload(multipart).await?;

    let expected_module_key = metadata.module_key.clone().unwrap_or_default();
    let origin = install_origin(
        metadata.marketplace_listing_id.as_deref(),
        metadata.marketplace_edition.as_deref(),
        metadata
            .marketplace_license_key
            .as_ref()
            .map(LicenseKey::expose),
        metadata.upload_resource_id.as_deref(),
    )
    .map_err(actix_web::error::ErrorBadRequest)?;

    let decisions = command_decisions(metadata.command_decisions.as_deref())
        .map_err(actix_web::error::ErrorBadRequest)?;

    let mut request_context = {
        let client_id = metadata.client_id.clone().unwrap_or_default();
        info!(
            "Upload form fields: client_id={:?} module_key={:?} origin={:?}",
            metadata.client_id, metadata.module_key, origin
        );
        // The caller's key from the start: a failure before the manifest is
        // read has no computed key, and the caller matches the event on it.
        Some(db_proxy::RequestContext {
            client_id,
            module_key: expected_module_key.clone(),
        })
    };

    // archive the zip file (in case we need it at some later point)

    let response = UploadResponse {
        success: true,
        original_filename: metadata.file_name.clone(),
        extension: metadata.file_extension.clone(),
        message: "File uploaded successfully".to_string(),
    };

    task::spawn(async move {
        // However the install ends, frames resolved against the old version go.
        let _frames = ctx.frame_cache.clear_on_drop();
        let db_proxy_client = ctx.db_proxy_url.as_deref().map(HttpDbProxyClient::new);
        let db_proxy_ref = db_proxy_client.as_ref().map(|c| c as &dyn ModuleDbProxy);

        // SafeTempDir with automatic cleanup on drop
        let _upload_cleanup =
            SafeTempDir::new(PathBuf::from(&metadata.temp_dir_path), upload_dir());

        // save original zip path before processing extracts files
        let original_zip_path = PathBuf::from(&metadata.temp_dir_path).join(&metadata.file_name);

        // SHA-256 of the zip for the composite module_key, computed while it
        // was streamed to disk.
        let zip_hash = metadata.sha256.clone();
        let zip_hash_short = zip_hash[..7_usize.min(zip_hash.len())].to_string();

        // Helper: send install status notification to db proxy via outbox
        async fn notify_install(
            db_proxy: Option<&dyn ModuleDbProxy>,
            module_name: &str,
            version: &str,
            status: &str,
            error_msg: &str,
            command_conflicts: &[CommandConflict],
            request_context: Option<&db_proxy::RequestContext>,
        ) {
            let Some(db_proxy) = db_proxy else {
                warn!(
                    "DB_PROXY_URL not set, skipping install notification for {}/{}",
                    module_name, version
                );
                return;
            };

            info!(
                "Notifying db proxy: module={}/{} status={}",
                module_name, version, status
            );

            // Try to resolve module_id from db proxy; use empty string if not found
            let module_id = match db_proxy.get_module_by_name(module_name).await {
                Ok(Some(resp)) => {
                    let v: serde_json::Value = serde_json::from_str(&resp).unwrap_or_default();
                    v.get("module")
                        .and_then(|m| m.get("id"))
                        .and_then(|v| v.as_str())
                        .unwrap_or("")
                        .to_string()
                }
                _ => String::new(),
            };

            info!(
                "Sending CompleteModuleInstall: module_id={} name={} version={} status={}",
                module_id, module_name, version, status
            );
            match db_proxy
                .complete_module_install(
                    &module_id,
                    module_name,
                    version,
                    status,
                    error_msg,
                    command_conflicts,
                    request_context,
                )
                .await
            {
                Ok(_) => info!(
                    "CompleteModuleInstall succeeded for {}/{} (status={})",
                    module_name, version, status
                ),
                Err(e) => error!(
                    "CompleteModuleInstall failed for {}/{}: {}",
                    module_name, version, e
                ),
            }
        }

        // process uploaded file into list of file metadata
        let metadatas = file_service.process_uploaded_file(metadata).await;
        if metadatas.is_err() {
            let err_msg = format!("{}", metadatas.err().unwrap());
            error!("Failed to process uploaded file: {}", err_msg);
            notify_install(
                db_proxy_ref,
                "unknown",
                "unknown",
                "failed",
                &err_msg,
                &[],
                request_context.as_ref(),
            )
            .await;
            return;
        }

        // hand list of metadata to be processed by module service
        let file_metadata = metadatas.ok().unwrap();

        let module_config = ModuleServiceConfig {
            repository: (*ctx.repository.current()).clone(),
            system_only_actions: crate::bundled_modules::system_only_actions()
                .expect("bundled modules are read at boot, before any upload")
                .clone(),
            engine_version: ctx.engine_version.clone(),
        };
        let mut module = ModuleService::new(module_config);

        debug!("zip contents ({} entries)", file_metadata.len());
        for data in &file_metadata {
            debug!(
                "  file: {:?}  ext: {:?}  dir: {:?}",
                data.file_name, data.file_extension, data.temp_dir_path,
            );
        }

        // loop the file meta and add files to module
        // skip the original zip folder in the directory
        for data in file_metadata {
            // if there is no extension, skip
            let Some(extension) = &data.file_extension else {
                warn!("missing file extension on file: {}", &data.file_name);
                continue;
            };

            // if we can't handle the extension, skip
            let kind = match extension.parse::<ModuleFileKind>() {
                Ok(k) => k,
                Err(_) => {
                    if extension.to_lowercase().trim() == "zip" {
                        continue;
                    }
                    warn!("skipping file extension: {}", &extension);
                    continue;
                }
            };

            let file_path = std::path::PathBuf::from(&data.temp_dir_path).join(&data.file_name);
            let contents = match fs::read(&file_path) {
                Ok(contents) => contents,
                Err(e) => {
                    let err_msg =
                        format!("Failed to read extracted file {}: {}", data.file_name, e);
                    error!("{}", err_msg);
                    notify_install(
                        db_proxy_ref,
                        "unknown",
                        "unknown",
                        "failed",
                        &err_msg,
                        &[],
                        request_context.as_ref(),
                    )
                    .await;
                    return;
                }
            };

            module.add_file(kind, &data.file_name, contents);
        }

        debug!("files added to module service:");
        for f in module.files() {
            debug!("  name: {:?}  kind: {:?}", f.name, f.kind);
        }

        if let Err(err) = module.load_manifest() {
            let err_msg = err.to_string();
            error!("Failed to load module manifest: {}", err_msg);
            notify_install(
                db_proxy_ref,
                "unknown",
                "unknown",
                "failed",
                &err_msg,
                &[],
                request_context.as_ref(),
            )
            .await;
            return;
        }

        let (module_id, module_name, module_version) = match (
            module.module_id(),
            module.module_name(),
            module.module_version(),
        ) {
            (Some(id), Some(n), Some(v)) => (id, n, v),
            _ => {
                let err_msg = "module identity missing after load_manifest";
                error!("{}", err_msg);
                notify_install(
                    db_proxy_ref,
                    "unknown",
                    "unknown",
                    "failed",
                    err_msg,
                    &[],
                    request_context.as_ref(),
                )
                .await;
                return;
            }
        };

        // Compute the composite module_key: {id}:{version}:{hash[:7]}
        let computed_module_key = format!("{}:{}:{}", module_id, module_version, zip_hash_short);
        info!(
            "module_key components: id={} name={} version={} hash={} (full_hash={}) => {}",
            module_id, module_name, module_version, zip_hash_short, zip_hash, computed_module_key
        );

        // Validate against expected module_key if one was provided by the caller
        if !expected_module_key.is_empty() && expected_module_key != computed_module_key {
            let err_msg = format!(
                "ModuleKeyMismatch: expected '{}', computed '{}'",
                expected_module_key, computed_module_key
            );
            error!("{}", err_msg);
            notify_install(
                db_proxy_ref,
                module_name,
                module_version,
                "failed",
                &err_msg,
                &[],
                request_context.as_ref(),
            )
            .await;
            return;
        }

        // Inject module_key into request context
        if let Some(ref mut rc) = request_context {
            rc.module_key = computed_module_key.clone();
        }

        let archive_key = format!("archives/{}.zip", computed_module_key);

        // The module's name is only known once its manifest is parsed, so
        // this is the earliest point an install can take its turn. Nothing
        // above writes to the repository or the registry.
        let _turn = ctx.module_locks.lock(module_name).await;

        let already_installed = if force {
            false
        } else {
            match ctx.repository.current().exists(&archive_key).await {
                Ok(exists) => exists,
                Err(e) => {
                    let err_msg = format!("Failed to check for an existing install: {}", e);
                    error!("{}", err_msg);
                    notify_install(
                        db_proxy_ref,
                        module_name,
                        module_version,
                        "failed",
                        &err_msg,
                        &[],
                        request_context.as_ref(),
                    )
                    .await;
                    return;
                }
            }
        };
        if already_installed {
            let err_msg = format!(
                "Module '{}' version '{}' already exists. Use force=true to overwrite.",
                module_name, module_version
            );
            error!("{}", err_msg);
            notify_install(
                db_proxy_ref,
                module_name,
                module_version,
                "failed",
                &err_msg,
                &[],
                request_context.as_ref(),
            )
            .await;
            return;
        }

        let upload_client_id = request_context
            .as_ref()
            .map(|rc| rc.client_id.clone())
            .unwrap_or_default();
        let outcome = match module
            .install(
                &archive_key,
                ctx.db_proxy_url.as_deref(),
                &computed_module_key,
                &upload_client_id,
                origin.as_ref(),
                decisions.as_deref(),
            )
            .await
        {
            Ok(outcome) => outcome,
            Err(e) => {
                let err_msg = e.to_string();
                error!("Module install failed: {}", err_msg);
                let conflicts = match e.downcast_ref::<CommandConflictError>() {
                    Some(CommandConflictError::Undecided(conflicts)) => conflicts.as_slice(),
                    _ => &[],
                };
                notify_install(
                    db_proxy_ref,
                    module_name,
                    module_version,
                    "failed",
                    &err_msg,
                    conflicts,
                    request_context.as_ref(),
                )
                .await;
                return;
            }
        };

        if let (Some(db_proxy_url), Some(db_proxy)) = (ctx.db_proxy_url.as_deref(), db_proxy_ref) {
            let repository = ctx.repository.current();
            let refresher = SandboxRegistryRefresher {
                registry: &ctx.registry,
                db_proxy_url,
                repository: &*repository,
                scheduler: &ctx.scheduler,
                engine: &ctx.engine_version,
            };
            if let Err(err) = module.finish_install(&refresher, db_proxy, &outcome).await {
                let err_msg = err.to_string();
                error!("Module install failed: {}", err_msg);
                notify_install(
                    db_proxy_ref,
                    module_name,
                    module_version,
                    "failed",
                    &err_msg,
                    &[],
                    request_context.as_ref(),
                )
                .await;
                return;
            }
        }

        // archive the original zip keyed by module_key
        if let (Some(name), Some(version)) = (module.module_name(), module.module_version()) {
            if let Ok(zip_bytes) = fs::read(&original_zip_path) {
                let archive_key = format!("archives/{}.zip", computed_module_key);
                let req = CreateFileRequest {
                    content: Some(zip_bytes),
                    extension: Some("zip".to_string()),
                    file_name: archive_key.clone(),
                };
                let mut failed: Vec<String> = Vec::new();
                match ctx.repository.current().create([req], &mut failed).await {
                    Ok(_) if failed.is_empty() => {
                        info!("Archived module zip to {}", archive_key);
                    }
                    Ok(_) => {
                        error!("Failed to archive zip to {}", archive_key);
                    }
                    Err(err) => {
                        error!("Failed to archive zip: {}", err);
                    }
                }
            } else {
                warn!(
                    "Original zip not found at {}, skipping archive",
                    original_zip_path.display()
                );
            }

            notify_install(
                db_proxy_ref,
                name,
                version,
                "completed",
                "",
                &[],
                request_context.as_ref(),
            )
            .await;
        }
    });

    Ok(HttpResponse::Ok().json(response))
}

#[post("/functions/{name}/register")]
#[tracing::instrument(name = "POST /functions/{name}/register", skip_all, fields(module = %path.as_str()))]
async fn register_handler(
    ctx: Data<AppContext>,
    path: actix_web::web::Path<String>,
) -> Result<HttpResponse, Error> {
    let module_name = path.into_inner();

    let db_proxy_url = ctx.db_proxy_url.as_deref().ok_or_else(|| {
        actix_web::error::ErrorInternalServerError(
            "databaseProxyUrl is not configured in .woofx3.json",
        )
    })?;

    registry_loader::refresh_module_in_registry(
        &ctx.registry,
        db_proxy_url,
        &module_name,
        &*ctx.repository.current(),
        &ctx.scheduler,
        &ctx.engine_version,
    )
    .await
    .map_err(|e| actix_web::error::ErrorInternalServerError(e.to_string()))?;

    Ok(HttpResponse::Ok().json(serde_json::json!({
        "success": true,
        "module": module_name,
        "message": "Module registered successfully"
    })))
}

/// What removing the module would do, for the streamer to decide about.
#[actix_web::get("/functions/{name}/removal-plan")]
#[tracing::instrument(name = "GET /functions/{name}/removal-plan", skip_all, fields(module = %path.as_str()))]
async fn removal_plan_handler(
    ctx: Data<AppContext>,
    path: actix_web::web::Path<String>,
) -> Result<HttpResponse, Error> {
    let module_name = path.into_inner();
    let db_proxy_url = ctx.db_proxy_url.clone().ok_or_else(|| {
        actix_web::error::ErrorInternalServerError(
            "databaseProxyUrl is not configured in .woofx3.json",
        )
    })?;
    let _turn = ctx.module_locks.lock(&module_name).await;
    let db_proxy = HttpDbProxyClient::new(db_proxy_url);
    let resolved = resolve_module(&db_proxy, &module_name)
        .await
        .map_err(|e| actix_web::error::ErrorInternalServerError(e.to_string()))?
        .ok_or_else(|| {
            actix_web::error::ErrorNotFound(format!("module {module_name:?} is not installed"))
        })?;
    let plan = plan_removal(
        &resolved,
        &module_name,
        &db_proxy,
        &*ctx.repository.current(),
    )
    .await
    .map_err(|e| match e {
        DeleteError::SystemModule => actix_web::error::ErrorConflict(e.to_string()),
        _ => actix_web::error::ErrorInternalServerError(e.to_string()),
    })?;
    Ok(HttpResponse::Ok().json(plan))
}

#[actix_web::delete("/functions/{name}")]
#[tracing::instrument(name = "DELETE /functions/{name}", skip_all, fields(module = %path.as_str()))]
async fn delete_handler(
    ctx: Data<AppContext>,
    path: actix_web::web::Path<String>,
    query: actix_web::web::Query<DeleteQuery>,
    body: actix_web::web::Bytes,
) -> Result<HttpResponse, Error> {
    let module_name = path.into_inner();
    let answers: Option<RemovalAnswers> = if body.is_empty() {
        None
    } else {
        Some(serde_json::from_slice(&body).map_err(|e| {
            actix_web::error::ErrorBadRequest(format!("read the removal's decisions: {e}"))
        })?)
    };
    let client_id = query.client_id.clone().unwrap_or_default();
    // Caller-supplied moduleKey. Used as a fallback when the engine no
    // longer has a record of the module (idempotent delete): the UI still
    // needs a moduleKey on the callback to correlate with its local state.
    let caller_module_key = query.module_key.clone().unwrap_or_default();

    // Acknowledge the request synchronously. Actual deletion runs in a
    // background task and communicates its result via CompleteModuleDelete,
    // which the db-proxy publishes to NATS for the API layer to forward to
    // the UI over webhook.
    let ack = serde_json::json!({
        "requested": true,
        "module": module_name,
        "message": "Module deletion requested"
    });

    let Some(db_proxy_url) = ctx.db_proxy_url.clone() else {
        warn!(
            "databaseProxyUrl not set in .woofx3.json; cannot process module delete request for {}",
            module_name
        );
        return Ok(HttpResponse::ServiceUnavailable().json(serde_json::json!({
            "error": "db_proxy_url not configured"
        })));
    };

    let ctx_clone = ctx.clone();
    let module_name_task = module_name.clone();

    tokio::spawn(async move {
        let _turn = ctx_clone.module_locks.lock(&module_name_task).await;
        let _frames = ctx_clone.frame_cache.clear_on_drop();
        let db_proxy = HttpDbProxyClient::new(db_proxy_url.clone());
        let mut request_context = db_proxy::RequestContext {
            client_id,
            module_key: caller_module_key.clone(),
        };

        // Resolve the module eagerly so the callback always carries
        // module_key — both on success and on any subsequent failure.
        //
        // If the module does not exist, treat the delete as already-done and
        // report success (idempotent delete — the end state is what the
        // caller wanted).
        let resolved = match resolve_module(&db_proxy, &module_name_task).await {
            Ok(Some(r)) => r,
            Ok(None) => {
                // request_context.module_key was seeded with the caller's
                // moduleKey, so the UI receives the key it sent in the
                // deletion request even though we have no DB record.
                info!(
                    "Module {} already absent (caller module_key={:?}), treating delete as no-op success",
                    module_name_task, request_context.module_key
                );
                // A removal that stopped halfway can have left it running.
                let manifest_id = manifest_id_from_module_key(&caller_module_key);
                if let Err(e) = ctx_clone.registry.unregister_module(&manifest_id) {
                    debug!("unregister_module({manifest_id}): {e}");
                }
                registry_loader::unregister_schedule(&ctx_clone.scheduler, &manifest_id);
                notify_delete(
                    &db_proxy,
                    "",
                    &module_name_task,
                    "completed",
                    "",
                    &[],
                    Some(&request_context),
                )
                .await;
                return;
            }
            Err(e) => {
                let msg = format!("failed to resolve module {}: {}", module_name_task, e);
                error!("{}", msg);
                notify_delete(
                    &db_proxy,
                    "",
                    &module_name_task,
                    "failed",
                    &msg,
                    &[],
                    Some(&request_context),
                )
                .await;
                return;
            }
        };
        request_context.module_key = resolved.module_key.clone();

        match run_delete_resolved(
            &resolved,
            &module_name_task,
            answers,
            &db_proxy,
            &*ctx_clone.repository.current(),
            &ctx_clone.registry,
        )
        .await
        {
            Ok(_) => {
                info!(
                    "Module {} deleted successfully (id={}, key={})",
                    module_name_task, resolved.module_id, resolved.module_key
                );
                registry_loader::unregister_schedule(&ctx_clone.scheduler, &resolved.manifest_id);
                notify_delete(
                    &db_proxy,
                    &resolved.module_id,
                    &module_name_task,
                    "completed",
                    "",
                    &[],
                    Some(&request_context),
                )
                .await;
            }
            Err(DeleteError::InUse(list)) => {
                error!(
                    "Module {} cannot be deleted: {} resource(s) still in use",
                    module_name_task,
                    list.len()
                );
                notify_delete(
                    &db_proxy,
                    &resolved.module_id,
                    &module_name_task,
                    "failed",
                    "The module is still in use",
                    &list,
                    Some(&request_context),
                )
                .await;
            }
            Err(DeleteError::SystemModule) => {
                error!(
                    "Module {} cannot be deleted: it ships with the engine",
                    module_name_task
                );
                notify_delete(
                    &db_proxy,
                    &resolved.module_id,
                    &module_name_task,
                    "failed",
                    "This module ships with the engine and cannot be uninstalled",
                    &[],
                    Some(&request_context),
                )
                .await;
            }
            Err(DeleteError::Other(e)) => {
                let msg = e.to_string();
                error!("Module {} delete failed: {}", module_name_task, msg);
                notify_delete(
                    &db_proxy,
                    &resolved.module_id,
                    &module_name_task,
                    "failed",
                    &msg,
                    &[],
                    Some(&request_context),
                )
                .await;
            }
        }
    });

    Ok(HttpResponse::Accepted().json(ack))
}

#[patch("/functions/{name}/state")]
#[tracing::instrument(name = "PATCH /functions/{name}/state", skip_all, fields(module = %path.as_str()))]
async fn state_handler(
    ctx: Data<AppContext>,
    path: actix_web::web::Path<String>,
    body: actix_web::web::Json<StateRequest>,
) -> Result<HttpResponse, Error> {
    let module_name = path.into_inner();
    let new_state = match body.state.as_str() {
        "active" => lib_sandbox::ModuleState::Active,
        "disabled" => lib_sandbox::ModuleState::Disabled,
        _ => {
            return Ok(HttpResponse::BadRequest().json(serde_json::json!({
                "error": "state must be 'active' or 'disabled'"
            })));
        }
    };

    let enabled = matches!(new_state, lib_sandbox::ModuleState::Active);
    ctx.registry
        .set_module_state(&module_name, new_state)
        .map_err(|e| actix_web::error::ErrorNotFound(e.to_string()))?;
    ctx.scheduler.set_enabled(&module_name, enabled);

    Ok(HttpResponse::Ok().json(serde_json::json!({
        "success": true,
        "module": module_name,
        "state": body.state
    })))
}

#[patch("/functions/reload")]
#[tracing::instrument(name = "PATCH /functions/reload", skip_all)]
async fn reload_handler(_ctx: Data<AppContext>) -> Result<HttpResponse, Error> {
    Ok(HttpResponse::Ok().json(serde_json::json!({
        "success": true,
        "message": "Modules reloaded"
    })))
}

#[actix_web::get("/functions")]
#[tracing::instrument(name = "GET /functions", skip_all)]
async fn list_handler(ctx: Data<AppContext>) -> Result<HttpResponse, Error> {
    let modules = ctx.registry.list_registered_modules();
    Ok(HttpResponse::Ok().json(serde_json::json!({
        "modules": modules.iter().map(|m| serde_json::json!({
            "name": m.metadata.name,
            "version": m.metadata.version,
            "state": format!("{:?}", m.state).to_lowercase(),
        })).collect::<Vec<_>>()
    })))
}

#[actix_web::get("/functions/{name}")]
#[tracing::instrument(name = "GET /functions/{name}", skip_all, fields(module = %path.as_str()))]
async fn get_handler(
    ctx: Data<AppContext>,
    path: actix_web::web::Path<String>,
) -> Result<HttpResponse, Error> {
    let module_name = path.into_inner();
    let modules = ctx.registry.list_modules();
    let module = modules.iter().find(|m| m.name == module_name);

    match module {
        Some(m) => Ok(HttpResponse::Ok().json(serde_json::json!({
            "name": m.name,
            "version": m.version,
        }))),
        None => Ok(HttpResponse::NotFound().json(serde_json::json!({
            "error": format!("Module '{}' not found", module_name)
        }))),
    }
}

/// Resolves the `{name}` path param (the sandbox registry's display-name
/// key, same convention as `state_handler`/`get_handler`) to the stable
/// manifest module id, via the same `GetModuleByName` lookup
/// `refresh_module_in_registry` already uses internally.
async fn resolve_module_id(
    db_proxy: &dyn ModuleDbProxy,
    module_name: &str,
) -> Result<String, Error> {
    let record = db_proxy
        .fetch_module_by_name(module_name)
        .await
        .map_err(|e| actix_web::error::ErrorInternalServerError(e.to_string()))?
        .ok_or_else(|| {
            actix_web::error::ErrorNotFound(format!("Module '{}' not found", module_name))
        })?;
    if record.module_id.is_empty() {
        return Err(actix_web::error::ErrorInternalServerError(format!(
            "module '{}' has no module_id in db (reinstall to populate)",
            module_name
        )));
    }
    Ok(record.module_id)
}

/// Every version of a module ever installed has a permanent archive at
/// `archives/{module_id}:{version}:{hash}.zip` (see `upload_handler` —
/// installs never overwrite or delete a prior archive), so version
/// history needs no separate ledger: it's recovered by listing that
/// prefix.
#[actix_web::get("/functions/{name}/versions")]
#[tracing::instrument(name = "GET /functions/{name}/versions", skip_all, fields(module = %path.as_str()))]
async fn versions_handler(
    ctx: Data<AppContext>,
    path: actix_web::web::Path<String>,
) -> Result<HttpResponse, Error> {
    let module_name = path.into_inner();

    let db_proxy_url = ctx.db_proxy_url.as_deref().ok_or_else(|| {
        actix_web::error::ErrorInternalServerError(
            "databaseProxyUrl is not configured in .woofx3.json",
        )
    })?;
    let db_proxy = HttpDbProxyClient::new(db_proxy_url);
    let module_id = resolve_module_id(&db_proxy, &module_name).await?;

    let prefix = format!("archives/{}:", module_id);
    let archive_keys = ctx
        .repository
        .current()
        .list_prefix(&prefix)
        .await
        .map_err(|e| actix_web::error::ErrorInternalServerError(e.to_string()))?;

    // Each key is `archives/{module_id}:{version}:{hash}.zip` — the
    // version is the middle `:`-delimited segment of the file stem.
    // Dedup: a version re-uploaded more than once (e.g. force=true
    // reinstalls with different content) has one archive per hash.
    let mut versions: Vec<String> = archive_keys
        .iter()
        .filter_map(|key| {
            let stem = std::path::Path::new(key).file_stem()?.to_str()?;
            stem.split(':').nth(1).map(|v| v.to_string())
        })
        .collect();
    versions.sort();
    versions.dedup();

    Ok(HttpResponse::Ok().json(serde_json::json!({
        "module": module_name,
        "versions": versions
    })))
}

/// Rolls a module back to a previously installed version by re-running
/// the same diff-aware install path (`run_install`, via
/// `ModuleService::load_manifest`/`install`) against that version's
/// archived manifest — treating "roll back" as "install this old
/// manifest over the current state," exactly like any other upgrade.
/// Removed-then-restored resources are re-added, resources the newer
/// version added get pruned, and files this version already uploaded
/// are still sitting at their content-addressed key (installs never
/// overwrite), so re-uploading them is a no-op via the `exists()`
/// short-circuit in `upload_content_addressed`.
#[post("/functions/{name}/rollback")]
#[tracing::instrument(
    name = "POST /functions/{name}/rollback",
    skip_all,
    fields(module = %path.as_str(), version = %query.version)
)]
async fn rollback_handler(
    ctx: Data<AppContext>,
    path: actix_web::web::Path<String>,
    query: actix_web::web::Query<RollbackQuery>,
) -> Result<HttpResponse, Error> {
    let module_name = path.into_inner();
    let version = &query.version;
    let _turn = ctx.module_locks.lock(&module_name).await;
    let _frames = ctx.frame_cache.clear_on_drop();

    let db_proxy_url = ctx.db_proxy_url.as_deref().ok_or_else(|| {
        actix_web::error::ErrorInternalServerError(
            "databaseProxyUrl is not configured in .woofx3.json",
        )
    })?;
    let db_proxy = HttpDbProxyClient::new(db_proxy_url);
    let module_id = resolve_module_id(&db_proxy, &module_name).await?;

    let prefix = format!("archives/{}:{}:", module_id, version);
    let mut matches = ctx
        .repository
        .current()
        .list_prefix(&prefix)
        .await
        .map_err(|e| actix_web::error::ErrorInternalServerError(e.to_string()))?;
    matches.sort();
    let archive_key = matches.into_iter().next().ok_or_else(|| {
        actix_web::error::ErrorNotFound(format!(
            "No archive found for module '{}' ({}) version '{}'",
            module_name, module_id, version
        ))
    })?;

    let zip_bytes = ctx
        .repository
        .current()
        .read_file(&archive_key)
        .await
        .map_err(|e| {
            actix_web::error::ErrorInternalServerError(format!(
                "Failed to read archive {}: {}",
                archive_key, e
            ))
        })?;

    let mut hasher = Sha256::new();
    hasher.update(&zip_bytes);
    let hash = format!("{:x}", hasher.finalize());
    let hash_short = hash[..7_usize.min(hash.len())].to_string();

    let module_config = ModuleServiceConfig {
        repository: (*ctx.repository.current()).clone(),
        system_only_actions: crate::bundled_modules::system_only_actions()
            .map_err(|e| actix_web::error::ErrorInternalServerError(e.to_string()))?
            .clone(),
        engine_version: ctx.engine_version.clone(),
    };
    let mut module = ModuleService::new(module_config);

    unpack_zip(
        std::io::Cursor::new(&zip_bytes),
        zip_bytes.len() as u64,
        &ctx.file_service.limits(),
        |relative, reader| {
            let file_name = relative.to_string_lossy().replace('\\', "/");
            let extension = relative.extension().and_then(|e| e.to_str()).unwrap_or("");
            let Ok(kind) = extension.parse::<ModuleFileKind>() else {
                // Mirrors upload_handler: unknown extensions are skipped,
                // not fatal — the zip may carry files barkloader doesn't
                // track (READMEs, screenshots, ...).
                return Ok(());
            };
            let mut contents = Vec::new();
            reader.read_to_end(&mut contents)?;
            module.add_file(kind, file_name, contents);
            Ok(())
        },
    )
    .map_err(|e| {
        actix_web::error::ErrorInternalServerError(format!(
            "Failed to read archive {}: {}",
            archive_key, e
        ))
    })?;

    module.load_manifest().map_err(|e| {
        actix_web::error::ErrorInternalServerError(format!(
            "Failed to parse archived manifest: {}",
            e
        ))
    })?;

    let (manifest_module_id, resolved_name, resolved_version) = match (
        module.module_id(),
        module.module_name(),
        module.module_version(),
    ) {
        (Some(id), Some(n), Some(v)) => (id.to_string(), n.to_string(), v.to_string()),
        _ => {
            return Err(actix_web::error::ErrorInternalServerError(
                "module identity missing after load_manifest",
            ));
        }
    };
    let composite_module_key =
        format!("{}:{}:{}", manifest_module_id, resolved_version, hash_short);

    let outcome = module
        .install(
            &archive_key,
            Some(db_proxy_url),
            &composite_module_key,
            "",
            // The archive names no listing; the row keeps the one it has.
            None,
            None,
        )
        .await
        .map_err(|e| {
            actix_web::error::ErrorInternalServerError(format!("Rollback install failed: {}", e))
        })?;

    let repository = ctx.repository.current();
    let refresher = SandboxRegistryRefresher {
        registry: &ctx.registry,
        db_proxy_url,
        repository: &*repository,
        scheduler: &ctx.scheduler,
        engine: &ctx.engine_version,
    };
    module
        .finish_install(&refresher, &db_proxy, &outcome)
        .await
        .map_err(|e| {
            actix_web::error::ErrorInternalServerError(format!("Rollback failed: {}", e))
        })?;

    Ok(HttpResponse::Ok().json(serde_json::json!({
        "success": true,
        "module": resolved_name,
        "version": version,
        "message": format!("Module rolled back to version {}", version)
    })))
}

pub fn configure(cfg: &mut ServiceConfig) {
    cfg.service(upload_handler)
        .service(register_handler)
        .service(removal_plan_handler)
        .service(delete_handler)
        .service(state_handler)
        .service(reload_handler)
        .service(versions_handler)
        .service(rollback_handler)
        .service(list_handler)
        .service(get_handler);
}

#[cfg(test)]
mod tests {
    use super::*;

    fn origin(listing_id: &str, edition: i32) -> Option<MarketplaceOrigin> {
        Some(MarketplaceOrigin {
            listing_id: listing_id.to_string(),
            edition,
            license_key: None,
        })
    }

    #[test]
    fn an_upload_names_at_most_one_origin() {
        assert_eq!(install_origin(None, None, None, None), Ok(None));
        assert_eq!(install_origin(None, None, None, Some(" ")), Ok(None));
        assert_eq!(
            install_origin(Some("cozy-v2"), Some("2"), None, None),
            Ok(Some(InstallOrigin::Marketplace(MarketplaceOrigin {
                listing_id: "cozy-v2".to_string(),
                edition: 2,
                license_key: None,
            })))
        );
        assert_eq!(
            install_origin(None, None, None, Some("0b7c-11")),
            Ok(Some(InstallOrigin::Upload {
                resource_id: "0b7c-11".to_string(),
            }))
        );
        let refusals = [
            (
                install_origin(Some("cozy"), Some("1"), None, Some("0b7c-11")),
                "an install has one origin",
            ),
            (
                install_origin(None, None, None, Some("../x")),
                "must be a resource id",
            ),
            (
                install_origin(None, Some("2"), None, Some("0b7c-11")),
                "marketplace_edition was sent without",
            ),
            (
                install_origin(None, None, Some("W3X-AAAA"), Some("0b7c-11")),
                "marketplace_license_key was sent without",
            ),
        ];
        for (refused, reason) in refusals {
            let err = refused.expect_err(reason);
            assert!(err.contains(reason), "{err:?} does not say {reason:?}");
        }
    }

    #[test]
    fn an_upload_without_marketplace_fields_has_no_origin() {
        assert_eq!(marketplace_origin(None, None, None), Ok(None));
        assert_eq!(marketplace_origin(Some(" "), Some(""), Some(" ")), Ok(None));
    }

    #[test]
    fn a_listing_carries_its_edition_or_edition_one() {
        assert_eq!(
            marketplace_origin(Some("cozy-v2"), Some("2"), None),
            Ok(origin("cozy-v2", 2))
        );
        assert_eq!(
            marketplace_origin(Some("cozy"), None, Some("")),
            Ok(origin("cozy", 1))
        );
    }

    #[test]
    fn a_listing_carries_the_license_key_it_was_downloaded_with() {
        let listed = marketplace_origin(Some("cozy"), Some("1"), Some(" W3X-AAAA "))
            .expect("origin")
            .expect("a listing");
        assert_eq!(
            listed.license_key.as_ref().map(LicenseKey::expose),
            Some("W3X-AAAA")
        );
    }

    #[test]
    fn a_license_key_never_shows_in_debug_output() {
        let listed = marketplace_origin(Some("cozy"), Some("1"), Some("W3X-AAAA")).expect("origin");
        assert!(!format!("{listed:?}").contains("W3X-AAAA"));
    }

    #[test]
    fn an_incomplete_or_malformed_origin_is_refused() {
        let refusals = [
            (
                marketplace_origin(None, Some("2"), None),
                "marketplace_edition was sent without",
            ),
            (
                marketplace_origin(None, None, Some("W3X-AAAA")),
                "marketplace_license_key was sent without",
            ),
            (
                marketplace_origin(Some("cozy"), Some("0"), None),
                "a whole number of 1 or more",
            ),
            (
                marketplace_origin(Some("cozy"), Some("two"), None),
                "a whole number of 1 or more",
            ),
            (
                marketplace_origin(Some("cozy"), Some("1.5"), None),
                "a whole number of 1 or more",
            ),
        ];
        for (refused, reason) in refusals {
            let err = refused.expect_err(reason);
            assert!(err.contains(reason), "{err:?} does not say {reason:?}");
        }
    }
}
