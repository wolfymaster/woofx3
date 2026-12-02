package engine

import (
	"fmt"
	"sync"

	"github.com/wolfymaster/woofx3/common/eventrules"
	"github.com/wolfymaster/woofx3/workflow/internal/triggers"
	"github.com/wolfymaster/woofx3/workflow/internal/types"
)

type WorkflowRegistry struct {
	mu        sync.RWMutex
	workflows map[string]*types.WorkflowDefinition
	registrar triggers.Registrar
	logger    logger
	// validate refuses a definition before it replaces anything, so a
	// rejected update leaves the previous version registered. Nil accepts all.
	validate func(def *types.WorkflowDefinition) error
}

// logger is the minimal interface the registry needs; engine.Engine passes its own.
type logger interface {
	Error(msg string, keysAndValues ...any)
}

func NewWorkflowRegistry() *WorkflowRegistry {
	return &WorkflowRegistry{
		workflows: make(map[string]*types.WorkflowDefinition),
		registrar: triggers.NoopRegistrar{},
	}
}

// SetRegistrar wires a trigger registrar. Must be called before any Register/Remove.
// Passing nil restores the noop registrar.
func (r *WorkflowRegistry) SetRegistrar(reg triggers.Registrar) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if reg == nil {
		r.registrar = triggers.NoopRegistrar{}
		return
	}
	r.registrar = reg
}

// SetLogger wires a logger for registrar unregister failures, which are
// non-fatal. Register failures are returned to the caller instead.
func (r *WorkflowRegistry) SetLogger(l logger) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.logger = l
}

// Register stores a definition and subscribes its trigger. Every path that
// loads a workflow (startup, lifecycle events, the reconciler) goes through
// here, so a definition the engine would refuse to run is refused here too.
// A refused definition also unregisters whatever was registered under its id:
// the db already holds the refused version, so keeping the old one firing would
// run a workflow nobody can see or edit any more.
func (r *WorkflowRegistry) Register(def *types.WorkflowDefinition) error {
	if err := r.check(def); err != nil {
		if def.ID != "" {
			_ = r.Remove(def.ID)
		}
		return err
	}

	def = canonicalSpellings(def)
	r.mu.Lock()
	prev, existed := r.workflows[def.ID]
	r.workflows[def.ID] = def
	registrar := r.registrar
	logger := r.logger
	r.mu.Unlock()

	// On update, release any prior trigger first, then register the new one.
	// Call the registrar without holding r.mu to avoid lock ordering issues
	// between this mutex and the registrar's internal mutex.
	if existed && prev.Trigger != nil {
		if err := registrar.Unregister(def.ID, prev.Trigger); err != nil && logger != nil {
			logger.Error("triggers: unregister failed during update", "workflow_id", def.ID, "error", err)
		}
	}
	// A trigger that cannot be registered leaves the workflow stored, so it
	// can still be run by id, but it will never fire on its own. The error is
	// returned rather than logged so the caller can report it as the
	// workflow's health; it is the registrar's own readable reason.
	if def.Trigger != nil {
		if err := registrar.Register(def.ID, def.Trigger); err != nil {
			return err
		}
	}
	return nil
}

// check runs the registry's own checks, then the engine's validator when one
// is set; a bare registry has none.
func (r *WorkflowRegistry) check(def *types.WorkflowDefinition) error {
	if err := checkDefinition(def); err != nil {
		return err
	}
	if r.validate != nil {
		if err := r.validate(def); err != nil {
			return fmt.Errorf("workflow %s: %w", def.ID, err)
		}
	}
	return nil
}

// checkDefinition refuses a definition the engine can't run.
func checkDefinition(def *types.WorkflowDefinition) error {
	if def.ID == "" {
		return fmt.Errorf("workflow ID is required")
	}
	if def.Name == "" {
		return fmt.Errorf("workflow name is required")
	}
	if len(def.Tasks) == 0 {
		return fmt.Errorf("workflow must have at least one task")
	}
	return validatePublishSteps(def)
}

func (r *WorkflowRegistry) Get(id string) (*types.WorkflowDefinition, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	wf, ok := r.workflows[id]
	if !ok {
		return nil, fmt.Errorf("workflow not found: %s", id)
	}
	return wf, nil
}

// GetByEvent returns workflows whose trigger event matches the given
// concrete event subject. The trigger's `event` field may be an exact
// subject or a NATS-style pattern (`*` for one token, `>` for the
// remaining tail) — both are handled uniformly by triggers.MatchesEvent, in either spelling.
func (r *WorkflowRegistry) GetByEvent(event string) []*types.WorkflowDefinition {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var matched []*types.WorkflowDefinition
	for _, wf := range r.workflows {
		if wf.Trigger == nil || wf.Trigger.Type != types.TriggerTypeEvent {
			continue
		}
		if triggers.MatchesEvent(wf.Trigger.Event, event) {
			matched = append(matched, wf)
		}
	}
	return matched
}

func (r *WorkflowRegistry) List() []*types.WorkflowDefinition {
	r.mu.RLock()
	defer r.mu.RUnlock()

	workflows := make([]*types.WorkflowDefinition, 0, len(r.workflows))
	for _, wf := range r.workflows {
		workflows = append(workflows, wf)
	}
	return workflows
}

// Remove is idempotent: removing a workflow that was never registered is a
// no-op rather than an error. The lifecycle path needs to unregister on
// disable without knowing whether the workflow was previously enabled, and
// the TriggerRegistrar contract specifies Unregister as idempotent — this
// keeps the same semantics at the registry layer.
func (r *WorkflowRegistry) Remove(id string) error {
	r.mu.Lock()
	def, ok := r.workflows[id]
	if !ok {
		r.mu.Unlock()
		return nil
	}
	delete(r.workflows, id)
	registrar := r.registrar
	logger := r.logger
	r.mu.Unlock()

	if def.Trigger != nil {
		if err := registrar.Unregister(id, def.Trigger); err != nil && logger != nil {
			logger.Error("triggers: unregister failed", "workflow_id", id, "error", err)
		}
	}
	return nil
}

// canonicalSpellings returns the definition with its trigger event and event
// waits in the canonical spelling, so a row saved before the rename is held
// and matched like a new one. The argument is left as the caller passed it. A
// pattern that covers several canonical names is kept as written: it has no
// single spelling to hold.
func canonicalSpellings(def *types.WorkflowDefinition) *types.WorkflowDefinition {
	held := *def
	if def.Trigger != nil {
		trigger := *def.Trigger
		trigger.Event = canonicalEvent(trigger.Event)
		held.Trigger = &trigger
	}
	held.Tasks = make([]types.TaskDefinition, len(def.Tasks))
	copy(held.Tasks, def.Tasks)
	for i := range held.Tasks {
		if wait := held.Tasks[i].Wait; wait != nil {
			copied := *wait
			copied.Event = canonicalEvent(wait.Event)
			held.Tasks[i].Wait = &copied
		}
	}
	return &held
}

func canonicalEvent(event string) string {
	if !eventrules.IsPattern(event) {
		return eventrules.CanonicalName(event)
	}
	if covered := eventrules.CanonicalPattern(event); len(covered) == 1 {
		return covered[0]
	}
	return event
}
