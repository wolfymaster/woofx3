package engine

import (
	"errors"
	"testing"

	"github.com/wolfymaster/woofx3/workflow/internal/triggers"
	"github.com/wolfymaster/woofx3/workflow/internal/types"
)

type recordingRegistrar struct {
	registers   []string
	unregisters []string
}

func (r *recordingRegistrar) Register(id string, _ *types.TriggerConfig) error {
	r.registers = append(r.registers, id)
	return nil
}
func (r *recordingRegistrar) Unregister(id string, _ *types.TriggerConfig) error {
	r.unregisters = append(r.unregisters, id)
	return nil
}

func TestRegistry_RegisterCallsRegistrar(t *testing.T) {
	reg := NewWorkflowRegistry()
	rr := &recordingRegistrar{}
	reg.SetRegistrar(rr)

	def := &types.WorkflowDefinition{
		ID:      "wf-1",
		Name:    "x",
		Tasks:   []types.TaskDefinition{{ID: "t1", Type: "print"}},
		Trigger: &types.TriggerConfig{Type: "event", Event: "a"},
	}
	if err := reg.Register(def); err != nil {
		t.Fatalf("register: %v", err)
	}
	if len(rr.registers) != 1 || rr.registers[0] != "wf-1" {
		t.Errorf("registers = %v, want [wf-1]", rr.registers)
	}

	if err := reg.Remove("wf-1"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if len(rr.unregisters) != 1 || rr.unregisters[0] != "wf-1" {
		t.Errorf("unregisters = %v, want [wf-1]", rr.unregisters)
	}
}

func TestRegistry_RegisterUpdate_ReplacesTrigger(t *testing.T) {
	reg := NewWorkflowRegistry()
	rr := &recordingRegistrar{}
	reg.SetRegistrar(rr)

	defV1 := &types.WorkflowDefinition{
		ID: "wf-1", Name: "x", Tasks: []types.TaskDefinition{{ID: "t1", Type: "print"}},
		Trigger: &types.TriggerConfig{Type: "event", Event: "a"},
	}
	defV2 := &types.WorkflowDefinition{
		ID: "wf-1", Name: "x", Tasks: []types.TaskDefinition{{ID: "t1", Type: "print"}},
		Trigger: &types.TriggerConfig{Type: "event", Event: "b"},
	}
	_ = reg.Register(defV1)
	_ = reg.Register(defV2)

	// Expect: register wf-1, unregister wf-1 (for old), register wf-1 (for new).
	if got := len(rr.registers); got != 2 {
		t.Errorf("registers count = %d, want 2", got)
	}
	if got := len(rr.unregisters); got != 1 {
		t.Errorf("unregisters count = %d, want 1", got)
	}
}

func TestRegistry_NilTrigger_SkipsRegistrar(t *testing.T) {
	reg := NewWorkflowRegistry()
	rr := &recordingRegistrar{}
	reg.SetRegistrar(rr)

	def := &types.WorkflowDefinition{
		ID: "wf-1", Name: "x", Tasks: []types.TaskDefinition{{ID: "t1", Type: "print"}},
	}
	_ = reg.Register(def)
	_ = reg.Remove("wf-1")

	if len(rr.registers)+len(rr.unregisters) != 0 {
		t.Errorf("expected zero registrar calls for nil-trigger workflow; got %d registers %d unregisters",
			len(rr.registers), len(rr.unregisters))
	}
}

func TestRegistry_Remove_IdempotentWhenAbsent(t *testing.T) {
	reg := NewWorkflowRegistry()
	rr := &recordingRegistrar{}
	reg.SetRegistrar(rr)

	// Removing a workflow that was never registered must succeed silently,
	// so the lifecycle path can unregister on disable without knowing whether
	// the workflow was previously enabled.
	if err := reg.Remove("missing"); err != nil {
		t.Fatalf("Remove(missing) returned error: %v", err)
	}
	if len(rr.unregisters) != 0 {
		t.Errorf("expected no registrar calls; got %d unregisters", len(rr.unregisters))
	}
}

// Silences unused import complaint if the file ends up not using triggers.*.
var _ triggers.Registrar = (*recordingRegistrar)(nil)

type refusingRegistrar struct{ err error }

func (r refusingRegistrar) Register(string, *types.TriggerConfig) error { return r.err }
func (r refusingRegistrar) Unregister(string, *types.TriggerConfig) error {
	return nil
}

func TestRegistry_RegistrarRefusalIsReturnedAndTheWorkflowKept(t *testing.T) {
	reg := NewWorkflowRegistry()
	refusal := errors.New(`schedule "* * *" is not a valid cron expression`)
	reg.SetRegistrar(refusingRegistrar{err: refusal})

	def := &types.WorkflowDefinition{
		ID:      "wf-1",
		Name:    "x",
		Tasks:   []types.TaskDefinition{{ID: "t1", Type: "print"}},
		Trigger: &types.TriggerConfig{Type: "schedule", Schedule: "* * *"},
	}
	err := reg.Register(def)

	if !errors.Is(err, refusal) {
		t.Fatalf("err = %v, want the registrar's refusal", err)
	}
	// Still stored: it can be run by id, and the reconciler does not retry a
	// definition that cannot change until it is saved again.
	if _, getErr := reg.Get("wf-1"); getErr != nil {
		t.Errorf("workflow dropped after a trigger refusal: %v", getErr)
	}
}

func TestWorkflowRegistry_HoldsCanonicalSpellings(t *testing.T) {
	cases := []struct {
		name        string
		trigger     string
		wait        string
		wantTrigger string
		wantWait    string
	}{
		{"legacy names", "follow.received", "subscription.started", "follow.received", "subscription.started"},
		{"canonical names", "follow.received", "subscription.started", "follow.received", "subscription.started"},
		{"unknown names", "acme.custom", "acme.other", "acme.custom", "acme.other"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := NewWorkflowRegistry()
			def := &types.WorkflowDefinition{
				ID:      "wf",
				Name:    "wf",
				Trigger: &types.TriggerConfig{Type: types.TriggerTypeEvent, Event: tc.trigger},
				Tasks: []types.TaskDefinition{
					{ID: "w", Type: types.TaskTypeWait, Wait: &types.WaitConfig{Type: "event", Event: tc.wait}},
				},
			}
			if err := reg.Register(def); err != nil {
				t.Fatalf("Register: %v", err)
			}
			held, err := reg.Get("wf")
			if err != nil {
				t.Fatal(err)
			}
			if held.Trigger.Event != tc.wantTrigger || held.Tasks[0].Wait.Event != tc.wantWait {
				t.Fatalf("held trigger %q wait %q, want %q and %q", held.Trigger.Event, held.Tasks[0].Wait.Event, tc.wantTrigger, tc.wantWait)
			}
			if def.Trigger.Event != tc.trigger || def.Tasks[0].Wait.Event != tc.wait {
				t.Fatal("Register changed the caller's definition")
			}
			if got := reg.GetByEvent(tc.trigger); len(got) != 1 {
				t.Fatalf("GetByEvent(%q) = %d workflows, want 1", tc.trigger, len(got))
			}
		})
	}
}
