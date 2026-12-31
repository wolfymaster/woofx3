//! The module manifest format: which format a manifest is in, and whether a
//! dated one follows `shared/common/contracts/module-manifest.schema.json`.

mod undated;

use std::sync::LazyLock;

use jsonschema::Validator;
use jsonschema::error::{ValidationError, ValidationErrorKind};
use serde_json::Value;

pub use undated::OFFER_KEY;

const SCHEMA: &str = include_str!("../../../contracts/module-manifest.schema.json");

static SCHEMA_DOCUMENT: LazyLock<Value> =
    LazyLock::new(|| serde_json::from_str(SCHEMA).expect("the committed manifest schema is JSON"));

static VALIDATOR: LazyLock<Validator> = LazyLock::new(|| {
    jsonschema::validator_for(&SCHEMA_DOCUMENT).expect("the committed manifest schema compiles")
});

/// The format a manifest is written in.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ManifestFormat {
    /// No `manifestVersion`: the format from before manifests were dated.
    Undated,
    /// A date this build reads.
    Dated(String),
}

#[derive(Debug, Clone, PartialEq, Eq, thiserror::Error)]
pub enum ManifestError {
    #[error("`manifestVersion` must be a date written as \"YYYY-MM-DD\", not {found}")]
    VersionNotADate { found: String },
    #[error("{}", unknown_version(.found, .known, .min_engine_version.as_deref()))]
    UnknownVersion {
        found: String,
        known: Vec<String>,
        min_engine_version: Option<String>,
    },
    #[error(
        "the manifest names `minEngineVersion` twice: {meta:?} in `meta` and {top:?} at the top"
    )]
    MinEngineVersionDiffers { meta: String, top: String },
    #[error("the manifest does not follow format {version}: {}", .problems.join("; "))]
    Invalid {
        version: String,
        problems: Vec<String>,
    },
    #[error("{reason}")]
    CannotInstall { reason: String },
}

fn unknown_version(found: &str, known: &[String], min_engine_version: Option<&str>) -> String {
    let reads = format!(
        "manifest format {found} is not one this woofx3 reads ({})",
        known.join(", ")
    );
    let newer = known.iter().all(|date| found > date.as_str());
    match (newer, min_engine_version) {
        (false, _) => reads,
        (true, None) => format!("{reads}; update woofx3 to install this module"),
        (true, Some(version)) => {
            format!("{reads}; update woofx3 to {version} or newer to install this module")
        }
    }
}

/// Rewrites a dated manifest as the undated one the engine stores. `None` for a
/// manifest that is undated already, which the caller reads as it is.
pub fn to_undated(manifest: Value) -> Result<Option<Value>, ManifestError> {
    let ManifestFormat::Dated(version) = format_of(&manifest)? else {
        return Ok(None);
    };
    validate(&manifest, &version)?;
    let Value::Object(object) = manifest else {
        return Ok(None);
    };
    undated::rewrite(object).map(|rewritten| Some(Value::Object(rewritten)))
}

/// The dates this build reads, as the schema lists them.
pub fn known_versions() -> Vec<String> {
    SCHEMA_DOCUMENT["properties"]["manifestVersion"]["enum"]
        .as_array()
        .expect("the schema lists the known manifest versions")
        .iter()
        .map(|date| {
            date.as_str()
                .expect("a manifest version is text")
                .to_owned()
        })
        .collect()
}

/// Which format `manifest` is in. Dates match exactly: a reader never falls
/// back to the nearest one.
pub fn format_of(manifest: &Value) -> Result<ManifestFormat, ManifestError> {
    let Some(version) = manifest.get("manifestVersion") else {
        return Ok(ManifestFormat::Undated);
    };
    let date = version
        .as_str()
        .filter(|text| is_date_shaped(text))
        .ok_or_else(|| ManifestError::VersionNotADate {
            found: version.to_string(),
        })?;
    let known = known_versions();
    if known.iter().any(|known_date| known_date == date) {
        return Ok(ManifestFormat::Dated(date.to_owned()));
    }
    Err(ManifestError::UnknownVersion {
        found: date.to_owned(),
        known,
        min_engine_version: min_engine_version(manifest)?.map(str::to_owned),
    })
}

fn is_date_shaped(text: &str) -> bool {
    text.len() == 10
        && text.bytes().enumerate().all(|(i, byte)| match i {
            4 | 7 => byte == b'-',
            _ => byte.is_ascii_digit(),
        })
}

/// The engine release a dated manifest needs. Its place is `meta`, and the
/// top level is read as well. Readable in a format this build does not know,
/// because `meta.minEngineVersion` keeps its place in every dated format.
pub fn min_engine_version(manifest: &Value) -> Result<Option<&str>, ManifestError> {
    let meta = manifest
        .pointer("/meta/minEngineVersion")
        .and_then(Value::as_str);
    let top = manifest.get("minEngineVersion").and_then(Value::as_str);
    match (meta, top) {
        (Some(meta), Some(top)) if meta != top => Err(ManifestError::MinEngineVersionDiffers {
            meta: meta.to_owned(),
            top: top.to_owned(),
        }),
        _ => Ok(meta.or(top)),
    }
}

/// Checks a dated manifest against the schema, reporting every problem.
pub fn validate(manifest: &Value, version: &str) -> Result<(), ManifestError> {
    min_engine_version(manifest)?;
    let problems: Vec<String> = VALIDATOR.iter_errors(manifest).map(describe).collect();
    if problems.is_empty() {
        return Ok(());
    }
    Err(ManifestError::Invalid {
        version: version.to_owned(),
        problems,
    })
}

fn describe(error: ValidationError<'_>) -> String {
    let path = error.instance_path.to_string();
    let place = if path.is_empty() {
        "the top level".to_owned()
    } else {
        path.trim_start_matches('/').to_owned()
    };
    match &error.kind {
        ValidationErrorKind::AdditionalProperties { unexpected } => {
            format!("{place}: unknown name {}", unexpected.join(", "))
        }
        // The only `oneOf` in the schema is how a trigger or action is grouped.
        ValidationErrorKind::OneOfNotValid | ValidationErrorKind::OneOfMultipleValid => format!(
            "{place}: needs exactly one of `category`, `resourceKind` and `internal`, and an internal one cannot be `alsoOutsideApp`"
        ),
        _ => format!("{place}: {error}"),
    }
}
