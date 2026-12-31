package services

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/wolfymaster/woofx3/db/app/workers"
	"github.com/wolfymaster/woofx3/db/database/models"
	repo "github.com/wolfymaster/woofx3/db/database/repository"
	"gorm.io/gorm"
)

// storedTrigger is the part of a workflow's trigger that decides its place
// among the other workflows on its event.
type storedTrigger struct {
	Type  string `json:"type"`
	Event string `json:"event"`
	Order *int   `json:"order"`
}

const eventTriggerType = "event"

// identityFields are the trigger fields triggerIdentity knows. A trigger with any
// other field may start on something they don't say, so it has no identity.
var identityFields = []string{"$ref", "type", "event", "conditions", "order"}

// triggerIdentity is what makes two triggers the same trigger: the event and the
// set of conditions, in any order. Must match triggerIdentity in the UI's
// shared/trigger-identity.ts. ok is false for a trigger that isn't one of these.
func triggerIdentity(triggerJSON string) (identity string, ok bool) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(triggerJSON), &fields); err != nil {
		return "", false
	}
	for field := range fields {
		if !slices.Contains(identityFields, field) {
			return "", false
		}
	}
	var trigger struct {
		Type       string           `json:"type"`
		Event      string           `json:"event"`
		Conditions []map[string]any `json:"conditions"`
	}
	if err := json.Unmarshal([]byte(triggerJSON), &trigger); err != nil {
		return "", false
	}
	if trigger.Type != eventTriggerType || trigger.Event == "" {
		return "", false
	}
	conditions := make([]string, 0, len(trigger.Conditions))
	for _, condition := range trigger.Conditions {
		// Marshalling a map sorts its keys, which makes the text comparable.
		written, err := json.Marshal(condition)
		if err != nil {
			return "", false
		}
		conditions = append(conditions, string(written))
	}
	sort.Strings(conditions)
	return trigger.Event + "\x00" + strings.Join(slices.Compact(conditions), "\x00"), true
}

// withModuleWorkflowOrder returns triggerJSON holding the order a module's
// workflow runs in among the workflows on its event, so everything listed
// under one trigger runs top to bottom and a failure in one module's steps
// leaves the next module's alone (docs/services/workflow/execution.md).
//
// A workflow already stored keeps its order: an upgrade must not undo where the
// streamer put it. A new one goes last. Two installs racing can take the same
// order, which the engine resolves by workflow id, so no lock is taken for it.
func withModuleWorkflowOrder(
	triggerJSON string,
	createdByRef string,
	manifestID string,
	stored []*models.WorkflowDefinition,
) (string, error) {
	var trigger storedTrigger
	if err := json.Unmarshal([]byte(triggerJSON), &trigger); err != nil {
		return "", fmt.Errorf("read trigger: %w", err)
	}
	if trigger.Type != eventTriggerType || trigger.Event == "" {
		return triggerJSON, nil
	}

	next := 0
	var kept *int
	for _, row := range stored {
		var other storedTrigger
		// A row with an unreadable trigger has no place in any event's order.
		if err := json.Unmarshal([]byte(row.Trigger), &other); err != nil {
			continue
		}
		if other.Type != eventTriggerType || other.Event != trigger.Event || other.Order == nil {
			continue
		}
		if row.CreatedByType == "MODULE" && row.CreatedByRef == createdByRef && row.ManifestID == manifestID {
			kept = other.Order
		}
		if *other.Order >= next {
			next = *other.Order + 1
		}
	}
	if kept != nil {
		next = *kept
	}

	return withTriggerOrder(triggerJSON, next)
}

// withOwnWorkflowOrder returns triggerJSON holding the order a streamer's
// workflow runs in, so what the Alerts page lists is what happens: their own
// steps run before any module's on the same trigger, and every one of their
// workflows waits its turn. A workflow already in the right place is returned
// as it is. A trigger without an identity is left alone, because it
// isn't listed under another workflow's trigger.
func withOwnWorkflowOrder(triggerJSON string, stored []*models.WorkflowDefinition, id uuid.UUID) (string, error) {
	identity, ok := triggerIdentity(triggerJSON)
	if !ok {
		return triggerJSON, nil
	}
	var trigger storedTrigger
	if err := json.Unmarshal([]byte(triggerJSON), &trigger); err != nil {
		return "", fmt.Errorf("read trigger: %w", err)
	}

	var lowestModule *int
	next := 0
	for _, row := range stored {
		var other storedTrigger
		// A row with an unreadable trigger has no place in any event's order.
		if row.ID == id || json.Unmarshal([]byte(row.Trigger), &other) != nil {
			continue
		}
		if other.Type != eventTriggerType || other.Event != trigger.Event || other.Order == nil {
			continue
		}
		if *other.Order >= next {
			next = *other.Order + 1
		}
		otherIdentity, ok := triggerIdentity(row.Trigger)
		if row.CreatedByType == "MODULE" && ok && otherIdentity == identity &&
			(lowestModule == nil || *other.Order < *lowestModule) {
			lowestModule = other.Order
		}
	}

	switch {
	case lowestModule != nil && (trigger.Order == nil || *trigger.Order >= *lowestModule):
		return withTriggerOrder(triggerJSON, *lowestModule-1)
	case trigger.Order == nil:
		return withTriggerOrder(triggerJSON, next)
	}
	return triggerJSON, nil
}

func withTriggerOrder(triggerJSON string, order int) (string, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(triggerJSON), &fields); err != nil {
		return "", fmt.Errorf("read trigger: %w", err)
	}
	written, err := json.Marshal(order)
	if err != nil {
		return "", fmt.Errorf("write trigger order: %w", err)
	}
	fields["order"] = written
	trigger, err := json.Marshal(fields)
	if err != nil {
		return "", fmt.Errorf("write trigger: %w", err)
	}
	return string(trigger), nil
}

// placeOwnWorkflow stores the order withOwnWorkflowOrder gives row, updating row
// so a later row is placed against it.
func (s *workflowService) placeOwnWorkflow(ctx context.Context, row *models.WorkflowDefinition, stored []*models.WorkflowDefinition) error {
	trigger, err := withOwnWorkflowOrder(row.Trigger, stored, row.ID)
	if err != nil || trigger == row.Trigger {
		return err
	}
	baseRevision := row.Revision
	row.Trigger = trigger
	row.Revision = baseRevision + 1
	return s.executionRepo.Transaction(func(tx *gorm.DB) error {
		if err := row.UpdateAtRevision(tx, baseRevision); err != nil {
			return fmt.Errorf("save order: %w", err)
		}
		if s.publisher == nil {
			return nil
		}
		groupIDs, err := repo.NewWorkflowGroupRepository(tx).GroupIDsByWorkflow(ctx, []uuid.UUID{row.ID})
		if err != nil {
			return fmt.Errorf("read groups: %w", err)
		}
		return s.publisher.PublishIn(ctx, tx, workers.PublishOptions{
			EntityType:      "workflow",
			EntityID:        row.ID.String(),
			Operation:       "updated",
			Data:            buildWorkflowChangeData(row, groupIDs[row.ID]),
			AutoAcknowledge: true,
		})
	})
}

// PlaceOwnWorkflows gives each of the streamer's workflows its place in the order.
// db-proxy runs it on every start, so workflows stored without one are placed where
// the outbox can announce it. One that can't be placed runs where it did, and is
// tried again next start.
func PlaceOwnWorkflows(
	ctx context.Context,
	workflowRepo *repo.WorkflowRepository,
	db *gorm.DB,
	publisher *workers.EventPublisher,
	logger *slog.Logger,
) error {
	s := &workflowService{workflowRepo: workflowRepo, executionRepo: db, publisher: publisher}
	rows, err := s.workflowRepo.GetAll(ctx)
	if err != nil {
		return fmt.Errorf("list workflows to place: %w", err)
	}
	for _, row := range rows {
		if row.CreatedByType != "USER" || row.ManifestID != "" {
			continue
		}
		if err := s.placeOwnWorkflow(ctx, row, rows); err != nil {
			logger.Error("Left the order of a workflow as it is", "workflow", row.ID, "error", err)
		}
	}
	return nil
}
