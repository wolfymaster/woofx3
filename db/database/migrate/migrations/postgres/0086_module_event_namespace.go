package postgres

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// AddModuleEventNamespace records the event namespace a module claims
// (`modules.event_namespace`, manifest `eventNamespace`) and keeps it unique
// across installed modules, so two concurrent installs cannot both claim one.
//
// Empty means no claim, which is every module installed before claims
// existed; the partial index leaves those rows free to share the empty value.
func AddModuleEventNamespace() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "0086_module_event_namespace",
		Migrate: func(tx *gorm.DB) error {
			statements := []string{
				`ALTER TABLE public.modules ADD COLUMN IF NOT EXISTS event_namespace TEXT NOT NULL DEFAULT ''`,
				`CREATE UNIQUE INDEX IF NOT EXISTS idx_modules_event_namespace ON public.modules (event_namespace) WHERE event_namespace <> ''`,
			}
			for _, stmt := range statements {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			statements := []string{
				`DROP INDEX IF EXISTS idx_modules_event_namespace`,
				`ALTER TABLE public.modules DROP COLUMN IF EXISTS event_namespace`,
			}
			for _, stmt := range statements {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
