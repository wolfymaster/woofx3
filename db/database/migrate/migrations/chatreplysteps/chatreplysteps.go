// Package chatreplysteps gives a stored step list that calls a module function
// which used to post to chat itself the "Send chat message" step that now posts
// what the function returns. Shared by the postgres and sqlite migrations.
//
// Modules registered a command once and keep the stored row across upgrades,
// so a module release that adds the reply step to its manifest reaches new
// installs only.
package chatreplysteps

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"gorm.io/gorm"
)

// RepliedFunctions are the canonical ids of the module functions that return
// the line to say on every call. A function that is silent on some calls is
// not listed: its reply step needs a condition, which only the module's own
// workflow can carry.
var RepliedFunctions = []string{
	"woofx3_chat_essentials:function:uptime",
	"woofx3_chat_essentials:function:lurk",
	"woofx3_chat_essentials:function:unlurk",
	"woofx3_chat_essentials:function:eightBall",
	"woofx3_chat_essentials:function:roll",
	"woofx3_chat_essentials:function:coinflip",
	"woofx3_chat_essentials:function:quote",
	"woofx3_chat_essentials:function:addQuote",
	"woofx3_chat_essentials:function:deleteQuote",
	"woofx3_dadjoke:function:dadjoke",
	"woofx3_spotify:function:song_request",
}

const chatReplyAction = "chat.reply"

// Target is one table column holding a JSON list of steps. The two schemas
// differ in table qualification and in how a JSON value is bound.
type Target struct {
	Table  string
	Column string
	// JSON is the placeholder a JSON column takes its value through: postgres
	// stores JSONB and needs the text cast, sqlite stores TEXT.
	JSON string
}

type storedSteps struct {
	ID    string
	Steps *string
}

// Apply adds the reply step to every row of each target that needs one and
// reports how many steps it added. A row is written only when it changes, so
// running it again changes nothing.
func Apply(tx *gorm.DB, targets []Target) (int, error) {
	added := 0
	for _, target := range targets {
		var rows []storedSteps
		if err := tx.Raw(fmt.Sprintf(`SELECT id, %s AS steps FROM %s`, target.Column, target.Table)).Scan(&rows).Error; err != nil {
			return added, fmt.Errorf("read %s.%s: %w", target.Table, target.Column, err)
		}
		for _, row := range rows {
			if row.Steps == nil {
				continue
			}
			out, count, err := AddReplies(*row.Steps)
			if err != nil {
				log.Printf("Leaving %s %s as it is: %v", target.Table, row.ID, err)
				continue
			}
			if count == 0 {
				continue
			}
			if err := tx.Exec(
				fmt.Sprintf(`UPDATE %s SET %s = %s WHERE id = ?`, target.Table, target.Column, target.JSON),
				out, row.ID,
			).Error; err != nil {
				return added, fmt.Errorf("update %s %s: %w", target.Table, row.ID, err)
			}
			added += count
		}
	}
	return added, nil
}

// AddReplies appends, after each top-level step that calls a listed function,
// a `chat.reply` step posting that step's `message`, and reports how many it
// added. A function step already followed up by a reply that reads its message
// is left alone.
func AddReplies(raw string) (string, int, error) {
	var steps []map[string]any
	if err := json.Unmarshal([]byte(raw), &steps); err != nil {
		return "", 0, fmt.Errorf("read steps: %w", err)
	}
	out := make([]map[string]any, 0, len(steps))
	added := 0
	for _, step := range steps {
		out = append(out, step)
		id, _ := step["id"].(string)
		if id == "" || !callsRepliedFunction(step) || hasReplyTo(steps, id) {
			continue
		}
		out = append(out, map[string]any{
			"id":         id + "-reply",
			"type":       "action",
			"action":     chatReplyAction,
			"dependsOn":  []string{id},
			"parameters": map[string]any{"message": "${" + id + ".message}"},
		})
		added++
	}
	if added == 0 {
		return raw, 0, nil
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return "", 0, fmt.Errorf("write steps: %w", err)
	}
	return string(encoded), added, nil
}

func callsRepliedFunction(step map[string]any) bool {
	function, _ := step["function"].(string)
	for _, listed := range RepliedFunctions {
		if function == listed {
			return true
		}
	}
	return false
}

// hasReplyTo reports whether any step in the list is a chat reply reading the
// message of the step with this id.
func hasReplyTo(steps []map[string]any, id string) bool {
	reads := "${" + id + ".message}"
	for _, step := range steps {
		if action, _ := step["action"].(string); action != chatReplyAction {
			continue
		}
		parameters, _ := step["parameters"].(map[string]any)
		if message, _ := parameters["message"].(string); strings.Contains(message, reads) {
			return true
		}
	}
	return false
}
