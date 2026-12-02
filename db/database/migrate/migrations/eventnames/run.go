package eventnames

import (
	"errors"
	"fmt"
	"strings"

	"github.com/wolfymaster/woofx3/common/eventrules"
	"gorm.io/gorm"
)

type mode int

const (
	modeApply mode = iota
	modeRestore
)

type journalEntry struct {
	Store     string
	RowKey    string
	FieldPath string
	OldValue  string
	NewValue  string
	RowCount  int
}

// run is one Apply or Restore: the store walks are the same, only what a
// visited name turns into differs.
type run struct {
	tx      *gorm.DB
	d       Dialect
	mode    mode
	report  Report
	catalog eventrules.Catalog
	journal []journalEntry
}

func newRun(tx *gorm.DB, d Dialect, m mode) *run {
	return &run{tx: tx, d: d, mode: m, report: Report{}, catalog: eventrules.StaticCatalog()}
}

func (r *run) loadJournal() error {
	err := r.tx.Raw(fmt.Sprintf(
		`SELECT store, row_key, field_path, old_value, new_value, row_count FROM %s WHERE status = 'rewritten' ORDER BY store, row_key, field_path`,
		r.d.Journal,
	)).Scan(&r.journal).Error
	if err != nil {
		return fmt.Errorf("read event_name_migrations: %w", err)
	}
	return nil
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

func (r *run) record(entry journalEntry, status Outcome) error {
	err := r.tx.Exec(fmt.Sprintf(`INSERT INTO %[1]s AS j (store, row_key, field_path, old_value, new_value, status, row_count)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (store, row_key, field_path) DO UPDATE SET
			old_value = excluded.old_value, new_value = excluded.new_value, status = excluded.status,
			row_count = excluded.row_count, migrated_at = CURRENT_TIMESTAMP
		WHERE j.old_value <> excluded.old_value OR j.new_value <> excluded.new_value
			OR j.status <> excluded.status OR j.row_count <> excluded.row_count`, r.d.Journal),
		entry.Store, entry.RowKey, entry.FieldPath, entry.OldValue, entry.NewValue, string(status), entry.RowCount,
	).Error
	if err != nil {
		return fmt.Errorf("journal %s %s: %w", entry.Store, entry.RowKey, err)
	}
	return nil
}

// visitor is the policy of the run for the names of one stored row.
func (r *run) visitor(store, rowKey string) visitor {
	return func(path, current string) (string, bool, error) {
		if r.mode == modeRestore {
			return r.restored(store, rowKey, path, current)
		}
		v := decide(r.catalog, current)
		r.report.add(store, v.outcome, 1)
		entry := journalEntry{Store: store, RowKey: rowKey, FieldPath: path, OldValue: current, NewValue: v.next, RowCount: 1}
		switch v.outcome {
		case Rewritten:
			if strings.HasPrefix(path, "shown") || strings.HasPrefix(path, "hidden") {
				entry.FieldPath = path + ":" + current
			}
			return v.next, true, r.record(entry, Rewritten)
		case Unmappable:
			return "", false, r.record(entry, Unmappable)
		}
		return "", false, nil
	}
}

// restored finds the journaled old value of a name the store holds now. A
// selection path is the list name; its journal path is the list and the old
// name.
func (r *run) restored(store, rowKey, path, current string) (string, bool, error) {
	for _, entry := range r.journal {
		if entry.Store == store && entry.RowKey == rowKey && entry.NewValue == current &&
			(entry.FieldPath == path || strings.HasPrefix(entry.FieldPath, path+":")) {
			r.report.add(store, Rewritten, 1)
			return entry.OldValue, true, nil
		}
	}
	return "", false, nil
}

type storedRow struct {
	ID  string
	Raw *string
}

// jsonColumn runs rewrite over one JSON column of every row. A column that
// cannot be read is journaled and skipped, so one bad row never fails the batch.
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
		out, changed, err := rewrite(*row.Raw, r.visitor(store, row.ID))
		if errors.Is(err, errUnparseable) {
			if r.mode == modeApply {
				r.report.add(store, Unparseable, 1)
				entry := journalEntry{Store: store, RowKey: row.ID, FieldPath: column, OldValue: *row.Raw, RowCount: 1}
				if err := r.record(entry, Unparseable); err != nil {
					return err
				}
			}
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
		firstNext, firstChanged, err := r.visitor(store, row.ID)(first, row.First)
		if err != nil {
			return err
		}
		otherNext, otherChanged := "", false
		if second != "" {
			if otherNext, otherChanged, err = r.visitor(store, row.ID)(second, row.Other); err != nil {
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
// The journal keeps one row per pair, with the number of rows it covered.
func (r *run) timeline() error {
	renames := map[string]string{}
	counts := map[string]int{}
	if r.mode == modeRestore {
		for _, entry := range r.journal {
			if entry.Store == storeTimeline {
				renames[entry.NewValue] = entry.OldValue
			}
		}
	}
	var names []countedName
	query := fmt.Sprintf(`SELECT event_type AS name, COUNT(*) AS total FROM %s GROUP BY event_type ORDER BY event_type`, r.d.Timeline)
	if err := r.tx.Raw(query).Scan(&names).Error; err != nil {
		return fmt.Errorf("read %s: %w", r.d.Timeline, err)
	}
	for _, found := range names {
		if r.mode == modeRestore {
			if _, ok := renames[found.Name]; ok {
				counts[found.Name] = found.Total
			}
			continue
		}
		v := decide(r.catalog, found.Name)
		r.report.add(storeTimeline, v.outcome, found.Total)
		if v.outcome == Rewritten {
			renames[found.Name] = v.next
			counts[found.Name] = found.Total
		}
	}
	if r.mode == modeRestore {
		for _, total := range counts {
			r.report.add(storeTimeline, Rewritten, total)
		}
	}
	if len(counts) == 0 {
		return nil
	}
	cases, caseArgs, inMarks, inArgs := []string{}, []any{}, []string{}, []any{}
	for name := range counts {
		cases = append(cases, "WHEN ? THEN ?")
		caseArgs = append(caseArgs, name, renames[name])
		inMarks = append(inMarks, "?")
		inArgs = append(inArgs, name)
	}
	update := fmt.Sprintf(`UPDATE %s SET event_type = CASE event_type %s ELSE event_type END WHERE event_type IN (%s)`,
		r.d.Timeline, strings.Join(cases, " "), strings.Join(inMarks, ", "))
	if err := r.tx.Exec(update, append(caseArgs, inArgs...)...).Error; err != nil {
		return fmt.Errorf("rename %s: %w", r.d.Timeline, err)
	}
	if r.mode == modeApply {
		for name, total := range counts {
			entry := journalEntry{Store: storeTimeline, RowKey: name, FieldPath: "event_type", OldValue: name, NewValue: renames[name], RowCount: total}
			if err := r.record(entry, Rewritten); err != nil {
				return err
			}
		}
	}
	return nil
}
