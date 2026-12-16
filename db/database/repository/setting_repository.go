package repository

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/wolfymaster/woofx3/db/database/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type SettingRepository struct {
	db *gorm.DB
}

func NewSettingRepository(db *gorm.DB) *SettingRepository {
	return &SettingRepository{db: db}
}

// GetSettingByKey returns the setting stored under key, or nil when none is.
// Callers poll for optional settings, so absence is a result, not an error.
func (r *SettingRepository) GetSettingByKey(ctx context.Context, key string) (*models.Setting, error) {
	var settings []models.Setting
	err := r.db.WithContext(ctx).Where("key = ?", key).Limit(1).Find(&settings).Error
	if err != nil || len(settings) == 0 {
		return nil, err
	}
	return &settings[0], nil
}

func (r *SettingRepository) GetSettingByID(ctx context.Context, id int) (*models.Setting, error) {
	var setting models.Setting
	err := r.db.WithContext(ctx).First(&setting, id).Error
	return &setting, err
}

func (r *SettingRepository) ListSettings(ctx context.Context) ([]models.Setting, error) {
	var settings []models.Setting
	err := r.db.WithContext(ctx).Find(&settings).Error
	return settings, err
}

func (r *SettingRepository) GetSettingsByKeys(ctx context.Context, keys []string) ([]models.Setting, error) {
	var settings []models.Setting
	err := r.db.WithContext(ctx).Where("key IN ?", keys).Find(&settings).Error
	return settings, err
}

func (r *SettingRepository) GetSettingsByKeyPrefix(ctx context.Context, prefix string) ([]models.Setting, error) {
	var settings []models.Setting
	err := r.db.WithContext(ctx).Where("key LIKE ?", prefix+"%").Find(&settings).Error
	return settings, err
}

func (r *SettingRepository) DeleteByKey(ctx context.Context, key string) error {
	return r.db.WithContext(ctx).Where("key = ?", key).Delete(&models.Setting{}).Error
}

// UpsertSetting writes (or updates) a setting row. `userID` is optional —
// pass nil for engine-wide settings; pass a non-nil pointer for
// settings that should be tied to a specific user (e.g., the Twitch
// broadcaster id stored alongside `twitch_token`). The user_id column is
// updated on every write so the row's user scope can be re-bound by a
// subsequent SetSetting call without a separate update path.
func (r *SettingRepository) UpsertSetting(ctx context.Context, key, value string, userID *uuid.UUID) error {
	setting := models.Setting{
		Key:    key,
		Value:  value,
		UserID: userID,
	}
	// Assign() must take a map, not a struct: GORM's struct-based Assign/Updates
	// silently omits zero-valued fields (Go's "" for string) from the generated
	// UPDATE, so clearing a setting back to an empty string on an existing row
	// would otherwise leave the old value in place. A map forces every given
	// key into the SET clause regardless of value.
	return r.db.WithContext(ctx).Where("key = ?", key).
		Assign(map[string]any{"value": value, "user_id": userID}).
		FirstOrCreate(&setting).Error
}

// CreateIfAbsent writes `key` only when no row has it, relying on the unique
// key index so concurrent writers cannot both create it.
func (r *SettingRepository) CreateIfAbsent(ctx context.Context, key, value string, userID *uuid.UUID) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoNothing: true}).
		Create(&models.Setting{Key: key, Value: value, UserID: userID}).Error
}

func (r *SettingRepository) Create(ctx context.Context, setting *models.Setting) error {
	return r.db.WithContext(ctx).Create(setting).Error
}

func (r *SettingRepository) Update(ctx context.Context, settings *models.Setting) error {
	return r.db.WithContext(ctx).Save(settings).Error
}

func (r *SettingRepository) Delete(ctx context.Context, settings *models.Setting) error {
	return r.db.WithContext(ctx).Delete(settings).Error
}

// CompareAndSetValue replaces the value of `key` only while it still holds
// `expected`, and reports whether it did.
func (r *SettingRepository) CompareAndSetValue(ctx context.Context, key, expected, value string) (bool, error) {
	result := r.db.WithContext(ctx).Model(&models.Setting{}).
		Where("key = ? AND value = ?", key, expected).
		Updates(map[string]any{"value": value, "updated_at": time.Now()})
	return result.RowsAffected > 0, result.Error
}
