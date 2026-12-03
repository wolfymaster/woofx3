package sqlite

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// AddModuleEventNamespace adds `modules.event_namespace` and its unique
// index. See the postgres migration of the same ID.
func AddModuleEventNamespace() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "0086_module_event_namespace",
		Migrate: func(tx *gorm.DB) error {
			statements := []string{
				`ALTER TABLE modules ADD COLUMN IF NOT EXISTS event_namespace TEXT NOT NULL DEFAULT ''`,
				`CREATE UNIQUE INDEX IF NOT EXISTS idx_modules_event_namespace ON modules (event_namespace) WHERE event_namespace <> ''`,
			}
			if err := execStatements(tx, statements); err != nil {
				return err
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			statements := []string{
				`DROP INDEX IF EXISTS idx_modules_event_namespace`,
				`ALTER TABLE modules DROP COLUMN IF EXISTS event_namespace`,
			}
			if err := execStatements(tx, statements); err != nil {
				return err
			}
			return nil
		},
	}
}
