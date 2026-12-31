package repository

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/wolfymaster/woofx3/db/database"
	"github.com/wolfymaster/woofx3/db/database/models"
	"gorm.io/gorm"
)

// ModuleRepository's hand-written SQL is written once for Postgres and
// SQLite: tables are named without a schema, and timestamps are bound from
// now rather than read from the database's clock.
type ModuleRepository struct {
	db  *gorm.DB
	ids database.IDSource
	now func() time.Time
}

func NewModuleRepository(db *gorm.DB, ids database.IDSource, now func() time.Time) *ModuleRepository {
	if ids == nil || now == nil {
		panic("module repository: id source and clock are required")
	}
	return &ModuleRepository{db: db, ids: ids, now: now}
}

// WithDB returns the repository over db, typically a transaction.
func (r *ModuleRepository) WithDB(db *gorm.DB) *ModuleRepository {
	return &ModuleRepository{db: db, ids: r.ids, now: r.now}
}

// rowID is the id a hand-written INSERT binds: the caller's, or a new one
// from ids. Raw SQL does not run the create callback that assigns ids to
// gorm creates (database.RegisterIDAssignment).
func rowID(ids database.IDSource, id uuid.UUID) uuid.UUID {
	if id != uuid.Nil {
		return id
	}
	return ids.NewUUID()
}

func (r *ModuleRepository) Transaction(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return r.db.WithContext(ctx).Transaction(fn)
}

func (r *ModuleRepository) Create(ctx context.Context, m *models.Module) error {
	return r.db.WithContext(ctx).Create(m).Error
}

func (r *ModuleRepository) Update(ctx context.Context, m *models.Module) error {
	return r.db.WithContext(ctx).Save(m).Error
}

func (r *ModuleRepository) Delete(ctx context.Context, m *models.Module) error {
	return r.db.WithContext(ctx).Delete(m).Error
}

// installed reads the module rows of installed modules (see
// models.ModuleStateRemoved).
func (r *ModuleRepository) installed(ctx context.Context) *gorm.DB {
	return r.db.WithContext(ctx).Where("state <> ?", models.ModuleStateRemoved)
}

// GetRemoved returns the row an uninstalled module left to hold its instances,
// or nil.
func (r *ModuleRepository) GetRemoved(ctx context.Context, moduleID string) (*models.Module, error) {
	var mod models.Module
	err := r.db.WithContext(ctx).Where("module_id = ? AND state = ?", moduleID, models.ModuleStateRemoved).First(&mod).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &mod, nil
}

// Retire marks a module removed, keeping its row for its instances. Its name,
// key and claims are free for another module; its module_id is what it comes
// back under.
func (r *ModuleRepository) Retire(ctx context.Context, m *models.Module) error {
	m.Name = models.ModuleStateRemoved + ":" + m.ModuleID
	m.ModuleKey = m.Name
	m.State = models.ModuleStateRemoved
	m.EventNamespace = ""
	m.MarketplaceListingID, m.MarketplaceEdition, m.MarketplaceLicenseKeySealed = nil, nil, nil
	m.UploadResourceID = nil
	m.Functions = nil
	return r.Update(ctx, m)
}

func (r *ModuleRepository) GetByID(ctx context.Context, id uuid.UUID) (*models.Module, error) {
	var mod models.Module
	err := r.installed(ctx).Preload("Functions", func(db *gorm.DB) *gorm.DB { return db.Where("archived_at IS NULL") }).Where("id = ?", id).First(&mod).Error
	return &mod, err
}

func (r *ModuleRepository) GetByName(ctx context.Context, name string) (*models.Module, error) {
	var mod models.Module
	err := r.installed(ctx).Preload("Functions", func(db *gorm.DB) *gorm.DB { return db.Where("archived_at IS NULL") }).Where("module_id = ? OR name = ?", name, name).First(&mod).Error
	return &mod, err
}

// GetByDisplayName matches the name column only, unlike GetByName, which
// also matches module_id.
func (r *ModuleRepository) GetByDisplayName(ctx context.Context, name string) (*models.Module, error) {
	var mod models.Module
	err := r.installed(ctx).Preload("Functions", func(db *gorm.DB) *gorm.DB { return db.Where("archived_at IS NULL") }).Where("name = ?", name).First(&mod).Error
	return &mod, err
}

func (r *ModuleRepository) GetByModuleID(ctx context.Context, moduleID string) (*models.Module, error) {
	var mod models.Module
	err := r.installed(ctx).Preload("Functions", func(db *gorm.DB) *gorm.DB { return db.Where("archived_at IS NULL") }).Where("module_id = ?", moduleID).First(&mod).Error
	return &mod, err
}

// GetByEventNamespace returns the module that claims namespace, or
// gorm.ErrRecordNotFound.
func (r *ModuleRepository) GetByEventNamespace(ctx context.Context, namespace string) (*models.Module, error) {
	var mod models.Module
	err := r.installed(ctx).Where("event_namespace = ?", namespace).First(&mod).Error
	return &mod, err
}

func (r *ModuleRepository) GetByModuleKey(ctx context.Context, moduleKey string) (*models.Module, error) {
	var mod models.Module
	err := r.installed(ctx).Preload("Functions", func(db *gorm.DB) *gorm.DB { return db.Where("archived_at IS NULL") }).Where("module_key = ?", moduleKey).First(&mod).Error
	return &mod, err
}

func (r *ModuleRepository) GetAll(ctx context.Context) ([]*models.Module, error) {
	var modules []*models.Module
	err := r.installed(ctx).Preload("Functions", func(db *gorm.DB) *gorm.DB { return db.Where("archived_at IS NULL") }).Find(&modules).Error
	return modules, err
}

func (r *ModuleRepository) GetByState(ctx context.Context, state string) ([]*models.Module, error) {
	var modules []*models.Module
	err := r.db.WithContext(ctx).Preload("Functions", func(db *gorm.DB) *gorm.DB { return db.Where("archived_at IS NULL") }).Where("state = ?", state).Find(&modules).Error
	return modules, err
}

func (r *ModuleRepository) DeleteFunctionsByModuleID(ctx context.Context, moduleID uuid.UUID) error {
	return r.db.WithContext(ctx).Where("module_id = ?", moduleID).Delete(&models.ModuleFunction{}).Error
}

func (r *ModuleRepository) CreateFunctions(ctx context.Context, functions []models.ModuleFunction) error {
	if len(functions) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Create(&functions).Error
}

// ListActiveFunctionsByModuleID returns a module's non-archived
// functions — used to diff the previously installed set against a new
// manifest's functions on upgrade (see CreateModule's layer-2 path).
func (r *ModuleRepository) ListActiveFunctionsByModuleID(ctx context.Context, moduleID uuid.UUID) ([]models.ModuleFunction, error) {
	var functions []models.ModuleFunction
	err := r.db.WithContext(ctx).Where("module_id = ? AND archived_at IS NULL", moduleID).Find(&functions).Error
	return functions, err
}

// UpsertFunction creates or updates a function keyed on
// (module_id, manifest_id), scoped to the active row via the partial
// unique index added in migration 0029 — same pattern as
// UpsertTrigger/UpsertAction/UpsertWidget. A module upgrade that keeps a
// function's id updates the row in place (new file_key, same identity)
// instead of archiving-and-recreating it.
func (r *ModuleRepository) UpsertFunction(ctx context.Context, f *models.ModuleFunction) error {
	var result struct {
		ID uuid.UUID `gorm:"column:id"`
	}
	err := r.db.WithContext(ctx).Raw(`
		INSERT INTO functions (id, module_id, manifest_id, name, file_name, file_key, entry_point, runtime)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (module_id, manifest_id) WHERE archived_at IS NULL AND manifest_id <> '' DO UPDATE SET
			name = EXCLUDED.name,
			file_name = EXCLUDED.file_name,
			file_key = EXCLUDED.file_key,
			entry_point = EXCLUDED.entry_point,
			runtime = EXCLUDED.runtime
		RETURNING id
	`, rowID(r.ids, f.ID), f.ModuleID, f.ManifestID, f.Name, f.FileName, f.FileKey, f.EntryPoint, f.Runtime).Scan(&result).Error
	if err != nil {
		return err
	}
	f.ID = result.ID
	return nil
}

// ArchiveFunctionByManifestID soft-deletes a single function — used by
// the diff-based upgrade path when a function id present in the
// previously installed manifest is absent from the newly installed one.
// Keeps the row resolvable (a workflow step that invokes this function
// by canonical id keeps working) while excluding it from future
// resolution of *new* function references and from any catalog listing.
func (r *ModuleRepository) ArchiveFunctionByManifestID(ctx context.Context, moduleID uuid.UUID, manifestID string) error {
	return r.db.WithContext(ctx).Model(&models.ModuleFunction{}).Where(
		"module_id = ? AND manifest_id = ? AND archived_at IS NULL",
		moduleID, manifestID,
	).Update("archived_at", r.now().UTC()).Error
}

func (r *ModuleRepository) UpsertTrigger(ctx context.Context, t *models.Trigger) error {
	// GORM's .Scan(dest) treats a raw `*uuid.UUID` ([16]byte) as an array of
	// uint8 columns and fails with `converting driver.Value type string ...
	// to a uint8`. Scanning into a struct lets GORM bind by column name and
	// correctly invoke uuid.UUID's sql.Scanner.
	var result struct {
		ID uuid.UUID `gorm:"column:id"`
	}
	// Upsert keyed on (created_by_type, created_by_ref, manifest_id),
	// scoped to the active (non-archived) row via the partial unique
	// index added in migration 0029 — `manifest_id` is the stable
	// identifier; `name` is display-only and can drift between versions
	// without changing the resource identity. A conflict can only occur
	// against an active row, so this never resurrects an archived one;
	// archived rows and a fresh insert for the same manifest_id coexist
	// (see AddArchivedAtColumns).
	// A registrar that declares no shape may send "", which jsonb rejects;
	// "{}" is the column's own "declares nothing".
	emits := t.Emits
	if emits == "" {
		emits = "{}"
	}
	now := r.now().UTC()
	err := r.db.WithContext(ctx).Raw(`
		INSERT INTO triggers (id, taxonomy, name, description, event, config_schema, emits, sentence, category, resource_kind, internal, lookup, also_outside_app, icon, label, allow_variants, created_by_type, created_by_ref, manifest_id, transport, handler, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (created_by_type, created_by_ref, manifest_id) WHERE archived_at IS NULL DO UPDATE SET
			taxonomy = EXCLUDED.taxonomy,
			name = EXCLUDED.name,
			description = EXCLUDED.description,
			event = EXCLUDED.event,
			config_schema = EXCLUDED.config_schema,
			emits = EXCLUDED.emits,
			sentence = EXCLUDED.sentence,
			category = EXCLUDED.category,
			resource_kind = EXCLUDED.resource_kind,
			internal = EXCLUDED.internal,
			lookup = EXCLUDED.lookup,
			also_outside_app = EXCLUDED.also_outside_app,
			icon = EXCLUDED.icon,
			label = EXCLUDED.label,
			allow_variants = EXCLUDED.allow_variants,
			transport = EXCLUDED.transport,
			handler = EXCLUDED.handler,
			updated_at = EXCLUDED.updated_at
		RETURNING id
	`, rowID(r.ids, t.ID), t.Taxonomy, t.Name, t.Description, t.Event, t.ConfigSchema, emits, t.Sentence, t.Offer.Category, t.Offer.ResourceKind, t.Offer.Internal, t.Offer.Lookup, t.Offer.AlsoOutsideApp, t.Offer.Icon, t.Offer.Label, t.AllowVariants, t.CreatedByType, t.CreatedByRef, t.ManifestID, t.Transport, t.Handler, now, now).Scan(&result).Error
	if err != nil {
		return err
	}
	t.ID = result.ID
	return nil
}

// ListTriggers returns active (non-archived) triggers — this backs the
// UI's catalog / "create workflow" pickers, which should never surface a
// trigger a module upgrade has dropped. Existing workflows still resolve
// archived triggers directly via GetTriggerByModuleAndManifestID /
// GetTriggerByCanonicalId.
func (r *ModuleRepository) ListTriggers(ctx context.Context, createdByType, createdByRef string) ([]*models.Trigger, error) {
	var triggers []*models.Trigger
	q := r.db.WithContext(ctx).Where("archived_at IS NULL")
	if createdByType != "" {
		q = q.Where("created_by_type = ?", createdByType)
	}
	if createdByRef != "" {
		q = q.Where("created_by_ref = ?", createdByRef)
	}
	err := q.Find(&triggers).Error
	return triggers, err
}

// Returns the number of rows removed. The provenance guard below is
// deliberate -- a user module must not be able to delete SYSTEM rows by
// naming itself after one -- but that means a caller can ask to delete
// something and correctly have nothing happen. Reporting the count is what
// lets them tell that apart from success.
// normalizeProvenance defaults an unset created_by_type to MODULE.
//
// MODULE is every ordinary uninstall, so it stays the default and a caller
// that says nothing gets the safe behaviour. Removing an engine-owned
// namespace has to name SYSTEM explicitly -- the request should say what it
// does rather than carry a boolean that means "also delete things you did
// not ask about".
func normalizeProvenance(createdByType string) string {
	if strings.TrimSpace(createdByType) == "" {
		return "MODULE"
	}
	return strings.ToUpper(strings.TrimSpace(createdByType))
}

func (r *ModuleRepository) DeleteTriggersByModulePrefix(ctx context.Context, moduleID, createdByType string) (int64, error) {
	result := r.db.WithContext(ctx).Where(
		"created_by_type = ? AND created_by_ref = ?",
		normalizeProvenance(createdByType), moduleID,
	).Delete(&models.Trigger{})
	return result.RowsAffected, result.Error
}

// ArchiveTriggerByManifestID soft-deletes a single trigger — used by the
// diff-based upgrade path when a trigger id present in the previously
// installed manifest is absent from the newly installed one. Unlike a
// hard delete, this keeps the row resolvable by canonical id (any
// workflow that references it keeps working) while hiding it from
// ListTriggers. Only archives an active row — idempotent if called
// again for an already-archived id.
// It returns the row it archived, or nil when no active row matched, so the
// caller can announce exactly what went away.
func (r *ModuleRepository) ArchiveTriggerByManifestID(ctx context.Context, moduleID, manifestID string) (*models.Trigger, error) {
	var archived *models.Trigger
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var trigger models.Trigger
		err := tx.Where(
			"created_by_type = ? AND created_by_ref = ? AND manifest_id = ? AND archived_at IS NULL",
			"MODULE", moduleID, manifestID,
		).First(&trigger).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := tx.Model(&trigger).Update("archived_at", r.now().UTC()).Error; err != nil {
			return err
		}
		archived = &trigger
		return nil
	})
	if err != nil {
		return nil, err
	}
	return archived, nil
}

// ListTriggersByModulePrefix returns every trigger registered under the
// given stable manifest module id. Used to fetch the rows that
// `DeleteTriggersByModulePrefix` will remove so the caller can publish a
// deregistration event before the rows disappear.
func (r *ModuleRepository) ListTriggersByModulePrefix(ctx context.Context, moduleID, createdByType string) ([]*models.Trigger, error) {
	var triggers []*models.Trigger
	err := r.db.WithContext(ctx).Where(
		"created_by_type = ? AND created_by_ref = ?",
		normalizeProvenance(createdByType), moduleID,
	).Find(&triggers).Error
	return triggers, err
}

// GetTriggerByModuleAndManifestID resolves a canonical id
// (`{moduleID}:trigger:{manifestID}`) to its row. `created_by_ref` stores
// the bare stable manifest module id regardless of creator type (MODULE
// installs upsert in place across versions; non-MODULE rows — SYSTEM
// built-ins, future integrations — already used the bare id) so a single
// equality check resolves both.
//
// Prefers the active row, falling back to an archived one — a trigger a
// module upgrade dropped from its manifest is archived, not deleted
// (see migration 0029), so a workflow created against it keeps
// resolving. `ORDER BY (archived_at IS NULL) DESC` sorts the active row
// (if any) first; there is at most one active row per manifest_id at a
// time (the partial unique index enforces this), but an archived row for
// the same manifest_id can also exist if the resource was removed then
// later re-added.
//
// Returns gorm.ErrRecordNotFound if no match.
func (r *ModuleRepository) GetTriggerByModuleAndManifestID(ctx context.Context, moduleID, manifestID string) (*models.Trigger, error) {
	var trigger models.Trigger
	err := r.db.WithContext(ctx).Where(
		"manifest_id = ? AND created_by_ref = ?",
		manifestID, moduleID,
	).Order("(archived_at IS NULL) DESC").First(&trigger).Error
	if err != nil {
		return nil, err
	}
	return &trigger, nil
}

// GetActiveTriggerByModuleAndManifestID resolves a canonical id
// (`{moduleID}:trigger:{manifestID}`) to its active row only, unlike
// GetTriggerByModuleAndManifestID: an archived trigger is no longer
// registered by any installed module, so nothing will fire it.
//
// Returns gorm.ErrRecordNotFound if no active row matches.
func (r *ModuleRepository) GetActiveTriggerByModuleAndManifestID(ctx context.Context, moduleID, manifestID string) (*models.Trigger, error) {
	var trigger models.Trigger
	err := r.db.WithContext(ctx).Where(
		"manifest_id = ? AND created_by_ref = ? AND archived_at IS NULL",
		manifestID, moduleID,
	).First(&trigger).Error
	if err != nil {
		return nil, err
	}
	return &trigger, nil
}

func (r *ModuleRepository) UpsertAction(ctx context.Context, a *models.Action) error {
	// See UpsertTrigger: scan RETURNING id into a struct so GORM delegates
	// to uuid.UUID's sql.Scanner instead of treating the array as columns.
	var result struct {
		ID uuid.UUID `gorm:"column:id"`
	}
	// Upsert keyed on (created_by_type, created_by_ref, manifest_id) —
	// `manifest_id` is the stable identifier; `name` is display-only.
	// `type` defaults to "function" at the column level for older rows;
	// new rows pass it explicitly so built-in non-function actions
	// (alert, print) get the right handler name.
	if a.Type == "" {
		a.Type = "function"
	}
	// The column is NOT NULL jsonb, so an action that declares no outputs is
	// stored as the empty shape rather than an empty string.
	if a.Returns == "" {
		a.Returns = "{}"
	}
	now := r.now().UTC()
	err := r.db.WithContext(ctx).Raw(`
		INSERT INTO actions (id, name, description, call, params_schema, returns, sentence, category, resource_kind, internal, lookup, also_outside_app, icon, label, created_by_type, created_by_ref, manifest_id, type, taxonomy, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (created_by_type, created_by_ref, manifest_id) WHERE archived_at IS NULL DO UPDATE SET
			name = EXCLUDED.name,
			description = EXCLUDED.description,
			call = EXCLUDED.call,
			params_schema = EXCLUDED.params_schema,
			returns = EXCLUDED.returns,
			sentence = EXCLUDED.sentence,
			category = EXCLUDED.category,
			resource_kind = EXCLUDED.resource_kind,
			internal = EXCLUDED.internal,
			lookup = EXCLUDED.lookup,
			also_outside_app = EXCLUDED.also_outside_app,
			icon = EXCLUDED.icon,
			label = EXCLUDED.label,
			type = EXCLUDED.type,
			taxonomy = EXCLUDED.taxonomy,
			updated_at = EXCLUDED.updated_at
		RETURNING id
	`, rowID(r.ids, a.ID), a.Name, a.Description, a.Call, a.ParamsSchema, a.Returns, a.Sentence, a.Offer.Category, a.Offer.ResourceKind, a.Offer.Internal, a.Offer.Lookup, a.Offer.AlsoOutsideApp, a.Offer.Icon, a.Offer.Label, a.CreatedByType, a.CreatedByRef, a.ManifestID, a.Type, a.Taxonomy, now, now).Scan(&result).Error
	if err != nil {
		return err
	}
	a.ID = result.ID
	return nil
}

// ListActions returns active (non-archived) actions — see ListTriggers.
func (r *ModuleRepository) ListActions(ctx context.Context, createdByType, createdByRef string) ([]*models.Action, error) {
	var actions []*models.Action
	q := r.db.WithContext(ctx).Where("archived_at IS NULL")
	if createdByType != "" {
		q = q.Where("created_by_type = ?", createdByType)
	}
	if createdByRef != "" {
		q = q.Where("created_by_ref = ?", createdByRef)
	}
	err := q.Find(&actions).Error
	return actions, err
}

// Returns the number of rows removed. The provenance guard below is
// deliberate -- a user module must not be able to delete SYSTEM rows by
// naming itself after one -- but that means a caller can ask to delete
// something and correctly have nothing happen. Reporting the count is what
// lets them tell that apart from success.
func (r *ModuleRepository) DeleteActionsByModulePrefix(ctx context.Context, moduleID, createdByType string) (int64, error) {
	result := r.db.WithContext(ctx).Where(
		"created_by_type = ? AND created_by_ref = ?",
		normalizeProvenance(createdByType), moduleID,
	).Delete(&models.Action{})
	return result.RowsAffected, result.Error
}

// ArchiveActionByManifestID mirrors ArchiveTriggerByManifestID for actions.
func (r *ModuleRepository) ArchiveActionByManifestID(ctx context.Context, moduleID, manifestID string) error {
	return r.db.WithContext(ctx).Model(&models.Action{}).Where(
		"created_by_type = ? AND created_by_ref = ? AND manifest_id = ? AND archived_at IS NULL",
		"MODULE", moduleID, manifestID,
	).Update("archived_at", r.now().UTC()).Error
}

// ListActionsByModulePrefix mirrors ListTriggersByModulePrefix for the
// actions table. Used to capture rows for the deregistration event before
// they are removed.
func (r *ModuleRepository) ListActionsByModulePrefix(ctx context.Context, moduleID, createdByType string) ([]*models.Action, error) {
	var actions []*models.Action
	err := r.db.WithContext(ctx).Where(
		"created_by_type = ? AND created_by_ref = ?",
		normalizeProvenance(createdByType), moduleID,
	).Find(&actions).Error
	return actions, err
}

// GetActionByModuleAndManifestID mirrors the trigger helper for the
// actions table. See GetTriggerByModuleAndManifestID for why a single
// equality check on `created_by_ref` resolves both MODULE and non-MODULE
// rows, and for the active-first/archived-fallback ordering.
func (r *ModuleRepository) GetActionByModuleAndManifestID(ctx context.Context, moduleID, manifestID string) (*models.Action, error) {
	var action models.Action
	err := r.db.WithContext(ctx).Where(
		"manifest_id = ? AND created_by_ref = ?",
		manifestID, moduleID,
	).Order("(archived_at IS NULL) DESC").First(&action).Error
	if err != nil {
		return nil, err
	}
	return &action, nil
}

// Assets — mirror the Action helpers above. Identity comes from
// (created_by_type, created_by_ref, manifest_id), same as triggers
// and actions; module-installer registrations carry the stable manifest
// module id in `created_by_ref` so it stays identical across versions
// and upserts scope cleanly.

func (r *ModuleRepository) UpsertAsset(ctx context.Context, a *models.Asset) error {
	var result struct {
		ID uuid.UUID `gorm:"column:id"`
	}
	now := r.now().UTC()
	err := r.db.WithContext(ctx).Raw(`
		INSERT INTO assets (id, name, description, manifest_path, repository_key, kind, content_type, created_by_type, created_by_ref, manifest_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (created_by_type, created_by_ref, manifest_id) DO UPDATE SET
			name = EXCLUDED.name,
			description = EXCLUDED.description,
			manifest_path = EXCLUDED.manifest_path,
			repository_key = EXCLUDED.repository_key,
			kind = EXCLUDED.kind,
			content_type = EXCLUDED.content_type,
			updated_at = EXCLUDED.updated_at
		RETURNING id
	`, rowID(r.ids, a.ID), a.Name, a.Description, a.ManifestPath, a.RepositoryKey, a.Kind, a.ContentType,
		a.CreatedByType, a.CreatedByRef, a.ManifestID, now, now).Scan(&result).Error
	if err != nil {
		return err
	}
	a.ID = result.ID
	return nil
}

func (r *ModuleRepository) ListAssets(ctx context.Context, createdByType, createdByRef string) ([]*models.Asset, error) {
	var assets []*models.Asset
	q := r.db.WithContext(ctx)
	if createdByType != "" {
		q = q.Where("created_by_type = ?", createdByType)
	}
	if createdByRef != "" {
		q = q.Where("created_by_ref = ?", createdByRef)
	}
	err := q.Find(&assets).Error
	return assets, err
}

// ListAssetsByModulePrefix mirrors ListActionsByModulePrefix — used
// to capture rows for the deregistration event before they're deleted.
func (r *ModuleRepository) ListAssetsByModulePrefix(ctx context.Context, moduleID, createdByType string) ([]*models.Asset, error) {
	var assets []*models.Asset
	err := r.db.WithContext(ctx).Where(
		"created_by_type = ? AND created_by_ref = ?",
		normalizeProvenance(createdByType), moduleID,
	).Find(&assets).Error
	return assets, err
}

// Returns the number of rows removed. The provenance guard below is
// deliberate -- a user module must not be able to delete SYSTEM rows by
// naming itself after one -- but that means a caller can ask to delete
// something and correctly have nothing happen. Reporting the count is what
// lets them tell that apart from success.
func (r *ModuleRepository) DeleteAssetsByModulePrefix(ctx context.Context, moduleID, createdByType string) (int64, error) {
	result := r.db.WithContext(ctx).Where(
		"created_by_type = ? AND created_by_ref = ?",
		normalizeProvenance(createdByType), moduleID,
	).Delete(&models.Asset{})
	return result.RowsAffected, result.Error
}

// Note: assets have no selective per-manifest-id delete/archive path.
// Unlike triggers/actions/functions/widgets, nothing resolves an asset
// by canonical id at runtime, and a widget's baked-in
// `${woofx3_asset_url:...}` reference is already a concrete URL by the
// time it's stored — so an asset a module upgrade drops from its
// manifest is simply left alone: not archived, not deleted. Only a full
// module delete removes asset rows (DeleteAssetsByModulePrefix).

// Module Resources

func (r *ModuleRepository) CreateModuleResource(ctx context.Context, res *models.ModuleResource) error {
	return r.db.WithContext(ctx).Create(res).Error
}

// UpsertModuleResource creates or updates the ledger row for a
// (module, resource kind, manifest id) triple — the unique key added by
// migration 0028. `original_version` is intentionally left out of the
// UPDATE SET: it's set once, on first install, and never touched again,
// so the ledger always remembers which version first introduced a
// resource even as `current_version` tracks the latest.
func (r *ModuleRepository) UpsertModuleResource(ctx context.Context, res *models.ModuleResource) error {
	var result struct {
		ID uuid.UUID `gorm:"column:id"`
	}
	now := r.now().UTC()
	err := r.db.WithContext(ctx).Raw(`
		INSERT INTO module_resources (id, module_id, resource_type, resource_id, manifest_id, resource_name, original_version, current_version, installed_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (module_id, resource_type, manifest_id) DO UPDATE SET
			resource_id = EXCLUDED.resource_id,
			resource_name = EXCLUDED.resource_name,
			current_version = EXCLUDED.current_version,
			updated_at = EXCLUDED.updated_at
		RETURNING id
	`, rowID(r.ids, res.ID), res.ModuleID, res.ResourceType, res.ResourceID, res.ManifestID, res.ResourceName, res.OriginalVersion, res.CurrentVersion, now, now).Scan(&result).Error
	if err != nil {
		return err
	}
	res.ID = result.ID
	return nil
}

// DeleteModuleResourceByManifestID removes a single ledger row — the
// counterpart to the selective Delete*ByManifestID methods below, used
// when a resource present in a previously installed manifest is absent
// from the newly installed one.
func (r *ModuleRepository) DeleteModuleResourceByManifestID(ctx context.Context, moduleID uuid.UUID, resourceType, manifestID string) error {
	return r.db.WithContext(ctx).Where(
		"module_id = ? AND resource_type = ? AND manifest_id = ?",
		moduleID, resourceType, manifestID,
	).Delete(&models.ModuleResource{}).Error
}

func (r *ModuleRepository) ListModuleResources(ctx context.Context, moduleID uuid.UUID, resourceType string) ([]*models.ModuleResource, error) {
	var resources []*models.ModuleResource
	q := r.db.WithContext(ctx).Where("module_id = ?", moduleID)
	if resourceType != "" {
		q = q.Where("resource_type = ?", resourceType)
	}
	err := q.Find(&resources).Error
	return resources, err
}

func (r *ModuleRepository) DeleteModuleResources(ctx context.Context, moduleID uuid.UUID) error {
	return r.db.WithContext(ctx).Where("module_id = ?", moduleID).Delete(&models.ModuleResource{}).Error
}

// Widgets — mirror the Asset helpers above. Identity comes from
// (created_by_type, created_by_ref, manifest_id), same as triggers,
// actions, and assets.

func (r *ModuleRepository) UpsertWidget(ctx context.Context, w *models.Widget) error {
	var result struct {
		ID uuid.UUID `gorm:"column:id"`
	}
	now := r.now().UTC()
	err := r.db.WithContext(ctx).Raw(`
		INSERT INTO widgets (id, name, description, directory, entry, alert_types, settings_schema, surfaces, hosts_surface, taxonomy, behavior_kinds, created_by_type, created_by_ref, manifest_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (created_by_type, created_by_ref, manifest_id) WHERE archived_at IS NULL DO UPDATE SET
			name = EXCLUDED.name,
			description = EXCLUDED.description,
			directory = EXCLUDED.directory,
			entry = EXCLUDED.entry,
			alert_types = EXCLUDED.alert_types,
			settings_schema = EXCLUDED.settings_schema,
			surfaces = EXCLUDED.surfaces,
			hosts_surface = EXCLUDED.hosts_surface,
			taxonomy = EXCLUDED.taxonomy,
			behavior_kinds = EXCLUDED.behavior_kinds,
			updated_at = EXCLUDED.updated_at
		RETURNING id
	`, rowID(r.ids, w.ID), w.Name, w.Description, w.Directory, w.Entry, w.AlertTypes, w.SettingsSchema, w.Surfaces, w.HostsSurface, w.Taxonomy, w.BehaviorKinds, w.CreatedByType, w.CreatedByRef, w.ManifestID, now, now).Scan(&result).Error
	if err != nil {
		return err
	}
	w.ID = result.ID
	return nil
}

// ListWidgets returns active (non-archived) widgets — see ListTriggers.
func (r *ModuleRepository) ListWidgets(ctx context.Context, createdByType, createdByRef string) ([]*models.Widget, error) {
	var widgets []*models.Widget
	q := r.db.WithContext(ctx).Where("archived_at IS NULL")
	if createdByType != "" {
		q = q.Where("created_by_type = ?", createdByType)
	}
	if createdByRef != "" {
		q = q.Where("created_by_ref = ?", createdByRef)
	}
	err := q.Find(&widgets).Error
	return widgets, err
}

// ListWidgetsByModulePrefix mirrors ListAssetsByModulePrefix — used
// to capture rows for the deregistration event before they're deleted.
func (r *ModuleRepository) ListWidgetsByModulePrefix(ctx context.Context, moduleID, createdByType string) ([]*models.Widget, error) {
	var widgets []*models.Widget
	err := r.db.WithContext(ctx).Where(
		"created_by_type = ? AND created_by_ref = ?",
		normalizeProvenance(createdByType), moduleID,
	).Find(&widgets).Error
	return widgets, err
}

// GetWidgetByModuleAndManifestID mirrors the trigger helper for widgets.
// See GetTriggerByModuleAndManifestID for why a single equality check on
// `created_by_ref` resolves both MODULE and non-MODULE rows, and for the
// active-first/archived-fallback ordering.
func (r *ModuleRepository) GetWidgetByModuleAndManifestID(ctx context.Context, moduleID, manifestID string) (*models.Widget, error) {
	var widget models.Widget
	err := r.db.WithContext(ctx).Where(
		"manifest_id = ? AND created_by_ref = ?",
		manifestID, moduleID,
	).Order("(archived_at IS NULL) DESC").First(&widget).Error
	if err != nil {
		return nil, err
	}
	return &widget, nil
}

// Returns the number of rows removed. The provenance guard below is
// deliberate -- a user module must not be able to delete SYSTEM rows by
// naming itself after one -- but that means a caller can ask to delete
// something and correctly have nothing happen. Reporting the count is what
// lets them tell that apart from success.
func (r *ModuleRepository) DeleteWidgetsByModulePrefix(ctx context.Context, moduleID, createdByType string) (int64, error) {
	result := r.db.WithContext(ctx).Where(
		"created_by_type = ? AND created_by_ref = ?",
		normalizeProvenance(createdByType), moduleID,
	).Delete(&models.Widget{})
	return result.RowsAffected, result.Error
}

// ArchiveWidgetByManifestID mirrors ArchiveTriggerByManifestID for widgets.
func (r *ModuleRepository) ArchiveWidgetByManifestID(ctx context.Context, moduleID, manifestID string) error {
	return r.db.WithContext(ctx).Model(&models.Widget{}).Where(
		"created_by_type = ? AND created_by_ref = ? AND manifest_id = ? AND archived_at IS NULL",
		"MODULE", moduleID, manifestID,
	).Update("archived_at", r.now().UTC()).Error
}

func (r *ModuleRepository) UpsertBackgroundTask(ctx context.Context, t *models.BackgroundTask) error {
	var result struct {
		ID uuid.UUID `gorm:"column:id"`
	}
	now := r.now().UTC()
	err := r.db.WithContext(ctx).Raw(`
		INSERT INTO background_tasks (id, name, description, function, schedule, created_by_type, created_by_ref, manifest_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (created_by_type, created_by_ref, manifest_id) DO UPDATE SET
			name = EXCLUDED.name,
			description = EXCLUDED.description,
			function = EXCLUDED.function,
			schedule = EXCLUDED.schedule,
			updated_at = EXCLUDED.updated_at
		RETURNING id
	`, rowID(r.ids, t.ID), t.Name, t.Description, t.Function, t.Schedule, t.CreatedByType, t.CreatedByRef, t.ManifestID, now, now).Scan(&result).Error
	if err != nil {
		return err
	}
	t.ID = result.ID
	return nil
}

func (r *ModuleRepository) ListBackgroundTasks(ctx context.Context, createdByType, createdByRef string) ([]*models.BackgroundTask, error) {
	var tasks []*models.BackgroundTask
	q := r.db.WithContext(ctx)
	if createdByType != "" {
		q = q.Where("created_by_type = ?", createdByType)
	}
	if createdByRef != "" {
		q = q.Where("created_by_ref = ?", createdByRef)
	}
	err := q.Find(&tasks).Error
	return tasks, err
}

func (r *ModuleRepository) ListBackgroundTasksByModulePrefix(ctx context.Context, moduleID, createdByType string) ([]*models.BackgroundTask, error) {
	var tasks []*models.BackgroundTask
	err := r.db.WithContext(ctx).Where(
		"created_by_type = ? AND created_by_ref = ?",
		normalizeProvenance(createdByType), moduleID,
	).Find(&tasks).Error
	return tasks, err
}

// Returns the number of rows removed. The provenance guard below is
// deliberate -- a user module must not be able to delete SYSTEM rows by
// naming itself after one -- but that means a caller can ask to delete
// something and correctly have nothing happen. Reporting the count is what
// lets them tell that apart from success.
func (r *ModuleRepository) DeleteBackgroundTasksByModulePrefix(ctx context.Context, moduleID, createdByType string) (int64, error) {
	result := r.db.WithContext(ctx).Where(
		"created_by_type = ? AND created_by_ref = ?",
		normalizeProvenance(createdByType), moduleID,
	).Delete(&models.BackgroundTask{})
	return result.RowsAffected, result.Error
}

// DeleteBackgroundTaskByManifestID mirrors DeleteTriggerByManifestID for
// background tasks.
func (r *ModuleRepository) DeleteBackgroundTaskByManifestID(ctx context.Context, moduleID, manifestID string) error {
	return r.db.WithContext(ctx).Where(
		"created_by_type = ? AND created_by_ref = ? AND manifest_id = ?",
		"MODULE", moduleID, manifestID,
	).Delete(&models.BackgroundTask{}).Error
}

func (r *ModuleRepository) UpdateModuleResourceVersion(ctx context.Context, id uuid.UUID, version string) (*models.ModuleResource, error) {
	var res models.ModuleResource
	if err := r.db.WithContext(ctx).First(&res, "id = ?", id).Error; err != nil {
		return nil, err
	}
	res.CurrentVersion = version
	if err := r.db.WithContext(ctx).Save(&res).Error; err != nil {
		return nil, err
	}
	return &res, nil
}
