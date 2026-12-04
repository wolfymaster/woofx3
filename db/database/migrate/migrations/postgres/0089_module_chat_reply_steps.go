package postgres

import (
	"log"

	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/wolfymaster/woofx3/db/database/migrate/migrations/chatreplysteps"
	"gorm.io/gorm"
)

// ModuleChatReplySteps follows each stored call to a module function that used
// to post to chat itself with the step that posts what it returns. See the
// chatreplysteps package.
func ModuleChatReplySteps() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "0089_module_chat_reply_steps",
		Migrate: func(tx *gorm.DB) error {
			added, err := chatreplysteps.Apply(tx, []chatreplysteps.Target{
				{Table: "public.workflow_definitions", Column: "steps", JSON: "?::jsonb"},
				{Table: "public.commands", Column: "actions", JSON: "?::jsonb"},
			})
			if err != nil {
				return err
			}
			log.Printf("Added %d chat reply step(s) after module functions", added)
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			// Not reversible: the added steps are indistinguishable from ones
			// the streamer wrote.
			return nil
		},
	}
}
