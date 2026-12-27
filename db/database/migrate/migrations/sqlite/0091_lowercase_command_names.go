package sqlite

import (
	"log"

	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/wolfymaster/woofx3/db/database/migrate/migrations/commandnames"
	"gorm.io/gorm"
)

// LowercaseCommandNames moves stored command names, and the grants and
// workflows named after them, to lowercase. See the commandnames package.
func LowercaseCommandNames() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "0091_lowercase_command_names",
		Migrate: func(tx *gorm.DB) error {
			renamed, err := commandnames.Lowercase(tx, commandnames.Tables{
				Commands: "commands", Permissions: "permissions", Workflows: "workflow_definitions",
			})
			if err != nil {
				return err
			}
			for _, name := range renamed {
				log.Printf("Command %q is now stored in lowercase", name)
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			// Not reversible: the names' original case is not recorded.
			return nil
		},
	}
}
