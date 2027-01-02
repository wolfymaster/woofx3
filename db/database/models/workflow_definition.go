package models

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type WorkflowDefinition struct {
	ID      uuid.UUID `gorm:"type:uuid;default:uuid_generate_v4();primaryKey"`
	Name    string    `gorm:"type:varchar(255);not null"`
	Steps   string    `gorm:"type:jsonb"`
	Trigger string    `gorm:"type:jsonb"`

	// Origin metadata. CreatedByType is "USER" for UI-authored workflows
	// and "MODULE" for workflows registered by barkloader during a module
	// install. CreatedByRef is the stable manifest module id (e.g.
	// `twitch_platform`) for MODULE rows — not the composite
	// `{moduleId}:{version}:{hash}` key, so the row upserts in place
	// across versions instead of duplicating; empty for USER rows.
	// ManifestID is the manifest-local id (e.g. `follow-workflow`) for
	// MODULE rows; empty for USER rows. Together with CreatedByRef this
	// is what the engine derives a UI projectionKey from
	// (`{CreatedByRef}:workflow:{ManifestID}`).
	CreatedByType string `gorm:"column:created_by_type;type:text;not null;default:'USER'"`
	CreatedByRef  string `gorm:"column:created_by_ref;type:text;not null;default:''"`
	ManifestID    string `gorm:"column:manifest_id;type:text;not null;default:''"`

	// ModuleContent is the module's own version of this workflow, as written by
	// services.workflowContent; "" for USER rows and for a MODULE row whose
	// module version is not known. The row differs from it once the streamer
	// edits the workflow, and an upgrade then moves only this.
	ModuleContent string `gorm:"column:module_content;type:text;not null;default:''"`

	// KeptFrom lists the module workflows this one stands in for, a JSON array
	// of services.keptItem, or "". Installing one of those modules again uses
	// this workflow instead of adding the module's.
	KeptFrom string `gorm:"column:kept_from;type:text;not null;default:''"`

	// WaitingFor lists the removed modules this workflow cannot run without, a
	// JSON array of services.waitingModule, or "". It is off while that is not
	// empty, whatever Enabled says, so Enabled is what it goes back to.
	WaitingFor string `gorm:"column:waiting_for;type:text;not null;default:''"`

	// Taxonomy is a JSON-encoded string array of open, dotted hierarchical
	// classification terms (e.g. `["platform.twitch.chat"]`). Auto-populated
	// for MODULE-owned workflows from the manifest; settable directly for
	// USER-authored workflows. See models.Trigger.Taxonomy.
	Taxonomy string `gorm:"column:taxonomy;type:jsonb;not null;default:'[]'"`

	// Enabled flips on/off whether the workflow runtime
	// (`workflow/manager.go`, `workflow/reconcile.go`) considers this row
	// a candidate to subscribe / execute. `false` at create time for a
	// workflow someone is authoring; a module's bundled workflow is created
	// enabled so the module works on install. The UI's `setWorkflowEnabled`
	// action is the canonical toggle, and a module upgrade never changes it.
	Enabled bool `gorm:"column:enabled;not null;default:false;index:idx_workflow_definitions_enabled"`

	// Revision counts changes to Steps and Trigger, so a save made from an older
	// copy can be refused. Switching a workflow on or off leaves it alone: an
	// editor's copy of the steps is still current after that.
	Revision int32 `gorm:"column:revision;not null;default:1"`

	// PreGroupEnabled is the Enabled value to restore once no workflow group
	// that is on contains this workflow, and nil while none does. The group
	// that first takes the workflow from no group on to one sets it, and only
	// the last one to let go clears it, so a later group never saves a state
	// an earlier one forced. Invariant: non-nil iff some group that is on
	// contains the workflow.
	PreGroupEnabled *bool `gorm:"column:pre_group_enabled"`

	// Managed by gorm: set on insert, and `UpdatedAt` on every write.
	// WorkflowRepository.Upsert writes raw SQL and sets both itself.
	CreatedAt time.Time
	UpdatedAt time.Time
}

// On reports whether the workflow runs: switched on, and waiting for no module.
func (wd *WorkflowDefinition) On() bool {
	return wd.Enabled && wd.WaitingFor == ""
}

func (WorkflowDefinition) TableName() string {
	return "workflow_definitions"
}

// CRUD Operations
func (wd *WorkflowDefinition) Create(db *gorm.DB) error {
	return db.Create(wd).Error
}

func (wd *WorkflowDefinition) Update(db *gorm.DB) error {
	return db.Save(wd).Error
}

// ErrWorkflowRevisionStale reports a write that lost to one made since the row was read.
var ErrWorkflowRevisionStale = errors.New("workflow changed since it was read")

// UpdateAtRevision writes the row only if it is still at baseRevision, in one
// statement so two writers can't both pass the check.
func (wd *WorkflowDefinition) UpdateAtRevision(db *gorm.DB, baseRevision int32) error {
	now := db.NowFunc()
	result := db.Model(&WorkflowDefinition{}).
		Where("id = ? AND revision = ?", wd.ID, baseRevision).
		Updates(map[string]any{
			"name":        wd.Name,
			"steps":       wd.Steps,
			"trigger":     wd.Trigger,
			"enabled":     wd.Enabled,
			"revision":    wd.Revision,
			"kept_from":   wd.KeptFrom,
			"waiting_for": wd.WaitingFor,
			"updated_at":  now,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrWorkflowRevisionStale
	}
	wd.UpdatedAt = now
	return nil
}

func (wd *WorkflowDefinition) Delete(db *gorm.DB) error {
	return db.Delete(wd).Error
}

func GetWorkflowDefinitionByID(db *gorm.DB, id uuid.UUID) (*WorkflowDefinition, error) {
	var workflow WorkflowDefinition
	err := db.First(&workflow, "id = ?", id).Error
	return &workflow, err
}

func GetWorkflowDefinitionByName(db *gorm.DB, name string) (*WorkflowDefinition, error) {
	var workflow WorkflowDefinition
	err := db.Where("name = ?", name).First(&workflow).Error
	return &workflow, err
}
