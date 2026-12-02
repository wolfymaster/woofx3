package main

import (
	"context"
	"testing"
	"time"

	"github.com/wolfymaster/woofx3/workflow/internal/facts"
	"github.com/wolfymaster/woofx3/workflow/internal/tasks"
	"github.com/wolfymaster/woofx3/workflow/internal/types"
)

// A stale event is still projected into facts, which feed counts and totals,
// while starting no run: freshness gates triggers, not the record of what
// happened.
func TestStaleEventStillProjectsFactsButStartsNoRun(t *testing.T) {
	logger := &factLogger{}
	factClient := &fakeFactClient{defs: []facts.FactDefinition{{
		ID:        "user:fact:cheers",
		Revision:  1,
		Status:    facts.StatusActive,
		Aggregate: facts.Aggregate{Fn: facts.AggregateCount},
		Sources: []facts.FactSource{{
			Trigger:      "woofx3:trigger:cheer",
			EventPattern: "channel.cheer",
			IdentityPath: "viewer.id",
		}},
	}}}
	app := NewWorkflowApp(logger)
	app.factCtx = context.Background()
	app.facts = facts.NewProjector(factClient)
	if err := app.facts.Replace(factClient.defs); err != nil {
		t.Fatalf("Replace: %v", err)
	}
	ran := make(chan struct{}, 2)
	if err := app.engine.RegisterAction("ran", func(tasks.ActionContext[AppServices], map[string]any) (map[string]any, error) {
		ran <- struct{}{}
		return nil, nil
	}); err != nil {
		t.Fatalf("RegisterAction: %v", err)
	}
	if err := app.engine.RegisterWorkflow(&types.WorkflowDefinition{
		ID:      "wf-cheer",
		Name:    "cheer",
		Trigger: &types.TriggerConfig{Type: "event", Event: "channel.cheer"},
		Tasks:   []types.TaskDefinition{{ID: "ran", Type: "action", Action: "ran", Parameters: map[string]any{}}},
	}); err != nil {
		t.Fatalf("RegisterWorkflow: %v", err)
	}
	t.Cleanup(func() { _ = app.engine.Stop() })

	stale := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	app.handleTriggerEvent([]byte(`{"id":"old-1","type":"channel.cheer","source":"twitch","platform":"twitch",`+
		`"time":"`+stale+`","occurredAt":"`+stale+`","data":{"viewer":{"id":"42"}}}`), "channel.cheer")

	select {
	case <-ran:
		t.Fatal("a stale event started a run")
	case <-time.After(200 * time.Millisecond):
	}
	if n := factClient.appliedCount(); n != 1 {
		t.Fatalf("the stale event applied %d fact batches, want 1", n)
	}

	fresh := time.Now().UTC().Format(time.RFC3339Nano)
	app.handleTriggerEvent([]byte(`{"id":"new-1","type":"channel.cheer","source":"twitch","platform":"twitch",`+
		`"time":"`+fresh+`","occurredAt":"`+fresh+`","data":{"viewer":{"id":"42"}}}`), "channel.cheer")
	select {
	case <-ran:
	case <-time.After(2 * time.Second):
		t.Fatal("a fresh event started no run")
	}
}
