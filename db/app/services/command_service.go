package services

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/casbin/casbin/v2"
	"github.com/google/uuid"
	"github.com/twitchtv/twirp"
	client "github.com/wolfymaster/woofx3/clients/db"
	refsvc "github.com/wolfymaster/woofx3/db/app/services/resource_reference"
	"github.com/wolfymaster/woofx3/db/app/workers"
	"github.com/wolfymaster/woofx3/db/database/models"
	repo "github.com/wolfymaster/woofx3/db/database/repository"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"
)

type commandService struct {
	repo       *repo.CommandRepository
	refRepo    *repo.ResourceReferenceRepository
	permRepo   *repo.CommandPermissionRepository
	casbinRepo *repo.PermissionRepository
	groupRepo  *repo.GroupRepository
	enforcer   *casbin.Enforcer
	publisher  *workers.EventPublisher
	logger     *slog.Logger
}

func NewCommandService(
	cmdRepo *repo.CommandRepository,
	refRepo *repo.ResourceReferenceRepository,
	permRepo *repo.CommandPermissionRepository,
	casbinRepo *repo.PermissionRepository,
	groupRepo *repo.GroupRepository,
	enforcer *casbin.Enforcer,
	publisher *workers.EventPublisher,
	logger *slog.Logger,
) *commandService {
	return &commandService{
		repo:       cmdRepo,
		refRepo:    refRepo,
		permRepo:   permRepo,
		casbinRepo: casbinRepo,
		groupRepo:  groupRepo,
		enforcer:   enforcer,
		publisher:  publisher,
		logger:     logger,
	}
}

// writeCommandPermissions re-derives command_groups/command_users and the
// Casbin p-rows for a command from scratch, inside tx. Called on every
// create/update so the join tables and the policy rows never drift; the
// caller reloads the enforcer once tx commits, since the enforcer reads the
// policy outside it. Public commands never get Casbin rows - visibility is
// checked in application code (the connectors chat dispatcher) before Casbin is ever consulted.
// A restricted command with no grant gets no rows either, so Casbin denies
// everyone: restricted means "only those granted", and granting nobody is
// how the dashboard presents a command no one can use yet.
func (s *commandService) writeCommandPermissions(ctx context.Context, tx *gorm.DB, cmd *models.Command, groupIDStrs, usernames []string) error {
	groupIDs := make([]uuid.UUID, 0, len(groupIDStrs))
	for _, idStr := range groupIDStrs {
		id, err := uuid.Parse(idStr)
		if err != nil {
			return &invalidArgument{"group_ids", fmt.Errorf("invalid group id %q: %w", idStr, err)}
		}
		groupIDs = append(groupIDs, id)
	}

	permRepo := s.permRepo.WithDB(tx)
	casbinRepo := s.casbinRepo.WithDB(tx)
	if err := permRepo.ReplaceGroups(ctx, cmd.ID, groupIDs); err != nil {
		return err
	}
	if err := permRepo.ReplaceUsers(ctx, cmd.ID, usernames); err != nil {
		return err
	}

	object := "command/" + cmd.Command
	if err := casbinRepo.RemoveAllPTypeForObject(ctx, object); err != nil {
		return err
	}
	if cmd.Visibility != models.CommandVisibilityRestricted {
		return nil
	}

	everyoneIDs, err := s.everyoneGroupIDs(ctx, tx, groupIDs)
	if err != nil {
		return err
	}
	for _, groupID := range groupIDs {
		subject := groupSubject(groupID)
		if everyoneIDs[groupID] {
			// The built-in "everyone" group has no membership rows by
			// design, so a group: subject would never match. Collapse it to
			// the wildcard the matcher understands.
			subject = models.WildcardSubject
		}
		if err := casbinRepo.AddPType(ctx, subject, object, "read", "allow"); err != nil {
			return err
		}
	}
	for _, username := range usernames {
		if err := casbinRepo.AddPType(ctx, username, object, "read", "allow"); err != nil {
			return err
		}
	}
	return nil
}

// reloadPolicy makes the enforcer see the policy rows a committed write
// changed.
func (s *commandService) reloadPolicy() error {
	if err := s.enforcer.LoadPolicy(); err != nil {
		return fmt.Errorf("reload command permissions: %w", err)
	}
	return nil
}

// everyoneGroupIDs reports which of the given ids are the built-in "everyone"
// group. Returns an empty set when no group repository is wired, so callers
// degrade to plain group subjects rather than failing.
func (s *commandService) everyoneGroupIDs(ctx context.Context, tx *gorm.DB, groupIDs []uuid.UUID) (map[uuid.UUID]bool, error) {
	out := make(map[uuid.UUID]bool)
	if s.groupRepo == nil || len(groupIDs) == 0 {
		return out, nil
	}
	groups, err := s.groupRepo.WithDB(tx).GetByIDs(ctx, groupIDs)
	if err != nil {
		return nil, err
	}
	for i := range groups {
		if groups[i].IsBuiltIn && groups[i].Name == models.GroupEveryone {
			out[groups[i].ID] = true
		}
	}
	return out, nil
}

// defaultActionsJSON keeps the column and the wire holding a JSON array rather
// than an empty string, so every reader can decode without a special case.
func defaultActionsJSON(actions string) string {
	if strings.TrimSpace(actions) == "" {
		return "[]"
	}
	return actions
}

func (s *commandService) syncCommandEdges(ctx context.Context, cmd *models.Command, actionsJSON, createdByType, createdByRef string) {
	if s.refRepo == nil {
		return
	}
	src := refsvc.CommandSource{
		ID:                  cmd.ID,
		Name:                cmd.Command,
		SourceCreatedByType: createdByType,
		SourceCreatedByRef:  createdByRef,
	}
	edges := refsvc.ExtractCommandEdges(src, actionsJSON)
	if err := s.refRepo.ReplaceEdgesForSource(ctx, "command", cmd.ID, edges); err != nil {
		s.logger.Error("Replace the edges of a command", "id", cmd.ID, "error", err)
	}
}

// commandProto is commandProtos for one command.
func (s *commandService) commandProto(ctx context.Context, db *gorm.DB, cmd *models.Command) (*client.Command, error) {
	protos, err := s.commandProtos(ctx, db, []*models.Command{cmd})
	if err != nil {
		return nil, err
	}
	return protos[0], nil
}

// commandProtos converts persisted commands into the wire shape, reading
// through db (a transaction, when the caller is in one). Their group/user
// grants live in join tables and their steps in their workflows, so each of
// those is loaded once for all of cmds rather than once per command.
func (s *commandService) commandProtos(ctx context.Context, db *gorm.DB, cmds []*models.Command) ([]*client.Command, error) {
	ids := make([]uuid.UUID, len(cmds))
	var workflowIDs []uuid.UUID
	for i, cmd := range cmds {
		ids[i] = cmd.ID
		if cmd.WorkflowID != nil {
			workflowIDs = append(workflowIDs, *cmd.WorkflowID)
		}
	}
	permRepo := s.permRepo.WithDB(db)
	groupIDs, err := permRepo.GroupIDsByCommand(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("list command groups: %w", err)
	}
	usernames, err := permRepo.UsernamesByCommand(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("list command users: %w", err)
	}
	workflows := make(map[uuid.UUID]*models.WorkflowDefinition, len(workflowIDs))
	if len(workflowIDs) > 0 {
		var rows []*models.WorkflowDefinition
		if err := db.Where("id IN ?", workflowIDs).Find(&rows).Error; err != nil {
			return nil, fmt.Errorf("list command workflows: %w", err)
		}
		for _, wf := range rows {
			workflows[wf.ID] = wf
		}
	}

	out := make([]*client.Command, len(cmds))
	for i, cmd := range cmds {
		workflowID, stepsJSON, workflowError := "", "[]", cmd.WorkflowError
		if cmd.WorkflowID != nil {
			if wf, ok := workflows[*cmd.WorkflowID]; ok {
				workflowID, stepsJSON = wf.ID.String(), wf.Steps
			} else {
				s.logger.Error("Command links to a workflow that no longer exists",
					"command", cmd.Command, "id", cmd.ID, "workflow_id", *cmd.WorkflowID)
				workflowError = fmt.Sprintf("%s (%s)", errLinkedWorkflowMissing, *cmd.WorkflowID)
			}
		}
		groupIDStrs := make([]string, len(groupIDs[cmd.ID]))
		for j, id := range groupIDs[cmd.ID] {
			groupIDStrs[j] = id.String()
		}
		out[i] = &client.Command{
			Id:              cmd.ID.String(),
			Command:         cmd.Command,
			ActionsJson:     defaultActionsJSON(cmd.Actions),
			Cooldown:        int32(cmd.Cooldown),
			CreatedByType:   cmd.CreatedByType,
			CreatedByRef:    cmd.CreatedByRef,
			ManifestId:      cmd.ManifestID,
			Priority:        int32(cmd.Priority),
			Enabled:         cmd.On(),
			WaitingFor:      waitingProtos(cmd.WaitingFor),
			CreatedAt:       timestamppb.New(cmd.CreatedAt),
			Visibility:      string(cmd.Visibility),
			GroupIds:        groupIDStrs,
			Usernames:       usernames[cmd.ID],
			ArgumentPattern: cmd.ArgumentPattern,
			WorkflowId:      workflowID,
			StepsJson:       stepsJSON,
			WorkflowError:   workflowError,
		}
		if out[i].Additions, err = presentAdditions(cmd.Additions, stepsJSON); err != nil {
			return nil, fmt.Errorf("read what modules added to command %q: %w", cmd.Command, err)
		}
		if out[i].Usernames == nil {
			out[i].Usernames = []string{}
		}
	}
	return out, nil
}

// publishCommandIn announces a command row change on the outbox inside tx, so
// the event goes out exactly when the change commits. The api projects it
// onto the UI's command webhooks, which is the only way the UI hears about
// commands written by something other than the api's own command routes --
// barkloader registering a module's commands, or db-proxy linking a command
// to its workflow at start.
func (s *commandService) publishCommandIn(ctx context.Context, tx *gorm.DB, cmd *client.Command, op string) error {
	if s.publisher == nil {
		return nil
	}
	return s.publisher.PublishIn(ctx, tx, workers.PublishOptions{
		EntityType:      "command",
		EntityID:        cmd.Id,
		Operation:       op,
		Data:            buildCommandChangeData(cmd),
		AutoAcknowledge: true,
	})
}

func buildCommandChangeData(cmd *client.Command) map[string]any {
	return map[string]any{
		"id":               cmd.Id,
		"command":          cmd.Command,
		"actions_json":     cmd.ActionsJson,
		"cooldown":         cmd.Cooldown,
		"priority":         cmd.Priority,
		"enabled":          cmd.Enabled,
		"waiting_for":      cmd.WaitingFor,
		"visibility":       cmd.Visibility,
		"group_ids":        cmd.GroupIds,
		"usernames":        cmd.Usernames,
		"argument_pattern": cmd.ArgumentPattern,
		"created_by_type":  cmd.CreatedByType,
		"created_by_ref":   cmd.CreatedByRef,
		"workflow_id":      cmd.WorkflowId,
		"steps_json":       cmd.StepsJson,
		"workflow_error":   cmd.WorkflowError,
	}
}

// commandName is a requested command name as it is stored and looked up. Every
// request is read through it, so nothing past this service compares names in
// any other case.
func commandName(requested string) string {
	return strings.ToLower(requested)
}

// registeredCommand is the command moduleID registered before under
// manifestID, found by that id so that one the streamer renamed is still
// found. One registered before ids were recorded, or whose id the module has
// changed since, is found by name and given the id: an install refuses a name
// held by a command the manifest still declares. gorm.ErrRecordNotFound when
// the module never registered it.
func (s *commandService) registeredCommand(ctx context.Context, moduleID, manifestID, name string) (*models.Command, error) {
	if manifestID != "" {
		cmd, err := s.repo.GetByManifestID(ctx, "MODULE", moduleID, manifestID)
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return cmd, err
		}
	}
	cmd, err := s.repo.GetByOrigin(ctx, "MODULE", moduleID, name)
	if err != nil || manifestID == "" {
		return cmd, err
	}
	if err := s.repo.SetManifestID(ctx, cmd.ID, manifestID); err != nil {
		return nil, fmt.Errorf("record the manifest id of command %q: %w", name, err)
	}
	cmd.ManifestID = manifestID
	return cmd, nil
}

// requireFreeName refuses a name another command than id holds, with a message
// a person can act on. The unique index still guards a concurrent writer that
// passes this check first.
func requireFreeName(ctx context.Context, commands *repo.CommandRepository, name string, id uuid.UUID) error {
	holder, err := commands.GetByCommand(ctx, name)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && holder.ID == id) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("check the command name %q: %w", name, err)
	}
	return twirp.NewErrorf(twirp.AlreadyExists, "a command named !%s already exists", name)
}

func (s *commandService) CreateCommand(ctx context.Context, cmd *client.CreateCommandRequest) (*client.CommandResponse, error) {
	if cmd.RecordOnly {
		return s.recordModuleCommand(ctx, cmd)
	}
	name := commandName(cmd.Command)
	createdByType := cmd.CreatedByType
	if createdByType == "" {
		createdByType = "USER"
	}
	visibility := models.CommandVisibilityRestricted
	if cmd.Visibility != "" {
		parsed, err := models.ParseCommandVisibility(cmd.Visibility)
		if err != nil {
			return nil, twirp.InvalidArgumentError("visibility", err.Error())
		}
		visibility = parsed
	}

	// A module declares its commands in its manifest and registers them on
	// every install, but once one exists it belongs to the streamer: they
	// edit its actions, cooldown and permissions. Re-registering must leave
	// that row alone, id included, or an upgrade silently discards their
	// edits and orphans every reference to the old id.
	if createdByType == "MODULE" {
		existing, err := s.registeredCommand(ctx, cmd.CreatedByRef, cmd.ManifestId, name)
		if err == nil {
			protoCmd, err := s.commandProto(ctx, s.repo.DB(ctx), existing)
			if err != nil {
				return nil, err
			}
			return &client.CommandResponse{
				Status: &client.ResponseStatus{
					Code:    client.ResponseStatus_OK,
					Message: "Command already registered",
				},
				Command: protoCmd,
			}, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}

	if err := requireFreeName(ctx, s.repo, name, uuid.Nil); err != nil {
		return nil, err
	}

	m := models.Command{
		Command:         name,
		Actions:         defaultActionsJSON(cmd.ActionsJson),
		Cooldown:        int(cmd.Cooldown),
		Priority:        int(cmd.Priority),
		Enabled:         cmd.Enabled,
		CreatedByType:   createdByType,
		CreatedByRef:    cmd.CreatedByRef,
		ManifestID:      cmd.ManifestId,
		Visibility:      visibility,
		ArgumentPattern: cmd.ArgumentPattern,
	}

	steps := cmd.StepsJson
	if strings.TrimSpace(steps) == "" {
		chained, err := chainActions(m.Actions)
		if err != nil {
			return nil, twirp.InvalidArgumentError("actions_json", err.Error())
		}
		steps = chained
	}

	var change *commandWorkflowChange
	var protoCmd *client.Command
	err := s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		// Inserted before its steps are written: the workflow is linked to the
		// row with a conditional UPDATE.
		if err := tx.Create(&m).Error; err != nil {
			return err
		}
		var err error
		change, err = s.setCommandSteps(ctx, tx, &m, steps)
		if err != nil {
			return err
		}
		if err := tx.Save(&m).Error; err != nil {
			return err
		}
		if err := s.writeCommandPermissions(ctx, tx, &m, cmd.GroupIds, cmd.Usernames); err != nil {
			return err
		}
		if protoCmd, err = s.commandProto(ctx, tx, &m); err != nil {
			return err
		}
		if err := s.recordCommandContent(ctx, tx, &m, protoCmd); err != nil {
			return err
		}
		if err := change.announceIn(ctx, tx, s.publisher); err != nil {
			return err
		}
		return s.publishCommandIn(ctx, tx, protoCmd, "created")
	})
	if err != nil {
		return nil, twirpError(err)
	}
	if err := s.reloadPolicy(); err != nil {
		return nil, err
	}

	change.syncEdges(ctx, s.refRepo, s.logger)
	s.syncCommandEdges(ctx, &m, m.Actions, m.CreatedByType, m.CreatedByRef)

	return &client.CommandResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Command created successfully",
		},
		Command: protoCmd,
	}, nil
}

func (s *commandService) GetCommand(ctx context.Context, req *client.GetCommandRequest) (*client.CommandResponse, error) {
	cmd, err := s.repo.GetByCommand(ctx, commandName(req.Command))
	if err != nil {
		return nil, err
	}

	protoCmd, err := s.commandProto(ctx, s.repo.DB(ctx), cmd)
	if err != nil {
		return nil, err
	}

	return &client.CommandResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Command retrieved successfully",
		},
		Command: protoCmd,
	}, nil
}

func (s *commandService) ListCommands(ctx context.Context, req *client.ListCommandsRequest) (*client.ListCommandsResponse, error) {
	commands, err := s.repo.List(ctx, req.IncludeDisabled)
	if err != nil {
		return nil, err
	}

	protoCommands, err := s.commandProtos(ctx, s.repo.DB(ctx), commands)
	if err != nil {
		return nil, err
	}

	res := &client.ListCommandsResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Commands retrieved successfully",
		},
		Commands: protoCommands,
	}

	return res, nil
}

func (s *commandService) UpdateCommand(ctx context.Context, req *client.UpdateCommandRequest) (*client.CommandResponse, error) {
	commandID, err := uuid.Parse(req.Id)
	if err != nil {
		return nil, twirp.InvalidArgumentError("id", "invalid UUID format")
	}

	steps, err := updatedCommandSteps(req)
	if err != nil {
		return nil, err
	}
	var visibility *models.CommandVisibility
	if req.Visibility != "" {
		parsed, err := models.ParseCommandVisibility(req.Visibility)
		if err != nil {
			return nil, twirp.InvalidArgumentError("visibility", err.Error())
		}
		visibility = &parsed
	}

	var m *models.Command
	var change *commandWorkflowChange
	var protoCmd *client.Command
	err = s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		var err error
		m, err = lockCommand(ctx, s.repo.WithDB(tx), commandID)
		if err != nil {
			return err
		}

		oldCommandName := m.Command
		m.Command = commandName(req.Command)
		if err := requireFreeName(ctx, s.repo.WithDB(tx), m.Command, m.ID); err != nil {
			return err
		}
		m.Cooldown = int(req.Cooldown)
		m.Priority = int(req.Priority)
		wasWaiting := m.WaitingFor != ""
		if visibility != nil {
			m.Visibility = *visibility
		}
		m.ArgumentPattern = req.ArgumentPattern

		switch {
		case steps != nil:
			change, err = s.setCommandSteps(ctx, tx, m, *steps)
		case oldCommandName != m.Command:
			change, err = s.renameCommandWorkflow(ctx, tx, m)
		}
		if err != nil {
			return err
		}
		if wasWaiting {
			current, err := s.currentWorkflow(ctx, tx, m)
			if err != nil {
				return err
			}
			if m.WaitingFor, err = stillWaiting(m.WaitingFor, stepsOf(current), ""); err != nil {
				return err
			}
		}
		// Shown as off while it waits, so a save may repeat that; what the
		// command goes back to stays as it was.
		switch {
		case m.WaitingFor == "":
			m.Enabled = req.Enabled
		case req.Enabled:
			return waitingError(m.WaitingFor)
		}
		if err := tx.Save(m).Error; err != nil {
			return err
		}

		// A rename changes the "command/<name>" Casbin object string - clear
		// the old object's rows too, since writeCommandPermissions only
		// re-derives under the (possibly new) current name.
		if oldCommandName != m.Command {
			if err := s.casbinRepo.WithDB(tx).RemoveAllPTypeForObject(ctx, "command/"+oldCommandName); err != nil {
				return err
			}
		}
		if err := s.writeCommandPermissions(ctx, tx, m, req.GroupIds, req.Usernames); err != nil {
			return err
		}
		if protoCmd, err = s.commandProto(ctx, tx, m); err != nil {
			return err
		}
		if err := change.announceIn(ctx, tx, s.publisher); err != nil {
			return err
		}
		return s.publishCommandIn(ctx, tx, protoCmd, "updated")
	})
	if err != nil {
		return nil, twirpError(err)
	}
	if err := s.reloadPolicy(); err != nil {
		return nil, err
	}

	change.syncEdges(ctx, s.refRepo, s.logger)
	s.syncCommandEdges(ctx, m, m.Actions, m.CreatedByType, m.CreatedByRef)

	return &client.CommandResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Command updated successfully",
		},
		Command: protoCmd,
	}, nil
}

func (s *commandService) DeleteCommand(ctx context.Context, req *client.DeleteCommandRequest) (*client.ResponseStatus, error) {
	commandID, err := uuid.Parse(req.Id)
	if err != nil {
		return nil, twirp.InvalidArgumentError("id", "invalid UUID format")
	}

	var m *models.Command
	var change *commandWorkflowChange
	err = s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		var err error
		m, change, err = s.deleteCommandIn(ctx, tx, commandID)
		return err
	})
	if err != nil {
		return nil, twirpError(err)
	}
	if err := s.reloadPolicy(); err != nil {
		return nil, err
	}
	change.syncEdges(ctx, s.refRepo, s.logger)

	if s.refRepo != nil {
		if err := s.refRepo.DeleteEdgesBySource(ctx, "command", m.ID); err != nil {
			s.logger.Error("Delete the edges of a deleted command", "id", m.ID, "error", err)
		}
	}

	return &client.ResponseStatus{
		Code:    client.ResponseStatus_OK,
		Message: "Command deleted successfully",
	}, nil
}

// deleteCommandIn deletes a command, its workflow and its permissions, and
// announces it, inside tx. The caller reloads the policy once tx commits.
func (s *commandService) deleteCommandIn(ctx context.Context, tx *gorm.DB, id uuid.UUID) (*models.Command, *commandWorkflowChange, error) {
	m, err := lockCommand(ctx, s.repo.WithDB(tx), id)
	if err != nil {
		return nil, nil, err
	}
	change, err := s.setCommandSteps(ctx, tx, m, "[]")
	if err != nil {
		return nil, nil, err
	}
	if err := s.permRepo.WithDB(tx).DeleteBySourceCommand(ctx, m.ID); err != nil {
		return nil, nil, err
	}
	if err := s.casbinRepo.WithDB(tx).RemoveAllPTypeForObject(ctx, "command/"+m.Command); err != nil {
		return nil, nil, err
	}
	if err := tx.Delete(m).Error; err != nil {
		return nil, nil, err
	}
	if err := change.announceIn(ctx, tx, s.publisher); err != nil {
		return nil, nil, err
	}
	if s.publisher == nil {
		return m, change, nil
	}
	return m, change, s.publisher.PublishIn(ctx, tx, workers.PublishOptions{
		Context:         ctx,
		EntityType:      "command",
		EntityID:        m.ID.String(),
		Operation:       "deleted",
		Data:            map[string]any{"id": m.ID.String(), "command": m.Command},
		AutoAcknowledge: true,
	})
}

// lockCommand reads the command with id through commands, which runs on a
// transaction, locking its row until that transaction ends.
func lockCommand(ctx context.Context, commands *repo.CommandRepository, id uuid.UUID) (*models.Command, error) {
	cmd, err := commands.LockByID(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, twirp.NotFoundError("command not found")
	}
	if err != nil {
		return nil, fmt.Errorf("read command %s: %w", id, err)
	}
	return cmd, nil
}

// updatedCommandSteps is what an update makes the command's steps: nil to
// leave them as they are, or the tasks its workflow should hold. steps_json
// wins; otherwise a non-empty actions_json (a writer that knows commands as
// action lists) replaces them with those actions run in order.
func updatedCommandSteps(req *client.UpdateCommandRequest) (*string, error) {
	if req.StepsJson != nil {
		steps := *req.StepsJson
		return &steps, nil
	}
	if req.ActionsJson == "" {
		return nil, nil
	}
	chained, err := chainActions(req.ActionsJson)
	if err != nil {
		return nil, twirp.InvalidArgumentError("actions_json", err.Error())
	}
	return &chained, nil
}

// LinkCommandWorkflows gives every command that still runs its own action
// list a workflow holding those actions, run in order, and links the command
// to it. db-proxy runs it on every start, so a database from before commands
// had workflows is converted on upgrade, and running it again finds nothing
// left to do.
//
// Each command is converted in a transaction of its own. One that fails is
// left as it was, keeps running its actions without a workflow, and gets the
// reason as its workflow_error, where the streamer can see it; the next start
// tries it again.
func (s *commandService) LinkCommandWorkflows(ctx context.Context) (linked int, failed int) {
	commands, err := s.repo.GetUnlinked(ctx)
	if err != nil {
		s.logger.Error("List commands to link to workflows", "error", err)
		return 0, 0
	}
	for _, listed := range commands {
		change, cmd, err := s.linkCommandWorkflow(ctx, listed.ID)
		if err != nil {
			failed++
			s.logger.Warn("Command keeps running its actions without a workflow",
				"command", listed.Command, "id", listed.ID, "error", err)
			if err := s.recordWorkflowError(ctx, listed.ID, err.Error()); err != nil {
				s.logger.Error("Record why a command has no workflow", "id", listed.ID, "error", err)
			}
			continue
		}
		if change == nil {
			continue
		}
		linked++
		change.syncEdges(ctx, s.refRepo, s.logger)
		s.syncCommandEdges(ctx, cmd, cmd.Actions, cmd.CreatedByType, cmd.CreatedByRef)
	}
	return linked, failed
}

// linkCommandWorkflow converts one command for LinkCommandWorkflows. The
// command is read again, locked, inside the transaction: another db-proxy may
// have linked it since the listing. A nil change is a command with nothing to
// convert.
func (s *commandService) linkCommandWorkflow(ctx context.Context, id uuid.UUID) (*commandWorkflowChange, *models.Command, error) {
	var change *commandWorkflowChange
	var cmd *models.Command
	err := s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		var err error
		cmd, err = lockCommand(ctx, s.repo.WithDB(tx), id)
		if err != nil {
			return err
		}
		if cmd.WorkflowID != nil {
			return nil
		}
		steps, err := chainActions(cmd.Actions)
		if err != nil {
			return err
		}
		count, err := countSteps(steps)
		if err != nil {
			return err
		}
		if count == 0 {
			return nil
		}
		if change, err = s.setCommandSteps(ctx, tx, cmd, steps); err != nil {
			return err
		}
		if err := tx.Save(cmd).Error; err != nil {
			return err
		}
		protoCmd, err := s.commandProto(ctx, tx, cmd)
		if err != nil {
			return err
		}
		if err := change.announceIn(ctx, tx, s.publisher); err != nil {
			return err
		}
		return s.publishCommandIn(ctx, tx, protoCmd, "updated")
	})
	if err != nil {
		return nil, nil, err
	}
	return change, cmd, nil
}

// recordWorkflowError stores reason as the command's workflow_error and
// announces the change, unless it already says exactly that: the same failure
// is retried on every start, and only a new reason is news.
func (s *commandService) recordWorkflowError(ctx context.Context, id uuid.UUID, reason string) error {
	return s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		commands := s.repo.WithDB(tx)
		cmd, err := lockCommand(ctx, commands, id)
		if err != nil {
			return err
		}
		if cmd.WorkflowError == reason {
			return nil
		}
		if err := commands.SetWorkflowError(ctx, id, reason); err != nil {
			return err
		}
		cmd.WorkflowError = reason
		protoCmd, err := s.commandProto(ctx, tx, cmd)
		if err != nil {
			return err
		}
		return s.publishCommandIn(ctx, tx, protoCmd, "updated")
	})
}

func (s *commandService) HasPermission(ctx context.Context, enforcer *casbin.Enforcer, method string, request any) (bool, error) {
	switch method {
	case "GetCommand":
		// The Casbin middleware hands us the raw body as []byte for protobuf
		// callers and a decoded map for JSON ones. Assert rather than panic on
		// the map case - an unexpected shape must fail closed, not crash the
		// whole db-proxy.
		body, ok := request.([]byte)
		if !ok {
			return false, fmt.Errorf("GetCommand permission check requires a protobuf request body, got %T", request)
		}
		var req client.GetCommandRequest
		if err := proto.Unmarshal(body, &req); err != nil {
			return false, err
		}

		username := req.Username
		if username == nil || *username == "" {
			return false, fmt.Errorf("username is required")
		}

		cmd, err := s.repo.GetByCommand(ctx, commandName(req.Command))
		if err != nil {
			return false, err
		}
		if cmd.Visibility == models.CommandVisibilityPublic {
			return true, nil
		}

		return enforcer.Enforce(*username, "command/"+cmd.Command, "read")
	case "ListCommands":
		return true, nil
	case "CreateCommand":
		return true, nil
	case "UpdateCommand":
		return true, nil
	case "DeleteCommand":
		return true, nil
	case "ApplyCommandDecisions":
		return true, nil
	default:
		return false, nil
	}
}
