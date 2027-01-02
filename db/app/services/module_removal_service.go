package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/twitchtv/twirp"
	client "github.com/wolfymaster/woofx3/clients/db"
	refsvc "github.com/wolfymaster/woofx3/db/app/services/resource_reference"
	"github.com/wolfymaster/woofx3/db/app/workers"
	"github.com/wolfymaster/woofx3/db/database/models"
	repo "github.com/wolfymaster/woofx3/db/database/repository"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	itemWorkflow = client.ModuleItemType_MODULE_ITEM_TYPE_WORKFLOW
	itemCommand  = client.ModuleItemType_MODULE_ITEM_TYPE_COMMAND
)

// forUpdate locks the rows a transaction reads to write back.
var forUpdate = clause.Locking{Strength: "UPDATE"}

// moduleRemovalService takes modules out of the engine; see
// module_removal.proto for the contract.
type moduleRemovalService struct {
	db        *gorm.DB
	workflows *repo.WorkflowRepository
	modules   *repo.ModuleRepository
	commands  *commandService
	refRepo   *repo.ResourceReferenceRepository
	publisher *workers.EventPublisher
	// storage is the module storage file, a database of its own.
	storage *sql.DB
	logger  *slog.Logger
	// reconcileSegments runs once a module's triggers are gone; see
	// NewSegmentReconciler.
	reconcileSegments func(ctx context.Context) error
}

func NewModuleRemovalService(
	db *gorm.DB,
	workflows *repo.WorkflowRepository,
	modules *repo.ModuleRepository,
	commands *commandService,
	refRepo *repo.ResourceReferenceRepository,
	publisher *workers.EventPublisher,
	storage *sql.DB,
	logger *slog.Logger,
	reconcileSegments func(ctx context.Context) error,
) *moduleRemovalService {
	return &moduleRemovalService{
		db:                db,
		workflows:         workflows,
		modules:           modules,
		commands:          commands,
		refRepo:           refRepo,
		publisher:         publisher,
		storage:           storage,
		logger:            logger,
		reconcileSegments: reconcileSegments,
	}
}

// removalItem is one item the streamer decides about, with its row.
type removalItem struct {
	proto    *client.RemovalItem
	use      moduleUse
	steps    string
	workflow *models.WorkflowDefinition // set for a workflow
	command  *models.Command            // set for a command
}

func (i *removalItem) key() string { return i.proto.Type.String() + " " + i.proto.Id }

// removalPlan is everything a removal touches.
type removalPlan struct {
	module             *models.Module
	items              []*removalItem
	untouchedWorkflows []*models.WorkflowDefinition
	untouchedCommands  []*models.Command
	registered         int // triggers, actions and widgets
	overlays           []*client.RemovalOverlay
	instances          []*models.ModuleResourceInstance
	usedByModules      []string
}

// planLocked is plan for a transaction that carries it out: an edit waits for
// it, so none is lost between reading a row and writing it back or deleting it.
func (s *moduleRemovalService) planLocked(ctx context.Context, tx *gorm.DB, moduleID string) (*removalPlan, error) {
	return s.plan(ctx, tx, tx.WithContext(ctx).Clauses(forUpdate), moduleID)
}

// plan reads what removing moduleID would do, through tx, and the rows of
// workflows and commands through read.
func (s *moduleRemovalService) plan(ctx context.Context, tx, read *gorm.DB, moduleID string) (*removalPlan, error) {
	module, err := s.installedModule(ctx, tx, moduleID)
	if err != nil {
		return nil, err
	}
	plan := &removalPlan{module: module}

	// Commands first, the order in which changing a command locks it and its
	// workflow, so that the two cannot wait for each other.
	read = read.Session(&gorm.Session{})
	var commands []*models.Command
	if err := read.Order("created_at, id").Find(&commands).Error; err != nil {
		return nil, fmt.Errorf("list commands: %w", err)
	}

	var workflows []*models.WorkflowDefinition
	if err := read.Order("created_at, id").Find(&workflows).Error; err != nil {
		return nil, fmt.Errorf("list workflows: %w", err)
	}
	for _, wf := range workflows {
		// A command's workflow is part of the command.
		if isCommandWorkflow(wf) {
			continue
		}
		own := wf.CreatedByType == ownerModule && wf.CreatedByRef == moduleID
		if own && !workflowEdited(wf) {
			plan.untouchedWorkflows = append(plan.untouchedWorkflows, wf)
			continue
		}
		item := &client.RemovalItem{Type: itemWorkflow, Id: wf.ID.String(), Name: plainName(wf.Name, moduleID), FromModule: own}
		if err := plan.add(moduleID, &removalItem{proto: item, steps: wf.Steps, workflow: wf}, wf.Trigger, wf.CreatedByType, wf.CreatedByRef); err != nil {
			return nil, fmt.Errorf("workflow %s: %w", wf.ID, err)
		}
	}

	protos, err := s.commands.commandProtos(ctx, tx, commands)
	if err != nil {
		return nil, err
	}
	for i, cmd := range commands {
		own := cmd.CreatedByType == ownerModule && cmd.CreatedByRef == moduleID
		if own && !commandEdited(protos[i], cmd.ModuleContent) {
			plan.untouchedCommands = append(plan.untouchedCommands, cmd)
			continue
		}
		steps := protos[i].StepsJson
		if cmd.WorkflowID == nil {
			steps = protos[i].ActionsJson
		}
		item := &client.RemovalItem{Type: itemCommand, Id: cmd.ID.String(), Name: "!" + cmd.Command, FromModule: own}
		if err := plan.add(moduleID, &removalItem{proto: item, steps: steps, command: cmd}, "", cmd.CreatedByType, cmd.CreatedByRef); err != nil {
			return nil, fmt.Errorf("command %q: %w", cmd.Command, err)
		}
	}

	if err := s.planRegistered(ctx, tx, plan, moduleID); err != nil {
		return nil, err
	}
	return plan, nil
}

// plainName is a workflow's name without the "{module id}/" an install puts
// in front of it. Must match ManifestWorkflow::register in barkloader.
func plainName(name, moduleID string) string {
	return strings.TrimPrefix(name, moduleID+"/")
}

// add puts an item in the plan when it is the module's or uses it.
func (p *removalPlan) add(moduleID string, item *removalItem, trigger, createdByType, createdByRef string) error {
	use, err := findModuleUse(moduleID, item.steps, trigger)
	if err != nil {
		return err
	}
	if !item.proto.FromModule {
		if !use.any() {
			return nil
		}
		if createdByType == ownerModule {
			if !slices.Contains(p.usedByModules, createdByRef) {
				p.usedByModules = append(p.usedByModules, createdByRef)
			}
			return nil
		}
	}
	item.use = use
	item.proto.UsesTrigger = use.trigger
	item.proto.ModuleSteps = int32(len(use.stepIDs))
	item.proto.TotalSteps = int32(use.totalSteps)
	item.proto.ModuleWidgets = int32(use.widgets)
	item.proto.FileKeys = use.fileKeys
	if !use.trigger && len(use.stepIDs) > 0 {
		if _, item.proto.CanKeepWithoutSteps, err = withoutSteps(item.steps, use.stepIDs); err != nil {
			return err
		}
	}
	p.items = append(p.items, item)
	return nil
}

// planRegistered reads the overlays, instances and registered resources.
func (s *moduleRemovalService) planRegistered(ctx context.Context, tx *gorm.DB, plan *removalPlan, moduleID string) error {
	scenes := repo.NewSceneRepository(tx)
	for _, kind := range []string{models.SceneKindScene, models.SceneKindAlert} {
		rows, err := scenes.ListByKind(ctx, kind)
		if err != nil {
			return fmt.Errorf("list %ss: %w", kind, err)
		}
		for _, scene := range rows {
			edges := refsvc.ExtractSceneEdges(refsvc.SceneSource{ID: scene.ID, Name: scene.Name}, sceneWidgetDocuments(scene)...)
			if slices.ContainsFunc(edges, func(edge models.ResourceReference) bool { return isOfModule(moduleID, edge.TargetName) }) {
				plan.overlays = append(plan.overlays, &client.RemovalOverlay{Id: scene.ID.String(), Name: scene.Name})
			}
		}
	}

	var err error
	if plan.instances, err = repo.NewModuleResourceInstanceRepository(tx).ListByModuleID(ctx, plan.module.ID); err != nil {
		return fmt.Errorf("list instances: %w", err)
	}
	modules := s.modules.WithDB(tx)
	triggers, err := modules.ListTriggersByModulePrefix(ctx, moduleID, "")
	if err != nil {
		return fmt.Errorf("list triggers: %w", err)
	}
	actions, err := modules.ListActionsByModulePrefix(ctx, moduleID, "")
	if err != nil {
		return fmt.Errorf("list actions: %w", err)
	}
	widgets, err := modules.ListWidgetsByModulePrefix(ctx, moduleID, "")
	if err != nil {
		return fmt.Errorf("list widgets: %w", err)
	}
	plan.registered = len(triggers) + len(actions) + len(widgets)
	return nil
}

func (s *moduleRemovalService) installedModule(ctx context.Context, tx *gorm.DB, moduleID string) (*models.Module, error) {
	if moduleID == "" {
		return nil, twirp.RequiredArgumentError("module_id")
	}
	module, err := s.modules.WithDB(tx).GetByModuleID(ctx, moduleID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, twirp.NotFoundError(fmt.Sprintf("module %q is not installed", moduleID))
	}
	if err != nil {
		return nil, fmt.Errorf("read module %q: %w", moduleID, err)
	}
	return module, nil
}

// removalError is err as the RPCs answer it.
func removalError(doing string, err error) error {
	err = twirpError(err)
	var twerr twirp.Error
	if errors.As(err, &twerr) {
		return twerr
	}
	return twirp.InternalErrorWith(fmt.Errorf("%s: %w", doing, err))
}

func (s *moduleRemovalService) PlanModuleRemoval(ctx context.Context, req *client.PlanModuleRemovalRequest) (*client.PlanModuleRemovalResponse, error) {
	plan, err := s.plan(ctx, s.db, s.db.WithContext(ctx), req.ModuleId)
	if err != nil {
		return nil, removalError("plan the removal", err)
	}
	saved, err := s.hasSavedValues(ctx, req.ModuleId)
	if err != nil {
		return nil, removalError("plan the removal", err)
	}
	shown, err := s.shownFiles(ctx, req.ModuleId)
	if err != nil {
		return nil, removalError("plan the removal", err)
	}
	out := &client.PlanModuleRemovalResponse{
		Status:         okStatus("Removal planned"),
		Untouched:      int32(len(plan.untouchedWorkflows) + len(plan.untouchedCommands) + plan.registered),
		Overlays:       plan.overlays,
		HasSavedValues: saved,
		UsedByModules:  plan.usedByModules,
		ShownFileKeys:  shown,
	}
	for _, item := range plan.items {
		out.Items = append(out.Items, item.proto)
	}
	for _, instance := range plan.instances {
		name := instance.DisplayName
		if name == "" {
			name = instance.InstanceID
		}
		out.Instances = append(out.Instances, &client.RemovalInstance{Kind: instance.Kind, Name: name})
	}
	return out, nil
}

// shownFiles is the module's files that something a removal leaves alone names:
// an overlay or a saved setting.
func (s *moduleRemovalService) shownFiles(ctx context.Context, moduleID string) ([]string, error) {
	pattern := moduleFilePattern(moduleID)
	var keys []string
	for _, column := range [...]struct{ table, name string }{
		{"scenes", "widgets_json"}, {"scenes", "layout_json"}, {"scenes", "behaviors_json"},
		{"scenes", "draft_widgets_json"}, {"scenes", "draft_layout_json"}, {"scenes", "draft_behaviors_json"},
		{"widget_settings", "value"}, {"module_settings", "value"}, {"module_resource_instances", "settings"},
	} {
		text := "CAST(" + column.name + " AS TEXT)"
		var values []string
		err := s.db.WithContext(ctx).Table(column.table).Where(text+" LIKE ?", "%modules/"+moduleID+"/%").Pluck(text, &values).Error
		if err != nil {
			return nil, fmt.Errorf("look for files in %s.%s: %w", column.table, column.name, err)
		}
		for _, value := range values {
			for _, key := range pattern.FindAllString(value, -1) {
				if !slices.Contains(keys, key) {
					keys = append(keys, key)
				}
			}
		}
	}
	return keys, nil
}

func (s *moduleRemovalService) hasSavedValues(ctx context.Context, moduleID string) (bool, error) {
	var settings int64
	if err := s.db.WithContext(ctx).Model(&models.ModuleSetting{}).Where("module_id = ?", moduleID).Count(&settings).Error; err != nil {
		return false, fmt.Errorf("count settings: %w", err)
	}
	var stored bool
	if err := s.storage.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM module_storage WHERE namespace = ?)`, moduleID).Scan(&stored); err != nil {
		return false, fmt.Errorf("look for saved values: %w", err)
	}
	return settings > 0 || stored, nil
}

func (s *moduleRemovalService) RemoveModule(ctx context.Context, req *client.RemoveModuleRequest) (*client.ResponseStatus, error) {
	var synced []func()
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		plan, err := s.planLocked(ctx, tx, req.ModuleId)
		if err != nil {
			return err
		}
		if strings.EqualFold(plan.module.CreatedByType, "SYSTEM") {
			return twirp.NewError(twirp.FailedPrecondition, "a module that ships with the engine cannot be removed")
		}
		if len(plan.usedByModules) > 0 {
			return twirp.NewErrorf(twirp.FailedPrecondition, "still used by %s", strings.Join(plan.usedByModules, ", "))
		}
		actions, err := decidedActions(plan.items, req.Decisions)
		if err != nil {
			return err
		}
		copies, err := s.addFiles(ctx, tx, plan.module.Name, req.Files)
		if err != nil {
			return err
		}
		for i, item := range plan.items {
			sync, err := s.settle(ctx, tx, plan.module, item, actions[i], copies)
			if err != nil {
				return fmt.Errorf("%s: %w", item.key(), err)
			}
			synced = append(synced, sync)
		}
		for _, wf := range plan.untouchedWorkflows {
			if err := deleteWorkflowIn(ctx, tx, s.publisher, wf); err != nil {
				return fmt.Errorf("delete workflow %s: %w", wf.ID, err)
			}
			synced = append(synced, s.dropEdges("workflow", wf.ID))
		}
		for _, cmd := range plan.untouchedCommands {
			sync, err := s.deleteCommand(ctx, tx, cmd.ID)
			if err != nil {
				return fmt.Errorf("delete command %q: %w", cmd.Command, err)
			}
			synced = append(synced, sync)
		}
		if err := s.deregister(ctx, tx, plan.module); err != nil {
			return err
		}
		return s.removeModuleRow(ctx, tx, plan, req.DeleteSavedData)
	})
	if err != nil {
		return nil, removalError("remove the module", err)
	}

	for _, sync := range synced {
		sync()
	}
	// The module is gone, so neither failure is the removal's: the caller
	// still has to stop what of it runs. Both are done again at startup.
	if err := s.commands.reloadPolicy(); err != nil {
		s.logger.Error("Failed to reload permissions after removing a module", "module", req.ModuleId, "error", err)
	}
	if err := s.reconcileSegments(ctx); err != nil {
		s.logger.Error("Failed to reconcile viewer segments after removing a module", "module", req.ModuleId, "error", err)
	}
	return okStatus("Module removed"), nil
}

// decidedActions is the action for each item, in order. Every item needs a
// valid one: an item that appeared since the streamer was asked is never
// removed or handed over unasked.
func decidedActions(items []*removalItem, decisions []*client.RemovalDecision) ([]client.RemovalAction, error) {
	actions := make([]client.RemovalAction, len(items))
	var undecided []string
	for i, item := range items {
		at := slices.IndexFunc(decisions, func(d *client.RemovalDecision) bool {
			return d.Type == item.proto.Type && d.Id == item.proto.Id
		})
		if at < 0 {
			undecided = append(undecided, item.proto.Name)
			continue
		}
		actions[i] = decisions[at].Action
		switch actions[i] {
		case client.RemovalAction_REMOVAL_ACTION_KEEP, client.RemovalAction_REMOVAL_ACTION_REMOVE:
		case client.RemovalAction_REMOVAL_ACTION_KEEP_WITHOUT_STEPS:
			if !item.proto.CanKeepWithoutSteps {
				return nil, twirp.NewErrorf(twirp.FailedPrecondition, "%q cannot run without the module's steps", item.proto.Name)
			}
		default:
			return nil, twirp.InvalidArgumentError("decisions.action", "must be keep, keep_without_steps or remove")
		}
	}
	if len(undecided) > 0 {
		return nil, twirp.NewErrorf(twirp.FailedPrecondition, "not decided yet: %s", strings.Join(undecided, ", "))
	}
	return actions, nil
}

// addFiles records the copies made of the module's files as user files, in a
// folder named after the module, and returns the key each reference becomes.
func (s *moduleRemovalService) addFiles(ctx context.Context, tx *gorm.DB, moduleName string, files []*client.RemovalFile) (map[string]string, error) {
	copies := make(map[string]string, len(files))
	resources := repo.NewResourceRepository(tx)
	service := &resourceService{repo: resources}
	var folder *models.Resource
	for _, file := range files {
		if file.ResourceId == "" {
			copies[file.FromKey] = file.FromKey
			continue
		}
		copies[file.FromKey] = file.RepositoryKey
		id, err := uuid.Parse(file.ResourceId)
		if err != nil {
			return nil, twirp.InvalidArgumentError("files.resource_id", "invalid UUID format")
		}
		_, err = resources.GetByID(ctx, id)
		if err == nil {
			// The copy an earlier attempt or removal recorded.
			continue
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("read file %s: %w", id, err)
		}
		if folder == nil {
			if folder, err = keptFilesFolder(ctx, tx, service, moduleName); err != nil {
				return nil, err
			}
		}
		name := file.Name
		if taken, err := resources.NameExists(ctx, &folder.ID, name, nil); err != nil {
			return nil, fmt.Errorf("look for a file named %q: %w", name, err)
		} else if taken {
			name = id.String()[:8] + "-" + name
		}
		parentID, resourceID := folder.ID.String(), file.ResourceId
		if _, err := service.CreateResource(ctx, &client.CreateResourceRequest{
			Id:            &resourceID,
			ParentId:      &parentID,
			Name:          name,
			Kind:          file.Kind,
			ContentType:   file.ContentType,
			RepositoryKey: file.RepositoryKey,
			Size:          file.Size,
			Status:        models.ResourceStatusReady,
		}); err != nil {
			return nil, err
		}
	}
	return copies, nil
}

// keptFilesFolder finds or makes the top-level folder the copies go in.
func keptFilesFolder(ctx context.Context, tx *gorm.DB, service *resourceService, moduleName string) (*models.Resource, error) {
	name := moduleName
	for {
		var existing models.Resource
		err := tx.WithContext(ctx).Where("parent_id IS NULL AND name = ?", name).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			created, err := service.CreateFolder(ctx, &client.CreateFolderRequest{Name: name})
			if err != nil {
				return nil, err
			}
			id, err := uuid.Parse(created.Resource.Id)
			if err != nil {
				return nil, fmt.Errorf("read the new folder's id: %w", err)
			}
			return service.repo.GetByID(ctx, id)
		}
		if err != nil {
			return nil, fmt.Errorf("look for folder %q: %w", name, err)
		}
		if existing.IsFolder {
			return &existing, nil
		}
		name += " files"
	}
}

// settle carries out the decision for one item and returns what to do once tx
// commits.
func (s *moduleRemovalService) settle(ctx context.Context, tx *gorm.DB, module *models.Module, item *removalItem, action client.RemovalAction, copies map[string]string) (func(), error) {
	if action == client.RemovalAction_REMOVAL_ACTION_REMOVE {
		if item.command != nil {
			return s.deleteCommand(ctx, tx, item.command.ID)
		}
		return s.dropEdges("workflow", item.workflow.ID), deleteWorkflowIn(ctx, tx, s.publisher, item.workflow)
	}

	steps, waits := item.steps, item.use.needed()
	if action == client.RemovalAction_REMOVAL_ACTION_KEEP_WITHOUT_STEPS {
		stripped, ok, err := withoutSteps(steps, item.use.stepIDs)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, twirp.NewErrorf(twirp.FailedPrecondition, "%q cannot run without the module's steps", item.proto.Name)
		}
		steps, waits = stripped, false
	}
	if len(item.use.fileKeys) > 0 {
		var err error
		if steps, err = withCopiedFiles(steps, module.ModuleID, copies); err != nil {
			return nil, err
		}
	}
	if item.command != nil {
		return s.keepCommand(ctx, tx, module, item.command, steps, waits)
	}
	return s.keepWorkflow(ctx, tx, module, item.workflow, steps, waits)
}

func (s *moduleRemovalService) keepWorkflow(ctx context.Context, tx *gorm.DB, module *models.Module, wf *models.WorkflowDefinition, steps string, waits bool) (func(), error) {
	var err error
	if wf.CreatedByType == ownerModule {
		kept := []keptItem{{ModuleID: wf.CreatedByRef, ManifestID: wf.ManifestID, ModuleContent: wf.ModuleContent}}
		if wf.KeptFrom, err = encodeList("kept_from", kept); err != nil {
			return nil, err
		}
		wf.Name = plainName(wf.Name, wf.CreatedByRef)
		wf.CreatedByType, wf.CreatedByRef, wf.ManifestID, wf.ModuleContent = "USER", "", "", ""
	}
	if waits {
		if wf.WaitingFor, err = waitFor(wf.WaitingFor, module.ModuleID, module.Name); err != nil {
			return nil, err
		}
	}
	if wf.Steps != steps {
		wf.Steps = steps
		wf.Revision++
	}
	return s.saveWorkflow(ctx, tx, wf)
}

// saveWorkflow writes a workflow and announces it.
func (s *moduleRemovalService) saveWorkflow(ctx context.Context, tx *gorm.DB, wf *models.WorkflowDefinition) (func(), error) {
	if err := tx.WithContext(ctx).Save(wf).Error; err != nil {
		return nil, fmt.Errorf("save: %w", err)
	}
	change := &commandWorkflowChange{workflow: wf, operation: "updated"}
	sync := func() { change.syncEdges(ctx, s.refRepo, s.logger) }
	if s.publisher == nil {
		return sync, nil
	}
	groupIDs, err := repo.NewWorkflowGroupRepository(tx).GroupIDsByWorkflow(ctx, []uuid.UUID{wf.ID})
	if err != nil {
		return nil, fmt.Errorf("read groups: %w", err)
	}
	return sync, s.publisher.PublishIn(ctx, tx, workers.PublishOptions{
		EntityType:      "workflow",
		EntityID:        wf.ID.String(),
		Operation:       "updated",
		Data:            buildWorkflowChangeData(wf, groupIDs[wf.ID]),
		AutoAcknowledge: true,
	})
}

func (s *moduleRemovalService) keepCommand(ctx context.Context, tx *gorm.DB, module *models.Module, cmd *models.Command, steps string, waits bool) (func(), error) {
	var change *commandWorkflowChange
	var err error
	if cmd.WorkflowID == nil {
		// Its actions run without a workflow until db-proxy can give it one.
		cmd.Actions = steps
	} else if change, err = s.commands.setCommandSteps(ctx, tx, cmd, steps); err != nil {
		return nil, err
	}
	if cmd.CreatedByType == ownerModule {
		additions, err := decodeAdditions(cmd.Additions)
		if err != nil {
			return nil, err
		}
		tasks, err := decodeMergeTasks(steps)
		if err != nil {
			return nil, err
		}
		additions = append(additions, commandAddition{
			ModuleID:      cmd.CreatedByRef,
			ManifestID:    cmd.ManifestID,
			Steps:         taskIDs(tasks),
			Kept:          true,
			ModuleContent: cmd.ModuleContent,
		})
		written, err := json.Marshal(additions)
		if err != nil {
			return nil, fmt.Errorf("write additions: %w", err)
		}
		cmd.Additions = string(written)
		cmd.CreatedByType, cmd.CreatedByRef, cmd.ManifestID, cmd.ModuleContent = "USER", "", "", ""
	}
	if waits {
		if cmd.WaitingFor, err = waitFor(cmd.WaitingFor, module.ModuleID, module.Name); err != nil {
			return nil, err
		}
	}
	return s.saveCommand(ctx, tx, cmd, change)
}

func (s *moduleRemovalService) saveCommand(ctx context.Context, tx *gorm.DB, cmd *models.Command, change *commandWorkflowChange) (func(), error) {
	if err := tx.WithContext(ctx).Save(cmd).Error; err != nil {
		return nil, fmt.Errorf("save: %w", err)
	}
	proto, err := s.commands.commandProto(ctx, tx, cmd)
	if err != nil {
		return nil, err
	}
	if err := change.announceIn(ctx, tx, s.publisher); err != nil {
		return nil, err
	}
	sync := func() {
		change.syncEdges(ctx, s.refRepo, s.logger)
		s.commands.syncCommandEdges(ctx, cmd, cmd.Actions, cmd.CreatedByType, cmd.CreatedByRef)
	}
	return sync, s.commands.publishCommandIn(ctx, tx, proto, "updated")
}

func (s *moduleRemovalService) deleteCommand(ctx context.Context, tx *gorm.DB, id uuid.UUID) (func(), error) {
	cmd, change, err := s.commands.deleteCommandIn(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	drop := s.dropEdges("command", cmd.ID)
	return func() {
		change.syncEdges(ctx, s.refRepo, s.logger)
		drop()
	}, nil
}

// dropEdges removes what a deleted item used. Best effort, like every write of
// these edges: they are a secondary index.
func (s *moduleRemovalService) dropEdges(sourceType string, id uuid.UUID) func() {
	return func() {
		if err := s.refRepo.DeleteEdgesBySource(context.Background(), sourceType, id); err != nil {
			s.logger.Error("Delete the edges of a removed item", "type", sourceType, "id", id, "error", err)
		}
	}
}

// deregister deletes everything the module registered with the engine and
// announces it.
func (s *moduleRemovalService) deregister(ctx context.Context, tx *gorm.DB, module *models.Module) error {
	modules := s.modules.WithDB(tx)
	id, key := module.ModuleID, module.ModuleKey

	triggers, err := modules.ListTriggersByModulePrefix(ctx, id, "")
	if err != nil {
		return fmt.Errorf("list triggers: %w", err)
	}
	actions, err := modules.ListActionsByModulePrefix(ctx, id, "")
	if err != nil {
		return fmt.Errorf("list actions: %w", err)
	}
	widgets, err := modules.ListWidgetsByModulePrefix(ctx, id, "")
	if err != nil {
		return fmt.Errorf("list widgets: %w", err)
	}
	tasks, err := modules.ListBackgroundTasksByModulePrefix(ctx, id, "")
	if err != nil {
		return fmt.Errorf("list background tasks: %w", err)
	}
	assets, err := modules.ListAssetsByModulePrefix(ctx, id, "")
	if err != nil {
		return fmt.Errorf("list assets: %w", err)
	}

	steps := []struct {
		entityType string
		remove     func(ctx context.Context, moduleID, createdByType string) (int64, error)
		count      int
		data       map[string]interface{}
	}{
		{"module.trigger", modules.DeleteTriggersByModulePrefix, len(triggers), buildTriggerDeregisteredData(id, key, triggers)},
		{"module.action", modules.DeleteActionsByModulePrefix, len(actions), buildActionDeregisteredData(id, key, actions)},
		{"module.widget", modules.DeleteWidgetsByModulePrefix, len(widgets), buildWidgetDeregisteredData(id, key, widgets)},
		{"module.background_task", modules.DeleteBackgroundTasksByModulePrefix, len(tasks), buildBackgroundTaskDeregisteredData(id, key, tasks)},
		{"module.asset", modules.DeleteAssetsByModulePrefix, len(assets), buildAssetDeregisteredData(id, key, assets)},
		{"module.function", func(ctx context.Context, _, _ string) (int64, error) {
			return 0, modules.DeleteFunctionsByModuleID(ctx, module.ID)
		}, len(module.Functions), buildFunctionDeregisteredData(id, key, module.Name, module.Version, module.Functions)},
	}
	for _, step := range steps {
		if _, err := step.remove(ctx, id, ""); err != nil {
			return fmt.Errorf("delete every %s: %w", step.entityType, err)
		}
		if s.publisher == nil || step.count == 0 {
			continue
		}
		if err := s.publisher.PublishIn(ctx, tx, workers.PublishOptions{
			EntityType:      step.entityType,
			Operation:       "deregistered",
			Data:            step.data,
			AutoAcknowledge: true,
		}); err != nil {
			return fmt.Errorf("announce every %s: %w", step.entityType, err)
		}
	}
	if err := modules.DeleteModuleResources(ctx, module.ID); err != nil {
		return fmt.Errorf("delete the list of what it installed: %w", err)
	}
	return nil
}

// announceInstances tells readers that a module's instances came or went.
func (s *moduleRemovalService) announceInstances(ctx context.Context, tx *gorm.DB, module *models.Module, operation string) error {
	if s.publisher == nil {
		return nil
	}
	instances, err := repo.NewModuleResourceInstanceRepository(tx).ListByModuleID(ctx, module.ID)
	if err != nil {
		return fmt.Errorf("list instances: %w", err)
	}
	for _, instance := range instances {
		if err := s.publisher.PublishIn(ctx, tx, workers.PublishOptions{
			EntityType:      "module.resource.instance",
			EntityID:        instance.ID.String(),
			Operation:       operation,
			Data:            buildResourceInstanceData(module, instance),
			AutoAcknowledge: true,
		}); err != nil {
			return fmt.Errorf("announce instance %s: %w", instance.ID, err)
		}
	}
	return nil
}

// removeModuleRow deletes the module, or leaves its row holding the instances
// the streamer made with it.
func (s *moduleRemovalService) removeModuleRow(ctx context.Context, tx *gorm.DB, plan *removalPlan, deleteSavedData bool) error {
	module := plan.module
	if err := s.announceInstances(ctx, tx, module, "deleted"); err != nil {
		return err
	}
	modules := s.modules.WithDB(tx)
	if !deleteSavedData && len(plan.instances) > 0 {
		return modules.Retire(ctx, module)
	}
	if err := modules.Delete(ctx, module); err != nil {
		return fmt.Errorf("delete the module: %w", err)
	}
	if !deleteSavedData {
		return nil
	}
	for _, setting := range []any{&models.ModuleSetting{}, &models.WidgetSetting{}} {
		if err := tx.WithContext(ctx).Where("module_id = ?", module.ModuleID).Delete(setting).Error; err != nil {
			return fmt.Errorf("delete settings: %w", err)
		}
	}
	// Last, since the storage file is outside tx: were tx to fail after this,
	// removing the module again clears nothing further and finishes.
	if _, err := s.storage.ExecContext(ctx, `DELETE FROM module_storage WHERE namespace = ?`, module.ModuleID); err != nil {
		return fmt.Errorf("delete saved values: %w", err)
	}
	return nil
}

func (s *moduleRemovalService) RetireModuleWorkflow(ctx context.Context, req *client.RetireModuleWorkflowRequest) (*client.ResponseStatus, error) {
	if req.ManifestId == "" {
		return nil, twirp.RequiredArgumentError("manifest_id")
	}
	sync := func() {}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		module, err := s.installedModule(ctx, tx, req.ModuleId)
		if err != nil {
			return err
		}
		wf, err := s.workflows.WithDB(tx).LockModuleWorkflow(ctx, req.ModuleId, req.ManifestId)
		if err != nil || wf == nil {
			return err
		}
		if !workflowEdited(wf) {
			sync = s.dropEdges("workflow", wf.ID)
			return deleteWorkflowIn(ctx, tx, s.publisher, wf)
		}
		// It can still run: an upgrade archives a trigger or action the new
		// version drops, which keeps working for what uses it.
		sync, err = s.keepWorkflow(ctx, tx, module, wf, wf.Steps, false)
		return err
	})
	if err != nil {
		return nil, removalError("take the workflow out of the module", err)
	}
	sync()
	return okStatus("Workflow taken out of the module"), nil
}
