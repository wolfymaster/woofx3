package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/twitchtv/twirp"
	client "github.com/wolfymaster/woofx3/clients/db"
	refsvc "github.com/wolfymaster/woofx3/db/app/services/resource_reference"
	"github.com/wolfymaster/woofx3/db/app/workers"
	"github.com/wolfymaster/woofx3/db/database/models"
	repo "github.com/wolfymaster/woofx3/db/database/repository"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"
)

type workflowService struct {
	workflowRepo  *repo.WorkflowRepository
	commandRepo   *repo.CommandRepository
	executionRepo *gorm.DB // no execution repository: models.WorkflowExecution helpers take this handle
	publisher     *workers.EventPublisher
	refRepo       *repo.ResourceReferenceRepository
}

func NewWorkflowService(
	workflowRepo *repo.WorkflowRepository,
	commandRepo *repo.CommandRepository,
	db interface{},
	publisher *workers.EventPublisher,
	refRepo *repo.ResourceReferenceRepository,
) client.WorkflowService {
	var dbConn *gorm.DB
	if gormDB, ok := db.(*gorm.DB); ok {
		dbConn = gormDB
	}

	return &workflowService{
		workflowRepo:  workflowRepo,
		commandRepo:   commandRepo,
		executionRepo: dbConn,
		publisher:     publisher,
		refRepo:       refRepo,
	}
}

// syncWorkflowEdges recomputes the resource_references edges for a workflow.
// Failures are logged but do not fail the parent request — edge tracking is a
// secondary index, and the source row has already been written successfully.
func (s *workflowService) syncWorkflowEdges(ctx context.Context,
	wf *models.WorkflowDefinition,
	createdByType, createdByRef string,
) {
	if s.refRepo == nil {
		return
	}
	src := refsvc.WorkflowSource{
		ID:                  wf.ID,
		Name:                wf.Name,
		SourceCreatedByType: createdByType,
		SourceCreatedByRef:  createdByRef,
	}
	edges := refsvc.ExtractWorkflowEdges(src, wf.Steps, wf.Trigger)
	if err := s.refRepo.ReplaceEdgesForSource(ctx, "workflow", wf.ID, edges); err != nil {
		log.Printf("workflow_service: ReplaceEdgesForSource failed for workflow %s: %v", wf.ID, err)
	}
}

// refuseCommandTrigger refuses a trigger of type "command" from the generic
// workflow RPCs. Such a workflow is run only by its command, which creates,
// renames and deletes it (setCommandSteps); one made here would be linked to
// no command and never run.
func refuseCommandTrigger(triggerJSON string) error {
	var trigger struct {
		Type string `json:"type"`
	}
	if json.Unmarshal([]byte(triggerJSON), &trigger) != nil || trigger.Type != commandTriggerType {
		return nil
	}
	return twirp.NewError(twirp.FailedPrecondition,
		"a workflow with a command trigger belongs to a chat command; write the command's steps instead")
}

// refuseCommandWorkflow refuses to change or delete wf through the generic
// workflow RPCs when it is a command's workflow: the command owns it, and
// deleting it or changing its trigger would leave the command running
// nothing, or running from its own announcement.
func (s *workflowService) refuseCommandWorkflow(ctx context.Context, wf *models.WorkflowDefinition) error {
	cmd, err := s.commandRepo.GetByWorkflowID(ctx, wf.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return twirp.InternalErrorWith(fmt.Errorf("find the command running workflow %s: %w", wf.ID, err))
	}
	return twirp.NewError(twirp.FailedPrecondition,
		fmt.Sprintf("workflow %s runs the chat command !%s; change it through the command", wf.ID, cmd.Command))
}

func (s *workflowService) CreateWorkflow(ctx context.Context, req *client.CreateWorkflowRequest) (*client.WorkflowResponse, error) {
	if req.RecordOnly {
		return s.recordModuleWorkflow(ctx, req)
	}
	if err := refuseCommandTrigger(req.TriggerJson); err != nil {
		return nil, err
	}
	// `steps_json` and `trigger_json` are the canonical workflow
	// definition. The typed `WorkflowStep` proto array was removed
	// in favor of these JSON columns, which the engine reads directly.
	stepsJSON := req.StepsJson
	if stepsJSON == "" {
		stepsJSON = "[]"
	}
	triggerJSON := req.TriggerJson
	if triggerJSON == "" {
		triggerJSON = "{}"
	}

	createdByType := req.CreatedByType
	if createdByType == "" {
		createdByType = "USER"
	}

	taxonomyJSON, err := json.Marshal(req.Taxonomy)
	if err != nil {
		return nil, twirp.InvalidArgumentError("taxonomy", "failed to marshal taxonomy")
	}

	// A workflow someone is authoring is inert at create time. The
	// contract documented in `docs/services/workflow/api.md` (and relied on by
	// the UI) is "always false on create; enable via
	// setWorkflowEnabled" — the request's `enabled` field is ignored so
	// callers can't accidentally ship a workflow live before they
	// intend to.
	//
	// A module's bundled workflow is the exception: it is part of what
	// installing the module means, so it honours `enabled` (barkloader
	// sends true) and the module works as soon as it is installed. The
	// upsert never touches `enabled` on conflict, so an upgrade keeps
	// whatever the streamer has since switched it to.
	moduleOwned := createdByType == "MODULE" && req.ManifestId != ""
	if moduleOwned {
		stored, err := s.workflowRepo.GetAll(ctx)
		if err != nil {
			return nil, twirp.InternalErrorWith(fmt.Errorf("failed to list workflows: %w", err))
		}
		triggerJSON, err = withModuleWorkflowOrder(triggerJSON, req.CreatedByRef, req.ManifestId, stored)
		if err != nil {
			return nil, twirp.InvalidArgumentError("trigger_json", err.Error())
		}
	}
	wf := &models.WorkflowDefinition{
		Name:          req.Name,
		Steps:         stepsJSON,
		Trigger:       triggerJSON,
		CreatedByType: createdByType,
		CreatedByRef:  req.CreatedByRef,
		ManifestID:    req.ManifestId,
		Taxonomy:      string(taxonomyJSON),
		Enabled:       moduleOwned && req.Enabled,
	}

	// MODULE-owned workflows (non-empty ManifestID) upsert on
	// (created_by_type, created_by_ref, manifest_id) so a module upgrade
	// updates the existing workflow in place instead of duplicating it.
	// USER-authored workflows always insert — ManifestID is empty and
	// isn't covered by that unique index.
	if moduleOwned {
		wf, err = s.registerModuleWorkflow(ctx, wf)
	} else {
		err = s.workflowRepo.Create(ctx, wf)
	}
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to create workflow: %w", err))
	}

	s.syncWorkflowEdges(ctx, wf, wf.CreatedByType, wf.CreatedByRef)

	// A module upgrade upserts a row that may already be in groups.
	groupIDs, err := s.groupIDsOf(ctx, wf.ID)
	if err != nil {
		return nil, err
	}
	if s.publisher != nil {
		// stylegate:ignore WFX-API-002 reason="CreateWorkflow writes its row outside a transaction; moving it is a separate change"
		s.publisher.Publish(ctx, workers.PublishOptions{
			Context:         ctx,
			EntityType:      "workflow",
			EntityID:        wf.ID.String(),
			Operation:       "created",
			Data:            buildWorkflowChangeData(wf, groupIDs),
			AutoAcknowledge: true,
		})
	}

	return &client.WorkflowResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Workflow created successfully",
		},
		Workflow: s.workflowToProto(wf, groupIDs),
	}, nil
}

func (s *workflowService) GetWorkflow(ctx context.Context, req *client.GetWorkflowRequest) (*client.WorkflowResponse, error) {
	id, err := uuid.Parse(req.Id)
	if err != nil {
		return nil, twirp.InvalidArgumentError("id", "invalid UUID format")
	}

	wf, err := s.workflowRepo.GetByID(ctx, id)
	if err != nil {
		return nil, lookupError("workflow", err)
	}
	groupIDs, err := s.groupIDsOf(ctx, wf.ID)
	if err != nil {
		return nil, err
	}

	return &client.WorkflowResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Workflow retrieved successfully",
		},
		Workflow: s.workflowToProto(wf, groupIDs),
	}, nil
}

func (s *workflowService) UpdateWorkflow(ctx context.Context, req *client.UpdateWorkflowRequest) (*client.WorkflowResponse, error) {
	id, err := uuid.Parse(req.Id)
	if err != nil {
		return nil, twirp.InvalidArgumentError("id", "invalid UUID format")
	}

	wf, err := s.workflowRepo.GetByID(ctx, id)
	if err != nil {
		return nil, twirp.NotFoundError("workflow not found")
	}
	if err := s.refuseCommandWorkflow(ctx, wf); err != nil {
		return nil, err
	}
	if err := refuseCommandTrigger(req.TriggerJson); err != nil {
		return nil, err
	}

	baseRevision := wf.Revision
	if req.ExpectedRevision != nil && *req.ExpectedRevision != baseRevision {
		return nil, staleRevisionError()
	}

	// Update fields. Patch semantics: scalar fields with non-zero values
	// overwrite; zero values are treated as "not set" (legacy contract
	// — see UpdateWorkflowRequest doc in workflow.proto). `enabled` is
	// proto3-`optional` so we can distinguish "do not touch" (nil) from
	// "set to false" (`*v == false`); the dedicated UI toggle relies on
	// this to disable a workflow without rewriting any other field.
	if req.Name != "" {
		wf.Name = req.Name
	}

	triggerJSON := req.TriggerJson
	if triggerJSON == "" {
		triggerJSON = wf.Trigger
	}
	if wf.CreatedByType == "USER" && wf.ManifestID == "" {
		stored, err := s.workflowRepo.GetAll(ctx)
		if err != nil {
			return nil, twirp.InternalErrorWith(fmt.Errorf("list workflows to place %s: %w", wf.ID, err))
		}
		triggerJSON, err = withOwnWorkflowOrder(triggerJSON, stored, wf.ID)
		if err != nil {
			return nil, twirp.InvalidArgumentError("trigger_json", err.Error())
		}
	}
	if req.StepsJson != "" && req.StepsJson != wf.Steps || triggerJSON != wf.Trigger {
		wf.Revision = baseRevision + 1
	}
	if req.StepsJson != "" {
		wf.Steps = req.StepsJson
	}
	wf.Trigger = triggerJSON

	var groupIDs []uuid.UUID
	err = s.executionRepo.Transaction(func(tx *gorm.DB) error {
		groups := repo.NewWorkflowGroupRepository(tx)
		// The switch is read again under the row lock, so a group that switched
		// this workflow since it was read above is neither lost nor undone.
		locked, err := groups.LockWorkflows(ctx, []uuid.UUID{wf.ID})
		if err != nil {
			return fmt.Errorf("lock workflow: %w", err)
		}
		if len(locked) != 1 {
			return twirp.NotFoundError("workflow not found")
		}
		wf.Enabled, wf.PreGroupEnabled = locked[0].Enabled, locked[0].PreGroupEnabled
		wf.KeptFrom, wf.WaitingFor = locked[0].KeptFrom, locked[0].WaitingFor
		wasWaiting := wf.WaitingFor != ""
		if wf.WaitingFor, err = stillWaiting(wf.WaitingFor, wf.Steps, wf.Trigger); err != nil {
			return err
		}
		switch {
		case wf.WaitingFor != "":
			// Shown as off, so a save may repeat that; what the workflow goes
			// back to stays as it was.
			if req.Enabled != nil && *req.Enabled {
				return waitingError(wf.WaitingFor)
			}
		case req.Enabled == nil && wasWaiting:
			// The edit freed it from the module, and it stays off as shown.
			wf.Enabled, wf.PreGroupEnabled = manualState(false, wf.PreGroupEnabled)
		case req.Enabled != nil:
			// While a group holds the workflow, a manual switch is also the
			// state it goes back to once the groups let go.
			wf.Enabled, wf.PreGroupEnabled = manualState(*req.Enabled, wf.PreGroupEnabled)
		}
		if err := wf.UpdateAtRevision(tx, baseRevision); err != nil {
			return err
		}
		if wf.PreGroupEnabled != nil {
			if err := tx.Model(&models.WorkflowDefinition{}).Where("id = ?", wf.ID).
				Update("pre_group_enabled", wf.PreGroupEnabled).Error; err != nil {
				return fmt.Errorf("save the state to restore: %w", err)
			}
		}
		byWorkflow, err := groups.GroupIDsByWorkflow(ctx, []uuid.UUID{wf.ID})
		if err != nil {
			return fmt.Errorf("read groups: %w", err)
		}
		groupIDs = byWorkflow[wf.ID]
		if s.publisher == nil {
			return nil
		}
		return s.publisher.PublishIn(ctx, tx, workers.PublishOptions{
			Context:         ctx,
			EntityType:      "workflow",
			EntityID:        wf.ID.String(),
			Operation:       "updated",
			Data:            buildWorkflowChangeData(wf, groupIDs),
			AutoAcknowledge: true,
		})
	})
	if errors.Is(err, models.ErrWorkflowRevisionStale) {
		return nil, staleRevisionError()
	}
	var twerr twirp.Error
	if errors.As(err, &twerr) {
		return nil, twerr
	}
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to update workflow: %w", err))
	}

	// UpdateWorkflow does not re-carry created_by metadata in the request;
	// origin is set at create time and is immutable. Re-sync the edge set
	// using whatever the row already has, so module-owned workflows keep
	// their MODULE attribution after an update.
	s.syncWorkflowEdges(ctx, wf, wf.CreatedByType, wf.CreatedByRef)

	// The save has already succeeded, so a merge that can't happen leaves the
	// workflows apart and is tried again at the next save or start.
	merged, err := s.mergeSameTrigger(ctx, wf.ID)
	if err != nil {
		log.Printf("workflow_service: leaving workflows sharing the trigger of %s unmerged: %v", wf.ID, err)
	} else if merged != nil {
		wf = merged.survivor
	}

	return &client.WorkflowResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Workflow updated successfully",
		},
		Workflow: s.workflowToProto(wf, groupIDs),
	}, nil
}

// waitingError refuses to switch on an item that needs a removed module.
func waitingError(waitingFor string) error {
	modules := waitingProtos(waitingFor)
	names := make([]string, len(modules))
	for i, module := range modules {
		names[i] = module.Name
	}
	return twirp.NewErrorf(twirp.FailedPrecondition, "needs %s, which is not installed", strings.Join(names, " and "))
}

func staleRevisionError() error {
	return twirp.NewError(twirp.Aborted, models.ErrWorkflowRevisionStale.Error())
}

func (s *workflowService) DeleteWorkflow(ctx context.Context, req *client.DeleteWorkflowRequest) (*client.ResponseStatus, error) {
	id, err := uuid.Parse(req.Id)
	if err != nil {
		return nil, twirp.InvalidArgumentError("id", "invalid UUID format")
	}

	wf, err := s.workflowRepo.GetByID(ctx, id)
	if err != nil {
		return nil, twirp.NotFoundError("workflow not found")
	}
	if err := s.refuseCommandWorkflow(ctx, wf); err != nil {
		return nil, err
	}

	err = s.executionRepo.Transaction(func(tx *gorm.DB) error {
		return deleteWorkflowIn(ctx, tx, s.publisher, wf)
	})
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to delete workflow: %w", err))
	}

	if s.refRepo != nil {
		if err := s.refRepo.DeleteEdgesBySource(ctx, "workflow", wf.ID); err != nil {
			// stylegate:ignore GO-LAY-002 reason="workflowService has no injected logger; the edge cleanup log is unchanged"
			log.Printf("workflow_service: DeleteEdgesBySource failed for workflow %s: %v", wf.ID, err)
		}
	}

	return &client.ResponseStatus{
		Code:    client.ResponseStatus_OK,
		Message: "Workflow deleted successfully",
	}, nil
}

// deleteWorkflowIn deletes wf and announces it, inside tx.
func deleteWorkflowIn(ctx context.Context, tx *gorm.DB, publisher *workers.EventPublisher, wf *models.WorkflowDefinition) error {
	workflowID := wf.ID.String()
	// Its saved state goes with the row; the groups it was in simply have
	// one member fewer, and say so.
	leftGroups, err := leaveWorkflowGroups(ctx, tx, wf.ID)
	if err != nil {
		return err
	}
	if err := tx.Delete(wf).Error; err != nil {
		return err
	}
	if publisher == nil {
		return nil
	}
	// Echo projectionKey on deletes too so the UI can dedupe a delete
	// that arrives from multiple engine instances pointing at the same
	// projection row. Empty for USER-authored workflows (no projection).
	deletePayload := map[string]any{"id": workflowID}
	if pk := projectionKeyFor(wf.CreatedByType, wf.CreatedByRef, "workflow", wf.ManifestID); pk != "" {
		deletePayload["projection_key"] = pk
	}
	if err := publisher.PublishIn(ctx, tx, workers.PublishOptions{
		Context:         ctx,
		EntityType:      "workflow",
		EntityID:        workflowID,
		Operation:       "deleted",
		Data:            deletePayload,
		AutoAcknowledge: true,
	}); err != nil {
		return err
	}
	return announceWorkflowGroupsIn(ctx, tx, publisher, leftGroups)
}

func (s *workflowService) ListWorkflows(ctx context.Context, req *client.ListWorkflowsRequest) (*client.ListWorkflowsResponse, error) {
	var workflows []*models.WorkflowDefinition
	var err error

	if req.IncludeDisabled {
		workflows, err = s.workflowRepo.GetAll(ctx)
	} else {
		workflows, err = s.workflowRepo.GetByEnabled(ctx, true)
	}

	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to list workflows: %w", err))
	}

	groupIDs, err := repo.NewWorkflowGroupRepository(s.executionRepo).GroupIDsByWorkflow(ctx, nil)
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to list workflow groups: %w", err))
	}
	protoWorkflows := make([]*client.Workflow, len(workflows))
	for i, wf := range workflows {
		protoWorkflows[i] = s.workflowToProto(wf, groupIDs[wf.ID])
	}

	return &client.ListWorkflowsResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Workflows retrieved successfully",
		},
		Workflows:  protoWorkflows,
		TotalCount: int32(len(protoWorkflows)),
		Page:       req.Page,
		PageSize:   req.PageSize,
	}, nil
}

func (s *workflowService) ExecuteWorkflow(ctx context.Context, req *client.ExecuteWorkflowRequest) (*client.ExecuteWorkflowResponse, error) {
	workflowID, err := uuid.Parse(req.WorkflowId)
	if err != nil {
		return nil, twirp.InvalidArgumentError("workflow_id", "invalid UUID format")
	}

	// Get workflow to verify it exists
	_, err = s.workflowRepo.GetByID(ctx, workflowID)
	if err != nil {
		return nil, twirp.NotFoundError("workflow not found")
	}

	// Marshal inputs - ensure valid JSON (empty object if nil/empty)
	inputsJSON := "{}"
	if len(req.Inputs) > 0 {
		jsonBytes, err := json.Marshal(req.Inputs)
		if err != nil {
			return nil, twirp.InternalErrorWith(fmt.Errorf("failed to marshal inputs: %w", err))
		}
		inputsJSON = string(jsonBytes)
	}

	// Create execution record
	var startedByID *uuid.UUID
	if req.StartedBy != "" {
		parsed, parseErr := uuid.Parse(req.StartedBy)
		if parseErr != nil {
			return nil, twirp.InvalidArgumentError("started_by", "invalid UUID format")
		}
		startedByID = &parsed
	}

	exec := &models.WorkflowExecution{
		WorkflowID: workflowID,
		UserID:     startedByID,
		Status:     models.WorkflowStatusPending,
		Input:      inputsJSON,
		Output:     "{}",
	}

	err = exec.Create(s.executionRepo)
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to create execution: %w", err))
	}

	if s.publisher != nil {
		s.publisher.Publish(ctx, workers.PublishOptions{
			Context:         ctx,
			EntityType:      "workflow_execution",
			EntityID:        exec.ID.String(),
			Operation:       "created",
			Data:            exec,
			AutoAcknowledge: true,
		})
	}

	return &client.ExecuteWorkflowResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Workflow execution started",
		},
		ExecutionId: exec.ID.String(),
		Async:       req.Async,
	}, nil
}

func (s *workflowService) GetWorkflowExecution(ctx context.Context, req *client.GetWorkflowExecutionRequest) (*client.WorkflowExecutionResponse, error) {
	id, err := uuid.Parse(req.Id)
	if err != nil {
		return nil, twirp.InvalidArgumentError("id", "invalid UUID format")
	}

	exec, err := models.GetWorkflowExecutionByID(s.executionRepo, id)
	if err != nil {
		return nil, lookupError("workflow execution", err)
	}

	execProto, err := s.executionToProto(exec)
	if err != nil {
		return nil, err
	}

	return &client.WorkflowExecutionResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Workflow execution retrieved successfully",
		},
		Execution: execProto,
	}, nil
}

func (s *workflowService) ListWorkflowExecutions(ctx context.Context, req *client.ListWorkflowExecutionsRequest) (*client.ListWorkflowExecutionsResponse, error) {
	// TODO: honor status, startedBy, from/to and page; no caller filters or
	// pages by them yet, so only workflowId and pageSize are applied.
	var workflowID *uuid.UUID
	if req.WorkflowId != "" {
		id, err := uuid.Parse(req.WorkflowId)
		if err != nil {
			return nil, twirp.InvalidArgumentError("workflow_id", "invalid UUID format")
		}
		workflowID = &id
	}
	executions, err := models.GetRecentWorkflowExecutions(s.executionRepo, workflowID, int(req.PageSize))
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to list executions: %w", err))
	}

	protoExecutions := make([]*client.WorkflowExecution, len(executions))
	for i, exec := range executions {
		protoExecution, err := s.executionToProto(&exec)
		if err != nil {
			return nil, err
		}
		protoExecutions[i] = protoExecution
	}

	return &client.ListWorkflowExecutionsResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Workflow executions retrieved successfully",
		},
		Executions: protoExecutions,
		TotalCount: int32(len(protoExecutions)),
		Page:       req.Page,
		PageSize:   req.PageSize,
	}, nil
}

func (s *workflowService) CancelWorkflowExecution(ctx context.Context, req *client.CancelWorkflowExecutionRequest) (*client.ResponseStatus, error) {
	id, err := uuid.Parse(req.Id)
	if err != nil {
		return nil, twirp.InvalidArgumentError("id", "invalid UUID format")
	}

	exec, err := models.GetWorkflowExecutionByID(s.executionRepo, id)
	if err != nil {
		return nil, lookupError("workflow execution", err)
	}

	err = exec.MarkAsCancelled(s.executionRepo)
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to cancel execution: %w", err))
	}

	if s.publisher != nil {
		s.publisher.Publish(ctx, workers.PublishOptions{
			Context:         ctx,
			EntityType:      "workflow_execution",
			EntityID:        exec.ID.String(),
			Operation:       "cancelled",
			Data:            exec,
			AutoAcknowledge: true,
		})
	}

	return &client.ResponseStatus{
		Code:    client.ResponseStatus_OK,
		Message: "Workflow execution cancelled successfully",
	}, nil
}

// RecordWorkflowRun records a run the engine has already started.
//
// Distinct from ExecuteWorkflow, which asked for a run and left a `pending` row
// for something to pick up: nothing ever did. Here the engine owns the id and
// is reporting a run already underway, so the row is written `running` -- there
// is no queue and nothing downstream to start it.
//
// The run has no user: a run triggered by a Twitch follow is attributable to no
// person, and the engine has no notion of users at all.
func (s *workflowService) RecordWorkflowRun(ctx context.Context, req *client.RecordWorkflowRunRequest) (*client.WorkflowExecutionResponse, error) {
	id, err := uuid.Parse(req.Id)
	if err != nil {
		return nil, twirp.InvalidArgumentError("id", "invalid UUID format")
	}
	workflowID, err := uuid.Parse(req.WorkflowId)
	if err != nil {
		return nil, twirp.InvalidArgumentError("workflow_id", "invalid UUID format")
	}

	startedAt := time.Now()
	if req.StartedAt != nil {
		startedAt = req.StartedAt.AsTime()
	}

	exec := &models.WorkflowExecution{
		ID:           id,
		WorkflowID:   workflowID,
		Status:       models.WorkflowStatusRunning,
		Input:        "{}",
		Output:       "{}",
		TriggerEvent: jsonOrEmptyObject(req.TriggerEventJson),
		TriggeredBy:  req.TriggeredBy,
		DryRun:       req.DryRun,
		StartedAt:    &startedAt,
	}
	if err := exec.Create(s.executionRepo); err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to record workflow run: %w", err))
	}

	s.publishExecution(ctx, exec, "created")

	execProto, err := s.executionToProto(exec)
	if err != nil {
		return nil, err
	}

	return &client.WorkflowExecutionResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Workflow run recorded",
		},
		Execution: execProto,
	}, nil
}

// UpdateWorkflowRunStatus advances a recorded run to its terminal state.
//
// A terminal status is final. A run cancelled by hand whose last step returns
// afterwards, or a report delivered twice, must not move the row back out of
// the outcome already recorded, so the write is conditional on the row not
// being terminal yet, decided by the database rather than by a read that
// another writer could overtake. Repeating the status the row already has is
// accepted as a no-op; any other change to a settled row is refused with
// FailedPrecondition.
func (s *workflowService) UpdateWorkflowRunStatus(ctx context.Context, req *client.UpdateWorkflowRunStatusRequest) (*client.WorkflowExecutionResponse, error) {
	id, err := uuid.Parse(req.Id)
	if err != nil {
		return nil, twirp.InvalidArgumentError("id", "invalid UUID format")
	}
	if req.Status == "" {
		return nil, twirp.RequiredArgumentError("status")
	}

	status := models.WorkflowExecutionStatus(req.Status)
	updates := map[string]any{"status": status}
	if req.Error != "" {
		updates["error"] = req.Error
	}
	if req.OutputJson != "" {
		updates["output"] = req.OutputJson
	}
	// Only a terminal state carries a completion time. A run still reported as
	// running has not finished, and stamping one would make it look as though
	// it had to everything that reads these rows.
	if models.IsTerminalWorkflowStatus(status) {
		completedAt := time.Now()
		if req.CompletedAt != nil {
			completedAt = req.CompletedAt.AsTime()
		}
		updates["completed_at"] = completedAt
	}
	updates["updated_at"] = time.Now()

	result := s.executionRepo.Model(&models.WorkflowExecution{}).
		Where("id = ? AND status NOT IN ?", id, models.TerminalWorkflowStatuses()).
		Updates(updates)
	if result.Error != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to update workflow run: %w", result.Error))
	}

	exec, err := models.GetWorkflowExecutionByID(s.executionRepo, id)
	if err != nil {
		return nil, lookupError("workflow execution", err)
	}

	execProto, err := s.executionToProto(exec)
	if err != nil {
		return nil, err
	}

	if result.RowsAffected == 0 {
		if exec.Status != status {
			return nil, twirp.NewError(twirp.FailedPrecondition,
				fmt.Sprintf("workflow run already %s; cannot change it to %s", exec.Status, status))
		}
		return &client.WorkflowExecutionResponse{
			Status: &client.ResponseStatus{
				Code:    client.ResponseStatus_OK,
				Message: "Workflow run already " + string(exec.Status),
			},
			Execution: execProto,
		}, nil
	}

	s.publishExecution(ctx, exec, "updated")

	return &client.WorkflowExecutionResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Workflow run updated",
		},
		Execution: execProto,
	}, nil
}

// RecordWorkflowRunStep records one step's outcome within a recorded run.
//
// Upserted rather than inserted: delivery is at-least-once, and a retried call
// repeats a report of an attempt that is already stored.
func (s *workflowService) RecordWorkflowRunStep(ctx context.Context, req *client.RecordWorkflowRunStepRequest) (*client.ResponseStatus, error) {
	executionID, err := uuid.Parse(req.ExecutionId)
	if err != nil {
		return nil, twirp.InvalidArgumentError("execution_id", "invalid UUID format")
	}

	if req.TaskId == "" {
		return nil, twirp.RequiredArgumentError("task_id")
	}

	// The column requires a positive attempt. An unset field means the caller
	// does not track retries, which is the first attempt.
	attempt := int(req.Attempt)
	if attempt < 1 {
		attempt = 1
	}

	step := &models.WorkflowExecutionStep{
		ExecutionID: executionID,
		TaskID:      req.TaskId,
		Name:        req.Name,
		Status:      req.Status,
		Attempt:     attempt,
		StepIndex:   int(req.StepIndex),
		Inputs:      jsonOrEmptyObject(req.InputsJson),
		Outputs:     jsonOrEmptyObject(req.OutputsJson),
		Error:       req.Error,
		DurationMs:  req.DurationMs,
	}
	if req.StartedAt != nil {
		startedAt := req.StartedAt.AsTime()
		step.StartedAt = &startedAt
	}
	if req.CompletedAt != nil {
		completedAt := req.CompletedAt.AsTime()
		step.CompletedAt = &completedAt
	}

	if err := models.UpsertWorkflowExecutionStep(s.executionRepo, step); err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to record workflow run step: %w", err))
	}

	if s.publisher != nil {
		s.publisher.Publish(ctx, workers.PublishOptions{
			Context:         ctx,
			EntityType:      "workflow_execution_step",
			EntityID:        step.ID.String(),
			Operation:       "recorded",
			Data:            step,
			AutoAcknowledge: true,
		})
	}

	return &client.ResponseStatus{
		Code:    client.ResponseStatus_OK,
		Message: "Workflow run step recorded",
	}, nil
}

// publishExecution announces a run row change on the outbox.
func (s *workflowService) publishExecution(ctx context.Context, exec *models.WorkflowExecution, operation string) {
	if s.publisher == nil {
		return
	}
	s.publisher.Publish(ctx, workers.PublishOptions{
		EntityType:      "workflow_execution",
		EntityID:        exec.ID.String(),
		Operation:       operation,
		Data:            exec,
		AutoAcknowledge: true,
	})
}

// jsonOrEmptyObject keeps a JSONB column valid. An empty string is not JSON,
// and a step with no parameters legitimately has nothing to record.
func jsonOrEmptyObject(raw string) string {
	if raw == "" {
		return "{}"
	}
	return raw
}

// Helper functions to convert between database models and protobuf messages

// groupIDsOf returns the workflow groups workflowID belongs to.
func (s *workflowService) groupIDsOf(ctx context.Context, workflowID uuid.UUID) ([]uuid.UUID, error) {
	byWorkflow, err := repo.NewWorkflowGroupRepository(s.executionRepo).GroupIDsByWorkflow(ctx, []uuid.UUID{workflowID})
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("read groups of workflow %s: %w", workflowID, err))
	}
	return byWorkflow[workflowID], nil
}

func (s *workflowService) workflowToProto(wf *models.WorkflowDefinition, groupIDs []uuid.UUID) *client.Workflow {
	var taxonomy []string
	if wf.Taxonomy != "" {
		json.Unmarshal([]byte(wf.Taxonomy), &taxonomy)
	}
	if taxonomy == nil {
		taxonomy = []string{}
	}

	// `steps_json` and `trigger_json` are the canonical workflow shape
	// the engine consumes. The typed `WorkflowStep` proto array was
	// removed in favor of these JSON columns.
	return &client.Workflow{
		Id:            wf.ID.String(),
		Name:          wf.Name,
		Enabled:       wf.On(),
		WaitingFor:    waitingProtos(wf.WaitingFor),
		CreatedAt:     timestamppb.New(wf.CreatedAt),
		UpdatedAt:     timestamppb.New(wf.UpdatedAt),
		StepsJson:     wf.Steps,
		TriggerJson:   wf.Trigger,
		Revision:      wf.Revision,
		CreatedByType: wf.CreatedByType,
		CreatedByRef:  wf.CreatedByRef,
		ManifestId:    wf.ManifestID,
		Taxonomy:      taxonomy,
		GroupIds:      uuidStrings(groupIDs),
	}
}

func (s *workflowService) executionToProto(exec *models.WorkflowExecution) (*client.WorkflowExecution, error) {
	steps, err := s.executionSteps(exec.ID)
	if err != nil {
		return nil, err
	}

	// Unmarshal inputs/outputs from JSON
	var inputs, outputs map[string]string
	if exec.Input != "" {
		json.Unmarshal([]byte(exec.Input), &inputs)
	}
	if exec.Output != "" {
		json.Unmarshal([]byte(exec.Output), &outputs)
	}

	var startedAt, completedAt, createdAt, updatedAt *timestamppb.Timestamp
	if exec.StartedAt != nil {
		startedAt = timestamppb.New(*exec.StartedAt)
	}
	if exec.CompletedAt != nil {
		completedAt = timestamppb.New(*exec.CompletedAt)
	}
	if !exec.CreatedAt.IsZero() {
		createdAt = timestamppb.New(exec.CreatedAt)
	}
	if !exec.UpdatedAt.IsZero() {
		updatedAt = timestamppb.New(exec.UpdatedAt)
	}

	return &client.WorkflowExecution{
		Id:               exec.ID.String(),
		WorkflowId:       exec.WorkflowID.String(),
		Status:           string(exec.Status),
		StartedBy:        startedByString(exec.UserID),
		Inputs:           inputs,
		Outputs:          outputs,
		Error:            exec.Error,
		StartedAt:        startedAt,
		CompletedAt:      completedAt,
		CreatedAt:        createdAt,
		UpdatedAt:        updatedAt,
		Steps:            steps,
		TriggerEventJson: exec.TriggerEvent,
		TriggeredBy:      exec.TriggeredBy,
		DryRun:           exec.DryRun,
	}, nil
}

// executionSteps returns a run's steps in the order it ran them.
//
// A read failure is an error, never an empty list: a run reported with no steps
// is indistinguishable from a run that has not started any.
func (s *workflowService) executionSteps(executionID uuid.UUID) ([]*client.ExecutionStep, error) {
	steps, err := models.GetWorkflowExecutionSteps(s.executionRepo, executionID)
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("read steps of workflow run %s: %w", executionID, err))
	}

	out := make([]*client.ExecutionStep, len(steps))
	for i := range steps {
		out[i] = stepToProto(&steps[i])
	}
	return out, nil
}

// lookupError maps a failed single-row read: only a missing row is NotFound,
// anything else (connection loss, query failure) is an internal error so
// callers can tell "no such row" from "could not look".
func lookupError(what string, err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return twirp.NotFoundError(what + " not found")
	}
	return twirp.InternalErrorWith(fmt.Errorf("get %s: %w", what, err))
}

func stepToProto(step *models.WorkflowExecutionStep) *client.ExecutionStep {
	var startedAt, completedAt *timestamppb.Timestamp
	if step.StartedAt != nil {
		startedAt = timestamppb.New(*step.StartedAt)
	}
	if step.CompletedAt != nil {
		completedAt = timestamppb.New(*step.CompletedAt)
	}

	return &client.ExecutionStep{
		Id:          step.ID.String(),
		StepId:      step.TaskID,
		Name:        step.Name,
		Status:      step.Status,
		Attempt:     int32(step.Attempt),
		StepIndex:   int32(step.StepIndex),
		InputsJson:  step.Inputs,
		OutputsJson: step.Outputs,
		Error:       step.Error,
		StartedAt:   startedAt,
		CompletedAt: completedAt,
		DurationMs:  step.DurationMs,
		CreatedAt:   timestamppb.New(step.CreatedAt),
		UpdatedAt:   timestamppb.New(step.UpdatedAt),
	}
}

// startedByString renders a run's user for the wire, where "" means no person
// started the run.
func startedByString(userID *uuid.UUID) string {
	if userID == nil {
		return ""
	}
	return userID.String()
}
