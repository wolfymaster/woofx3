package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/twitchtv/twirp"
	client "github.com/wolfymaster/woofx3/clients/db"
	"github.com/wolfymaster/woofx3/db/database/models"
	"gorm.io/gorm"
)

// ownerModule is the created_by_type of a row a module registered.
const ownerModule = "MODULE"

// workflowContentFields is what a streamer edits in a workflow. Whether it is
// on and which groups hold it are not part of it.
type workflowContentFields struct {
	Name    string `json:"name"`
	Steps   any    `json:"steps"`
	Trigger any    `json:"trigger"`
}

// workflowContent is a workflow's editable content in the form
// WorkflowDefinition.ModuleContent stores. The trigger's order is left out: the
// engine assigns it.
func workflowContent(name, stepsJSON, triggerJSON string) (string, error) {
	content := workflowContentFields{Name: name}
	if err := json.Unmarshal([]byte(stepsJSON), &content.Steps); err != nil {
		return "", fmt.Errorf("read steps: %w", err)
	}
	if err := json.Unmarshal([]byte(triggerJSON), &content.Trigger); err != nil {
		return "", fmt.Errorf("read trigger: %w", err)
	}
	if trigger, ok := content.Trigger.(map[string]any); ok {
		delete(trigger, "order")
	}
	written, err := json.Marshal(content)
	if err != nil {
		return "", fmt.Errorf("write content: %w", err)
	}
	return string(written), nil
}

// workflowEdited reports whether the streamer changed a module's workflow. One
// that cannot be compared counts as edited, so nothing replaces or deletes it
// unasked.
func workflowEdited(wf *models.WorkflowDefinition) bool {
	content, err := workflowContent(wf.Name, wf.Steps, wf.Trigger)
	return err != nil || !equalJSON(content, wf.ModuleContent)
}

func equalJSON(a, b string) bool {
	var left, right any
	if json.Unmarshal([]byte(a), &left) != nil || json.Unmarshal([]byte(b), &right) != nil {
		return false
	}
	return reflect.DeepEqual(left, right)
}

// registerModuleWorkflow stores a workflow a module declares and returns the
// stored row. One the streamer edited stays as they left it: only the module's
// own version, kept beside it, moves.
func (s *workflowService) registerModuleWorkflow(ctx context.Context, wf *models.WorkflowDefinition) (*models.WorkflowDefinition, error) {
	content, err := workflowContent(wf.Name, wf.Steps, wf.Trigger)
	if err != nil {
		return nil, err
	}
	wf.ModuleContent = content
	registered := wf
	err = s.executionRepo.Transaction(func(tx *gorm.DB) error {
		workflows := s.workflowRepo.WithDB(tx)
		stored, err := workflows.LockModuleWorkflow(ctx, wf.CreatedByRef, wf.ManifestID)
		if err != nil {
			return fmt.Errorf("read the registered workflow: %w", err)
		}
		if stored == nil {
			kept, err := s.standInFor(ctx, tx, wf.CreatedByRef, wf.ManifestID, content)
			if err != nil || kept != nil {
				registered = kept
				return err
			}
		}
		if stored != nil && workflowEdited(stored) {
			registered = stored
			return workflows.SetModuleContent(ctx, stored, content)
		}
		return workflows.Upsert(ctx, wf)
	})
	if err != nil {
		return nil, err
	}
	return registered, nil
}

// standInFor finds the workflow the streamer kept in place of a module's, and
// records content as the module's version of it. Nil when there is none.
func (s *workflowService) standInFor(ctx context.Context, tx *gorm.DB, moduleID, manifestID, content string) (*models.WorkflowDefinition, error) {
	var rows []*models.WorkflowDefinition
	if err := tx.WithContext(ctx).Where("kept_from <> ''").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list kept workflows: %w", err)
	}
	for _, row := range rows {
		kept, err := decodeList[keptItem]("kept_from", row.KeptFrom)
		if err != nil {
			return nil, fmt.Errorf("workflow %s: %w", row.ID, err)
		}
		i := slices.IndexFunc(kept, func(k keptItem) bool { return k.ModuleID == moduleID && k.ManifestID == manifestID })
		if i < 0 {
			continue
		}
		kept[i].ModuleContent = content
		if row.KeptFrom, err = encodeList("kept_from", kept); err != nil {
			return nil, err
		}
		if err := tx.WithContext(ctx).Model(row).UpdateColumn("kept_from", row.KeptFrom).Error; err != nil {
			return nil, fmt.Errorf("record the module's version of workflow %s: %w", row.ID, err)
		}
		return row, nil
	}
	return nil, nil
}

// commandContentFields is what a streamer edits in a command. Whether it is on
// is not part of it.
type commandContentFields struct {
	Command         string   `json:"command"`
	Steps           any      `json:"steps"`
	Cooldown        int32    `json:"cooldown"`
	Priority        int32    `json:"priority"`
	ArgumentPattern string   `json:"argumentPattern"`
	Visibility      string   `json:"visibility"`
	GroupIDs        []string `json:"groupIds"`
	Usernames       []string `json:"usernames"`
}

// commandContent is a command's editable content in the form
// Command.ModuleContent stores.
func commandContent(cmd *client.Command) (string, error) {
	content := commandContentFields{
		Command:         cmd.Command,
		Cooldown:        cmd.Cooldown,
		Priority:        cmd.Priority,
		ArgumentPattern: cmd.ArgumentPattern,
		Visibility:      cmd.Visibility,
		GroupIDs:        slices.Sorted(slices.Values(cmd.GroupIds)),
		Usernames:       slices.Sorted(slices.Values(cmd.Usernames)),
	}
	steps := cmd.StepsJson
	if steps == "" {
		steps = "[]"
	}
	if err := json.Unmarshal([]byte(steps), &content.Steps); err != nil {
		return "", fmt.Errorf("read the steps of command %q: %w", cmd.Command, err)
	}
	written, err := json.Marshal(content)
	if err != nil {
		return "", fmt.Errorf("write the content of command %q: %w", cmd.Command, err)
	}
	return string(written), nil
}

// commandEdited reports whether the streamer changed a module's command, with
// the same rule for one that cannot be compared as workflowEdited.
func commandEdited(cmd *client.Command, moduleContent string) bool {
	content, err := commandContent(cmd)
	return err != nil || !equalJSON(content, moduleContent)
}

// recordCommandContent keeps a module's command as it now is as the module's
// version. A streamer's own command has none.
func (s *commandService) recordCommandContent(ctx context.Context, tx *gorm.DB, cmd *models.Command, now *client.Command) error {
	if cmd.CreatedByType != ownerModule {
		return nil
	}
	content, err := commandContent(now)
	if err != nil {
		return err
	}
	cmd.ModuleContent = content
	res := tx.WithContext(ctx).Model(&models.Command{}).
		Where("id = ?", cmd.ID).
		UpdateColumn("module_content", content)
	if res.Error == nil && res.RowsAffected != 1 {
		return fmt.Errorf("record the module's version of command %q: %d rows matched", cmd.Command, res.RowsAffected)
	}
	return res.Error
}

// requireModuleOrigin refuses a record_only request that does not name one row
// a module registered.
func requireModuleOrigin(createdByType, createdByRef, manifestID string) error {
	switch {
	case createdByType != ownerModule:
		return twirp.InvalidArgumentError("created_by_type", "must be MODULE when record_only is set")
	case createdByRef == "":
		return twirp.RequiredArgumentError("created_by_ref")
	case manifestID == "":
		return twirp.RequiredArgumentError("manifest_id")
	}
	return nil
}

// recordModuleWorkflow handles CreateWorkflowRequest.record_only.
func (s *workflowService) recordModuleWorkflow(ctx context.Context, req *client.CreateWorkflowRequest) (*client.WorkflowResponse, error) {
	if err := requireModuleOrigin(req.CreatedByType, req.CreatedByRef, req.ManifestId); err != nil {
		return nil, err
	}
	content, err := workflowContent(req.Name, req.StepsJson, req.TriggerJson)
	if err != nil {
		return nil, twirp.InvalidArgumentError("steps_json", err.Error())
	}
	err = s.executionRepo.Transaction(func(tx *gorm.DB) error {
		workflows := s.workflowRepo.WithDB(tx)
		stored, err := workflows.LockModuleWorkflow(ctx, req.CreatedByRef, req.ManifestId)
		if err != nil || stored == nil || stored.ModuleContent != "" {
			return err
		}
		return workflows.SetModuleContent(ctx, stored, content)
	})
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("record the module's version of workflow %s: %w", req.ManifestId, err))
	}
	return &client.WorkflowResponse{Status: &client.ResponseStatus{
		Code:    client.ResponseStatus_OK,
		Message: "Module version recorded",
	}}, nil
}

// recordModuleCommand handles CreateCommandRequest.record_only.
func (s *commandService) recordModuleCommand(ctx context.Context, req *client.CreateCommandRequest) (*client.CommandResponse, error) {
	if err := requireModuleOrigin(req.CreatedByType, req.CreatedByRef, req.ManifestId); err != nil {
		return nil, err
	}
	steps, err := chainActions(defaultActionsJSON(req.ActionsJson))
	if err != nil {
		return nil, twirp.InvalidArgumentError("actions_json", err.Error())
	}
	name := commandName(req.Command)
	registered := &client.Command{
		Command:         name,
		StepsJson:       steps,
		Cooldown:        req.Cooldown,
		Priority:        req.Priority,
		ArgumentPattern: req.ArgumentPattern,
		Visibility:      req.Visibility,
		GroupIds:        req.GroupIds,
		Usernames:       req.Usernames,
	}
	stored, err := s.registeredCommand(ctx, req.CreatedByRef, req.ManifestId, name)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if err := s.recordKeptCommand(ctx, req.CreatedByRef, req.ManifestId, registered); err != nil {
			return nil, twirpError(err)
		}
		// The streamer may have deleted the command since it was registered.
		return &client.CommandResponse{Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "No such command; nothing recorded",
		}}, nil
	}
	if err != nil {
		return nil, twirpError(err)
	}
	err = s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		locked, err := lockCommand(ctx, s.repo.WithDB(tx), stored.ID)
		if err != nil || locked.ModuleContent != "" {
			return err
		}
		return s.recordCommandContent(ctx, tx, locked, registered)
	})
	if err != nil {
		return nil, twirpError(err)
	}
	return &client.CommandResponse{Status: &client.ResponseStatus{
		Code:    client.ResponseStatus_OK,
		Message: "Module version recorded",
	}}, nil
}

// recordKeptCommand records a module's version of the command the streamer kept
// in its place, if they kept one.
func (s *commandService) recordKeptCommand(ctx context.Context, moduleID, manifestID string, registered *client.Command) error {
	content, err := commandContent(registered)
	if err != nil {
		return err
	}
	return s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		var rows []*models.Command
		if err := tx.Where("additions <> '[]'").Find(&rows).Error; err != nil {
			return fmt.Errorf("list kept commands: %w", err)
		}
		for _, row := range rows {
			additions, err := decodeAdditions(row.Additions)
			if err != nil {
				return fmt.Errorf("command %q: %w", row.Command, err)
			}
			i := slices.IndexFunc(additions, func(a commandAddition) bool {
				return a.ModuleID == moduleID && a.ManifestID == manifestID && a.Kept
			})
			if i < 0 {
				continue
			}
			additions[i].ModuleContent = content
			written, err := json.Marshal(additions)
			if err != nil {
				return fmt.Errorf("write additions: %w", err)
			}
			return tx.Model(row).UpdateColumn("additions", string(written)).Error
		}
		return nil
	})
}
