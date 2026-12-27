package sqlite

import (
	"log"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// AddCommandManifestID introduces `commands.manifest_id`, the id a module's
// manifest gives a command. Rows from before it hold "" until the module is
// next installed: their manifest id cannot be told from a name the streamer
// may have changed.
func AddCommandManifestID() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "0092_command_manifest_id",
		Migrate: func(tx *gorm.DB) error {
			log.Println("Adding commands.manifest_id...")
			if err := execSQL(tx, `ALTER TABLE commands ADD COLUMN IF NOT EXISTS manifest_id TEXT NOT NULL DEFAULT ''`); err != nil {
				return err
			}
			return tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_commands_manifest_id ON commands (created_by_type, created_by_ref, manifest_id) WHERE manifest_id <> ''`).Error
		},
		Rollback: func(tx *gorm.DB) error {
			if err := tx.Exec(`DROP INDEX IF EXISTS idx_commands_manifest_id`).Error; err != nil {
				return err
			}
			return execSQL(tx, `ALTER TABLE commands DROP COLUMN IF EXISTS manifest_id`)
		},
	}
}
