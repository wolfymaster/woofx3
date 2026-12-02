package eventnames

import (
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// run is one Apply: a walk over every store that renames the names it finds.
type run struct {
	tx     *gorm.DB
	d      Dialect
	report Report
}

func newRun(tx *gorm.DB, d Dialect) *run {
	return &run{tx: tx, d: d, report: Report{}}
}

func (r *run) stores() error {
	steps := []func() error{
		r.triggers, r.workflows, r.commands, r.settings, r.timeline, r.outbox,
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// visitor is the policy of the run for the names of one stored row.
func (r *run) visitor(store string) visitor {
	return func(_, current string) (string, bool, error) {
		v := decide(current)
		r.report.add(store, v.outcome, 1)
		if v.outcome == Rewritten {
			return v.next, true, nil
		}
		return "", false, nil
	}
}

type storedRow struct {
	ID  string
	Raw *string
}

// jsonColumn runs rewrite over one JSON column of every row. A column that
// cannot be read is counted and skipped, so one bad row never fails the batch.
func (r *run) jsonColumn(store, table, column, where, extraSet string,
	rewrite func(raw string, visit visitor) (string, bool, error)) error {
	var rows []storedRow
	query := fmt.Sprintf(`SELECT CAST(id AS TEXT) AS id, %s AS raw FROM %s WHERE %s IS NOT NULL AND %s`,
		column, table, column, where)
	if err := r.tx.Raw(query).Scan(&rows).Error; err != nil {
		return fmt.Errorf("read %s: %w", table, err)
	}
	for _, row := range rows {
		if row.Raw == nil || strings.TrimSpace(*row.Raw) == "" {
			continue
		}
		out, changed, err := rewrite(*row.Raw, r.visitor(store))
		if errors.Is(err, errUnparseable) {
			r.report.add(store, Unparseable, 1)
			continue
		}
		if err != nil {
			return fmt.Errorf("%s %s: %w", table, row.ID, err)
		}
		if !changed {
			continue
		}
		update := fmt.Sprintf(`UPDATE %s SET %s = %s%s WHERE CAST(id AS TEXT) = ?`, table, column, r.d.JSON, extraSet)
		if err := r.tx.Exec(update, out, row.ID).Error; err != nil {
			return fmt.Errorf("write %s %s: %w", table, row.ID, err)
		}
	}
	return nil
}

const setUpdatedAt = ", updated_at = CURRENT_TIMESTAMP"

func (r *run) workflows() error {
	err := r.jsonColumn(storeWorkflows, r.d.Workflows, "trigger", "1 = 1", setUpdatedAt, rewriteTrigger)
	if err != nil {
		return err
	}
	return r.jsonColumn(storeWorkflows, r.d.Workflows, "steps", "1 = 1", setUpdatedAt,
		func(raw string, visit visitor) (string, bool, error) { return rewriteSteps(raw, "steps", visit) })
}

func (r *run) commands() error {
	return r.jsonColumn(storeCommands, r.d.Commands, "actions", "1 = 1", "",
		func(raw string, visit visitor) (string, bool, error) { return rewriteSteps(raw, "actions", visit) })
}

func (r *run) settings() error {
	where := fmt.Sprintf("key = '%s'", selectionSettingKey)
	return r.jsonColumn(storeSettings, r.d.Settings, "value", where, setUpdatedAt, rewriteSelection)
}

type nameRow struct {
	ID    string
	First string
	Other string
}

// columns renames the names in plain text columns of the rows `where` selects.
// second may be empty.
func (r *run) columns(store, table, first, second, where string) error {
	secondSelect := "''"
	if second != "" {
		secondSelect = second
	}
	var rows []nameRow
	query := fmt.Sprintf(`SELECT CAST(id AS TEXT) AS id, %s AS first, %s AS other FROM %s WHERE %s`,
		first, secondSelect, table, where)
	if err := r.tx.Raw(query).Scan(&rows).Error; err != nil {
		return fmt.Errorf("read %s: %w", table, err)
	}
	for _, row := range rows {
		firstNext, firstChanged, err := r.visitor(store)(first, row.First)
		if err != nil {
			return err
		}
		otherNext, otherChanged := "", false
		if second != "" {
			if otherNext, otherChanged, err = r.visitor(store)(second, row.Other); err != nil {
				return err
			}
		}
		if !firstChanged && !otherChanged {
			continue
		}
		sets, args := []string{}, []any{}
		if firstChanged {
			sets, args = append(sets, first+" = ?"), append(args, firstNext)
		}
		if otherChanged {
			sets, args = append(sets, second+" = ?"), append(args, otherNext)
		}
		args = append(args, row.ID)
		update := fmt.Sprintf(`UPDATE %s SET %s WHERE CAST(id AS TEXT) = ?`, table, strings.Join(sets, ", "))
		if err := r.tx.Exec(update, args...).Error; err != nil {
			return fmt.Errorf("write %s %s: %w", table, row.ID, err)
		}
	}
	return nil
}

func (r *run) triggers() error {
	return r.columns(storeTriggers, r.d.Triggers, "event", "", "1 = 1")
}

func (r *run) outbox() error {
	return r.columns(storeOutbox, r.d.Outbox, "event_type", "nats_subject", "status IN "+outboxPendingStatuses)
}

type countedName struct {
	Name  string
	Total int
}

// timeline renames event types with one statement however many rows hold them.
func (r *run) timeline() error {
	renames := map[string]string{}
	var names []countedName
	query := fmt.Sprintf(`SELECT event_type AS name, COUNT(*) AS total FROM %s GROUP BY event_type ORDER BY event_type`, r.d.Timeline)
	if err := r.tx.Raw(query).Scan(&names).Error; err != nil {
		return fmt.Errorf("read %s: %w", r.d.Timeline, err)
	}
	for _, found := range names {
		v := decide(found.Name)
		r.report.add(storeTimeline, v.outcome, found.Total)
		if v.outcome == Rewritten {
			renames[found.Name] = v.next
		}
	}
	if len(renames) == 0 {
		return nil
	}
	cases, caseArgs, inMarks, inArgs := []string{}, []any{}, []string{}, []any{}
	for name, next := range renames {
		cases = append(cases, "WHEN ? THEN ?")
		caseArgs = append(caseArgs, name, next)
		inMarks = append(inMarks, "?")
		inArgs = append(inArgs, name)
	}
	update := fmt.Sprintf(`UPDATE %s SET event_type = CASE event_type %s ELSE event_type END WHERE event_type IN (%s)`,
		r.d.Timeline, strings.Join(cases, " "), strings.Join(inMarks, ", "))
	if err := r.tx.Exec(update, append(caseArgs, inArgs...)...).Error; err != nil {
		return fmt.Errorf("rename %s: %w", r.d.Timeline, err)
	}
	return nil
}
