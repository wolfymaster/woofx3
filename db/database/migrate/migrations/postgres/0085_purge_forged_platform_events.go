package postgres

import (
	"log"

	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/wolfymaster/woofx3/db/database/migrate/migrations/forgedevents"
	"gorm.io/gorm"
)

// PurgeForgedPlatformEvents deletes platform events a module forged into
// user_events before the rules refused it. See the forgedevents package.
func PurgeForgedPlatformEvents() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "0085_purge_forged_platform_events",
		Migrate: func(tx *gorm.DB) error {
			removed, err := forgedevents.Purge(tx)
			if err != nil {
				return err
			}
			log.Printf("Removed %d forged platform event(s) from user_events", removed)
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			// Not reversible: the rows were never real events.
			return nil
		},
	}
}
