package postgres

import (
	"fmt"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// AddModuleContent introduces `module_content` on workflows and commands: the
// module's own version of a row it registered, which tells a row the streamer
// edited from one they did not. Existing rows read as "" (not known) until
// their module's content is recorded.
func AddModuleContent() *gormigrate.Migration {
	tables := [...]string{"public.workflow_definitions", "public.commands"}
	return &gormigrate.Migration{
		ID: "0096_module_content",
		Migrate: func(tx *gorm.DB) error {
			for _, table := range tables {
				if err := tx.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS module_content TEXT NOT NULL DEFAULT ''`, table)).Error; err != nil {
					return fmt.Errorf("add %s.module_content: %w", table, err)
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			for _, table := range tables {
				if err := tx.Exec(fmt.Sprintf(`ALTER TABLE %s DROP COLUMN IF EXISTS module_content`, table)).Error; err != nil {
					return fmt.Errorf("drop %s.module_content: %w", table, err)
				}
			}
			return nil
		},
	}
}
