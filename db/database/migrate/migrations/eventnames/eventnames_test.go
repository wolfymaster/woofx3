package eventnames_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	gsqlite "github.com/libtnb/sqlite"
	"github.com/wolfymaster/woofx3/db/database/migrate/migrations/eventnames"
	"github.com/wolfymaster/woofx3/db/database/migrate/migrations/postgres"
	"github.com/wolfymaster/woofx3/db/database/migrate/migrations/sqlite"
	pgdriver "gorm.io/driver/postgres"
	"gorm.io/gorm"
)

const (
	lastMigrationBefore = "0082_module_marketplace_license_key"
	postgresTestURLEnv  = "WOOFX3_MIGRATION_TEST_POSTGRES_URL"
	sessionID           = "00000000-0000-0000-0000-0000000000a1"
	selectionJSON       = `{"shown":["channel.follow","acme.thing.happened"],"hidden":["channel.raid"],"note":"kept"}`
	replyTemplate       = "thanks for the channel.follow <3 & more"
)

// renamed holds a legacy name, its canonical one and a distinct slug of it for
// ids.
var renamed = []struct{ old, canonical string }{
	{"user.message", "chat.message.posted"},
	{"channel.follow", "follow.received"},
	{"channel.raid", "raid.received"},
	{"channel.sharedRaid", "shared.raid.received"},
	{"stream.online", "stream.started"},
	{"queue.next", "queue.advanced"},
	{"chat.command.1up", "command.1up.invoked"},
	{"chat.command.*", "command.*.invoked"},
	{"db.workflow.created.system", "db.workflow.created"},
	{"db.module.resource.instance.created.system", "db.module_resource_instance.created"},
	{"kofi.donation", "kofi.donation.received"},
}

type dialectUnderTest struct {
	name    string
	dialect eventnames.Dialect
	open    func(t *testing.T) *gorm.DB
}

func dialects() []dialectUnderTest {
	return []dialectUnderTest{
		{"sqlite", eventnames.SQLiteDialect(), openSQLite},
		{"postgres", eventnames.PostgresDialect(), openPostgres},
	}
}

func openSQLite(t *testing.T) *gorm.DB {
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
	if err := db.Exec(`PRAGMA foreign_keys = ON`).Error; err != nil {
		t.Fatalf("foreign keys: %v", err)
	}
	if err := gormigrate.New(db, gormigrate.DefaultOptions, sqlite.All()).MigrateTo(lastMigrationBefore); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

func openPostgres(t *testing.T) *gorm.DB {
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
	if err := gormigrate.New(db, gormigrate.DefaultOptions, postgres.All()).MigrateTo(lastMigrationBefore); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

func exec(t *testing.T, db *gorm.DB, d dialectUnderTest, stmt string, args ...any) {
	t.Helper()
	if d.name == "postgres" {
		stmt = strings.ReplaceAll(stmt, "JSON?", "?::jsonb")
	} else {
		stmt = strings.ReplaceAll(stmt, "JSON?", "?")
	}
	if err := db.Exec(stmt, args...).Error; err != nil {
		t.Fatalf("%s: %v", stmt, err)
	}
}

func uuidN(n int) string {
	return fmt.Sprintf("00000000-0000-0000-0000-%012d", n)
}

func triggerJSON(event string) string {
	return `{"type":"event","event":"` + event + `","conditions":[{"field":"x","operator":"eq","value":1}],"$ref":"mod:trigger:t"}`
}

func stepsJSON(event string) string {
	return `[{"id":"reply","type":"action","action":"chat.reply","parameters":{"message":"` + replyTemplate + `"}},` +
		`{"id":"hold","type":"wait","wait":{"type":"event","event":"` + event + `","timeout":"5m"}}]`
}

func seed(t *testing.T, db *gorm.DB, d dialectUnderTest) {
	t.Helper()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	events := []string{"channel.*", "acme.thing.happened"}
	for _, pair := range renamed {
		events = append(events, pair.old)
	}
	for i, event := range events {
		exec(t, db, d, `INSERT INTO triggers (id, name, event, manifest_id) VALUES (?, ?, ?, ?)`, uuidN(i), "t"+event, event, "t"+event)
		exec(t, db, d, `INSERT INTO workflow_definitions (id, name, trigger, steps) VALUES (?, ?, JSON?, JSON?)`,
			uuidN(i), "w"+event, triggerJSON(event), stepsJSON(event))
		exec(t, db, d, `INSERT INTO commands (id, command, actions) VALUES (?, ?, JSON?)`,
			uuidN(i), "c"+event, stepsJSON(event))
	}
	exec(t, db, d, `INSERT INTO workflow_definitions (id, name, trigger, steps) VALUES (?, 'unreadable', JSON?, JSON?)`,
		uuidN(90), triggerJSON("channel.follow"), `{"not":"a list"}`)
	exec(t, db, d, `INSERT INTO settings (key, value) VALUES ('eventLog.selection', ?)`, selectionJSON)

	exec(t, db, d, `INSERT INTO stream_sessions (id, status, started_at, ended_at) VALUES (?, 'closed', ?, ?)`, sessionID, now, now.Add(time.Hour))
	exec(t, db, d, `INSERT INTO stream_session_compactions (session_id, window_started_at, window_ended_at, compacted_at) VALUES (?, ?, ?, ?)`,
		sessionID, now, now.Add(time.Hour), now.Add(2*time.Hour))
	timeline := []string{"channel.follow", "channel.follow", "channel.follow", "user.message", "acme.thing.happened"}
	for i, eventType := range timeline {
		exec(t, db, d, `INSERT INTO session_timeline_events (session_id, user_event_id, event_id, source, event_type, platform, occurred_at, recorded_at)
			VALUES (?, ?, ?, 'twitch', ?, 'twitch', ?, ?)`, sessionID, uuidN(i), "e"+uuidN(i), eventType, now, now)
	}
	outbox := []struct{ status, subject string }{
		{"pending", "db.workflow.created.system"},
		{"failed", "db.module.resource.instance.created.system"},
		{"published", "db.workflow.created.system"},
	}
	for i, row := range outbox {
		exec(t, db, d, `INSERT INTO worker_events (id, event_type, entity_type, entity_id, operation, payload, status, nats_subject)
			VALUES (?, ?, 'workflow', 'w', 'created', JSON?, ?, ?)`, uuidN(i), row.subject, `{}`, row.status, row.subject)
	}
}

func column(t *testing.T, db *gorm.DB, query string) []string {
	t.Helper()
	var values []string
	if err := db.Raw(query).Scan(&values).Error; err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return values
}

func snapshot(t *testing.T, db *gorm.DB, d dialectUnderTest) string {
	t.Helper()
	parts := [][]string{
		column(t, db, `SELECT event FROM `+d.dialect.Triggers+` ORDER BY id`),
		column(t, db, `SELECT CAST(trigger AS TEXT) FROM `+d.dialect.Workflows+` ORDER BY id`),
		column(t, db, `SELECT CAST(steps AS TEXT) FROM `+d.dialect.Workflows+` ORDER BY id`),
		column(t, db, `SELECT CAST(actions AS TEXT) FROM `+d.dialect.Commands+` ORDER BY id`),
		column(t, db, `SELECT value FROM `+d.dialect.Settings+` WHERE key = 'eventLog.selection'`),
		column(t, db, `SELECT event_type FROM `+d.dialect.Timeline+` ORDER BY user_event_id`),
		column(t, db, `SELECT event_type || '|' || nats_subject FROM `+d.dialect.Outbox+` ORDER BY id`),
	}
	var flat []string
	for _, part := range parts {
		for i, value := range part {
			part[i] = normalizeJSON(value)
		}
		flat = append(flat, strings.Join(part, "\n"))
	}
	return strings.Join(flat, "\n--\n")
}

// normalizeJSON puts a JSON text in one key order, so a document rewritten by
// the migration compares equal to the original; other text is returned as is.
func normalizeJSON(text string) string {
	var decoded any
	if err := json.Unmarshal([]byte(text), &decoded); err != nil {
		return text
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(decoded); err != nil {
		return text
	}
	return strings.TrimSuffix(out.String(), "\n")
}

func journal(t *testing.T, db *gorm.DB, d dialectUnderTest) string {
	t.Helper()
	return strings.Join(column(t, db, `SELECT store || '|' || row_key || '|' || field_path || '|' || old_value || '|' || new_value || '|' || status || '|' ||
		row_count || '|' || CAST(migrated_at AS TEXT) FROM `+d.dialect.Journal+` ORDER BY store, row_key, field_path`), "\n")
}

func apply(t *testing.T, db *gorm.DB, d dialectUnderTest) eventnames.Report {
	t.Helper()
	var report eventnames.Report
	err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		report, err = eventnames.Apply(tx, d.dialect)
		return err
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	return report
}

func TestApplyRewritesEveryStoreOnceAndRestoreUndoesIt(t *testing.T) {
	for _, d := range dialects() {
		t.Run(d.name, func(t *testing.T) {
			db := d.open(t)
			seed(t, db, d)
			before := snapshot(t, db, d)

			plan, err := eventnames.Plan(db, d.dialect)
			if err != nil {
				t.Fatalf("Plan: %v", err)
			}
			if got := snapshot(t, db, d); got != before {
				t.Fatalf("Plan changed the database")
			}
			var journals int64
			if db.Raw(`SELECT COUNT(*) FROM `+d.dialect.Journal).Scan(&journals).Error == nil {
				t.Fatalf("Plan left the journal behind")
			}

			applied := apply(t, db, d)
			if !reflect.DeepEqual(plan, applied) {
				t.Fatalf("plan and apply disagree:\nplan:\n%s\napply:\n%s", plan, applied)
			}
			if applied.Count(eventnames.Unparseable) != 1 || applied.Count(eventnames.Unknown) == 0 || applied.Count(eventnames.Unmappable) < 2 {
				t.Fatalf("unexpected report:\n%s", applied)
			}

			after := snapshot(t, db, d)
			for _, pair := range renamed {
				if !strings.Contains(after, pair.canonical) {
					t.Errorf("%s was not rewritten to %s", pair.old, pair.canonical)
				}
			}
			stripped := strings.ReplaceAll(after, replyTemplate, "")
			for _, left := range []string{"user.message", "channel.follow", "chat.command.1up", "stream.online", "queue.next"} {
				if strings.Contains(stripped, left) {
					t.Errorf("legacy value %q still stored", left)
				}
			}
			if n := strings.Count(after, replyTemplate); n != 2*(len(renamed)+2) {
				t.Errorf("reply template appears %d times, it must be untouched everywhere", n)
			}
			for _, keep := range []string{"channel.*", "acme.thing.happened", `"note":"kept"`} {
				if !strings.Contains(after, keep) {
					t.Errorf("%q should be left alone", keep)
				}
			}
			if !strings.Contains(after, `"shown":["follow.received","acme.thing.happened"]`) || !strings.Contains(after, `"hidden":["raid.received"]`) {
				t.Errorf("event log selection not rewritten as a set:\n%s", after)
			}
			if rows := column(t, db, `SELECT nats_subject FROM `+d.dialect.Outbox+` WHERE status = 'published'`); len(rows) != 1 || rows[0] != "db.workflow.created.system" {
				t.Errorf("published outbox row changed: %v", rows)
			}
			if acme := column(t, db, `SELECT old_value FROM `+d.dialect.Journal+` WHERE old_value LIKE 'acme%'`); len(acme) != 0 {
				t.Errorf("unknown names were journaled: %v", acme)
			}

			journalBefore := journal(t, db, d)
			again := apply(t, db, d)
			if again.Count(eventnames.Rewritten) != 0 {
				t.Errorf("second run rewrote %d values", again.Count(eventnames.Rewritten))
			}
			if snapshot(t, db, d) != after || journal(t, db, d) != journalBefore {
				t.Errorf("second run changed the database or the journal")
			}

			err = db.Transaction(func(tx *gorm.DB) error {
				_, err := eventnames.Restore(tx, d.dialect)
				return err
			})
			if err != nil {
				t.Fatalf("Restore: %v", err)
			}
			restored := snapshot(t, db, d)
			wantLines, gotLines := strings.Split(before, "\n"), strings.Split(restored, "\n")
			for i := range wantLines {
				if i >= len(gotLines) || gotLines[i] != wantLines[i] {
					t.Fatalf("restore left line %d as\n%s\nwant\n%s", i, gotLines[i], wantLines[i])
				}
			}
		})
	}
}

func TestRestoreWithoutAJournalFails(t *testing.T) {
	for _, d := range dialects() {
		t.Run(d.name, func(t *testing.T) {
			db := d.open(t)
			err := db.Transaction(func(tx *gorm.DB) error {
				_, err := eventnames.Restore(tx, d.dialect)
				return err
			})
			if err == nil || !strings.Contains(err.Error(), "event_name_migrations") {
				t.Fatalf("Restore = %v, want an error naming the journal", err)
			}
		})
	}
}

func TestJournalRefusesAnUnknownStatusAndKeepsOneRowPerKey(t *testing.T) {
	for _, d := range dialects() {
		t.Run(d.name, func(t *testing.T) {
			db := d.open(t)
			apply(t, db, d)
			insert := `INSERT INTO ` + d.dialect.Journal + ` (store, row_key, field_path, old_value, new_value, status) VALUES ('s', 'k', 'p', 'a', 'b', ?)`
			if err := db.Exec(insert, "lost").Error; err == nil {
				t.Fatalf("a bad status was accepted")
			}
			if err := db.Exec(insert, "rewritten").Error; err != nil {
				t.Fatalf("insert: %v", err)
			}
			if err := db.Exec(insert, "rewritten").Error; err == nil {
				t.Fatalf("a second row for the same key was accepted")
			}
		})
	}
}
