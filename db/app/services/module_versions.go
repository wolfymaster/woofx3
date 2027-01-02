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
	repo "github.com/wolfymaster/woofx3/db/database/repository"
	"gorm.io/gorm"
)

func (s *moduleRemovalService) ListModuleVersions(ctx context.Context, req *client.ListModuleVersionsRequest) (*client.ListModuleVersionsResponse, error) {
	versions, err := s.versions(ctx, req.ModuleId)
	if err != nil {
		return nil, removalError("list the versions in use", err)
	}
	return &client.ListModuleVersionsResponse{Status: okStatus("Versions listed"), Versions: versions}, nil
}

func (s *moduleRemovalService) versions(ctx context.Context, moduleID string) ([]*client.ModuleVersion, error) {
	if _, err := s.installedModule(ctx, s.db, moduleID); err != nil {
		return nil, err
	}
	var out []*client.ModuleVersion

	var workflows []*models.WorkflowDefinition
	if err := s.db.WithContext(ctx).Where("kept_from <> '' OR (created_by_type = ? AND created_by_ref = ?)", ownerModule, moduleID).
		Order("name, id").Find(&workflows).Error; err != nil {
		return nil, fmt.Errorf("list workflows: %w", err)
	}
	for _, wf := range workflows {
		from, err := moduleVersionOfWorkflow(wf, moduleID)
		if err != nil {
			return nil, fmt.Errorf("workflow %s: %w", wf.ID, err)
		}
		if from == nil {
			continue
		}
		out = append(out, &client.ModuleVersion{
			Type: itemWorkflow, Id: wf.ID.String(), Name: plainName(wf.Name, moduleID), ManifestId: from.ManifestID,
			CanSwap: from.ModuleContent != "" && !from.Joined,
		})
	}

	commands, err := s.commands.repo.List(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("list commands: %w", err)
	}
	for _, cmd := range commands {
		from, err := s.moduleVersionOfCommand(ctx, s.db, cmd, moduleID)
		if err != nil {
			return nil, fmt.Errorf("command %q: %w", cmd.Command, err)
		}
		if from == nil {
			continue
		}
		out = append(out, &client.ModuleVersion{
			Type: itemCommand, Id: cmd.ID.String(), Name: "!" + cmd.Command, ManifestId: from.ManifestID,
			CanSwap: from.ModuleContent != "" && !from.Joined,
		})
	}
	return out, nil
}

// moduleVersionOfWorkflow is the module's version of a workflow the streamer
// changed or kept, or nil when the workflow is not one of the module's or is
// as the module has it.
func moduleVersionOfWorkflow(wf *models.WorkflowDefinition, moduleID string) (*keptItem, error) {
	if wf.CreatedByType == ownerModule {
		if wf.CreatedByRef != moduleID || !workflowEdited(wf) {
			return nil, nil
		}
		return &keptItem{ModuleID: moduleID, ManifestID: wf.ManifestID, ModuleContent: wf.ModuleContent}, nil
	}
	kept, err := decodeList[keptItem]("kept_from", wf.KeptFrom)
	if err != nil {
		return nil, err
	}
	at := slices.IndexFunc(kept, func(k keptItem) bool { return k.ModuleID == moduleID })
	if at < 0 {
		return nil, nil
	}
	return &kept[at], nil
}

// moduleVersionOfCommand is moduleVersionOfWorkflow for a command.
func (s *moduleRemovalService) moduleVersionOfCommand(ctx context.Context, tx *gorm.DB, cmd *models.Command, moduleID string) (*keptItem, error) {
	if cmd.CreatedByType == ownerModule {
		if cmd.CreatedByRef != moduleID {
			return nil, nil
		}
		proto, err := s.commands.commandProto(ctx, tx, cmd)
		if err != nil || !commandEdited(proto, cmd.ModuleContent) {
			return nil, err
		}
		return &keptItem{ModuleID: moduleID, ManifestID: cmd.ManifestID, ModuleContent: cmd.ModuleContent}, nil
	}
	additions, err := decodeAdditions(cmd.Additions)
	if err != nil {
		return nil, err
	}
	for _, addition := range additions {
		if addition.ModuleID == moduleID && addition.Kept {
			return &keptItem{ModuleID: moduleID, ManifestID: addition.ManifestID, ModuleContent: addition.ModuleContent, Joined: len(additions) > 1}, nil
		}
	}
	return nil, nil
}

func (s *moduleRemovalService) UseModuleVersion(ctx context.Context, req *client.UseModuleVersionRequest) (*client.ResponseStatus, error) {
	id, err := uuid.Parse(req.Id)
	if err != nil {
		return nil, twirp.InvalidArgumentError("id", "invalid UUID format")
	}
	sync := func() {}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := s.installedModule(ctx, tx, req.ModuleId); err != nil {
			return err
		}
		var err error
		switch req.Type {
		case itemWorkflow:
			sync, err = s.useModuleWorkflow(ctx, tx, req.ModuleId, id)
		case itemCommand:
			sync, err = s.useModuleCommand(ctx, tx, req.ModuleId, id)
		default:
			return twirp.InvalidArgumentError("type", "must be workflow or command")
		}
		return err
	})
	if err != nil {
		return nil, removalError("use the module's version", err)
	}
	sync()
	if req.Type == itemCommand {
		if err := s.commands.reloadPolicy(); err != nil {
			return nil, removalError("reload permissions", err)
		}
	}
	return okStatus("The module's version is in use"), nil
}

// swappable refuses an item the module's version cannot take the place of.
func swappable(from *keptItem) error {
	switch {
	case from == nil:
		return twirp.NewError(twirp.FailedPrecondition, "the module's version is already in use")
	case from.Joined:
		return twirp.NewError(twirp.FailedPrecondition, "it now holds other steps too")
	case from.ModuleContent == "":
		return twirp.NewError(twirp.FailedPrecondition, "the module's version is not known")
	}
	return nil
}

func (s *moduleRemovalService) useModuleWorkflow(ctx context.Context, tx *gorm.DB, moduleID string, id uuid.UUID) (func(), error) {
	rows, err := repo.NewWorkflowGroupRepository(tx).LockWorkflows(ctx, []uuid.UUID{id})
	if err != nil {
		return nil, fmt.Errorf("lock workflow: %w", err)
	}
	if len(rows) != 1 {
		return nil, twirp.NotFoundError("workflow not found")
	}
	wf := rows[0]
	from, err := moduleVersionOfWorkflow(wf, moduleID)
	if err != nil {
		return nil, err
	}
	if err := swappable(from); err != nil {
		return nil, err
	}
	var content struct {
		Name    string          `json:"name"`
		Steps   json.RawMessage `json:"steps"`
		Trigger map[string]any  `json:"trigger"`
	}
	if err := json.Unmarshal([]byte(from.ModuleContent), &content); err != nil {
		return nil, fmt.Errorf("read the module's version: %w", err)
	}
	if order := workflowOrder(wf); order != nil {
		content.Trigger["order"] = *order
	}
	trigger, err := json.Marshal(content.Trigger)
	if err != nil {
		return nil, fmt.Errorf("write trigger: %w", err)
	}
	wf.Name, wf.Steps, wf.Trigger = content.Name, string(content.Steps), string(trigger)
	wf.CreatedByType, wf.CreatedByRef, wf.ManifestID, wf.ModuleContent = ownerModule, moduleID, from.ManifestID, from.ModuleContent
	wf.KeptFrom, wf.WaitingFor = "", ""
	wf.Revision++
	return s.saveWorkflow(ctx, tx, wf)
}

func (s *moduleRemovalService) useModuleCommand(ctx context.Context, tx *gorm.DB, moduleID string, id uuid.UUID) (func(), error) {
	cmd, err := lockCommand(ctx, s.commands.repo.WithDB(tx), id)
	if err != nil {
		return nil, err
	}
	from, err := s.moduleVersionOfCommand(ctx, tx, cmd, moduleID)
	if err != nil {
		return nil, err
	}
	if err := swappable(from); err != nil {
		return nil, err
	}
	var content struct {
		commandContentFields
		Steps json.RawMessage `json:"steps"`
	}
	if err := json.Unmarshal([]byte(from.ModuleContent), &content); err != nil {
		return nil, fmt.Errorf("read the module's version: %w", err)
	}
	visibility, err := models.ParseCommandVisibility(content.Visibility)
	if err != nil {
		return nil, fmt.Errorf("read the module's version: %w", err)
	}
	if err := requireFreeName(ctx, s.commands.repo.WithDB(tx), content.Command, cmd.ID); err != nil {
		return nil, err
	}
	if err := s.commands.casbinRepo.WithDB(tx).RemoveAllPTypeForObject(ctx, "command/"+cmd.Command); err != nil {
		return nil, err
	}
	cmd.Command, cmd.Cooldown, cmd.Priority = content.Command, int(content.Cooldown), int(content.Priority)
	cmd.ArgumentPattern, cmd.Visibility = content.ArgumentPattern, visibility
	cmd.CreatedByType, cmd.CreatedByRef, cmd.ManifestID, cmd.ModuleContent = ownerModule, moduleID, from.ManifestID, from.ModuleContent
	cmd.Additions, cmd.WaitingFor = "[]", ""
	change, err := s.commands.setCommandSteps(ctx, tx, cmd, string(content.Steps))
	if err != nil {
		return nil, err
	}
	if err := s.commands.writeCommandPermissions(ctx, tx, cmd, content.GroupIDs, content.Usernames); err != nil {
		return nil, err
	}
	return s.saveCommand(ctx, tx, cmd, change)
}

func (s *moduleRemovalService) RestoreModuleItems(ctx context.Context, req *client.RestoreModuleItemsRequest) (*client.ResponseStatus, error) {
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		module, err := s.installedModule(ctx, tx, req.ModuleId)
		if err != nil {
			return err
		}
		if err := s.resumeCommands(ctx, tx, req.ModuleId); err != nil {
			return err
		}
		if err := s.resumeWorkflows(ctx, tx, req.ModuleId); err != nil {
			return err
		}
		return s.announceInstances(ctx, tx, module, "created")
	})
	if err != nil {
		return nil, removalError("restore what waited for the module", err)
	}
	return okStatus("Module items restored"), nil
}

// RestoreWaitingItems restores what waits for a module that is installed. Run
// at startup: an install that stopped before its own restore would otherwise
// leave items off that nobody can switch on. A module that fails is in the
// returned error and the rest are still restored.
func (s *moduleRemovalService) RestoreWaitingItems(ctx context.Context) error {
	var waiting []string
	for _, model := range []any{&models.Command{}, &models.WorkflowDefinition{}} {
		var lists []string
		if err := s.db.WithContext(ctx).Model(model).Where("waiting_for <> ''").Pluck("waiting_for", &lists).Error; err != nil {
			return fmt.Errorf("list what waits for modules: %w", err)
		}
		waiting = append(waiting, lists...)
	}
	var failed []error
	tried := make(map[string]bool)
	for _, list := range waiting {
		modules, err := decodeList[waitingModule]("waiting_for", list)
		if err != nil {
			failed = append(failed, err)
			continue
		}
		for _, module := range modules {
			if tried[module.ModuleID] {
				continue
			}
			tried[module.ModuleID] = true
			_, err := s.modules.GetByModuleID(ctx, module.ModuleID)
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			if err == nil {
				_, err = s.RestoreModuleItems(ctx, &client.RestoreModuleItemsRequest{ModuleId: module.ModuleID})
			}
			if err != nil {
				failed = append(failed, fmt.Errorf("module %s: %w", module.ModuleID, err))
			}
		}
	}
	return errors.Join(failed...)
}

func (s *moduleRemovalService) resumeWorkflows(ctx context.Context, tx *gorm.DB, moduleID string) error {
	var workflows []*models.WorkflowDefinition
	if err := tx.WithContext(ctx).Clauses(forUpdate).Where("waiting_for <> ''").Find(&workflows).Error; err != nil {
		return fmt.Errorf("list waiting workflows: %w", err)
	}
	for _, wf := range workflows {
		waiting, err := stopWaitingFor(wf.WaitingFor, moduleID)
		if err != nil {
			return fmt.Errorf("workflow %s: %w", wf.ID, err)
		}
		if waiting == wf.WaitingFor {
			continue
		}
		wf.WaitingFor = waiting
		// Its steps are as they were, so there are no edges to record again.
		if _, err := s.saveWorkflow(ctx, tx, wf); err != nil {
			return fmt.Errorf("workflow %s: %w", wf.ID, err)
		}
	}
	return nil
}

func (s *moduleRemovalService) resumeCommands(ctx context.Context, tx *gorm.DB, moduleID string) error {
	var commands []*models.Command
	if err := tx.WithContext(ctx).Clauses(forUpdate).Where("waiting_for <> ''").Find(&commands).Error; err != nil {
		return fmt.Errorf("list waiting commands: %w", err)
	}
	for _, cmd := range commands {
		waiting, err := stopWaitingFor(cmd.WaitingFor, moduleID)
		if err != nil {
			return fmt.Errorf("command %q: %w", cmd.Command, err)
		}
		if waiting == cmd.WaitingFor {
			continue
		}
		cmd.WaitingFor = waiting
		if _, err := s.saveCommand(ctx, tx, cmd, nil); err != nil {
			return fmt.Errorf("command %q: %w", cmd.Command, err)
		}
	}
	return nil
}
