package engine

import (
	"testing"
	"time"

	"github.com/wolfymaster/woofx3/workflow/internal/types"
)

// evaluateTrigger is a method on Engine, but its logic is purely about
// the workflow's TriggerConfig and the incoming event — no engine
// services touched. We exercise it through a minimal Engine value.
//
// Trigger conditions are documented in `docs/services/workflow/schema.md` under
// `TriggerConfig.conditions`. They use the same `${trigger.data.X}`
// expression syntax as step conditions.

type triggerSvcs struct{}

func newTestEngine() *Engine[triggerSvcs] {
	return &Engine[triggerSvcs]{}
}

func TestEvaluateTrigger_AcceptsWhenConditionsMatch(t *testing.T) {
	wf := &types.WorkflowDefinition{
		Trigger: &types.TriggerConfig{
			Type:  "event",
			Event: "bits.cheered",
			Conditions: []types.ConditionConfig{
				{Field: "${trigger.data.amount}", Operator: "gte", Value: 100},
			},
		},
	}
	event := &types.Event{
		ID:   "evt-1",
		Type: "bits.cheered",
		Time: time.Now(),
		Data: map[string]any{"amount": 500},
	}
	if err := newTestEngine().evaluateTrigger(wf, event, func() (any, error) { return nil, nil }); err != nil {
		t.Errorf("evaluateTrigger returned %v, want nil", err)
	}
}

func TestEvaluateTrigger_RejectsWhenConditionFails(t *testing.T) {
	wf := &types.WorkflowDefinition{
		Trigger: &types.TriggerConfig{
			Type:  "event",
			Event: "bits.cheered",
			Conditions: []types.ConditionConfig{
				{Field: "${trigger.data.amount}", Operator: "gte", Value: 100},
			},
		},
	}
	event := &types.Event{
		ID:   "evt-2",
		Type: "bits.cheered",
		Time: time.Now(),
		Data: map[string]any{"amount": 50},
	}
	err := newTestEngine().evaluateTrigger(wf, event, func() (any, error) { return nil, nil })
	if err == nil {
		t.Fatal("expected evaluateTrigger to return an error when condition fails")
	}
}

func TestEvaluateTrigger_NoConditionsAlwaysAccepts(t *testing.T) {
	wf := &types.WorkflowDefinition{
		Trigger: &types.TriggerConfig{
			Type:  "event",
			Event: "bits.cheered",
		},
	}
	event := &types.Event{
		ID:   "evt-3",
		Type: "bits.cheered",
		Time: time.Now(),
		Data: map[string]any{},
	}
	if err := newTestEngine().evaluateTrigger(wf, event, func() (any, error) { return nil, nil }); err != nil {
		t.Errorf("evaluateTrigger returned %v, want nil", err)
	}
}

func TestEvaluateTrigger_RejectsEventMismatchEvenWithMatchingConditions(t *testing.T) {
	wf := &types.WorkflowDefinition{
		Trigger: &types.TriggerConfig{
			Type:  "event",
			Event: "bits.cheered",
			Conditions: []types.ConditionConfig{
				{Field: "${trigger.data.amount}", Operator: "gte", Value: 0},
			},
		},
	}
	event := &types.Event{
		ID:   "evt-4",
		Type: "follow.channel.twitch",
		Time: time.Now(),
		Data: map[string]any{"amount": 500},
	}
	if err := newTestEngine().evaluateTrigger(wf, event, func() (any, error) { return nil, nil }); err == nil {
		t.Fatal("expected event-mismatch error before condition evaluation")
	}
}

// The condition a trigger setting with `scope: "envelope"` saves.
func TestEvaluateTrigger_FiltersOnThePlatform(t *testing.T) {
	wf := &types.WorkflowDefinition{
		Trigger: &types.TriggerConfig{
			Type:       "event",
			Event:      "follow.received",
			Conditions: []types.ConditionConfig{{Field: "${trigger.platform}", Operator: "eq", Value: "twitch"}},
		},
	}
	cases := []struct {
		name     string
		platform string
		want     bool
	}{
		{name: "the chosen platform", platform: "twitch", want: true},
		{name: "another platform", platform: "elsewhere", want: false},
		{name: "no platform", platform: "", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			event := &types.Event{ID: "evt", Type: "follow.received", Platform: tc.platform, Data: map[string]any{}}
			err := newTestEngine().evaluateTrigger(wf, event, func() (any, error) { return nil, nil })
			if (err == nil) != tc.want {
				t.Errorf("evaluateTrigger = %v, want accepted = %v", err, tc.want)
			}
		})
	}
}
