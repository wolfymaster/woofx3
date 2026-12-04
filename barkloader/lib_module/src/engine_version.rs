//! The engine release a module version needs (`minEngineVersion`) and the
//! release this engine is.

use anyhow::{Result, anyhow};
use semver::Version;

/// The release the running engine reports (`WOOFX3_VERSION`, or `version` in
/// `.woofx3.json`).
///
/// An engine without a semver release (a dev build reports `dev`, a CI build
/// an arbitrary label) holds `None` and enforces nothing: refusing every
/// module that declares a minimum would make such an engine unusable for
/// developing one. `from_release` says so when it falls back.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct EngineVersion(Option<Version>);

impl EngineVersion {
    /// `release` is the engine's reported release: a semver version, with or
    /// without the `v` of a release tag.
    pub fn from_release(release: &str) -> Self {
        let trimmed = release.trim();
        match Version::parse(trimmed.strip_prefix('v').unwrap_or(trimmed)) {
            Ok(version) => EngineVersion(Some(version)),
            Err(_) => {
                tracing::warn!(
                    release = %trimmed,
                    "engine release is not semver; modules' minEngineVersion is not enforced"
                );
                EngineVersion(None)
            }
        }
    }

    /// An engine that enforces no minimum.
    pub fn unversioned() -> Self {
        EngineVersion(None)
    }

    /// Fails when `min_engine_version` (a module's manifest field) is above
    /// this engine's release. Semver ordering applies as written: a
    /// prerelease of 0.88.0 is below 0.88.0, so it does not satisfy it.
    pub fn check(&self, module_id: &str, min_engine_version: Option<&str>) -> Result<()> {
        let (Some(raw), Some(engine)) = (min_engine_version, &self.0) else {
            return Ok(());
        };
        let required = parse_min_engine_version(raw)?;
        if precedence(&required) > precedence(engine) {
            return Err(anyhow!(
                "module {module_id:?} requires engine {required} or newer, but this engine is {engine}"
            ));
        }
        Ok(())
    }
}

/// Semver precedence ignores build metadata, which `Version`'s own ordering
/// does not.
fn precedence(version: &Version) -> Version {
    Version {
        build: semver::BuildMetadata::EMPTY,
        ..version.clone()
    }
}

/// The shape of a `minEngineVersion`: one exact semver version, not a range,
/// with no `v` prefix and no surrounding whitespace.
pub fn parse_min_engine_version(raw: &str) -> Result<Version> {
    Version::parse(raw).map_err(|e| {
        anyhow!("`minEngineVersion` {raw:?} is not a semver version such as \"0.88.0\": {e}")
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_check_accepts_and_refuses() {
        let cases = [
            ("0.88.0", None, true),
            ("0.88.0", Some("0.88.0"), true),
            ("0.88.1", Some("0.88.0"), true),
            ("v0.89.0", Some("0.88.0"), true),
            ("0.88.0", Some("0.88.1"), false),
            ("0.88.0", Some("1.0.0"), false),
            ("0.88.0-rc.1", Some("0.88.0"), false),
            ("0.88.0", Some("0.88.0-rc.1"), true),
            ("0.88.0", Some("0.88.0+build.5"), true),
            ("dev", Some("99.0.0"), true),
            ("", Some("99.0.0"), true),
        ];
        for (engine, min, ok) in cases {
            let result = EngineVersion::from_release(engine).check("shop", min);
            assert_eq!(
                result.is_ok(),
                ok,
                "engine {engine:?} min {min:?}: {result:?}"
            );
        }
    }

    #[test]
    fn test_check_refusal_names_module_and_both_versions() {
        let err = EngineVersion::from_release("v0.88.0")
            .check("shop", Some("0.90.0"))
            .expect_err("newer than the engine")
            .to_string();
        assert!(err.contains("\"shop\""), "{err}");
        assert!(err.contains("0.90.0"), "{err}");
        assert!(err.contains("0.88.0"), "{err}");
    }

    #[test]
    fn test_parse_min_engine_version_rejects_malformed() {
        for raw in [
            "", "0.88", "v0.88.0", " 0.88.0", "^0.88.0", ">=0.88.0", "latest", "0.88.0.1", "1.x",
        ] {
            assert!(parse_min_engine_version(raw).is_err(), "{raw:?}");
        }
        for raw in ["0.88.0", "1.0.0-rc.1", "1.2.3+meta"] {
            assert!(parse_min_engine_version(raw).is_ok(), "{raw:?}");
        }
    }
}
