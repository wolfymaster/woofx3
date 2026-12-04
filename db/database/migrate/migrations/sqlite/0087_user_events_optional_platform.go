package sqlite

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// UserEventsOptionalPlatform makes `user_events.platform` nullable and adds
// `module_id`. See the postgres migration of the same ID.
//
// SQLite cannot drop a NOT NULL in place, so the table is rebuilt, which must
// run outside a transaction of its own (see withForeignKeysDisabled).
func UserEventsOptionalPlatform() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "0087_user_events_optional_platform",
		Migrate: func(db *gorm.DB) error {
			if err := execSQL(db, `ALTER TABLE user_events ADD COLUMN IF NOT EXISTS module_id VARCHAR(255) NULL`); err != nil {
				return err
			}
			return withForeignKeysDisabled(db, func(conn *gorm.DB) error {
				return conn.Transaction(func(tx *gorm.DB) error {
					if err := rebuildTable(tx, tableRebuild{table: "user_events", nullable: []string{"platform"}}); err != nil {
						return err
					}
					return assertForeignKeysHold(tx)
				})
			})
		},
		// Leaves platform nullable: a NOT NULL cannot be restored without
		// deleting the events that have none.
		Rollback: func(db *gorm.DB) error {
			return execSQL(db, `ALTER TABLE user_events DROP COLUMN IF EXISTS module_id`)
		},
	}
}
