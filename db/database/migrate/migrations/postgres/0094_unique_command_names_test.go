package postgres

import (
	"testing"

	"github.com/go-gormigrate/gormigrate/v2"
)

// The renaming rules are covered by the sqlite copy; this covers the trigger
// write and the index, which differ by dialect.
func TestUniqueCommandNames(t *testing.T) {
	db := openEmptyPostgres(t)
	if err := gormigrate.New(db, gormigrate.DefaultOptions, All()).MigrateTo("0093_command_additions"); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	const workflowID = "00000000-0000-0000-0000-0000000e0001"
	mustExec(t, db, `INSERT INTO workflow_definitions (id, name, steps, trigger) VALUES (?, '!hug', '[]', '{"event":"command.hug.invoked","type":"command"}')`, workflowID)
	mustExec(t, db, `INSERT INTO commands (id, command, created_at) VALUES ('00000000-0000-0000-0000-0000000c0001', 'hug', '2026-01-01')`)
	mustExec(t, db, `INSERT INTO commands (id, command, created_at, workflow_id) VALUES ('00000000-0000-0000-0000-0000000c0002', 'hug', '2026-01-02', ?)`, workflowID)

	if err := gormigrate.New(db, gormigrate.DefaultOptions, All()).MigrateTo("0094_unique_command_names"); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	if n := count(t, db, `SELECT COUNT(*) FROM commands WHERE id = '00000000-0000-0000-0000-0000000c0002' AND command = 'hug-2' AND NOT enabled`); n != 1 {
		t.Error("the newer command was not renamed and disabled")
	}
	if n := count(t, db, `SELECT COUNT(*) FROM workflow_definitions WHERE id = ? AND name = '!hug-2' AND trigger->>'event' = 'command.hug-2.invoked'`, workflowID); n != 1 {
		t.Error("the renamed command's workflow still runs under the old name")
	}
	if err := db.Exec(`INSERT INTO commands (id, command) VALUES ('00000000-0000-0000-0000-0000000c0003', 'hug')`).Error; err == nil {
		t.Error("a second command could take the name")
	}
}
