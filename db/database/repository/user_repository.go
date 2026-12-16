package repository

import (
	"context"
	"time"

	"github.com/wolfymaster/woofx3/db/database/models"
	"gorm.io/gorm"
)

// UserRepository represents the db functions for Users
type UserRepository struct {
	db *gorm.DB
}

// NewUserRepository returns a new instance of UserRepository
func NewUserRepository(db *gorm.DB) *UserRepository {
	return &UserRepository{db: db}
}

// DB exposes the underlying *gorm.DB for model-level helpers.
func (r *UserRepository) DB(ctx context.Context) *gorm.DB {
	return r.db.WithContext(ctx)
}

// Create creates a new User
func (r *UserRepository) Create(ctx context.Context, user *models.User) error {
	return r.db.WithContext(ctx).Create(user).Error
}

// Update updates a User
func (r *UserRepository) Update(ctx context.Context, user *models.User) error {
	return r.db.WithContext(ctx).Save(user).Error
}

// Delete soft-deletes a User (sets DeletedAt)
func (r *UserRepository) Delete(ctx context.Context, user *models.User) error {
	now := time.Now()
	user.DeletedAt = &now
	return r.db.WithContext(ctx).Save(user).Error
}

// GetByID retrieves a User by ID (excludes deleted)
func (r *UserRepository) GetByID(ctx context.Context, id string) (*models.User, error) {
	var user models.User
	err := r.db.WithContext(ctx).Where("id = ? AND deleted_at IS NULL", id).First(&user).Error
	return &user, err
}

// GetByUserID retrieves a User by their platform user ID (excludes deleted)
func (r *UserRepository) GetByUserID(ctx context.Context, userID string, platform string) (*models.User, error) {
	var user models.User
	err := r.db.WithContext(ctx).Where("user_id = ? AND platform = ? AND deleted_at IS NULL", userID, platform).First(&user).Error
	return &user, err
}

// GetAll retrieves all Users (excludes deleted)
func (r *UserRepository) GetAll(ctx context.Context) ([]*models.User, error) {
	var users []*models.User
	err := r.db.WithContext(ctx).Where("deleted_at IS NULL").Find(&users).Error
	return users, err
}
