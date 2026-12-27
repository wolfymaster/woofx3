package sqlite

import "testing"

func TestLowercaseCommandNames(t *testing.T) {
	db := openMigratedTo(t, "0090_chat_reply_step_refs")
	const workflowID = "00000000-0000-0000-0000-0000000e0001"
	mustExec(t, db, `INSERT INTO workflow_definitions (id, name, steps, "trigger") VALUES (?, '!Discord', '[]', '{}')`, workflowID)
	for _, c := range []struct{ id, name, createdAt string }{
		{"00000000-0000-0000-0000-0000000c0001", "Discord", "2026-01-01 00:00:00"},
		{"00000000-0000-0000-0000-0000000c0002", "Hello", "2026-01-02 00:00:00"},
		{"00000000-0000-0000-0000-0000000c0003", "hello", "2026-01-03 00:00:00"},
		{"00000000-0000-0000-0000-0000000c0004", "lurk", "2026-01-04 00:00:00"},
	} {
		mustExec(t, db, `INSERT INTO commands (id, command, visibility, created_at) VALUES (?, ?, 'restricted', ?)`, c.id, c.name, c.createdAt)
	}
	mustExec(t, db, `UPDATE commands SET workflow_id = ? WHERE command = 'Discord'`, workflowID)
	for _, grant := range [][2]string{
		{"mod", "Discord"}, {"older", "Hello"}, {"both", "Hello"}, {"both", "hello"}, {"newer", "hello"}, {"viewer", "lurk"},
	} {
		mustExec(t, db, `INSERT INTO permissions (ptype, v0, v1, v2, v3) VALUES ('p', ?, ?, 'read', 'allow')`, grant[0], "command/"+grant[1])
	}

	if err := migrateAll(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	if n := count(t, db, `SELECT COUNT(*) FROM commands WHERE command <> LOWER(command)`); n != 0 {
		t.Errorf("%d command(s) are not in lowercase", n)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM workflow_definitions WHERE id = ? AND name = '!discord'`, workflowID); n != 1 {
		t.Error("the command's workflow kept its old name")
	}
	for _, want := range []struct {
		username, command string
		rules             int64
	}{
		{"mod", "discord", 1},
		{"older", "hello", 1},
		{"both", "hello", 1},
		{"newer", "hello", 0},
		{"viewer", "lurk", 1},
	} {
		got := count(t, db, `SELECT COUNT(*) FROM permissions WHERE v0 = ? AND v1 = ?`, want.username, "command/"+want.command)
		if got != want.rules {
			t.Errorf("%s has %d rule(s) on %s, want %d", want.username, got, want.command, want.rules)
		}
	}
}
