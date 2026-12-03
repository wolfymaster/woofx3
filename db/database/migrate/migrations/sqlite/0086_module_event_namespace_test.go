package sqlite

import "testing"

func TestModuleEventNamespaceLeavesExistingModulesUnclaimedAndKeepsClaimsUnique(t *testing.T) {
	db := openMigratedTo(t, "0085_purge_forged_platform_events")
	mustExec(t, db, `INSERT INTO modules (id, module_key, module_id, name, version)
		VALUES ('m1', 'a:1.0.0:abcdef0', 'a', 'A', '1.0.0'), ('m2', 'b:1.0.0:abcdef0', 'b', 'B', '1.0.0')`)

	if err := migrateAll(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := AddModuleEventNamespace().Migrate(db); err != nil {
		t.Fatalf("running the migration again: %v", err)
	}

	if n := count(t, db, `SELECT COUNT(*) FROM modules WHERE event_namespace = ''`); n != 2 {
		t.Fatalf("existing modules were given a claim: %d unclaimed of 2", n)
	}
	mustExec(t, db, `UPDATE modules SET event_namespace = 'kofi' WHERE id = 'm1'`)
	if err := db.Exec(`UPDATE modules SET event_namespace = 'kofi' WHERE id = 'm2'`).Error; err == nil {
		t.Fatalf("two modules claimed the same namespace")
	}
}
