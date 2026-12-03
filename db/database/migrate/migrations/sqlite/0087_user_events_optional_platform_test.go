package sqlite

import "testing"

func TestUserEventsOptionalPlatformKeepsRowsAndAcceptsNoPlatform(t *testing.T) {
	db := openMigratedTo(t, "0086_module_event_namespace")
	mustExec(t, db, `INSERT INTO user_events (id, event_id, source, event_type, platform, event_value, occurred_at)
		VALUES ('e1', 'ce-1', 'twitch', 'bits.cheered', 'twitch', '{}', '2026-12-01 10:00:00')`)

	if err := migrateAll(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := UserEventsOptionalPlatform().Migrate(db); err != nil {
		t.Fatalf("running the migration again: %v", err)
	}

	if n := count(t, db, `SELECT COUNT(*) FROM user_events WHERE platform = 'twitch' AND module_id IS NULL`); n != 1 {
		t.Fatalf("existing row lost or changed: %d of 1", n)
	}
	mustExec(t, db, `INSERT INTO user_events (id, event_id, source, event_type, platform, module_id, event_value, occurred_at)
		VALUES ('e2', 'ce-2', 'shop', 'shop.order.created', NULL, 'shop_orders', '{}', '2026-12-01 10:01:00')`)
	if n := count(t, db, `SELECT COUNT(*) FROM user_events WHERE platform IS NULL AND module_id = 'shop_orders'`); n != 1 {
		t.Fatalf("platform-less row not stored: %d of 1", n)
	}
	if err := db.Exec(`INSERT INTO user_events (id, event_id, source, event_type, platform, event_value, occurred_at)
		VALUES ('e3', 'ce-1', 'twitch', 'bits.cheered', 'twitch', '{}', '2026-12-01 10:02:00')`).Error; err == nil {
		t.Fatalf("the (source, event_id) uniqueness was lost in the rebuild")
	}
}
