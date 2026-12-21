//! Where each kind of installed module file lives in the repository, and
//! which of those a browser may fetch.
//!
//! Install writes keys through [`ModuleDirectory::repository_key`] and the
//! public asset route decides what to serve through
//! [`ModuleDirectory::is_browser_served`], so the two cannot drift: a new
//! directory must be added here, and the exhaustive `match` forces a decision
//! on whether it is public.

use anyhow::{Result, anyhow};

use super::module_manifest::normalize_rel_path;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum ModuleDirectory {
    Functions,
    Widgets,
    Themes,
    Assets,
}

impl ModuleDirectory {
    pub const ALL: [ModuleDirectory; 4] = [
        ModuleDirectory::Functions,
        ModuleDirectory::Widgets,
        ModuleDirectory::Themes,
        ModuleDirectory::Assets,
    ];

    pub const fn name(self) -> &'static str {
        match self {
            ModuleDirectory::Functions => "functions",
            ModuleDirectory::Widgets => "widgets",
            ModuleDirectory::Themes => "themes",
            ModuleDirectory::Assets => "assets",
        }
    }

    /// Function sources are the module author's paid code and must never
    /// leave the engine; everything else is rendered by a browser.
    pub const fn is_browser_served(self) -> bool {
        match self {
            ModuleDirectory::Functions => false,
            ModuleDirectory::Widgets | ModuleDirectory::Themes | ModuleDirectory::Assets => true,
        }
    }

    /// Exact, case-sensitive match: storage keys are case-sensitive, so a
    /// differently cased directory is a different, unserved directory.
    pub fn from_name(name: &str) -> Option<Self> {
        Self::ALL.into_iter().find(|d| d.name() == name)
    }

    /// `modules/{module_key}/{version_dir}/{directory}/{rel}`; `rel` is
    /// normalized and must not be empty.
    pub fn repository_key(self, module_key: &str, version_dir: &str, rel: &str) -> Result<String> {
        let rel = normalize_rel_path(rel)?;
        if rel.is_empty() {
            return Err(anyhow!("{} file path must not be empty", self.name()));
        }
        Ok(format!(
            "modules/{module_key}/{version_dir}/{}/{rel}",
            self.name()
        ))
    }

    /// A manifest path for a file whose directory is fixed by its kind (a
    /// function or an asset) must already start with that directory, so
    /// where a file is stored never depends on what its author chose.
    pub fn require_path_inside(self, manifest_path: &str, ctx: &str) -> Result<()> {
        let rel = normalize_rel_path(manifest_path)?;
        let inside = rel
            .strip_prefix(self.name())
            .and_then(|rest| rest.strip_prefix('/'))
            .is_some_and(|rest| !rest.is_empty());
        if inside {
            Ok(())
        } else {
            Err(anyhow!(
                "{ctx} must be a file inside `{}/`, got {:?}",
                self.name(),
                manifest_path
            ))
        }
    }
}

/// Whether a repository key under `modules/` is a file in a browser-served
/// directory beneath its version directory. Keys outside `modules/` are not
/// this module's concern and report `false`.
pub fn is_browser_served_module_key(key: &str) -> bool {
    let Some(rest) = key.strip_prefix("modules/") else {
        return false;
    };
    let mut segments = rest.split('/');
    let directory = segments.nth(2).and_then(ModuleDirectory::from_name);
    directory.is_some_and(ModuleDirectory::is_browser_served)
        && segments.next().is_some_and(|file| !file.is_empty())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_directory_names_round_trip() {
        for directory in ModuleDirectory::ALL {
            assert_eq!(
                ModuleDirectory::from_name(directory.name()),
                Some(directory)
            );
        }
        assert_eq!(ModuleDirectory::from_name("Functions"), None);
        assert_eq!(ModuleDirectory::from_name("src"), None);
    }

    #[test]
    fn test_only_functions_are_private() {
        let private: Vec<_> = ModuleDirectory::ALL
            .into_iter()
            .filter(|d| !d.is_browser_served())
            .collect();
        assert_eq!(private, [ModuleDirectory::Functions]);
    }

    #[test]
    fn test_repository_key_shapes() {
        assert_eq!(
            ModuleDirectory::Widgets
                .repository_key("m1", "v1", "w1/index.html")
                .unwrap(),
            "modules/m1/v1/widgets/w1/index.html"
        );
        assert!(
            ModuleDirectory::Assets
                .repository_key("m1", "v1", "../x")
                .is_err()
        );
        assert!(
            ModuleDirectory::Assets
                .repository_key("m1", "v1", "")
                .is_err()
        );
    }

    #[test]
    fn test_require_path_inside_table() {
        let cases = [
            (ModuleDirectory::Functions, "functions/f.lua", true),
            (ModuleDirectory::Functions, "./functions/a/f.lua", true),
            (ModuleDirectory::Functions, "assets/f.lua", false),
            (ModuleDirectory::Functions, "widgets/w/f.lua", false),
            (ModuleDirectory::Functions, "f.lua", false),
            (ModuleDirectory::Functions, "functions", false),
            (ModuleDirectory::Functions, "functions/", false),
            (ModuleDirectory::Functions, "functionsx/f.lua", false),
            (ModuleDirectory::Functions, "Functions/f.lua", false),
            (ModuleDirectory::Assets, "assets/bell.mp3", true),
            (ModuleDirectory::Assets, "functions/f.lua", false),
        ];
        for (directory, path, ok) in cases {
            assert_eq!(
                directory.require_path_inside(path, "path").is_ok(),
                ok,
                "{directory:?} {path:?}"
            );
        }
    }

    #[test]
    fn test_browser_served_module_key_table() {
        let cases = [
            ("modules/m1/v1/widgets/w1/index.html", true),
            ("modules/m1/v1/themes/neon/neon.css", true),
            ("modules/m1/v1/assets/bell.mp3", true),
            ("modules/m1/v1/functions/poll.js", false),
            ("modules/m1/v1/manifest.json", false),
            ("modules/m1/v1/assets", false),
            ("modules/m1/v1/assets/", false),
            ("modules/m1/v1", false),
            ("user/r1/a.png", false),
        ];
        for (key, served) in cases {
            assert_eq!(is_browser_served_module_key(key), served, "{key:?}");
        }
    }
}
