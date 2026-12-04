// Package twitchchatsend rewrites stored steps that call the Twitch module's
// "Send chat message" function into the engine's own `chat.reply` step. The
// module no longer ships that function, because the sandbox it ran in can no
// longer write to chat. Shared by the postgres and sqlite migrations.
package twitchchatsend

import (
	"encoding/json"
	"fmt"
	"log"

	"gorm.io/gorm"
)

const (
	legacyFunction = "woofx3_twitch:function:sendChatMessage"
	legacyAction   = "woofx3_twitch:action:twitch.chat.send"
	chatReply      = "chat.reply"
	chatReplyRef   = "woofx3:action:chat.reply"
)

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

// Apply rewrites the legacy step in every row of each target and reports how
// many steps it rewrote. Rows with no legacy step are not written, so running
// it again changes nothing.
func Apply(tx *gorm.DB, targets []Target) (int, error) {
	return apply(tx, targets, Rewrite)
}

// ApplyRepair is Apply for Repair: it also converts a step saved again in the
// legacy form after Apply ran, and corrects the catalog reference of a step
// Apply left pointing at the removed Twitch action.
func ApplyRepair(tx *gorm.DB, targets []Target) (int, error) {
	return apply(tx, targets, Repair)
}

func apply(tx *gorm.DB, targets []Target, rewrite func(string) (string, int, error)) (int, error) {
	rewritten := 0
	for _, target := range targets {
		var rows []storedSteps
		if err := tx.Raw(fmt.Sprintf(`SELECT id, %s AS steps FROM %s`, target.Column, target.Table)).Scan(&rows).Error; err != nil {
			return rewritten, fmt.Errorf("read %s.%s: %w", target.Table, target.Column, err)
		}
		for _, row := range rows {
			if row.Steps == nil {
				continue
			}
			out, count, err := rewrite(*row.Steps)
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
				return rewritten, fmt.Errorf("rewrite %s %s: %w", target.Table, row.ID, err)
			}
			rewritten += count
		}
	}
	return rewritten, nil
}

// Rewrite turns each legacy send-chat step in a JSON step list into a
// `chat.reply` step carrying the same message, and reports how many it turned.
// The platform is left unset, so the reply goes where the trigger came from.
//
// A legacy step with no message is left alone: the function returned without
// sending for it, where `chat.reply` fails a step with no message.
func Rewrite(raw string) (string, int, error) {
	return transform(raw, rewriteStep)
}

// Repair does what Rewrite does and also points the step's `$ref` at the
// `chat.reply` catalog entry: the editor finds a step's entry by `$ref`, and
// the Twitch entry it named is gone. A `chat.reply` step still carrying the
// Twitch `$ref` is corrected too.
func Repair(raw string) (string, int, error) {
	return transform(raw, repairStep)
}

func transform(raw string, rewrite func(map[string]any) bool) (string, int, error) {
	var steps any
	if err := json.Unmarshal([]byte(raw), &steps); err != nil {
		return "", 0, fmt.Errorf("read steps: %w", err)
	}
	count := rewriteSteps(steps, rewrite)
	if count == 0 {
		return raw, 0, nil
	}
	out, err := json.Marshal(steps)
	if err != nil {
		return "", 0, fmt.Errorf("write steps: %w", err)
	}
	return string(out), count, nil
}

// rewriteSteps walks the decoded JSON so a step nested anywhere in the list is
// found, and rewrites it in place.
func rewriteSteps(node any, rewrite func(map[string]any) bool) int {
	count := 0
	switch value := node.(type) {
	case []any:
		for _, child := range value {
			count += rewriteSteps(child, rewrite)
		}
	case map[string]any:
		if rewrite(value) {
			return 1
		}
		for _, child := range value {
			count += rewriteSteps(child, rewrite)
		}
	}
	return count
}

func rewriteStep(step map[string]any) bool {
	action, _ := step["action"].(string)
	function, _ := step["function"].(string)
	if !(action == legacyAction || (action == "function" && function == legacyFunction)) {
		return false
	}
	parameters, _ := step["parameters"].(map[string]any)
	message, _ := parameters["message"].(string)
	if message == "" {
		return false
	}
	step["action"] = chatReply
	delete(step, "function")
	step["parameters"] = map[string]any{"message": message}
	return true
}

func repairStep(step map[string]any) bool {
	if rewriteStep(step) {
		step["$ref"] = chatReplyRef
		return true
	}
	if action, _ := step["action"].(string); action == chatReply {
		if ref, _ := step["$ref"].(string); ref == legacyAction {
			step["$ref"] = chatReplyRef
			return true
		}
	}
	return false
}
