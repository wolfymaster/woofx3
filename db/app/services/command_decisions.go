package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/twitchtv/twirp"
	client "github.com/wolfymaster/woofx3/clients/db"
	"github.com/wolfymaster/woofx3/db/database/models"
	"gorm.io/gorm"
)

// commandAddition is one module command whose steps were added to another
// command, as commands.additions stores it. Steps are the ids they have there.
type commandAddition struct {
	ModuleID   string   `json:"moduleId"`
	ManifestID string   `json:"manifestId"`
	Steps      []string `json:"steps"`
	// Kept is set on a command that was the module's own and that the streamer
	// kept when the module was removed. ModuleContent is then the module's
	// version of it, in the form of Command.ModuleContent.
	Kept          bool   `json:"kept,omitempty"`
	ModuleContent string `json:"moduleContent,omitempty"`
}

func decodeAdditions(additionsJSON string) ([]commandAddition, error) {
	if additionsJSON == "" {
		return nil, nil
	}
	var additions []commandAddition
	if err := json.Unmarshal([]byte(additionsJSON), &additions); err != nil {
		return nil, fmt.Errorf("decode additions: %w", err)
	}
	return additions, nil
}

// presentAdditions is the additions with a step still in stepsJSON. One whose
// steps the streamer removed is left out, so installing the module again asks
// again.
func presentAdditions(additionsJSON, stepsJSON string) ([]*client.CommandAddition, error) {
	additions, err := decodeAdditions(additionsJSON)
	if err != nil || len(additions) == 0 {
		return nil, err
	}
	tasks, err := decodeMergeTasks(stepsJSON)
	if err != nil {
		return nil, err
	}
	ids := taskIDs(tasks)
	var present []*client.CommandAddition
	for _, addition := range additions {
		if slices.ContainsFunc(addition.Steps, func(id string) bool { return slices.Contains(ids, id) }) {
			present = append(present, &client.CommandAddition{ModuleId: addition.ModuleID, ManifestId: addition.ManifestID})
		}
	}
	return present, nil
}

func taskIDs(tasks []mergeTask) []string {
	ids := make([]string, len(tasks))
	for i, task := range tasks {
		ids[i] = taskID(task)
	}
	return ids
}

// ApplyCommandDecisions gives a module's steps to commands that already had
// the names the module wanted. The install calls it once every other step has
// succeeded, so a failed install never has the streamer's steps to restore.
func (s *commandService) ApplyCommandDecisions(ctx context.Context, req *client.ApplyCommandDecisionsRequest) (*client.ResponseStatus, error) {
	if req.ModuleId == "" {
		return nil, twirp.RequiredArgumentError("module_id")
	}
	type applied struct {
		command *models.Command
		change  *commandWorkflowChange
	}
	var done []applied
	err := s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		for _, decision := range req.Decisions {
			m, change, err := s.applyCommandDecision(ctx, tx, req.ModuleId, decision)
			if err != nil {
				return err
			}
			done = append(done, applied{m, change})
		}
		return nil
	})
	if err != nil {
		return nil, twirpError(err)
	}
	for _, a := range done {
		a.change.syncEdges(ctx, s.refRepo, s.logger)
		s.syncCommandEdges(ctx, a.command, a.command.Actions, a.command.CreatedByType, a.command.CreatedByRef)
	}
	return &client.ResponseStatus{
		Code:    client.ResponseStatus_OK,
		Message: fmt.Sprintf("Applied %d command decision(s)", len(done)),
	}, nil
}

func (s *commandService) applyCommandDecision(ctx context.Context, tx *gorm.DB, moduleID string, decision *client.CommandDecision) (*models.Command, *commandWorkflowChange, error) {
	if decision.ManifestId == "" {
		return nil, nil, twirp.RequiredArgumentError("manifest_id")
	}
	id, err := uuid.Parse(decision.CommandId)
	if err != nil {
		return nil, nil, twirp.InvalidArgumentError("command_id", "invalid UUID format")
	}
	m, err := lockCommand(ctx, s.repo.WithDB(tx), id)
	if err != nil {
		return nil, nil, err
	}
	if m.Command != commandName(decision.Command) {
		return nil, nil, twirp.NewErrorf(twirp.FailedPrecondition, "command !%s is now !%s; install again to decide for it", decision.Command, m.Command)
	}
	steps, err := chainActions(decision.ActionsJson)
	if err != nil {
		return nil, nil, twirp.InvalidArgumentError("actions_json", err.Error())
	}

	switch decision.Action {
	case client.CommandDecisionAction_COMMAND_DECISION_ACTION_OVERWRITE:
		m.CreatedByType, m.CreatedByRef, m.ManifestID = "MODULE", moduleID, decision.ManifestId
		m.Additions = "[]"
	case client.CommandDecisionAction_COMMAND_DECISION_ACTION_APPEND:
		if steps, err = s.appendToCommand(ctx, tx, m, moduleID, decision.ManifestId, steps); err != nil {
			return nil, nil, err
		}
	default:
		return nil, nil, twirp.InvalidArgumentError("action", "must be overwrite or append")
	}

	change, err := s.setCommandSteps(ctx, tx, m, steps)
	if err != nil {
		return nil, nil, err
	}
	if err := tx.Save(m).Error; err != nil {
		return nil, nil, err
	}
	protoCmd, err := s.commandProto(ctx, tx, m)
	if err != nil {
		return nil, nil, err
	}
	if err := s.recordCommandContent(ctx, tx, m, protoCmd); err != nil {
		return nil, nil, err
	}
	if err := change.announceIn(ctx, tx, s.publisher); err != nil {
		return nil, nil, err
	}
	return m, change, s.publishCommandIn(ctx, tx, protoCmd, "updated")
}

// appendToCommand is m's steps followed by nextJSON's, and changes m to record
// who added them. m is changed but not saved.
//
// A command that belonged to a module becomes the streamer's, so its own steps
// are recorded as that module's addition: its next upgrade then finds them
// here rather than registering the command again.
func (s *commandService) appendToCommand(ctx context.Context, tx *gorm.DB, m *models.Command, moduleID, manifestID, nextJSON string) (string, error) {
	workflow, err := s.currentWorkflow(ctx, tx, m)
	if err != nil {
		return "", err
	}
	currentJSON := ""
	if workflow != nil {
		currentJSON = workflow.Steps
	} else if currentJSON, err = chainActions(m.Actions); err != nil {
		return "", fmt.Errorf("read the actions of command %q: %w", m.Command, err)
	}
	current, err := decodeMergeTasks(currentJSON)
	if err != nil {
		return "", err
	}
	next, err := decodeMergeTasks(nextJSON)
	if err != nil {
		return "", err
	}
	currentIDs := taskIDs(current)
	merged, err := appendTasks(current, next)
	if errors.Is(err, errNotMergeable) {
		return "", twirp.NewErrorf(twirp.FailedPrecondition, "steps cannot be added to !%s: %v; choose another option for it", m.Command, err)
	}
	if err != nil {
		return "", err
	}

	additions, err := decodeAdditions(m.Additions)
	if err != nil {
		return "", err
	}
	if m.CreatedByType == "MODULE" && m.ManifestID != "" {
		additions = append(additions, commandAddition{ModuleID: m.CreatedByRef, ManifestID: m.ManifestID, Steps: currentIDs})
	}
	additions = append(additions, commandAddition{
		ModuleID:   moduleID,
		ManifestID: manifestID,
		Steps:      taskIDs(merged[len(current):]),
	})
	recorded, err := json.Marshal(additions)
	if err != nil {
		return "", err
	}
	m.Additions = string(recorded)
	m.CreatedByType, m.CreatedByRef, m.ManifestID = "USER", "", ""

	steps, err := json.Marshal(merged)
	if err != nil {
		return "", err
	}
	return string(steps), nil
}
