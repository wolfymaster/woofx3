// Package forgedevents removes platform events that a module forged into the
// user_events log.
//
// Before the event rules refused a module publishing an event that only a
// platform integration may assert, a module result could publish one. The
// recorder stored it under the id of the module that registered its trigger,
// because the envelope named no platform. The log keeps no origin column, so
// the one trace a forged row leaves is a platform that is not a platform.
package forgedevents

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// platformIDs are the platforms an integration records events under.
const platformIDs = "'twitch'"

// platformEventPrefixes are the event types only a platform integration may
// assert, frozen from the event rules (the namespaces whose origin is
// "platform" and which any module may declare). A migration cannot read the
// live rules: they change after it is written.
var platformEventPrefixes = []string{
	"follow.", "bits.", "subscription.", "raid.", "hype_train.", "reward.",
	"charity.", "watch_streak.", "ad_break.", "shared.", "chat.",
}

var platformEventTypes = []string{"stream.started", "stream.ended"}

// Purge deletes the rows of a platform event type recorded under a platform
// that is not one, and returns how many it removed. A second run finds none.
func Purge(tx *gorm.DB) (int64, error) {
	const escape = `\`
	clauses := make([]string, 0, len(platformEventPrefixes)+len(platformEventTypes))
	args := make([]any, 0, cap(clauses))
	for _, prefix := range platformEventPrefixes {
		escaped := strings.NewReplacer(`_`, escape+`_`, `%`, escape+`%`).Replace(prefix)
		clauses = append(clauses, `event_type LIKE ? ESCAPE '\'`)
		args = append(args, escaped+"%")
	}
	for _, eventType := range platformEventTypes {
		clauses = append(clauses, `event_type = ?`)
		args = append(args, eventType)
	}
	result := tx.Exec(
		fmt.Sprintf(`DELETE FROM user_events WHERE platform NOT IN (%s) AND (%s)`, platformIDs, strings.Join(clauses, " OR ")),
		args...,
	)
	if result.Error != nil {
		return 0, fmt.Errorf("purge forged platform events: %w", result.Error)
	}
	return result.RowsAffected, nil
}
