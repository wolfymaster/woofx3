package repository

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/wolfymaster/woofx3/db/database/models"
	"gorm.io/gorm"
)

// OverlayTokenRepository wraps gorm.DB with overlay-token helpers.
// Mirrors SceneRepository — thin and composable, business rules live
// in the service layer.
type OverlayTokenRepository struct {
	db *gorm.DB
}

func NewOverlayTokenRepository(db *gorm.DB) *OverlayTokenRepository {
	return &OverlayTokenRepository{db: db}
}

func (r *OverlayTokenRepository) Create(ctx context.Context, t *models.OverlayToken) error {
	return r.db.WithContext(ctx).Create(t).Error
}

func (r *OverlayTokenRepository) Update(ctx context.Context, t *models.OverlayToken) error {
	return r.db.WithContext(ctx).Save(t).Error
}

func (r *OverlayTokenRepository) GetByID(ctx context.Context, id uuid.UUID) (*models.OverlayToken, error) {
	var t models.OverlayToken
	err := r.db.WithContext(ctx).Where("id = ?", id).First(&t).Error
	return &t, err
}

func (r *OverlayTokenRepository) GetByToken(ctx context.Context, token string) (*models.OverlayToken, error) {
	var t models.OverlayToken
	err := r.db.WithContext(ctx).Where("token = ?", token).First(&t).Error
	return &t, err
}

// List optionally filters by scene; revoked tombstones are excluded
// unless includeRevoked is set.
func (r *OverlayTokenRepository) List(ctx context.Context, sceneID *uuid.UUID, includeRevoked bool) ([]*models.OverlayToken, error) {
	var tokens []*models.OverlayToken
	q := r.db.WithContext(ctx)
	if sceneID != nil {
		q = q.Where("scene_id = ?", *sceneID)
	}
	if !includeRevoked {
		q = q.Where("status = ?", models.OverlayTokenStatusActive)
	}
	err := q.Order("created_at DESC").Find(&tokens).Error
	return tokens, err
}

// TouchLastUsed stamps last_used_at without touching any other column
// (and without racing concurrent revokes — status is left alone).
func (r *OverlayTokenRepository) TouchLastUsed(ctx context.Context, id uuid.UUID, at time.Time) error {
	return r.db.WithContext(ctx).Model(&models.OverlayToken{}).
		Where("id = ?", id).
		UpdateColumn("last_used_at", at).Error
}

// Transaction runs fn against a transactional repository so rotate can
// tombstone the old token and mint its replacement atomically.
func (r *OverlayTokenRepository) Transaction(ctx context.Context, fn func(txRepo *OverlayTokenRepository) error) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(&OverlayTokenRepository{db: tx})
	})
}
