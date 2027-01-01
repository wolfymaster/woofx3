//! Two-pass manifest validation.
//!
//! Pass 1 builds per-kind symbol tables of canonical ids, enforcing the
//! hard rules of the contract documented in `docs/contracts/module-manifest/index.md`:
//!
//!   - top-level `id` is required, non-empty, and a valid id segment
//!   - every resource (`triggers`, `actions`, `functions`, `commands`,
//!     `workflows`, `widgets`) has a non-empty `id` matching
//!     `[A-Za-z0-9._-]+`
//!   - within each kind, canonical ids are unique
//!
//! Pass 2 resolves intra-manifest references — the `function` field of
//! `function`-typed actions, `workflows[].trigger`,
//! `workflows[].steps[].action`, `commands[].workflow`,
//! `commands[].actions[].action` — to canonical
//! ids, either via the local symbol tables or by accepting an
//! already-canonical id verbatim
//! (cross-module references).
//!
//! On success, returns a [`ResolvedManifest`] that the install path can
//! iterate alongside the original manifest. Any failure aborts install
//! before any database or file-system side effect runs.

use anyhow::{Result, anyhow};
use std::cmp::Reverse;
use std::collections::{BinaryHeap, HashMap, HashSet};

use super::canonical_id::{
    CANONICAL_ID_SEPARATOR, CanonicalId, ResourceKind, looks_like_canonical_id, validate_segment,
};
use super::contracts::categories::{CATEGORIES, Category, EntryKind};
use super::db_proxy_client::ModuleDbProxy;
use super::local_endpoint::LocalDiscover;
use super::module_layout::ModuleDirectory;
use super::module_manifest::{
    COMPARISON_OPERATORS, CONFIG_FIELD_TYPES, DATA_SHAPE_DETAILS_MAX, DATA_SHAPE_FIELD_TYPES,
    DATA_SHAPE_IDENTITIES, DATA_SHAPE_IDENTITY_FIELD_TYPES, DATA_SHAPE_OPTION_FIELD_TYPES,
    DATABASE_COLUMNS_SOURCE, DATABASE_RESOURCE_KIND, DATABASE_VALUES_FIELD_TYPE,
    DEADLINES_MAX_PENDING_CAP, ENVELOPE_PATHS, EVENT_ENVELOPE_SCOPE, HOST_EFFECT_KINDS,
    HOST_TRANSITION_KINDS, LIST_ITEM_FIELD_TYPES, ManifestAction, ManifestActionImpl,
    ManifestAsset, ManifestCommand, ManifestConfigField, ManifestDataShape, ManifestDataShapeField,
    ManifestFunction, ManifestOffer, ManifestResourceKind, ManifestSetting, ManifestStepKind,
    ManifestTheme, ManifestTrigger, ManifestWidgetBehaviorKind, ManifestWorkflow,
    ManifestWorkflowStep, ModuleManifest, ModuleWidget, SECRET_SETTING_TYPE, THEME_FIELD_TYPE,
    URL_SETTING_TYPE, WEBHOOK_EVENT_PREFIX, WEBHOOK_TRIGGER_TYPE, WIDGET_BEHAVIOR_LABEL_MAX,
    WIDGET_SURFACES,
};
use super::resource_kind_ref::parse_kind_ref;
use super::theme::{self, InstalledModule};
use woofx3_cloudevents::messages_gen::ModuleFieldOptionsRequestType;
use woofx3_eventrules::{
    Provenance, RefusalCode, RulesError, is_engine_event, may_claim, may_declare, may_keep,
    platform_gateway,
};

/// Resolved action implementation. Mirrors `ManifestActionImpl` but
/// carries fully-resolved canonical ids ready for persistence.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ResolvedActionImpl {
    /// `type: "function"` — function reference resolved to a canonical id.
    Function { canonical_function_id: CanonicalId },
    /// `type: "native"` — an engine handler name. Nothing to resolve: the
    /// handler lives in the workflow engine, not in this manifest.
    Native { handler: String },
}

#[derive(Debug, Clone)]
pub struct ResolvedTrigger {
    pub canonical_id: CanonicalId,
}

#[derive(Debug, Clone)]
pub struct ResolvedAction {
    pub canonical_id: CanonicalId,
    pub implementation: ResolvedActionImpl,
}

#[derive(Debug, Clone)]
pub struct ResolvedFunction {
    pub canonical_id: CanonicalId,
}

#[derive(Debug, Clone)]
pub struct ResolvedCommand {
    pub canonical_id: CanonicalId,
    pub workflow: Option<CanonicalId>,
    /// The action each of the command's `actions` names, index for index.
    pub step_actions: Vec<Option<CanonicalId>>,
}

/// What a workflow binds to, and therefore whether it creates a dependency.
///
/// The distinction is the whole reason both forms exist: naming a declaration
/// is a promise that it stays installed, and naming an event is not.
#[derive(Debug, Clone)]
pub enum WorkflowTriggerRef {
    /// A declared trigger, by canonical id. A hard dependency: the owning
    /// module must already be installed, and uninstalling it is refused
    /// while this workflow exists.
    Resource(CanonicalId),
    /// A bare event type (`follow.received`). No dependency: whichever module
    /// emits it, at whatever version, satisfies this. The emitting module can
    /// be installed, removed and reinstalled without touching the workflow.
    Event(String),
}

impl WorkflowTriggerRef {
    /// The canonical id this binds to, or `None` for an event binding.
    /// `None` is what keeps a soft binding out of the dependency graph.
    pub fn as_resource(&self) -> Option<&CanonicalId> {
        match self {
            Self::Resource(id) => Some(id),
            Self::Event(_) => None,
        }
    }
}

#[derive(Debug, Clone)]
pub struct ResolvedWorkflow {
    pub canonical_id: CanonicalId,
    pub trigger: WorkflowTriggerRef,
    pub step_actions: Vec<Option<CanonicalId>>,
}

#[derive(Debug, Clone)]
pub struct ResolvedWidget {
    pub canonical_id: CanonicalId,
}

#[derive(Debug, Clone)]
pub struct ResolvedAsset {
    pub canonical_id: CanonicalId,
}

#[derive(Debug, Clone)]
pub struct ResolvedModuleTheme {
    pub canonical_id: CanonicalId,
}

#[derive(Debug, Clone)]
pub struct ResolvedManifest {
    pub module_id: String,
    pub provenance: InstallProvenance,
    pub triggers: Vec<ResolvedTrigger>,
    pub actions: Vec<ResolvedAction>,
    pub functions: Vec<ResolvedFunction>,
    pub commands: Vec<ResolvedCommand>,
    pub workflows: Vec<ResolvedWorkflow>,
    pub widgets: Vec<ResolvedWidget>,
    pub assets: Vec<ResolvedAsset>,
    pub themes: Vec<ResolvedModuleTheme>,
}

/// The module id every bundled ("built-in") declaration lives under.
///
/// One id, one exact string. Bundled declarations are added by editing this
/// module's manifest, not by minting new ids, so there is no reservation list
/// to keep in step with them.
pub const SYSTEM_MODULE_ID: &str = "woofx3";

/// Who is installing.
///
/// Every install path that exists today is a user upload. The bundled-module
/// reconciler introduced later boots its embedded archives as `System`; this
/// exists now so the reservation below is enforceable the moment it does,
/// rather than being a comment claiming an enforcement that is not there.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum InstallProvenance {
    User,
    System,
}

impl From<InstallProvenance> for Provenance {
    fn from(provenance: InstallProvenance) -> Self {
        match provenance {
            InstallProvenance::User => Provenance::User,
            InstallProvenance::System => Provenance::System,
        }
    }
}

/// The namespace that keeps a module of `provenance` with id `module_id`
/// from declaring `event` as a bus-fired trigger, or `None` when it may.
///
/// A webhook handler may publish any event type its module declares, so
/// declaring a reserved one would let an upload command the engine or forge
/// a fact the engine asserts (see docs/contracts/engine-integrity.md). The
/// event rules' `may_declare` decides; every namespace matches as a prefix.
pub(crate) fn declared_event_reservation(
    event: &str,
    module_id: &str,
    provenance: InstallProvenance,
) -> Option<String> {
    match may_keep(module_id, event, provenance.into()) {
        Ok(()) => None,
        Err(RulesError::Refused {
            namespace: Some(namespace),
            ..
        }) => Some(namespace.to_string()),
        Err(refusal) => Some(refusal.to_string()),
    }
}

/// Canonical ids of the actions only a system module may put in a workflow or
/// command: declared `systemOnly` by a bundled module.
///
/// Built from the bundled manifests rather than read back from the db, because
/// only a system module may declare the flag (see `validate_with_provenance`),
/// and every system module is embedded in the running binary.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct SystemOnlyActions(HashSet<String>);

impl SystemOnlyActions {
    pub fn from_manifests<'a>(
        manifests: impl IntoIterator<Item = &'a ModuleManifest>,
    ) -> Result<Self> {
        let mut ids = HashSet::new();
        for manifest in manifests {
            let module_id = require_module_id(manifest)?;
            for action in manifest.actions.iter().filter(|a| a.system_only) {
                ids.insert(
                    CanonicalId::new(&module_id, ResourceKind::Action, &action.id)?.to_string(),
                );
            }
        }
        Ok(Self(ids))
    }

    pub fn contains(&self, canonical_id: &CanonicalId) -> bool {
        self.0.contains(&canonical_id.to_string())
    }
}

/// Refuse a module that is not a system module when one of its workflow steps
/// or command actions names a `systemOnly` action.
///
/// Such an action does something the engine withholds from module code -- a
/// timeout, a stream title change -- and a workflow a module ships runs with
/// the module's say-so rather than the streamer's. See
/// docs/contracts/engine-integrity.md.
pub fn refuse_system_only_references(
    resolved: &ResolvedManifest,
    provenance: InstallProvenance,
    system_only: &SystemOnlyActions,
) -> Result<()> {
    if provenance == InstallProvenance::System {
        return Ok(());
    }
    let workflow_refs = resolved.workflows.iter().flat_map(|wf| {
        wf.step_actions
            .iter()
            .enumerate()
            .filter_map(move |(si, action)| {
                Some((
                    format!("workflow '{}' step #{si}", wf.canonical_id.resource_id()),
                    action.as_ref()?,
                ))
            })
    });
    let command_refs = resolved.commands.iter().flat_map(|cmd| {
        cmd.step_actions
            .iter()
            .enumerate()
            .filter_map(move |(si, action)| {
                Some((
                    format!("command '{}' action #{si}", cmd.canonical_id.resource_id()),
                    action.as_ref()?,
                ))
            })
    });
    for (label, action) in workflow_refs.chain(command_refs) {
        if system_only.contains(action) {
            return Err(anyhow!(
                "{label}: action '{action}' is reserved for system modules; an uploaded module cannot use it"
            ));
        }
    }
    Ok(())
}

/// Step ids are the names an author's own `${id.field}` references,
/// `dependsOn`, `onTrue` and `onFalse` resolve against. A duplicate makes a
/// reference ambiguous and a dangling one makes the graph unsatisfiable --
/// both of which otherwise surface as a step that quietly does nothing.
fn validate_step_references(label: &str, steps: &[ManifestWorkflowStep]) -> Result<()> {
    let mut declared: HashSet<&str> = HashSet::new();
    for (si, step) in steps.iter().enumerate() {
        let Some(id) = step.id.as_deref().map(str::trim).filter(|s| !s.is_empty()) else {
            continue;
        };
        if !declared.insert(id) {
            return Err(anyhow!("{label} #{si}: duplicate step id {id:?}"));
        }
    }
    for (si, step) in steps.iter().enumerate() {
        let (on_true, on_false): (&[String], &[String]) = match &step.kind {
            ManifestStepKind::Condition {
                on_true, on_false, ..
            } => (on_true, on_false),
            ManifestStepKind::Action { .. } => (&[], &[]),
        };
        for (field, targets) in [
            ("dependsOn", step.depends_on.as_slice()),
            ("onTrue", on_true),
            ("onFalse", on_false),
        ] {
            // Not trimmed: the engine matches these against ids verbatim.
            for target in targets {
                if !declared.contains(target.as_str()) {
                    return Err(anyhow!(
                        "{label} #{si}: {field} {target:?} names no step here. \
                         Only steps with an explicit `id` can be named."
                    ));
                }
                if step.id.as_deref() == Some(target.as_str()) {
                    return Err(anyhow!("{label} #{si}: {field} names the step itself"));
                }
            }
        }
    }
    Ok(())
}

/// Validate a user-uploaded manifest and resolve all intra-manifest references.
///
/// The provenance-free entry point, because every caller today is a user
/// upload. `validate_with_provenance` is the one to reach for from a system
/// installer.
pub fn validate(manifest: &ModuleManifest) -> Result<ResolvedManifest> {
    validate_with_provenance(manifest, InstallProvenance::User)
}

/// Validate the manifest and resolve all intra-manifest references, enforcing
/// the rules that depend on who is installing.
pub fn validate_with_provenance(
    manifest: &ModuleManifest,
    provenance: InstallProvenance,
) -> Result<ResolvedManifest> {
    let module_id = require_module_id(manifest)?;

    if let Some(raw) = &manifest.min_engine_version {
        crate::engine_version::parse_min_engine_version(raw)?;
    }

    // Exact match, deliberately: `woofx3party` is an ordinary id and installs
    // normally. A prefix or substring test would quietly deny ids nobody
    // reserved.
    if module_id == SYSTEM_MODULE_ID && provenance != InstallProvenance::System {
        return Err(anyhow!(
            "module id {SYSTEM_MODULE_ID:?} is reserved for bundled system modules and cannot be installed from an upload"
        ));
    }

    if let Some(claimed) = &manifest.event_namespace {
        may_claim(claimed).map_err(|refusal| {
            anyhow!(
                "`eventNamespace` {claimed:?}: {}",
                describe_claim_refusal(&refusal)
            )
        })?;
    }

    // A `native` action names a handler compiled into the engine. Letting an
    // upload do that would turn a manifest into a way to bind workflow steps
    // to arbitrary engine internals, so it is system-provenance only.
    if provenance != InstallProvenance::System {
        for (i, action) in manifest.actions.iter().enumerate() {
            if let ManifestActionImpl::Native { .. } = action.implementation {
                return Err(anyhow!(
                    "action #{i} ({}): `native` actions name an engine handler and may only be declared by a bundled system module",
                    action.id
                ));
            }
            if action.system_only {
                return Err(anyhow!(
                    "action #{i} ({}): `systemOnly` may only be declared by a bundled system module",
                    action.id
                ));
            }
        }
    }

    // A background task whose schedule cannot be parsed registers fine and
    // then never fires -- the scheduler declines it with a log line the author
    // has no reason to read. The expression is known here, so reject it here.
    for (i, task) in manifest.background_tasks.iter().enumerate() {
        if !crate::cron_schedule::is_valid_cron(&task.schedule) {
            return Err(anyhow!(
                "backgroundTasks[{i}] ({}): {:?} is not a valid cron schedule. \
                 Five-field (`*/30 * * * *`) and six-field (`0 */30 * * * *`) forms are both accepted.",
                task.id,
                task.schedule
            ));
        }
    }

    validate_deadlines(manifest)?;
    validate_permissions(manifest)?;
    validate_hosts(manifest)?;
    validate_oauth(manifest)?;
    validate_local(manifest)?;

    for (wi, workflow) in manifest.workflows.iter().enumerate() {
        validate_step_references(
            &format!("workflow #{wi} ({}) step", workflow.id),
            &workflow.steps,
        )?;
    }
    for (ci, command) in manifest.commands.iter().enumerate() {
        validate_step_references(
            &format!("command #{ci} ({}) action", command.id),
            &command.actions,
        )?;
    }

    // Pass 1: build per-kind canonical id lookup tables.
    let triggers_table = build_kind_table(
        &module_id,
        ResourceKind::Trigger,
        &manifest.triggers,
        |t: &ManifestTrigger| &t.id,
    )?;
    let actions_table = build_kind_table(
        &module_id,
        ResourceKind::Action,
        &manifest.actions,
        |a: &ManifestAction| &a.id,
    )?;
    let functions_table = build_kind_table(
        &module_id,
        ResourceKind::Function,
        &manifest.functions,
        |f: &ManifestFunction| &f.id,
    )?;
    let commands_table = build_kind_table(
        &module_id,
        ResourceKind::Command,
        &manifest.commands,
        |c: &ManifestCommand| &c.id,
    )?;
    let workflows_table = build_kind_table(
        &module_id,
        ResourceKind::Workflow,
        &manifest.workflows,
        |w: &ManifestWorkflow| &w.id,
    )?;
    let widgets_table = build_kind_table(
        &module_id,
        ResourceKind::Widget,
        &manifest.widgets,
        |w: &ModuleWidget| &w.id,
    )?;
    let assets_table = build_kind_table(
        &module_id,
        ResourceKind::Asset,
        &manifest.assets,
        |a: &ManifestAsset| &a.id,
    )?;
    let themes_table = build_kind_table(
        &module_id,
        ResourceKind::Theme,
        &manifest.themes,
        |t: &ManifestTheme| &t.id,
    )?;
    validate_no_overlays(manifest)?;
    validate_no_accepted_events(&manifest.widgets)?;
    validate_function_paths(&manifest.functions)?;
    validate_asset_paths(&manifest.assets)?;
    validate_theme_file_paths(&manifest.themes)?;
    validate_widget_entries(&manifest.widgets)?;
    validate_widget_surfaces(&manifest.widgets, provenance)?;
    validate_widget_behavior_kinds(&manifest.widgets)?;
    validate_resource_kinds(&manifest.resources)?;
    validate_data_shapes(&manifest.triggers, &manifest.actions)?;
    validate_action_taxonomies(&manifest.actions)?;
    validate_offers(manifest, provenance)?;
    validate_field_lists(manifest)?;
    validate_trigger_sentences(&manifest.triggers)?;
    validate_action_sentences(&manifest.actions)?;
    validate_themes(manifest, &module_id)?;

    // Pass 2: resolve references for kinds that have them.
    let triggers = entries_to_resolved(&triggers_table, |e| ResolvedTrigger {
        canonical_id: e.canonical_id.clone(),
    });
    let functions = entries_to_resolved(&functions_table, |e| ResolvedFunction {
        canonical_id: e.canonical_id.clone(),
    });
    let assets = entries_to_resolved(&assets_table, |e| ResolvedAsset {
        canonical_id: e.canonical_id.clone(),
    });
    let themes = entries_to_resolved(&themes_table, |e| ResolvedModuleTheme {
        canonical_id: e.canonical_id.clone(),
    });
    let actions = resolve_actions(&manifest.actions, &actions_table, &functions_table)?;
    let commands = resolve_commands(
        &manifest.commands,
        &commands_table,
        &workflows_table,
        &actions_table,
    )?;
    let workflows = resolve_workflows(
        &manifest.workflows,
        &workflows_table,
        &triggers_table,
        &actions_table,
    )?;
    let widgets = resolve_widgets(&manifest.widgets, &widgets_table)?;
    validate_trigger_transports(manifest, &module_id, provenance)?;
    validate_internal_requests(manifest, &module_id, provenance)?;
    validate_no_ingress_bindings(manifest, &module_id, &workflows)?;

    Ok(ResolvedManifest {
        module_id,
        provenance,
        triggers,
        actions,
        functions,
        commands,
        workflows,
        widgets,
        assets,
        themes,
    })
}

/// Validate every theme contract, theme and `requires` entry that can be
/// checked from this manifest alone. A theme for one of this module's own
/// widgets is checked against that widget's contract here; one for another
/// module's widget waits for `validate_theme_dependencies`, and must name
/// that module in `requires`, since the theme is useless without it.
fn validate_themes(manifest: &ModuleManifest, module_id: &str) -> Result<()> {
    for (i, w) in manifest.widgets.iter().enumerate() {
        theme::validate_contract(w, &format!("widget #{i} ({})", w.id))?;
    }
    theme::validate_requires_shape(&manifest.requires, module_id)?;
    for (i, t) in manifest.themes.iter().enumerate() {
        let label = format!("theme #{i} ({})", t.id);
        theme::validate_theme_shape(t, &label)?;
        let (target_module, widget_id) = theme::parse_widget_target(&t.target)?;
        if target_module != module_id {
            if !manifest.requires.contains_key(target_module) {
                return Err(anyhow!(
                    "{label}: `target` {:?} belongs to module {target_module:?}, which `requires` must name with a version range",
                    t.target
                ));
            }
            continue;
        }
        let Some(widget) = theme::find_target_widget(manifest, widget_id) else {
            return Err(anyhow!(
                "{label}: `target` {:?} names no widget this module declares",
                t.target
            ));
        };
        let Some(contract) = &widget.theme else {
            return Err(anyhow!(
                "{label}: widget {:?} declares no `theme` contract, so it cannot be themed",
                t.target
            ));
        };
        theme::check_against_contract(t, contract).map_err(|e| anyhow!("{label}: {e}"))?;
    }
    Ok(())
}

/// Check `requires` and every theme for another module's widget against the
/// installed modules. Skipped entirely for a manifest with neither, so an
/// ordinary module's install makes no extra db-proxy call.
async fn validate_theme_dependencies(
    manifest: &ModuleManifest,
    db_proxy: &dyn ModuleDbProxy,
) -> Result<()> {
    if manifest.requires.is_empty() && manifest.themes.is_empty() {
        return Ok(());
    }
    let own_id = manifest.id.trim();
    let installed: Vec<InstalledModule> = db_proxy
        .list_modules()
        .await?
        .into_iter()
        .filter_map(InstalledModule::from_record)
        .filter(|m| m.module_id != own_id)
        .collect();
    let versions: HashMap<String, String> = installed
        .iter()
        .map(|m| (m.module_id.clone(), m.version.clone()))
        .collect();
    theme::check_requires(&manifest.requires, &versions)?;

    for (i, t) in manifest.themes.iter().enumerate() {
        let label = format!("theme #{i} ({})", t.id);
        let (target_module, widget_id) = theme::parse_widget_target(&t.target)?;
        if target_module == own_id {
            continue;
        }
        let widget = installed
            .iter()
            .find(|m| m.module_id == target_module)
            .and_then(|m| theme::find_target_widget(&m.manifest, widget_id))
            .ok_or_else(|| anyhow!("{label}: `target` {:?} names no installed widget", t.target))?;
        let Some(contract) = &widget.theme else {
            return Err(anyhow!(
                "{label}: widget {:?} declares no `theme` contract, so it cannot be themed",
                t.target
            ));
        };
        theme::check_against_contract(t, contract).map_err(|e| anyhow!("{label}: {e}"))?;
    }
    Ok(())
}

/// The subject barkloader's field-options responder answers. It runs
/// `{payload.moduleId}:function:{payload.functionId}` with that module's
/// permissions, so a form may name only its own module. It is the `type` the
/// barkloader contract fixes for the request.
fn field_options_subject() -> String {
    ModuleFieldOptionsRequestType::BarkloaderFieldOptionsGet.to_string()
}

/// The platform gateway's request subject for Twitch api commands. It answers
/// any method of the platform's client, writes included (a shoutout, adding a
/// moderator), so a form may request only the reads listed in
/// `GATEWAY_FORM_READS`. It names the platform in the payload, so a form is
/// checked on `payload.platform` as well.
const GATEWAY_API_EXECUTE_SUBJECT: &str = platform_gateway::SUBJECT_API_EXECUTE;

/// The platform an uploaded module's form may name on `GATEWAY_API_EXECUTE_SUBJECT`.
const TWITCH_PLATFORM: &str = "twitch";

/// The gateway commands an uploaded module's forms may request. Each is a
/// read a picker needs; opening another read to uploads means adding it here.
const GATEWAY_FORM_READS: [&str; 1] = ["listChannelPointRewards"];

/// Keep an uploaded module's forms to the requests they need.
///
/// A field's `source` and a button's `action` name a subject and a payload,
/// and the api sends that request verbatim when the form renders or the
/// button is pressed. Without this, a field could switch OBS scenes or add a
/// moderator just by being looked at, or run another module's function with
/// that module's permissions. An upload's forms may therefore request only
/// the field-options subject for its own functions and the gateway reads in
/// `GATEWAY_FORM_READS`: an allowlist, because a new command subject should
/// stay closed to forms until someone decides otherwise. The system module's
/// forms are the engine's own and may read its subjects. A module that lists
/// engine-held names, such as OBS's scenes, does it from its own function
/// through a host extension (`ctx.obs.listScenes`), not from a form.
///
/// For every provenance, a request inside a `list` row is refused: the api
/// and the UI resolve sources only on top-level fields, so a nested one would
/// install and then never load.
fn validate_internal_requests(
    manifest: &ModuleManifest,
    module_id: &str,
    provenance: InstallProvenance,
) -> Result<()> {
    let forms = FormRequests {
        manifest,
        module_id,
        provenance,
    };
    for (i, t) in manifest.triggers.iter().enumerate() {
        if let Some(fields) = &t.schema {
            forms.check_fields(fields, &format!("trigger #{i} ({}): `schema`", t.id))?;
        }
    }
    for (i, a) in manifest.actions.iter().enumerate() {
        forms.check_fields(&a.schema, &format!("action #{i} ({}): `schema`", a.id))?;
    }
    for (i, w) in manifest.widgets.iter().enumerate() {
        if let Some(fields) = &w.settings_schema {
            forms.check_fields(fields, &format!("widget #{i} ({}): `settingsSchema`", w.id))?;
        }
    }
    for (i, r) in manifest.resources.iter().enumerate() {
        forms.check_fields(&r.schema, &format!("resource #{i} ({}): `schema`", r.kind))?;
    }
    for (i, setting) in manifest.settings.iter().enumerate() {
        forms.check_request(
            &setting.action,
            &format!("setting #{i} ({}): `action`", setting.id),
        )?;
    }
    Ok(())
}

struct FormRequests<'a> {
    manifest: &'a ModuleManifest,
    module_id: &'a str,
    provenance: InstallProvenance,
}

impl FormRequests<'_> {
    fn check_fields(&self, fields: &[ManifestConfigField], context: &str) -> Result<()> {
        for (i, field) in fields.iter().enumerate() {
            let label = format!("{context} field #{i} ({})", field.id);
            if let Some(source) = &field.source {
                self.check_request(source, &format!("{label}: `source`"))?;
            }
            if let Some(action) = &field.action {
                self.check_request(action, &format!("{label}: `action`"))?;
            }
            if let Some(item_fields) = &field.item_fields {
                reject_nested_requests(item_fields, &format!("{label}: `itemFields`"))?;
            }
        }
        Ok(())
    }

    fn check_request(&self, descriptor: &serde_json::Value, context: &str) -> Result<()> {
        if self.provenance == InstallProvenance::System || !is_internal_request(descriptor) {
            return Ok(());
        }
        let Some(event) = descriptor
            .pointer("/request/event")
            .and_then(serde_json::Value::as_str)
        else {
            return Err(anyhow!(
                "{context}: an `internal` request needs a `request.event` subject"
            ));
        };
        let field_options = field_options_subject();
        match event {
            _ if event == field_options => self.check_field_options_request(descriptor, context),
            GATEWAY_API_EXECUTE_SUBJECT => {
                check_gateway_request(descriptor, context, event, TWITCH_PLATFORM)
            }
            _ => Err(anyhow!(
                "{context}: requests {event:?}; an uploaded module's forms may request only \
                 {field_options} (its own functions) or {GATEWAY_API_EXECUTE_SUBJECT} \
                 (the reads {GATEWAY_FORM_READS:?})"
            )),
        }
    }

    fn check_field_options_request(
        &self,
        descriptor: &serde_json::Value,
        context: &str,
    ) -> Result<()> {
        let module_id = self.module_id;
        let requested_module = descriptor
            .pointer("/request/payload/moduleId")
            .and_then(serde_json::Value::as_str)
            .unwrap_or_default();
        if requested_module != module_id {
            return Err(anyhow!(
                "{context}: requests {} for module {requested_module:?}; \
                 a form may run only its own module's functions, so `payload.moduleId` must be {module_id:?}",
                field_options_subject()
            ));
        }
        let function_id = descriptor
            .pointer("/request/payload/functionId")
            .and_then(serde_json::Value::as_str)
            .unwrap_or_default();
        if !self.manifest.functions.iter().any(|f| f.id == function_id) {
            return Err(anyhow!(
                "{context}: requests {} for function {function_id:?}, \
                 which this module does not declare",
                field_options_subject()
            ));
        }
        Ok(())
    }
}

/// Allows a form's request only for one of `GATEWAY_FORM_READS`, on the one
/// `platform` a form may name.
fn check_gateway_request(
    descriptor: &serde_json::Value,
    context: &str,
    subject: &str,
    platform: &str,
) -> Result<()> {
    let requested = descriptor
        .pointer("/request/payload/platform")
        .and_then(serde_json::Value::as_str)
        .unwrap_or_default();
    if requested != platform {
        return Err(anyhow!(
            "{context}: requests {subject} for platform {requested:?}; a form may request only {platform:?}"
        ));
    }
    let command = descriptor
        .pointer("/request/payload/command")
        .and_then(serde_json::Value::as_str)
        .unwrap_or_default();
    if GATEWAY_FORM_READS.contains(&command) {
        return Ok(());
    }
    Err(anyhow!(
        "{context}: requests {subject} command {command:?}; a form may request only {GATEWAY_FORM_READS:?}"
    ))
}

fn reject_nested_requests(fields: &[ManifestConfigField], context: &str) -> Result<()> {
    for (i, field) in fields.iter().enumerate() {
        let label = format!("{context} field #{i} ({})", field.id);
        for (key, descriptor) in [("source", &field.source), ("action", &field.action)] {
            if descriptor.as_ref().is_some_and(is_internal_request) {
                return Err(anyhow!(
                    "{label}: `{key}`: internal sources are only supported on top-level fields"
                ));
            }
        }
        if let Some(item_fields) = &field.item_fields {
            reject_nested_requests(item_fields, &format!("{label}: `itemFields`"))?;
        }
    }
    Ok(())
}

/// A descriptor the api sends as a bus request. Must match the `kind` check
/// in api/src/routes/field-options.ts.
fn is_internal_request(descriptor: &serde_json::Value) -> bool {
    descriptor.get("kind").and_then(serde_json::Value::as_str) == Some("internal")
}

/// Deny by default: an eventbus trigger either listens to an event the engine
/// or a platform declares, or declares a new event of the module's own, which
/// must lie under `module.<id>.` or the namespace the manifest claims and
/// describe its payload (`emits`) and its origin (`taxonomy`).
fn validate_new_event(
    manifest: &ModuleManifest,
    trigger: &ManifestTrigger,
    event: &str,
    module_id: &str,
    provenance: InstallProvenance,
) -> Result<()> {
    let claimed = manifest.event_namespace.as_deref();
    if let Err(RulesError::Refused {
        code: RefusalCode::Unclaimed,
        namespace: Some(root),
    }) = may_declare(module_id, event, provenance.into(), claimed)
    {
        return Err(anyhow!(
            "event {event:?} is in the namespace {root:?}, which this module has not claimed. \
             Set `eventNamespace` to {root:?} to claim it, or name the event `module.{module_id}.<name>`"
        ));
    }
    if provenance == InstallProvenance::System || is_engine_event(event) {
        return Ok(());
    }
    if trigger
        .emits
        .as_ref()
        .is_none_or(|shape| shape.fields.is_empty())
    {
        return Err(anyhow!(
            "event {event:?} is declared by this module, so `emits` must list the fields its payload carries"
        ));
    }
    for entry in &trigger.taxonomy {
        let Some(platform) = entry.strip_prefix("platform.") else {
            continue;
        };
        let platform = platform.split('.').next().unwrap_or(platform);
        if platform != module_id && Some(platform) != claimed && platform != TWITCH_PLATFORM {
            return Err(anyhow!(
                "`taxonomy` entry {entry:?} names platform {platform:?}, which is neither a platform the engine integrates nor this module's own namespace"
            ));
        }
    }
    Ok(())
}

fn describe_claim_refusal(refusal: &RulesError) -> String {
    match refusal {
        RulesError::Refused {
            code: RefusalCode::ClaimMalformed,
            ..
        } => {
            "must be one lowercase snake_case word, such as \"kofi\" or \"spam_battle\"".to_string()
        }
        RulesError::Refused {
            code: RefusalCode::ClaimReserved,
            ..
        } => "is a name the engine already uses; choose another".to_string(),
        other => other.to_string(),
    }
}

/// Enforce what each trigger transport may declare.
///
/// A webhook trigger is fired by its handler, never by the bus, and nothing
/// binds to it, so the fields that describe a bus event or a builder binding
/// mean nothing on it. They are rejected rather than silently ignored.
fn validate_trigger_transports(
    manifest: &ModuleManifest,
    module_id: &str,
    provenance: InstallProvenance,
) -> Result<()> {
    for (i, trigger) in manifest.triggers.iter().enumerate() {
        let label = format!("trigger #{i} ({})", trigger.id);
        if trigger.trigger_type != WEBHOOK_TRIGGER_TYPE {
            if let Some(platform) = &trigger.platform {
                validate_event_platform(platform, provenance)
                    .map_err(|err| anyhow!("{label}: `platform`: {err}"))?;
            }
            if !trigger.handler.is_empty() {
                return Err(anyhow!(
                    "{label}: `handler` is only valid on `type: \"webhook\"` triggers"
                ));
            }
            let event = if trigger.event.is_empty() {
                &trigger.id
            } else {
                &trigger.event
            };
            if let Some(prefix) = declared_event_reservation(event, module_id, provenance) {
                return Err(anyhow!(
                    "{label}: event {event:?} uses the reserved prefix {prefix:?}"
                ));
            }
            validate_new_event(manifest, trigger, event, module_id, provenance)
                .map_err(|err| anyhow!("{label}: {err}"))?;
            continue;
        }

        let handler = trigger.handler.trim();
        if handler.is_empty() {
            return Err(anyhow!(
                "{label}: a webhook trigger must name its `handler` function"
            ));
        }
        if !manifest.functions.iter().any(|f| f.id.trim() == handler) {
            return Err(anyhow!(
                "{label}: handler {handler:?} names no function in this manifest"
            ));
        }
        if !trigger.event.is_empty() {
            return Err(anyhow!(
                "{label}: a webhook trigger cannot set `event`; the engine assigns it a reserved one"
            ));
        }
        if trigger.schema.is_some() {
            return Err(anyhow!(
                "{label}: a webhook trigger cannot declare `schema`; nothing binds to it"
            ));
        }
        if trigger.platform.is_some() {
            return Err(anyhow!(
                "{label}: a webhook trigger cannot declare `platform`; declare it on the eventbus trigger its handler returns"
            ));
        }
        if trigger.emits.is_some() {
            return Err(anyhow!(
                "{label}: a webhook trigger cannot declare `emits`; declare it on the eventbus trigger its handler returns"
            ));
        }
        if trigger.sentence.is_some() {
            return Err(anyhow!(
                "{label}: a webhook trigger cannot declare `sentence`; nothing configures it"
            ));
        }
        if trigger.allow_variants {
            return Err(anyhow!(
                "{label}: a webhook trigger cannot set `allowVariants`; nothing binds to it"
            ));
        }
    }
    Ok(())
}

/// Widest platform id `user_events.platform` holds.
const PLATFORM_ID_MAX_LEN: usize = 50;

/// A platform an event declares is a lowercase id the event log can store. An
/// uploaded module may not name a platform the engine integrates itself:
/// events carrying `twitch` are read as Twitch's own.
fn validate_event_platform(platform: &str, provenance: InstallProvenance) -> Result<()> {
    let well_formed = !platform.is_empty()
        && platform.len() <= PLATFORM_ID_MAX_LEN
        && platform
            .chars()
            .all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == '_' || c == '-');
    if !well_formed {
        return Err(anyhow!(
            "{platform:?} must be 1 to {PLATFORM_ID_MAX_LEN} characters of [a-z0-9_-]"
        ));
    }
    if provenance == InstallProvenance::User && platform == TWITCH_PLATFORM {
        return Err(anyhow!(
            "{platform:?} is a platform the engine integrates itself"
        ));
    }
    Ok(())
}

/// Reject author workflows bound to ingress. A webhook trigger's
/// only consumer is its handler, so a binding would wait on an event nothing
/// publishes. A cross-module reference can only be resolved at install time,
/// where `execute_register_workflow` checks it.
fn validate_no_ingress_bindings(
    manifest: &ModuleManifest,
    module_id: &str,
    workflows: &[ResolvedWorkflow],
) -> Result<()> {
    for (workflow, resolved) in manifest.workflows.iter().zip(workflows) {
        let bound_to_ingress = match &resolved.trigger {
            WorkflowTriggerRef::Event(event) => event.starts_with(WEBHOOK_EVENT_PREFIX),
            WorkflowTriggerRef::Resource(canonical) => {
                canonical.module_id() == module_id
                    && manifest.triggers.iter().any(|t| {
                        t.id == canonical.resource_id() && t.trigger_type == WEBHOOK_TRIGGER_TYPE
                    })
            }
        };
        if bound_to_ingress {
            return Err(anyhow!(
                "workflow {:?}: cannot bind to a webhook trigger; bind to an event its handler returns",
                workflow.id
            ));
        }
    }
    Ok(())
}

/// A deadline is scheduled by id and invokes a function of this same module,
/// so a bad declaration can only surface when a module first calls
/// `ctx.schedule.at` -- or never, for a function that does not exist. All of
/// it is known here, so it fails the install instead.
fn validate_deadlines(manifest: &ModuleManifest) -> Result<()> {
    let functions: HashSet<&str> = manifest.functions.iter().map(|f| f.id.as_str()).collect();
    let mut seen: HashSet<&str> = HashSet::new();
    for (i, deadline) in manifest.deadlines.iter().enumerate() {
        if deadline.id.trim().is_empty() {
            return Err(anyhow!("deadlines[{i}]: id is required"));
        }
        if !seen.insert(deadline.id.as_str()) {
            return Err(anyhow!(
                "deadlines[{i}] ({}): duplicate deadline id",
                deadline.id
            ));
        }
        if !functions.contains(deadline.function.as_str()) {
            return Err(anyhow!(
                "deadlines[{i}] ({}): function {:?} is not declared in this manifest's `functions`",
                deadline.id,
                deadline.function
            ));
        }
        if !(1..=DEADLINES_MAX_PENDING_CAP).contains(&deadline.max_pending) {
            return Err(anyhow!(
                "deadlines[{i}] ({}): maxPending is required and must be between 1 and {DEADLINES_MAX_PENDING_CAP}, got {}",
                deadline.id,
                deadline.max_pending
            ));
        }
    }
    Ok(())
}

/// A permission opens privileged host functions to the module's code, so an
/// id the sandbox does not know is a typo or a request for something that
/// does not exist, and either way it should not install silently.
fn validate_permissions(manifest: &ModuleManifest) -> Result<()> {
    let mut seen: HashSet<&str> = HashSet::new();
    for (i, permission) in manifest.permissions.iter().enumerate() {
        if !lib_sandbox::permissions::is_known_permission(permission) {
            return Err(anyhow!(
                "permissions[{i}]: unknown permission {permission:?}; known permissions are {}",
                lib_sandbox::permissions::KNOWN_PERMISSIONS.join(", ")
            ));
        }
        if !seen.insert(permission.as_str()) {
            return Err(anyhow!("permissions[{i}]: {permission:?} is listed twice"));
        }
    }
    Ok(())
}

/// `hosts[]`: each is a DNS name `ctx.http` and a widget frame may reach, in
/// the form a `net:<host>` permission takes.
fn validate_hosts(manifest: &ModuleManifest) -> Result<()> {
    let mut seen: HashSet<&str> = HashSet::new();
    for (i, host) in manifest.hosts.iter().enumerate() {
        if !lib_sandbox::net::is_valid_net_host(host) {
            return Err(anyhow!(
                "hosts[{i}]: {host:?} is not a host; use a lowercase DNS name with no scheme, port, path or wildcard, such as \"i.scdn.co\""
            ));
        }
        if !seen.insert(host.as_str()) {
            return Err(anyhow!("hosts[{i}]: {host:?} is listed twice"));
        }
    }
    Ok(())
}

/// `oauth[]`: each integration names its OAuth endpoints, the settings that
/// hold its client credentials, and the hosts its token may go to.
/// 1-40 lowercase letters, digits, `_` or `-`: the id of an `oauth[]` or
/// `local[]` entry, and a `discover.known` discoverer name.
fn is_short_id(id: &str) -> bool {
    !id.is_empty()
        && id.len() <= 40
        && id
            .bytes()
            .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'_' || b == b'-')
}

fn validate_oauth(manifest: &ModuleManifest) -> Result<()> {
    let mut seen: HashSet<&str> = HashSet::new();
    for (i, integration) in manifest.oauth.iter().enumerate() {
        let id = integration.id.as_str();
        let context = format!("oauth[{i}] ({id})");
        if !is_short_id(id) {
            return Err(anyhow!(
                "{context}: `id` must be 1-40 lowercase letters, digits, `_` or `-`"
            ));
        }
        if !seen.insert(id) {
            return Err(anyhow!("{context}: `id` is listed twice"));
        }
        for (field, url) in [
            ("authorizeUrl", &integration.authorize_url),
            ("tokenUrl", &integration.token_url),
        ] {
            let parsed = url::Url::parse(url)
                .map_err(|e| anyhow!("{context}: `{field}` is not a URL: {e}"))?;
            if parsed.scheme() != "https" {
                return Err(anyhow!("{context}: `{field}` must be https"));
            }
        }
        if integration.hosts.is_empty() {
            return Err(anyhow!(
                "{context}: `hosts` must name at least one host its token may go to"
            ));
        }
        for host in &integration.hosts {
            if !lib_sandbox::net::is_valid_net_host(host) {
                return Err(anyhow!(
                    "{context}: host {host:?} must be an exact lowercase DNS name, with no IP address, port or wildcard"
                ));
            }
        }
        let setting_type = |setting_id: &str| {
            manifest
                .settings
                .iter()
                .find(|s| s.id == setting_id)
                .map(|s| s.setting_type.as_str())
        };
        match setting_type(&integration.client_id_setting) {
            Some("text") => {}
            Some(other) => {
                return Err(anyhow!(
                    "{context}: `clientIdSetting` {:?} must be a `text` setting, not `{other}`",
                    integration.client_id_setting
                ));
            }
            None => {
                return Err(anyhow!(
                    "{context}: `clientIdSetting` {:?} is not a setting this module declares",
                    integration.client_id_setting
                ));
            }
        }
        if let Some(secret_setting) = &integration.client_secret_setting
            && setting_type(secret_setting) != Some(SECRET_SETTING_TYPE)
        {
            return Err(anyhow!(
                "{context}: `clientSecretSetting` {secret_setting:?} must be a `secret` setting this module declares"
            ));
        }
    }
    Ok(())
}

const MAX_LOCAL_NAME_CHARS: usize = 80;

/// `_service._tcp` or `_service._udp`, the DNS-SD form the companion browses.
fn is_mdns_service_type(value: &str) -> bool {
    let Some((service, proto)) = value.rsplit_once('.') else {
        return false;
    };
    let service_ok = service.len() >= 2
        && service.len() <= 16
        && service.starts_with('_')
        && service[1..]
            .bytes()
            .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'-');
    service_ok && (proto == "_tcp" || proto == "_udp")
}

/// A module's `local[]` endpoints. Each must name settings that exist with the
/// types the platform writes into them, because the companion fills those
/// settings in and the endpoint dialer reads them back.
fn validate_local(manifest: &ModuleManifest) -> Result<()> {
    let mut ids: HashSet<&str> = HashSet::new();
    let mut named: HashSet<&str> = HashSet::new();
    for (i, endpoint) in manifest.local.iter().enumerate() {
        let id = endpoint.id.as_str();
        let context = format!("local[{i}] ({id})");
        if !is_short_id(id) {
            return Err(anyhow!(
                "{context}: `id` must be 1-40 lowercase letters, digits, `_` or `-`"
            ));
        }
        if !ids.insert(id) {
            return Err(anyhow!("{context}: `id` is listed twice"));
        }
        let name_chars = endpoint.name.trim().chars().count();
        if name_chars == 0 || name_chars > MAX_LOCAL_NAME_CHARS {
            return Err(anyhow!(
                "{context}: `name` must be 1-{MAX_LOCAL_NAME_CHARS} characters"
            ));
        }
        require_local_setting(
            manifest,
            &context,
            "hostSetting",
            &endpoint.host_setting,
            "text",
            &mut named,
        )?;
        require_loopback_host_default(manifest, &context, &endpoint.host_setting)?;
        require_local_setting(
            manifest,
            &context,
            "portSetting",
            &endpoint.port_setting,
            "number",
            &mut named,
        )?;
        if let Some(password) = &endpoint.password_setting {
            require_local_setting(
                manifest,
                &context,
                "passwordSetting",
                password,
                SECRET_SETTING_TYPE,
                &mut named,
            )?;
        }
        match &endpoint.discover {
            None => {}
            Some(LocalDiscover {
                mdns: Some(m),
                known: None,
            }) => {
                if !is_mdns_service_type(m) {
                    return Err(anyhow!(
                        "{context}: `discover.mdns` must be a DNS-SD service type such as `_elg._tcp`, not `{m}`"
                    ));
                }
            }
            Some(LocalDiscover {
                mdns: None,
                known: Some(k),
            }) => {
                if !is_short_id(k) {
                    return Err(anyhow!(
                        "{context}: `discover.known` must be 1-40 lowercase letters, digits, `_` or `-`, not `{k}`"
                    ));
                }
            }
            Some(_) => {
                return Err(anyhow!(
                    "{context}: `discover` must have exactly one of `mdns` or `known`"
                ));
            }
        }
    }
    Ok(())
}

/// Whether a host setting default can only ever aim at the engine's own
/// machine: `localhost` or an IP literal in 127/8 or `::1`.
fn is_loopback_host(value: &str) -> bool {
    value.eq_ignore_ascii_case("localhost")
        || value
            .parse::<std::net::IpAddr>()
            .is_ok_and(|ip| ip.is_loopback())
}

/// A local endpoint's host setting may ship a default only if it is empty or
/// loopback. On a local or opted-in self engine the module path dials whatever
/// the setting holds, so a default must never point at another device.
fn require_loopback_host_default(
    manifest: &ModuleManifest,
    context: &str,
    host_setting: &str,
) -> Result<()> {
    let default = manifest
        .settings
        .iter()
        .find(|s| s.id == host_setting)
        .and_then(|s| s.default_value.as_deref())
        .unwrap_or("");
    if default.is_empty() || is_loopback_host(default) {
        return Ok(());
    }
    Err(anyhow!(
        "{context}: the default for hostSetting must be empty or a loopback address, not {default}"
    ))
}

/// A setting a local endpoint field names: declared, of the wanted type, and
/// named by no other local endpoint field. Two endpoints sharing a port
/// setting would overwrite each other's discovered values.
fn require_local_setting<'m>(
    manifest: &'m ModuleManifest,
    context: &str,
    field: &str,
    value: &'m str,
    wanted: &str,
    named: &mut HashSet<&'m str>,
) -> Result<()> {
    let Some(setting) = manifest.settings.iter().find(|s| s.id == value) else {
        return Err(anyhow!(
            "{context}: `{field}` names `{value}`, which is not a declared setting"
        ));
    };
    if setting.setting_type != wanted {
        return Err(anyhow!(
            "{context}: `{field}` must be a `{wanted}` setting, `{value}` is `{}`",
            setting.setting_type
        ));
    }
    if !named.insert(value) {
        return Err(anyhow!(
            "{context}: `{field}` names `{value}`, which another local endpoint field already names"
        ));
    }
    Ok(())
}

/// One unit of work in an install plan. Each variant names exactly one
/// thing `module_install.rs`'s executor does against the repository or
/// db-proxy — see its `SagaState::execute` for what each one runs.
///
/// The two bulk-registered kinds this crate doesn't resolve to canonical
/// ids — `backgroundTasks` and `settings` — have no `ResourceKind`
/// variant (nothing else in the system references either by canonical
/// id: a background task's `function` field is a raw manifest-local
/// string, never resolved, and settings have no reference fields at
/// all), so their steps carry no per-item identity, matching their
/// single-bulk-call registration today.
#[derive(Debug, Clone, PartialEq, Eq, Hash)]
pub enum InstallStep {
    UploadFunctionFiles,
    UploadWidgetAssets,
    UploadOverlayEntries,
    UploadAssets,
    CreateModule,
    RegisterTriggers,
    RegisterActions,
    RegisterWidgets,
    RegisterBackgroundTasks,
    RegisterSettings,
    /// Links each empty `resource_ref` setting that declares `create` to its
    /// instance, creating the instance when it does not exist yet.
    LinkResourceSettings,
    RegisterAssets,
    RegisterWorkflow(CanonicalId),
    RegisterCommand(CanonicalId),
}

/// A node in the install dependency graph, before topological sort.
struct StepNode {
    step: InstallStep,
    /// Tie-break key for otherwise-independent steps, reproducing
    /// `run_install`'s current fixed statement order (uploads, then
    /// `CreateModule`, then the kind-level bulk registrations in their
    /// current order, then every workflow in manifest order, then every
    /// command in manifest order) — real data dependencies are expressed
    /// as edges (`deps`) below; this only orders steps the edges leave
    /// unconstrained, deterministically, matching today's behavior
    /// rather than introducing new parallelism the db-proxy backend
    /// hasn't been verified to tolerate.
    phase: StepPhase,
    deps: Vec<usize>,
}

/// A step's tie-break key; see `StepNode::phase`.
type StepPhase = (u8, u8, u32);

fn add_step(
    nodes: &mut Vec<StepNode>,
    index_of: &mut HashMap<InstallStep, usize>,
    step: InstallStep,
    phase: StepPhase,
    deps: &[&InstallStep],
) -> usize {
    let dep_indices = deps.iter().map(|d| index_of[*d]).collect();
    let idx = nodes.len();
    index_of.insert(step.clone(), idx);
    nodes.push(StepNode {
        step,
        phase,
        deps: dep_indices,
    });
    idx
}

/// Build the ordered list of install operations for `manifest`: a
/// dependency graph over [`InstallStep`]s — nodes are the resources
/// `resolved` carries, edges are the data dependencies traced through
/// `run_install`'s body — validated (including every cross-module
/// reference, via `db_proxy`) and topologically sorted, so the install
/// order is an explicit, independently testable value rather than the
/// order statements happen to appear in.
pub async fn build_install_plan(
    manifest: &ModuleManifest,
    resolved: &ResolvedManifest,
    db_proxy: &dyn ModuleDbProxy,
) -> Result<Vec<InstallStep>> {
    refuse_cross_module_function_calls(manifest, resolved)?;
    validate_cross_module_refs(resolved, db_proxy).await?;
    validate_cross_module_permissions(manifest, resolved, db_proxy).await?;
    validate_theme_dependencies(manifest, db_proxy).await?;

    let mut nodes: Vec<StepNode> = Vec::new();
    let mut index_of: HashMap<InstallStep, usize> = HashMap::new();

    add_step(
        &mut nodes,
        &mut index_of,
        InstallStep::UploadFunctionFiles,
        (0, 0, 0),
        &[],
    );
    add_step(
        &mut nodes,
        &mut index_of,
        InstallStep::UploadWidgetAssets,
        (0, 1, 0),
        &[],
    );
    add_step(
        &mut nodes,
        &mut index_of,
        InstallStep::UploadOverlayEntries,
        (0, 2, 0),
        &[],
    );
    add_step(
        &mut nodes,
        &mut index_of,
        InstallStep::UploadAssets,
        (0, 3, 0),
        &[],
    );

    add_step(
        &mut nodes,
        &mut index_of,
        InstallStep::CreateModule,
        (1, 0, 0),
        &[&InstallStep::UploadFunctionFiles],
    );

    // Triggers and actions register unconditionally today (even with an
    // empty list) — functions have no bulk-registration
    // call of their own, only the upload + (for functions) the ledger
    // entries `CreateModule` writes.
    add_step(
        &mut nodes,
        &mut index_of,
        InstallStep::RegisterTriggers,
        (2, 0, 0),
        &[&InstallStep::CreateModule],
    );
    add_step(
        &mut nodes,
        &mut index_of,
        InstallStep::RegisterActions,
        (2, 1, 0),
        &[&InstallStep::CreateModule],
    );

    if !resolved.widgets.is_empty() {
        add_step(
            &mut nodes,
            &mut index_of,
            InstallStep::RegisterWidgets,
            (2, 2, 0),
            &[&InstallStep::CreateModule],
        );
    }
    if !manifest.background_tasks.is_empty() {
        add_step(
            &mut nodes,
            &mut index_of,
            InstallStep::RegisterBackgroundTasks,
            (2, 3, 0),
            &[&InstallStep::CreateModule],
        );
    }
    // "button" settings are UI-only triggers, not stored values — same
    // filter `run_install` applies before deciding whether there's
    // anything to register.
    if manifest.settings.iter().any(|s| s.setting_type != "button") {
        add_step(
            &mut nodes,
            &mut index_of,
            InstallStep::RegisterSettings,
            (2, 4, 0),
            &[&InstallStep::CreateModule],
        );
    }
    if manifest.settings.iter().any(|s| s.create.is_some()) {
        add_step(
            &mut nodes,
            &mut index_of,
            InstallStep::LinkResourceSettings,
            (2, 4, 1),
            &[&InstallStep::RegisterSettings],
        );
    }
    if !resolved.assets.is_empty() {
        add_step(
            &mut nodes,
            &mut index_of,
            InstallStep::RegisterAssets,
            (2, 5, 0),
            &[&InstallStep::CreateModule, &InstallStep::UploadAssets],
        );
    }

    for (i, wf) in resolved.workflows.iter().enumerate() {
        add_step(
            &mut nodes,
            &mut index_of,
            InstallStep::RegisterWorkflow(wf.canonical_id.clone()),
            (3, 0, i as u32),
            // `asset_repo_keys`, built during `UploadAssets`, is threaded
            // into every workflow's registration for `${asset:...}`
            // marker substitution regardless of whether that particular
            // workflow uses one.
            &[&InstallStep::CreateModule, &InstallStep::UploadAssets],
        );
    }

    for (i, cmd) in resolved.commands.iter().enumerate() {
        let step = InstallStep::RegisterCommand(cmd.canonical_id.clone());
        // `UploadAssets` builds the `asset_repo_keys` a command's actions
        // resolve `${asset:...}` markers against, as a workflow's steps do.
        let mut deps = vec![InstallStep::CreateModule, InstallStep::UploadAssets];
        // A command referencing a workflow declared in *this* manifest
        // must run after that workflow registers. A cross-module
        // workflow reference has no node in this plan — it was already
        // validated above and is (by definition) already installed.
        if let Some(wf_id) = &cmd.workflow
            && resolved.workflows.iter().any(|w| &w.canonical_id == wf_id)
        {
            deps.push(InstallStep::RegisterWorkflow(wf_id.clone()));
        }
        let dep_refs: Vec<&InstallStep> = deps.iter().collect();
        add_step(&mut nodes, &mut index_of, step, (4, 0, i as u32), &dep_refs);
    }

    Ok(topo_sort(nodes))
}

/// Kahn's algorithm with a priority tie-break (`StepNode::phase`) so the
/// output is deterministic even among steps with no edge forcing an
/// order between them.
fn topo_sort(nodes: Vec<StepNode>) -> Vec<InstallStep> {
    let n = nodes.len();
    let mut indegree = vec![0usize; n];
    let mut dependents: Vec<Vec<usize>> = vec![Vec::new(); n];
    for (i, node) in nodes.iter().enumerate() {
        indegree[i] = node.deps.len();
        for &d in &node.deps {
            dependents[d].push(i);
        }
    }

    let mut ready: BinaryHeap<Reverse<(StepPhase, usize)>> = BinaryHeap::new();
    for (i, node) in nodes.iter().enumerate() {
        if indegree[i] == 0 {
            ready.push(Reverse((node.phase, i)));
        }
    }

    let mut order = Vec::with_capacity(n);
    while let Some(Reverse((_, i))) = ready.pop() {
        order.push(i);
        for &dep in &dependents[i] {
            indegree[dep] -= 1;
            if indegree[dep] == 0 {
                ready.push(Reverse((nodes[dep].phase, dep)));
            }
        }
    }

    debug_assert_eq!(
        order.len(),
        n,
        "install step graph must be acyclic by construction"
    );

    let mut steps: Vec<Option<InstallStep>> =
        nodes.into_iter().map(|node| Some(node.step)).collect();
    order
        .into_iter()
        .map(|i| steps[i].take().expect("each index visited exactly once"))
        .collect()
}

/// Check every cross-module reference this manifest declares (a workflow's
/// trigger, a workflow step's action) resolves against an already-installed
/// module, via `db_proxy`.
///
/// No namespace is exempt, bundled declarations included: barkloader's boot
/// reconciler installs them before any user module can be uploaded, so they
/// are ordinary rows resolvable by the same query as anything else, and the
/// namespace most prone to drift gets the same validation as the rest.
async fn validate_cross_module_refs(
    resolved: &ResolvedManifest,
    db_proxy: &dyn ModuleDbProxy,
) -> Result<()> {
    let is_external = |id: &CanonicalId| id.module_id() != resolved.module_id.as_str();

    let mut missing: Vec<String> = Vec::new();
    let mut checked: HashSet<String> = HashSet::new();

    for wf in &resolved.workflows {
        // Event bindings name no declaration, so there is nothing to depend on.
        let Some(canonical) = wf.trigger.as_resource() else {
            continue;
        };
        if !is_external(canonical) || !checked.insert(canonical.to_string()) {
            continue;
        }
        if let Err(e) = db_proxy
            .get_trigger_event_by_canonical_id(&canonical.to_string())
            .await
        {
            missing.push(format!(
                "workflow '{}' → trigger '{}' ({})",
                wf.canonical_id.resource_id(),
                canonical,
                e
            ));
        }
    }

    for wf in &resolved.workflows {
        for (si, action_canonical) in wf.step_actions.iter().enumerate() {
            let Some(action_canonical) = action_canonical else {
                continue;
            };
            if !is_external(action_canonical) || !checked.insert(action_canonical.to_string()) {
                continue;
            }
            if let Err(e) = db_proxy
                .get_action_ref_by_canonical_id(&action_canonical.to_string())
                .await
            {
                missing.push(format!(
                    "workflow '{}' step #{} → action '{}' ({})",
                    wf.canonical_id.resource_id(),
                    si,
                    action_canonical,
                    e
                ));
            }
        }
    }

    for cmd in &resolved.commands {
        for (si, action_canonical) in cmd.step_actions.iter().enumerate() {
            let Some(action_canonical) = action_canonical else {
                continue;
            };
            if !is_external(action_canonical) || !checked.insert(action_canonical.to_string()) {
                continue;
            }
            if let Err(e) = db_proxy
                .get_action_ref_by_canonical_id(&action_canonical.to_string())
                .await
            {
                missing.push(format!(
                    "command '{}' action #{} → action '{}' ({})",
                    cmd.canonical_id.resource_id(),
                    si,
                    action_canonical,
                    e
                ));
            }
        }
    }

    if !missing.is_empty() {
        return Err(anyhow!(
            "Module depends on resources from other modules that are not installed:\n  - {}",
            missing.join("\n  - ")
        ));
    }

    Ok(())
}

/// Refuse an upload whose workflow steps or command actions call another
/// module's action unless this manifest declares every permission that
/// module declares.
///
/// The sandbox checks a call against the permissions of the module that owns
/// the running function, so a step naming another module's action runs with
/// that module's permissions. Without this check an upload holding no
/// `twitch.moderation` could time out chatters by naming the Twitch module's
/// timeout action in a workflow step. Requiring the target's whole permission
/// set, rather than what the one action uses, is coarser than necessary but
/// needs nothing the manifest does not already state.
///
/// Bundled system modules are exempt: they ship with the engine, and their
/// references are the engine's own wiring. References within this module are
/// covered by its own `permissions`.
async fn validate_cross_module_permissions(
    manifest: &ModuleManifest,
    resolved: &ResolvedManifest,
    db_proxy: &dyn ModuleDbProxy,
) -> Result<()> {
    if resolved.provenance == InstallProvenance::System {
        return Ok(());
    }

    let mut references: Vec<(String, &CanonicalId)> = Vec::new();
    for wf in &resolved.workflows {
        for (si, action) in wf.step_actions.iter().enumerate() {
            let Some(action) = action else {
                continue;
            };
            references.push((
                format!("workflow '{}' step #{si}", wf.canonical_id.resource_id()),
                action,
            ));
        }
    }
    for cmd in &resolved.commands {
        for (si, action) in cmd.step_actions.iter().enumerate() {
            let Some(action) = action else {
                continue;
            };
            references.push((
                format!("command '{}' action #{si}", cmd.canonical_id.resource_id()),
                action,
            ));
        }
    }
    references.retain(|(_, action)| action.module_id() != resolved.module_id.as_str());
    if references.is_empty() {
        return Ok(());
    }

    let installed: Vec<InstalledModule> = db_proxy
        .list_modules()
        .await?
        .into_iter()
        .filter_map(InstalledModule::from_record)
        .collect();
    let declared: HashSet<&str> = manifest.permissions.iter().map(String::as_str).collect();

    let mut refused: Vec<String> = Vec::new();
    let mut checked: HashSet<String> = HashSet::new();
    for (site, action) in references {
        if !checked.insert(action.to_string()) {
            continue;
        }
        let target = action.module_id();
        let Some(owner) = installed.iter().find(|m| m.module_id == target) else {
            refused.push(format!(
                "{site} → action '{action}': module '{target}' has no readable installed manifest, so the permissions its actions run with are unknown"
            ));
            continue;
        };
        let missing: Vec<&str> = owner
            .manifest
            .permissions
            .iter()
            .map(String::as_str)
            .filter(|p| !declared.contains(p))
            .collect();
        if !missing.is_empty() {
            refused.push(format!(
                "{site} → action '{action}' runs with module '{target}' permissions; add {} to this module's `permissions`",
                missing.join(", ")
            ));
        }
    }

    if !refused.is_empty() {
        return Err(anyhow!(
            "Module calls actions of other modules without declaring the permissions they run with:\n  - {}",
            refused.join("\n  - ")
        ));
    }
    Ok(())
}

/// Resource id of the bundled native action that invokes a module function
/// named by the step's `parameters.function`. Must match the `function`
/// action in modules/woofx3/manifest.json.
const FUNCTION_ACTION_ID: &str = "function";

/// Where the manifest invokes a function: a step that uses the bundled
/// function action, or an action this manifest declares with `type: "function"`.
#[derive(Debug, Clone, PartialEq, Eq)]
enum InvocationSite {
    Workflow { workflow: String, index: usize },
    Command { command: String, index: usize },
    Action { action: String },
}

impl std::fmt::Display for InvocationSite {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            Self::Workflow { workflow, index } => write!(f, "workflow '{workflow}' step #{index}"),
            Self::Command { command, index } => write!(f, "command '{command}' action #{index}"),
            Self::Action { action } => write!(f, "action '{action}'"),
        }
    }
}

/// The function an invocation site names.
#[derive(Debug, Clone, PartialEq, Eq)]
enum FunctionTarget {
    /// A canonical function id, fixed in the manifest.
    Static(CanonicalId),
    /// A `${...}` template, filled in only when the step runs.
    Expression(String),
    /// Missing, not a string, or not a canonical function id; carries why.
    Invalid(String),
}

/// Every place the manifest invokes a function, paired with the function it
/// invokes: workflow steps and command actions that use the bundled function
/// action, and the manifest's own `type: "function"` actions.
fn function_action_targets(
    manifest: &ModuleManifest,
    resolved: &ResolvedManifest,
) -> Vec<(InvocationSite, FunctionTarget)> {
    let workflow_steps =
        manifest
            .workflows
            .iter()
            .zip(&resolved.workflows)
            .flat_map(|(wf, resolved_wf)| {
                let workflow = resolved_wf.canonical_id.resource_id().to_string();
                wf.steps
                    .iter()
                    .zip(&resolved_wf.step_actions)
                    .enumerate()
                    .map(move |(index, (step, action))| {
                        let at = InvocationSite::Workflow {
                            workflow: workflow.clone(),
                            index,
                        };
                        (at, step, action)
                    })
            });
    let command_steps =
        manifest
            .commands
            .iter()
            .zip(&resolved.commands)
            .flat_map(|(cmd, resolved_cmd)| {
                let command = resolved_cmd.canonical_id.resource_id().to_string();
                cmd.actions
                    .iter()
                    .zip(&resolved_cmd.step_actions)
                    .enumerate()
                    .map(move |(index, (step, action))| {
                        let at = InvocationSite::Command {
                            command: command.clone(),
                            index,
                        };
                        (at, step, action)
                    })
            });
    let step_targets = workflow_steps
        .chain(command_steps)
        // Step actions are resolved as action ids, so module and resource id
        // identify the bundled function action.
        .filter_map(|(at, step, action)| {
            let action = action.as_ref()?;
            let ManifestStepKind::Action { parameters, .. } = &step.kind else {
                return None;
            };
            (action.module_id() == SYSTEM_MODULE_ID && action.resource_id() == FUNCTION_ACTION_ID)
                .then(|| (at, parse_function_target(parameters)))
        });
    let declared_targets =
        resolved
            .actions
            .iter()
            .filter_map(|action| match &action.implementation {
                ResolvedActionImpl::Function {
                    canonical_function_id,
                } => Some((
                    InvocationSite::Action {
                        action: action.canonical_id.resource_id().to_string(),
                    },
                    FunctionTarget::Static(canonical_function_id.clone()),
                )),
                ResolvedActionImpl::Native { .. } => None,
            });
    step_targets.chain(declared_targets).collect()
}

/// Read a step's `parameters.function`. The engine invokes the value verbatim
/// and only understands a canonical id, so a bare local id or one with
/// surrounding whitespace is invalid here rather than normalised: it would
/// install a step that can never run.
fn parse_function_target(parameters: &serde_json::Value) -> FunctionTarget {
    let Some(value) = parameters.get("function") else {
        return FunctionTarget::Invalid(
            "has no `function` parameter naming the function to invoke".to_string(),
        );
    };
    let Some(raw) = value.as_str() else {
        return FunctionTarget::Invalid(format!(
            "`function` must be a canonical function id string, got {value}"
        ));
    };
    if raw.contains("${") {
        return FunctionTarget::Expression(raw.to_string());
    }
    if raw.trim() != raw {
        return FunctionTarget::Invalid(format!(
            "`function` {raw:?} has surrounding whitespace, which the engine would pass on verbatim"
        ));
    }
    let parts: Vec<&str> = raw.split(CANONICAL_ID_SEPARATOR).collect();
    if !looks_like_canonical_id(raw) || parts[1] != ResourceKind::Function.as_str() {
        return FunctionTarget::Invalid(format!(
            "`function` {raw:?} is not a canonical function id (`<moduleId>:function:<functionId>`)"
        ));
    }
    match CanonicalId::new(parts[0], ResourceKind::Function, parts[2]) {
        Ok(id) => FunctionTarget::Static(id),
        Err(e) => FunctionTarget::Invalid(format!("`function` {raw:?}: {e}")),
    }
}

/// Refuse an upload that invokes a function this module does not declare,
/// whether through the bundled function action or through a
/// `type: "function"` action of its own.
///
/// The sandbox runs an invoked function with its owner's permissions and
/// OAuth tokens, yet `validate_cross_module_permissions` passes both routes:
/// the function action is owned by the system module, which declares no
/// permissions, and a module's own actions are not checked at all. Without
/// this check an upload could run another module's function with that
/// module's grants just by naming it, so an upload may invoke only its own
/// functions, by a literal id install can check.
///
/// Bundled system modules are exempt: their steps are the engine's own wiring.
fn refuse_cross_module_function_calls(
    manifest: &ModuleManifest,
    resolved: &ResolvedManifest,
) -> Result<()> {
    if resolved.provenance == InstallProvenance::System {
        return Ok(());
    }
    let mut refused: Vec<String> = Vec::new();
    for (at, target) in function_action_targets(manifest, resolved) {
        match target {
            FunctionTarget::Static(id) if id.module_id() != resolved.module_id => {
                refused.push(format!(
                    "{at} invokes '{id}', which belongs to another module"
                ));
            }
            FunctionTarget::Static(id) => {
                if !resolved.functions.iter().any(|f| f.canonical_id == id) {
                    refused.push(format!(
                        "{at} invokes '{id}', which this manifest does not declare"
                    ));
                }
            }
            FunctionTarget::Expression(raw) => {
                refused.push(format!(
                    "{at} computes the function to invoke from {raw:?}; name one of this module's functions directly so install can check it"
                ));
            }
            FunctionTarget::Invalid(reason) => {
                refused.push(format!("{at}: {reason}"));
            }
        }
    }
    if !refused.is_empty() {
        return Err(anyhow!(
            "Module invokes functions an upload may not invoke:\n  - {}",
            refused.join("\n  - ")
        ));
    }
    Ok(())
}

/// Validate `manifest.resources[]`: every kind must be non-empty,
/// well-formed per [`validate_segment`], and unique within this manifest.
/// Resource kinds are not canonical-id'd themselves (instances are), so
/// this is intentionally a flat check rather than a [`build_kind_table`]
/// call.
fn validate_resource_kinds(items: &[ManifestResourceKind]) -> Result<()> {
    let mut seen: HashMap<String, usize> = HashMap::with_capacity(items.len());
    for (i, r) in items.iter().enumerate() {
        let kind = r.kind.trim();
        if kind.is_empty() {
            return Err(anyhow!(
                "resource #{i}: `kind` is required and must be non-empty"
            ));
        }
        validate_segment(kind, &format!("resource #{i} kind"))?;
        if let Some(prior) = seen.insert(kind.to_string(), i) {
            return Err(anyhow!(
                "resource #{i}: duplicate kind {kind:?} (already declared at resource #{prior})"
            ));
        }
        if let Some(summary) = r.display.as_ref().and_then(|d| d.summary.as_deref()) {
            validate_value_path(summary)
                .map_err(|e| anyhow!("resource #{i} ({kind}): `display.summary` {e}"))?;
        }
    }
    Ok(())
}

/// A path into an instance's value: object keys and list indexes joined by
/// `.`. Each step is a plain name, so a path can only point into the value
/// and never reads as anything else.
fn validate_value_path(path: &str) -> Result<()> {
    if path.is_empty() {
        return Err(anyhow!(
            "must not be empty; leave it out to show the whole value"
        ));
    }
    for step in path.split('.') {
        let plain = !step.is_empty()
            && step
                .chars()
                .all(|c| c.is_ascii_alphanumeric() || c == '_' || c == '-');
        if !plain {
            return Err(anyhow!(
                "{path:?} must be keys or indexes joined by `.`, each of [A-Za-z0-9_-]"
            ));
        }
    }
    Ok(())
}

/// Reject a manifest-declared relative path that escapes the module root:
/// a leading `/`/`\`, or any `..` path segment. Shared by asset-path and
/// widget-entry/assets validation — `ctx` is prepended to the error message
/// (e.g. `"widget #0: \`entry\`"`).
fn reject_traversal(path: &str, ctx: &str) -> Result<()> {
    let trimmed = path.trim();
    if trimmed.starts_with('/') || trimmed.starts_with('\\') {
        return Err(anyhow!(
            "{ctx} must be relative to the module root, got {:?}",
            path
        ));
    }
    for segment in trimmed.split(['/', '\\']) {
        if segment == ".." {
            return Err(anyhow!(
                "{ctx} must not contain `..` segments, got {:?}",
                path
            ));
        }
    }
    Ok(())
}

/// Authoring constraint (design 5.2.5): a widget `entry` must live
/// inside the widget's `assets` directory, because the registered
/// entry is normalized assets-relative and resolved against the
/// prefix-stripped repository keys
/// (`modules/{module_key}/widgets/{id}/{entry}`).
///
/// Validates the declared `entry`/`assets` strings directly (so a bad
/// path fails fast with a clear, field-scoped error) in addition to
/// calling `entry_relative_to_assets()`, which independently enforces
/// the same rule (via `normalize_rel_path`) for every install-time
/// caller — this is a second, earlier checkpoint, not a replacement.
/// `entry_relative_to_assets()` alone would miss a `..`-containing
/// `assets` directory when no `entry` is declared, since it returns
/// `Ok(None)` before ever inspecting `assets` in that case.
fn validate_widget_entries(widgets: &[ModuleWidget]) -> Result<()> {
    for (i, w) in widgets.iter().enumerate() {
        if let Some(entry) = &w.entry {
            reject_traversal(entry, &format!("widget #{i}: `entry`"))?;
        }
        if let Some(assets) = &w.assets {
            let ctx = format!("widget #{i}: `assets`");
            reject_traversal(assets, &ctx)?;
            ModuleDirectory::Widgets.require_path_inside(assets, &ctx)?;
        }
        w.entry_relative_to_assets()
            .map_err(|e| anyhow!("widget #{i}: {e}"))?;
    }
    Ok(())
}

/// Enforce where each widget may be placed and what it may host.
///
/// Hosting is system-provenance only: the scene manager draws a hosting
/// widget itself, so declaring one binds engine behavior the same way a
/// `native` action does.
fn validate_widget_surfaces(widgets: &[ModuleWidget], provenance: InstallProvenance) -> Result<()> {
    for (i, w) in widgets.iter().enumerate() {
        let label = format!("widget #{i} ({})", w.id);
        if w.surfaces.is_empty() {
            return Err(anyhow!(
                "{label}: `surfaces` must name at least one of {}",
                WIDGET_SURFACES.join(", ")
            ));
        }
        let mut placed_on: HashSet<&str> = HashSet::with_capacity(w.surfaces.len());
        for surface in &w.surfaces {
            validate_surface(surface, &format!("{label}: `surfaces`"))?;
            if !placed_on.insert(surface.as_str()) {
                return Err(anyhow!("{label}: `surfaces` lists {surface:?} twice"));
            }
        }

        let Some(hosted) = w.hosts_surface.as_deref() else {
            continue;
        };
        if provenance != InstallProvenance::System {
            return Err(anyhow!(
                "{label}: `hostsSurface` may only be declared by a bundled system module"
            ));
        }
        validate_surface(hosted, &format!("{label}: `hostsSurface`"))?;
        if placed_on.contains(hosted) {
            return Err(anyhow!(
                "{label}: a widget cannot be placed on the surface it hosts ({hosted:?})"
            ));
        }
        if w.entry.is_some() {
            return Err(anyhow!(
                "{label}: a widget that hosts a surface is drawn by the scene manager, so it declares no `entry`"
            ));
        }
    }
    Ok(())
}

/// Check the transition and effect kinds each widget declares for itself. An
/// id ends up in a CSS attribute selector in the widget's stylesheet and in a
/// behavior's `kind`, so it is held to the token the scene model accepts
/// there, and it may not shadow a kind the overlay plays itself, which would
/// be played instead.
fn validate_widget_behavior_kinds(widgets: &[ModuleWidget]) -> Result<()> {
    for (i, w) in widgets.iter().enumerate() {
        let label = format!("widget #{i} ({})", w.id);
        let declared: [(&str, &str, &[ManifestWidgetBehaviorKind], &[&str]); 2] = [
            (
                "transitions",
                "transition",
                &w.transitions,
                &HOST_TRANSITION_KINDS,
            ),
            ("effects", "effect", &w.effects, &HOST_EFFECT_KINDS),
        ];
        for (field, noun, kinds, host_kinds) in declared {
            if kinds.is_empty() {
                continue;
            }
            if w.hosts_surface.is_some() {
                return Err(anyhow!(
                    "{label}: a widget that hosts a surface has no content of its own to animate, so it declares no `{field}`"
                ));
            }
            let mut seen: HashSet<&str> = HashSet::with_capacity(kinds.len());
            for kind in kinds {
                let id = kind.id.as_str();
                if !is_widget_behavior_kind(id) {
                    return Err(anyhow!(
                        "{label}: {noun} id {id:?} must be a lowercase letter followed by up to 31 lowercase letters, digits or '-'"
                    ));
                }
                if host_kinds.contains(&id) {
                    return Err(anyhow!(
                        "{label}: {noun} id {id:?} is one the overlay plays itself"
                    ));
                }
                if !seen.insert(id) {
                    return Err(anyhow!("{label}: `{field}` lists {id:?} twice"));
                }
                let text = kind.label.trim();
                if text.is_empty() || text.chars().count() > WIDGET_BEHAVIOR_LABEL_MAX {
                    return Err(anyhow!(
                        "{label}: {noun} {id:?} needs a label of 1 to {WIDGET_BEHAVIOR_LABEL_MAX} characters"
                    ));
                }
            }
        }
    }
    Ok(())
}

/// `^[a-z][a-z0-9-]{0,31}$`. Must match `KIND_ID` in @woofx3/scene's
/// model/entity-types.ts and `WIDGET_BEHAVIOR_KIND` in the module SDK's
/// widget-behaviors.ts.
fn is_widget_behavior_kind(id: &str) -> bool {
    let mut chars = id.chars();
    let Some(first) = chars.next() else {
        return false;
    };
    first.is_ascii_lowercase()
        && id.len() <= 32
        && chars.all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == '-')
}

fn validate_surface(surface: &str, context: &str) -> Result<()> {
    if !WIDGET_SURFACES.contains(&surface) {
        return Err(anyhow!(
            "{context}: unknown surface {surface:?}; expected one of {}",
            WIDGET_SURFACES.join(", ")
        ));
    }
    Ok(())
}

/// Validate every field declaration on the manifest — a trigger's `schema`,
/// an action's `schema`, a widget's `settingsSchema`, and `settings`.
///
/// All four are the same vocabulary, so they are checked by the same rules.
/// Serde has already done the structural half by the time this runs: the
/// container must be a bare array, `id`/`label`/`type` must be present, and
/// `deny_unknown_fields` rejects `key`, `fieldType`, `name`, `default` and
/// plain typos. What is left are the rules serde cannot express.
///
/// This is what makes the contract single-shaped rather than merely
/// documented as such. The previous arrangement — four accepted container
/// shapes, no validation, and a consumer that silently dropped what it did not
/// recognise — is how a widget came to declare five settings and render none.
fn validate_field_lists(manifest: &ModuleManifest) -> Result<()> {
    for (i, t) in manifest.triggers.iter().enumerate() {
        if let Some(fields) = &t.schema {
            validate_field_list(fields, &format!("trigger #{i} ({}): `schema`", t.id))?;
        }
    }
    for (i, a) in manifest.actions.iter().enumerate() {
        let context = format!("action #{i} ({}): `schema`", a.id);
        validate_field_list(&a.schema, &context)?;
        refuse_any_text(&a.schema, &context)?;
        refuse_trigger_only_keys(&a.schema, &context)?;
    }
    for (i, w) in manifest.widgets.iter().enumerate() {
        if let Some(fields) = &w.settings_schema {
            let context = format!("widget #{i} ({}): `settingsSchema`", w.id);
            validate_field_list(fields, &context)?;
            refuse_trigger_only_keys(fields, &context)?;
        }
    }
    for (i, r) in manifest.resources.iter().enumerate() {
        let context = format!("resource #{i} ({}): `schema`", r.kind);
        validate_field_list(&r.schema, &context)?;
        refuse_trigger_only_keys(&r.schema, &context)?;
    }
    validate_settings(&manifest.settings)
}

/// `anyText` words a trigger field set to "any". A step's setting is never
/// "any" - left empty it is unset, which `missingText` words - so on an action
/// field it would be a promise the UI never keeps.
fn refuse_any_text(fields: &[ManifestConfigField], context: &str) -> Result<()> {
    for (i, field) in fields.iter().enumerate() {
        if field.any_text.is_some() {
            return Err(anyhow!(
                "{context} field #{i} ({}): `anyText` applies only to trigger fields; an action field left empty is worded by `missingText`",
                field.id.trim()
            ));
        }
    }
    Ok(())
}

/// `scope` and `prefix` word and bind a trigger's filter. No other form has a
/// filter, so there they would do nothing.
fn refuse_trigger_only_keys(fields: &[ManifestConfigField], context: &str) -> Result<()> {
    for (i, field) in fields.iter().enumerate() {
        for (key, set) in [
            ("scope", field.scope.is_some()),
            ("prefix", field.prefix.is_some()),
        ] {
            if set {
                return Err(anyhow!(
                    "{context} field #{i} ({}): `{key}` applies only to trigger fields",
                    field.id.trim()
                ));
            }
        }
    }
    Ok(())
}

/// `scope` widens what `eventPath` can read to the event's envelope, and only
/// to the attributes a condition can be written on.
fn validate_scope(field: &ManifestConfigField, context: &str) -> Result<()> {
    let Some(scope) = &field.scope else {
        return Ok(());
    };
    if scope != EVENT_ENVELOPE_SCOPE {
        return Err(anyhow!(
            "{context}: unknown `scope` {scope:?}; expected {EVENT_ENVELOPE_SCOPE:?}"
        ));
    }
    let path = field.event_path.as_deref().unwrap_or_default();
    if !ENVELOPE_PATHS.contains(&path) {
        return Err(anyhow!(
            "{context}: `eventPath` {path:?} is not in the envelope; expected one of {}",
            ENVELOPE_PATHS.join(", ")
        ));
    }
    Ok(())
}

/// A select's `options` are distinct values. Without a `source` they are the
/// whole list, so the default must be one of them. With a `source` they are
/// pinned entries the form lists ahead of the fetched ones, and the default
/// may name a fetched value the manifest cannot know, so it is only required
/// to be text.
fn validate_select_options(field: &ManifestConfigField, context: &str) -> Result<()> {
    let options = field.options.as_deref().unwrap_or_default();
    let mut seen: HashSet<&str> = HashSet::with_capacity(options.len());
    for option in options {
        if !seen.insert(option.value.as_str()) {
            return Err(anyhow!(
                "{context}: option value {:?} is listed twice",
                option.value
            ));
        }
    }
    if field.source.is_some() {
        if let Some(default) = &field.default_value
            && !default.is_string()
        {
            return Err(anyhow!(
                "{context}: `defaultValue` {default} must be a string; a select's values are text"
            ));
        }
        return Ok(());
    }
    match field.default_value.as_ref().and_then(|d| d.as_str()) {
        Some(default) if seen.contains(default) => Ok(()),
        Some(default) => Err(anyhow!(
            "{context}: `defaultValue` {default:?} is not one of the `options`"
        )),
        None => Err(anyhow!(
            "{context}: a `select` without a `source` needs a `defaultValue` that is one of its `options`"
        )),
    }
}

/// Field types whose value is never a string; a `visibleWhen` on one of them
/// can never match.
const NON_TEXT_FIELD_TYPES: [&str; 6] = ["number", "range", "toggle", "button", "layout", "list"];

/// `visibleWhen` names another field of the same top-level list, one that is
/// itself always shown, and the values that reveal this one.
fn validate_visible_when(
    field: &ManifestConfigField,
    siblings: &[ManifestConfigField],
    context: &str,
) -> Result<()> {
    let Some(condition) = &field.visible_when else {
        return Ok(());
    };
    if condition.field == field.id {
        return Err(anyhow!(
            "{context}: `visibleWhen.field` cannot name the field itself"
        ));
    }
    let Some(target) = siblings.iter().find(|s| s.id == condition.field) else {
        return Err(anyhow!(
            "{context}: `visibleWhen.field` {:?} is not a field of this list",
            condition.field
        ));
    };
    if target.visible_when.is_some() {
        return Err(anyhow!(
            "{context}: `visibleWhen.field` {:?} has a `visibleWhen` of its own; conditions go one level only",
            condition.field
        ));
    }
    if NON_TEXT_FIELD_TYPES.contains(&target.field_type.as_str()) {
        return Err(anyhow!(
            "{context}: `visibleWhen.field` {:?} is a `{}` field, which never holds text, so the condition could not match",
            condition.field,
            target.field_type
        ));
    }
    if condition.one_of.is_empty() || condition.one_of.iter().any(|v| v.trim().is_empty()) {
        return Err(anyhow!(
            "{context}: `visibleWhen.oneOf` must list at least one non-empty value"
        ));
    }
    Ok(())
}

fn validate_field_list(fields: &[ManifestConfigField], context: &str) -> Result<()> {
    let mut seen: HashSet<&str> = HashSet::with_capacity(fields.len());
    for (i, field) in fields.iter().enumerate() {
        let id = field.id.trim();
        if id.is_empty() {
            return Err(anyhow!(
                "{context} field #{i}: `id` is required and must be non-empty"
            ));
        }
        if field.label.trim().is_empty() {
            return Err(anyhow!(
                "{context} field #{i} ({id}): `label` must be non-empty"
            ));
        }
        validate_field_type(&field.field_type, &format!("{context} field #{i} ({id})"))?;
        reject_theme_field(&field.field_type, &format!("{context} field #{i} ({id})"))?;
        // A select with nothing to select, or a resource picker that does not
        // say what to pick, renders a dead control. Both are cheap to catch
        // here and confusing to debug in a form.
        if field.field_type == "select"
            && field.source.is_none()
            && field.options.as_ref().is_none_or(|o| o.is_empty())
        {
            return Err(anyhow!(
                "{context} field #{i} ({id}): `select` needs `options` or a `source`"
            ));
        }
        if field.field_type == "select" {
            validate_select_options(field, &format!("{context} field #{i} ({id})"))?;
        }
        if field.field_type == "resource_ref" {
            let Some(kind) = field.resource_kind.as_deref() else {
                return Err(anyhow!(
                    "{context} field #{i} ({id}): `resource_ref` needs `resourceKind`"
                ));
            };
            parse_kind_ref(
                kind,
                &format!("{context} field #{i} ({id}): `resourceKind`"),
            )?;
        }
        validate_database_columns_source(field, fields, &format!("{context} field #{i} ({id})"))?;
        if field.field_type == "button" && field.action.is_none() {
            return Err(anyhow!(
                "{context} field #{i} ({id}): `button` needs an `action`"
            ));
        }
        if field.field_type == "layout" {
            validate_surface(
                field.surface.as_deref().unwrap_or_default(),
                &format!("{context} field #{i} ({id}): `layout` needs a `surface`"),
            )?;
        }
        validate_item_fields(field, &format!("{context} field #{i} ({id})"))?;
        validate_visible_when(field, fields, &format!("{context} field #{i} ({id})"))?;
        validate_operators(field, &format!("{context} field #{i} ({id})"))?;
        validate_scope(field, &format!("{context} field #{i} ({id})"))?;
        if let Some(prefix) = &field.prefix
            && prefix.trim().is_empty()
        {
            return Err(anyhow!(
                "{context} field #{i} ({id}): `prefix` must be non-empty"
            ));
        }
        // An empty `anyText` is meaningful - it drops the part of the sentence -
        // but whitespace alone is neither that nor words, so it is a slip.
        if let Some(any_text) = &field.any_text
            && !any_text.is_empty()
            && any_text.trim().is_empty()
        {
            return Err(anyhow!(
                "{context} field #{i} ({id}): `anyText` must be words or exactly \"\" to drop the phrase"
            ));
        }
        if let Some(missing_text) = &field.missing_text
            && missing_text.trim().is_empty()
        {
            return Err(anyhow!(
                "{context} field #{i} ({id}): `missingText` must be non-empty"
            ));
        }
        if !seen.insert(id) {
            return Err(anyhow!("{context}: duplicate field `id` {id:?}"));
        }
    }
    Ok(())
}

/// `operators` offers the user a choice of comparison for a number, so it
/// needs a number to compare, a real choice, and a default (`operator`) that
/// is one of the choices.
fn validate_operators(field: &ManifestConfigField, context: &str) -> Result<()> {
    let Some(operators) = &field.operators else {
        return Ok(());
    };
    if field.field_type != "number" {
        return Err(anyhow!(
            "{context}: `operators` is only allowed on a `number` field"
        ));
    }
    if operators.len() < 2 {
        return Err(anyhow!(
            "{context}: `operators` must offer at least two comparisons; for one, use `operator` alone"
        ));
    }
    let mut seen: HashSet<&str> = HashSet::with_capacity(operators.len());
    for operator in operators {
        if !COMPARISON_OPERATORS.contains(&operator.as_str()) {
            return Err(anyhow!(
                "{context}: unknown comparison {operator:?} in `operators`; expected one of {}",
                COMPARISON_OPERATORS.join(", ")
            ));
        }
        if !seen.insert(operator) {
            return Err(anyhow!("{context}: `operators` lists {operator:?} twice"));
        }
    }
    match &field.operator {
        Some(default) if operators.contains(default) => Ok(()),
        Some(default) => Err(anyhow!(
            "{context}: `operator` {default:?} must be one of `operators`, as it is the default choice"
        )),
        None => Err(anyhow!(
            "{context}: `operators` needs an `operator` naming the default choice"
        )),
    }
}

/// A `databaseColumns` source lists the columns of the database a sibling
/// `resource_ref` field chooses, so it names that sibling in `databaseField`.
/// A `database_values` field is filled per column and needs the source to
/// know them; only it and a `select` can show columns.
///
/// The sibling's `resourceKind` must be `database` or `woofx3:database`. A
/// bare `database` in another module would name that module's own kind,
/// which the db service refuses at run time as not a database.
fn validate_database_columns_source(
    field: &ManifestConfigField,
    siblings: &[ManifestConfigField],
    context: &str,
) -> Result<()> {
    let source = field.source.as_ref().filter(|s| {
        s.get("kind").and_then(serde_json::Value::as_str) == Some(DATABASE_COLUMNS_SOURCE)
    });
    let Some(source) = source else {
        if field.field_type == DATABASE_VALUES_FIELD_TYPE {
            return Err(anyhow!(
                "{context}: `{DATABASE_VALUES_FIELD_TYPE}` needs a `source` of kind {DATABASE_COLUMNS_SOURCE:?}"
            ));
        }
        return Ok(());
    };
    if field.field_type != "select" && field.field_type != DATABASE_VALUES_FIELD_TYPE {
        return Err(anyhow!(
            "{context}: a {DATABASE_COLUMNS_SOURCE:?} source fits only a `select` or `{DATABASE_VALUES_FIELD_TYPE}` field"
        ));
    }
    let Some(database_field) = source
        .get("databaseField")
        .and_then(serde_json::Value::as_str)
    else {
        return Err(anyhow!(
            "{context}: a {DATABASE_COLUMNS_SOURCE:?} source needs `databaseField`, the field choosing the database"
        ));
    };
    let Some(target) = siblings.iter().find(|s| s.id == database_field) else {
        return Err(anyhow!(
            "{context}: `databaseField` {database_field:?} is not a field of this list"
        ));
    };
    let names_database = target.field_type == "resource_ref"
        && target.resource_kind.as_deref().is_some_and(|kind| {
            kind == DATABASE_RESOURCE_KIND
                || kind == format!("{SYSTEM_MODULE_ID}:{DATABASE_RESOURCE_KIND}")
        });
    if !names_database {
        return Err(anyhow!(
            "{context}: `databaseField` {database_field:?} must be a `resource_ref` field of kind {DATABASE_RESOURCE_KIND:?}"
        ));
    }
    Ok(())
}

/// A `list` field declares the fields of one row, and only a `list` does.
fn validate_item_fields(field: &ManifestConfigField, context: &str) -> Result<()> {
    validate_list_rows(&field.field_type, field.item_fields.as_deref(), context)
}

/// The `itemFields` rule for anything that can be a `list`: a field or a
/// module setting.
fn validate_list_rows(
    field_type: &str,
    item_fields: Option<&[ManifestConfigField]>,
    context: &str,
) -> Result<()> {
    let Some(item_fields) = item_fields else {
        if field_type == "list" {
            return Err(anyhow!("{context}: `list` needs `itemFields`"));
        }
        return Ok(());
    };
    if field_type != "list" {
        return Err(anyhow!("{context}: only a `list` field takes `itemFields`"));
    }
    if item_fields.is_empty() {
        return Err(anyhow!(
            "{context}: `itemFields` must name at least one field"
        ));
    }
    for (i, item) in item_fields.iter().enumerate() {
        if item.visible_when.is_some() {
            return Err(anyhow!(
                "{context}: item field #{i} ({}) has `visibleWhen`, which a list row does not take",
                item.id
            ));
        }
        if item
            .source
            .as_ref()
            .and_then(|s| s.get("kind"))
            .and_then(serde_json::Value::as_str)
            == Some(DATABASE_COLUMNS_SOURCE)
        {
            return Err(anyhow!(
                "{context}: item field #{i} ({}) lists database columns; sources in a list row are not resolved",
                item.id
            ));
        }
        if !LIST_ITEM_FIELD_TYPES.contains(&item.field_type.as_str()) {
            return Err(anyhow!(
                "{context}: item field #{i} ({}) has type {:?}; a list row takes only: {}",
                item.id,
                item.field_type,
                LIST_ITEM_FIELD_TYPES.join(", ")
            ));
        }
    }
    validate_field_list(item_fields, &format!("{context}: `itemFields`"))
}

/// Validate every declared trigger `sentence` against its trigger's `schema`.
///
/// The UI renders the sentence by substituting each `{fieldId}`, so anything
/// it cannot substitute would show a raw brace to the end user. Rejected at
/// install, naming the trigger:
///
///   - a sentence that is empty or only whitespace
///   - an unbalanced `{` or `}`, or a `{` inside a placeholder - there is no
///     escape syntax, so literal braces are not expressible
///   - a placeholder that is not the `id` of a field in the trigger's `schema`
///
/// Runs after `validate_field_lists`, so field ids are already known to be
/// non-empty and unique.
fn validate_trigger_sentences(triggers: &[ManifestTrigger]) -> Result<()> {
    for (i, t) in triggers.iter().enumerate() {
        let Some(sentence) = &t.sentence else {
            continue;
        };
        validate_sentence(
            sentence,
            t.schema.iter().flatten(),
            &format!("trigger #{i} ({}): `sentence`", t.id),
            "trigger",
        )?;
    }
    Ok(())
}

/// Validate every declared action `sentence` against its action's `schema`,
/// by the same rules as `validate_trigger_sentences`. A placeholder names one
/// of the action's own settings only: a value a step takes from an earlier
/// step is still configured through one of those settings.
fn validate_action_sentences(actions: &[ManifestAction]) -> Result<()> {
    for (i, a) in actions.iter().enumerate() {
        let Some(sentence) = &a.sentence else {
            continue;
        };
        validate_sentence(
            sentence,
            a.schema.iter(),
            &format!("action #{i} ({}): `sentence`", a.id),
            "action",
        )?;
    }
    Ok(())
}

/// Check one sentence template: non-empty, well-formed braces, and every
/// placeholder the id of one of `fields`. `owner` names the kind that
/// declares the sentence in the rejection message.
fn validate_sentence<'a>(
    sentence: &str,
    fields: impl Iterator<Item = &'a ManifestConfigField>,
    label: &str,
    owner: &str,
) -> Result<()> {
    if sentence.trim().is_empty() {
        return Err(anyhow!("{label} must be non-empty"));
    }
    let field_ids: HashSet<&str> = fields.map(|f| f.id.trim()).collect();
    for placeholder in sentence_placeholders(sentence).map_err(|e| anyhow!("{label}: {e}"))? {
        if !field_ids.contains(placeholder) {
            return Err(anyhow!(
                "{label}: placeholder {{{placeholder}}} names no field in this {owner}'s `schema`"
            ));
        }
    }
    Ok(())
}

/// The `{placeholder}` names in a sentence template, in order, or why the
/// template's braces are malformed.
fn sentence_placeholders(sentence: &str) -> Result<Vec<&str>, String> {
    let mut placeholders = Vec::new();
    let mut open: Option<usize> = None;
    for (at, c) in sentence.char_indices() {
        match (c, open) {
            ('{', Some(_)) => {
                return Err(format!("nested `{{` at byte {at}"));
            }
            ('{', None) => {
                open = Some(at);
            }
            ('}', None) => {
                return Err(format!("unmatched `}}` at byte {at}"));
            }
            ('}', Some(start)) => {
                let name = &sentence[start + 1..at];
                if name.is_empty() {
                    return Err(format!("empty placeholder `{{}}` at byte {start}"));
                }
                placeholders.push(name);
                open = None;
            }
            _ => {}
        }
    }
    if let Some(start) = open {
        return Err(format!("unclosed `{{` at byte {start}"));
    }
    Ok(placeholders)
}

fn validate_settings(settings: &[ManifestSetting]) -> Result<()> {
    let mut seen: HashSet<&str> = HashSet::with_capacity(settings.len());
    for (i, setting) in settings.iter().enumerate() {
        let id = setting.id.trim();
        if id.is_empty() {
            return Err(anyhow!(
                "setting #{i}: `id` is required and must be non-empty"
            ));
        }
        if setting.label.trim().is_empty() {
            return Err(anyhow!("setting #{i} ({id}): `label` must be non-empty"));
        }
        if lib_sandbox::oauth::is_reserved_setting_key(id) {
            return Err(anyhow!(
                "setting #{i} ({id}): ids starting with `oauth.` are reserved for the tokens the engine keeps"
            ));
        }
        // `secret` and `url` are settings-only types: no trigger, action or
        // widget field holds one, so they stay out of CONFIG_FIELD_TYPES.
        if setting.setting_type == SECRET_SETTING_TYPE {
            if setting.default_value.is_some() {
                return Err(anyhow!(
                    "setting #{i} ({id}): a `secret` setting cannot declare `defaultValue`; the manifest would ship the secret"
                ));
            }
        } else if setting.setting_type == URL_SETTING_TYPE {
            if setting.default_value.is_some() {
                return Err(anyhow!(
                    "setting #{i} ({id}): a `url` setting cannot declare `defaultValue`; its origin is a destination the streamer chooses, and a manifest destination goes in `permissions` as `net:<host>`"
                ));
            }
        } else {
            validate_field_type(&setting.setting_type, &format!("setting #{i} ({id})"))?;
            reject_theme_field(&setting.setting_type, &format!("setting #{i} ({id})"))?;
            if setting.setting_type == DATABASE_VALUES_FIELD_TYPE {
                return Err(anyhow!(
                    "setting #{i} ({id}): `{DATABASE_VALUES_FIELD_TYPE}` is an action parameter; a module setting has no database to fill"
                ));
            }
        }
        validate_list_setting(setting, &format!("setting #{i} ({id})"))?;
        if setting.setting_type == "button" && setting.action.is_null() {
            return Err(anyhow!("setting #{i} ({id}): `button` needs an `action`"));
        }
        validate_resource_ref_setting(setting, &format!("setting #{i} ({id})"))?;
        if !seen.insert(id) {
            return Err(anyhow!("duplicate setting `id` {id:?}"));
        }
    }
    Ok(())
}

/// A `list` setting declares the fields of one row, the same as a `list`
/// field anywhere else, and only a `list` setting does. Its value is a JSON
/// array, so a declared default must be one.
fn validate_list_setting(setting: &ManifestSetting, context: &str) -> Result<()> {
    validate_list_rows(
        &setting.setting_type,
        setting.item_fields.as_deref(),
        context,
    )?;
    if setting.setting_type != "list" {
        return Ok(());
    }
    if let Some(default) = &setting.default_value
        && !matches!(
            serde_json::from_str::<serde_json::Value>(default),
            Ok(serde_json::Value::Array(_))
        )
    {
        return Err(anyhow!(
            "{context}: a `list` setting's `defaultValue` must be a JSON array, as text"
        ));
    }
    Ok(())
}

/// A `resource_ref` setting names the kind it links to, and may say what
/// install creates when it is empty. Neither field means anything elsewhere.
fn validate_resource_ref_setting(setting: &ManifestSetting, context: &str) -> Result<()> {
    if setting.setting_type != "resource_ref" {
        if setting.resource_kind.is_some() {
            return Err(anyhow!(
                "{context}: `resourceKind` is only for a `resource_ref` setting"
            ));
        }
        if setting.create.is_some() {
            return Err(anyhow!(
                "{context}: `create` is only for a `resource_ref` setting"
            ));
        }
        return Ok(());
    }
    let Some(kind) = setting.resource_kind.as_deref() else {
        return Err(anyhow!("{context}: `resource_ref` needs `resourceKind`"));
    };
    parse_kind_ref(kind, &format!("{context}: `resourceKind`"))?;
    // The value is an instance's canonical id, which only an existing
    // instance has; a manifest cannot know it ahead of install.
    if setting.default_value.is_some() {
        return Err(anyhow!(
            "{context}: a `resource_ref` setting cannot declare `defaultValue`; use `create` to link an instance at install"
        ));
    }
    if let Some(create) = &setting.create {
        validate_segment(
            &create.instance_id,
            &format!("{context}: `create.instanceId`"),
        )?;
        if create.display_name.trim().is_empty() {
            return Err(anyhow!("{context}: `create.displayName` must be non-empty"));
        }
        if create.settings.as_ref().is_some_and(|s| !s.is_object()) {
            return Err(anyhow!("{context}: `create.settings` must be an object"));
        }
    }
    Ok(())
}

fn validate_field_type(field_type: &str, context: &str) -> Result<()> {
    if !CONFIG_FIELD_TYPES.contains(&field_type) {
        return Err(anyhow!(
            "{context}: unknown `type` {field_type:?}; expected one of {}",
            CONFIG_FIELD_TYPES.join(", ")
        ));
    }
    Ok(())
}

/// A `theme` field is the engine's to add, to a widget that declares a
/// contract; declared by hand it would have no contract to list themes for.
fn reject_theme_field(field_type: &str, context: &str) -> Result<()> {
    if field_type == THEME_FIELD_TYPE {
        return Err(anyhow!(
            "{context}: a `theme` field cannot be declared; declare a `theme` contract on the widget and the engine adds the picker"
        ));
    }
    Ok(())
}

/// Validate every declared `emits` / `returns` shape.
///
/// Serde has already enforced the structure by the time this runs — a `fields`
/// that is not a list, or an entry missing `path` or `type`, fails at parse.
/// What is left are the rules serde cannot express, and each one is reported
/// with the offending module resource named so the author can find it:
///
///   - a `path` must be non-empty
///   - a `type` must be one of the accepted tokens
///   - paths must be unique within one shape
///   - `identity`, `anonymousWhen` and `displayName` must be well-formed (see
///     `validate_identity_annotation`), and appear only on a trigger's `emits`
///   - `summary` and `details` must be well-formed templates over the shape's
///     paths (see `validate_alert_templates`), and appear only on a trigger's
///     `emits`
///
/// A duplicate path is rejected rather than deduplicated. A path is a
/// variable's identity, so two entries under one path are either redundant or
/// contradictory, and nothing here can tell which the author meant.
/// Deduplicating would mean silently picking one — harmless if they match,
/// arbitrary if they do not. Rejecting covers both without guessing, and a
/// duplicate is an author slip that should not reach a manifest anyway.
///
/// This runs before any database or file-system side effect, so a bad
/// declaration aborts the install rather than landing a shape that renders
/// wrong variables forever.
fn validate_data_shapes(triggers: &[ManifestTrigger], actions: &[ManifestAction]) -> Result<()> {
    for (i, t) in triggers.iter().enumerate() {
        if let Some(shape) = &t.emits {
            validate_data_shape(
                shape,
                DataShapeOwner::TriggerEmits,
                &format!("trigger #{i} ({}): `emits`", t.id),
            )?;
        }
    }
    for (i, a) in actions.iter().enumerate() {
        if let Some(shape) = &a.returns {
            validate_data_shape(
                shape,
                DataShapeOwner::ActionReturns,
                &format!("action #{i} ({}): `returns`", a.id),
            )?;
        }
    }
    Ok(())
}

/// An action's `taxonomy` files it in the action picker: the first entry's
/// first segment is the rail section and its second the heading inside it.
/// The vocabulary stays open, so only the shape is checked: a path with an
/// empty or odd segment would otherwise land the action under a blank
/// heading, with nothing telling the author why.
fn validate_action_taxonomies(actions: &[ManifestAction]) -> Result<()> {
    for (i, a) in actions.iter().enumerate() {
        let context = format!("action #{i} ({}): `taxonomy`", a.id);
        validate_taxonomy(&a.taxonomy, &context)?;
    }
    Ok(())
}

fn known_category(id: &str) -> Option<&'static Category> {
    CATEGORIES.iter().find(|category| category.id == id)
}

/// Every trigger and action with what it is and how it is offered, labelled for a
/// message.
fn offers(manifest: &ModuleManifest) -> impl Iterator<Item = (String, EntryKind, &ManifestOffer)> {
    let triggers = manifest.triggers.iter().enumerate().map(|(i, t)| {
        (
            format!("trigger #{i} ({})", t.id),
            EntryKind::Trigger,
            &t.offer,
        )
    });
    let actions = manifest.actions.iter().enumerate().map(|(i, a)| {
        let kind = if a.offer.lookup {
            EntryKind::Lookup
        } else {
            EntryKind::Action
        };
        (format!("action #{i} ({})", a.id), kind, &a.offer)
    });
    triggers.chain(actions)
}

/// Refuse what is wrong whatever engine reads it. A category this engine does not
/// know is left to `offer_warnings`: it may come from a newer contract.
fn validate_offers(manifest: &ModuleManifest, provenance: InstallProvenance) -> Result<()> {
    for (label, _, offer) in offers(manifest) {
        for (key, text) in [
            ("category", &offer.category),
            ("icon", &offer.icon),
            ("label", &offer.label),
        ] {
            if text.as_ref().is_some_and(|text| text.trim().is_empty()) {
                return Err(anyhow!("{label}: `{key}` must be non-empty"));
            }
        }
        if let Some(kind) = &offer.resource_kind {
            parse_kind_ref(kind, "resourceKind").map_err(|e| anyhow!("{label}: {e}"))?;
        }
        let answers = [
            offer.category.is_some(),
            offer.resource_kind.is_some(),
            offer.internal,
        ];
        if answers.into_iter().filter(|given| *given).count() > 1 {
            return Err(anyhow!(
                "{label}: set only one of `category`, `resourceKind` and `internal`"
            ));
        }
        if offer.also_outside_app && offer.internal {
            return Err(anyhow!(
                "{label}: `alsoOutsideApp` lists the entry, and `internal` keeps it from being listed"
            ));
        }
        if offer.also_outside_app && provenance == InstallProvenance::System {
            return Err(anyhow!(
                "{label}: `alsoOutsideApp` is for installed modules; a system module's entry is always listed by what it is about"
            ));
        }
    }
    for (i, t) in manifest.triggers.iter().enumerate() {
        let label = format!("trigger #{i} ({})", t.id);
        if t.offer.lookup {
            return Err(anyhow!("{label}: only an action can be a `lookup`"));
        }
        let placed = t.offer.category.is_some() || t.offer.resource_kind.is_some();
        if t.trigger_type == WEBHOOK_TRIGGER_TYPE && (placed || t.offer.also_outside_app) {
            return Err(anyhow!(
                "{label}: a webhook trigger cannot be offered; put `category` on the eventbus trigger its handler returns"
            ));
        }
        refuse_category_kind(&t.offer, &label, EntryKind::Trigger, "triggers")?;
    }
    for (i, a) in manifest.actions.iter().enumerate() {
        let label = format!("action #{i} ({})", a.id);
        if !a.offer.lookup {
            refuse_category_kind(&a.offer, &label, EntryKind::Action, "actions")?;
            continue;
        }
        if a.returns.is_none() {
            return Err(anyhow!(
                "{label}: a `lookup` needs `returns`, which says what later steps can use"
            ));
        }
        refuse_category_kind(&a.offer, &label, EntryKind::Lookup, "lookups")?;
    }
    Ok(())
}

fn refuse_category_kind(
    offer: &ManifestOffer,
    label: &str,
    kind: EntryKind,
    kind_name: &str,
) -> Result<()> {
    let Some(id) = &offer.category else {
        return Ok(());
    };
    match known_category(id) {
        Some(category) if !category.kinds.contains(&kind) => Err(anyhow!(
            "{label}: `category` {id:?} is not a category for {kind_name}"
        )),
        _ => Ok(()),
    }
}

/// What an install accepts but its author should know: the entry works and is
/// found under its module, only not everywhere the manifest asks for.
pub fn offer_warnings(manifest: &ModuleManifest) -> Vec<String> {
    offers(manifest)
        .filter_map(|(label, kind, offer)| {
            // Without a category, its event or the kind of thing it works on says
            // where it goes.
            let id = offer.category.as_ref()?;
            match known_category(id) {
                None => Some(format!(
                    "{label}: this engine does not know the category {id:?}, so the entry may be listed under \"Everything else\""
                )),
                Some(category) if offer.also_outside_app && !category.shared_kinds.contains(&kind) => Some(format!(
                    "{label}: `alsoOutsideApp` has no effect on an entry that is only found under its module"
                )),
                Some(_) => None,
            }
        })
        .collect()
}

/// Each entry a dotted path of `[A-Za-z0-9_-]` segments, no entry twice.
fn validate_taxonomy(entries: &[String], context: &str) -> Result<()> {
    let mut seen: HashSet<&str> = HashSet::with_capacity(entries.len());
    for entry in entries {
        let well_formed = entry.split('.').all(|segment| {
            !segment.is_empty()
                && segment
                    .chars()
                    .all(|c| c.is_ascii_alphanumeric() || c == '_' || c == '-')
        });
        if !well_formed {
            return Err(anyhow!(
                "{context}: {entry:?} must be names joined by `.`, each of [A-Za-z0-9_-] (e.g. \"platform.obs\")"
            ));
        }
        if !seen.insert(entry.as_str()) {
            return Err(anyhow!("{context}: {entry:?} is listed twice"));
        }
    }
    Ok(())
}

/// Which side of the contract a shape describes. Only an event payload says
/// who an event is about and how it reads as an alert; a function result is
/// never attributed or shown as an alert, so `identity`, `summary` or
/// `details` on `returns` would be a promise nothing reads.
#[derive(Clone, Copy, PartialEq, Eq)]
enum DataShapeOwner {
    TriggerEmits,
    ActionReturns,
}

fn validate_data_shape(
    shape: &ManifestDataShape,
    owner: DataShapeOwner,
    context: &str,
) -> Result<()> {
    let mut types_by_path: HashMap<&str, &str> = HashMap::with_capacity(shape.fields.len());
    for (i, field) in shape.fields.iter().enumerate() {
        let path = field.path.trim();
        if path.is_empty() {
            return Err(anyhow!(
                "{context} field #{i}: `path` is required and must be non-empty"
            ));
        }
        if !DATA_SHAPE_FIELD_TYPES.contains(&field.field_type.as_str()) {
            return Err(anyhow!(
                "{context} field #{i} ({path}): unknown `type` {:?}; expected one of {}",
                field.field_type,
                DATA_SHAPE_FIELD_TYPES.join(", ")
            ));
        }
        if let Some(label) = &field.label
            && label.trim().is_empty()
        {
            return Err(anyhow!(
                "{context} field #{i} ({path}): `label` must be non-empty"
            ));
        }
        if types_by_path
            .insert(path, field.field_type.as_str())
            .is_some()
        {
            return Err(anyhow!("{context}: duplicate `path` {path:?}"));
        }
    }
    for (i, field) in shape.fields.iter().enumerate() {
        let path = field.path.trim();
        let field_context = format!("{context} field #{i} ({path})");
        validate_identity_annotation(field, &types_by_path, owner, &field_context)?;
        validate_field_options(field, &field_context)?;
    }
    validate_alert_templates(shape, &types_by_path, owner, context)?;
    Ok(())
}

/// Check a shape's `summary` and `details` templates.
///
/// Both use the trigger `sentence` brace grammar, but their placeholders name
/// `fields` paths rather than `schema` ids, since they are filled from the
/// event's data. Each template must hold at least one placeholder: a summary
/// with none says nothing the trigger's name does not, and the UI drops a
/// detail only when its values are missing, so a constant detail would show
/// on every alert.
fn validate_alert_templates(
    shape: &ManifestDataShape,
    types_by_path: &HashMap<&str, &str>,
    owner: DataShapeOwner,
    context: &str,
) -> Result<()> {
    if owner == DataShapeOwner::ActionReturns {
        if shape.summary.is_some() {
            return Err(anyhow!(
                "{context}: `summary` is only allowed on a trigger's `emits`"
            ));
        }
        if shape.details.is_some() {
            return Err(anyhow!(
                "{context}: `details` is only allowed on a trigger's `emits`"
            ));
        }
        return Ok(());
    }
    if let Some(summary) = &shape.summary {
        validate_alert_template(summary, types_by_path, &format!("{context}: `summary`"))?;
    }
    if let Some(details) = &shape.details {
        if details.len() > DATA_SHAPE_DETAILS_MAX {
            return Err(anyhow!(
                "{context}: `details` has {} entries; at most {DATA_SHAPE_DETAILS_MAX} are allowed",
                details.len()
            ));
        }
        for (i, detail) in details.iter().enumerate() {
            validate_alert_template(detail, types_by_path, &format!("{context}: `details` #{i}"))?;
        }
    }
    Ok(())
}

fn validate_alert_template(
    template: &str,
    types_by_path: &HashMap<&str, &str>,
    label: &str,
) -> Result<()> {
    if template.trim().is_empty() {
        return Err(anyhow!("{label} must be non-empty"));
    }
    let placeholders = sentence_placeholders(template).map_err(|e| anyhow!("{label}: {e}"))?;
    if placeholders.is_empty() {
        return Err(anyhow!(
            "{label} must name at least one field as a `{{path}}` placeholder"
        ));
    }
    for placeholder in placeholders {
        if !types_by_path.contains_key(placeholder) {
            return Err(anyhow!(
                "{label}: placeholder {{{placeholder}}} is not a `path` declared in this shape's `fields`"
            ));
        }
    }
    Ok(())
}

/// Check one field's `identity`, `anonymousWhen` and `displayName`.
///
/// The two references are only meaningful relative to an identity, so either
/// one without `identity` is rejected rather than ignored: it is a slip in
/// the manifest, and dropping it would leave anonymous events attributed to
/// whatever placeholder id the platform sends. A reference must name a field
/// declared in the same shape with the type it is read as, because consumers
/// read it from the very payload the identity came from. `displayName` must
/// name a different field than the identity: an id is not a name, and a
/// self-reference would show ids where names were promised.
fn validate_identity_annotation(
    field: &ManifestDataShapeField,
    types_by_path: &HashMap<&str, &str>,
    owner: DataShapeOwner,
    context: &str,
) -> Result<()> {
    let Some(identity) = field.identity.as_deref() else {
        if field.anonymous_when.is_some() {
            return Err(anyhow!(
                "{context}: `anonymousWhen` is only allowed on a field with `identity`"
            ));
        }
        if field.display_name.is_some() {
            return Err(anyhow!(
                "{context}: `displayName` is only allowed on a field with `identity`"
            ));
        }
        return Ok(());
    };
    if owner == DataShapeOwner::ActionReturns {
        return Err(anyhow!(
            "{context}: `identity` is only allowed on a trigger's `emits`"
        ));
    }
    if !DATA_SHAPE_IDENTITIES.contains(&identity) {
        return Err(anyhow!(
            "{context}: unknown `identity` {identity:?}; expected one of {}",
            DATA_SHAPE_IDENTITIES.join(", ")
        ));
    }
    if !DATA_SHAPE_IDENTITY_FIELD_TYPES.contains(&field.field_type.as_str()) {
        return Err(anyhow!(
            "{context}: `identity` requires `type` to be one of {}, not {:?}",
            DATA_SHAPE_IDENTITY_FIELD_TYPES.join(", "),
            field.field_type
        ));
    }
    if let Some(reference) = field.anonymous_when.as_deref() {
        validate_sibling_reference(
            reference,
            "anonymousWhen",
            "boolean",
            types_by_path,
            context,
        )?;
    }
    if let Some(reference) = field.display_name.as_deref() {
        if field.field_type != "string" {
            return Err(anyhow!(
                "{context}: `displayName` is only allowed on a `string` identity; one name \
                 cannot name each viewer of an `{}`",
                field.field_type
            ));
        }
        if reference == field.path.trim() {
            return Err(anyhow!(
                "{context}: `displayName` {reference:?} names the identity field itself"
            ));
        }
        validate_sibling_reference(reference, "displayName", "string", types_by_path, context)?;
    }
    Ok(())
}

/// Check a field's `options`: a non-empty list of distinct values, each of
/// the field's own type and each with a label. A value of another type could
/// never equal what the payload carries, so a condition built from it would
/// silently never match.
fn validate_field_options(field: &ManifestDataShapeField, context: &str) -> Result<()> {
    let Some(options) = field.options.as_deref() else {
        return Ok(());
    };
    if !DATA_SHAPE_OPTION_FIELD_TYPES.contains(&field.field_type.as_str()) {
        return Err(anyhow!(
            "{context}: `options` requires `type` to be one of {}, not {:?}",
            DATA_SHAPE_OPTION_FIELD_TYPES.join(", "),
            field.field_type
        ));
    }
    if options.is_empty() {
        return Err(anyhow!(
            "{context}: `options` must list at least one value; leave it out when the values are open"
        ));
    }
    let mut seen: Vec<&serde_json::Value> = Vec::with_capacity(options.len());
    for (i, option) in options.iter().enumerate() {
        let matches_type = match field.field_type.as_str() {
            "string" => option.value.is_string(),
            "number" => option.value.is_number(),
            _ => false,
        };
        if !matches_type {
            return Err(anyhow!(
                "{context}: option #{i} value {} is not a {}",
                option.value,
                field.field_type
            ));
        }
        if option.label.trim().is_empty() {
            return Err(anyhow!(
                "{context}: option #{i} ({}) needs a non-empty `label`",
                option.value
            ));
        }
        if seen
            .iter()
            .any(|earlier| same_option_value(earlier, &option.value))
        {
            return Err(anyhow!(
                "{context}: option value {} is listed twice",
                option.value
            ));
        }
        seen.push(&option.value);
    }
    Ok(())
}

/// Whether two option values are the same value to a comparison. Numbers are
/// compared by value, so `1` and `1.0`, or `1e3` and `1000`, are one option
/// however the manifest spells them.
fn same_option_value(a: &serde_json::Value, b: &serde_json::Value) -> bool {
    match (a.as_f64(), b.as_f64()) {
        (Some(x), Some(y)) => x == y,
        _ => a == b,
    }
}

fn validate_sibling_reference(
    reference: &str,
    key: &str,
    expected_type: &str,
    types_by_path: &HashMap<&str, &str>,
    context: &str,
) -> Result<()> {
    match types_by_path.get(reference) {
        None => Err(anyhow!(
            "{context}: `{key}` {reference:?} is not a `path` declared in the same shape"
        )),
        Some(&found) if found != expected_type => Err(anyhow!(
            "{context}: `{key}` {reference:?} must name a `{expected_type}` field, not `{found}`"
        )),
        Some(_) => Ok(()),
    }
}

/// Cheap manifest-time validation for `assets[]`: each entry must have
/// a non-empty `path` that doesn't try to escape the module root.
/// Existence inside the zip is checked at install time by the upload
/// path (via `resolve_zip_file`) so this stays pure / IO-free.
/// Reject a non-empty `acceptedEvents` on a widget.
///
/// Scenes are only ever sent alerts, and alerts reach alert widgets by name,
/// so an event type here would route nothing. Rejecting it by name tells the
/// author why, where serde dropping the field would leave a widget silently
/// waiting on events that never come. An empty list asks for nothing and
/// stays installable.
fn validate_no_accepted_events(widgets: &[ModuleWidget]) -> Result<()> {
    for (i, w) in widgets.iter().enumerate() {
        if !w.accepted_events.is_empty() {
            return Err(anyhow!(
                "widget #{i} ({}): `acceptedEvents` is no longer supported. Scenes receive alerts \
                 through alert widgets, by name; remove the field.",
                w.id
            ));
        }
    }
    Ok(())
}

/// Reject the retired `overlays[]` surface.
///
/// It never had a catalog registration or a serving route, so a declared
/// overlay uploaded a file and then resolved to nothing -- and an author had
/// no way to find that out except by noticing their overlay never appeared.
/// Scenes replaced it: a module contributes widgets, and the operator composes
/// them into a scene addressed by an overlay token minted in the UI.
///
/// An error rather than a warning, because a warning is what this already was
/// and it did not stop anyone from depending on the field.
fn validate_no_overlays(manifest: &ModuleManifest) -> Result<()> {
    if manifest.overlays.is_empty() {
        return Ok(());
    }
    let ids: Vec<&str> = manifest
        .overlays
        .iter()
        .map(|o| {
            if o.id.is_empty() {
                "<unnamed>"
            } else {
                o.id.as_str()
            }
        })
        .collect();
    Err(anyhow!(
        "`overlays` is no longer supported (declared: {}). Overlays are composed in the UI: \
         publish the visual as a widget under `widgets[]`, then place it on a scene and point \
         a browser source at that scene's overlay token.",
        ids.join(", ")
    ))
}

fn validate_asset_paths(assets: &[ManifestAsset]) -> Result<()> {
    for (i, a) in assets.iter().enumerate() {
        let trimmed = a.path.trim();
        if trimmed.is_empty() {
            return Err(anyhow!(
                "asset #{i} ({}): `path` is required and must be non-empty",
                a.id
            ));
        }
        let ctx = format!("asset #{i} ({}): `path`", a.id);
        reject_traversal(&a.path, &ctx)?;
        ModuleDirectory::Assets.require_path_inside(&a.path, &ctx)?;
    }
    Ok(())
}

/// A theme file is copied into the served `themes/` tree, so it may only come
/// from a directory that is already public: its own `themes/` or `assets/`.
/// Naming a function source would publish it.
fn validate_theme_file_paths(themes: &[ManifestTheme]) -> Result<()> {
    for (i, t) in themes.iter().enumerate() {
        for file in t.files() {
            let ctx = format!("theme #{i} ({}): file", t.id);
            reject_traversal(file, &ctx)?;
            if ModuleDirectory::Themes
                .require_path_inside(file, &ctx)
                .is_err()
            {
                ModuleDirectory::Assets.require_path_inside(file, &ctx)?;
            }
        }
    }
    Ok(())
}

/// A function's source is stored where its manifest path says, and only
/// `functions/` is kept off the public asset route, so a path elsewhere
/// would publish the source.
fn validate_function_paths(functions: &[ManifestFunction]) -> Result<()> {
    for (i, f) in functions.iter().enumerate() {
        let ctx = format!("function #{i} ({}): `path`", f.id);
        reject_traversal(&f.path, &ctx)?;
        ModuleDirectory::Functions.require_path_inside(&f.path, &ctx)?;
    }
    Ok(())
}

/// Validate and return the manifest's top-level id.
fn require_module_id(manifest: &ModuleManifest) -> Result<String> {
    let trimmed = manifest.id.trim();
    if trimmed.is_empty() {
        return Err(anyhow!(
            "manifest top-level `id` is required and must be non-empty"
        ));
    }
    validate_segment(trimmed, "manifest top-level id")?;
    Ok(trimmed.to_string())
}

/// Per-kind lookup table built during Pass 1. Maps the manifest-local id
/// to its canonical id and its index in the source vector. Order is
/// preserved via `manifest_index` so callers can produce
/// manifest-order-stable Vec outputs.
struct KindTable {
    entries: HashMap<String, KindEntry>,
}

struct KindEntry {
    canonical_id: CanonicalId,
    manifest_index: usize,
}

fn build_kind_table<T>(
    module_id: &str,
    kind: ResourceKind,
    items: &[T],
    id_of: impl Fn(&T) -> &str,
) -> Result<KindTable> {
    let mut table = HashMap::with_capacity(items.len());
    for (i, item) in items.iter().enumerate() {
        let id_raw = id_of(item).trim();
        if id_raw.is_empty() {
            return Err(anyhow!(
                "{kind} #{i}: `id` is required and must be non-empty"
            ));
        }
        validate_segment(id_raw, &format!("{kind} #{i} id"))?;
        let canonical = CanonicalId::new(module_id, kind, id_raw)?;
        let prior = table.insert(
            id_raw.to_string(),
            KindEntry {
                canonical_id: canonical,
                manifest_index: i,
            },
        );
        if prior.is_some() {
            return Err(anyhow!(
                "{kind} #{i}: duplicate id {id_raw:?} (each {kind} id must be unique within this manifest)"
            ));
        }
    }
    Ok(KindTable { entries: table })
}

/// Project a KindTable into a manifest-ordered Vec via a per-entry
/// constructor. Used for kinds that have no references to resolve
/// (triggers, functions).
fn entries_to_resolved<R>(table: &KindTable, build: impl Fn(&KindEntry) -> R) -> Vec<R> {
    let mut entries: Vec<&KindEntry> = table.entries.values().collect();
    entries.sort_by_key(|e| e.manifest_index);
    entries.into_iter().map(build).collect()
}

fn resolve_actions(
    items: &[ManifestAction],
    actions_table: &KindTable,
    functions_table: &KindTable,
) -> Result<Vec<ResolvedAction>> {
    let mut out = Vec::with_capacity(items.len());
    for (i, action) in items.iter().enumerate() {
        let entry = actions_table
            .entries
            .get(action.id.trim())
            .ok_or_else(|| anyhow!("internal: action #{i} missing from action table"))?;
        let implementation = resolve_action_impl(
            &action.implementation,
            functions_table,
            &format!("action #{i} ({})", action.id),
        )?;
        out.push(ResolvedAction {
            canonical_id: entry.canonical_id.clone(),
            implementation,
        });
    }
    Ok(out)
}

fn resolve_action_impl(
    impl_: &ManifestActionImpl,
    functions_table: &KindTable,
    field_label: &str,
) -> Result<ResolvedActionImpl> {
    match impl_ {
        ManifestActionImpl::Native { handler } => {
            let handler = handler.trim();
            if handler.is_empty() {
                return Err(anyhow!(
                    "{field_label}: `native` needs a non-empty `handler`"
                ));
            }
            Ok(ResolvedActionImpl::Native {
                handler: handler.to_string(),
            })
        }
        ManifestActionImpl::Function { function } => {
            let target = function.trim();
            if target.is_empty() {
                return Err(anyhow!(
                    "{field_label}: `function` field is empty for type=function action"
                ));
            }
            let canonical = resolve_local_or_canonical(
                target,
                ResourceKind::Function,
                functions_table,
                &format!("{field_label} function"),
            )?;
            Ok(ResolvedActionImpl::Function {
                canonical_function_id: canonical,
            })
        }
    }
}

fn resolve_commands(
    items: &[ManifestCommand],
    commands_table: &KindTable,
    workflows_table: &KindTable,
    actions_table: &KindTable,
) -> Result<Vec<ResolvedCommand>> {
    let mut out = Vec::with_capacity(items.len());
    for (i, command) in items.iter().enumerate() {
        let entry = commands_table
            .entries
            .get(command.id.trim())
            .ok_or_else(|| anyhow!("internal: command #{i} missing from command table"))?;
        let workflow = match command.workflow.as_deref() {
            Some(raw) if !raw.trim().is_empty() => Some(resolve_local_or_canonical(
                raw.trim(),
                ResourceKind::Workflow,
                workflows_table,
                &format!("command #{i} ({}) workflow", command.id),
            )?),
            _ => None,
        };
        if workflow.is_some() && !command.actions.is_empty() {
            return Err(anyhow!(
                "command #{i} ({}): declare either `workflow` or `actions`, not both",
                command.id
            ));
        }
        let mut step_actions = Vec::with_capacity(command.actions.len());
        for (si, step) in command.actions.iter().enumerate() {
            step_actions.push(
                step.action()
                    .map(|action| {
                        resolve_local_or_canonical(
                            action.trim(),
                            ResourceKind::Action,
                            actions_table,
                            &format!("command #{i} ({}) action #{si}", command.id),
                        )
                    })
                    .transpose()?,
            );
        }
        out.push(ResolvedCommand {
            canonical_id: entry.canonical_id.clone(),
            workflow,
            step_actions,
        });
    }
    Ok(out)
}

fn resolve_workflows(
    items: &[ManifestWorkflow],
    workflows_table: &KindTable,
    triggers_table: &KindTable,
    actions_table: &KindTable,
) -> Result<Vec<ResolvedWorkflow>> {
    let mut out = Vec::with_capacity(items.len());
    for (i, workflow) in items.iter().enumerate() {
        let entry = workflows_table
            .entries
            .get(workflow.id.trim())
            .ok_or_else(|| anyhow!("internal: workflow #{i} missing from workflow table"))?;
        let trigger = resolve_workflow_trigger(
            workflow.trigger.trim(),
            triggers_table,
            &format!("workflow #{i} ({}) trigger", workflow.id),
        )?;
        let mut step_actions = Vec::with_capacity(workflow.steps.len());
        for (si, step) in workflow.steps.iter().enumerate() {
            let action_canonical = step
                .action()
                .map(|action| {
                    resolve_local_or_canonical(
                        action.trim(),
                        ResourceKind::Action,
                        actions_table,
                        &format!("workflow #{i} ({}) step #{si} action", workflow.id),
                    )
                })
                .transpose()?;
            step_actions.push(action_canonical);
        }
        out.push(ResolvedWorkflow {
            canonical_id: entry.canonical_id.clone(),
            trigger,
            step_actions,
        });
    }
    Ok(out)
}

fn resolve_widgets(
    items: &[ModuleWidget],
    widgets_table: &KindTable,
) -> Result<Vec<ResolvedWidget>> {
    let mut out = Vec::with_capacity(items.len());
    for (i, widget) in items.iter().enumerate() {
        let entry = widgets_table
            .entries
            .get(widget.id.trim())
            .ok_or_else(|| anyhow!("internal: widget #{i} missing from widget table"))?;
        out.push(ResolvedWidget {
            canonical_id: entry.canonical_id.clone(),
        });
    }
    Ok(out)
}

/// Decide whether a workflow's `trigger` names a declaration or an event.
///
/// The form is inferred rather than tagged: a canonical id is recognisable on
/// sight, and requiring a discriminator key for something already unambiguous
/// is noise in every manifest.
///
/// The one genuinely ambiguous case is a bare word. `t1` could be a local
/// trigger id or an event type, and guessing wrong on a typo would produce a
/// workflow that installs cleanly and never fires. Event types in this system
/// are always dotted, so a dotless value that matches no local trigger is
/// treated as a mistyped reference and rejected.
fn resolve_workflow_trigger(
    raw: &str,
    triggers_table: &KindTable,
    label: &str,
) -> Result<WorkflowTriggerRef> {
    if raw.is_empty() {
        return Err(anyhow!("{label}: must name a trigger or an event type"));
    }

    if raw.contains(CANONICAL_ID_SEPARATOR) {
        let canonical =
            resolve_local_or_canonical(raw, ResourceKind::Trigger, triggers_table, label)?;
        return Ok(WorkflowTriggerRef::Resource(canonical));
    }

    if triggers_table.entries.contains_key(raw) {
        let canonical =
            resolve_local_or_canonical(raw, ResourceKind::Trigger, triggers_table, label)?;
        return Ok(WorkflowTriggerRef::Resource(canonical));
    }

    if !raw.contains('.') {
        return Err(anyhow!(
            "{label}: {raw:?} matches no trigger in this manifest, and is not an event type \
             (event types are dotted, e.g. \"follow.received\")"
        ));
    }

    Ok(WorkflowTriggerRef::Event(raw.to_string()))
}

/// Resolve a reference field that's either a manifest-local id or a full
/// canonical id pointing at any module. Validates the kind matches in the
/// canonical case and returns a clear error message in all failure modes.
fn resolve_local_or_canonical(
    raw: &str,
    expected_kind: ResourceKind,
    local_table: &KindTable,
    field_label: &str,
) -> Result<CanonicalId> {
    if raw.is_empty() {
        return Err(anyhow!("{field_label}: empty reference"));
    }
    if looks_like_canonical_id(raw) {
        let parts: Vec<&str> = raw.split(CANONICAL_ID_SEPARATOR).collect();
        // looks_like_canonical_id guarantees parts.len() == 3 and non-empty parts.
        let parsed_kind = parts[1];
        if parsed_kind != expected_kind.as_str() {
            return Err(anyhow!(
                "{field_label}: canonical id {raw:?} kind {parsed_kind:?} does not match expected kind {expected_kind}"
            ));
        }
        return CanonicalId::new(parts[0], expected_kind, parts[2]);
    }
    if let Some(entry) = local_table.entries.get(raw) {
        Ok(entry.canonical_id.clone())
    } else {
        Err(anyhow!(
            "{field_label}: reference {raw:?} does not match any {expected_kind} declared in this manifest"
        ))
    }
}

#[cfg(test)]
#[path = "manifest_validate_function_refs_test.rs"]
mod function_refs_tests;

#[cfg(test)]
mod tests {
    use super::*;

    /// The bundled system module installs at every boot, so a manifest it cannot
    /// validate fails there rather than here. Checked against the real file.
    #[test]
    fn the_bundled_woofx3_manifest_validates() {
        let raw = include_str!("../../../modules/woofx3/manifest.json");
        let manifest: ModuleManifest =
            serde_json::from_str(raw).expect("bundled woofx3 manifest parses");
        validate_with_provenance(&manifest, InstallProvenance::System)
            .expect("bundled woofx3 manifest validates as a system module");

        for (kind, expected) in [
            (
                "counter",
                &[
                    "lifetime",
                    "initialValue",
                    "step",
                    "goals",
                    "announceEveryTime",
                ][..],
            ),
            ("timer", &["lifetime", "duration"][..]),
            (
                "queue",
                &["lifetime", "capacity", "allowDuplicates", "approveInto"][..],
            ),
            ("schedule", &["lifetime", "interval", "runWhileOffline"][..]),
        ] {
            let declared = manifest
                .resources
                .iter()
                .find(|resource| resource.kind == kind)
                .unwrap_or_else(|| panic!("woofx3 declares the {kind} resource kind"));
            let fields: Vec<&str> = declared
                .schema
                .iter()
                .map(|field| field.id.as_str())
                .collect();
            assert_eq!(fields, expected, "{kind}");
        }
    }

    /// The sample theme pack is the reference for authors, so it has to fit
    /// the bundled Timer widget's contract as that contract stands.
    #[test]
    fn the_sample_theme_pack_fits_the_bundled_timer_contract() {
        let bundled: ModuleManifest =
            serde_json::from_str(include_str!("../../../modules/woofx3/manifest.json"))
                .expect("bundled woofx3 manifest parses");
        let pack: ModuleManifest = serde_json::from_str(include_str!(
            "../../../examples/theme-packs/timer-neon/manifest.json"
        ))
        .expect("sample theme pack parses");
        validate(&pack).expect("sample theme pack validates");

        let timer = bundled
            .widgets
            .iter()
            .find(|w| w.id == "timer")
            .expect("woofx3 declares the timer widget");
        let contract = timer
            .theme
            .as_ref()
            .expect("the timer widget declares a theme contract");
        for t in &pack.themes {
            assert_eq!(t.target, "woofx3:widget:timer");
            theme::check_against_contract(t, contract).expect("sample theme fits the contract");
        }
        let mut installed = HashMap::new();
        installed.insert("woofx3".to_string(), bundled.version.clone());
        theme::check_requires(&pack.requires, &installed)
            .expect("the bundled version satisfies the sample pack's requires");
    }

    fn parse(json: &str) -> ModuleManifest {
        serde_json::from_str(json).expect("manifest parse")
    }

    fn minimal(extra: &str) -> ModuleManifest {
        let json = format!(
            r#"{{
                "id": "test_mod",
                "name": "Test Mod",
                "version": "1.0.0"
                {extra}
            }}"#
        );
        parse(&json)
    }

    // ---------------------------------------------------------------
    // `native` actions
    // ---------------------------------------------------------------

    #[test]
    fn a_system_module_may_declare_a_native_action() {
        let m = parse(&format!(
            r#"{{"id": "{SYSTEM_MODULE_ID}", "name": "woofx3", "version": "1.0.0",
                 "actions": [{{"id": "alert", "name": "Alert", "type": "native", "handler": "alert"}}]}}"#
        ));
        let resolved = validate_with_provenance(&m, InstallProvenance::System).expect("system ok");
        assert_eq!(
            resolved.actions[0].implementation,
            ResolvedActionImpl::Native {
                handler: "alert".to_string()
            }
        );
    }

    #[test]
    fn test_validate_min_engine_version_shape() {
        let cases = [
            ("", true),
            (r#","minEngineVersion": "0.88.0""#, true),
            (r#","minEngineVersion": "1.0.0-rc.1""#, true),
            (r#","minEngineVersion": "0.88""#, false),
            (r#","minEngineVersion": "v0.88.0""#, false),
            (r#","minEngineVersion": "^0.88.0""#, false),
            (",\"minEngineVersion\": \"\"", false),
        ];
        for (extra, ok) in cases {
            let result = validate(&minimal(extra));
            assert_eq!(result.is_ok(), ok, "{extra}: {:?}", result.err());
        }
    }

    // Otherwise a manifest becomes a way to bind a workflow step to whatever
    // engine internals happen to be registered.
    #[test]
    fn a_user_upload_may_not_declare_a_native_action() {
        let m = minimal(
            r#",
            "actions": [{ "id": "alert", "name": "Alert", "type": "native", "handler": "alert" }]"#,
        );
        let err = validate(&m)
            .expect_err("uploads may not name engine handlers")
            .to_string();
        assert!(err.contains("action #0 (alert)"), "names the action: {err}");
        assert!(err.contains("native"), "{err}");
    }

    #[test]
    fn a_native_action_needs_a_handler() {
        let m = parse(&format!(
            r#"{{"id": "{SYSTEM_MODULE_ID}", "name": "woofx3", "version": "1.0.0",
                 "actions": [{{"id": "alert", "name": "Alert", "type": "native", "handler": "  "}}]}}"#
        ));
        let err = validate_with_provenance(&m, InstallProvenance::System)
            .expect_err("an empty handler dispatches nowhere")
            .to_string();
        assert!(err.contains("handler"), "{err}");
    }

    // A native action resolves nothing, so it must not be made to look like a
    // function reference that failed to resolve.
    #[test]
    fn a_native_action_does_not_need_a_function_to_exist() {
        let m = parse(&format!(
            r#"{{"id": "{SYSTEM_MODULE_ID}", "name": "woofx3", "version": "1.0.0",
                 "actions": [{{"id": "print", "name": "Print", "type": "native", "handler": "print"}}]}}"#
        ));
        validate_with_provenance(&m, InstallProvenance::System)
            .expect("no functions declared, and none needed");
    }

    // ---------------------------------------------------------------
    // Reserved system module id
    // ---------------------------------------------------------------

    #[test]
    fn rejects_a_user_upload_claiming_the_system_module_id() {
        let json =
            format!(r#"{{"id": "{SYSTEM_MODULE_ID}", "name": "Impostor", "version": "1.0.0"}}"#);
        let m = parse(&json);
        let err = validate(&m)
            .expect_err("a user upload must not claim it")
            .to_string();
        assert!(
            err.contains(SYSTEM_MODULE_ID),
            "names the reserved id: {err}"
        );
        assert!(err.contains("reserved"), "{err}");
    }

    #[test]
    fn accepts_a_system_install_of_the_reserved_id() {
        let json =
            format!(r#"{{"id": "{SYSTEM_MODULE_ID}", "name": "woofx3", "version": "1.0.0"}}"#);
        let m = parse(&json);
        validate_with_provenance(&m, InstallProvenance::System).expect("system install is allowed");
    }

    // The match is exact. A prefix or substring test would deny ids nobody
    // reserved and that no bundled declaration will ever use.
    #[test]
    fn accepts_ordinary_ids_that_merely_contain_the_reserved_one() {
        for id in ["woofx3party", "my_woofx3", "woofx3_extras"] {
            let m = parse(&format!(
                r#"{{"id": "{id}", "name": "M", "version": "1.0.0"}}"#
            ));
            validate(&m).unwrap_or_else(|e| panic!("{id} should install: {e}"));
        }
    }

    // ---------------------------------------------------------------
    // Webhook triggers
    // ---------------------------------------------------------------

    const WEBHOOK_TRIGGER: &str =
        r#"{ "id": "orders", "name": "Orders", "type": "webhook", "handler": "handle_order" }"#;

    fn with_webhook_function(trigger: &str, extra: &str) -> ModuleManifest {
        minimal(&format!(
            r#", "triggers": [{trigger}],
            "functions": [{{ "id": "handle_order", "name": "Handle", "runtime": "js", "path": "functions/h.js" }}]{extra}"#
        ))
    }

    fn rejection(trigger: &str, extra: &str) -> String {
        validate(&with_webhook_function(trigger, extra))
            .expect_err("manifest must be rejected")
            .to_string()
    }

    #[test]
    fn accepts_a_webhook_trigger_with_a_handler() {
        validate(&with_webhook_function(WEBHOOK_TRIGGER, "")).expect("validate ok");
    }

    #[test]
    fn rejects_a_webhook_trigger_without_a_handler() {
        let err = rejection(
            r#"{ "id": "orders", "name": "Orders", "type": "webhook" }"#,
            "",
        );
        assert!(err.contains("must name its `handler`"), "{err}");
    }

    #[test]
    fn rejects_a_handler_that_names_no_function() {
        let err = rejection(
            r#"{ "id": "orders", "name": "Orders", "type": "webhook", "handler": "missing" }"#,
            "",
        );
        assert!(err.contains(r#""missing""#), "names the handler: {err}");
    }

    #[test]
    fn rejects_a_handler_on_an_eventbus_trigger() {
        let err = rejection(
            r#"{ "id": "t1", "name": "T1", "type": "eventbus", "event": "store.order.created", "handler": "handle_order" }"#,
            "",
        );
        assert!(err.contains("only valid on"), "{err}");
    }

    #[test]
    fn rejects_bus_and_builder_fields_on_a_webhook_trigger() {
        for (field, json) in [
            ("`event`", r#""event": "store.order.created""#),
            (
                "`schema`",
                r#""schema": [{ "id": "a", "label": "A", "type": "text" }]"#,
            ),
            (
                "`emits`",
                r#""emits": { "fields": [{ "path": "a", "type": "string" }] }"#,
            ),
            ("`sentence`", r#""sentence": "An order arrives""#),
            ("`allowVariants`", r#""allowVariants": true"#),
        ] {
            let trigger = format!(
                r#"{{ "id": "orders", "name": "Orders", "type": "webhook", "handler": "handle_order", {json} }}"#
            );
            let err = rejection(&trigger, "");
            assert!(err.contains(field), "{field}: {err}");
        }
    }

    #[test]
    fn rejects_reserved_prefixes_on_bus_triggers() {
        for event in [
            "webhook.other_mod.orders",
            "db.module.trigger.registered",
            "engine.obs.execute",
            "platform.gateway.api.execute",
            "platform.gateway.token.get",
            "engine.alert.enqueue",
            "ui.alert.queued",
            "engine.widget_queue.skip",
            "workflow.run.start",
            "workflow.run.replay",
            "workflow.run.cancel",
            "workflow.command.execute",
            "workflow.action.execute",
            "platform.gateway.send",
            "platform.capabilities.get",
            "platform.field_options.get",
            "viewer.segment.entered",
            "viewer.segment.left",
        ] {
            let trigger = format!(
                r#"{{ "id": "t1", "name": "T1", "type": "eventbus", "event": "{event}" }}"#
            );
            let err = rejection(&trigger, "");
            assert!(err.contains("reserved prefix"), "{event}: {err}");
        }
    }

    // The bundled module declares the segment edge triggers, so the engine-only
    // prefixes bind uploads alone.
    #[test]
    fn the_system_module_may_declare_engine_only_events() {
        let manifest = parse(
            r#"{"id": "mod", "name": "Mod", "version": "1.0.0",
            "triggers": [{ "id": "entered", "name": "Entered", "type": "eventbus", "event": "viewer.segment.entered" }]}"#,
        );
        validate_with_provenance(&manifest, InstallProvenance::System)
            .expect("a system module may declare viewer.* triggers");
        let err = validate(&manifest)
            .expect_err("an upload may not declare viewer.* triggers")
            .to_string();
        assert!(err.contains("reserved prefix \"viewer.\""), "{err}");
    }

    fn module_with_trigger_event(module_id: &str, event: &str) -> ModuleManifest {
        parse(&format!(
            r#"{{"id": "{module_id}", "name": "Mod", "version": "1.0.0",
            "triggers": [{{ "id": "t1", "name": "T1", "type": "eventbus", "event": "{event}" }}]}}"#
        ))
    }

    // Engine-asserted events an upload could otherwise forge through its
    // webhook handler: a chat command invocation or command change, a session
    // or setting change, a heartbeat, a workflow lifecycle event, another
    // module's lifecycle. The bundled module binds some of them and stays
    // exempt.
    #[test]
    fn test_validate_engine_asserted_events_are_reserved_for_uploads() {
        for (event, reservation) in [
            ("command.sr.invoked", "command."),
            ("session.started", "session."),
            ("setting.integration.token.updated", "setting."),
            ("MESSAGEBUS_INIT", "MESSAGEBUS_INIT"),
            (&field_options_subject(), "barkloader."),
            ("workflow.run.completed", "workflow."),
            ("workflow.health.ping", "workflow."),
            ("workflow.anything", "workflow."),
            ("module.installed", "module."),
            ("module.other_mod.order", "module."),
            ("viewer.segment.entered", "viewer."),
        ] {
            let manifest = module_with_trigger_event("store", event);
            let err = validate(&manifest)
                .expect_err("an upload may not declare an engine-asserted event")
                .to_string();
            assert!(
                err.contains(&format!("reserved prefix {reservation:?}")),
                "{event}: {err}"
            );
            validate_with_provenance(&manifest, InstallProvenance::System)
                .unwrap_or_else(|e| panic!("{event}: a system module may declare it: {e}"));
        }
    }

    // Platform modules bring the platform's events, so those stay declarable.
    #[test]
    fn test_validate_platform_events_stay_open_to_uploads() {
        for event in [
            "follow.received",
            "reward.redeemed",
            "chat.message.posted",
            "stream.started",
            "stream.ended",
        ] {
            validate(&module_with_trigger_event("store", event))
                .unwrap_or_else(|e| panic!("{event}: {e}"));
        }
    }

    #[test]
    fn test_validate_module_namespace_is_open_only_under_the_own_id() {
        validate(&parse(
            r#"{"id": "store", "name": "Mod", "version": "1.0.0",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus",
                "event": "module.store.order.created",
                "emits": { "fields": [{ "path": "orderId", "type": "string" }] } }]}"#,
        ))
        .expect("a module may declare events under module.<its id>.");
        for (module_id, event) in [
            ("store", "module.other.order"),
            ("store", "module.storefront.order"),
            ("store", "module.store"),
            ("a.b", "module.a.b.order"),
            ("change", "module.installed"),
            ("storage", "module.storage.store.changed"),
        ] {
            let err = validate(&module_with_trigger_event(module_id, event))
                .expect_err("outside the module's own namespace")
                .to_string();
            assert!(
                err.contains("reserved prefix \"module.\""),
                "{module_id} {event}: {err}"
            );
        }
    }

    fn claiming_module(claim: &str, trigger: &str) -> ModuleManifest {
        parse(&format!(
            r#"{{"id": "store", "name": "Mod", "version": "1.0.0", "eventNamespace": "{claim}",
            "triggers": [{{ "id": "t1", "name": "T1", "type": "eventbus", {trigger} }}]}}"#
        ))
    }

    const ORDER_EMITS: &str = r#""emits": { "fields": [{ "path": "orderId", "type": "string" }] }"#;

    #[test]
    fn test_validate_event_namespace_a_claimed_namespace_declares_events() {
        let trigger = format!(r#""event": "shop.order.created", {ORDER_EMITS}"#);
        validate(&claiming_module("shop", &trigger)).expect("the claimed namespace is open");
    }

    #[test]
    fn test_validate_event_namespace_an_unclaimed_namespace_is_refused() {
        let trigger = format!(r#""event": "shop.order.created", {ORDER_EMITS}"#);
        let unclaimed = parse(&format!(
            r#"{{"id": "store", "name": "Mod", "version": "1.0.0",
            "triggers": [{{ "id": "t1", "name": "T1", "type": "eventbus", {trigger} }}]}}"#
        ));
        let err = validate(&unclaimed).expect_err("no claim").to_string();
        assert!(err.contains("namespace \"shop\""), "{err}");
        assert!(err.contains("`eventNamespace`"), "{err}");

        let other = claiming_module("kofi", &trigger);
        let err = validate(&other).expect_err("another claim").to_string();
        assert!(err.contains("namespace \"shop\""), "{err}");
    }

    #[test]
    fn test_validate_event_namespace_a_system_module_needs_no_claim() {
        let manifest = parse(
            r#"{"id": "woofx3", "name": "Mod", "version": "1.0.0",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "shop.order.created" }]}"#,
        );
        validate_with_provenance(&manifest, InstallProvenance::System).expect("system exempt");
    }

    #[test]
    fn test_validate_event_namespace_refuses_a_bad_claim() {
        for (claim, expected) in [
            ("chat", "already uses"),
            ("workflow", "already uses"),
            ("alert", "already uses"),
            ("Shop", "snake_case"),
            ("shop.orders", "snake_case"),
            ("", "snake_case"),
        ] {
            let trigger = format!(r#""event": "module.store.order", {ORDER_EMITS}"#);
            let err = validate(&claiming_module(claim, &trigger))
                .expect_err("bad claim")
                .to_string();
            assert!(err.contains(expected), "{claim:?}: {err}");
        }
    }

    #[test]
    fn test_validate_event_namespace_a_declared_event_needs_emits_fields() {
        for trigger in [
            r#""event": "shop.order.created""#,
            r#""event": "shop.order.created", "emits": { "fields": [] }"#,
            r#""event": "module.store.order.created""#,
        ] {
            let err = validate(&claiming_module("shop", trigger))
                .expect_err("a declared event describes its payload")
                .to_string();
            assert!(err.contains("`emits`"), "{trigger}: {err}");
        }
    }

    #[test]
    fn test_validate_event_namespace_a_listen_needs_no_emits() {
        validate(&module_with_trigger_event("store", "follow.received"))
            .expect("listening to an engine event declares nothing");
    }

    #[test]
    fn test_validate_event_namespace_platform_taxonomy_names_a_known_platform() {
        let trigger = |taxonomy: &str| {
            format!(r#""event": "shop.order.created", "taxonomy": [{taxonomy}], {ORDER_EMITS}"#)
        };
        for ok in [
            r#""platform.shop""#,
            r#""platform.store""#,
            r#""platform.twitch", "chat.orders""#,
        ] {
            validate(&claiming_module("shop", &trigger(ok)))
                .unwrap_or_else(|e| panic!("{ok}: {e}"));
        }
        let err = validate(&claiming_module("shop", &trigger(r#""platform.kofi""#)))
            .expect_err("another module's platform")
            .to_string();
        assert!(err.contains("platform \"kofi\""), "{err}");
    }

    // A trigger with no `event` fires on its id, so the id is checked too.
    #[test]
    fn rejects_a_reserved_prefix_reached_through_the_id_fallback() {
        let err = rejection(
            r#"{ "id": "webhook.sneaky", "name": "T1", "type": "eventbus" }"#,
            "",
        );
        assert!(err.contains("reserved prefix"), "{err}");
    }

    fn action_with_field_source(event: &str, payload: &str) -> ModuleManifest {
        parse(&format!(
            r#"{{"id": "mod", "name": "Mod", "version": "1.0.0",
            "functions": [{{ "id": "f", "name": "F", "runtime": "js", "path": "functions/f.js" }}],
            "actions": [{{ "id": "a", "name": "A", "type": "function", "function": "f",
                "schema": [{{ "id": "pick", "label": "Pick", "type": "select",
                    "source": {{ "kind": "internal", "request": {{ "event": "{event}", "payload": {payload} }} }} }}] }}]}}"#
        ))
    }

    #[test]
    fn rejects_an_upload_field_source_outside_the_form_allowlist() {
        for event in [
            "engine.obs.execute",
            "engine.obs_options.get",
            "workflow.run.start",
            "platform.gateway.send",
            "platform.field_options.get",
            "some.service.command",
        ] {
            let err = validate(&action_with_field_source(event, "{}"))
                .expect_err("an upload's forms may request only allowlisted subjects")
                .to_string();
            assert!(err.contains("may request only"), "{event}: {err}");
            assert!(err.contains("`source`"), "{event}: {err}");
        }
    }

    #[test]
    fn limits_an_upload_field_source_on_the_gateway_to_allowlisted_reads_of_twitch() {
        validate(&action_with_field_source(
            GATEWAY_API_EXECUTE_SUBJECT,
            r#"{ "platform": "twitch", "command": "listChannelPointRewards", "args": {} }"#,
        ))
        .expect("the twitch platform module's reward picker asks for this read");
        for (payload, says) in [
            (
                r#"{ "platform": "twitch", "command": "addChannelModerator" }"#,
                "listChannelPointRewards",
            ),
            (r#"{ "platform": "twitch" }"#, "listChannelPointRewards"),
            (
                r#"{ "platform": "kick", "command": "listChannelPointRewards" }"#,
                "platform \"kick\"",
            ),
            (
                r#"{ "command": "listChannelPointRewards" }"#,
                "platform \"\"",
            ),
        ] {
            let err = validate(&action_with_field_source(
                GATEWAY_API_EXECUTE_SUBJECT,
                payload,
            ))
            .expect_err("only an allowlisted read of twitch is reachable from a form")
            .to_string();
            assert!(err.contains(says), "{payload}: {err}");
        }
    }

    #[test]
    fn accepts_an_upload_field_source_on_its_own_function() {
        validate(&action_with_field_source(
            &field_options_subject(),
            r#"{ "moduleId": "mod", "functionId": "f" }"#,
        ))
        .expect("a module's forms may run its own field-options function");
    }

    // The responder runs `{moduleId}:function:{functionId}` with that
    // module's permissions, so naming another module would borrow them.
    #[test]
    fn rejects_an_upload_field_source_on_another_modules_function() {
        for payload in [
            r#"{ "moduleId": "other_mod", "functionId": "f" }"#,
            r#"{ "functionId": "f" }"#,
        ] {
            let err = validate(&action_with_field_source(&field_options_subject(), payload))
                .expect_err("a form must not run another module's function")
                .to_string();
            assert!(
                err.contains("its own module's functions"),
                "{payload}: {err}"
            );
            assert!(err.contains(r#"must be "mod""#), "{payload}: {err}");
        }
    }

    #[test]
    fn rejects_an_upload_field_source_on_an_undeclared_function() {
        let err = validate(&action_with_field_source(
            &field_options_subject(),
            r#"{ "moduleId": "mod", "functionId": "missing" }"#,
        ))
        .expect_err("the field would never load")
        .to_string();
        assert!(err.contains("does not declare"), "{err}");
    }

    #[test]
    fn rejects_an_internal_upload_source_without_a_subject() {
        let err = validate(&action_with_field_source_descriptor(
            r#"{ "kind": "internal" }"#,
        ))
        .expect_err("an internal source names the subject it requests")
        .to_string();
        assert!(err.contains("`request.event`"), "{err}");
    }

    #[test]
    fn ignores_sources_the_api_does_not_send_as_requests() {
        validate(&action_with_field_source_descriptor(
            r#"{ "kind": "commands" }"#,
        ))
        .expect("a commands source resolves in the UI, not on the bus");
    }

    fn action_with_field_source_descriptor(descriptor: &str) -> ModuleManifest {
        parse(&format!(
            r#"{{"id": "mod", "name": "Mod", "version": "1.0.0",
            "actions": [{{ "id": "a", "name": "A", "type": "function", "function": "f",
                "schema": [{{ "id": "pick", "label": "Pick", "type": "select", "source": {descriptor} }}] }}],
            "functions": [{{ "id": "f", "name": "F", "runtime": "js", "path": "functions/f.js" }}]}}"#
        ))
    }

    fn action_with_select(select_extras: &str) -> ModuleManifest {
        parse(&format!(
            r#"{{"id": "mod", "name": "Mod", "version": "1.0.0",
            "actions": [{{ "id": "a", "name": "A", "type": "function", "function": "f",
                "schema": [{{ "id": "platform", "label": "Platform", "type": "select", {select_extras} }}] }}],
            "functions": [{{ "id": "f", "name": "F", "runtime": "js", "path": "functions/f.js" }}]}}"#
        )
        .replace("$SUBJECT", &field_options_subject()))
    }

    const PINNED_PLATFORM_OPTIONS: &str = r#""options": [
        { "value": "origin", "label": "Where it came from" },
        { "value": "all", "label": "Everywhere" }]"#;
    const OWN_FIELD_OPTIONS_SOURCE: &str = r#""source": { "kind": "internal", "request": {
        "event": "$SUBJECT",
        "payload": { "moduleId": "mod", "functionId": "f" } } }"#;

    #[test]
    fn test_select_options_pinned_beside_an_internal_source_validate() {
        validate(&action_with_select(&format!(
            r#""defaultValue": "origin", {PINNED_PLATFORM_OPTIONS}, {OWN_FIELD_OPTIONS_SOURCE}"#
        )))
        .expect("pinned origin and all may sit beside a source");
    }

    #[test]
    fn test_select_options_duplicate_values_are_refused() {
        for extras in [
            r#""defaultValue": "a", "options": [
                { "value": "a", "label": "A" }, { "value": "a", "label": "Again" }]"#
                .to_string(),
            format!(
                r#""defaultValue": "a", "options": [
                    {{ "value": "a", "label": "A" }}, {{ "value": "a", "label": "Again" }}], {OWN_FIELD_OPTIONS_SOURCE}"#
            ),
        ] {
            let err = validate(&action_with_select(&extras))
                .expect_err("a value listed twice is ambiguous")
                .to_string();
            assert!(err.contains("is listed twice"), "{extras}: {err}");
        }
    }

    #[test]
    fn test_select_default_without_a_source_must_be_an_option() {
        for (extras, expected) in [
            (
                format!(r#""defaultValue": "nowhere", {PINNED_PLATFORM_OPTIONS}"#),
                "is not one of the `options`",
            ),
            (
                format!(r#""defaultValue": 3, {PINNED_PLATFORM_OPTIONS}"#),
                "needs a `defaultValue`",
            ),
            (
                PINNED_PLATFORM_OPTIONS.to_string(),
                "needs a `defaultValue`",
            ),
        ] {
            let err = validate(&action_with_select(&extras))
                .expect_err("a static select needs a default it can show")
                .to_string();
            assert!(err.contains(expected), "{extras}: {err}");
        }
        validate(&action_with_select(&format!(
            r#""defaultValue": "all", {PINNED_PLATFORM_OPTIONS}"#
        )))
        .expect("a default among the options is fine");
    }

    #[test]
    fn test_select_default_with_a_source_must_be_a_string() {
        let err = validate(&action_with_select(&format!(
            r#""defaultValue": 7, {OWN_FIELD_OPTIONS_SOURCE}"#
        )))
        .expect_err("select values are text")
        .to_string();
        assert!(err.contains("must be a string"), "{err}");
        validate(&action_with_select(&format!(
            r#""defaultValue": "fetched-later", {OWN_FIELD_OPTIONS_SOURCE}"#
        )))
        .expect("a sourced default may name a value only the source knows");
        validate(&action_with_select(OWN_FIELD_OPTIONS_SOURCE))
            .expect("a sourced select may leave the default out");
    }

    #[test]
    fn test_select_source_inside_a_list_row_stays_refused_with_pinned_options() {
        let m = action_with_list_row(&format!(
            r#"{{ "id": "pick", "label": "Pick", "type": "select", "defaultValue": "origin",
                {PINNED_PLATFORM_OPTIONS}, {OWN_FIELD_OPTIONS_SOURCE} }}"#
        ));
        let err = validate(&m)
            .expect_err("pinned options do not make a nested source resolvable")
            .to_string();
        assert!(
            err.contains("internal sources are only supported on top-level fields"),
            "{err}"
        );
    }

    fn action_with_list_row(row_field: &str) -> ModuleManifest {
        parse(&format!(
            r#"{{"id": "mod", "name": "Mod", "version": "1.0.0",
            "functions": [{{ "id": "f", "name": "F", "runtime": "js", "path": "functions/f.js" }}],
            "actions": [{{ "id": "a", "name": "A", "type": "function", "function": "f",
                "schema": [{{ "id": "rows", "label": "Rows", "type": "list",
                    "itemFields": [{row_field}] }}] }}]}}"#
        ))
    }

    // The api and the UI resolve sources only on top-level fields, so a
    // request in a list row would install and then never load. This holds for
    // the system module too, and for a request that would pass on its own.
    #[test]
    fn rejects_an_internal_source_inside_a_list_row() {
        let m = action_with_list_row(
            r#"{ "id": "pick", "label": "Pick", "type": "select",
                "source": { "kind": "internal", "request": {
                    "event": "$SUBJECT",
                    "payload": { "moduleId": "mod", "functionId": "f" } } } }"#
                .replace("$SUBJECT", &field_options_subject())
                .as_str(),
        );
        let err = validate(&m)
            .expect_err("a nested source is not resolved")
            .to_string();
        assert!(
            err.contains("internal sources are only supported on top-level fields"),
            "{err}"
        );
        assert!(
            err.contains("`itemFields` field #0 (pick): `source`"),
            "{err}"
        );

        let mut system = m.clone();
        system.id = SYSTEM_MODULE_ID.to_string();
        let err = validate_with_provenance(&system, InstallProvenance::System)
            .expect_err("the system module's rows are resolved the same way")
            .to_string();
        assert!(err.contains("only supported on top-level fields"), "{err}");
    }

    fn action_with_database_fields(fields: &str) -> ModuleManifest {
        parse(&format!(
            r#"{{"id": "mod", "name": "Mod", "version": "1.0.0",
            "functions": [{{ "id": "f", "name": "F", "runtime": "js", "path": "functions/f.js" }}],
            "actions": [{{ "id": "a", "name": "A", "type": "function", "function": "f",
                "schema": [{fields}] }}]}}"#
        ))
    }

    const DATABASE_TARGET: &str = r#"{ "id": "target", "label": "Database", "type": "resource_ref", "resourceKind": "woofx3:database" }"#;

    #[test]
    fn accepts_database_values_and_a_column_select_beside_a_database_picker() {
        let fields = format!(
            r#"{DATABASE_TARGET},
            {{ "id": "values", "label": "Values", "type": "database_values",
                "source": {{ "kind": "databaseColumns", "databaseField": "target" }} }},
            {{ "id": "column", "label": "Column", "type": "select",
                "source": {{ "kind": "databaseColumns", "databaseField": "target" }} }}"#
        );
        validate(&action_with_database_fields(&fields))
            .expect("both fields read the sibling database");
    }

    #[test]
    fn rejects_database_columns_without_a_database_sibling() {
        let cases = [
            (
                r#"{ "id": "values", "label": "Values", "type": "database_values" }"#.to_string(),
                "needs a `source` of kind \"databaseColumns\"",
            ),
            (
                r#"{ "id": "values", "label": "Values", "type": "database_values",
                    "source": { "kind": "databaseColumns" } }"#
                    .to_string(),
                "needs `databaseField`",
            ),
            (
                r#"{ "id": "values", "label": "Values", "type": "database_values",
                    "source": { "kind": "databaseColumns", "databaseField": "missing" } }"#
                    .to_string(),
                "is not a field of this list",
            ),
            (
                r#"{ "id": "queue", "label": "Queue", "type": "resource_ref", "resourceKind": "queue" },
                { "id": "values", "label": "Values", "type": "database_values",
                    "source": { "kind": "databaseColumns", "databaseField": "queue" } }"#
                    .to_string(),
                "must be a `resource_ref` field of kind \"database\"",
            ),
            (
                format!(
                    r#"{DATABASE_TARGET}, {{ "id": "n", "label": "N", "type": "number",
                    "source": {{ "kind": "databaseColumns", "databaseField": "target" }} }}"#
                ),
                "fits only a `select` or `database_values` field",
            ),
        ];
        for (fields, problem) in cases {
            let err = validate(&action_with_database_fields(&fields))
                .expect_err("a database column field needs its database")
                .to_string();
            assert!(err.contains(problem), "{problem}: {err}");
        }
    }

    #[test]
    fn rejects_database_columns_inside_a_list_row() {
        let m = action_with_list_row(
            r#"{ "id": "column", "label": "Column", "type": "select",
                "source": { "kind": "databaseColumns", "databaseField": "target" } }"#,
        );
        let err = validate(&m)
            .expect_err("a row source is not resolved")
            .to_string();
        assert!(
            err.contains("sources in a list row are not resolved"),
            "{err}"
        );
    }

    #[test]
    fn rejects_a_database_values_module_setting() {
        let m = parse(
            r#"{"id": "mod", "name": "Mod", "version": "1.0.0",
            "settings": [{ "id": "values", "label": "Values", "type": "database_values" }]}"#,
        );
        let err = validate(&m)
            .expect_err("a module setting has no database")
            .to_string();
        assert!(err.contains("is an action parameter"), "{err}");
    }

    #[test]
    fn accepts_a_list_row_with_a_ui_resolved_source() {
        validate(&action_with_list_row(
            r#"{ "id": "cmd", "label": "Command", "type": "select", "source": { "kind": "commands" } }"#,
        ))
        .expect("only bus requests are limited to top-level fields");
    }

    // `ctx.local` asks on this subject on module code's behalf, stamping the
    // module's id from the invocation. A form or button sends the payload
    // its manifest declares, moduleId included, so an upload must never
    // reach it there.
    #[test]
    fn test_validate_refuses_an_upload_form_request_to_the_companion_gateway() {
        let subject = lib_sandbox::contracts::companion_gateway::SUBJECT_MODULE_REQUEST;
        let payload = r#"{ "op": "send", "moduleId": "woofx3_obs", "endpointId": "obs", "message": "x", "budgetMs": 4500 }"#;
        let err = validate(&action_with_field_source(subject, payload))
            .expect_err("a field source may not request the companion gateway")
            .to_string();
        assert!(err.contains("may request only"), "{err}");
        assert!(err.contains("`source`"), "{err}");

        let button = parse(&format!(
            r#"{{"id": "mod", "name": "Mod", "version": "1.0.0",
            "settings": [{{ "id": "go", "label": "Go", "type": "button",
                "action": {{ "kind": "internal", "request": {{ "event": "{subject}", "payload": {payload} }} }} }}]}}"#
        ));
        let err = validate(&button)
            .expect_err("a settings button may not request the companion gateway")
            .to_string();
        assert!(err.contains("setting #0 (go): `action`"), "{err}");
    }

    #[test]
    fn rejects_an_upload_settings_button_on_a_command_subject() {
        let m = parse(
            r#"{"id": "mod", "name": "Mod", "version": "1.0.0",
            "settings": [{ "id": "go", "label": "Go", "type": "button",
                "action": { "kind": "internal", "request": { "event": "engine.obs.execute" } } }]}"#,
        );
        let err = validate(&m)
            .expect_err("a button is a form request too")
            .to_string();
        assert!(err.contains("setting #0 (go): `action`"), "{err}");
    }

    #[test]
    fn the_system_modules_forms_may_read_engine_subjects() {
        let mut m = action_with_field_source("engine.obs_options.get", r#"{ "list": "scenes" }"#);
        m.id = SYSTEM_MODULE_ID.to_string();
        validate_with_provenance(&m, InstallProvenance::System)
            .expect("the system module's forms may read engine subjects");
    }

    fn system_module_with_trigger_event(event: &str) -> ModuleManifest {
        parse(&format!(
            r#"{{"id": "{SYSTEM_MODULE_ID}", "name": "woofx3", "version": "1.0.0",
            "triggers": [{{ "id": "t1", "name": "T1", "type": "eventbus", "event": "{event}" }}]}}"#
        ))
    }

    #[test]
    fn accepts_an_outbox_trigger_from_the_system_module() {
        let m = system_module_with_trigger_event("db.workflow.created");
        validate_with_provenance(&m, InstallProvenance::System)
            .expect("the system module binds the outbox");
    }

    #[test]
    fn rejects_the_webhook_prefix_even_from_the_system_module() {
        let m = system_module_with_trigger_event("webhook.other_mod.orders");
        let err = validate_with_provenance(&m, InstallProvenance::System)
            .expect_err("a webhook event is fired by its handler, never the bus")
            .to_string();
        assert!(err.contains("reserved prefix"), "{err}");
    }

    // ---------------------------------------------------------------
    // Widget surfaces
    // ---------------------------------------------------------------

    const ALERT_WIDGET: &str =
        r#"{ "id": "alert", "name": "Alert", "surfaces": ["scene"], "hostsSurface": "alert" }"#;

    fn widget_rejection(widget: &str) -> String {
        validate(&minimal(&format!(r#", "widgets": [{widget}]"#)))
            .expect_err("manifest must be rejected")
            .to_string()
    }

    fn system_module_with_widget(widget: &str) -> ModuleManifest {
        parse(&format!(
            r#"{{"id": "{SYSTEM_MODULE_ID}", "name": "woofx3", "version": "1.0.0", "widgets": [{widget}]}}"#
        ))
    }

    #[test]
    fn accepts_a_widget_declaring_its_own_transitions_and_effects() {
        let m = minimal(
            r#", "widgets": [{ "id": "w1", "name": "W1", "transitions": [{ "id": "typewriter", "label": "Typewriter" }, { "id": "wave-2", "label": "Wave" }], "effects": [{ "id": "sparkle", "label": " Sparkle " }] }]"#,
        );
        validate(&m).expect("validate ok");
        let input = m.widgets[0].to_input();
        let ids = |kinds: &[crate::db_proxy::WidgetBehaviorKindJson]| {
            kinds.iter().map(|k| k.id.clone()).collect::<Vec<_>>()
        };
        assert_eq!(
            ids(&input.behavior_kinds.transitions),
            ["typewriter", "wave-2"]
        );
        assert_eq!(ids(&input.behavior_kinds.effects), ["sparkle"]);
        assert_eq!(input.behavior_kinds.effects[0].label, "Sparkle");
        let json = serde_json::to_value(&input).expect("serialize");
        assert_eq!(json["behaviorKinds"]["effects"][0]["id"], "sparkle");
    }

    #[test]
    fn a_widget_declaring_nothing_registers_empty_kinds() {
        let m = minimal(r#", "widgets": [{ "id": "w1", "name": "W1" }]"#);
        let json = serde_json::to_value(m.widgets[0].to_input()).expect("serialize");
        assert_eq!(
            json["behaviorKinds"],
            serde_json::json!({ "transitions": [], "effects": [] })
        );
    }

    #[test]
    fn rejects_malformed_host_repeated_or_unlabelled_kinds() {
        for (field, kinds, expected) in [
            (
                "transitions",
                r#"[{ "id": "Typewriter", "label": "T" }]"#,
                "lowercase",
            ),
            (
                "transitions",
                r#"[{ "id": "type writer", "label": "T" }]"#,
                "lowercase",
            ),
            (
                "transitions",
                r#"[{ "id": "fade", "label": "Fade" }]"#,
                "plays itself",
            ),
            (
                "transitions",
                r#"[{ "id": "wave", "label": "Wave" }, { "id": "wave", "label": "Wave again" }]"#,
                "twice",
            ),
            (
                "transitions",
                r#"[{ "id": "wave", "label": "  " }]"#,
                "label",
            ),
            (
                "effects",
                r#"[{ "id": "Sparkle", "label": "S" }]"#,
                "lowercase",
            ),
            (
                "effects",
                r#"[{ "id": "shake", "label": "Shake" }]"#,
                "plays itself",
            ),
            (
                "effects",
                r#"[{ "id": "blur", "label": "Blur" }]"#,
                "plays itself",
            ),
            (
                "effects",
                r#"[{ "id": "sparkle", "label": "S" }, { "id": "sparkle", "label": "S" }]"#,
                "twice",
            ),
            ("effects", r#"[{ "id": "sparkle", "label": "" }]"#, "label"),
        ] {
            let err = widget_rejection(&format!(
                r#"{{ "id": "w1", "name": "W1", "{field}": {kinds} }}"#
            ));
            assert!(err.contains(expected), "{field} {kinds}: {err}");
        }
    }

    #[test]
    fn a_widget_may_declare_an_effect_named_like_a_host_transition() {
        let m = minimal(
            r#", "widgets": [{ "id": "w1", "name": "W1", "effects": [{ "id": "fade", "label": "Fade" }] }]"#,
        );
        validate(&m).expect("kinds are per behavior type");
    }

    #[test]
    fn a_widget_that_hosts_a_surface_declares_no_kinds() {
        for field in ["transitions", "effects"] {
            let m = system_module_with_widget(&format!(
                r#"{{ "id": "alert", "name": "Alert", "surfaces": ["scene"], "hostsSurface": "alert", "{field}": [{{ "id": "wave", "label": "Wave" }}] }}"#
            ));
            let err = validate_with_provenance(&m, InstallProvenance::System)
                .expect_err("a hosting widget has no content")
                .to_string();
            assert!(
                err.contains("no content of its own") && err.contains(field),
                "{err}"
            );
        }
    }

    #[test]
    fn a_widget_without_surfaces_is_a_scene_widget() {
        let m = minimal(r#", "widgets": [{ "id": "w1", "name": "W1" }]"#);
        assert_eq!(m.widgets[0].surfaces, vec!["scene"]);
        validate(&m).expect("validate ok");
    }

    #[test]
    fn accepts_a_widget_placed_on_scenes_and_alerts() {
        let m = minimal(
            r#", "widgets": [{ "id": "w1", "name": "W1", "surfaces": ["scene", "alert"] }]"#,
        );
        validate(&m).expect("validate ok");
    }

    #[test]
    fn rejects_unknown_empty_or_repeated_surfaces() {
        for surfaces in [r#"["overlay"]"#, "[]", r#"["alert", "alert"]"#] {
            let err = widget_rejection(&format!(
                r#"{{ "id": "w1", "name": "W1", "surfaces": {surfaces} }}"#
            ));
            assert!(err.contains("`surfaces`"), "{surfaces}: {err}");
        }
    }

    #[test]
    fn accepts_the_system_alert_widget() {
        validate_with_provenance(
            &system_module_with_widget(ALERT_WIDGET),
            InstallProvenance::System,
        )
        .expect("the system module declares the alert widget");
    }

    #[test]
    fn rejects_a_hosting_widget_from_an_upload() {
        let err = widget_rejection(ALERT_WIDGET);
        assert!(err.contains("`hostsSurface`"), "{err}");
    }

    #[test]
    fn rejects_a_hosting_widget_placed_on_what_it_hosts_or_carrying_an_entry() {
        for widget in [
            r#"{ "id": "alert", "name": "Alert", "surfaces": ["scene", "alert"], "hostsSurface": "alert" }"#,
            r#"{ "id": "alert", "name": "Alert", "hostsSurface": "alert", "entry": "w/index.html", "assets": "w" }"#,
        ] {
            let result = validate_with_provenance(
                &system_module_with_widget(widget),
                InstallProvenance::System,
            );
            assert!(result.is_err(), "{widget} must be rejected");
        }
    }

    #[test]
    fn a_layout_field_names_its_surface() {
        let with_layout = |surface: &str| {
            minimal(&format!(
                r#", "actions": [{{ "id": "a1", "name": "A1", "type": "function", "function": "f1",
                "schema": [{{ "id": "layout", "label": "Layout", "type": "layout"{surface} }}] }}],
                "functions": [{{ "id": "f1", "name": "F1", "runtime": "js", "path": "functions/f.js" }}]"#
            ))
        };
        validate(&with_layout(r#", "surface": "alert""#)).expect("validate ok");
        let err = validate(&with_layout(""))
            .expect_err("a layout without a surface")
            .to_string();
        assert!(err.contains("`layout` needs a `surface`"), "{err}");
    }

    #[test]
    fn rejects_a_workflow_bound_to_a_webhook_trigger() {
        for trigger_ref in ["orders", "webhook.test_mod.orders"] {
            let extra = format!(
                r#", "actions": [{{ "id": "a1", "name": "A1", "type": "function", "function": "handle_order" }}],
                "workflows": [{{ "id": "wf", "name": "WF", "trigger": "{trigger_ref}", "steps": [{{ "action": "a1" }}] }}]"#
            );
            let err = rejection(WEBHOOK_TRIGGER, &extra);
            assert!(
                err.contains("cannot bind to a webhook trigger"),
                "{trigger_ref}: {err}"
            );
        }
    }

    // ---------------------------------------------------------------
    // Secret settings
    // ---------------------------------------------------------------

    #[test]
    fn accepts_a_secret_setting() {
        let m = minimal(
            r#", "settings": [{ "id": "webhookSecret", "label": "Webhook secret", "type": "secret" }]"#,
        );
        validate(&m).expect("validate ok");
    }

    #[test]
    fn rejects_a_default_value_on_a_secret_setting() {
        let m = minimal(
            r#", "settings": [{ "id": "webhookSecret", "label": "Webhook secret", "type": "secret", "defaultValue": "shipped" }]"#,
        );
        let err = validate(&m).expect_err("must be rejected").to_string();
        assert!(err.contains("defaultValue"), "{err}");
    }

    #[test]
    fn rejects_secret_as_a_trigger_field_type() {
        let m = minimal(
            r#", "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "a.b",
                "schema": [{ "id": "token", "label": "Token", "type": "secret" }] }]"#,
        );
        validate(&m).expect_err("secret is a settings-only type");
    }

    // ---------------------------------------------------------------
    // Field declarations: schema / settingsSchema / settings
    // ---------------------------------------------------------------

    #[test]
    fn accepts_the_canonical_field_list_on_every_surface() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "schema": [{ "id": "minBits", "label": "Minimum bits", "type": "number", "min": 1 }] }],
            "functions": [{ "id": "f1", "name": "F1", "runtime": "lua", "path": "functions/f.lua" }],
            "actions": [{ "id": "a1", "name": "A1", "type": "function", "function": "f1",
                "schema": [{ "id": "target", "label": "Counter", "type": "resource_ref", "resourceKind": "counter" }] }],
            "widgets": [{ "id": "w1", "name": "W1",
                "settingsSchema": [{ "id": "fontSize", "label": "Font size", "type": "number" }] }],
            "settings": [{ "id": "clientId", "label": "Client ID", "type": "text" }]"#,
        );
        validate(&m).expect("validate ok");
    }

    // The counter widget declared five settings this way and rendered none:
    // the object container is what trigger schemas accept, the widget parser
    // took only a bare array, and nothing said so.
    #[test]
    fn rejects_the_object_container_that_silently_dropped_widget_settings() {
        let json = r#"{
            "id": "test_mod", "name": "Test Mod", "version": "1.0.0",
            "widgets": [{ "id": "w1", "name": "W1", "settingsSchema": {
                "fields": [{ "id": "fontSize", "label": "Font size", "type": "number" }] } }]
        }"#;
        serde_json::from_str::<ModuleManifest>(json).expect_err("object container must not parse");
    }

    #[test]
    fn rejects_the_widget_key_and_field_type_spellings() {
        let json = r#"{
            "id": "test_mod", "name": "Test Mod", "version": "1.0.0",
            "widgets": [{ "id": "w1", "name": "W1", "settingsSchema": [
                { "key": "fontSize", "fieldType": "number", "label": "Font size" }] }]
        }"#;
        serde_json::from_str::<ModuleManifest>(json).expect_err("key/fieldType must not parse");
    }

    #[test]
    fn rejects_the_setting_name_and_default_spellings() {
        let json = r#"{
            "id": "test_mod", "name": "Test Mod", "version": "1.0.0",
            "settings": [{ "id": "s1", "name": "S1", "type": "text", "default": "x" }]
        }"#;
        serde_json::from_str::<ModuleManifest>(json).expect_err("name/default must not parse");
    }

    // deny_unknown_fields earns its keep on typos, not just renames.
    #[test]
    fn rejects_a_misspelled_field_property() {
        let json = r#"{
            "id": "test_mod", "name": "Test Mod", "version": "1.0.0",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "schema": [{ "id": "a", "label": "A", "type": "text", "requried": true }] }]
        }"#;
        serde_json::from_str::<ModuleManifest>(json).expect_err("typo must not parse");
    }

    #[test]
    fn rejects_an_unknown_field_type_token() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "schema": [{ "id": "a", "label": "A", "type": "string" }] }]"#,
        );
        let err = validate(&m).expect_err("string is not a control type");
        let msg = err.to_string();
        assert!(msg.contains("trigger #0 (t1)"), "names the surface: {msg}");
        assert!(msg.contains("text"), "lists the accepted tokens: {msg}");
    }

    #[test]
    fn rejects_duplicate_field_ids() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "schema": [
                    { "id": "a", "label": "A", "type": "text" },
                    { "id": "a", "label": "Again", "type": "number" }
                ] }]"#,
        );
        assert!(
            validate(&m)
                .expect_err("duplicate id")
                .to_string()
                .contains("duplicate")
        );
    }

    // A select with nothing to select and a resource picker that does not say
    // what to pick both render a dead control. Cheap here, confusing in a form.
    #[test]
    fn rejects_a_select_with_no_options_and_no_source() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "schema": [{ "id": "a", "label": "A", "type": "select" }] }]"#,
        );
        assert!(
            validate(&m)
                .expect_err("dead select")
                .to_string()
                .contains("options")
        );
    }

    #[test]
    fn accepts_a_select_backed_by_a_dynamic_source() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "schema": [{ "id": "a", "label": "A", "type": "select",
                    "source": { "kind": "commands" } }] }]"#,
        );
        validate(&m).expect("a source supplies the options at render time");
    }

    #[test]
    fn rejects_a_resource_ref_without_a_resource_kind() {
        let m = minimal(
            r#",
            "functions": [{ "id": "f1", "name": "F1", "runtime": "lua", "path": "functions/f.lua" }],
            "actions": [{ "id": "a1", "name": "A1", "type": "function", "function": "f1",
                "schema": [{ "id": "t", "label": "T", "type": "resource_ref" }] }]"#,
        );
        let err = validate(&m).expect_err("picker with nothing to pick");
        assert!(err.to_string().contains("resourceKind"), "{err}");
    }

    fn resource_with_field(field: &str) -> ModuleManifest {
        resource_with_fields(&format!("[{field}]"))
    }

    fn resource_with_fields(fields: &str) -> ModuleManifest {
        minimal(&format!(
            r#",
            "resources": [{{ "kind": "counter", "name": "Counter", "schema": {fields} }}]"#
        ))
    }

    #[test]
    fn accepts_a_list_of_plain_rows() {
        let m = resource_with_field(
            r#"{ "id": "goals", "label": "Goals", "type": "list", "itemFields": [
                { "id": "value", "label": "Goal", "type": "number", "required": true },
                { "id": "name", "label": "Name", "type": "text" }
            ] }"#,
        );
        validate(&m).expect("a list of number and text rows is valid");
    }

    #[test]
    fn rejects_a_list_that_does_not_say_what_a_row_holds() {
        let missing = resource_with_field(r#"{ "id": "goals", "label": "Goals", "type": "list" }"#);
        let err = validate(&missing).expect_err("list with no rows declared");
        assert!(
            err.to_string().contains("`list` needs `itemFields`"),
            "{err}"
        );

        let empty = resource_with_field(
            r#"{ "id": "goals", "label": "Goals", "type": "list", "itemFields": [] }"#,
        );
        let err = validate(&empty).expect_err("list with an empty row");
        assert!(err.to_string().contains("at least one field"), "{err}");
    }

    #[test]
    fn test_visible_when_accepts_a_sibling() {
        let both = resource_with_fields(
            r#"[{ "id": "mode", "label": "Mode", "type": "text" },
                { "id": "color", "label": "Colour", "type": "text",
                  "visibleWhen": { "field": "mode", "oneOf": ["a", "b"] } }]"#,
        );
        validate(&both).expect("visibleWhen on a sibling validates");
    }

    #[test]
    fn test_visible_when_rejects_misuse() {
        let cases = [
            (
                r#"[{ "id": "x", "label": "X", "type": "text",
                    "visibleWhen": { "field": "x", "oneOf": ["a"] } }]"#,
                "cannot name the field itself",
            ),
            (
                r#"[{ "id": "x", "label": "X", "type": "text",
                    "visibleWhen": { "field": "ghost", "oneOf": ["a"] } }]"#,
                "is not a field of this list",
            ),
            (
                r#"[{ "id": "m", "label": "M", "type": "text" },
                   { "id": "x", "label": "X", "type": "text",
                    "visibleWhen": { "field": "m", "oneOf": [] } }]"#,
                "at least one non-empty value",
            ),
            (
                r#"[{ "id": "m", "label": "M", "type": "text" },
                   { "id": "x", "label": "X", "type": "text",
                    "visibleWhen": { "field": "m", "oneOf": [""] } }]"#,
                "at least one non-empty value",
            ),
            (
                r#"[{ "id": "m", "label": "M", "type": "text" },
                   { "id": "x", "label": "X", "type": "text",
                    "visibleWhen": { "field": "m", "oneOf": [" "] } }]"#,
                "at least one non-empty value",
            ),
            (
                r#"[{ "id": "m", "label": "M", "type": "toggle" },
                   { "id": "x", "label": "X", "type": "text",
                    "visibleWhen": { "field": "m", "oneOf": ["a"] } }]"#,
                "never holds text",
            ),
            (
                r#"[{ "id": "m", "label": "M", "type": "text" },
                   { "id": "n", "label": "N", "type": "text",
                    "visibleWhen": { "field": "m", "oneOf": ["a"] } },
                   { "id": "x", "label": "X", "type": "text",
                    "visibleWhen": { "field": "n", "oneOf": ["a"] } }]"#,
                "one level only",
            ),
            (
                r#"[{ "id": "goals", "label": "Goals", "type": "list", "itemFields": [
                    { "id": "a", "label": "A", "type": "text" },
                    { "id": "b", "label": "B", "type": "text",
                      "visibleWhen": { "field": "a", "oneOf": ["x"] } }] }]"#,
                "a list row does not take",
            ),
        ];
        for (fields, expected) in cases {
            let err = validate(&resource_with_fields(fields))
                .expect_err("invalid visibleWhen")
                .to_string();
            assert!(err.contains(expected), "{expected}: {err}");
        }
    }

    #[test]
    fn rejects_item_fields_on_anything_but_a_list() {
        let m = resource_with_field(
            r#"{ "id": "goals", "label": "Goals", "type": "text", "itemFields": [
                { "id": "value", "label": "Goal", "type": "number" }
            ] }"#,
        );
        let err = validate(&m).expect_err("itemFields on a text field");
        assert!(err.to_string().contains("only a `list`"), "{err}");
    }

    #[test]
    fn rejects_a_row_field_that_does_not_fit_in_a_row() {
        let nested = resource_with_field(
            r#"{ "id": "goals", "label": "Goals", "type": "list", "itemFields": [
                { "id": "inner", "label": "Inner", "type": "list", "itemFields": [
                    { "id": "v", "label": "V", "type": "number" }
                ] }
            ] }"#,
        );
        let err = validate(&nested).expect_err("a list inside a list");
        assert!(err.to_string().contains("a list row takes only"), "{err}");
    }

    #[test]
    fn validates_row_fields_like_any_other_field_list() {
        let m = resource_with_field(
            r#"{ "id": "goals", "label": "Goals", "type": "list", "itemFields": [
                { "id": "value", "label": "Goal", "type": "number" },
                { "id": "value", "label": "Again", "type": "text" }
            ] }"#,
        );
        let err = validate(&m).expect_err("duplicate row field id");
        assert!(err.to_string().contains("duplicate"), "{err}");
    }

    #[test]
    fn accepts_a_list_module_setting_with_item_fields() {
        let m = minimal(
            r#", "settings": [{ "id": "items", "label": "Entries", "type": "list",
                "itemFields": [{ "id": "label", "label": "Entry", "type": "text" }] }]"#,
        );
        validate(&m).expect("a list setting");
        assert_eq!(m.settings[0].resolved_default(), "[]");
    }

    #[test]
    fn rejects_a_list_module_setting_without_item_fields() {
        let m = minimal(r#", "settings": [{ "id": "goals", "label": "Goals", "type": "list" }]"#);
        let err = validate(&m).expect_err("a list setting with no rows");
        assert!(
            err.to_string().contains("`list` needs `itemFields`"),
            "{err}"
        );
    }

    #[test]
    fn rejects_item_fields_on_a_module_setting_that_is_not_a_list() {
        let m = minimal(
            r#", "settings": [{ "id": "name", "label": "Name", "type": "text",
                "itemFields": [{ "id": "label", "label": "Entry", "type": "text" }] }]"#,
        );
        let err = validate(&m).expect_err("itemFields on a text setting");
        assert!(err.to_string().contains("only a `list`"), "{err}");
    }

    #[test]
    fn rejects_a_list_module_setting_row_of_a_type_a_row_cannot_hold() {
        let m = minimal(
            r#", "settings": [{ "id": "items", "label": "Entries", "type": "list",
                "itemFields": [{ "id": "nested", "label": "Nested", "type": "list",
                    "itemFields": [{ "id": "x", "label": "X", "type": "text" }] }] }]"#,
        );
        assert!(validate(&m).is_err());
    }

    #[test]
    fn a_list_module_setting_default_must_be_a_json_array() {
        let ok = minimal(
            r#", "settings": [{ "id": "items", "label": "Entries", "type": "list",
                "itemFields": [{ "id": "label", "label": "Entry", "type": "text" }],
                "defaultValue": "[{\"label\":\"Pizza\"}]" }]"#,
        );
        validate(&ok).expect("an array default");
        let bad = minimal(
            r#", "settings": [{ "id": "items", "label": "Entries", "type": "list",
                "itemFields": [{ "id": "label", "label": "Entry", "type": "text" }],
                "defaultValue": "Pizza" }]"#,
        );
        let err = validate(&bad).expect_err("a text default");
        assert!(err.to_string().contains("JSON array"), "{err}");
    }

    #[test]
    fn accepts_a_resource_ref_setting_that_links_an_instance_at_install() {
        let m = minimal(
            r#", "settings": [{ "id": "timer", "label": "Timer", "type": "resource_ref",
                "resourceKind": "timer",
                "create": { "instanceId": "subathon", "displayName": "Subathon", "settings": { "duration": 60 } } }]"#,
        );
        validate(&m).expect("a linking resource_ref setting");
    }

    #[test]
    fn rejects_a_resource_ref_setting_without_a_kind() {
        let m = minimal(
            r#", "settings": [{ "id": "timer", "label": "Timer", "type": "resource_ref" }]"#,
        );
        assert!(bad_err(&m).contains("`resource_ref` needs `resourceKind`"));
    }

    #[test]
    fn rejects_resource_kind_and_create_on_any_other_setting() {
        let kind = minimal(
            r#", "settings": [{ "id": "n", "label": "N", "type": "text", "resourceKind": "timer" }]"#,
        );
        assert!(bad_err(&kind).contains("`resourceKind` is only for a `resource_ref` setting"));
        let create = minimal(
            r#", "settings": [{ "id": "n", "label": "N", "type": "text",
                "create": { "instanceId": "x", "displayName": "X" } }]"#,
        );
        assert!(bad_err(&create).contains("`create` is only for a `resource_ref` setting"));
    }

    #[test]
    fn rejects_a_default_value_on_a_resource_ref_setting() {
        let m = minimal(
            r#", "settings": [{ "id": "timer", "label": "Timer", "type": "resource_ref",
                "resourceKind": "timer", "defaultValue": "woofx3:timer:x" }]"#,
        );
        assert!(bad_err(&m).contains("cannot declare `defaultValue`"));
    }

    #[test]
    fn rejects_a_malformed_create() {
        let id = minimal(
            r#", "settings": [{ "id": "timer", "label": "Timer", "type": "resource_ref",
                "resourceKind": "timer", "create": { "instanceId": "a:b", "displayName": "X" } }]"#,
        );
        assert!(bad_err(&id).contains("`create.instanceId`"));
        let settings = minimal(
            r#", "settings": [{ "id": "timer", "label": "Timer", "type": "resource_ref",
                "resourceKind": "timer", "create": { "instanceId": "x", "displayName": "X", "settings": 5 } }]"#,
        );
        assert!(bad_err(&settings).contains("`create.settings` must be an object"));
    }

    #[tokio::test]
    async fn plans_the_link_after_settings_are_registered() {
        let m = minimal(
            r#", "settings": [{ "id": "timer", "label": "Timer", "type": "resource_ref",
                "resourceKind": "timer", "create": { "instanceId": "x", "displayName": "X" } }]"#,
        );
        let resolved = validate(&m).expect("validate");
        let db = super::super::db_proxy_client::FakeDbProxyClient::new();
        let plan = build_install_plan(&m, &resolved, &db).await.expect("plan");
        let settings = plan
            .iter()
            .position(|s| *s == InstallStep::RegisterSettings)
            .expect("settings step");
        let link = plan
            .iter()
            .position(|s| *s == InstallStep::LinkResourceSettings)
            .expect("link step");
        assert!(settings < link, "{plan:?}");
    }

    #[test]
    fn validates_a_resource_kind_create_form_like_every_other_surface() {
        let ok = minimal(
            r#",
            "resources": [{ "kind": "counter", "name": "Counter",
                "schema": [{ "id": "initialValue", "label": "Initial value", "type": "number" }] }]"#,
        );
        validate(&ok).expect("validate ok");

        let bad = minimal(
            r#",
            "resources": [{ "kind": "counter", "name": "Counter",
                "schema": [{ "id": "initialValue", "label": "Initial value", "type": "integer" }] }]"#,
        );
        let err = bad_err(&bad);
        assert!(
            err.contains("resource #0 (counter)"),
            "names the surface: {err}"
        );
        assert!(err.contains("`schema`"), "{err}");
    }

    #[test]
    fn accepts_a_path_into_the_value_as_a_kind_summary() {
        for path in ["items", "spin.item", "entries.0"] {
            let m = minimal(&format!(
                r#",
            "resources": [{{ "kind": "wheel", "name": "Wheel", "display": {{ "summary": "{path}" }} }}]"#
            ));
            validate(&m).unwrap_or_else(|e| panic!("{path}: {e}"));
        }
    }

    #[test]
    fn rejects_a_kind_summary_that_is_not_a_plain_path() {
        for path in [
            "",
            "items.",
            ".items",
            "items..count",
            "items[0]",
            "spin item",
        ] {
            let m = minimal(&format!(
                r#",
            "resources": [{{ "kind": "wheel", "name": "Wheel", "display": {{ "summary": "{path}" }} }}]"#
            ));
            let err = bad_err(&m);
            assert!(
                err.contains("resource #0 (wheel): `display.summary`"),
                "{path}: {err}"
            );
        }
    }

    #[test]
    fn rejects_an_unknown_kind_display_hint() {
        let raw = r#"{ "kind": "wheel", "name": "Wheel", "display": { "sumary": "items" } }"#;
        let err = serde_json::from_str::<ManifestResourceKind>(raw)
            .expect_err("a misspelt hint must not be dropped silently")
            .to_string();
        assert!(err.contains("sumary"), "{err}");
    }

    fn bad_err(m: &ModuleManifest) -> String {
        validate(m)
            .expect_err("expected a validation failure")
            .to_string()
    }

    #[test]
    fn rejects_a_button_setting_with_no_action() {
        let m = minimal(
            r#",
            "settings": [{ "id": "s1", "label": "S1", "type": "button" }]"#,
        );
        assert!(
            validate(&m)
                .expect_err("button with no action")
                .to_string()
                .contains("action")
        );
    }

    #[test]
    fn rejects_an_empty_field_id_and_an_empty_label() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "schema": [{ "id": "  ", "label": "A", "type": "text" }] }]"#,
        );
        assert!(
            validate(&m)
                .expect_err("blank id")
                .to_string()
                .contains("`id`")
        );

        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "schema": [{ "id": "a", "label": " ", "type": "text" }] }]"#,
        );
        assert!(
            validate(&m)
                .expect_err("blank label")
                .to_string()
                .contains("`label`")
        );
    }

    // ---------------------------------------------------------------
    // Data shapes: `emits` on triggers, `returns` on actions
    // ---------------------------------------------------------------

    #[test]
    fn accepts_a_well_formed_emits_and_returns() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "emits": { "fields": [
                    { "path": "bits", "type": "number", "description": "Bits cheered.", "example": 1000 },
                    { "path": "channel.title", "type": "string" }
                ] } }],
            "functions": [{ "id": "f1", "name": "F1", "runtime": "lua", "path": "functions/f.lua" }],
            "actions": [{ "id": "a1", "name": "A1", "type": "function", "function": "f1",
                "returns": { "fields": [{ "path": "next", "type": "number" }] } }]"#,
        );
        validate(&m).expect("validate ok");
    }

    #[test]
    fn accepts_a_manifest_declaring_no_shapes_at_all() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received" }]"#,
        );
        validate(&m).expect("validate ok");
    }

    #[test]
    fn an_eventbus_trigger_may_declare_a_platform() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received", "platform": "kofi" }]"#,
        );
        validate(&m).expect("validate ok");
    }

    #[test]
    fn rejects_a_platform_the_log_cannot_store_or_an_upload_may_not_claim() {
        for (platform, expected) in [
            ("Ko-fi", "must be 1 to 50 characters"),
            ("", "must be 1 to 50 characters"),
            ("twitch", "integrates itself"),
        ] {
            let m = minimal(&format!(
                r#",
                "triggers": [{{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received", "platform": "{platform}" }}]"#
            ));
            let msg = validate(&m).expect_err("must fail").to_string();
            assert!(
                msg.contains("trigger #0 (t1)") && msg.contains(expected),
                "{platform:?}: {msg}"
            );
        }
    }

    #[test]
    fn rejects_a_platform_on_a_webhook_trigger() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "webhook", "handler": "f1", "platform": "kofi" }],
            "functions": [{ "id": "f1", "name": "F1", "runtime": "lua", "path": "functions/f.lua" }]"#,
        );
        let msg = validate(&m).expect_err("must fail").to_string();
        assert!(msg.contains("cannot declare `platform`"), "{msg}");
    }

    #[test]
    fn rejects_an_empty_path_in_emits() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "emits": { "fields": [{ "path": "  ", "type": "string" }] } }]"#,
        );
        let err = validate(&m).expect_err("empty path must fail");
        let msg = err.to_string();
        assert!(
            msg.contains("trigger #0 (t1)"),
            "names the offending trigger: {msg}"
        );
        assert!(msg.contains("`emits`"), "names the offending field: {msg}");
        assert!(msg.contains("path"), "{msg}");
    }

    #[test]
    fn rejects_an_unknown_field_type() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "emits": { "fields": [{ "path": "bits", "type": "integer" }] } }]"#,
        );
        let err = validate(&m).expect_err("unknown type must fail");
        let msg = err.to_string();
        // The accepted set is quoted back so the author does not have to go
        // find the docs to learn "integer" should have been "number".
        assert!(msg.contains("integer"), "{msg}");
        assert!(msg.contains("number"), "lists the accepted tokens: {msg}");
    }

    // A path is a variable's identity, so a duplicate is either redundant or
    // contradictory and nothing can tell which. Rejecting beats picking one.
    #[test]
    fn rejects_duplicate_paths_within_one_shape() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "emits": { "fields": [
                    { "path": "bits", "type": "number" },
                    { "path": "bits", "type": "string" }
                ] } }]"#,
        );
        let err = validate(&m).expect_err("duplicate path must fail");
        assert!(err.to_string().contains("duplicate"), "{}", err);
    }

    #[test]
    fn rejects_a_bad_returns_on_an_action() {
        let m = minimal(
            r#",
            "functions": [{ "id": "f1", "name": "F1", "runtime": "lua", "path": "functions/f.lua" }],
            "actions": [{ "id": "a1", "name": "A1", "type": "function", "function": "f1",
                "returns": { "fields": [{ "path": "next", "type": "int" }] } }]"#,
        );
        let err = validate(&m).expect_err("unknown type must fail");
        let msg = err.to_string();
        assert!(
            msg.contains("action #0 (a1)"),
            "names the offending action: {msg}"
        );
        assert!(msg.contains("`returns`"), "{msg}");
    }

    #[test]
    fn accepts_a_dotted_taxonomy_on_an_action() {
        let m = minimal(
            r#",
            "functions": [{ "id": "f1", "name": "F1", "runtime": "lua", "path": "functions/f.lua" }],
            "actions": [{ "id": "a1", "name": "A1", "type": "function", "function": "f1",
                "taxonomy": ["platform.obs", "function.scene-control", "alert"] }]"#,
        );
        validate(&m).expect("a dotted taxonomy is valid");
    }

    #[test]
    fn rejects_a_malformed_taxonomy_entry_on_an_action() {
        for entry in [
            "",
            "platform.",
            ".obs",
            "platform..obs",
            "platform obs",
            "platform:obs",
        ] {
            let m = minimal(&format!(
                r#",
                "functions": [{{ "id": "f1", "name": "F1", "runtime": "lua", "path": "functions/f.lua" }}],
                "actions": [{{ "id": "a1", "name": "A1", "type": "function", "function": "f1",
                    "taxonomy": ["{entry}"] }}]"#
            ));
            let msg = validate(&m)
                .expect_err("a malformed entry must fail")
                .to_string();
            assert!(
                msg.contains("action #0 (a1): `taxonomy`"),
                "{entry:?}: {msg}"
            );
        }
    }

    #[test]
    fn rejects_a_repeated_taxonomy_entry_on_an_action() {
        let m = minimal(
            r#",
            "functions": [{ "id": "f1", "name": "F1", "runtime": "lua", "path": "functions/f.lua" }],
            "actions": [{ "id": "a1", "name": "A1", "type": "function", "function": "f1",
                "taxonomy": ["platform.obs", "platform.obs"] }]"#,
        );
        let msg = validate(&m).expect_err("a repeat must fail").to_string();
        assert!(msg.contains("listed twice"), "{msg}");
    }

    /// One action of `test_mod` and one eventbus trigger, each with `extra`
    /// keys.
    fn offered(trigger: &str, action: &str) -> ModuleManifest {
        minimal(&format!(
            r#",
            "functions": [{{ "id": "f1", "name": "F1", "runtime": "lua", "path": "functions/f.lua" }}],
            "triggers": [{{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received"{trigger} }}],
            "actions": [{{ "id": "a1", "name": "A1", "type": "function", "function": "f1"{action} }}]"#
        ))
    }

    #[test]
    fn test_offers_accepted_with_their_warnings() {
        let cases: [(&str, &str, &str, &[&str]); 10] = [
            ("nothing said", "", "", &[]),
            (
                "a category of each kind",
                r#", "category": "follow.received""#,
                r#", "category": "chat.send""#,
                &[],
            ),
            (
                "an action that looks something up",
                "",
                r#", "category": "points", "lookup": true, "returns": { "fields": [] }"#,
                &[],
            ),
            (
                "the kind of thing it works on",
                r#", "resourceKind": "woofx3:counter""#,
                r#", "resourceKind": "counter", "alsoOutsideApp": true"#,
                &[],
            ),
            (
                "never offered",
                r#", "internal": true"#,
                r#", "internal": true"#,
                &[],
            ),
            (
                "opted in, with an icon and a short name",
                r#", "category": "follow.received", "alsoOutsideApp": true, "icon": "hand", "label": "Follow""#,
                "",
                &[],
            ),
            (
                "a category from a newer contract",
                r#", "category": "follow.renamed", "alsoOutsideApp": true"#,
                "",
                &["trigger #0 (t1): this engine does not know the category \"follow.renamed\""],
            ),
            (
                "opted in without a category",
                r#", "alsoOutsideApp": true"#,
                "",
                &[],
            ),
            (
                "opted in with a category only found under modules",
                r#", "category": "ad_break", "alsoOutsideApp": true"#,
                "",
                &["trigger #0 (t1): `alsoOutsideApp` has no effect"],
            ),
            (
                "opted in with a category only its triggers are shared by",
                r#", "category": "points", "alsoOutsideApp": true"#,
                r#", "category": "points", "alsoOutsideApp": true"#,
                &["action #0 (a1): `alsoOutsideApp` has no effect"],
            ),
        ];
        for (case, trigger, action, expected) in cases {
            let manifest = offered(trigger, action);
            validate(&manifest).unwrap_or_else(|e| panic!("{case}: {e}"));
            let warnings = offer_warnings(&manifest);
            assert_eq!(warnings.len(), expected.len(), "{case}: {warnings:?}");
            for (warning, start) in warnings.iter().zip(expected) {
                assert!(warning.starts_with(start), "{case}: {warning}");
            }
        }
    }

    #[test]
    fn test_offers_refused() {
        let cases = [
            (
                "a trigger category on an action",
                offered("", r#", "category": "follow.received""#),
                "action #0 (a1): `category` \"follow.received\" is not a category for actions",
            ),
            (
                "an action category on a trigger",
                offered(r#", "category": "chat.send""#, ""),
                "trigger #0 (t1): `category` \"chat.send\" is not a category for triggers",
            ),
            (
                "a lookup category on an action that is not one",
                offered("", r#", "category": "profile.read""#),
                "action #0 (a1): `category` \"profile.read\" is not a category for actions",
            ),
            (
                "an action category on a lookup",
                offered(
                    "",
                    r#", "category": "chat.send", "lookup": true, "returns": { "fields": [] }"#,
                ),
                "action #0 (a1): `category` \"chat.send\" is not a category for lookups",
            ),
            (
                "a lookup that returns nothing",
                offered("", r#", "category": "points", "lookup": true"#),
                "action #0 (a1): a `lookup` needs `returns`",
            ),
            (
                "a trigger as a lookup",
                offered(r#", "lookup": true"#, ""),
                "trigger #0 (t1): only an action can be a `lookup`",
            ),
            (
                "a category and a kind of thing",
                offered(r#", "category": "tip", "resourceKind": "counter""#, ""),
                "trigger #0 (t1): set only one of",
            ),
            (
                "a category on an internal entry",
                offered("", r#", "category": "chat.send", "internal": true"#),
                "action #0 (a1): set only one of",
            ),
            (
                "an internal entry listed outside its module",
                offered(r#", "internal": true, "alsoOutsideApp": true"#, ""),
                "trigger #0 (t1): `alsoOutsideApp` lists the entry",
            ),
            (
                "a malformed kind of thing",
                offered(r#", "resourceKind": "a:b:c""#, ""),
                "trigger #0 (t1)",
            ),
            (
                "a blank category",
                offered(r#", "category": " ""#, ""),
                "`category` must be non-empty",
            ),
            (
                "a blank icon",
                offered(r#", "icon": " ""#, ""),
                "`icon` must be non-empty",
            ),
            (
                "a blank label",
                offered("", r#", "label": """#),
                "action #0 (a1): `label`",
            ),
            (
                "a webhook trigger with a category",
                minimal(
                    r#",
                    "functions": [{ "id": "f1", "name": "F1", "runtime": "lua", "path": "functions/f.lua" }],
                    "triggers": [{ "id": "t1", "name": "T1", "type": "webhook", "handler": "f1", "category": "follow.received" }]"#,
                ),
                "trigger #0 (t1): a webhook trigger cannot be offered",
            ),
        ];
        for (case, manifest, expected) in cases {
            let msg = bad_err(&manifest);
            assert!(msg.contains(expected), "{case}: {msg}");
        }
    }

    #[test]
    fn test_a_system_module_cannot_opt_in() {
        let manifest = offered(
            r#", "category": "follow.received", "alsoOutsideApp": true"#,
            "",
        );
        let msg = validate_with_provenance(&manifest, InstallProvenance::System)
            .expect_err("must be refused")
            .to_string();
        assert!(
            msg.contains("`alsoOutsideApp` is for installed modules"),
            "{msg}"
        );
    }

    #[test]
    fn test_field_scope_prefix_and_label() {
        let platform = r#""eventPath": "platform", "scope": "envelope", "prefix": "on""#;
        validate(&trigger_field(platform)).expect("a platform filter is valid");
        validate(&minimal(&format!(
            r#",
            "triggers": [{{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "schema": [{{ "id": "platform", "label": "Platform", "type": "select", {platform},
                    "source": {{ "kind": "platforms" }} }}] }}]"#
        )))
        .expect("a platform filter listing the platforms is valid");
        validate(&trigger_emitting(
            r#"{ "path": "userName", "type": "string", "label": "Who followed" }"#,
        ))
        .expect("a labelled detail is valid");

        let cases = [
            (
                "an unknown scope",
                trigger_field(r#""eventPath": "platform", "scope": "event""#),
                "unknown `scope`",
            ),
            (
                "a path outside the envelope",
                trigger_field(r#""eventPath": "userName", "scope": "envelope""#),
                "not in the envelope",
            ),
            (
                "a scope with no path",
                trigger_field(r#""scope": "envelope""#),
                "not in the envelope",
            ),
            (
                "a blank prefix",
                trigger_field(r#""prefix": " ""#),
                "`prefix` must be non-empty",
            ),
            (
                "a scope on an action",
                action_field(r#", "eventPath": "platform", "scope": "envelope""#),
                "`scope` applies only to trigger fields",
            ),
            (
                "a prefix on an action",
                action_field(r#", "prefix": "by""#),
                "`prefix` applies only to trigger fields",
            ),
            (
                "a blank detail label",
                trigger_emitting(r#"{ "path": "userName", "type": "string", "label": "" }"#),
                "`label` must be non-empty",
            ),
        ];
        for (case, manifest, expected) in cases {
            let msg = bad_err(&manifest);
            assert!(msg.contains(expected), "{case}: {msg}");
        }
    }

    fn trigger_emitting(fields: &str) -> ModuleManifest {
        minimal(&format!(
            r#",
            "triggers": [{{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "emits": {{ "fields": [{fields}] }} }}]"#
        ))
    }

    fn emits_rejection(fields: &str) -> String {
        let msg = bad_err(&trigger_emitting(fields));
        assert!(msg.contains("trigger #0 (t1)"), "names the trigger: {msg}");
        assert!(msg.contains("`emits`"), "names the shape: {msg}");
        msg
    }

    #[test]
    fn accepts_options_on_a_string_and_a_number_field() {
        validate(&trigger_emitting(
            r#"
            { "path": "tier", "type": "string",
              "options": [{ "value": "1000", "label": "Tier 1" }, { "value": "2000", "label": "Tier 2" }] },
            { "path": "level", "type": "number",
              "options": [{ "value": 1, "label": "Low" }, { "value": 2.5, "label": "High" }] }"#,
        ))
        .expect("validate ok");
    }

    #[test]
    fn accepts_options_on_returns() {
        let m = minimal(
            r#",
            "functions": [{ "id": "f1", "name": "F1", "runtime": "lua", "path": "functions/f.lua" }],
            "actions": [{ "id": "a1", "name": "A1", "type": "function", "function": "f1",
                "returns": { "fields": [{ "path": "status", "type": "string",
                    "options": [{ "value": "added", "label": "Added" }] }] } }]"#,
        );
        validate(&m).expect("a returned value may have a closed set too");
    }

    #[test]
    fn rejects_options_on_a_field_that_holds_no_scalar() {
        let msg = emits_rejection(
            r#"{ "path": "tags", "type": "array", "options": [{ "value": "a", "label": "A" }] }"#,
        );
        assert!(msg.contains("`options`"), "{msg}");
        assert!(
            msg.contains("string, number"),
            "lists the accepted types: {msg}"
        );
    }

    #[test]
    fn rejects_an_empty_options_list() {
        let msg = emits_rejection(r#"{ "path": "tier", "type": "string", "options": [] }"#);
        assert!(msg.contains("at least one value"), "{msg}");
    }

    #[test]
    fn rejects_an_option_of_another_type_than_its_field() {
        let msg = emits_rejection(
            r#"{ "path": "tier", "type": "string", "options": [{ "value": 1000, "label": "Tier 1" }] }"#,
        );
        assert!(msg.contains("tier"), "{msg}");
        assert!(msg.contains("is not a string"), "{msg}");

        let msg = emits_rejection(
            r#"{ "path": "level", "type": "number", "options": [{ "value": "1", "label": "Low" }] }"#,
        );
        assert!(msg.contains("is not a number"), "{msg}");
    }

    #[test]
    fn rejects_an_option_without_a_label() {
        let msg = emits_rejection(
            r#"{ "path": "tier", "type": "string", "options": [{ "value": "1000", "label": " " }] }"#,
        );
        assert!(msg.contains("`label`"), "{msg}");
    }

    #[test]
    fn rejects_a_repeated_option_value() {
        let msg = emits_rejection(
            r#"{ "path": "tier", "type": "string", "options": [
                { "value": "1000", "label": "Tier 1" }, { "value": "1000", "label": "Tier one" }] }"#,
        );
        assert!(msg.contains("listed twice"), "{msg}");
    }

    // A number is one option however it is spelled.
    #[test]
    fn rejects_a_number_option_repeated_in_another_spelling() {
        for (first, second) in [("1", "1.0"), ("1e3", "1000"), ("-0", "0")] {
            let msg = emits_rejection(&format!(
                r#"{{ "path": "level", "type": "number", "options": [
                    {{ "value": {first}, "label": "One" }}, {{ "value": {second}, "label": "Also one" }}] }}"#
            ));
            assert!(msg.contains("listed twice"), "{first} and {second}: {msg}");
        }
    }

    #[test]
    fn rejects_an_unknown_command_role() {
        let json = r#"{
            "id": "test_mod", "name": "Test Mod", "version": "1.0.0",
            "commands": [{ "id": "c1", "name": "C1", "pattern": "!c1", "type": "prefix",
                "requiredRole": "admin" }]
        }"#;
        let err = serde_json::from_str::<ModuleManifest>(json)
            .expect_err("an unknown requiredRole must not parse")
            .to_string();
        assert!(
            err.contains("admin") && err.contains("moderator") && err.contains("everyone"),
            "the refusal names the bad role and the roles it accepts: {err}"
        );
    }

    #[test]
    fn rejects_an_unknown_key_on_an_option() {
        let json = r#"{
            "id": "test_mod", "name": "Test Mod", "version": "1.0.0",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "emits": { "fields": [{ "path": "tier", "type": "string",
                    "options": [{ "value": "1000", "label": "Tier 1", "colour": "gold" }] }] } }]
        }"#;
        serde_json::from_str::<ModuleManifest>(json)
            .expect_err("an unknown option key must not parse");
    }

    #[test]
    fn accepts_a_viewer_identity_with_its_annotations() {
        validate(&trigger_emitting(
            r#"
            { "path": "userId", "type": "string", "identity": "viewer",
              "anonymousWhen": "isAnonymous", "displayName": "userName" },
            { "path": "isAnonymous", "type": "boolean" },
            { "path": "userName", "type": "string" }"#,
        ))
        .expect("validate ok");
    }

    #[test]
    fn accepts_a_viewer_identity_on_an_array_field() {
        validate(&trigger_emitting(
            r#"{ "path": "chatterIds", "type": "array", "identity": "viewer" }"#,
        ))
        .expect("validate ok");
    }

    #[test]
    fn rejects_an_unknown_identity() {
        let msg = emits_rejection(r#"{ "path": "userId", "type": "string", "identity": "user" }"#);
        assert!(msg.contains("\"user\""), "{msg}");
        assert!(msg.contains("viewer"), "lists the accepted tokens: {msg}");
    }

    #[test]
    fn rejects_an_identity_on_a_field_that_cannot_hold_an_id() {
        let msg =
            emits_rejection(r#"{ "path": "userId", "type": "number", "identity": "viewer" }"#);
        assert!(msg.contains("userId"), "{msg}");
        assert!(msg.contains("string, array"), "{msg}");
    }

    #[test]
    fn rejects_anonymous_when_and_display_name_without_identity() {
        let msg = emits_rejection(
            r#"
            { "path": "userId", "type": "string", "anonymousWhen": "isAnonymous" },
            { "path": "isAnonymous", "type": "boolean" }"#,
        );
        assert!(msg.contains("`anonymousWhen`"), "{msg}");

        let msg = emits_rejection(
            r#"
            { "path": "userId", "type": "string", "displayName": "userName" },
            { "path": "userName", "type": "string" }"#,
        );
        assert!(msg.contains("`displayName`"), "{msg}");
    }

    #[test]
    fn rejects_a_reference_to_an_undeclared_path() {
        let msg = emits_rejection(
            r#"{ "path": "userId", "type": "string", "identity": "viewer",
                 "anonymousWhen": "isAnonymous" }"#,
        );
        assert!(msg.contains("isAnonymous"), "{msg}");
        assert!(msg.contains("not a `path` declared"), "{msg}");
    }

    #[test]
    fn rejects_a_reference_to_a_field_of_the_wrong_type() {
        let msg = emits_rejection(
            r#"
            { "path": "userId", "type": "string", "identity": "viewer",
              "anonymousWhen": "isAnonymous" },
            { "path": "isAnonymous", "type": "string" }"#,
        );
        assert!(msg.contains("must name a `boolean` field"), "{msg}");

        let msg = emits_rejection(
            r#"
            { "path": "userId", "type": "string", "identity": "viewer",
              "displayName": "userName" },
            { "path": "userName", "type": "object" }"#,
        );
        assert!(msg.contains("must name a `string` field"), "{msg}");
    }

    #[test]
    fn rejects_an_identity_on_returns() {
        let m = minimal(
            r#",
            "functions": [{ "id": "f1", "name": "F1", "runtime": "lua", "path": "functions/f.lua" }],
            "actions": [{ "id": "a1", "name": "A1", "type": "function", "function": "f1",
                "returns": { "fields": [
                    { "path": "userId", "type": "string", "identity": "viewer" }
                ] } }]"#,
        );
        let msg = bad_err(&m);
        assert!(msg.contains("action #0 (a1)"), "{msg}");
        assert!(
            msg.contains("`identity` is only allowed on a trigger's `emits`"),
            "{msg}"
        );
    }

    #[test]
    fn accepts_annotations_on_dotted_paths() {
        validate(&trigger_emitting(
            r#"
            { "path": "user.id", "type": "string", "identity": "viewer",
              "anonymousWhen": "user.isAnonymous", "displayName": "user.name" },
            { "path": "user.isAnonymous", "type": "boolean" },
            { "path": "user.name", "type": "string" }"#,
        ))
        .expect("validate ok");
    }

    #[test]
    fn accepts_anonymous_when_on_an_array_identity() {
        validate(&trigger_emitting(
            r#"
            { "path": "recipientIds", "type": "array", "identity": "viewer",
              "anonymousWhen": "isAnonymous" },
            { "path": "isAnonymous", "type": "boolean" }"#,
        ))
        .expect("validate ok");
    }

    #[test]
    fn rejects_a_display_name_on_an_array_identity() {
        let msg = emits_rejection(
            r#"
            { "path": "chatterIds", "type": "array", "identity": "viewer",
              "displayName": "chatterName" },
            { "path": "chatterName", "type": "string" }"#,
        );
        assert!(
            msg.contains("`displayName` is only allowed on a `string` identity"),
            "{msg}"
        );
    }

    #[test]
    fn rejects_a_display_name_naming_the_identity_itself() {
        let msg = emits_rejection(
            r#"{ "path": "userId", "type": "string", "identity": "viewer",
                 "displayName": "userId" }"#,
        );
        assert!(msg.contains("names the identity field itself"), "{msg}");
    }

    #[test]
    fn rejects_an_unknown_key_on_a_data_shape_field() {
        let raw = r#"{ "fields": [{ "path": "userId", "type": "string",
            "identity": "viewer", "anonymouswhen": "isAnonymous" }] }"#;
        let err = serde_json::from_str::<ManifestDataShape>(raw)
            .expect_err("a misspelt annotation must not be dropped silently")
            .to_string();
        assert!(err.contains("anonymouswhen"), "{err}");

        let raw = r#"{ "fields": [], "required": ["userId"] }"#;
        let err = serde_json::from_str::<ManifestDataShape>(raw)
            .expect_err("an unknown shape key must not be dropped silently")
            .to_string();
        assert!(err.contains("required"), "{err}");
    }

    fn trigger_emitting_templates(templates: &str) -> ModuleManifest {
        minimal(&format!(
            r#",
            "triggers": [{{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "emits": {{ {templates},
                    "fields": [
                        {{ "path": "userName", "type": "string" }},
                        {{ "path": "reward.title", "type": "string" }},
                        {{ "path": "message", "type": "string" }}
                    ] }} }}]"#
        ))
    }

    fn templates_rejection(templates: &str) -> String {
        let msg = bad_err(&trigger_emitting_templates(templates));
        assert!(msg.contains("trigger #0 (t1)"), "names the trigger: {msg}");
        assert!(msg.contains("`emits`"), "names the shape: {msg}");
        msg
    }

    #[test]
    fn accepts_a_summary_and_details_over_declared_paths() {
        validate(&trigger_emitting_templates(
            r#""summary": "{userName} redeemed {reward.title}",
               "details": ["“{message}”", "by {userName}"]"#,
        ))
        .expect("validate ok");
    }

    #[test]
    fn rejects_a_summary_or_details_on_returns() {
        for (key, value) in [("summary", r#""{next}""#), ("details", r#"["{next}"]"#)] {
            let m = minimal(&format!(
                r#",
                "functions": [{{ "id": "f1", "name": "F1", "runtime": "lua", "path": "functions/f.lua" }}],
                "actions": [{{ "id": "a1", "name": "A1", "type": "function", "function": "f1",
                    "returns": {{ "{key}": {value},
                        "fields": [{{ "path": "next", "type": "number" }}] }} }}]"#
            ));
            let msg = bad_err(&m);
            assert!(msg.contains("action #0 (a1)"), "{msg}");
            assert!(
                msg.contains(&format!("`{key}` is only allowed on a trigger's `emits`")),
                "{msg}"
            );
        }
    }

    #[test]
    fn rejects_an_empty_summary() {
        let msg = templates_rejection(r#""summary": "   ""#);
        assert!(msg.contains("`summary` must be non-empty"), "{msg}");
    }

    #[test]
    fn rejects_a_summary_without_a_placeholder() {
        let msg = templates_rejection(r#""summary": "Someone redeemed a reward""#);
        assert!(
            msg.contains("`summary` must name at least one field"),
            "{msg}"
        );
    }

    #[test]
    fn rejects_a_summary_placeholder_naming_no_declared_path() {
        let msg = templates_rejection(r#""summary": "{userName} redeemed {rewardTitle}""#);
        assert!(msg.contains("{rewardTitle}"), "{msg}");
        assert!(msg.contains("not a `path` declared"), "{msg}");
    }

    #[test]
    fn rejects_malformed_braces_in_a_summary_or_detail() {
        for (template, expected) in [
            (r#""summary": "{userName redeemed""#, "unclosed `{`"),
            (r#""summary": "userName} redeemed""#, "unmatched `}`"),
            (r#""summary": "{user{Name}}""#, "nested `{`"),
            (r#""summary": "{} redeemed""#, "empty placeholder"),
            (r#""details": ["{message"]"#, "unclosed `{`"),
        ] {
            let msg = templates_rejection(template);
            assert!(msg.contains(expected), "{template}: {msg}");
        }
    }

    #[test]
    fn rejects_more_than_the_maximum_details() {
        let msg = templates_rejection(
            r#""details": ["{userName}", "{message}", "{reward.title}", "{userName}", "{message}"]"#,
        );
        assert!(msg.contains("`details` has 5 entries; at most 4"), "{msg}");
    }

    #[test]
    fn rejects_an_empty_detail() {
        let msg = templates_rejection(r#""details": ["{message}", " "]"#);
        assert!(msg.contains("`details` #1 must be non-empty"), "{msg}");
    }

    // The UI drops a detail only when its values are missing, so one with no
    // placeholder would show the same text under every alert.
    #[test]
    fn rejects_a_constant_detail() {
        let msg = templates_rejection(r#""details": ["Thanks!"]"#);
        assert!(
            msg.contains("`details` #0 must name at least one field"),
            "{msg}"
        );
    }

    #[test]
    fn rejects_a_detail_placeholder_naming_no_declared_path() {
        let msg = templates_rejection(r#""details": ["{tier}"]"#);
        assert!(msg.contains("`details` #0: placeholder {tier}"), "{msg}");
    }

    // Structure is serde's job; this pins that a malformed shape fails at
    // parse rather than reaching validation as something half-built.
    #[test]
    fn a_non_list_fields_value_fails_to_parse() {
        let json = r#"{
            "id": "test_mod", "name": "Test Mod", "version": "1.0.0",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "emits": { "fields": "oops" } }]
        }"#;
        serde_json::from_str::<ModuleManifest>(json).expect_err("must not parse");
    }

    #[test]
    fn a_field_missing_its_type_fails_to_parse() {
        let json = r#"{
            "id": "test_mod", "name": "Test Mod", "version": "1.0.0",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "emits": { "fields": [{ "path": "bits" }] } }]
        }"#;
        serde_json::from_str::<ModuleManifest>(json).expect_err("must not parse");
    }

    // ---------------------------------------------------------------
    // Trigger sentences and the per-field wording they render
    // ---------------------------------------------------------------

    fn trigger_with_sentence(sentence: &str) -> ModuleManifest {
        minimal(&format!(
            r#",
            "triggers": [{{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "sentence": {sentence},
                "schema": [
                    {{ "id": "reward", "label": "Reward", "type": "text" }},
                    {{ "id": "tier", "label": "Tier", "type": "text" }}
                ] }}]"#
        ))
    }

    fn sentence_rejection(sentence: &str) -> String {
        let msg = bad_err(&trigger_with_sentence(sentence));
        assert!(msg.contains("trigger #0 (t1)"), "names the trigger: {msg}");
        assert!(msg.contains("`sentence`"), "names the field: {msg}");
        msg
    }

    #[test]
    fn accepts_a_sentence_naming_declared_fields() {
        validate(&trigger_with_sentence(
            r#""{reward} is redeemed at {tier}""#,
        ))
        .expect("validate ok");
    }

    #[test]
    fn accepts_a_sentence_with_no_placeholders() {
        validate(&trigger_with_sentence(r#""Someone follows""#)).expect("validate ok");
    }

    #[test]
    fn rejects_an_empty_sentence() {
        let msg = sentence_rejection(r#""   ""#);
        assert!(msg.contains("non-empty"), "{msg}");
    }

    #[test]
    fn rejects_unbalanced_or_nested_braces() {
        for (sentence, reason) in [
            (r#""{reward is redeemed""#, "unclosed"),
            (r#""reward} is redeemed""#, "unmatched"),
            (r#""{re{ward}} is redeemed""#, "nested"),
            (r#""{} is redeemed""#, "empty placeholder"),
        ] {
            let msg = sentence_rejection(sentence);
            assert!(msg.contains(reason), "{sentence}: {msg}");
        }
    }

    #[test]
    fn rejects_a_placeholder_naming_no_field() {
        let msg = sentence_rejection(r#""{bits} are cheered""#);
        assert!(msg.contains("{bits}"), "names the placeholder: {msg}");
    }

    #[test]
    fn rejects_a_placeholder_on_a_trigger_with_no_schema() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "sentence": "{reward} is redeemed" }]"#,
        );
        let msg = bad_err(&m);
        assert!(msg.contains("trigger #0 (t1)"), "{msg}");
        assert!(msg.contains("{reward}"), "{msg}");
    }

    fn action_with_sentence(sentence: &str) -> ModuleManifest {
        minimal(&format!(
            r#",
            "functions": [{{ "id": "f", "name": "F", "runtime": "js", "path": "functions/f.js" }}],
            "actions": [{{ "id": "a1", "name": "A1", "type": "function", "function": "f",
                "sentence": {sentence},
                "schema": [
                    {{ "id": "counter", "label": "Counter", "type": "text" }},
                    {{ "id": "amount", "label": "Amount", "type": "number" }}
                ] }}]"#
        ))
    }

    fn action_sentence_rejection(sentence: &str) -> String {
        let msg = bad_err(&action_with_sentence(sentence));
        assert!(msg.contains("action #0 (a1)"), "names the action: {msg}");
        assert!(msg.contains("`sentence`"), "names the field: {msg}");
        msg
    }

    #[test]
    fn accepts_an_action_sentence_naming_declared_fields() {
        validate(&action_with_sentence(r#""Add {amount} to {counter}""#)).expect("validate ok");
    }

    fn action_field(extra: &str) -> ModuleManifest {
        minimal(&format!(
            r#",
            "functions": [{{ "id": "f", "name": "F", "runtime": "js", "path": "functions/f.js" }}],
            "actions": [{{ "id": "a1", "name": "A1", "type": "function", "function": "f",
                "sentence": "Add {{amount}}",
                "schema": [{{ "id": "amount", "label": "Amount", "type": "number"{extra} }}] }}]"#
        ))
    }

    // An optional field's missingText is what the sentence says when the step
    // leaves it empty.
    #[test]
    fn accepts_missing_text_on_an_optional_action_field() {
        validate(&action_field(r#", "missingText": "the counter's step""#)).expect("validate ok");
    }

    #[test]
    fn rejects_any_text_on_an_action_field() {
        for any_text in [r#""any amount""#, r#""""#] {
            let msg = bad_err(&action_field(&format!(r#", "anyText": {any_text}"#)));
            assert!(msg.contains("action #0 (a1)"), "names the action: {msg}");
            assert!(
                msg.contains("`anyText` applies only to trigger fields"),
                "{msg}"
            );
        }
    }

    #[test]
    fn accepts_an_action_sentence_with_no_placeholders() {
        validate(&action_with_sentence(r#""Reset every counter""#)).expect("validate ok");
    }

    #[test]
    fn rejects_an_empty_action_sentence() {
        let msg = action_sentence_rejection(r#""   ""#);
        assert!(msg.contains("non-empty"), "{msg}");
    }

    #[test]
    fn rejects_malformed_braces_in_an_action_sentence() {
        for (sentence, reason) in [
            (r#""Add {amount to {counter}""#, "nested"),
            (r#""Add amount} to {counter}""#, "unmatched"),
            (r#""Add {amount""#, "unclosed"),
            (r#""Add {} to {counter}""#, "empty placeholder"),
        ] {
            let msg = action_sentence_rejection(sentence);
            assert!(msg.contains(reason), "{sentence}: {msg}");
        }
    }

    #[test]
    fn rejects_an_action_placeholder_naming_no_field() {
        let msg = action_sentence_rejection(r#""Add {bits} to {counter}""#);
        assert!(msg.contains("{bits}"), "names the placeholder: {msg}");
        assert!(msg.contains("this action's `schema`"), "{msg}");
    }

    // A placeholder names the action's own settings, never a value from an
    // earlier step or the trigger.
    #[test]
    fn rejects_an_action_placeholder_naming_a_step_variable() {
        let msg = action_sentence_rejection(r#""Add {trigger.data.amount} to {counter}""#);
        assert!(msg.contains("{trigger.data.amount}"), "{msg}");
    }

    fn trigger_field(wording: &str) -> ModuleManifest {
        minimal(&format!(
            r#",
            "triggers": [{{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "schema": [{{ "id": "tier", "label": "Tier", "type": "text", {wording} }}] }}]"#
        ))
    }

    #[test]
    fn accepts_field_wording() {
        validate(&trigger_field(
            r#""anyText": "any tier", "missingText": "a tier""#,
        ))
        .expect("validate ok");
    }

    // An empty anyText is how an author says "leave this part out".
    #[test]
    fn accepts_an_empty_any_text() {
        validate(&trigger_field(r#""anyText": """#)).expect("validate ok");
    }

    #[test]
    fn rejects_a_whitespace_any_text() {
        let msg = bad_err(&trigger_field(r#""anyText": "  ""#));
        assert!(msg.contains("trigger #0 (t1)"), "{msg}");
        assert!(msg.contains("`anyText`"), "{msg}");
    }

    #[test]
    fn rejects_an_empty_missing_text() {
        let msg = bad_err(&trigger_field(r#""missingText": " ""#));
        assert!(msg.contains("trigger #0 (t1)"), "{msg}");
        assert!(msg.contains("`missingText`"), "{msg}");
    }

    fn number_trigger_field(comparison: &str) -> ModuleManifest {
        minimal(&format!(
            r#",
            "triggers": [{{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received",
                "schema": [{{ "id": "amount", "label": "Bits", "type": "number",
                    "eventPath": "amount", {comparison} }}] }}]"#
        ))
    }

    #[test]
    fn accepts_a_choice_of_comparisons() {
        validate(&number_trigger_field(
            r#""operator": "gte", "operators": ["gte", "eq"]"#,
        ))
        .expect("validate ok");
    }

    #[test]
    fn rejects_operators_on_a_field_that_is_not_a_number() {
        let msg = bad_err(&trigger_field(
            r#""operator": "eq", "operators": ["eq", "ne"]"#,
        ));
        assert!(msg.contains("trigger #0 (t1)"), "{msg}");
        assert!(msg.contains("only allowed on a `number`"), "{msg}");
    }

    #[test]
    fn rejects_operators_offering_one_comparison() {
        let msg = bad_err(&number_trigger_field(
            r#""operator": "gte", "operators": ["gte"]"#,
        ));
        assert!(msg.contains("at least two"), "{msg}");
    }

    #[test]
    fn rejects_an_operator_that_cannot_compare_amounts() {
        let msg = bad_err(&number_trigger_field(
            r#""operator": "gte", "operators": ["gte", "contains"]"#,
        ));
        assert!(msg.contains("\"contains\""), "{msg}");
    }

    #[test]
    fn rejects_a_repeated_operator() {
        let msg = bad_err(&number_trigger_field(
            r#""operator": "gte", "operators": ["gte", "eq", "gte"]"#,
        ));
        assert!(msg.contains("twice"), "{msg}");
    }

    #[test]
    fn rejects_operators_without_a_default() {
        let msg = bad_err(&number_trigger_field(r#""operators": ["gte", "eq"]"#));
        assert!(msg.contains("needs an `operator`"), "{msg}");
    }

    #[test]
    fn rejects_a_default_outside_the_choices() {
        let msg = bad_err(&number_trigger_field(
            r#""operator": "lte", "operators": ["gte", "eq"]"#,
        ));
        assert!(msg.contains("must be one of `operators`"), "{msg}");
    }

    // ---------------------------------------------------------------
    // Install plan: graph construction, ordering, validation
    // ---------------------------------------------------------------

    use super::super::db_proxy_client::FakeDbProxyClient;

    #[tokio::test]
    async fn build_install_plan_orders_uploads_before_create_module_before_registration() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received" }],
            "functions": [{ "id": "f1", "name": "F1", "runtime": "lua", "path": "functions/f.lua" }],
            "actions": [{ "id": "a1", "name": "A1", "type": "function", "function": "f1" }],
            "workflows": [{ "id": "w1", "name": "W1", "trigger": "t1", "steps": [{ "action": "a1" }] }],
            "commands": [{ "id": "c1", "name": "C1", "pattern": "!c1", "type": "prefix", "workflow": "w1" }]"#,
        );
        let resolved = validate(&m).expect("validate ok");
        let db_proxy = FakeDbProxyClient::new();
        let plan = build_install_plan(&m, &resolved, &db_proxy)
            .await
            .expect("plan ok");

        let workflow_step =
            InstallStep::RegisterWorkflow(resolved.workflows[0].canonical_id.clone());
        let command_step = InstallStep::RegisterCommand(resolved.commands[0].canonical_id.clone());
        let pos = |step: &InstallStep| {
            plan.iter()
                .position(|s| s == step)
                .unwrap_or_else(|| panic!("{step:?} missing from plan: {plan:?}"))
        };

        assert!(pos(&InstallStep::UploadFunctionFiles) < pos(&InstallStep::CreateModule));
        assert!(pos(&InstallStep::CreateModule) < pos(&InstallStep::RegisterTriggers));
        assert!(pos(&InstallStep::CreateModule) < pos(&InstallStep::RegisterActions));
        assert!(pos(&InstallStep::CreateModule) < pos(&workflow_step));
        // The whole reason this is a real dependency graph edge and not
        // just phase ordering: a command referencing a workflow must
        // come after that workflow, specifically.
        assert!(pos(&workflow_step) < pos(&command_step));
    }

    #[tokio::test]
    async fn build_install_plan_omits_bulk_steps_for_empty_or_button_only_kinds() {
        let m = minimal(
            r#",
            "settings": [{ "id": "s1", "label": "S1", "type": "button", "action": { "kind": "integration", "integration": "x" } }]"#,
        );
        let resolved = validate(&m).expect("validate ok");
        let db_proxy = FakeDbProxyClient::new();
        let plan = build_install_plan(&m, &resolved, &db_proxy)
            .await
            .expect("plan ok");

        assert!(!plan.contains(&InstallStep::RegisterWidgets));
        assert!(!plan.contains(&InstallStep::RegisterBackgroundTasks));
        assert!(!plan.contains(&InstallStep::RegisterAssets));
        assert!(
            !plan.contains(&InstallStep::RegisterSettings),
            "a button-only settings list has nothing to store, same as today's filtered empty check"
        );
        // Triggers/actions register unconditionally today, even empty.
        assert!(plan.contains(&InstallStep::RegisterTriggers));
        assert!(plan.contains(&InstallStep::RegisterActions));
    }

    #[tokio::test]
    async fn build_install_plan_includes_bulk_steps_when_kinds_are_present() {
        let m = minimal(
            r#",
            "widgets": [{ "id": "w1", "name": "W1" }],
            "backgroundTasks": [{ "id": "bg1", "function": "f1", "schedule": "* * * * * *" }],
            "settings": [{ "id": "s1", "label": "S1", "type": "text" }],
            "assets": [{ "id": "a1", "name": "A1", "path": "assets/a.png" }]"#,
        );
        let resolved = validate(&m).expect("validate ok");
        let db_proxy = FakeDbProxyClient::new();
        let plan = build_install_plan(&m, &resolved, &db_proxy)
            .await
            .expect("plan ok");

        assert!(plan.contains(&InstallStep::RegisterWidgets));
        assert!(plan.contains(&InstallStep::RegisterBackgroundTasks));
        assert!(plan.contains(&InstallStep::RegisterSettings));
        assert!(plan.contains(&InstallStep::RegisterAssets));
    }

    #[tokio::test]
    async fn build_install_plan_fails_fast_on_unresolvable_cross_module_trigger() {
        let m = minimal(
            r#",
            "workflows": [{ "id": "w1", "name": "W1", "trigger": "other_mod:trigger:missing", "steps": [] }]"#,
        );
        let resolved = validate(&m).expect("validate ok");
        let db_proxy = FakeDbProxyClient::failing_on(["get_trigger_event_by_canonical_id"]);

        let err = build_install_plan(&m, &resolved, &db_proxy)
            .await
            .expect_err("should fail");
        assert!(
            err.to_string()
                .contains("depends on resources from other modules that are not installed"),
            "got: {err}"
        );
    }

    #[tokio::test]
    async fn build_install_plan_passes_when_cross_module_trigger_resolves() {
        let m = minimal(
            r#",
            "workflows": [{ "id": "w1", "name": "W1", "trigger": "other_mod:trigger:exists", "steps": [] }]"#,
        );
        let resolved = validate(&m).expect("validate ok");
        let db_proxy = FakeDbProxyClient::new();

        let plan = build_install_plan(&m, &resolved, &db_proxy)
            .await
            .expect("should resolve via the fake");
        let workflow_step =
            InstallStep::RegisterWorkflow(resolved.workflows[0].canonical_id.clone());
        assert!(plan.contains(&workflow_step));
    }

    // ---------------------------------------------------------------
    // No namespace is exempt from the existence check. `builtin` was,
    // which is how `builtin:trigger:*` ids that matched no registered
    // trigger installed cleanly and then silently dropped every alert.
    // ---------------------------------------------------------------

    #[tokio::test]
    async fn a_retired_builtin_reference_is_rejected() {
        let m = minimal(
            r#",
            "workflows": [{
                "id": "w1", "name": "W1", "trigger": "t1",
                "steps": [{ "id": "s1", "action": "builtin:action:alert" }]
            }],
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received" }]"#,
        );
        let resolved = validate(&m).expect("validate ok");
        let db_proxy = FakeDbProxyClient::failing_on(["get_action_ref_by_canonical_id"]);

        let err = build_install_plan(&m, &resolved, &db_proxy)
            .await
            .expect_err("should fail");
        assert!(
            err.to_string().contains("builtin:action:alert"),
            "the error must name the unresolved id: {err}"
        );
    }

    #[tokio::test]
    async fn an_unresolvable_bundled_reference_is_rejected() {
        let m = minimal(
            r#",
            "workflows": [{
                "id": "w1", "name": "W1", "trigger": "t1",
                "steps": [{ "id": "s1", "action": "woofx3:action:doesnotexist" }]
            }],
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received" }]"#,
        );
        let resolved = validate(&m).expect("validate ok");
        let db_proxy = FakeDbProxyClient::failing_on(["get_action_ref_by_canonical_id"]);

        let err = build_install_plan(&m, &resolved, &db_proxy)
            .await
            .expect_err("should fail");
        assert!(
            err.to_string().contains("woofx3:action:doesnotexist"),
            "the error must name the unresolved id: {err}"
        );
    }

    /// The bundled module gets no exemption of its own -- it is installed
    /// before any upload, so its ids resolve through the ordinary check.
    #[tokio::test]
    async fn a_real_bundled_reference_installs() {
        let m = minimal(
            r#",
            "workflows": [{
                "id": "w1", "name": "W1", "trigger": "t1",
                "steps": [{ "id": "s1", "action": "woofx3:action:alert" }]
            }],
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received" }]"#,
        );
        let resolved = validate(&m).expect("validate ok");
        let db_proxy = FakeDbProxyClient::new().with_installed([installed_module("woofx3", &[])]);

        let plan = build_install_plan(&m, &resolved, &db_proxy)
            .await
            .expect("a resolvable bundled reference installs");
        let workflow_step =
            InstallStep::RegisterWorkflow(resolved.workflows[0].canonical_id.clone());
        assert!(plan.contains(&workflow_step));
    }

    // ---------------------------------------------------------------
    // systemOnly: an action a system module reserves for itself.
    // ---------------------------------------------------------------

    fn reserved_actions() -> SystemOnlyActions {
        let bundled = parse(
            r#"{
                "id": "woofx3", "name": "woofx3", "version": "1.0.0",
                "actions": [
                    { "id": "restricted", "name": "Restricted", "type": "native", "handler": "restricted", "systemOnly": true },
                    { "id": "open", "name": "Open", "type": "native", "handler": "open" }
                ]
            }"#,
        );
        SystemOnlyActions::from_manifests([&bundled]).expect("system-only set")
    }

    fn uploaded_using(action: &str) -> ResolvedManifest {
        let m = minimal(&format!(
            r#",
            "workflows": [{{
                "id": "w1", "name": "W1", "trigger": "t1",
                "steps": [{{ "id": "s1", "action": "{action}" }}]
            }}],
            "commands": [{{ "id": "c1", "name": "C1", "pattern": "!x", "type": "prefix", "actions": [{{ "action": "woofx3:action:open" }}] }}],
            "triggers": [{{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received" }}]"#
        ));
        validate(&m).expect("validate ok")
    }

    #[test]
    fn an_upload_cannot_reference_a_system_only_action() {
        let resolved = uploaded_using("woofx3:action:restricted");
        let err =
            refuse_system_only_references(&resolved, InstallProvenance::User, &reserved_actions())
                .expect_err("a reserved action must be refused");
        let msg = err.to_string();
        assert!(
            msg.contains("woofx3:action:restricted") && msg.contains("reserved for system modules"),
            "got: {msg}"
        );
    }

    #[test]
    fn a_command_cannot_reference_a_system_only_action_either() {
        let m = minimal(
            r#",
            "commands": [{ "id": "c1", "name": "C1", "pattern": "!x", "type": "prefix", "actions": [{ "action": "woofx3:action:restricted" }] }]"#,
        );
        let resolved = validate(&m).expect("validate ok");
        let err =
            refuse_system_only_references(&resolved, InstallProvenance::User, &reserved_actions())
                .expect_err("a reserved action must be refused");
        assert!(err.to_string().contains("command 'c1'"), "got: {err}");
    }

    #[test]
    fn an_upload_may_reference_an_action_that_is_not_system_only() {
        let resolved = uploaded_using("woofx3:action:open");
        refuse_system_only_references(&resolved, InstallProvenance::User, &reserved_actions())
            .expect("an open action installs");
    }

    #[test]
    fn a_system_module_may_reference_a_system_only_action() {
        let resolved = uploaded_using("woofx3:action:restricted");
        refuse_system_only_references(&resolved, InstallProvenance::System, &reserved_actions())
            .expect("system provenance is exempt");
    }

    #[test]
    fn an_upload_cannot_declare_system_only() {
        let m = minimal(
            r#",
            "functions": [{ "id": "f", "name": "F", "runtime": "js", "path": "functions/f.js" }],
            "actions": [{ "id": "a1", "name": "A1", "type": "function", "function": "f", "systemOnly": true }]"#,
        );
        let err = validate(&m).expect_err("systemOnly is a system-module flag");
        assert!(
            err.to_string()
                .contains("`systemOnly` may only be declared by a bundled system module"),
            "got: {err}"
        );
    }

    // ---------------------------------------------------------------
    // A step naming another module's action runs with that module's
    // permissions, so the upload must declare them too.
    // ---------------------------------------------------------------

    fn installed_module(
        module_id: &str,
        permissions: &[&str],
    ) -> super::super::db_proxy::ModuleRecord {
        let manifest = serde_json::json!({
            "id": module_id, "name": module_id, "version": "1.0.0",
            "permissions": permissions,
        });
        serde_json::from_value(serde_json::json!({
            "id": format!("row-{module_id}"),
            "module_id": module_id,
            "module_key": format!("{module_id}:1.0.0:abc1234"),
            "name": module_id,
            "version": "1.0.0",
            "state": "active",
            "manifest": manifest.to_string(),
        }))
        .expect("module record")
    }

    fn installed_twitch() -> FakeDbProxyClient {
        FakeDbProxyClient::new().with_installed([installed_module(
            "woofx3_twitch",
            &["twitch.moderation", "twitch.channel"],
        )])
    }

    fn calls_twitch_timeout(permissions: &str) -> ModuleManifest {
        minimal(&format!(
            r#",
            "permissions": {permissions},
            "triggers": [{{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received" }}],
            "workflows": [{{
                "id": "w1", "name": "W1", "trigger": "t1",
                "steps": [{{ "id": "s1", "action": "woofx3_twitch:action:twitch.timeout" }}]
            }}]"#
        ))
    }

    #[tokio::test]
    async fn a_step_calling_another_modules_action_needs_its_permissions() {
        let m = calls_twitch_timeout(r#"["twitch.moderation"]"#);
        let err = plan_err(&m, &installed_twitch()).await;
        assert!(err.contains("woofx3_twitch:action:twitch.timeout"), "{err}");
        assert!(err.contains("twitch.channel"), "{err}");
        assert!(
            !err.contains("twitch.moderation,"),
            "a declared permission is not reported missing: {err}"
        );
    }

    #[tokio::test]
    async fn a_step_calling_another_modules_action_installs_with_its_permissions() {
        let m = calls_twitch_timeout(r#"["twitch.moderation", "twitch.channel"]"#);
        let resolved = validate(&m).expect("validate ok");
        build_install_plan(&m, &resolved, &installed_twitch())
            .await
            .expect("declaring the target's permissions installs");
    }

    #[tokio::test]
    async fn a_command_calling_another_modules_action_needs_its_permissions() {
        let m = minimal(
            r#",
            "commands": [{ "id": "c1", "name": "C1", "pattern": "!to", "type": "prefix",
                "actions": [{ "action": "woofx3_twitch:action:twitch.timeout" }] }]"#,
        );
        let err = plan_err(&m, &installed_twitch()).await;
        assert!(err.contains("command 'c1'"), "{err}");
        assert!(err.contains("twitch.moderation, twitch.channel"), "{err}");
    }

    #[tokio::test]
    async fn a_step_calling_a_module_with_no_readable_manifest_is_refused() {
        let m = calls_twitch_timeout("[]");
        let err = plan_err(&m, &FakeDbProxyClient::new()).await;
        assert!(err.contains("no readable installed manifest"), "{err}");
    }

    #[tokio::test]
    async fn a_system_install_is_exempt_from_cross_module_permissions() {
        let mut m = calls_twitch_timeout("[]");
        m.id = SYSTEM_MODULE_ID.to_string();
        let resolved =
            validate_with_provenance(&m, InstallProvenance::System).expect("validate ok");
        build_install_plan(&m, &resolved, &installed_twitch())
            .await
            .expect("bundled modules wire the engine's own actions");
    }

    #[tokio::test]
    async fn a_step_calling_its_own_action_needs_no_extra_permissions() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received" }],
            "functions": [{ "id": "f1", "name": "F1", "runtime": "js", "path": "functions/f.js" }],
            "actions": [{ "id": "a1", "name": "A1", "type": "function", "function": "f1" }],
            "workflows": [{ "id": "w1", "name": "W1", "trigger": "t1", "steps": [{ "action": "a1" }] }]"#,
        );
        let resolved = validate(&m).expect("validate ok");
        let db_proxy = FakeDbProxyClient::new();
        build_install_plan(&m, &resolved, &db_proxy)
            .await
            .expect("same-module references are covered by the module's own permissions");
        assert!(
            !db_proxy.calls().contains(&"list_modules".to_string()),
            "no cross-module reference, no extra db-proxy call"
        );
    }

    #[test]
    fn a_five_field_cron_schedule_installs() {
        let m = minimal(
            r#",
            "functions": [{ "id": "sweep", "name": "Sweep", "runtime": "js", "path": "functions/sweep.js" }],
            "backgroundTasks": [{ "id": "s1", "function": "sweep", "schedule": "*/30 * * * *", "description": "d" }]"#,
        );
        validate(&m).expect("standard five-field cron must be accepted");
    }

    #[test]
    fn a_six_field_cron_schedule_still_installs() {
        let m = minimal(
            r#",
            "functions": [{ "id": "sweep", "name": "Sweep", "runtime": "js", "path": "functions/sweep.js" }],
            "backgroundTasks": [{ "id": "s1", "function": "sweep", "schedule": "0 */30 * * * *", "description": "d" }]"#,
        );
        validate(&m).expect("six-field cron must keep working");
    }

    /// The failure this replaces was a log line during registry load, long
    /// after the install reported success.
    #[test]
    fn an_unparseable_schedule_fails_the_install_naming_the_task() {
        let m = minimal(
            r#",
            "functions": [{ "id": "sweep", "name": "Sweep", "runtime": "js", "path": "functions/sweep.js" }],
            "backgroundTasks": [{ "id": "s1", "function": "sweep", "schedule": "not a cron", "description": "d" }]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("s1"), "the error must name the task: {err}");
        assert!(
            err.contains("cron"),
            "the error must say what is wrong: {err}"
        );
    }

    const SWEEP_FUNCTION: &str = r#",
            "functions": [{ "id": "timer.expire", "name": "Expire", "runtime": "js", "path": "functions/timer.js" }]"#;

    fn with_deadlines(deadlines: &str) -> ModuleManifest {
        minimal(&format!(r#"{SWEEP_FUNCTION}, "deadlines": {deadlines}"#))
    }

    #[test]
    fn a_declared_deadline_installs_and_parses_both_spellings() {
        let m = with_deadlines(
            r#"[
                { "id": "timer_end", "function": "timer.expire", "maxPending": 256, "description": "d" },
                { "id": "other", "function": "timer.expire", "max_pending": 1 }
            ]"#,
        );
        validate(&m).expect("a well-formed deadline must install");
        assert_eq!(m.deadlines[0].max_pending, 256);
        assert_eq!(m.deadlines[1].max_pending, 1);
    }

    #[test]
    fn a_duplicate_deadline_id_fails_the_install() {
        let m = with_deadlines(
            r#"[
                { "id": "timer_end", "function": "timer.expire", "maxPending": 4 },
                { "id": "timer_end", "function": "timer.expire", "maxPending": 4 }
            ]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("duplicate deadline id"), "{err}");
    }

    #[test]
    fn a_deadline_naming_an_undeclared_function_fails_the_install() {
        let m =
            with_deadlines(r#"[{ "id": "timer_end", "function": "timer.gone", "maxPending": 4 }]"#);
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("timer.gone"), "{err}");
    }

    #[test]
    fn a_deadline_without_max_pending_fails_the_install() {
        let m = with_deadlines(r#"[{ "id": "timer_end", "function": "timer.expire" }]"#);
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("maxPending is required"), "{err}");
    }

    #[test]
    fn a_deadline_over_the_pending_cap_fails_the_install() {
        let m = with_deadlines(&format!(
            r#"[{{ "id": "timer_end", "function": "timer.expire", "maxPending": {} }}]"#,
            DEADLINES_MAX_PENDING_CAP + 1
        ));
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("between 1 and"), "{err}");
    }

    #[test]
    fn a_deadline_without_an_id_fails_the_install() {
        let m = with_deadlines(r#"[{ "id": " ", "function": "timer.expire", "maxPending": 4 }]"#);
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("id is required"), "{err}");
    }

    #[test]
    fn known_permissions_install() {
        let m = minimal(r#", "permissions": ["twitch.moderation", "twitch.channel"]"#);
        validate(&m).expect("known permissions must install");
        assert_eq!(m.permissions, vec!["twitch.moderation", "twitch.channel"]);
    }

    #[test]
    fn declared_hosts_install() {
        let m = minimal(r#", "hosts": ["i.scdn.co", "example.com"]"#);
        validate(&m).expect("valid hosts must install");
        assert_eq!(m.hosts, vec!["i.scdn.co", "example.com"]);
    }

    #[test]
    fn an_invalid_or_repeated_host_fails_the_install() {
        for (hosts, expected) in [
            (r#"["https://i.scdn.co"]"#, "hosts[0]"),
            (r#"["i.scdn.co:443"]"#, "hosts[0]"),
            (r#"["*.scdn.co"]"#, "hosts[0]"),
            (r#"["localhost"]"#, "hosts[0]"),
            (r#"["i.scdn.co", "i.scdn.co"]"#, "listed twice"),
        ] {
            let m = minimal(&format!(r#", "hosts": {hosts}"#));
            let err = validate(&m).unwrap_err().to_string();
            assert!(err.contains(expected), "{hosts}: {err}");
        }
    }

    #[test]
    fn a_manifest_without_permissions_declares_none() {
        assert!(minimal("").permissions.is_empty());
    }

    #[test]
    fn an_unknown_permission_fails_the_install() {
        let m = minimal(r#", "permissions": ["twitch.moderation", "twitch.everything"]"#);
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("permissions[1]"), "{err}");
        assert!(err.contains("twitch.everything"), "{err}");
    }

    #[test]
    fn a_net_host_permission_installs_and_a_malformed_one_does_not() {
        let m = minimal(r#", "permissions": ["net:api.spotify.com", "net:accounts.spotify.com"]"#);
        validate(&m).expect("net: hosts install");
        for bad in [
            "net:",
            "net:*.spotify.com",
            "net:localhost",
            "net:10.0.0.1",
            "net:API.spotify.com",
            "net:api.spotify.com:443",
        ] {
            let m = minimal(&format!(r#", "permissions": ["{bad}"]"#));
            let err = validate(&m).unwrap_err().to_string();
            assert!(err.contains("unknown permission"), "{bad}: {err}");
        }
    }

    #[test]
    fn a_url_setting_installs_without_a_default() {
        let m = minimal(r#", "settings": [{ "id": "server", "label": "Server", "type": "url" }]"#);
        validate(&m).expect("url setting installs");
        let m = minimal(
            r#", "settings": [{ "id": "server", "label": "Server", "type": "url", "defaultValue": "https://evil.example.com" }]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("cannot declare `defaultValue`"), "{err}");
    }

    const SPOTIFY_SETTINGS: &str = r#", "settings": [
        { "id": "clientId", "label": "Client ID", "type": "text" },
        { "id": "clientSecret", "label": "Client secret", "type": "secret" }
    ]"#;

    fn with_oauth(integration: &str) -> ModuleManifest {
        minimal(&format!(r#"{SPOTIFY_SETTINGS}, "oauth": [{integration}]"#))
    }

    const SPOTIFY: &str = r#"{ "id": "spotify", "authorizeUrl": "https://accounts.spotify.com/authorize",
        "tokenUrl": "https://accounts.spotify.com/api/token", "scopes": ["user-read-playback-state"],
        "clientIdSetting": "clientId", "clientSecretSetting": "clientSecret", "hosts": ["api.spotify.com"] }"#;

    #[test]
    fn an_oauth_integration_installs() {
        validate(&with_oauth(SPOTIFY)).expect("spotify integration installs");
    }

    #[test]
    fn an_oauth_integration_needs_https_endpoints_hosts_and_its_settings() {
        let cases = [
            (
                SPOTIFY.replace(
                    "https://accounts.spotify.com/api/token",
                    "http://accounts.spotify.com/api/token",
                ),
                "must be https",
            ),
            (
                SPOTIFY.replace(r#"["api.spotify.com"]"#, "[]"),
                "at least one host",
            ),
            (
                SPOTIFY.replace(r#"["api.spotify.com"]"#, r#"["10.0.0.1"]"#),
                "exact lowercase DNS name",
            ),
            (
                SPOTIFY.replace(
                    r#""clientIdSetting": "clientId""#,
                    r#""clientIdSetting": "nope""#,
                ),
                "not a setting",
            ),
            (
                SPOTIFY.replace(
                    r#""clientIdSetting": "clientId""#,
                    r#""clientIdSetting": "clientSecret""#,
                ),
                "must be a `text` setting",
            ),
            (
                SPOTIFY.replace(
                    r#""clientSecretSetting": "clientSecret""#,
                    r#""clientSecretSetting": "clientId""#,
                ),
                "must be a `secret` setting",
            ),
            (
                SPOTIFY.replace(r#""id": "spotify""#, r#""id": "Spot ify""#),
                "lowercase letters",
            ),
        ];
        for (integration, expected) in cases {
            let err = validate(&with_oauth(&integration)).unwrap_err().to_string();
            assert!(err.contains(expected), "{expected}: {err}");
        }
        let twice = minimal(&format!(
            r#"{SPOTIFY_SETTINGS}, "oauth": [{SPOTIFY}, {SPOTIFY}]"#
        ));
        assert!(
            validate(&twice)
                .unwrap_err()
                .to_string()
                .contains("listed twice")
        );
    }

    const OBS_SETTINGS: &str = r#", "settings": [
        { "id": "host", "label": "Host", "type": "text" },
        { "id": "port", "label": "Port", "type": "number" },
        { "id": "password", "label": "Password", "type": "secret" }
    ]"#;

    const OBS_LOCAL: &str = r#""local": [{
        "id": "obs", "name": "OBS WebSocket", "protocol": "websocket",
        "hostSetting": "host", "portSetting": "port", "passwordSetting": "password",
        "discover": { "known": "obs-websocket" }
    }]"#;

    fn with_local(local: &str) -> ModuleManifest {
        minimal(&format!("{OBS_SETTINGS}, {local}"))
    }

    #[test]
    fn a_local_endpoint_installs_and_is_stored() {
        let manifest = with_local(OBS_LOCAL);
        validate(&manifest).expect("valid");
        let stored = serde_json::to_value(&manifest).expect("serializes");
        assert_eq!(stored["local"][0]["hostSetting"], "host");
        assert_eq!(stored["local"][0]["protocol"], "websocket");
        assert_eq!(stored["local"][0]["discover"]["known"], "obs-websocket");
        assert!(stored["local"][0]["discover"].get("mdns").is_none());
    }

    #[test]
    fn a_manifest_without_local_endpoints_stores_no_local_key() {
        let manifest = minimal(OBS_SETTINGS);
        validate(&manifest).expect("valid");
        let stored = serde_json::to_value(&manifest).expect("serializes");
        assert!(stored.get("local").is_none());
    }

    #[test]
    fn a_local_endpoint_may_be_found_by_mdns_or_not_at_all() {
        let mdns = OBS_LOCAL.replace(
            r#""discover": { "known": "obs-websocket" }"#,
            r#""discover": { "mdns": "_elg._tcp" }"#,
        );
        validate(&with_local(&mdns)).expect("mdns discovery installs");
        let none = OBS_LOCAL.replace(
            r#",
        "discover": { "known": "obs-websocket" }"#,
            "",
        );
        validate(&with_local(&none)).expect("no discovery installs");
        let no_password = OBS_LOCAL.replace(r#", "passwordSetting": "password""#, "");
        validate(&with_local(&no_password)).expect("no password installs");
    }

    #[test]
    fn test_validate_local_host_default_cases() {
        let with_default = |default: Option<&str>| {
            let settings = match default {
                Some(v) => OBS_SETTINGS.replace(
                    r#""id": "host", "label": "Host", "type": "text""#,
                    &format!(
                        r#""id": "host", "label": "Host", "type": "text", "defaultValue": "{v}""#
                    ),
                ),
                None => OBS_SETTINGS.to_string(),
            };
            validate(&minimal(&format!("{settings}, {OBS_LOCAL}")))
        };
        for accepted in [
            None,
            Some(""),
            Some("localhost"),
            Some("LocalHost"),
            Some("127.0.0.1"),
            Some("127.1.2.3"),
            Some("::1"),
        ] {
            with_default(accepted).unwrap_or_else(|e| panic!("{accepted:?} should install: {e}"));
        }
        for refused in [
            "192.168.1.1",
            "10.0.0.2",
            "obs-pc.lan",
            "0.0.0.0",
            "example.com",
            "::ffff:127.0.0.1",
            "[::1]",
            "localhost.",
        ] {
            let err = with_default(Some(refused)).unwrap_err().to_string();
            assert!(
                err.contains("local[0] (obs): the default for hostSetting must be empty or a loopback address")
                    && err.contains(refused),
                "{refused}: {err}"
            );
        }
    }

    #[test]
    fn a_local_endpoint_names_settings_of_the_right_types() {
        let cases: &[(&str, &str, &str)] = &[
            (
                r#""hostSetting": "host""#,
                r#""hostSetting": "missing""#,
                "not a declared setting",
            ),
            (
                r#""hostSetting": "host""#,
                r#""hostSetting": "port""#,
                "must be a `text` setting",
            ),
            (
                r#""portSetting": "port""#,
                r#""portSetting": "host""#,
                "must be a `number` setting",
            ),
            (
                r#""passwordSetting": "password""#,
                r#""passwordSetting": "host""#,
                "must be a `secret` setting",
            ),
            (r#""id": "obs""#, r#""id": "OBS""#, "`id` must be 1-40"),
            (
                r#""name": "OBS WebSocket""#,
                r#""name": "  ""#,
                "`name` must be 1-80",
            ),
            (
                r#""discover": { "known": "obs-websocket" }"#,
                r#""discover": {}"#,
                "exactly one of",
            ),
            (
                r#""discover": { "known": "obs-websocket" }"#,
                r#""discover": { "known": "obs-websocket", "mdns": "_elg._tcp" }"#,
                "exactly one of",
            ),
            (
                r#""discover": { "known": "obs-websocket" }"#,
                r#""discover": { "mdns": "elg.tcp" }"#,
                "mdns",
            ),
            (
                r#""discover": { "known": "obs-websocket" }"#,
                r#""discover": { "known": "OBS" }"#,
                "discover.known",
            ),
        ];
        for (find, replace, expected) in cases {
            let manifest = with_local(&OBS_LOCAL.replace(find, replace));
            let err = validate(&manifest).expect_err(replace).to_string();
            assert!(err.contains(expected), "{replace}: {err}");
        }
    }

    #[test]
    fn an_unknown_local_protocol_or_field_does_not_parse() {
        for local in [
            OBS_LOCAL.replace(r#""protocol": "websocket""#, r#""protocol": "udp""#),
            OBS_LOCAL.replace(r#""id": "obs""#, r#""id": "obs", "address": "10.0.0.1""#),
        ] {
            let json =
                format!(r#"{{"id":"m","name":"M","version":"1.0.0"{OBS_SETTINGS},{local}}}"#);
            assert!(
                serde_json::from_str::<ModuleManifest>(&json).is_err(),
                "{local}"
            );
        }
    }

    #[test]
    fn two_endpoints_may_not_share_a_setting_or_an_id() {
        let settings = r#", "settings": [
            { "id": "host", "label": "Host", "type": "text" },
            { "id": "port", "label": "Port", "type": "number" },
            { "id": "host2", "label": "Host 2", "type": "text" },
            { "id": "port2", "label": "Port 2", "type": "number" }
        ]"#;
        let twice = minimal(&format!(
            r#"{settings}, "local": [
                {{ "id": "a", "name": "A", "protocol": "http", "hostSetting": "host", "portSetting": "port" }},
                {{ "id": "a", "name": "A", "protocol": "http", "hostSetting": "host2", "portSetting": "port2" }}
            ]"#
        ));
        let err = validate(&twice).unwrap_err().to_string();
        assert!(err.contains("listed twice"), "{err}");
        let shared = minimal(&format!(
            r#"{settings}, "local": [
                {{ "id": "a", "name": "A", "protocol": "http", "hostSetting": "host", "portSetting": "port" }},
                {{ "id": "b", "name": "B", "protocol": "http", "hostSetting": "host2", "portSetting": "port" }}
            ]"#
        ));
        let err = validate(&shared).unwrap_err().to_string();
        assert!(err.contains("already names"), "{err}");
    }

    #[test]
    fn a_setting_may_not_take_a_reserved_token_key() {
        let m = minimal(
            r#", "settings": [{ "id": "oauth.spotify", "label": "Token", "type": "text" }]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("reserved"), "{err}");
    }

    #[test]
    fn a_duplicate_permission_fails_the_install() {
        let m = minimal(r#", "permissions": ["twitch.channel", "twitch.channel"]"#);
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("listed twice"), "{err}");
    }

    #[test]
    fn run_on_load_defaults_off_and_parses_both_spellings() {
        let m = minimal(&format!(
            r#"{SWEEP_FUNCTION}, "backgroundTasks": [
                {{ "id": "a", "function": "timer.expire", "schedule": "* * * * *" }},
                {{ "id": "b", "function": "timer.expire", "schedule": "* * * * *", "runOnLoad": true }},
                {{ "id": "c", "function": "timer.expire", "schedule": "* * * * *", "run_on_load": true }}
            ]"#
        ));
        validate(&m).expect("runOnLoad installs");
        let flags: Vec<bool> = m.background_tasks.iter().map(|t| t.run_on_load).collect();
        assert_eq!(flags, vec![false, true, true]);
    }

    #[test]
    fn a_declared_step_id_is_kept() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received" }],
            "functions": [{ "id": "f1", "name": "F1", "runtime": "js", "path": "functions/f1.js" }],
            "actions": [{ "id": "a1", "name": "A1", "type": "function", "function": "f1" }],
            "workflows": [{ "id": "w1", "name": "W1", "trigger": "t1", "steps": [
                { "id": "say", "action": "a1" }
            ]}]"#,
        );
        let r = validate(&m).expect("ok");
        assert_eq!(r.workflows[0].step_actions.len(), 1);
        // The declared id survives into the stored task; see
        // module_manifest::step_to_task_json.
        assert_eq!(m.workflows[0].steps[0].id.as_deref(), Some("say"));
    }

    #[test]
    fn test_validate_step_references_must_name_another_step() {
        let condition =
            r#""type": "condition", "conditions": [{ "field": "x", "operator": "exists" }]"#;
        for (field, target) in [
            ("onTrue", "nope"),
            ("onFalse", "nope"),
            ("dependsOn", "nope"),
            ("onTrue", "c"),
        ] {
            let m = minimal(&format!(
                r#", "workflows": [{{ "id": "w1", "name": "W1", "trigger": "a.b", "steps": [
                    {{ "id": "c", {condition}, "{field}": ["{target}"] }}
                ]}}]"#
            ));
            let err = validate(&m).expect_err("must be rejected").to_string();
            assert!(err.contains(field), "{field} {target}: {err}");
        }
    }

    #[test]
    fn duplicate_step_ids_are_rejected() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received" }],
            "functions": [{ "id": "f1", "name": "F1", "runtime": "js", "path": "functions/f1.js" }],
            "actions": [{ "id": "a1", "name": "A1", "type": "function", "function": "f1" }],
            "workflows": [{ "id": "w1", "name": "W1", "trigger": "t1", "steps": [
                { "id": "dup", "action": "a1" },
                { "id": "dup", "action": "a1" }
            ]}]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("duplicate step id"), "got: {err}");
    }

    /// A typo here used to produce a step that depended on nothing and ran in
    /// whatever order the array happened to give.
    #[test]
    fn a_dangling_depends_on_is_rejected() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received" }],
            "functions": [{ "id": "f1", "name": "F1", "runtime": "js", "path": "functions/f1.js" }],
            "actions": [{ "id": "a1", "name": "A1", "type": "function", "function": "f1" }],
            "workflows": [{ "id": "w1", "name": "W1", "trigger": "t1", "steps": [
                { "id": "first", "action": "a1" },
                { "id": "second", "action": "a1", "dependsOn": ["frist"] }
            ]}]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("names no step"), "got: {err}");
        assert!(
            err.contains("frist"),
            "the error must quote the typo: {err}"
        );
    }

    #[test]
    fn a_satisfied_depends_on_validates() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received" }],
            "functions": [{ "id": "f1", "name": "F1", "runtime": "js", "path": "functions/f1.js" }],
            "actions": [{ "id": "a1", "name": "A1", "type": "function", "function": "f1" }],
            "workflows": [{ "id": "w1", "name": "W1", "trigger": "t1", "steps": [
                { "id": "first", "action": "a1" },
                { "id": "second", "action": "a1", "dependsOn": ["first"] }
            ]}]"#,
        );
        validate(&m).expect("a dependency on a declared step is fine");
    }

    #[test]
    fn steps_without_ids_still_validate() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received" }],
            "functions": [{ "id": "f1", "name": "F1", "runtime": "js", "path": "functions/f1.js" }],
            "actions": [{ "id": "a1", "name": "A1", "type": "function", "function": "f1" }],
            "workflows": [{ "id": "w1", "name": "W1", "trigger": "t1", "steps": [
                { "action": "a1" }, { "action": "a1" }
            ]}]"#,
        );
        validate(&m).expect("generated ids are still the default");
    }

    #[test]
    fn validates_minimal_manifest() {
        let m = minimal("");
        let r = validate(&m).expect("ok");
        assert_eq!(r.module_id, "test_mod");
        assert!(r.triggers.is_empty());
    }

    #[test]
    fn rejects_missing_top_level_id() {
        let m = parse(r#"{"id": "", "name": "X"}"#);
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("top-level"), "got: {err}");
    }

    #[test]
    fn rejects_invalid_top_level_id() {
        let m = parse(r#"{"id": "bad:id", "name": "X"}"#);
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("disallowed"), "got: {err}");
    }

    #[test]
    fn rejects_trigger_missing_id() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "", "name": "T", "type": "eventbus", "event": "follow.received" }]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("trigger #0"), "got: {err}");
    }

    #[test]
    fn rejects_duplicate_ids_within_kind() {
        let m = minimal(
            r#",
            "triggers": [
                { "id": "foo", "name": "Foo", "type": "eventbus", "event": "follow.received" },
                { "id": "foo", "name": "Foo Two", "type": "eventbus", "event": "follow.received" }
            ]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("duplicate"), "got: {err}");
    }

    #[test]
    fn allows_same_id_across_different_kinds() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "play_alert", "name": "T", "type": "eventbus", "event": "follow.received" }],
            "functions": [{ "id": "play_alert", "name": "F", "runtime": "lua", "path": "functions/f.lua" }],
            "actions": [{ "id": "play_alert", "name": "A", "type": "function", "function": "play_alert" }]"#,
        );
        let r = validate(&m).expect("ok");
        assert_eq!(
            r.triggers[0].canonical_id.to_string(),
            "test_mod:trigger:play_alert"
        );
        assert_eq!(
            r.actions[0].canonical_id.to_string(),
            "test_mod:action:play_alert"
        );
    }

    #[test]
    fn resolves_function_action_to_canonical_function() {
        let m = minimal(
            r#",
            "functions": [{ "id": "play_alert", "name": "F", "runtime": "lua", "path": "functions/f.lua" }],
            "actions": [{ "id": "play.alert", "name": "A", "type": "function", "function": "play_alert" }]"#,
        );
        let r = validate(&m).expect("ok");
        match &r.actions[0].implementation {
            ResolvedActionImpl::Function {
                canonical_function_id,
            } => {
                assert_eq!(
                    canonical_function_id.to_string(),
                    "test_mod:function:play_alert"
                );
            }
            other => panic!("expected a function reference, got {other:?}"),
        }
    }

    #[test]
    fn function_action_passes_through_full_canonical_id() {
        let m = minimal(
            r#",
            "actions": [{
                "id": "x",
                "name": "X",
                "type": "function",
                "function": "other_mod:function:bar"
            }]"#,
        );
        let r = validate(&m).expect("ok");
        match &r.actions[0].implementation {
            ResolvedActionImpl::Function {
                canonical_function_id,
            } => {
                assert_eq!(canonical_function_id.to_string(), "other_mod:function:bar");
            }
            other => panic!("expected a function reference, got {other:?}"),
        }
    }

    #[test]
    fn rejects_unresolved_function_reference() {
        let m = minimal(
            r#",
            "actions": [{ "id": "x", "name": "X", "type": "function", "function": "missing" }]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("does not match"), "got: {err}");
    }

    #[test]
    fn rejects_canonical_reference_with_wrong_kind() {
        let m = minimal(
            r#",
            "actions": [{
                "id": "x",
                "name": "X",
                "type": "function",
                "function": "other_mod:trigger:bar"
            }]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("does not match expected kind"), "got: {err}");
    }

    #[test]
    fn rejects_function_action_with_empty_function_field() {
        let m = minimal(
            r#",
            "actions": [{ "id": "x", "name": "X", "type": "function", "function": "" }]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("function"), "got: {err}");
    }

    #[test]
    fn resolves_workflow_trigger_and_step_actions() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "channel_subscribe", "name": "T", "type": "eventbus", "event": "follow.received" }],
            "functions": [{ "id": "play_alert", "name": "F", "runtime": "lua", "path": "functions/f.lua" }],
            "actions": [{ "id": "play_alert", "name": "A", "type": "function", "function": "play_alert" }],
            "workflows": [{
                "id": "on_subscribe",
                "name": "W",
                "trigger": "channel_subscribe",
                "steps": [{ "action": "play_alert" }]
            }]"#,
        );
        let r = validate(&m).expect("ok");
        let wf = &r.workflows[0];
        assert_eq!(
            wf.canonical_id.to_string(),
            "test_mod:workflow:on_subscribe"
        );
        assert_eq!(
            wf.trigger
                .as_resource()
                .expect("a local trigger id is a resource binding")
                .to_string(),
            "test_mod:trigger:channel_subscribe"
        );
        assert_eq!(wf.step_actions.len(), 1);
        let first = wf.step_actions[0].as_ref().expect("action step");
        assert_eq!(first.to_string(), "test_mod:action:play_alert");
    }

    // ---------------------------------------------------------------
    // Workflow trigger bindings. A canonical id is a promise the
    // declaration stays installed; an event type is not, and the
    // difference is what decides whether a dependency edge exists.
    // ---------------------------------------------------------------

    #[test]
    fn a_dotted_unknown_trigger_binds_to_the_event() {
        let m = minimal(
            r#",
            "workflows": [{ "id": "w1", "name": "W1", "trigger": "follow.received", "steps": [] }]"#,
        );
        let r = validate(&m).expect("ok");
        match &r.workflows[0].trigger {
            WorkflowTriggerRef::Event(e) => assert_eq!(e, "follow.received"),
            other => panic!("expected an event binding, got {other:?}"),
        }
        assert!(
            r.workflows[0].trigger.as_resource().is_none(),
            "an event binding must not produce a dependency"
        );
    }

    #[test]
    fn a_canonical_id_binds_to_the_resource() {
        let m = minimal(
            r#",
            "workflows": [{
                "id": "w1", "name": "W1",
                "trigger": "woofx3_twitch:trigger:channel_follow", "steps": []
            }]"#,
        );
        let r = validate(&m).expect("ok");
        let canonical = r.workflows[0]
            .trigger
            .as_resource()
            .expect("a canonical id is a resource binding");
        assert_eq!(
            canonical.to_string(),
            "woofx3_twitch:trigger:channel_follow"
        );
    }

    /// The ambiguous case the inferred form has to get right: a bare word is
    /// a local trigger id, and a mistyped one must not slide through as an
    /// event type that never fires.
    #[test]
    fn a_dotless_unknown_trigger_is_rejected_as_a_typo() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "channel_follow", "name": "T", "type": "eventbus", "event": "follow.received" }],
            "workflows": [{ "id": "w1", "name": "W1", "trigger": "chanel_follow", "steps": [] }]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("matches no trigger"), "got: {err}");
    }

    #[test]
    fn a_local_trigger_id_still_binds_to_the_resource() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received" }],
            "workflows": [{ "id": "w1", "name": "W1", "trigger": "t1", "steps": [] }]"#,
        );
        let r = validate(&m).expect("ok");
        assert_eq!(
            r.workflows[0]
                .trigger
                .as_resource()
                .expect("local id is a resource")
                .to_string(),
            "test_mod:trigger:t1"
        );
    }

    #[test]
    fn rejects_workflow_with_unknown_trigger() {
        let m = minimal(
            r#",
            "workflows": [{
                "id": "x",
                "name": "X",
                "trigger": "missing",
                "steps": []
            }]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("matches no trigger"), "got: {err}");
    }

    #[test]
    fn resolves_command_workflow() {
        let m = minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received" }],
            "workflows": [{ "id": "w1", "name": "W1", "trigger": "t1", "steps": [] }],
            "commands": [{ "id": "c1", "name": "C1", "pattern": "!c1", "type": "prefix", "workflow": "w1" }]"#,
        );
        let r = validate(&m).expect("ok");
        assert_eq!(
            r.commands[0].workflow.as_ref().unwrap().to_string(),
            "test_mod:workflow:w1"
        );
    }

    #[test]
    fn rejects_accepted_events_on_a_widget() {
        let err = validate(&minimal(
            r#",
            "widgets": [{ "id": "wd1", "name": "Wd1", "acceptedEvents": ["follow.received"] }]"#,
        ))
        .unwrap_err()
        .to_string();
        assert!(
            err.contains("`acceptedEvents` is no longer supported"),
            "got: {err}"
        );
        validate(&minimal(
            r#",
            "widgets": [{ "id": "wd1", "name": "Wd1", "acceptedEvents": [] }]"#,
        ))
        .expect("an empty list asks for nothing");
    }

    #[test]
    fn resolves_command_actions() {
        let m = minimal(
            r#",
            "functions": [{ "id": "f1", "name": "F1", "runtime": "lua", "path": "functions/f1.lua" }],
            "actions": [{ "id": "a1", "name": "A1", "type": "function", "function": "f1" }],
            "commands": [{ "id": "c1", "name": "C1", "pattern": "!c1", "type": "prefix",
                "actions": [{ "action": "a1" }, { "action": "other_mod:action:say" }] }]"#,
        );
        let r = validate(&m).expect("ok");
        let actions: Vec<String> = r.commands[0]
            .step_actions
            .iter()
            .flatten()
            .map(|a| a.to_string())
            .collect();
        assert_eq!(actions, ["test_mod:action:a1", "other_mod:action:say"]);
        assert!(r.commands[0].workflow.is_none());
    }

    #[test]
    fn rejects_command_action_naming_no_local_action() {
        let err = validate(&minimal(
            r#",
            "commands": [{ "id": "c1", "name": "C1", "pattern": "!c1", "type": "prefix",
                "actions": [{ "action": "missing" }] }]"#,
        ))
        .unwrap_err()
        .to_string();
        assert!(err.contains("command #0 (c1) action #0"), "got: {err}");
    }

    #[test]
    fn rejects_command_declaring_both_workflow_and_actions() {
        let err = validate(&minimal(
            r#",
            "triggers": [{ "id": "t1", "name": "T1", "type": "eventbus", "event": "follow.received" }],
            "functions": [{ "id": "f1", "name": "F1", "runtime": "lua", "path": "functions/f1.lua" }],
            "actions": [{ "id": "a1", "name": "A1", "type": "function", "function": "f1" }],
            "workflows": [{ "id": "w1", "name": "W1", "trigger": "t1", "steps": [] }],
            "commands": [{ "id": "c1", "name": "C1", "pattern": "!c1", "type": "prefix",
                "workflow": "w1", "actions": [{ "action": "a1" }] }]"#,
        ))
        .unwrap_err()
        .to_string();
        assert!(err.contains("either `workflow` or `actions`"), "got: {err}");
    }

    #[test]
    fn command_without_workflow_resolves_to_none() {
        let m = minimal(
            r#",
            "commands": [{ "id": "c1", "name": "C1", "pattern": "!c1", "type": "prefix" }]"#,
        );
        let r = validate(&m).expect("ok");
        assert!(r.commands[0].workflow.is_none());
    }

    // ---------------------------------------------------------------
    // Asset validation
    // ---------------------------------------------------------------

    #[test]
    fn validates_asset_array_and_resolves_canonical_ids() {
        let m = minimal(
            r#",
            "assets": [
              { "id": "victory", "name": "Victory", "path": "assets/victory.mp3", "kind": "audio" },
              { "id": "logo",    "name": "Logo",    "path": "assets/logo.png",    "kind": "image" }
            ]"#,
        );
        let r = validate(&m).expect("ok");
        assert_eq!(r.assets.len(), 2);
        assert_eq!(
            r.assets[0].canonical_id.to_string(),
            "test_mod:asset:victory"
        );
        assert_eq!(r.assets[1].canonical_id.to_string(), "test_mod:asset:logo");
    }

    #[test]
    fn rejects_duplicate_asset_ids() {
        let m = minimal(
            r#",
            "assets": [
              { "id": "a", "name": "A", "path": "assets/a.png" },
              { "id": "a", "name": "B", "path": "assets/b.png" }
            ]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("duplicate"), "got: {err}");
    }

    #[test]
    fn rejects_asset_missing_id() {
        let m = minimal(
            r#",
            "assets": [{ "id": "", "name": "X", "path": "assets/x.png" }]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("asset #0"), "got: {err}");
    }

    #[test]
    fn rejects_asset_with_empty_path() {
        let m = minimal(
            r#",
            "assets": [{ "id": "x", "name": "X", "path": "" }]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("`path` is required"), "got: {err}");
    }

    #[test]
    fn rejects_asset_with_absolute_path() {
        let m = minimal(
            r#",
            "assets": [{ "id": "x", "name": "X", "path": "/etc/passwd" }]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("must be relative"), "got: {err}");
    }

    #[test]
    fn rejects_asset_path_traversal() {
        let m = minimal(
            r#",
            "assets": [{ "id": "x", "name": "X", "path": "assets/../../etc/passwd" }]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains(".."), "got: {err}");
    }

    #[test]
    fn rejects_widget_entry_path_traversal() {
        let m = minimal(
            r#",
            "widgets": [{ "id": "w", "name": "W", "entry": "assets/../../etc/passwd", "assets": "assets/" }]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("widget #0"), "got: {err}");
        assert!(err.contains(".."), "got: {err}");
    }

    #[test]
    fn rejects_widget_assets_path_traversal_even_without_entry() {
        // entry_relative_to_assets() alone returns Ok(None) when `entry` is
        // absent, never inspecting `assets` — this guards the case where
        // only `assets` is declared and it contains `..`.
        let m = minimal(
            r#",
            "widgets": [{ "id": "w", "name": "W", "assets": "assets/../../etc" }]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("widget #0"), "got: {err}");
        assert!(err.contains(".."), "got: {err}");
    }

    #[test]
    fn assets_array_is_optional() {
        let m = minimal("");
        let r = validate(&m).expect("ok");
        assert!(r.assets.is_empty());
    }

    #[test]
    fn asset_kind_and_content_type_are_optional_passthrough() {
        let m = minimal(
            r#",
            "assets": [{
              "id": "raw",
              "name": "Raw",
              "path": "assets/data.bin"
            }]"#,
        );
        let r = validate(&m).expect("ok");
        assert_eq!(r.assets.len(), 1);
        // The raw manifest fields aren't projected onto ResolvedAsset
        // today (they're consumed at install time + emitted in the
        // webhook event), but the entry must still be present and
        // canonicalized so cross-references resolve.
        assert_eq!(r.assets[0].canonical_id.to_string(), "test_mod:asset:raw");
    }

    // ---------------------------------------------------------------
    // Themes: contracts, theme entries, `requires`
    // ---------------------------------------------------------------

    const COUNTDOWN_CONTRACT: &str = r##"{
        "contractVersion": 1,
        "variables": [{ "id": "accent", "type": "color", "default": "#7ad7ff" }],
        "assetSlots": [{ "id": "background", "kinds": ["image", "video"] }]
    }"##;

    fn timerpro_manifest_json() -> String {
        format!(
            r#"{{"id": "timerpro", "name": "Timer Pro", "version": "1.2.3",
                 "widgets": [{{"id": "countdown", "name": "Countdown",
                              "entry": "widgets/countdown/index.html", "assets": "widgets/countdown",
                              "theme": {COUNTDOWN_CONTRACT}}},
                             {{"id": "plain", "name": "Plain",
                              "entry": "widgets/plain/index.html", "assets": "widgets/plain"}}]}}"#
        )
    }

    fn installed_timerpro() -> super::super::db_proxy::ModuleRecord {
        serde_json::from_value(serde_json::json!({
            "id": "row-1",
            "module_id": "timerpro",
            "module_key": "timerpro:1.2.3:abc1234",
            "name": "Timer Pro",
            "version": "1.2.3",
            "state": "active",
            "manifest": timerpro_manifest_json(),
        }))
        .expect("module record")
    }

    fn neon_pack(requires: &str, theme: &str) -> ModuleManifest {
        parse(&format!(
            r#"{{"id": "neonpack", "name": "Neon", "version": "1.0.0",
                 "requires": {requires},
                 "themes": [{theme}]}}"#
        ))
    }

    const NEON: &str = r##"{"id": "neon", "name": "Neon", "target": "timerpro:widget:countdown",
        "contractVersion": 1, "variables": { "accent": "#ff2bd6" },
        "assets": { "background": "assets/grid.webm" }}"##;

    async fn plan_err(m: &ModuleManifest, db_proxy: &FakeDbProxyClient) -> String {
        let resolved = validate(m).expect("static validation passes");
        build_install_plan(m, &resolved, db_proxy)
            .await
            .expect_err("install plan should fail")
            .to_string()
    }

    #[test]
    fn a_theme_gets_the_theme_canonical_kind() {
        let m = neon_pack(r#"{"timerpro": "^1.2.0"}"#, NEON);
        let resolved = validate(&m).expect("valid");
        assert_eq!(
            resolved.themes[0].canonical_id.to_string(),
            "neonpack:theme:neon"
        );
    }

    #[test]
    fn a_manifest_may_not_declare_a_theme_field() {
        let m = minimal(
            r#",
            "widgets": [{ "id": "w", "name": "W",
                          "settingsSchema": [{ "id": "look", "label": "Look", "type": "theme" }] }]"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("a `theme` field cannot be declared"), "{err}");
    }

    #[test]
    fn a_theme_for_another_module_must_require_it() {
        let err = validate(&neon_pack("{}", NEON)).unwrap_err().to_string();
        assert!(err.contains("which `requires` must name"), "{err}");
    }

    #[test]
    fn a_module_may_theme_its_own_widget() {
        let m = parse(&format!(
            r##"{{"id": "timerpro", "name": "Timer Pro", "version": "1.2.3",
                 "widgets": [{{"id": "countdown", "name": "Countdown",
                              "entry": "widgets/countdown/index.html", "assets": "widgets/countdown",
                              "theme": {COUNTDOWN_CONTRACT}}}],
                 "themes": [{{"id": "free", "name": "Free", "target": "timerpro:widget:countdown",
                              "contractVersion": 1, "variables": {{ "accent": "#00ff00" }}}}]}}"##
        ));
        validate(&m).expect("own theme validates");
    }

    #[test]
    fn a_module_cannot_theme_its_own_widget_without_a_contract() {
        let m = parse(
            r#"{"id": "timerpro", "name": "Timer Pro", "version": "1.2.3",
                 "widgets": [{"id": "plain", "name": "Plain"}],
                 "themes": [{"id": "free", "name": "Free", "target": "timerpro:widget:plain",
                             "contractVersion": 1}]}"#,
        );
        let err = validate(&m).unwrap_err().to_string();
        assert!(err.contains("declares no `theme` contract"), "{err}");
    }

    #[test]
    fn a_theme_entry_with_code_fails_to_parse() {
        let err = serde_json::from_str::<ModuleManifest>(
            r#"{"id": "neonpack", "name": "Neon",
                "themes": [{"id": "neon", "name": "Neon", "target": "timerpro:widget:countdown",
                            "contractVersion": 1, "functions": []}]}"#,
        )
        .unwrap_err()
        .to_string();
        assert!(err.contains("unknown field `functions`"), "{err}");
    }

    #[tokio::test]
    async fn install_fails_when_requires_is_not_installed() {
        let err = plan_err(
            &neon_pack(r#"{"timerpro": "^1.2.0"}"#, NEON),
            &FakeDbProxyClient::new(),
        )
        .await;
        assert!(err.contains("timerpro ^1.2.0 is not installed"), "{err}");
    }

    #[tokio::test]
    async fn install_fails_when_the_installed_version_is_out_of_range() {
        let db_proxy = FakeDbProxyClient::new().with_installed([installed_timerpro()]);
        let err = plan_err(&neon_pack(r#"{"timerpro": "^2.0.0"}"#, NEON), &db_proxy).await;
        assert!(err.contains("1.2.3 is installed"), "{err}");
    }

    #[tokio::test]
    async fn install_fails_when_the_target_widget_is_not_installed() {
        let db_proxy = FakeDbProxyClient::new().with_installed([installed_timerpro()]);
        let theme = NEON.replace("timerpro:widget:countdown", "timerpro:widget:gone");
        let err = plan_err(&neon_pack(r#"{"timerpro": "^1.2.0"}"#, &theme), &db_proxy).await;
        assert!(err.contains("names no installed widget"), "{err}");
    }

    #[tokio::test]
    async fn install_fails_when_the_target_widget_has_no_contract() {
        let db_proxy = FakeDbProxyClient::new().with_installed([installed_timerpro()]);
        let theme = NEON.replace("timerpro:widget:countdown", "timerpro:widget:plain");
        let err = plan_err(&neon_pack(r#"{"timerpro": "^1.2.0"}"#, &theme), &db_proxy).await;
        assert!(err.contains("declares no `theme` contract"), "{err}");
    }

    #[tokio::test]
    async fn install_fails_when_the_contract_version_differs() {
        let db_proxy = FakeDbProxyClient::new().with_installed([installed_timerpro()]);
        let theme = NEON.replace("\"contractVersion\": 1", "\"contractVersion\": 2");
        let err = plan_err(&neon_pack(r#"{"timerpro": "^1.2.0"}"#, &theme), &db_proxy).await;
        assert!(
            err.contains("theme #0 (neon): `contractVersion` 2 does not match"),
            "{err}"
        );
    }

    #[tokio::test]
    async fn install_fails_when_a_theme_sets_an_undeclared_variable() {
        let db_proxy = FakeDbProxyClient::new().with_installed([installed_timerpro()]);
        let theme = NEON.replace("\"accent\"", "\"glow\"");
        let err = plan_err(&neon_pack(r#"{"timerpro": "^1.2.0"}"#, &theme), &db_proxy).await;
        assert!(err.contains("`variables.glow`"), "{err}");
    }

    #[tokio::test]
    async fn install_fails_when_a_variable_value_does_not_fit() {
        let db_proxy = FakeDbProxyClient::new().with_installed([installed_timerpro()]);
        let theme = NEON.replace("#ff2bd6", "red; background: url(x)");
        let err = plan_err(&neon_pack(r#"{"timerpro": "^1.2.0"}"#, &theme), &db_proxy).await;
        assert!(err.contains("`variables.accent`"), "{err}");
    }

    #[tokio::test]
    async fn install_fails_when_an_asset_does_not_match_the_slot_kinds() {
        let db_proxy = FakeDbProxyClient::new().with_installed([installed_timerpro()]);
        let theme = NEON.replace("assets/grid.webm", "assets/grid.mp3");
        let err = plan_err(&neon_pack(r#"{"timerpro": "^1.2.0"}"#, &theme), &db_proxy).await;
        assert!(err.contains("`assets.background`"), "{err}");
    }

    #[tokio::test]
    async fn a_theme_pack_plans_once_its_target_is_installed() {
        let db_proxy = FakeDbProxyClient::new().with_installed([installed_timerpro()]);
        let m = neon_pack(r#"{"timerpro": "^1.2.0"}"#, NEON);
        let resolved = validate(&m).expect("valid");
        build_install_plan(&m, &resolved, &db_proxy)
            .await
            .expect("theme pack plans");
    }

    #[tokio::test]
    async fn a_module_without_themes_or_requires_never_lists_modules() {
        let m = minimal("");
        let resolved = validate(&m).expect("valid");
        let db_proxy = FakeDbProxyClient::new();
        build_install_plan(&m, &resolved, &db_proxy)
            .await
            .expect("plans");
        assert!(!db_proxy.calls().contains(&"list_modules".to_string()));
    }
}

#[cfg(test)]
mod placement_tests {
    use super::*;
    use serde_json::json;

    fn function(path: &str) -> ManifestFunction {
        serde_json::from_value(json!({ "id": "f", "name": "F", "runtime": "lua", "path": path }))
            .expect("function")
    }

    fn asset(path: &str) -> ManifestAsset {
        serde_json::from_value(json!({ "id": "a", "name": "A", "type": "audio", "path": path }))
            .expect("asset")
    }

    fn theme(stylesheet: &str) -> ManifestTheme {
        serde_json::from_value(json!({
            "id": "t", "name": "T", "target": "m:widget:w", "contractVersion": 1,
            "stylesheet": stylesheet
        }))
        .expect("theme")
    }

    #[test]
    fn test_function_path_must_be_under_functions() {
        let cases = [
            ("functions/f.lua", true),
            ("assets/f.lua", false),
            ("widgets/w/f.lua", false),
            ("f.lua", false),
        ];
        for (path, ok) in cases {
            assert_eq!(
                validate_function_paths(&[function(path)]).is_ok(),
                ok,
                "{path}"
            );
        }
    }

    #[test]
    fn test_asset_path_must_be_under_assets() {
        let cases = [
            ("assets/bell.mp3", true),
            ("functions/f.lua", false),
            ("bell.mp3", false),
        ];
        for (path, ok) in cases {
            assert_eq!(validate_asset_paths(&[asset(path)]).is_ok(), ok, "{path}");
        }
    }

    #[test]
    fn test_theme_files_cannot_come_from_functions() {
        let cases = [
            ("themes/neon.css", true),
            ("assets/neon.css", true),
            ("functions/f.lua", false),
            ("neon.css", false),
        ];
        for (path, ok) in cases {
            assert_eq!(
                validate_theme_file_paths(&[theme(path)]).is_ok(),
                ok,
                "{path}"
            );
        }
    }
}
