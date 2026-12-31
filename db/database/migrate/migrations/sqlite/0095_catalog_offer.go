package sqlite

import (
	"fmt"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// offerColumns is ordered so that dropping them last to first removes a column
// whose check names others before those others.
var offerColumns = [...]struct{ name, definition string }{
	{"category", "TEXT NOT NULL DEFAULT ''"},
	{"resource_kind", "TEXT NOT NULL DEFAULT '' CHECK (resource_kind = '' OR category = '')"},
	{"internal", "BOOLEAN NOT NULL DEFAULT FALSE CHECK (NOT internal OR (category = '' AND resource_kind = ''))"},
	{"lookup", "BOOLEAN NOT NULL DEFAULT FALSE"},
	{"also_outside_app", "BOOLEAN NOT NULL DEFAULT FALSE"},
	{"icon", "TEXT NOT NULL DEFAULT ''"},
	{"label", "TEXT NOT NULL DEFAULT ''"},
}

// AddCatalogOffer introduces how the UI offers a trigger or action. See the
// postgres migration of the same name for the full rationale.
func AddCatalogOffer() *gormigrate.Migration {
	tables := [...]string{"triggers", "actions"}
	return &gormigrate.Migration{
		ID: "0095_catalog_offer",
		Migrate: func(tx *gorm.DB) error {
			for _, table := range tables {
				for _, column := range offerColumns {
					stmt := fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS %s %s`, table, column.name, column.definition)
					if err := execSQL(tx, stmt); err != nil {
						return fmt.Errorf("add %s.%s: %w", table, column.name, err)
					}
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			for _, table := range tables {
				for i := len(offerColumns) - 1; i >= 0; i-- {
					stmt := fmt.Sprintf(`ALTER TABLE %s DROP COLUMN IF EXISTS %s`, table, offerColumns[i].name)
					if err := execSQL(tx, stmt); err != nil {
						return fmt.Errorf("drop %s.%s: %w", table, offerColumns[i].name, err)
					}
				}
			}
			return nil
		},
	}
}
