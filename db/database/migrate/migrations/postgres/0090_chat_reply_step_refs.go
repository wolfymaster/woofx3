package postgres

import (
	"log"

	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/wolfymaster/woofx3/db/database/migrate/migrations/twitchchatsend"
	"gorm.io/gorm"
)

// ChatReplyStepRefs converts send-chat-message steps saved again in the legacy
// form since migration 0088 ran, and points every converted step's catalog
// reference at `chat.reply`. See the twitchchatsend package.
func ChatReplyStepRefs() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "0090_chat_reply_step_refs",
		Migrate: func(tx *gorm.DB) error {
			repaired, err := twitchchatsend.ApplyRepair(tx, []twitchchatsend.Target{
				{Table: "public.workflow_definitions", Column: "steps", JSON: "?::jsonb"},
				{Table: "public.commands", Column: "actions", JSON: "?::jsonb"},
			})
			if err != nil {
				return err
			}
			log.Printf("Repaired %d chat reply step(s)", repaired)
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			// Not reversible: the function the old steps named is gone.
			return nil
		},
	}
}
