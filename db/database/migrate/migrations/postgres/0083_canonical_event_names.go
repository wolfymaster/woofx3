package postgres

import (
	"log"

	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/wolfymaster/woofx3/db/database/migrate/migrations/eventnames"
	"gorm.io/gorm"
)

// CanonicalEventNames rewrites the event names stored in workflows, commands,
// triggers, settings, the session timeline and the pending outbox. See the
// eventnames package.
func CanonicalEventNames() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "0083_canonical_event_names",
		Migrate: func(tx *gorm.DB) error {
			report, err := eventnames.Apply(tx, eventnames.PostgresDialect())
			if err != nil {
				return err
			}
			log.Printf("Rewrote %d stored event name(s), left %d wildcard(s) and %d unreadable value(s) as they are",
				report.Count(eventnames.Rewritten), report.Count(eventnames.Unmappable), report.Count(eventnames.Unparseable))
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			// Not reversible by a down migration: the old values live in the
			// journal, and `migrate -cmd event-names-restore` puts them back.
			return nil
		},
	}
}
