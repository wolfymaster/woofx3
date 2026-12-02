package engine

import (
	"errors"
	"testing"
	"time"

	"github.com/wolfymaster/woofx3/workflow/internal/types"
)

// stopWithin runs Stop and fails the test if it takes longer than the bound:
// the service is killed if it outlives the orchestrator's grace period.
func stopWithin(t *testing.T, h *cancelHarness, bound time.Duration) {
	t.Helper()
	started := time.Now()
	if err := h.engine.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if took := time.Since(started); took > bound {
		t.Fatalf("Stop took %s, want under %s", took, bound)
	}
}

func TestStopLetsARunInFlightFinish(t *testing.T) {
	h := newCancelHarness(t)
	id := h.start(t, blockThenMark())
	h.awaitEntered(t)

	go func() {
		time.Sleep(30 * time.Millisecond)
		h.release <- struct{}{}
	}()
	stopWithin(t, h, 2*time.Second)

	if got := h.log.settlements(id); len(got) != 1 || got[0] != types.ExecutionStatusCompleted {
		t.Fatalf("settlements = %v, want [completed] by the time Stop returns", got)
	}
	if !h.didMark("after") {
		t.Error("the run did not finish its remaining step")
	}
}

func TestStopAbandonsARunThatOutlastsTheDrain(t *testing.T) {
	h := newCancelHarness(t)
	h.engine.stopDrainTimeout = 30 * time.Millisecond
	id := h.start(t, blockThenMark())
	h.awaitEntered(t)

	stopWithin(t, h, 2*time.Second)

	// Recorded by the time Stop returns, although the action never did.
	if got := h.log.settlements(id); len(got) != 1 || got[0] != types.ExecutionStatusFailed {
		t.Fatalf("settlements = %v, want [failed] by the time Stop returns", got)
	}
	execution, _ := h.engine.GetExecution(id)
	if execution.Error != "engine stopped" {
		t.Errorf("execution error = %q, want engine stopped", execution.Error)
	}
	step, ok := h.log.step("slow")
	if !ok || step.Status != string(types.TaskStatusCancelled) || step.Error != "engine stopped" {
		t.Errorf("slow step = %+v (recorded %v), want cancelled by the engine stopping", step, ok)
	}
	if h.didMark("after") {
		t.Error("the step after the abandoned one ran")
	}
	if !containsString(h.log.publishedTypes(), "workflow.run.failed") {
		t.Errorf("published %v, want workflow.run.failed", h.log.publishedTypes())
	}
}

// A run somebody cancelled stays cancelled, even when the engine stops before
// it has unwound.
func TestStopKeepsACancelledRunCancelled(t *testing.T) {
	h := newCancelHarness(t)
	h.engine.stopDrainTimeout = 30 * time.Millisecond
	id := h.start(t, blockThenMark())
	h.awaitEntered(t)

	if _, err := h.engine.Cancel(id, "stop it"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	stopWithin(t, h, 2*time.Second)

	if got := h.log.settlements(id); len(got) != 1 || got[0] != types.ExecutionStatusCancelled {
		t.Fatalf("settlements = %v, want [cancelled]", got)
	}
}

func TestStopAbandonsAParentAndTheSubWorkflowItWaitsOn(t *testing.T) {
	h := newCancelHarness(t)
	h.engine.stopDrainTimeout = 30 * time.Millisecond
	child := &types.WorkflowDefinition{
		ID:    "wf-child",
		Name:  "child",
		Tasks: []types.TaskDefinition{{ID: "child-slow", Type: "action", Action: "block"}},
	}
	if err := h.engine.RegisterWorkflow(child); err != nil {
		t.Fatalf("RegisterWorkflow: %v", err)
	}
	parentID := h.start(t, &types.WorkflowDefinition{
		ID:   "wf-parent",
		Name: "parent",
		Tasks: []types.TaskDefinition{
			{ID: "call", Type: "workflow", Workflow: &types.WorkflowConfig{WorkflowID: "wf-child", WaitUntilCompletion: true}},
			{ID: "after", Type: "action", Action: "mark", DependsOn: []string{"call"}},
		},
	})
	h.awaitEntered(t)
	waitUntil(t, func() bool {
		h.engine.subWorkflowWaitersMu.Lock()
		defer h.engine.subWorkflowWaitersMu.Unlock()
		return len(h.engine.subWorkflowWaiters) == 1
	})

	stopWithin(t, h, 2*time.Second)

	held := h.engine.runs.executions()
	if len(held) != 2 {
		t.Fatalf("engine holds %d runs, want the parent and its sub-workflow", len(held))
	}
	for id := range held {
		if got := h.log.settlements(id); len(got) != 1 || got[0] != types.ExecutionStatusFailed {
			t.Errorf("run %s settlements = %v, want [failed]", id, got)
		}
		if execution, _ := h.engine.GetExecution(id); execution.Error != "engine stopped" {
			t.Errorf("run %s error = %q, want engine stopped", id, execution.Error)
		}
	}
	if h.didMark("after") {
		t.Error("the parent continued after the engine stopped")
	}
	if got := h.log.settlements(parentID); len(got) != 1 {
		t.Errorf("parent settled %d times, want once", len(got))
	}
}

// Stop abandons runs in no particular order. When it reaches the sub-workflow
// first, the sub-workflow settles and resumes its parent before Stop gets to
// the parent; the parent is still a run the engine abandoned, not one its
// sub-workflow failed.
func TestStopAbandonsAParentWhoseSubWorkflowWasAbandonedFirst(t *testing.T) {
	h := newCancelHarness(t)
	child := &types.WorkflowDefinition{
		ID:    "wf-child",
		Name:  "child",
		Tasks: []types.TaskDefinition{{ID: "child-slow", Type: "action", Action: "block"}},
	}
	if err := h.engine.RegisterWorkflow(child); err != nil {
		t.Fatalf("RegisterWorkflow: %v", err)
	}
	parentID := h.start(t, &types.WorkflowDefinition{
		ID:   "wf-parent",
		Name: "parent",
		Tasks: []types.TaskDefinition{
			{ID: "call", Type: "workflow", Workflow: &types.WorkflowConfig{WorkflowID: "wf-child", WaitUntilCompletion: true}},
			{ID: "after", Type: "action", Action: "mark", DependsOn: []string{"call"}},
		},
	})
	h.awaitEntered(t)
	waitUntil(t, func() bool {
		h.engine.subWorkflowWaitersMu.Lock()
		defer h.engine.subWorkflowWaitersMu.Unlock()
		return len(h.engine.subWorkflowWaiters) == 1
	})

	// Stop's first steps, with only the sub-workflow abandoned.
	h.engine.cancel()
	var childRuns []*abandonedRun
	for _, run := range h.engine.unsettledRuns() {
		if run.execution.ID != parentID {
			childRuns = append(childRuns, run)
		}
	}
	if len(childRuns) != 1 {
		t.Fatalf("found %d sub-workflow runs, want 1", len(childRuns))
	}
	h.engine.abandonRuns(childRuns)
	waitUntil(t, func() bool { return len(h.log.settlements(parentID)) == 1 })

	if got := h.log.settlements(parentID); got[0] != types.ExecutionStatusFailed {
		t.Fatalf("parent settlements = %v, want [failed]", got)
	}
	if execution, _ := h.engine.GetExecution(parentID); execution.Error != "engine stopped" {
		t.Errorf("parent error = %q, want engine stopped", execution.Error)
	}
	step, ok := h.log.step("call")
	if !ok || step.Status != string(types.TaskStatusCancelled) || step.Error != "engine stopped" {
		t.Errorf("call step = %+v (recorded %v), want cancelled by the engine stopping", step, ok)
	}

	stopWithin(t, h, 2*time.Second)
	if got := h.log.settlements(parentID); len(got) != 1 {
		t.Errorf("parent settled %d times, want once", len(got))
	}
	if h.didMark("after") {
		t.Error("the parent continued after the engine stopped")
	}
}

func TestAStoppedEngineStartsNothing(t *testing.T) {
	h := newCancelHarness(t)
	wf := blockThenMark()
	wf.Trigger = &types.TriggerConfig{Type: "event", Event: "raid.received"}
	if err := h.engine.RegisterWorkflow(wf); err != nil {
		t.Fatalf("RegisterWorkflow: %v", err)
	}
	stopWithin(t, h, time.Second)

	raid := &types.Event{ID: "raid-1", Type: "raid.received", Source: "test", Time: time.Now(), Data: map[string]any{}}
	if err := h.engine.HandleEvent(raid); !errors.Is(err, errEngineStopped) {
		t.Errorf("HandleEvent = %v, want engine stopped", err)
	}
	if err := h.engine.FireByWorkflowID(wf.ID, raid); !errors.Is(err, errEngineStopped) {
		t.Errorf("FireByWorkflowID = %v, want engine stopped", err)
	}
	time.Sleep(50 * time.Millisecond)
	if h.log.startedCount() != 0 {
		t.Errorf("%d runs started in a stopped engine", h.log.startedCount())
	}
}
