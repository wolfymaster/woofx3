package commandnames

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// Renamed is a command Separate gave another name.
type Renamed struct {
	From string
	To   string
}

// Separate leaves one command per name. The one chat runs keeps the name and
// its grants: the enabled one, and of several the oldest. Every other is
// disabled and called "<name>-2" or the next free number, along with the
// workflow it runs. It starts without grants, since those rows are keyed by
// name and cannot be told apart. Running it again finds nothing to change.
func Separate(tx *gorm.DB, tables Tables) ([]Renamed, error) {
	var commands []command
	err := tx.Raw(fmt.Sprintf(
		`SELECT id, command, workflow_id FROM %s ORDER BY CASE WHEN enabled THEN 0 ELSE 1 END, created_at, id`, tables.Commands)).
		Scan(&commands).Error
	if err != nil {
		return nil, fmt.Errorf("list commands: %w", err)
	}

	taken := make(map[string]bool, len(commands))
	for _, c := range commands {
		taken[c.Command] = true
	}
	kept := make(map[string]bool, len(commands))
	var renamed []Renamed
	for _, c := range commands {
		if !kept[c.Command] {
			kept[c.Command] = true
			continue
		}
		name := freeName(c.Command, taken)
		taken[name] = true
		err := tx.Exec(fmt.Sprintf(`UPDATE %s SET command = ?, enabled = ? WHERE id = ?`, tables.Commands), name, false, c.ID).Error
		if err != nil {
			return nil, fmt.Errorf("rename command %q: %w", c.Command, err)
		}
		// Rows a deleted command left behind under the new name would grant this one.
		err = tx.Exec(fmt.Sprintf(`DELETE FROM %s WHERE ptype = 'p' AND v1 = ?`, tables.Permissions), "command/"+name).Error
		if err != nil {
			return nil, fmt.Errorf("clear the grants of command %q: %w", name, err)
		}
		if c.WorkflowID != nil {
			if err := renameWorkflow(tx, tables, *c.WorkflowID, c.Command, name); err != nil {
				return nil, err
			}
		}
		renamed = append(renamed, Renamed{From: c.Command, To: name})
	}
	return renamed, nil
}

// freeName is the first of "<name>-2", "<name>-3" and so on nothing holds. The
// column holds 255 characters, so a longer name is cut to leave room.
func freeName(name string, taken map[string]bool) string {
	base := []rune(name)
	if len(base) > 240 {
		base = base[:240]
	}
	for n := 2; ; n++ {
		if candidate := fmt.Sprintf("%s-%d", string(base), n); !taken[candidate] {
			return candidate
		}
	}
}

// renameWorkflow names a command's workflow after it and starts it from the
// new name's event.
func renameWorkflow(tx *gorm.DB, tables Tables, id, from, to string) error {
	var trigger *string
	err := tx.Raw(fmt.Sprintf(`SELECT CAST("trigger" AS TEXT) FROM %s WHERE id = ?`, tables.Workflows), id).Scan(&trigger).Error
	if err != nil {
		return fmt.Errorf("read the workflow of command %q: %w", from, err)
	}
	if trigger != nil {
		event := func(name string) string { return `"command.` + strings.TrimPrefix(name, "!") + `.invoked"` }
		*trigger = strings.Replace(*trigger, event(from), event(to), 1)
	}
	err = tx.Exec(fmt.Sprintf(`UPDATE %s SET name = ?, "trigger" = %s WHERE id = ?`, tables.Workflows, tables.JSON), "!"+to, trigger, id).Error
	if err != nil {
		return fmt.Errorf("rename the workflow of command %q: %w", from, err)
	}
	return nil
}
