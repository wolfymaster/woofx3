// Package eventnames rewrites the event names the engine has stored to their
// canonical spelling, once and idempotently, from a frozen table of the
// legacy names. Shared by the postgres and sqlite migrations.
package eventnames

import (
	"fmt"
	"sort"
	"strings"

	"gorm.io/gorm"
)

// Dialect is what differs between the two schemas for this rewrite.
type Dialect struct {
	Triggers  string
	Workflows string
	Commands  string
	Settings  string
	Timeline  string
	Outbox    string
	// JSON is the placeholder a JSON column takes its value through: postgres
	// stores JSONB and needs the text cast, sqlite stores TEXT.
	JSON string
}

func PostgresDialect() Dialect {
	return Dialect{
		Triggers:  "public.triggers",
		Workflows: "public.workflow_definitions",
		Commands:  "public.commands",
		Settings:  "public.settings",
		Timeline:  "public.session_timeline_events",
		Outbox:    "public.worker_events",
		JSON:      "?::jsonb",
	}
}

func SQLiteDialect() Dialect {
	return Dialect{
		Triggers:  "triggers",
		Workflows: "workflow_definitions",
		Commands:  "commands",
		Settings:  "settings",
		Timeline:  "session_timeline_events",
		Outbox:    "worker_events",
		JSON:      "?",
	}
}

// Outcome is what happened to one stored name.
type Outcome string

const (
	// Rewritten names were replaced by their canonical spelling.
	Rewritten Outcome = "rewritten"
	// Unmappable patterns expand to several names and are left alone: they keep
	// working through the expansion.
	Unmappable Outcome = "unmappable"
	// Unparseable values could not be read as JSON of the expected shape.
	Unparseable Outcome = "unparseable"
	// Unchanged names are already canonical, or belong to nobody the table
	// knows (third-party, user publish_event), and are never touched.
	Unchanged Outcome = "unchanged"
)

const (
	storeTriggers  = "triggers.event"
	storeWorkflows = "workflow_definitions"
	storeCommands  = "commands.actions"
	storeSettings  = "settings"
	storeTimeline  = "session_timeline_events.event_type"
	storeOutbox    = "worker_events"

	// selectionSettingKey is the engine setting holding the streamer's event log
	// selection; its shape is EventLogSelection in api/src/event-log-selection.ts.
	selectionSettingKey = "eventLog.selection"
	// outboxPendingStatuses are the outbox states whose names still have to be
	// published; published rows are history.
	outboxPendingStatuses = "('pending', 'failed')"
)

// Tally is one line of a Report.
type Tally struct {
	Store   string
	Outcome Outcome
}

// Report counts what a run did, per store and outcome.
type Report map[Tally]int

func (r Report) add(store string, outcome Outcome, n int) {
	if n > 0 && outcome != Unchanged {
		r[Tally{Store: store, Outcome: outcome}] += n
	}
}

// Count is the number of stored values of the outcome across every store.
func (r Report) Count(outcome Outcome) int {
	total := 0
	for tally, n := range r {
		if tally.Outcome == outcome {
			total += n
		}
	}
	return total
}

func (r Report) String() string {
	lines := make([]string, 0, len(r))
	for tally, n := range r {
		lines = append(lines, fmt.Sprintf("%-40s %-12s %d", tally.Store, tally.Outcome, n))
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

type verdict struct {
	next    string
	outcome Outcome
}

// decide says what the frozen table makes of one stored name or pattern.
func decide(name string) verdict {
	if hasWildcard(name) {
		mapped := canonicalPattern(name)
		switch {
		case len(mapped) == 1 && mapped[0] == name:
			return verdict{outcome: Unchanged}
		case len(mapped) == 1:
			return verdict{next: mapped[0], outcome: Rewritten}
		default:
			return verdict{outcome: Unmappable}
		}
	}
	if next := canonicalName(name); next != name {
		return verdict{next: next, outcome: Rewritten}
	}
	return verdict{outcome: Unchanged}
}

// Apply rewrites every stored name the table renames, inside tx, and returns
// what it did. Running it again changes no row.
func Apply(tx *gorm.DB, d Dialect) (Report, error) {
	r := newRun(tx, d)
	return r.report, r.stores()
}
