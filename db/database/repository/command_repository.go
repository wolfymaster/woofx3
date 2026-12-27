package repository

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/wolfymaster/woofx3/db/database/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrCommandLinkChanged is returned when a command's workflow link is not the
// one the caller read: another writer linked or unlinked it in between.
var ErrCommandLinkChanged = errors.New("the command's workflow link changed while it was being written")

// CommandRepository represents the db functions for Commands
type CommandRepository struct {
	db *gorm.DB
}

// NewCommandRepository returns a new instance of CommandRepository
func NewCommandRepository(db *gorm.DB) *CommandRepository {
	return &CommandRepository{db: db}
}

// Create creates a new Command
func (r *CommandRepository) Create(ctx context.Context, cmd *models.Command) error {
	return r.db.WithContext(ctx).Create(cmd).Error
}

// Update updates a Command
func (r *CommandRepository) Update(ctx context.Context, cmd *models.Command) error {
	return r.db.WithContext(ctx).Save(cmd).Error
}

// Delete deletes a Command
func (r *CommandRepository) Delete(ctx context.Context, cmd *models.Command) error {
	return r.db.WithContext(ctx).Delete(cmd).Error
}

// WithDB returns a repository that runs on `db`, typically a transaction.
func (r *CommandRepository) WithDB(db *gorm.DB) *CommandRepository {
	return &CommandRepository{db: db}
}

// LockByID reads a Command by ID and, on postgres, locks its row until the
// transaction the repository runs on ends, so two writers of one command take
// turns. SQLite has a single writer and needs no lock.
func (r *CommandRepository) LockByID(ctx context.Context, id uuid.UUID) (*models.Command, error) {
	var cmd models.Command
	err := r.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).First(&cmd).Error
	return &cmd, err
}

// LinkWorkflow links the command with id to workflowID, provided it links to
// no workflow yet. ErrCommandLinkChanged when it already does.
func (r *CommandRepository) LinkWorkflow(ctx context.Context, id, workflowID uuid.UUID) error {
	result := r.db.WithContext(ctx).Model(&models.Command{}).
		Where("id = ? AND workflow_id IS NULL", id).
		Update("workflow_id", workflowID)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrCommandLinkChanged
	}
	return nil
}

// UnlinkWorkflow clears the command's link to workflowID. ErrCommandLinkChanged
// when it links to some other workflow, or to none.
func (r *CommandRepository) UnlinkWorkflow(ctx context.Context, id, workflowID uuid.UUID) error {
	result := r.db.WithContext(ctx).Model(&models.Command{}).
		Where("id = ? AND workflow_id = ?", id, workflowID).
		Update("workflow_id", nil)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrCommandLinkChanged
	}
	return nil
}

// SetWorkflowError records why the command's actions could not become a
// workflow; "" clears it.
func (r *CommandRepository) SetWorkflowError(ctx context.Context, id uuid.UUID, reason string) error {
	return r.db.WithContext(ctx).Model(&models.Command{}).Where("id = ?", id).Update("workflow_error", reason).Error
}

// GetByWorkflowID retrieves the Command linked to a workflow, or
// gorm.ErrRecordNotFound when no command runs it.
func (r *CommandRepository) GetByWorkflowID(ctx context.Context, workflowID uuid.UUID) (*models.Command, error) {
	var cmd models.Command
	err := r.db.WithContext(ctx).Where("workflow_id = ?", workflowID).First(&cmd).Error
	return &cmd, err
}

// GetByID retrieves a Command by ID
func (r *CommandRepository) GetByID(ctx context.Context, id uuid.UUID) (*models.Command, error) {
	var cmd models.Command
	err := r.db.WithContext(ctx).Where("id = ?", id).First(&cmd).Error
	return &cmd, err
}

// GetByCommand retrieves a Command by its name.
// Of several, it is the oldest: the one the connectors chat dispatcher runs.
func (r *CommandRepository) GetByCommand(ctx context.Context, command string) (*models.Command, error) {
	var cmd models.Command
	err := r.db.WithContext(ctx).Where("command = ?", command).Order("created_at, id").Take(&cmd).Error
	return &cmd, err
}

// GetByManifestID retrieves the command a module declares under a manifest id,
// whatever the command is called now.
func (r *CommandRepository) GetByManifestID(ctx context.Context, createdByType, createdByRef, manifestID string) (*models.Command, error) {
	var cmd models.Command
	err := r.db.WithContext(ctx).
		Where("created_by_type = ? AND created_by_ref = ? AND manifest_id = ?", createdByType, createdByRef, manifestID).
		First(&cmd).Error
	return &cmd, err
}

// SetManifestID records the manifest id of a command registered without one.
func (r *CommandRepository) SetManifestID(ctx context.Context, id uuid.UUID, manifestID string) error {
	return r.db.WithContext(ctx).Model(&models.Command{}).
		Where("id = ? AND manifest_id = ''", id).
		Update("manifest_id", manifestID).Error
}

// GetByOrigin retrieves the command a given creator registered under a name,
// among those with no manifest id.
func (r *CommandRepository) GetByOrigin(ctx context.Context, createdByType, createdByRef, command string) (*models.Command, error) {
	var cmd models.Command
	err := r.db.WithContext(ctx).
		Where("created_by_type = ? AND created_by_ref = ? AND command = ? AND manifest_id = ''", createdByType, createdByRef, command).
		First(&cmd).Error
	return &cmd, err
}

// Transaction runs fn in one database transaction, committing when it
// returns nil.
func (r *CommandRepository) Transaction(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return r.db.WithContext(ctx).Transaction(fn)
}

// DB is the connection the repository reads through, for a read that spans
// commands and the rows they link to.
func (r *CommandRepository) DB(ctx context.Context) *gorm.DB {
	return r.db.WithContext(ctx)
}

// GetUnlinked retrieves every Command that links to no workflow.
func (r *CommandRepository) GetUnlinked(ctx context.Context) ([]*models.Command, error) {
	var cmds []*models.Command
	err := r.db.WithContext(ctx).Where("workflow_id IS NULL").Find(&cmds).Error
	return cmds, err
}

// List retrieves the enabled commands, or all of them.
func (r *CommandRepository) List(ctx context.Context, includeDisabled bool) ([]*models.Command, error) {
	var cmds []*models.Command
	q := r.db.WithContext(ctx)
	if !includeDisabled {
		q = q.Where("enabled = ?", true)
	}
	err := q.Find(&cmds).Error
	return cmds, err
}
