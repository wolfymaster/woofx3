package postgres

import (
	"fmt"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// AddKeptModuleItems introduces what an item needs to outlive the module it
// came from or uses. `waiting_for` names the removed modules it cannot run
// without, and `kept_from` the module workflows it stands in for when the
// module is installed again. Commands record the latter in `additions`.
func AddKeptModuleItems() *gormigrate.Migration {
	columns := [...]struct{ table, name string }{
		{"public.workflow_definitions", "kept_from"},
		{"public.workflow_definitions", "waiting_for"},
		{"public.commands", "waiting_for"},
	}
	return &gormigrate.Migration{
		ID: "0097_kept_module_items",
		Migrate: func(tx *gorm.DB) error {
			for _, column := range columns {
				if err := tx.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS %s TEXT NOT NULL DEFAULT ''`, column.table, column.name)).Error; err != nil {
					return fmt.Errorf("add %s.%s: %w", column.table, column.name, err)
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			for _, column := range columns {
				if err := tx.Exec(fmt.Sprintf(`ALTER TABLE %s DROP COLUMN IF EXISTS %s`, column.table, column.name)).Error; err != nil {
					return fmt.Errorf("drop %s.%s: %w", column.table, column.name, err)
				}
			}
			return nil
		},
	}
}
