package repository

import (
	"context"
	"time"

	"github.com/wolfymaster/woofx3/db/database/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ModuleSettingRepository interface {
	ListByModule(ctx context.Context, moduleID string) ([]models.ModuleSetting, error)
	Upsert(ctx context.Context, s models.ModuleSetting) error
	// UpsertDefault inserts a setting only when no row exists for (module_id, key).
	// Existing values are left untouched — preserves user-configured values on upgrade.
	UpsertDefault(ctx context.Context, moduleID, key, value, valueType string) error
	// CompareAndSet writes value only while the row still holds expected, in
	// one statement, and reports whether it did. A missing row is never
	// written.
	CompareAndSet(ctx context.Context, moduleID, key, expected, value string) (bool, error)
}

type WidgetSettingRepository interface {
	ListByWidget(ctx context.Context, moduleID, widgetID, instanceID string) ([]models.WidgetSetting, error)
	Upsert(ctx context.Context, s models.WidgetSetting) error
}

type moduleSettingRepository struct {
	db *gorm.DB
}

func NewModuleSettingRepository(db *gorm.DB) ModuleSettingRepository {
	return &moduleSettingRepository{db: db}
}

func (r *moduleSettingRepository) ListByModule(ctx context.Context, moduleID string) ([]models.ModuleSetting, error) {
	var rows []models.ModuleSetting
	err := r.db.WithContext(ctx).Where("module_id = ?", moduleID).Find(&rows).Error
	return rows, err
}

func (r *moduleSettingRepository) Upsert(ctx context.Context, s models.ModuleSetting) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "module_id"}, {Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "value_type", "updated_at"}),
	}).Create(&s).Error
}

func (r *moduleSettingRepository) UpsertDefault(ctx context.Context, moduleID, key, value, valueType string) error {
	s := models.ModuleSetting{
		ModuleID:  moduleID,
		Key:       key,
		Value:     value,
		ValueType: valueType,
	}
	// ON CONFLICT DO NOTHING — preserves the existing value on upgrade.
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "module_id"}, {Name: "key"}},
		DoNothing: true,
	}).Create(&s).Error
}

func (r *moduleSettingRepository) CompareAndSet(ctx context.Context, moduleID, key, expected, value string) (bool, error) {
	result := r.db.WithContext(ctx).Model(&models.ModuleSetting{}).
		Where("module_id = ? AND key = ? AND value = ?", moduleID, key, expected).
		Updates(map[string]interface{}{"value": value, "updated_at": time.Now()})
	return result.RowsAffected > 0, result.Error
}

type widgetSettingRepository struct {
	db *gorm.DB
}

func NewWidgetSettingRepository(db *gorm.DB) WidgetSettingRepository {
	return &widgetSettingRepository{db: db}
}

func (r *widgetSettingRepository) ListByWidget(ctx context.Context, moduleID, widgetID, instanceID string) ([]models.WidgetSetting, error) {
	var rows []models.WidgetSetting
	err := r.db.WithContext(ctx).Where("module_id = ? AND widget_id = ? AND instance_id = ?", moduleID, widgetID, instanceID).Find(&rows).Error
	return rows, err
}

func (r *widgetSettingRepository) Upsert(ctx context.Context, s models.WidgetSetting) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "module_id"}, {Name: "widget_id"}, {Name: "instance_id"}, {Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "value_type", "updated_at"}),
	}).Create(&s).Error
}
