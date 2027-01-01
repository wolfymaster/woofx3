package postgres

import (
	"testing"

	"github.com/go-gormigrate/gormigrate/v2"
)

func TestCatalogOfferKeepsRowsBothWays(t *testing.T) {
	db := openEmptyPostgres(t)
	if err := gormigrate.New(db, gormigrate.DefaultOptions, All()).MigrateTo("0094_unique_command_names"); err != nil {
		t.Fatalf("migrate to 0094: %v", err)
	}
	mustExec(t, db, `INSERT INTO triggers (id, taxonomy, name, description, event, config_schema, manifest_id)
		VALUES ('00000000-0000-0000-0000-0000000000a1', '[]'::jsonb, 'Cheer', '', 'bits.cheered', '[]'::jsonb, 'cheer')`)
	mustExec(t, db, `INSERT INTO actions (id, name, description, call, params_schema, manifest_id)
		VALUES ('00000000-0000-0000-0000-0000000000a2', 'Greet', '', '', '[]'::jsonb, 'greet')`)

	chain := gormigrate.New(db, gormigrate.DefaultOptions, All())
	if err := chain.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	for _, table := range []string{"triggers", "actions"} {
		if n := count(t, db, `SELECT COUNT(*) FROM `+table+` WHERE category = '' AND resource_kind = '' AND NOT internal AND NOT lookup AND NOT also_outside_app AND icon = '' AND label = ''`); n != 1 {
			t.Errorf("%s: %d rows declare nothing after the upgrade, want 1", table, n)
		}
		for _, both := range []string{
			`category = 'chat.send', internal = TRUE`,
			`category = 'chat.send', resource_kind = 'a:b'`,
			`resource_kind = 'a:b', internal = TRUE`,
		} {
			if err := db.Exec(`UPDATE ` + table + ` SET ` + both).Error; err == nil {
				t.Errorf("%s: a row was given %s", table, both)
			}
		}
	}

	if err := chain.RollbackMigration(AddCatalogOffer()); err != nil {
		t.Fatalf("roll back: %v", err)
	}
	for _, table := range []string{"triggers", "actions"} {
		if n := count(t, db, `SELECT COUNT(*) FROM `+table); n != 1 {
			t.Errorf("%s: %d rows after the rollback, want 1", table, n)
		}
		if err := db.Exec(`SELECT category FROM ` + table).Error; err == nil {
			t.Errorf("%s: category is still a column after the rollback", table)
		}
	}
}
