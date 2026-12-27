package repository

import (
	"context"

	"github.com/google/uuid"
	"github.com/wolfymaster/woofx3/db/database/models"
	"gorm.io/gorm"
)

type ResourceReferenceRepository struct {
	db *gorm.DB
}

func NewResourceReferenceRepository(db *gorm.DB) *ResourceReferenceRepository {
	return &ResourceReferenceRepository{db: db}
}

// ReplaceEdgesForSource removes every existing edge originating from the given
// source and inserts the provided edges in a single transaction. This is the
// primary write path callers use after a workflow or command is created or
// updated.
func (r *ResourceReferenceRepository) ReplaceEdgesForSource(ctx context.Context,
	sourceType string,
	sourceID uuid.UUID,
	edges []models.ResourceReference,
) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("source_type = ? AND source_id = ?", sourceType, sourceID).
			Delete(&models.ResourceReference{}).Error; err != nil {
			return err
		}
		if len(edges) == 0 {
			return nil
		}
		return tx.Create(&edges).Error
	})
}

// DeleteEdgesBySource removes every edge originating from the given source.
// Used when the source itself is deleted.
func (r *ResourceReferenceRepository) DeleteEdgesBySource(ctx context.Context,
	sourceType string,
	sourceID uuid.UUID,
) error {
	return r.db.WithContext(ctx).Where("source_type = ? AND source_id = ?", sourceType, sourceID).
		Delete(&models.ResourceReference{}).Error
}

// FindExternalReferencesToModule returns every edge whose target is
// one of the given resources and whose source does NOT belong to moduleID, the
// manifest id its rows carry as created_by_ref. This is the delete-time "is in
// use" check. A command's workflow is stored as the streamer's whoever owns the
// command, so it is told apart by the command that runs it.
func (r *ResourceReferenceRepository) FindExternalReferencesToModule(ctx context.Context,
	moduleID string,
	resourceTypes []string,
	resourceNames []string,
) ([]*models.ResourceReference, error) {
	if len(resourceTypes) == 0 || len(resourceNames) == 0 {
		return nil, nil
	}
	var refs []*models.ResourceReference
	err := r.db.WithContext(ctx).
		Where("target_type IN ? AND target_name IN ?", resourceTypes, resourceNames).
		Where("NOT (source_created_by_type = 'MODULE' AND source_created_by_ref = ?)", moduleID).
		Where(`NOT (source_type = 'workflow' AND source_id IN (
			SELECT workflow_id FROM commands
			WHERE workflow_id IS NOT NULL AND created_by_type = 'MODULE' AND created_by_ref = ?))`, moduleID).
		Find(&refs).Error
	return refs, err
}
