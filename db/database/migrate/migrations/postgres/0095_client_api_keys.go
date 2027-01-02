package postgres

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// AddClientAPIKeys admits clients of kind `api_key`, whose `scopes`, a JSON
// array of scope names, limit what they may call. Every api_key client has
// scopes and no other client does, which the clients_scopes_match_kind
// constraint holds: a client without scopes has full access, so an API key
// must never be stored without them.
//
// The release before this one inserts neither the kind nor the column, so it
// runs on this schema unchanged.
func AddClientAPIKeys() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "0095_client_api_keys",
		Migrate: func(tx *gorm.DB) error {
			if err := tx.Exec(`ALTER TABLE public.clients ADD COLUMN IF NOT EXISTS scopes JSONB NULL`).Error; err != nil {
				return err
			}
			return tx.Exec(`ALTER TABLE public.clients
				DROP CONSTRAINT IF EXISTS clients_kind_known,
				ADD CONSTRAINT clients_kind_known CHECK (kind IN ('registered', 'paired', 'api_key')),
				DROP CONSTRAINT IF EXISTS clients_scopes_match_kind,
				ADD CONSTRAINT clients_scopes_match_kind CHECK ((kind = 'api_key') = (scopes IS NOT NULL))`).Error
		},
		// Fails while any API key exists rather than deleting credentials to
		// make the narrower check hold.
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec(`ALTER TABLE public.clients
				DROP CONSTRAINT IF EXISTS clients_scopes_match_kind,
				DROP CONSTRAINT IF EXISTS clients_kind_known,
				ADD CONSTRAINT clients_kind_known CHECK (kind IN ('registered', 'paired')),
				DROP COLUMN IF EXISTS scopes`).Error
		},
	}
}
