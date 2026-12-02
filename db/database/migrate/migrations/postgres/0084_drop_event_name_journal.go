package postgres

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// DropEventNameJournal removes the journal earlier releases kept of the event
// names migration 0083 rewrote. A database that never created it passes.
func DropEventNameJournal() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "0084_drop_event_name_journal",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`DROP TABLE IF EXISTS public.event_name_migrations`).Error
		},
		Rollback: func(tx *gorm.DB) error {
			return nil
		},
	}
}
