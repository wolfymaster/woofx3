package sqlite

import "testing"

func TestUniqueCommandNames(t *testing.T) {
	db := openMigratedTo(t, "0093_command_additions")
	const workflowID = "00000000-0000-0000-0000-0000000e0001"
	mustExec(t, db, `INSERT INTO workflow_definitions (id, name, steps, "trigger") VALUES (?, '!hug', '[]', '{"event":"command.hug.invoked","type":"command"}')`, workflowID)
	for _, c := range []struct {
		id, name, createdAt string
		enabled             bool
	}{
		{"00000000-0000-0000-0000-0000000c0001", "hug", "2026-01-01 00:00:00", true},
		{"00000000-0000-0000-0000-0000000c0002", "hug", "2026-01-02 00:00:00", true},
		{"00000000-0000-0000-0000-0000000c0003", "hug", "2026-01-03 00:00:00", true},
		{"00000000-0000-0000-0000-0000000c0004", "hug-2", "2026-01-04 00:00:00", true},
		{"00000000-0000-0000-0000-0000000c0005", "lurk", "2026-01-05 00:00:00", false},
		{"00000000-0000-0000-0000-0000000c0006", "lurk", "2026-01-06 00:00:00", true},
	} {
		mustExec(t, db, `INSERT INTO commands (id, command, enabled, created_at) VALUES (?, ?, ?, ?)`, c.id, c.name, c.enabled, c.createdAt)
	}
	mustExec(t, db, `UPDATE commands SET workflow_id = ? WHERE id = '00000000-0000-0000-0000-0000000c0002'`, workflowID)
	for _, object := range []string{"command/hug", "command/hug-3"} {
		mustExec(t, db, `INSERT INTO permissions (ptype, v0, v1, v2, v3) VALUES ('p', 'mod', ?, 'read', 'allow')`, object)
	}

	if err := migrateAll(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	for _, want := range []struct {
		id, name string
		enabled  bool
	}{
		{"00000000-0000-0000-0000-0000000c0001", "hug", true},
		{"00000000-0000-0000-0000-0000000c0002", "hug-3", false},
		{"00000000-0000-0000-0000-0000000c0003", "hug-4", false},
		{"00000000-0000-0000-0000-0000000c0004", "hug-2", true},
		{"00000000-0000-0000-0000-0000000c0005", "lurk-2", false},
		{"00000000-0000-0000-0000-0000000c0006", "lurk", true},
	} {
		if n := count(t, db, `SELECT COUNT(*) FROM commands WHERE id = ? AND command = ? AND enabled = ?`, want.id, want.name, want.enabled); n != 1 {
			t.Errorf("command %s is not %q with enabled %t", want.id, want.name, want.enabled)
		}
	}
	if n := count(t, db, `SELECT COUNT(*) FROM workflow_definitions WHERE id = ? AND name = '!hug-3' AND "trigger" = '{"event":"command.hug-3.invoked","type":"command"}'`, workflowID); n != 1 {
		t.Error("the renamed command's workflow still runs under the old name")
	}
	if n := count(t, db, `SELECT COUNT(*) FROM permissions WHERE v1 = 'command/hug'`); n != 1 {
		t.Error("the command that kept its name lost its grants")
	}
	if n := count(t, db, `SELECT COUNT(*) FROM permissions WHERE v1 = 'command/hug-3'`); n != 0 {
		t.Error("the renamed command took over leftover grants")
	}
	if err := db.Exec(`INSERT INTO commands (id, command) VALUES ('00000000-0000-0000-0000-0000000c0007', 'hug')`).Error; err == nil {
		t.Error("a second command could take the name")
	}
}
