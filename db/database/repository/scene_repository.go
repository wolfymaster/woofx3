package repository

import (
	"context"

	"github.com/google/uuid"
	"github.com/wolfymaster/woofx3/db/database/models"
	"gorm.io/gorm"
)

// SceneRepository wraps gorm.DB with Scene-specific helpers. Mirrors
// the workflow / setting repositories — keep additions thin and
// composable so the service layer owns business rules.
type SceneRepository struct {
	db *gorm.DB
}

func NewSceneRepository(db *gorm.DB) *SceneRepository {
	return &SceneRepository{db: db}
}

func (r *SceneRepository) Create(ctx context.Context, s *models.Scene) error {
	return r.db.WithContext(ctx).Create(s).Error
}

func (r *SceneRepository) Update(ctx context.Context, s *models.Scene) error {
	return r.db.WithContext(ctx).Save(s).Error
}

// UpdateColumns writes only the given columns of one scene in a single
// statement. A nil value stores NULL.
func (r *SceneRepository) UpdateColumns(ctx context.Context, id uuid.UUID, columns map[string]any) error {
	return r.db.WithContext(ctx).Model(&models.Scene{}).Where("id = ?", id).Updates(columns).Error
}

func (r *SceneRepository) Delete(ctx context.Context, s *models.Scene) error {
	return r.db.WithContext(ctx).Delete(s).Error
}

func (r *SceneRepository) GetByID(ctx context.Context, id uuid.UUID) (*models.Scene, error) {
	var s models.Scene
	err := r.db.WithContext(ctx).Where("id = ?", id).First(&s).Error
	return &s, err
}

// ListByKind returns every row of one kind (`models.SceneKind*`).
func (r *SceneRepository) ListByKind(ctx context.Context, kind string) ([]*models.Scene, error) {
	var scenes []*models.Scene
	err := r.db.WithContext(ctx).Where("kind = ?", kind).Find(&scenes).Error
	return scenes, err
}

// GetByKindAndName resolves a row by its name within its kind, backed by the
// unique index `idx_scenes_kind_name`.
func (r *SceneRepository) GetByKindAndName(ctx context.Context, kind, name string) (*models.Scene, error) {
	var s models.Scene
	err := r.db.WithContext(ctx).Where("kind = ? AND name = ?", kind, name).First(&s).Error
	return &s, err
}

// NameTaken reports whether a row of `kind` other than `excludeID` already
// has `name`, which the unique index `idx_scenes_kind_name` would refuse.
// A nil `excludeID` checks every row of the kind.
func (r *SceneRepository) NameTaken(ctx context.Context, kind, name string, excludeID *uuid.UUID) (bool, error) {
	query := r.db.WithContext(ctx).Model(&models.Scene{}).Where("kind = ? AND name = ?", kind, name)
	if excludeID != nil {
		query = query.Where("id <> ?", *excludeID)
	}
	var count int64
	err := query.Count(&count).Error
	return count > 0, err
}

// CreateBackups writes every backup in one transaction: all of them or none.
func (r *SceneRepository) CreateBackups(ctx context.Context, backups []*models.SceneBackup) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, backup := range backups {
			if err := tx.Create(backup).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
