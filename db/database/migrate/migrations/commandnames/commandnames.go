// Package commandnames repairs stored command names: Lowercase puts them in the
// only form the engine writes and compares them in, and Separate leaves one
// command per name. Shared by the postgres and sqlite
// migrations.
package commandnames

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// Tables names the tables the migration reads and writes, qualified as the
// dialect needs.
type Tables struct {
	Commands    string
	Permissions string
	Workflows   string
	// JSON is the placeholder a JSON column takes its value through: postgres
	// stores JSONB and needs the text cast, sqlite stores TEXT. Lowercase
	// writes no JSON and leaves it empty.
	JSON string
}

type command struct {
	ID         string
	Command    string
	WorkflowID *string
}

// Lowercase renames every command whose name is not in lowercase, along with
// the policy rows that grant it and the workflow it runs. It returns the old
// names. Running it again finds nothing to change.
//
// Commands whose names differ only in case end up sharing one name, and so one
// set of policy rows. The oldest is the one chat runs, so only its grants are
// kept: merging them would let chatters granted the other command run this one.
func Lowercase(tx *gorm.DB, tables Tables) ([]string, error) {
	var commands []command
	err := tx.Raw(fmt.Sprintf(`SELECT id, command, workflow_id FROM %s ORDER BY created_at, id`, tables.Commands)).
		Scan(&commands).Error
	if err != nil {
		return nil, fmt.Errorf("list commands: %w", err)
	}

	running := make(map[string]string, len(commands))
	for _, c := range commands {
		if name := strings.ToLower(c.Command); running[name] == "" {
			running[name] = c.Command
		}
	}
	for _, c := range commands {
		if c.Command == running[strings.ToLower(c.Command)] {
			continue
		}
		err := tx.Exec(fmt.Sprintf(`DELETE FROM %s WHERE ptype = 'p' AND v1 = ?`, tables.Permissions), "command/"+c.Command).Error
		if err != nil {
			return nil, fmt.Errorf("remove the grants of shadowed command %q: %w", c.Command, err)
		}
	}

	var renamed []string
	for _, c := range commands {
		name := strings.ToLower(c.Command)
		if name == c.Command {
			continue
		}
		if err := tx.Exec(fmt.Sprintf(`UPDATE %s SET command = ? WHERE id = ?`, tables.Commands), name, c.ID).Error; err != nil {
			return nil, fmt.Errorf("rename command %q: %w", c.Command, err)
		}
		err := tx.Exec(fmt.Sprintf(`UPDATE %s SET v1 = ? WHERE ptype = 'p' AND v1 = ?`, tables.Permissions),
			"command/"+name, "command/"+c.Command).Error
		if err != nil {
			return nil, fmt.Errorf("rename the grants of command %q: %w", c.Command, err)
		}
		if c.WorkflowID != nil {
			err := tx.Exec(fmt.Sprintf(`UPDATE %s SET name = ? WHERE id = ?`, tables.Workflows), "!"+name, *c.WorkflowID).Error
			if err != nil {
				return nil, fmt.Errorf("rename the workflow of command %q: %w", c.Command, err)
			}
		}
		renamed = append(renamed, c.Command)
	}
	return renamed, nil
}
