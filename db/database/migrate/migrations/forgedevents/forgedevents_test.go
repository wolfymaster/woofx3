package forgedevents_test

import (
	"os"
	"testing"

	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/google/uuid"
	gsqlite "github.com/libtnb/sqlite"
	"github.com/wolfymaster/woofx3/db/database/migrate/migrations/forgedevents"
	"github.com/wolfymaster/woofx3/db/database/migrate/migrations/postgres"
	"github.com/wolfymaster/woofx3/db/database/migrate/migrations/sqlite"
	pgdriver "gorm.io/driver/postgres"
	"gorm.io/gorm"
)

const (
	lastMigrationBefore = "0084_drop_event_name_journal"
	postgresTestURLEnv  = "WOOFX3_MIGRATION_TEST_POSTGRES_URL"
)

func openSQLite(t *testing.T) (*gorm.DB, []*gormigrate.Migration) {
	t.Helper()
	db, err := gorm.Open(gsqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("sql db: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	return db, sqlite.All()
}

func openPostgres(t *testing.T) (*gorm.DB, []*gormigrate.Migration) {
	t.Helper()
	url := os.Getenv(postgresTestURLEnv)
	if url == "" {
		t.Skipf("%s not set", postgresTestURLEnv)
	}
	db, err := gorm.Open(pgdriver.Open(url), &gorm.Config{})
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	var tables int64
	if err := db.Raw(`SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = 'public'`).Scan(&tables).Error; err != nil {
		t.Fatalf("count tables: %v", err)
	}
	if tables > 0 {
		t.Fatalf("%s points at a database with %d tables; use an empty, throwaway one", postgresTestURLEnv, tables)
	}
	t.Cleanup(func() {
		db.Exec(`DROP SCHEMA public CASCADE`)
		db.Exec(`CREATE SCHEMA public`)
	})
	if err := db.Exec(`CREATE EXTENSION IF NOT EXISTS "uuid-ossp"`).Error; err != nil {
		t.Fatalf("enable uuid-ossp: %v", err)
	}
	return db, postgres.All()
}

func TestPurgeRemovesOnlyPlatformEventsRecordedUnderANonPlatform(t *testing.T) {
	type row struct{ eventType, platform string }
	rows := []row{
		{"follow.received", "twitch"},
		{"bits.cheered", "twitch"},
		{"stream.started", "twitch"},
		{"bits.cheered", "kofi"},
		{"hype_train.begun", "goals"},
		{"stream.ended", "goals"},
		{"chat.message.posted", "acme"},
		{"hypeXtrain.begun", "acme"},
		{"goals.reached", "goals"},
		{"donation.received", "kofi"},
	}
	wantKept := map[string]bool{
		"follow.received/twitch": true, "bits.cheered/twitch": true, "stream.started/twitch": true,
		"hypeXtrain.begun/acme": true, "goals.reached/goals": true, "donation.received/kofi": true,
	}
	for name, open := range map[string]func(*testing.T) (*gorm.DB, []*gormigrate.Migration){
		"sqlite": openSQLite, "postgres": openPostgres,
	} {
		t.Run(name, func(t *testing.T) {
			db, chain := open(t)
			if err := gormigrate.New(db, gormigrate.DefaultOptions, chain).MigrateTo(lastMigrationBefore); err != nil {
				t.Fatalf("migrate: %v", err)
			}
			for i, r := range rows {
				if err := db.Exec(
					`INSERT INTO user_events (id, event_id, source, event_type, platform, occurred_at) VALUES (?, ?, 'src', ?, ?, CURRENT_TIMESTAMP)`,
					uuid.NewString(), i, r.eventType, r.platform,
				).Error; err != nil {
					t.Fatalf("insert %v: %v", r, err)
				}
			}

			if err := gormigrate.New(db, gormigrate.DefaultOptions, chain).Migrate(); err != nil {
				t.Fatalf("migrate to latest: %v", err)
			}
			assertKept(t, db, wantKept)

			removed, err := forgedevents.Purge(db)
			if err != nil || removed != 0 {
				t.Fatalf("second purge removed %d rows, err %v; want 0", removed, err)
			}
			assertKept(t, db, wantKept)
		})
	}
}

func assertKept(t *testing.T, db *gorm.DB, want map[string]bool) {
	t.Helper()
	var left []struct{ EventType, Platform string }
	if err := db.Raw(`SELECT event_type, platform FROM user_events`).Scan(&left).Error; err != nil {
		t.Fatalf("read: %v", err)
	}
	got := map[string]bool{}
	for _, r := range left {
		got[r.EventType+"/"+r.Platform] = true
	}
	if len(got) != len(want) {
		t.Fatalf("kept %v, want %v", got, want)
	}
	for key := range want {
		if !got[key] {
			t.Fatalf("kept %v, want %v", got, want)
		}
	}
}
