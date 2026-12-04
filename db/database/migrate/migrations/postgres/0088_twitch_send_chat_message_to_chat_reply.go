package postgres

import (
	"log"

	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/wolfymaster/woofx3/db/database/migrate/migrations/twitchchatsend"
	"gorm.io/gorm"
)

// TwitchSendChatMessageToChatReply points every stored step that used the Twitch
// module's "Send chat message" function at the engine's `chat.reply` step. See
// the twitchchatsend package.
func TwitchSendChatMessageToChatReply() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "0088_twitch_send_chat_message_to_chat_reply",
		Migrate: func(tx *gorm.DB) error {
			rewritten, err := twitchchatsend.Apply(tx, []twitchchatsend.Target{
				{Table: "public.workflow_definitions", Column: "steps", JSON: "?::jsonb"},
				{Table: "public.commands", Column: "actions", JSON: "?::jsonb"},
			})
			if err != nil {
				return err
			}
			log.Printf("Pointed %d send-chat-message step(s) at chat.reply", rewritten)
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			// Not reversible: the function the old steps named is gone.
			return nil
		},
	}
}
