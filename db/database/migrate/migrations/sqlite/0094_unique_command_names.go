package sqlite

import (
	"log"

	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/wolfymaster/woofx3/db/database/migrate/migrations/commandnames"
	"gorm.io/gorm"
)

// UniqueCommandNames renames and disables every command whose name another one
// runs under, then keeps names unique. See commandnames.Separate.
func UniqueCommandNames() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "0094_unique_command_names",
		Migrate: func(tx *gorm.DB) error {
			renamed, err := commandnames.Separate(tx, commandnames.Tables{
				Commands: "commands", Permissions: "permissions", Workflows: "workflow_definitions",
				JSON: "?",
			})
			if err != nil {
				return err
			}
			for _, r := range renamed {
				log.Printf("Command %q shared its name with the one chat runs; it is now %q and disabled", r.From, r.To)
			}
			return tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_commands_command ON commands (command)`).Error
		},
		Rollback: func(tx *gorm.DB) error {
			// The names stay: which commands were renamed is not recorded.
			return tx.Exec(`DROP INDEX IF EXISTS idx_commands_command`).Error
		},
	}
}
