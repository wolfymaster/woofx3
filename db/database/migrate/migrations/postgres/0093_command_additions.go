package postgres

import (
	"log"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// AddCommandAdditions introduces `commands.additions`, the record of which of
// a command's steps a module added.
func AddCommandAdditions() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "0093_command_additions",
		Migrate: func(tx *gorm.DB) error {
			log.Println("Adding commands.additions...")
			return tx.Exec(`ALTER TABLE public.commands ADD COLUMN IF NOT EXISTS additions TEXT NOT NULL DEFAULT '[]'`).Error
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec(`ALTER TABLE public.commands DROP COLUMN IF EXISTS additions`).Error
		},
	}
}
