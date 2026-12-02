// Package eventnames rewrites the event names the engine has stored to their
// canonical spelling, once and idempotently, and journals every old value so a
// rewrite can be restored. Shared by the postgres and sqlite migrations and the
// migrator's plan and restore commands.
package eventnames

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/wolfymaster/woofx3/common/eventrules"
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
	Journal   string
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
		Journal:   "public.event_name_migrations",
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
		Journal:   "event_name_migrations",
		JSON:      "?",
	}
}

// Outcome is what happened to one stored name. The first three are journaled.
type Outcome string

const (
	// Rewritten names were replaced by their canonical spelling.
	Rewritten Outcome = "rewritten"
	// Unmappable patterns expand to several names and are left alone: they keep
	// working through the expansion.
	Unmappable Outcome = "unmappable"
	// Unparseable values could not be read as JSON of the expected shape.
	Unparseable Outcome = "unparseable"
	// Unknown names belong to nobody the rules know (third-party, user
	// publish_event). They are counted, never touched or journaled.
	Unknown Outcome = "unknown"
	// Unchanged names are already canonical.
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

// Report counts what a run did, per store and outcome. A plan and the apply
// that follows it return equal reports.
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

// decide says what the rules make of one stored name or pattern.
func decide(catalog eventrules.Catalog, name string) verdict {
	if eventrules.IsPattern(name) {
		mapped := eventrules.CanonicalPattern(name)
		switch {
		case len(mapped) == 1 && mapped[0] == name:
			return verdict{outcome: Unchanged}
		case len(mapped) == 1:
			return verdict{next: mapped[0], outcome: Rewritten}
		default:
			return verdict{outcome: Unmappable}
		}
	}
	if next := eventrules.CanonicalName(name); next != name {
		return verdict{next: next, outcome: Rewritten}
	}
	if _, err := eventrules.KindFromTrigger(catalog, name); errors.Is(err, eventrules.ErrUnknownType) {
		return verdict{outcome: Unknown}
	}
	return verdict{outcome: Unchanged}
}

// Apply rewrites every stored name the rules rename, inside tx, and returns
// what it did. Running it again changes no row and leaves the journal as it is.
func Apply(tx *gorm.DB, d Dialect) (Report, error) {
	if err := tx.Exec(journalDDL(d)).Error; err != nil {
		return nil, fmt.Errorf("create event_name_migrations: %w", err)
	}
	r := newRun(tx, d, modeApply)
	return r.report, r.stores()
}

// Restore puts back the old value of every journaled rewrite whose store still
// holds the new one. Timeline rows are restored by (old, new) pair, so a row
// the engine wrote canonical after the migration is restored too.
func Restore(tx *gorm.DB, d Dialect) (Report, error) {
	r := newRun(tx, d, modeRestore)
	if err := r.loadJournal(); err != nil {
		return nil, err
	}
	return r.report, r.stores()
}

var errPlanRollback = errors.New("plan rolls back")

// Plan runs Apply in a transaction that is rolled back, so the counts it
// returns are what Apply would do on the database as it is now.
func Plan(db *gorm.DB, d Dialect) (Report, error) {
	var report Report
	err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		if report, err = Apply(tx, d); err != nil {
			return err
		}
		return errPlanRollback
	})
	if err != nil && !errors.Is(err, errPlanRollback) {
		return nil, err
	}
	return report, nil
}

func journalDDL(d Dialect) string {
	return fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
		store       TEXT      NOT NULL,
		row_key     TEXT      NOT NULL,
		field_path  TEXT      NOT NULL,
		old_value   TEXT      NOT NULL,
		new_value   TEXT      NOT NULL,
		status      TEXT      NOT NULL CHECK (status IN ('rewritten', 'unmappable', 'unparseable')),
		row_count   INTEGER   NOT NULL DEFAULT 1,
		migrated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		UNIQUE (store, row_key, field_path)
	)`, d.Journal)
}
