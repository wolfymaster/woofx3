package sqlite

import (
	"strings"
	"testing"

	"github.com/go-gormigrate/gormigrate/v2"
)

// insertClientWithScopes takes a client id, a kind, an origin and scopes.
var insertClientWithScopes = `INSERT INTO clients (description, client_id, client_secret_hash, kind, origin, scopes, created_at)
	VALUES ('x', ?, '` + aHash + `', ?, ?, ?, datetime('now'))`

func TestClientAPIKeysKeepsExistingClientsAndTheirConstraints(t *testing.T) {
	db := openMigratedTo(t, "0094_unique_command_names")
	mustExec(t, db, `INSERT INTO clients (description, client_id, client_secret_hash, events_url, events_token, created_at)
		VALUES ('desktop', 'c1', ?, 'https://events', 'token', datetime('now'))`, aHash)
	mustExec(t, db, `INSERT INTO clients (description, client_id, client_secret_hash, kind, origin, created_at)
		VALUES ('chrome', 'c2', ?, 'paired', 'http://localhost:5173', datetime('now'))`, aHash)
	mustExec(t, db, `INSERT INTO clients (description, client_id, client_secret_hash, created_at)
		VALUES ('gone', 'c3', ?, datetime('now'))`, aHash)
	mustExec(t, db, `DELETE FROM clients WHERE client_id = 'c3'`)

	if err := gormigrate.New(db, gormigrate.DefaultOptions, All()).MigrateTo("0095_client_api_keys"); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	if n := count(t, db, `SELECT COUNT(*) FROM clients WHERE scopes IS NULL AND client_secret_hash = ? AND
		((client_id = 'c1' AND kind = 'registered' AND events_url = 'https://events') OR
		 (client_id = 'c2' AND kind = 'paired' AND origin = 'http://localhost:5173'))`, aHash); n != 2 {
		t.Errorf("existing clients that survived unchanged = %d, want 2", n)
	}
	if n := count(t, db, `SELECT seq FROM sqlite_sequence WHERE name = 'clients'`); n != 3 {
		t.Errorf("clients sequence = %d, want 3: a deleted client's id would be handed out again", n)
	}
	var createSQL string
	if err := db.Raw(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'clients'`).Row().Scan(&createSQL); err != nil {
		t.Fatalf("read definition: %v", err)
	}
	for _, kept := range []string{
		"clients_origin_matches_kind", "clients_secret_hash_format", "clients_secret_present", "clients_events_target_paired",
	} {
		if !strings.Contains(createSQL, kept) {
			t.Errorf("rebuilt clients lost constraint %s: %s", kept, createSQL)
		}
	}
}

func TestClientAPIKeysConstraints(t *testing.T) {
	db := openMigratedTo(t, "0095_client_api_keys")

	mustExec(t, db, insertClientWithScopes, "key", "api_key", nil, `["stream:read"]`)
	// What the previous release inserts: it does not know the column.
	mustExec(t, db, `INSERT INTO clients (description, client_id, client_secret_hash, kind, created_at)
		VALUES ('x', 'previous-release', ?, 'registered', datetime('now'))`, aHash)

	refused := []struct {
		name string
		args []any
	}{
		{"an unknown kind", []any{"c1", "browser", nil, nil}},
		{"an API key without scopes", []any{"c2", "api_key", nil, nil}},
		{"an API key with an origin", []any{"c3", "api_key", "http://localhost:5173", `["stream:read"]`}},
		{"a registered client with scopes", []any{"c4", "registered", nil, `["stream:read"]`}},
		{"a second client with the same client id", []any{"key", "registered", nil, nil}},
	}
	for _, tc := range refused {
		if err := db.Exec(insertClientWithScopes, tc.args...).Error; err == nil {
			t.Errorf("%s was accepted", tc.name)
		}
	}
}

func TestClientAPIKeysRunsTwiceAndRollsBack(t *testing.T) {
	db := openMigratedTo(t, "0095_client_api_keys")
	mustExec(t, db, insertClientWithScopes, "desktop", "registered", nil, nil)
	mustExec(t, db, insertClientWithScopes, "key", "api_key", nil, `["stream:read"]`)

	if err := AddClientAPIKeys().Migrate(db); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM clients`); n != 2 {
		t.Fatalf("clients after a second run = %d, want 2", n)
	}

	if err := AddClientAPIKeys().Rollback(db); err == nil {
		t.Fatal("the rollback went through with an API key in the table")
	}
	if n := count(t, db, `SELECT COUNT(*) FROM clients WHERE scopes IS NOT NULL`); n != 1 {
		t.Fatalf("API keys after a refused rollback = %d, want 1", n)
	}

	mustExec(t, db, `DELETE FROM clients WHERE kind = 'api_key'`)
	if err := AddClientAPIKeys().Rollback(db); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if err := db.Exec(`UPDATE clients SET kind = 'api_key'`).Error; err == nil {
		t.Error("kind api_key was accepted after the rollback")
	}
	if exists, err := columnExists(db, "clients", "scopes"); err != nil || exists {
		t.Errorf("clients.scopes survived the rollback (err %v)", err)
	}
}
