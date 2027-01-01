package services

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/wolfymaster/woofx3/db/database/models"
)

// moduleCatalogFields parses a stored module manifest (JSON string from
// `modules.manifest`) and extracts the catalog-facing presentation fields
// the UI surfaces. `author` defaults to "Unknown" when missing, blank, or
// when the manifest is malformed; `description` defaults to "". `taxonomy`
// is the manifest's `taxonomy` array when present; otherwise a non-empty
// legacy `category` is folded into a single-element list (clean cutover —
// see ManifestTrigger::resolve_taxonomy in barkloader for the mirrored
// Rust-side logic); otherwise an empty list. The UI must always have a
// concrete string to render for author/description.
func moduleCatalogFields(rawManifest string) (author string, taxonomy []string, description string) {
	author, taxonomy, description = "Unknown", []string{}, ""
	if rawManifest == "" {
		return
	}
	var parsed struct {
		Author      *string  `json:"author"`
		Category    *string  `json:"category"`
		Taxonomy    []string `json:"taxonomy"`
		Description *string  `json:"description"`
	}
	if err := json.Unmarshal([]byte(rawManifest), &parsed); err != nil {
		return
	}
	if parsed.Author != nil {
		if v := strings.TrimSpace(*parsed.Author); v != "" {
			author = v
		}
	}
	if len(parsed.Taxonomy) > 0 {
		taxonomy = parsed.Taxonomy
	} else if parsed.Category != nil {
		if v := strings.TrimSpace(*parsed.Category); v != "" {
			taxonomy = []string{v}
		}
	}
	if parsed.Description != nil {
		description = strings.TrimSpace(*parsed.Description)
	}
	return
}

// parseTaxonomy unmarshals a jsonb-encoded taxonomy column into a string
// slice, defaulting to an empty (non-nil) slice on absence or malformed
// JSON so outbox payloads always carry a concrete array.
func parseTaxonomy(raw string) []string {
	var taxonomy []string
	if raw != "" {
		json.Unmarshal([]byte(raw), &taxonomy)
	}
	if taxonomy == nil {
		taxonomy = []string{}
	}
	return taxonomy
}

// moduleIDFromCreatedByRef extracts the manifest id (the moduleId segment
// of a canonical id) from a row's `created_by_ref` field. That column
// stores the version-free manifest id, so the common case returns it
// unchanged; the split exists only to tolerate rows written with a
// composite `{moduleId}:{version}:{hash}` ref.
func moduleIDFromCreatedByRef(createdByRef string) string {
	if i := strings.IndexByte(createdByRef, ':'); i > 0 {
		return createdByRef[:i]
	}
	return createdByRef
}

// canonicalIDFor builds a `{moduleId}:{kind}:{resourceId}` string. Used
// to reconstruct canonical ids in deregistration events from row data.
// See `docs/contracts/module-manifest/index.md` for the format contract.
func canonicalIDFor(moduleID, kind, resourceID string) string {
	return moduleID + ":" + kind + ":" + resourceID
}

// projectionKeyFor builds the UI-projection identity for a MODULE-owned
// resource: `{createdByRef}:{kind}:{manifestId}`. Returns "" when the row
// isn't module-owned or is missing required fields, so callers can omit
// the JSON field rather than emit a malformed key downstream.
//
// Deliberately NOT version-pinned. `created_by_ref` holds the version-free
// manifest id, so a module upgrade upserts these rows in place and every
// existing reference to a trigger / action / widget / asset keeps
// resolving. Functions are the documented exception — see
// buildFunctionRegisteredData.
func projectionKeyFor(createdByType, createdByRef, kind, manifestID string) string {
	if createdByType != "MODULE" || createdByRef == "" || manifestID == "" {
		return ""
	}
	return createdByRef + ":" + kind + ":" + manifestID
}

// offerPayload is how an outbox event carries models.Offer.
type offerPayload struct {
	Category       string `json:"category"`
	ResourceKind   string `json:"resource_kind"`
	Internal       bool   `json:"internal"`
	Lookup         bool   `json:"lookup"`
	AlsoOutsideApp bool   `json:"also_outside_app"`
	Icon           string `json:"icon"`
	Label          string `json:"label"`
}

func buildTriggerRegisteredData(modulePrefix, moduleKey, moduleName, version string, triggers []*models.Trigger) map[string]any {
	rows := make([]map[string]any, 0, len(triggers))
	for _, t := range triggers {
		row := map[string]any{
			"id":              t.ID.String(),
			"taxonomy":        parseTaxonomy(t.Taxonomy),
			"name":            t.Name,
			"description":     t.Description,
			"event":           t.Event,
			"config_schema":   t.ConfigSchema,
			"emits":           t.Emits,
			"sentence":        t.Sentence,
			"offer":           offerPayload(t.Offer),
			"allow_variants":  t.AllowVariants,
			"created_by_type": t.CreatedByType,
			"created_by_ref":  t.CreatedByRef,
			"transport":       t.Transport,
		}
		if pk := projectionKeyFor(t.CreatedByType, t.CreatedByRef, "trigger", t.ManifestID); pk != "" {
			row["projection_key"] = pk
		}
		rows = append(rows, row)
	}
	return map[string]any{
		"module_prefix": modulePrefix,
		"module_key":    moduleKey,
		"module_name":   moduleName,
		"version":       version,
		"triggers":      rows,
	}
}

func buildActionRegisteredData(modulePrefix, moduleKey, moduleName, version string, actions []*models.Action) map[string]any {
	rows := make([]map[string]any, 0, len(actions))
	for _, a := range actions {
		row := map[string]any{
			"id":          a.ID.String(),
			"name":        a.Name,
			"description": a.Description,
			"call":        a.Call,
			// The engine handler this action dispatches through. A native
			// action carries the handler name and an empty call, so a
			// consumer cannot infer the type from `call` being present.
			"type":            a.Type,
			"params_schema":   a.ParamsSchema,
			"returns":         a.Returns,
			"sentence":        a.Sentence,
			"offer":           offerPayload(a.Offer),
			"taxonomy":        parseTaxonomy(a.Taxonomy),
			"created_by_type": a.CreatedByType,
			"created_by_ref":  a.CreatedByRef,
		}
		if pk := projectionKeyFor(a.CreatedByType, a.CreatedByRef, "action", a.ManifestID); pk != "" {
			row["projection_key"] = pk
		}
		rows = append(rows, row)
	}
	return map[string]any{
		"module_prefix": modulePrefix,
		"module_key":    moduleKey,
		"module_name":   moduleName,
		"version":       version,
		"actions":       rows,
	}
}

// buildFunctionRegisteredData mirrors the trigger / action helpers above.
// Functions are written inline by CreateModule / UpdateModule (no separate
// RegisterFunctions RPC), so we build the outbox payload from whatever the
// service has just persisted. `canonical_id` is derived from the parent
// module key + the function row's `manifest_id` — symmetric with the
// trigger / action registered events.
func buildFunctionRegisteredData(moduleRecordID, modulePrefix, moduleKey, moduleName, version string, functions []models.ModuleFunction) map[string]any {
	moduleSegment := modulePrefix
	rows := make([]map[string]any, 0, len(functions))
	for _, f := range functions {
		row := map[string]any{
			"id":           f.ID.String(),
			"canonical_id": canonicalIDFor(moduleSegment, "function", f.ManifestID),
			"module_id":    moduleRecordID,
			"manifest_id":  f.ManifestID,
			"name":         f.Name,
			"file_name":    f.FileName,
			"entry_point":  f.EntryPoint,
			"runtime":      f.Runtime,
		}
		// Function rows aren't tagged with `created_by_*` (functions
		// always belong to their parent module row), so we synthesize
		// the projectionKey directly from the parent module's moduleKey.
		// MODULE-only — `moduleKey` is always the composite key here.
		if moduleKey != "" && f.ManifestID != "" {
			row["projection_key"] = moduleKey + ":function:" + f.ManifestID
		}
		rows = append(rows, row)
	}
	return map[string]any{
		"module_prefix": modulePrefix,
		"module_key":    moduleKey,
		"module_name":   moduleName,
		"version":       version,
		"functions":     rows,
	}
}

// buildTriggerDeregisteredData publishes the canonical ids and metadata of
// triggers being removed so subscribers (workflow engine, UI, downstream
// caches) can drop their per-trigger state symmetrically with the
// `module.trigger.registered` event. Canonical id = `{moduleId}:trigger:{manifest_id}`,
// where moduleId is the first segment of `created_by_ref`.
func buildTriggerDeregisteredData(modulePrefix, moduleKey string, triggers []*models.Trigger) map[string]any {
	rows := make([]map[string]any, 0, len(triggers))
	for _, t := range triggers {
		moduleID := moduleIDFromCreatedByRef(t.CreatedByRef)
		row := map[string]any{
			"id":             t.ID.String(),
			"canonical_id":   canonicalIDFor(moduleID, "trigger", t.ManifestID),
			"manifest_id":    t.ManifestID,
			"taxonomy":       parseTaxonomy(t.Taxonomy),
			"name":           t.Name,
			"description":    t.Description,
			"event":          t.Event,
			"config_schema":  t.ConfigSchema,
			"emits":          t.Emits,
			"sentence":       t.Sentence,
			"offer":          offerPayload(t.Offer),
			"allow_variants": t.AllowVariants,
			"created_by_ref": t.CreatedByRef,
			"transport":      t.Transport,
		}
		if pk := projectionKeyFor(t.CreatedByType, t.CreatedByRef, "trigger", t.ManifestID); pk != "" {
			row["projection_key"] = pk
		}
		rows = append(rows, row)
	}
	return map[string]any{
		"module_prefix": modulePrefix,
		"module_key":    moduleKey,
		"triggers":      rows,
	}
}

// buildActionDeregisteredData mirrors buildTriggerDeregisteredData for
// actions. Canonical id is derived from `created_by_ref` (the moduleId
// segment) and the row's `manifest_id` column.
func buildActionDeregisteredData(modulePrefix, moduleKey string, actions []*models.Action) map[string]any {
	rows := make([]map[string]any, 0, len(actions))
	for _, a := range actions {
		moduleID := moduleIDFromCreatedByRef(a.CreatedByRef)
		row := map[string]any{
			"id":             a.ID.String(),
			"canonical_id":   canonicalIDFor(moduleID, "action", a.ManifestID),
			"manifest_id":    a.ManifestID,
			"name":           a.Name,
			"description":    a.Description,
			"call":           a.Call,
			"params_schema":  a.ParamsSchema,
			"taxonomy":       parseTaxonomy(a.Taxonomy),
			"sentence":       a.Sentence,
			"offer":          offerPayload(a.Offer),
			"created_by_ref": a.CreatedByRef,
		}
		if pk := projectionKeyFor(a.CreatedByType, a.CreatedByRef, "action", a.ManifestID); pk != "" {
			row["projection_key"] = pk
		}
		rows = append(rows, row)
	}
	return map[string]any{
		"module_prefix": modulePrefix,
		"module_key":    moduleKey,
		"actions":       rows,
	}
}

// buildAssetRegisteredData mirrors buildActionRegisteredData for the
// asset surface. Each row carries the engine-side identifiers plus
// `repository_key` — the path the deployer's URL pipeline turns into
// a fetchable URL. The engine deliberately does not carry a public
// URL here; that's the deployer's concern.
func buildAssetRegisteredData(modulePrefix, moduleKey, moduleName, version string, assets []*models.Asset) map[string]any {
	rows := make([]map[string]any, 0, len(assets))
	for _, a := range assets {
		moduleID := moduleIDFromCreatedByRef(a.CreatedByRef)
		row := map[string]any{
			"id":              a.ID.String(),
			"canonical_id":    canonicalIDFor(moduleID, "asset", a.ManifestID),
			"manifest_id":     a.ManifestID,
			"name":            a.Name,
			"description":     a.Description,
			"manifest_path":   a.ManifestPath,
			"repository_key":  a.RepositoryKey,
			"kind":            a.Kind,
			"content_type":    a.ContentType,
			"created_by_type": a.CreatedByType,
			"created_by_ref":  a.CreatedByRef,
		}
		if pk := projectionKeyFor(a.CreatedByType, a.CreatedByRef, "asset", a.ManifestID); pk != "" {
			row["projection_key"] = pk
		}
		rows = append(rows, row)
	}
	return map[string]any{
		"module_prefix": modulePrefix,
		"module_key":    moduleKey,
		"module_name":   moduleName,
		"version":       version,
		"assets":        rows,
	}
}

func buildAssetDeregisteredData(modulePrefix, moduleKey string, assets []*models.Asset) map[string]any {
	rows := make([]map[string]any, 0, len(assets))
	for _, a := range assets {
		moduleID := moduleIDFromCreatedByRef(a.CreatedByRef)
		row := map[string]any{
			"id":             a.ID.String(),
			"canonical_id":   canonicalIDFor(moduleID, "asset", a.ManifestID),
			"manifest_id":    a.ManifestID,
			"name":           a.Name,
			"description":    a.Description,
			"manifest_path":  a.ManifestPath,
			"repository_key": a.RepositoryKey,
			"kind":           a.Kind,
			"content_type":   a.ContentType,
			"created_by_ref": a.CreatedByRef,
		}
		if pk := projectionKeyFor(a.CreatedByType, a.CreatedByRef, "asset", a.ManifestID); pk != "" {
			row["projection_key"] = pk
		}
		rows = append(rows, row)
	}
	return map[string]any{
		"module_prefix": modulePrefix,
		"module_key":    moduleKey,
		"assets":        rows,
	}
}

// buildWorkflowChangeData produces the snake_case payload for the
// `db.workflow.{created,updated}.system` outbox events. Mirrors the
// trigger / action builders above so every webhook the UI receives uses
// the same casing convention. Emits `projection_key` only for
// MODULE-owned rows so user-authored workflows project as themselves
// (no synthetic key).
//
// groupIDs are the workflow groups the row belongs to; nil sends an empty list.
//
// The deleted event is built inline (it carries only id + projectionKey,
// not the full row) — see workflow_service.DeleteWorkflow.
func buildWorkflowChangeData(wf *models.WorkflowDefinition, groupIDs []uuid.UUID) map[string]any {
	// stylegate:ignore GO-ABS-002 reason="existing payload builder shared by many callers and tests; converting it to a struct is a separate change"
	row := map[string]any{
		"id":              wf.ID.String(),
		"name":            wf.Name,
		"enabled":         wf.On(),
		"waiting_for":     waitingProtos(wf.WaitingFor),
		"steps_json":      wf.Steps,
		"trigger_json":    wf.Trigger,
		"revision":        wf.Revision,
		"created_by_type": wf.CreatedByType,
		"created_by_ref":  wf.CreatedByRef,
		"manifest_id":     wf.ManifestID,
		"taxonomy":        parseTaxonomy(wf.Taxonomy),
		"group_ids":       uuidStrings(groupIDs),
		"created_at":      wf.CreatedAt.UTC().Format(time.RFC3339Nano),
		"updated_at":      wf.UpdatedAt.UTC().Format(time.RFC3339Nano),
	}
	if pk := projectionKeyFor(wf.CreatedByType, wf.CreatedByRef, "workflow", wf.ManifestID); pk != "" {
		row["projection_key"] = pk
	}
	return row
}

// buildFunctionDeregisteredData mirrors the trigger helper for functions.
// Functions live under a parent Module row; canonical id is derived from
// the parent module's `module_key` (first segment) plus the function
// row's `manifest_id`.
func buildWidgetRegisteredData(modulePrefix, moduleKey, moduleName, version string, widgets []*models.Widget) map[string]any {
	rows := make([]map[string]any, 0, len(widgets))
	for _, w := range widgets {
		var alertTypes []string
		if w.AlertTypes != "" {
			json.Unmarshal([]byte(w.AlertTypes), &alertTypes)
		}
		if alertTypes == nil {
			alertTypes = []string{}
		}
		moduleID := moduleIDFromCreatedByRef(w.CreatedByRef)
		row := map[string]any{
			"id":              w.ID.String(),
			"canonical_id":    canonicalIDFor(moduleID, "widget", w.ManifestID),
			"manifest_id":     w.ManifestID,
			"name":            w.Name,
			"description":     w.Description,
			"directory":       w.Directory,
			"entry":           w.Entry,
			"alert_types":     alertTypes,
			"settings_schema": w.SettingsSchema,
			"surfaces":        widgetSurfaces(w),
			"hosts_surface":   w.HostsSurface,
			"taxonomy":        widgetTaxonomy(w),
			"behavior_kinds":  widgetBehaviorKinds(w),
			"created_by_type": w.CreatedByType,
			"created_by_ref":  w.CreatedByRef,
		}
		if pk := projectionKeyFor(w.CreatedByType, w.CreatedByRef, "widget", w.ManifestID); pk != "" {
			row["projection_key"] = pk
		}
		rows = append(rows, row)
	}
	return map[string]any{
		"module_prefix": modulePrefix,
		"module_key":    moduleKey,
		"module_name":   moduleName,
		"version":       version,
		"widgets":       rows,
	}
}

func buildWidgetDeregisteredData(modulePrefix, moduleKey string, widgets []*models.Widget) map[string]any {
	rows := make([]map[string]any, 0, len(widgets))
	for _, w := range widgets {
		moduleID := moduleIDFromCreatedByRef(w.CreatedByRef)
		var alertTypes []string
		if w.AlertTypes != "" {
			json.Unmarshal([]byte(w.AlertTypes), &alertTypes)
		}
		if alertTypes == nil {
			alertTypes = []string{}
		}
		row := map[string]any{
			"id":              w.ID.String(),
			"canonical_id":    canonicalIDFor(moduleID, "widget", w.ManifestID),
			"manifest_id":     w.ManifestID,
			"name":            w.Name,
			"description":     w.Description,
			"directory":       w.Directory,
			"entry":           w.Entry,
			"alert_types":     alertTypes,
			"settings_schema": w.SettingsSchema,
			"surfaces":        widgetSurfaces(w),
			"hosts_surface":   w.HostsSurface,
			"taxonomy":        widgetTaxonomy(w),
			"behavior_kinds":  widgetBehaviorKinds(w),
			"created_by_ref":  w.CreatedByRef,
		}
		if pk := projectionKeyFor(w.CreatedByType, w.CreatedByRef, "widget", w.ManifestID); pk != "" {
			row["projection_key"] = pk
		}
		rows = append(rows, row)
	}
	return map[string]any{
		"module_prefix": modulePrefix,
		"module_key":    moduleKey,
		"widgets":       rows,
	}
}

func buildBackgroundTaskRegisteredData(modulePrefix, moduleKey, moduleName, version string, tasks []*models.BackgroundTask) map[string]any {
	moduleID := moduleIDFromCreatedByRef(moduleKey)
	rows := make([]map[string]any, 0, len(tasks))
	for _, t := range tasks {
		rows = append(rows, map[string]any{
			"id":             t.ID.String(),
			"canonical_id":   canonicalIDFor(moduleID, "background_task", t.ManifestID),
			"manifest_id":    t.ManifestID,
			"name":           t.Name,
			"description":    t.Description,
			"function":       t.Function,
			"schedule":       t.Schedule,
			"created_by_ref": t.CreatedByRef,
		})
	}
	return map[string]any{
		"module_prefix": modulePrefix,
		"module_key":    moduleKey,
		"module_name":   moduleName,
		"version":       version,
		"tasks":         rows,
	}
}

func buildBackgroundTaskDeregisteredData(modulePrefix, moduleKey string, tasks []*models.BackgroundTask) map[string]any {
	rows := make([]map[string]any, 0, len(tasks))
	for _, t := range tasks {
		rows = append(rows, map[string]any{
			"id":          t.ID.String(),
			"manifest_id": t.ManifestID,
			"name":        t.Name,
			"function":    t.Function,
			"schedule":    t.Schedule,
		})
	}
	return map[string]any{
		"module_prefix": modulePrefix,
		"module_key":    moduleKey,
		"tasks":         rows,
	}
}

func buildFunctionDeregisteredData(modulePrefix, moduleKey, moduleName, version string, functions []models.ModuleFunction) map[string]any {
	moduleID := moduleIDFromCreatedByRef(moduleKey)
	rows := make([]map[string]any, 0, len(functions))
	for _, f := range functions {
		row := map[string]any{
			"id":           f.ID.String(),
			"canonical_id": canonicalIDFor(moduleID, "function", f.ManifestID),
			"manifest_id":  f.ManifestID,
			"name":         f.Name,
			"file_name":    f.FileName,
			"entry_point":  f.EntryPoint,
			"runtime":      f.Runtime,
		}
		if moduleKey != "" && f.ManifestID != "" {
			row["projection_key"] = moduleKey + ":function:" + f.ManifestID
		}
		rows = append(rows, row)
	}
	return map[string]any{
		"module_prefix": modulePrefix,
		"module_key":    moduleKey,
		"module_name":   moduleName,
		"version":       version,
		"functions":     rows,
	}
}
