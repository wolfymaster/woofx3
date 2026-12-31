use std::str::FromStr;

use anyhow::{Error, Result, anyhow};

use super::module_manifest::ModuleManifest;

#[derive(Debug, Clone)]
pub enum ModuleValidProgramKind {
    Js,
    Lua,
}

#[derive(Debug, Clone)]
pub enum ModuleValidManifestKind {
    Json,
    Yaml,
}

#[derive(Debug, Clone)]
pub enum ModuleFileKind {
    MANIFEST(ModuleValidManifestKind),
    PROGRAM(ModuleValidProgramKind),
    /// Static assets (html, css, images, fonts, …) stored with this file extension.
    ASSET(String),
}

impl ModuleFileKind {
    pub fn is_manifest(&self) -> bool {
        matches!(self, ModuleFileKind::MANIFEST(_))
    }
}

/// The file extension the kind was read from.
impl std::fmt::Display for ModuleFileKind {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            ModuleFileKind::PROGRAM(ModuleValidProgramKind::Js) => f.write_str("js"),
            ModuleFileKind::PROGRAM(ModuleValidProgramKind::Lua) => f.write_str("lua"),
            ModuleFileKind::MANIFEST(ModuleValidManifestKind::Json) => f.write_str("json"),
            ModuleFileKind::MANIFEST(ModuleValidManifestKind::Yaml) => f.write_str("yaml"),
            ModuleFileKind::ASSET(ext) => f.write_str(ext),
        }
    }
}

impl FromStr for ModuleFileKind {
    type Err = Error;
    fn from_str(s: &str) -> Result<Self, Self::Err> {
        match s.to_lowercase().trim() {
            "js" => Ok(ModuleFileKind::PROGRAM(ModuleValidProgramKind::Js)),
            "lua" => Ok(ModuleFileKind::PROGRAM(ModuleValidProgramKind::Lua)),
            "json" => Ok(ModuleFileKind::MANIFEST(ModuleValidManifestKind::Json)),
            "yaml" => Ok(ModuleFileKind::MANIFEST(ModuleValidManifestKind::Yaml)),
            "yml" => Ok(ModuleFileKind::MANIFEST(ModuleValidManifestKind::Yaml)),
            "zip" => Err(anyhow!("zip is handled separately")),
            other => Ok(ModuleFileKind::ASSET(other.to_string())),
        }
    }
}

impl From<&ModuleFileKind> for String {
    fn from(k: &ModuleFileKind) -> String {
        k.to_string()
    }
}

#[derive(Debug)]
pub struct ModuleFile {
    pub name: String,
    pub kind: ModuleFileKind,
    pub contents: Vec<u8>,
}

impl ModuleFile {
    pub fn new(name: String, kind: ModuleFileKind, contents: Vec<u8>) -> Self {
        Self {
            name,
            kind,
            contents,
        }
    }

    pub fn parse_as_manifest(&self) -> Result<ModuleManifest> {
        match &self.kind {
            ModuleFileKind::MANIFEST(manifest_kind) => self.parse_manifest_by_kind(manifest_kind),
            _ => Err(anyhow!("File '{}' is not a manifest", self.name)),
        }
    }

    fn parse_manifest_by_kind(&self, kind: &ModuleValidManifestKind) -> Result<ModuleManifest> {
        let content_str = std::str::from_utf8(&self.contents)
            .map_err(|_| anyhow!("File '{}' contents are not valid UTF-8", self.name))?;

        // One that is not even JSON or YAML is left to the parse below, whose
        // error names the line.
        let value: Option<serde_json::Value> = match kind {
            ModuleValidManifestKind::Json => serde_json::from_str(content_str).ok(),
            ModuleValidManifestKind::Yaml => serde_yaml::from_str(content_str).ok(),
        };
        if let Some(value) = value
            && let Some(undated) = woofx3_modulemanifest::to_undated(value)
                .map_err(|e| anyhow!("Manifest '{}': {}", self.name, e))?
        {
            return serde_json::from_value(undated)
                .map_err(|e| anyhow!("Failed to parse manifest '{}': {}", self.name, e));
        }

        match kind {
            ModuleValidManifestKind::Json => serde_json::from_str(content_str)
                .map_err(|e| anyhow!("Failed to parse JSON manifest '{}': {}", self.name, e)),
            ModuleValidManifestKind::Yaml => serde_yaml::from_str(content_str)
                .map_err(|e| anyhow!("Failed to parse YAML manifest '{}': {}", self.name, e)),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn parse(kind: ModuleValidManifestKind, contents: &str) -> Result<ModuleManifest> {
        ModuleFile::new(
            "manifest".to_owned(),
            ModuleFileKind::MANIFEST(kind),
            contents.as_bytes().to_vec(),
        )
        .parse_as_manifest()
    }

    const UNDATED: &str = r#"{
        "id": "sample", "name": "Sample", "version": "1.0.0", "description": "A sample.",
        "category": "tools", "minEngineVersion": "0.105.0",
        "triggers": [{
            "id": "followed", "name": "Followed", "type": "eventbus", "event": "follow.received",
            "taxonomy": ["platform.twitch", "alert.follow"],
            "schema": [{ "id": "name", "label": "Name", "type": "text" }]
        }]
    }"#;

    #[test]
    fn test_parse_as_manifest_reads_a_dated_manifest_as_its_undated_twin() {
        let yaml = r#"
manifestVersion: 2026-12-31
meta:
  id: sample
  name: Sample
  version: 1.0.0
  description: A sample.
  category: tools
  minEngineVersion: 0.105.0
triggers:
  - id: followed
    name: Followed
    type: eventbus
    event: follow.received
    category: follow.received
    platform: twitch
    settings:
      - { id: name, label: Name, type: text }
"#;
        let value: serde_json::Value = serde_yaml::from_str(yaml).expect("yaml");
        let undated = parse(ModuleValidManifestKind::Json, UNDATED).expect("undated parses");
        let stored = serde_json::to_string(&undated).expect("serializes");
        for (kind, contents) in [
            (ModuleValidManifestKind::Yaml, yaml.to_owned()),
            (ModuleValidManifestKind::Json, value.to_string()),
        ] {
            let dated = parse(kind, &contents).expect("dated parses");
            assert_eq!(serde_json::to_string(&dated).expect("serializes"), stored);
            assert_eq!(
                dated.compute_module_key(b"x"),
                undated.compute_module_key(b"x")
            );
        }
    }

    #[test]
    fn test_parse_as_manifest_ignores_an_unknown_name_only_when_undated() {
        let undated = UNDATED.replacen('{', r#"{ "typo": 1,"#, 1);
        parse(ModuleValidManifestKind::Json, &undated).expect("an undated typo is ignored");

        let dated = r#"{ "manifestVersion": "2026-12-31", "typo": 1, "meta": {
            "id": "s", "name": "S", "version": "1.0.0", "description": "S.", "category": "tools" } }"#;
        let error = parse(ModuleValidManifestKind::Json, dated)
            .expect_err("refused")
            .to_string();
        assert!(error.contains("unknown name typo"), "{error}");
    }

    #[test]
    fn test_parse_as_manifest_names_the_line_of_broken_json() {
        let error = parse(ModuleValidManifestKind::Json, "{\n  \"id\": }")
            .expect_err("refused")
            .to_string();
        assert!(error.contains("line 2"), "{error}");
    }
}
