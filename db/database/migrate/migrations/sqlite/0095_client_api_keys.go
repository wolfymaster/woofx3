package sqlite

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// AddClientAPIKeys admits clients of kind `api_key` and gives them scopes. See
// the postgres migration of the same ID.
//
// The kind CHECK was added with its column, so SQLite keeps it inside the
// column's definition, and redefining that needs the table rebuilt (see
// rebuildTable). The scopes CHECK rides on the new column for the same reason.
func AddClientAPIKeys() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "0095_client_api_keys",
		Migrate: func(db *gorm.DB) error {
			return changeClientKinds(db, `kind TEXT NOT NULL DEFAULT 'registered'
				CONSTRAINT clients_kind_known CHECK (kind IN ('registered', 'paired', 'api_key'))`,
				nil,
				[]string{`ALTER TABLE clients ADD COLUMN IF NOT EXISTS scopes TEXT NULL
					CONSTRAINT clients_scopes_match_kind CHECK ((kind = 'api_key') = (scopes IS NOT NULL))`})
		},
		// Fails while any API key exists rather than deleting credentials to
		// make the narrower check hold.
		Rollback: func(db *gorm.DB) error {
			return changeClientKinds(db, `kind TEXT NOT NULL DEFAULT 'registered'
				CONSTRAINT clients_kind_known CHECK (kind IN ('registered', 'paired'))`,
				[]string{`ALTER TABLE clients DROP COLUMN IF EXISTS scopes`},
				nil)
		},
	}
}

// changeClientKinds redefines clients.kind, running `before` and `after` in
// the same transaction as the rebuild.
func changeClientKinds(db *gorm.DB, kindColumn string, before, after []string) error {
	return withForeignKeysDisabled(db, func(conn *gorm.DB) error {
		return conn.Transaction(func(tx *gorm.DB) error {
			if err := execStatements(tx, before); err != nil {
				return err
			}
			rebuild := tableRebuild{table: "clients", columns: map[string]string{"kind": kindColumn}}
			if err := rebuildTable(tx, rebuild); err != nil {
				return err
			}
			if err := execStatements(tx, after); err != nil {
				return err
			}
			return assertForeignKeysHold(tx)
		})
	})
}
