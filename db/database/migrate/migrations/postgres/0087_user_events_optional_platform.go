package postgres

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// UserEventsOptionalPlatform lets the event log record an event of a module
// that declares no platform: `platform` becomes nullable, and `module_id`
// names the module whose trigger the event fired. The module's display name is
// resolved from the installed module when the log is read, so a rename shows
// at once and an uninstalled module leaves its id.
//
// Existing rows keep their platform and get no module id.
func UserEventsOptionalPlatform() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "0087_user_events_optional_platform",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`ALTER TABLE public.user_events ALTER COLUMN platform DROP NOT NULL`,
				`ALTER TABLE public.user_events ADD COLUMN IF NOT EXISTS module_id VARCHAR(255) NULL`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
		// Rows with no platform cannot satisfy the old constraint, so they go.
		Rollback: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`DELETE FROM public.user_events WHERE platform IS NULL`,
				`ALTER TABLE public.user_events ALTER COLUMN platform SET NOT NULL`,
				`ALTER TABLE public.user_events DROP COLUMN IF EXISTS module_id`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
