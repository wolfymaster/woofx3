package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/wolfymaster/woofx3/db/database"
	"github.com/wolfymaster/woofx3/db/database/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// WorkflowRepository represents the db functions for Workflows
type WorkflowRepository struct {
	db  *gorm.DB
	ids database.IDSource
}

// NewWorkflowRepository returns a new instance of WorkflowRepository
func NewWorkflowRepository(db *gorm.DB, ids database.IDSource) *WorkflowRepository {
	if ids == nil {
		panic("workflow repository: id source is required")
	}
	return &WorkflowRepository{db: db, ids: ids}
}

// WithDB returns the repository running on db, for use inside a transaction.
func (r *WorkflowRepository) WithDB(db *gorm.DB) *WorkflowRepository {
	return &WorkflowRepository{db: db, ids: r.ids}
}

// Create creates a new WorkflowDefinition
func (r *WorkflowRepository) Create(ctx context.Context, wf *models.WorkflowDefinition) error {
	return r.db.WithContext(ctx).Create(wf).Error
}

// Upsert creates or updates a MODULE-owned WorkflowDefinition keyed on
// (created_by_type, created_by_ref, manifest_id) — the partial unique
// index added by migration 0026 (only covers rows with a non-empty
// manifest_id, i.e. module-installed workflows). Mirrors
// ModuleRepository.UpsertTrigger: a module upgrade that keeps the same
// workflow id updates the existing row in place instead of inserting a
// duplicate.
//
// `enabled` is deliberately excluded from the UPDATE SET. It's a runtime
// toggle the user controls via setWorkflowEnabled, not manifest content,
// and must survive a module upgrade unchanged — resetting it would
// silently turn off a live workflow on every reinstall. The stored value is
// read back into `wf` so the caller reports and publishes the state the row
// actually has, not the one the install asked for.
//
// Raw SQL bypasses gorm's timestamp handling, so the statement sets
// `created_at` on insert and moves `updated_at` on every write itself, with
// gorm's clock, and reads both back the same way as `enabled`.
//
// Only call this for rows with a non-empty ManifestID (MODULE-owned
// workflows). USER-authored workflows (ManifestID == "") should go
// through Create — they're excluded from the partial unique index by
// design, since two independently-authored USER workflows should never
// collide.
func (r *WorkflowRepository) Upsert(ctx context.Context, wf *models.WorkflowDefinition) error {
	var result struct {
		ID        uuid.UUID `gorm:"column:id"`
		Enabled   bool      `gorm:"column:enabled"`
		Revision  int32     `gorm:"column:revision"`
		CreatedAt time.Time `gorm:"column:created_at"`
		UpdatedAt time.Time `gorm:"column:updated_at"`
	}
	now := r.db.WithContext(ctx).NowFunc()
	err := r.db.WithContext(ctx).Raw(`
		INSERT INTO workflow_definitions (id, name, steps, trigger, created_by_type, created_by_ref, manifest_id, taxonomy, module_content, enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (created_by_type, created_by_ref, manifest_id) WHERE manifest_id <> '' DO UPDATE SET
			name = EXCLUDED.name,
			steps = EXCLUDED.steps,
			trigger = EXCLUDED.trigger,
			taxonomy = EXCLUDED.taxonomy,
			module_content = EXCLUDED.module_content,
			revision = workflow_definitions.revision + 1,
			updated_at = EXCLUDED.updated_at
		RETURNING id, enabled, revision, created_at, updated_at
	`, rowID(r.ids, wf.ID), wf.Name, wf.Steps, wf.Trigger, wf.CreatedByType, wf.CreatedByRef, wf.ManifestID, wf.Taxonomy, wf.ModuleContent, wf.Enabled,
		now, now).Scan(&result).Error
	if err != nil {
		return err
	}
	wf.ID = result.ID
	wf.Enabled = result.Enabled
	wf.Revision = result.Revision
	wf.CreatedAt = result.CreatedAt
	wf.UpdatedAt = result.UpdatedAt
	return nil
}

// LockModuleWorkflow reads the workflow a module registered under manifestID,
// locked until the transaction ends, or nil when there is none.
func (r *WorkflowRepository) LockModuleWorkflow(ctx context.Context, moduleID, manifestID string) (*models.WorkflowDefinition, error) {
	var wf models.WorkflowDefinition
	err := r.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("created_by_type = 'MODULE' AND created_by_ref = ? AND manifest_id = ?", moduleID, manifestID).
		First(&wf).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &wf, nil
}

// SetModuleContent records the module's own version of a workflow and leaves
// what the workflow does alone.
func (r *WorkflowRepository) SetModuleContent(ctx context.Context, wf *models.WorkflowDefinition, content string) error {
	wf.ModuleContent = content
	res := r.db.WithContext(ctx).Model(&models.WorkflowDefinition{}).
		Where("id = ?", wf.ID).
		UpdateColumn("module_content", content)
	if res.Error == nil && res.RowsAffected != 1 {
		return fmt.Errorf("record the module's version of workflow %s: %d rows matched", wf.ID, res.RowsAffected)
	}
	return res.Error
}

// Update updates a WorkflowDefinition
func (r *WorkflowRepository) Update(ctx context.Context, wf *models.WorkflowDefinition) error {
	return r.db.WithContext(ctx).Save(wf).Error
}

// GetByID retrieves a WorkflowDefinition by ID
func (r *WorkflowRepository) GetByID(ctx context.Context, id uuid.UUID) (*models.WorkflowDefinition, error) {
	var wf models.WorkflowDefinition
	err := r.db.WithContext(ctx).Where("id = ?", id).First(&wf).Error
	return &wf, err
}

// GetByEnabled retrieves the WorkflowDefinitions that run (see
// WorkflowDefinition.On), or those that do not. Backed by the `idx_workflow_definitions_enabled` index.
func (r *WorkflowRepository) GetByEnabled(ctx context.Context, enabled bool) ([]*models.WorkflowDefinition, error) {
	var wfs []*models.WorkflowDefinition
	query := r.db.WithContext(ctx).Where("enabled = ? AND waiting_for = ''", true)
	if !enabled {
		query = r.db.WithContext(ctx).Where("enabled = ? OR waiting_for <> ''", false)
	}
	err := query.Find(&wfs).Error
	return wfs, err
}

// GetAll retrieves all WorkflowDefinitions
func (r *WorkflowRepository) GetAll(ctx context.Context) ([]*models.WorkflowDefinition, error) {
	var wfs []*models.WorkflowDefinition
	err := r.db.WithContext(ctx).Find(&wfs).Error
	return wfs, err
}

// GetByName retrieves a WorkflowDefinition by name
func (r *WorkflowRepository) GetByName(ctx context.Context, name string) (*models.WorkflowDefinition, error) {
	var wf models.WorkflowDefinition
	err := r.db.WithContext(ctx).Where("name = ?", name).First(&wf).Error
	return &wf, err
}

// PruneSettledRuns deletes workflow runs that settled (completed, failed or
// cancelled) before `before`, with their recorded steps, `batchSize` runs per
// transaction, and returns how many runs it deleted. A run still pending or
// running is kept however old it is.
//
// The steps are deleted explicitly rather than left to the foreign key's
// cascade, which SQLite applies only on a connection that enabled it.
func (r *WorkflowRepository) PruneSettledRuns(ctx context.Context, before time.Time, batchSize int) (int64, error) {
	if batchSize < 1 {
		return 0, fmt.Errorf("prune batch size must be at least 1, got %d", batchSize)
	}
	settled := models.TerminalWorkflowStatuses()
	var total int64
	for {
		var deleted int64
		err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			ids := []uuid.UUID{}
			if err := tx.Model(&models.WorkflowExecution{}).
				Where("status IN ? AND COALESCE(completed_at, updated_at) < ?", settled, before.UTC()).
				Limit(batchSize).
				Pluck("id", &ids).Error; err != nil {
				return err
			}
			if len(ids) == 0 {
				return nil
			}
			if err := tx.Exec(`DELETE FROM workflow_execution_steps WHERE execution_id IN ?`, ids).Error; err != nil {
				return err
			}
			result := tx.Exec(`DELETE FROM workflow_executions WHERE id IN ? AND status IN ?`, ids, settled)
			if result.Error != nil {
				return result.Error
			}
			deleted = result.RowsAffected
			return nil
		})
		if err != nil {
			return total, err
		}
		total += deleted
		if deleted < int64(batchSize) {
			return total, nil
		}
	}
}
