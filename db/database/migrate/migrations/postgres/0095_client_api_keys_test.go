package postgres

import (
	"strings"
	"testing"

	"github.com/go-gormigrate/gormigrate/v2"
)

func TestClientAPIKeysConstraintsRerunAndRollback(t *testing.T) {
	db := openEmptyPostgres(t)
	if err := gormigrate.New(db, gormigrate.DefaultOptions, All()).MigrateTo("0095_client_api_keys"); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	insert := `INSERT INTO public.clients (description, client_id, client_secret_hash, kind, origin, scopes)
		VALUES ('x', ?, '` + strings.Repeat("ab", 32) + `', ?, ?, ?)`

	mustExec(t, db, insert, "00000000-0000-0000-0000-0000000000c1", "registered", nil, nil)
	mustExec(t, db, insert, "00000000-0000-0000-0000-0000000000c2", "api_key", nil, `["stream:read"]`)

	refused := []struct {
		name string
		args []any
	}{
		{"an unknown kind", []any{"00000000-0000-0000-0000-0000000000c3", "browser", nil, nil}},
		{"an API key without scopes", []any{"00000000-0000-0000-0000-0000000000c4", "api_key", nil, nil}},
		{"an API key with an origin", []any{"00000000-0000-0000-0000-0000000000c5", "api_key", "http://localhost:5173", `["stream:read"]`}},
		{"a registered client with scopes", []any{"00000000-0000-0000-0000-0000000000c6", "registered", nil, `["stream:read"]`}},
	}
	for _, tc := range refused {
		if err := db.Exec(insert, tc.args...).Error; err == nil {
			t.Errorf("%s was accepted", tc.name)
		}
	}

	if err := AddClientAPIKeys().Migrate(db); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if err := AddClientAPIKeys().Rollback(db); err == nil {
		t.Fatal("the rollback went through with an API key in the table")
	}
	mustExec(t, db, `DELETE FROM public.clients WHERE kind = 'api_key'`)
	if err := AddClientAPIKeys().Rollback(db); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM information_schema.columns
		WHERE table_name = 'clients' AND column_name = 'scopes'`); n != 0 {
		t.Error("clients.scopes survived the rollback")
	}
}
