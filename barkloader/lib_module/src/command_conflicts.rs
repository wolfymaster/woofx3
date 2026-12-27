//! What happens to a module's commands whose names other commands already
//! have: the install stops for the streamer to decide, and starts again with
//! the decisions.

use std::collections::HashMap;

use serde::{Deserialize, Serialize};
use tracing::warn;

use super::db_proxy::CommandRow;
use super::module_manifest::{ModuleManifest, stored_command_name};

/// A module's command whose name another command has. Twirp JSON for
/// `module.CommandConflict`.
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
pub struct CommandConflict {
    pub manifest_id: String,
    pub name: String,
    pub command: String,
    pub command_id: String,
    pub owner_module_id: String,
}

/// The streamer's answer to one `CommandConflict`, as an upload carries it.
/// `command_id` is the command they were asked about: when another one has the
/// name by now, the answer does not apply to it and they are asked again.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub struct CommandDecision {
    pub manifest_id: String,
    pub command_id: String,
    #[serde(flatten)]
    pub action: DecisionAction,
}

#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
#[serde(tag = "action", rename_all = "snake_case")]
pub enum DecisionAction {
    /// The module's steps replace the command's.
    Overwrite,
    /// The module's steps run after the command's.
    Append,
    /// The module's command is registered under this name instead.
    Rename { rename_to: String },
}

/// How an `Overwrite` or `Append` reaches the db. Twirp JSON for
/// `command.CommandDecision`.
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
pub struct CommandDecisionJson {
    pub command_id: String,
    pub command: String,
    pub action: StepsAction,
    pub manifest_id: String,
    pub actions_json: String,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
pub enum StepsAction {
    #[serde(rename = "COMMAND_DECISION_ACTION_OVERWRITE")]
    Overwrite,
    #[serde(rename = "COMMAND_DECISION_ACTION_APPEND")]
    Append,
}

/// What the install does with one manifest command.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum CommandPlacement {
    Register {
        command: String,
    },
    /// Its steps go to the command that has the name.
    GiveSteps {
        command_id: String,
        command: String,
        action: StepsAction,
    },
    /// Nothing is registered: its steps were added to another command by an
    /// earlier install, or its name is taken and there is nobody to ask.
    Skip,
}

#[derive(Debug, thiserror::Error)]
pub enum CommandConflictError {
    #[error("{}", describe(.0))]
    Undecided(Vec<CommandConflict>),
    #[error("command {manifest_id} cannot be renamed to '{rename_to}': {reason}")]
    InvalidName {
        manifest_id: String,
        rename_to: String,
        reason: &'static str,
    },
}

fn describe(conflicts: &[CommandConflict]) -> String {
    let names: Vec<String> = conflicts
        .iter()
        .map(|c| format!("!{}", c.command))
        .collect();
    format!(
        "another command already has the name: {}. Choose what to do with each and install again",
        names.join(", ")
    )
}

/// Places every command of `manifest`, keyed by manifest id, against the
/// commands the engine has. `decisions` is `None` when nobody can be asked:
/// a command whose name is taken is then left out.
pub fn place_commands(
    manifest: &ModuleManifest,
    existing: &[CommandRow],
    decisions: Option<&[CommandDecision]>,
) -> Result<HashMap<String, CommandPlacement>, CommandConflictError> {
    let module_id = manifest.module_key();
    let is_own =
        |row: &CommandRow| row.created_by_type == "MODULE" && row.created_by_ref == module_id;
    let mut placements = HashMap::with_capacity(manifest.commands.len());
    let mut conflicts = Vec::new();

    for cmd in &manifest.commands {
        let declared = cmd.command_name();
        let registered = existing.iter().any(|row| {
            is_own(row)
                && (row.manifest_id == cmd.id
                    || (row.manifest_id.is_empty() && row.command == declared))
        });
        if registered {
            placements.insert(
                cmd.id.clone(),
                CommandPlacement::Register { command: declared },
            );
            continue;
        }
        let added = existing.iter().any(|row| {
            row.additions
                .iter()
                .any(|a| a.module_id == module_id && a.manifest_id == cmd.id)
        });
        if added {
            placements.insert(cmd.id.clone(), CommandPlacement::Skip);
            continue;
        }

        let decision = decisions
            .unwrap_or_default()
            .iter()
            .find(|d| d.manifest_id == cmd.id);
        let command = match decision.map(|d| &d.action) {
            Some(DecisionAction::Rename { rename_to }) => renamed(&cmd.id, rename_to)?,
            _ => declared,
        };
        // A command of this module under an id the manifest no longer declares
        // is no conflict: registering the name gives that row the new id.
        let holder = existing.iter().find(|row| {
            row.command == command
                && !(is_own(row)
                    && !row.manifest_id.is_empty()
                    && !manifest.commands.iter().any(|c| c.id == row.manifest_id))
        });
        let Some(holder) = holder else {
            placements.insert(cmd.id.clone(), CommandPlacement::Register { command });
            continue;
        };
        let action = decision
            .filter(|d| d.command_id == holder.id)
            .and_then(|d| match d.action {
                DecisionAction::Overwrite => Some(StepsAction::Overwrite),
                DecisionAction::Append => Some(StepsAction::Append),
                DecisionAction::Rename { .. } => None,
            });
        if let Some(action) = action {
            placements.insert(
                cmd.id.clone(),
                CommandPlacement::GiveSteps {
                    command_id: holder.id.clone(),
                    command,
                    action,
                },
            );
        } else if decisions.is_none() {
            warn!(
                "module {}: command '{}' left out, another command has the name",
                module_id, command
            );
            placements.insert(cmd.id.clone(), CommandPlacement::Skip);
        } else {
            conflicts.push(CommandConflict {
                manifest_id: cmd.id.clone(),
                name: cmd.name.clone(),
                command,
                command_id: holder.id.clone(),
                owner_module_id: if holder.created_by_type == "MODULE" {
                    holder.created_by_ref.clone()
                } else {
                    String::new()
                },
            });
        }
    }

    if conflicts.is_empty() {
        Ok(placements)
    } else {
        Err(CommandConflictError::Undecided(conflicts))
    }
}

/// `rename_to` as it is stored. Refuses what db-proxy would refuse later, when
/// the install has already written (`commandSubjectSegment` in
/// db/app/services/command_workflow.go).
fn renamed(manifest_id: &str, rename_to: &str) -> Result<String, CommandConflictError> {
    let invalid = |reason| CommandConflictError::InvalidName {
        manifest_id: manifest_id.to_string(),
        rename_to: rename_to.to_string(),
        reason,
    };
    let command = stored_command_name(rename_to.trim());
    if command.is_empty() {
        return Err(invalid("the name is empty"));
    }
    if command.contains(|c: char| c.is_whitespace() || matches!(c, '.' | '*' | '>')) {
        return Err(invalid("a name cannot contain spaces, '.', '*' or '>'"));
    }
    Ok(command)
}

#[cfg(test)]
mod tests {
    use super::super::db_proxy::CommandAdditionRow;
    use super::*;

    fn manifest() -> ModuleManifest {
        serde_json::from_value(serde_json::json!({
            "id": "spotify", "name": "Spotify Songs", "version": "1.0.0",
            "commands": [{ "id": "sr", "name": "Song request", "pattern": "!Song", "type": "prefix" }]
        }))
        .expect("manifest")
    }

    fn row(id: &str, command: &str, module: Option<(&str, &str)>) -> CommandRow {
        let (created_by_type, created_by_ref, manifest_id) = match module {
            Some((module, manifest_id)) => ("MODULE", module, manifest_id),
            None => ("USER", "", ""),
        };
        CommandRow {
            id: id.to_string(),
            command: command.to_string(),
            created_by_type: created_by_type.to_string(),
            created_by_ref: created_by_ref.to_string(),
            manifest_id: manifest_id.to_string(),
            additions: vec![],
        }
    }

    fn decide(command_id: &str, action: DecisionAction) -> CommandDecision {
        CommandDecision {
            manifest_id: "sr".to_string(),
            command_id: command_id.to_string(),
            action,
        }
    }

    fn rename(to: &str) -> DecisionAction {
        DecisionAction::Rename {
            rename_to: to.to_string(),
        }
    }

    fn register(command: &str) -> CommandPlacement {
        CommandPlacement::Register {
            command: command.to_string(),
        }
    }

    #[test]
    fn test_place_commands() {
        let own = row("own", "song", None);
        let mut added = row("own", "song", None);
        added.additions = vec![CommandAdditionRow {
            module_id: "spotify".to_string(),
            manifest_id: "sr".to_string(),
        }];
        let give = |action| CommandPlacement::GiveSteps {
            command_id: "own".to_string(),
            command: "song".to_string(),
            action,
        };
        let cases = [
            ("a free name", vec![], Some(vec![]), register("song")),
            (
                "nobody to ask",
                vec![own.clone()],
                None,
                CommandPlacement::Skip,
            ),
            (
                "registered before and renamed since",
                vec![row("mine", "play", Some(("spotify", "sr"))), own.clone()],
                Some(vec![]),
                register("song"),
            ),
            (
                "registered before ids were recorded",
                vec![row("mine", "song", Some(("spotify", "")))],
                Some(vec![]),
                register("song"),
            ),
            (
                "held by a command this version drops",
                vec![row("mine", "song", Some(("spotify", "old")))],
                Some(vec![]),
                register("song"),
            ),
            (
                "added by an earlier install",
                vec![added],
                Some(vec![]),
                CommandPlacement::Skip,
            ),
            (
                "overwrite",
                vec![own.clone()],
                Some(vec![decide("own", DecisionAction::Overwrite)]),
                give(StepsAction::Overwrite),
            ),
            (
                "append",
                vec![own.clone()],
                Some(vec![decide("own", DecisionAction::Append)]),
                give(StepsAction::Append),
            ),
            (
                "rename",
                vec![own],
                Some(vec![decide("own", rename("!Play"))]),
                register("play"),
            ),
        ];
        for (case, existing, decisions, want) in cases {
            let placed = place_commands(&manifest(), &existing, decisions.as_deref())
                .unwrap_or_else(|e| panic!("{case}: {e}"));
            assert_eq!(placed["sr"], want, "{case}");
        }
    }

    #[test]
    fn test_place_commands_asks() {
        let own = row("own", "song", None);
        let taken = row("theirs", "play", Some(("youtube", "yt")));
        let cases = [
            ("no answer yet", vec![], "song", "own", ""),
            (
                "an answer about another command",
                vec![decide("gone", DecisionAction::Overwrite)],
                "song",
                "own",
                "",
            ),
            (
                "renamed to a taken name",
                vec![decide("own", rename("play"))],
                "play",
                "theirs",
                "youtube",
            ),
        ];
        for (case, decisions, command, command_id, owner) in cases {
            let err = place_commands(&manifest(), &[own.clone(), taken.clone()], Some(&decisions))
                .expect_err(case);
            let CommandConflictError::Undecided(conflicts) = err else {
                panic!("{case}: {err}");
            };
            assert_eq!(
                conflicts,
                vec![CommandConflict {
                    manifest_id: "sr".to_string(),
                    name: "Song request".to_string(),
                    command: command.to_string(),
                    command_id: command_id.to_string(),
                    owner_module_id: owner.to_string(),
                }],
                "{case}"
            );
        }
    }

    #[test]
    fn test_place_commands_refuses_a_name_chat_cannot_match() {
        for name in ["", "!", "two words", "a.b"] {
            let decisions = [decide("own", rename(name))];
            let result = place_commands(&manifest(), &[], Some(&decisions));
            assert!(
                matches!(result, Err(CommandConflictError::InvalidName { .. })),
                "{name:?}"
            );
        }
    }

    #[test]
    fn test_decisions_read_from_an_upload() {
        let decisions: Vec<CommandDecision> = serde_json::from_str(
            r#"[{"manifest_id":"sr","command_id":"own","action":"append"},
                {"manifest_id":"sr","command_id":"own","action":"rename","rename_to":"play"}]"#,
        )
        .expect("decisions");
        assert_eq!(
            decisions,
            vec![
                decide("own", DecisionAction::Append),
                decide("own", rename("play"))
            ]
        );
    }
}
