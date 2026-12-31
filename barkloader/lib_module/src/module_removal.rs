//! Client side of db-proxy's `ModuleRemovalService` (`module_removal.proto`),
//! and the copies a removal makes of the files kept items use.

use anyhow::{Result, anyhow};
use lib_repository::{CreateFileRequest, Repository};
use serde::de::DeserializeOwned;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};

use super::db_proxy::http_client;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
pub enum ModuleItemType {
    #[serde(rename = "MODULE_ITEM_TYPE_WORKFLOW", alias = "workflow")]
    Workflow,
    #[serde(rename = "MODULE_ITEM_TYPE_COMMAND", alias = "command")]
    Command,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
pub enum RemovalAction {
    #[serde(rename = "REMOVAL_ACTION_KEEP", alias = "keep")]
    Keep,
    #[serde(
        rename = "REMOVAL_ACTION_KEEP_WITHOUT_STEPS",
        alias = "keep_without_steps"
    )]
    KeepWithoutSteps,
    #[serde(rename = "REMOVAL_ACTION_REMOVE", alias = "remove")]
    Remove,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct RemovalDecision {
    #[serde(rename = "type")]
    pub item_type: ModuleItemType,
    pub id: String,
    pub action: RemovalAction,
}

/// The streamer's answers to a removal, as the api sends them.
#[derive(Debug, Clone, Default, Deserialize)]
pub struct RemovalAnswers {
    pub decisions: Vec<RemovalDecision>,
    #[serde(default)]
    pub delete_saved_data: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct RemovalItem {
    #[serde(rename = "type")]
    pub item_type: ModuleItemType,
    pub id: String,
    pub name: String,
    pub from_module: bool,
    pub uses_trigger: bool,
    pub module_steps: i32,
    pub total_steps: i32,
    pub module_widgets: i32,
    pub can_keep_without_steps: bool,
    pub file_keys: Vec<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct RemovalOverlay {
    pub id: String,
    pub name: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct RemovalInstance {
    pub kind: String,
    pub name: String,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct RemovalPlan {
    pub items: Vec<RemovalItem>,
    pub untouched: i32,
    pub overlays: Vec<RemovalOverlay>,
    pub instances: Vec<RemovalInstance>,
    pub has_saved_values: bool,
    /// Ids of the installed modules that need this one.
    pub used_by_modules: Vec<String>,
    /// The module's files that overlays and saved settings show.
    pub shown_file_keys: Vec<String>,
}

#[derive(Debug, Clone, Serialize)]
pub struct RemovalFile {
    pub from_key: String,
    pub resource_id: String,
    pub repository_key: String,
    pub name: String,
    pub kind: &'static str,
    pub content_type: String,
    pub size: i64,
}

#[derive(Debug, Clone, Serialize)]
pub struct RemoveModuleRequest {
    pub module_id: String,
    pub decisions: Vec<RemovalDecision>,
    pub files: Vec<RemovalFile>,
    pub delete_saved_data: bool,
}

/// Calls one method of the service. A refusal carries the db's own message.
pub(crate) async fn call<T: DeserializeOwned>(
    db_proxy_url: &str,
    method: &str,
    body: &impl Serialize,
) -> Result<T> {
    let response = http_client()?
        .post(format!(
            "{db_proxy_url}/twirp/module_removal.ModuleRemovalService/{method}"
        ))
        .header("Content-Type", "application/json")
        .json(body)
        .send()
        .await
        .map_err(|e| anyhow!("{method} request failed: {e}"))?;
    let status = response.status();
    let text = response
        .text()
        .await
        .map_err(|e| anyhow!("{method} returned no readable body: {e}"))?;
    if !status.is_success() {
        #[derive(Deserialize)]
        struct Refusal {
            msg: String,
        }
        return Err(match serde_json::from_str::<Refusal>(&text) {
            Ok(refusal) => anyhow!("{}", refusal.msg),
            Err(_) => anyhow!("{method} failed: {status}"),
        });
    }
    serde_json::from_str(&text).map_err(|e| anyhow!("{method} returned unreadable JSON: {e}"))
}

/// Copies the module's files that `keys` name to user files, so what is kept
/// does not lose its images and sounds. A copy's id comes from the file it was
/// made of: copying again after a failed removal writes the same copy.
pub async fn copy_files<R: Repository>(
    repository: &R,
    keys: &[String],
) -> Result<Vec<RemovalFile>> {
    let mut copies: Vec<RemovalFile> = Vec::new();
    for key in keys {
        if copies.iter().any(|copy| &copy.from_key == key) {
            continue;
        }
        let name = key.rsplit('/').next().unwrap_or(key).to_string();
        let exists = repository
            .exists(key)
            .await
            .map_err(|e| anyhow!("look for {key}: {e}"))?;
        if !exists {
            copies.push(RemovalFile {
                from_key: key.clone(),
                resource_id: String::new(),
                repository_key: String::new(),
                name,
                kind: "other",
                content_type: String::new(),
                size: 0,
            });
            continue;
        }
        let content = repository
            .read_file(key)
            .await
            .map_err(|e| anyhow!("read {key}: {e}"))?;
        let resource_id = copy_id(key);
        let repository_key = format!("user/{resource_id}/{name}");
        let content_type = mime_guess::from_path(&name)
            .first_or_octet_stream()
            .essence_str()
            .to_string();
        let size = i64::try_from(content.len())?;
        let mut failed = Vec::new();
        repository
            .create(
                [CreateFileRequest {
                    content: Some(content),
                    file_name: repository_key.clone(),
                    extension: None,
                }],
                &mut failed,
            )
            .await
            .map_err(|e| anyhow!("copy {key}: {e}"))?;
        if !failed.is_empty() {
            return Err(anyhow!("copy {key}: the store refused it"));
        }
        copies.push(RemovalFile {
            from_key: key.clone(),
            resource_id,
            repository_key,
            name,
            kind: match content_type.split('/').next() {
                Some("image") => "image",
                Some("video") => "video",
                Some("audio") => "audio",
                _ => "other",
            },
            content_type,
            size,
        });
    }
    Ok(copies)
}

/// A UUID (version 8) made of the hash of `key`.
fn copy_id(key: &str) -> String {
    let digest = Sha256::digest(key.as_bytes());
    let mut bytes = [0_u8; 16];
    bytes.copy_from_slice(&digest[..16]);
    bytes[6] = (bytes[6] & 0x0f) | 0x80;
    bytes[8] = (bytes[8] & 0x3f) | 0x80;
    let hex: String = bytes.iter().map(|b| format!("{b:02x}")).collect();
    format!(
        "{}-{}-{}-{}-{}",
        &hex[..8],
        &hex[8..12],
        &hex[12..16],
        &hex[16..20],
        &hex[20..]
    )
}
