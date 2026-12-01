package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/wolfymaster/woofx3/common/cloudevents"
	"github.com/wolfymaster/woofx3/common/eventrules"
	"github.com/wolfymaster/woofx3/workflow/internal/eventmatch"
	"github.com/wolfymaster/woofx3/workflow/internal/expression"
	"github.com/wolfymaster/woofx3/workflow/internal/tasks"
	"github.com/wolfymaster/woofx3/workflow/internal/types"
	"go.opentelemetry.io/otel/codes"
)

type EventPublisher interface {
	Publish(event *types.Event) error
}

// RunStep is one task's outcome as the engine knows it, in engine terms only.
//
// Inputs are the parameters as resolved for this run, which the definition
// cannot reproduce -- it holds the unresolved template. Outputs are the task's
// exports, which is what later steps' `${taskId.*}` expressions read, so they
// are what a resume has to restore.
type RunStep struct {
	TaskID      string
	Status      string
	Attempt     int
	StepIndex   int
	Inputs      map[string]any
	Outputs     map[string]any
	Error       string
	StartedAt   time.Time
	CompletedAt *time.Time
}

// RunRecorder persists what a run did, so it can be read back after this
// process is gone and resumed from where it failed.
//
// Deliberately free of any database type: the engine is generic over its
// services and has no notion of storage, so an implementation lives outside it
// and decides for itself what is worth keeping -- including whether to keep
// anything at all for a given run.
//
// Every method is best-effort and must not block the run. The run is the
// product; recording it is not worth failing a workflow that otherwise worked.
type RunRecorder interface {
	RunStarted(execution *types.WorkflowExecution)
	RunSettled(execution *types.WorkflowExecution)
	StepSettled(execution *types.WorkflowExecution, step RunStep)
}

type AssetURLResolver interface {
	Resolve() string
}

type Engine[TServices any] struct {
	workflowRegistry *WorkflowRegistry
	taskRegistry     *tasks.TaskRegistry
	actionRegistry   *tasks.ActionRegistry[TServices]
	runs             *runTable
	// retentionMu guards retention and started: SetRetention is refused once
	// Start has read the retention, so the sweep never sees it change.
	retentionMu sync.Mutex
	retention   RetentionConfig
	started     bool
	// now is the engine's clock for run retention and event freshness,
	// injected so tests can age settled runs and events without waiting.
	now                  func() time.Time
	waitingExecutions    map[string][]*WaitingExecution // eventType -> waiting executions
	armedWaits           map[*WaitingExecution]struct{} // unsettled waits; see armWaitLocked
	waitingMu            sync.RWMutex
	subWorkflowWaiters   map[string][]*SubWorkflowWaiter // subWorkflowExecutionID -> parent executions waiting for it
	subWorkflowWaitersMu sync.RWMutex
	publisher            EventPublisher
	runRecorder          RunRecorder
	viewerFacts          ViewerFacts
	assetURLResolver     AssetURLResolver
	logger               tasks.Logger
	// metrics is nil until SetMetrics; its methods then do nothing.
	metrics *engineMetrics
	ctx     context.Context
	cancel  context.CancelFunc
	// maxConcurrency caps how many independent tasks run at once. Zero means
	// DefaultMaxConcurrentTasks.
	maxConcurrency int
	// settling counts runs between claiming their outcome and having recorded
	// it, so Stop can tell a run whose outcome is decided from one whose
	// outcome has been written down.
	settling atomic.Int32
	// stopDrainTimeout and stopSettleTimeout bound the two waits in Stop.
	stopDrainTimeout  time.Duration
	stopSettleTimeout time.Duration
	// catalog is what freshness judges an event's kind by.
	catalog eventrules.Catalog
	// clockSkewThreshold is how far ahead of the engine's clock an event may
	// be stamped before its source is reported; skewWarned holds the sources
	// already reported, under skewMu.
	clockSkewThreshold time.Duration
	skewMu             sync.Mutex
	skewWarned         map[string]struct{}
	// turnTimeout bounds an ordered run's turn. Zero means
	// DefaultOrderedTurnTimeout.
	turnTimeout time.Duration
}

// errEngineStopped fails a run the engine gave up on because it was stopping:
// one still executing when Stop ran out of patience, or one paused at a wait,
// which nothing in a stopped engine would ever resume.
var errEngineStopped = errors.New("engine stopped")

// ErrRetentionAfterStart is returned by SetRetention once Start has begun,
// because Start reads the retention once and would never apply the new value.
var ErrRetentionAfterStart = errors.New("run retention must be set before the engine starts")

const (
	// DefaultStopDrainTimeout is how long Stop lets executing runs finish on
	// their own. With DefaultStopSettleTimeout it must fit inside the time the
	// orchestrator gives this service before it stops db-proxy, which the
	// outcomes are recorded through (dependentStopPeriod in
	// build/orchestrator/main.go).
	DefaultStopDrainTimeout = 5 * time.Second
	// DefaultStopSettleTimeout is how long Stop then waits for the runs it
	// abandoned to unwind and record their outcome.
	DefaultStopSettleTimeout = 2 * time.Second
	// DefaultOrderedTurnTimeout is how long an ordered run holds its turn
	// before the next ordered workflow on the same event starts anyway. Long
	// enough for a run of alerts and module calls, each of which has a shorter
	// deadline of its own; it exists for the step that never returns.
	DefaultOrderedTurnTimeout = 30 * time.Second
)

type SubWorkflowWaiter struct {
	ParentExecutionID string
	ParentWorkflowID  string
	TaskID            string
	TaskDef           *types.TaskDefinition
	ExecutionOrder    []*types.TaskDefinition
	CurrentIndex      int
	TaskExports       map[string]map[string]any
	TriggerEvent      *types.Event
}

type WaitingExecution struct {
	ExecutionID    string
	WorkflowID     string
	TaskID         string
	TaskDef        *types.TaskDefinition
	ExecutionOrder []*types.TaskDefinition
	CurrentIndex   int
	TaskExports    map[string]map[string]any
	TriggerEvent   *types.Event
	// SkippedTasks carries the branches earlier conditions excluded, so the
	// resumed run skips what the paused one would have.
	SkippedTasks map[string]bool
	// timer fires when the wait's deadline passes. Guarded by waitingMu.
	timer *time.Timer
}

func New[TServices any](logger tasks.Logger) *Engine[TServices] {
	ctx, cancel := context.WithCancel(context.Background())

	engine := &Engine[TServices]{
		workflowRegistry:   NewWorkflowRegistry(),
		taskRegistry:       tasks.NewTaskRegistry(),
		actionRegistry:     tasks.NewActionRegistry[TServices](),
		runs:               newRunTable(),
		retention:          DefaultRetentionConfig(),
		now:                time.Now,
		catalog:            eventrules.StaticCatalog(),
		clockSkewThreshold: DefaultClockSkewThreshold,
		skewWarned:         make(map[string]struct{}),
		waitingExecutions:  make(map[string][]*WaitingExecution),
		armedWaits:         make(map[*WaitingExecution]struct{}),
		subWorkflowWaiters: make(map[string][]*SubWorkflowWaiter),
		logger:             logger,
		ctx:                ctx,
		cancel:             cancel,
		stopDrainTimeout:   DefaultStopDrainTimeout,
		stopSettleTimeout:  DefaultStopSettleTimeout,
	}

	engine.registerBuiltInTasks()
	engine.workflowRegistry.validate = engine.validateDefinition

	return engine
}

func (e *Engine[TServices]) registerBuiltInTasks() {
	e.taskRegistry.Register(types.TaskTypeLog, tasks.NewLogTask())
	e.taskRegistry.Register(types.TaskTypeAction, tasks.NewActionTask(e.actionRegistry))
	e.taskRegistry.Register(types.TaskTypeWait, tasks.NewWaitTask())
	e.taskRegistry.Register(types.TaskTypeCondition, tasks.NewConditionTask())
	e.taskRegistry.Register(types.TaskTypeWorkflow, tasks.NewWorkflowTask())
}

// Registry exposes the underlying workflow registry so callers (the workflow
// app binary) can wire trigger registrars and a logger after construction.
func (e *Engine[TServices]) Registry() *WorkflowRegistry {
	return e.workflowRegistry
}

// RegisterWorkflow registers a definition; the registry refuses one the engine
// can't run and fails closed (see WorkflowRegistry.Register).
func (e *Engine[TServices]) RegisterWorkflow(def *types.WorkflowDefinition) error {
	if err := e.workflowRegistry.Register(def); err != nil {
		return fmt.Errorf("workflow %q: %w", def.ID, err)
	}
	return nil
}

// validatePublishSteps checks every publish_event step whose eventType is
// written out. One built from an expression can only be checked once it has
// resolved, which the action does before it publishes.
func validatePublishSteps(def *types.WorkflowDefinition) error {
	for _, task := range def.Tasks {
		if task.Type != types.TaskTypeAction || task.Action != publishEventAction {
			continue
		}
		eventType, ok := task.Parameters["eventType"].(string)
		if !ok || strings.Contains(eventType, "${") {
			continue
		}
		if err := validatePublishedEventType(eventType); err != nil {
			return fmt.Errorf("task %q: %w", task.ID, err)
		}
	}
	return nil
}

// validatePublishedEventType refuses an event type a workflow may not publish.
// The event type is the NATS subject it goes out on, so a reserved one would
// let any workflow — a creator's or one a module installed — command the
// engine or forge the events it acts on (docs/services/engine-integrity.md).
func validatePublishedEventType(eventType string) error {
	if strings.ContainsAny(eventType, "*>") || strings.ContainsFunc(eventType, isSpaceOrControl) {
		return fmt.Errorf("eventType %q cannot be published: wildcards, whitespace and control characters are not allowed in a subject", eventType)
	}
	match, reserved := cloudevents.ReservedSubjectMatch(eventType)
	if !reserved {
		return nil
	}
	if cloudevents.IsPlatformEventReservation(match) {
		return fmt.Errorf("eventType %q is reserved for the engine (%q); to test a workflow against a platform event, fire it with the api's simulateTwitchEvent", eventType, match)
	}
	return fmt.Errorf("eventType %q is reserved for the engine (%q); choose a name outside it", eventType, match)
}

func (e *Engine[TServices]) UnregisterWorkflow(id string) error {
	return e.workflowRegistry.Remove(id)
}

func (e *Engine[TServices]) GetWorkflow(id string) (*types.WorkflowDefinition, error) {
	return e.workflowRegistry.Get(id)
}

// RegisterAction adds an action treated as having side effects; see
// tasks.ActionRegistry.Register.
func (e *Engine[TServices]) RegisterAction(name string, action tasks.ActionFunc[TServices]) error {
	return e.actionRegistry.Register(name, action)
}

// RegisterValidatedAction registers an action whose step parameters are
// checked when a workflow, or an action run, that uses it is accepted.
func (e *Engine[TServices]) RegisterValidatedAction(name string, action tasks.ActionFunc[TServices], validate tasks.ParamsValidator) error {
	return e.actionRegistry.RegisterValidated(name, action, validate)
}

// validateDefinition checks every enabled step of a workflow before it is
// accepted, each by the rules of its type. A disabled step is skipped: it never
// runs, and disabling a broken step is how an author gets the rest of the
// workflow running again.
//
// The step graph is checked whole, disabled steps included, because every run
// builds it from all of them: a duplicate id, a dependency or branch naming a
// missing step, or a cycle would otherwise register fine and fail every run.
//
// A `${env.*}` reference anywhere in the definition is refused: workflows
// never read the engine's environment, and so is a function call that could
// only fail.
func (e *Engine[TServices]) validateDefinition(def *types.WorkflowDefinition) error {
	if _, err := NewDependencyGraph(def.Tasks); err != nil {
		return err
	}
	if err := refuseEnvReferences(def); err != nil {
		return err
	}
	if err := refuseInvalidFunctionCalls(def); err != nil {
		return err
	}
	if def.Trigger != nil {
		if _, err := types.ParseMaxEventAge(def.Trigger.MaxEventAge); err != nil {
			return fmt.Errorf("trigger: %w", err)
		}
	}
	for i := range def.Tasks {
		task := &def.Tasks[i]
		if task.Disabled {
			continue
		}
		switch task.Type {
		case types.TaskTypeAction:
			if err := e.actionRegistry.ValidateParams(task.Action, task.Parameters); err != nil {
				return fmt.Errorf("task %q (%s): %w", task.ID, task.Action, err)
			}
		case types.TaskTypeWait:
			if err := tasks.ValidateWaitConfig(task.Wait); err != nil {
				return fmt.Errorf("task %q: %w", task.ID, err)
			}
		}
	}
	return nil
}

// RegisterActionWithSpec adds an action with what the engine should know
// about it, such as whether a dry run may call it.
func (e *Engine[TServices]) RegisterActionWithSpec(name string, action tasks.ActionFunc[TServices], spec tasks.ActionSpec) error {
	return e.actionRegistry.RegisterWithSpec(name, action, spec)
}

func (e *Engine[TServices]) SetPublisher(publisher EventPublisher) {
	e.publisher = publisher
	e.registerPublishAction()
}

// SetRunRecorder wires run persistence. Optional: with none set the engine runs
// exactly as before and keeps no history.
func (e *Engine[TServices]) SetRunRecorder(recorder RunRecorder) {
	e.runRecorder = recorder
}

func (e *Engine[TServices]) recordRunStarted(execution *types.WorkflowExecution) {
	if execution.Ephemeral {
		return
	}
	if e.runRecorder == nil {
		return
	}
	e.runRecorder.RunStarted(execution)
}

func (e *Engine[TServices]) recordRunSettled(execution *types.WorkflowExecution) {
	if execution.Ephemeral {
		return
	}
	if e.runRecorder == nil {
		return
	}
	e.runRecorder.RunSettled(execution)
}

// recordStep reports a task that has reached a settled state.
//
// Outputs come from the task's exports, falling back to its raw result data --
// the same precedence publishTaskResultExports uses to decide what later steps
// can see, so what is recorded matches what a resume would restore.
//
// Attempt is always 1: the engine does not retry a task today. The column
// carries it so that when retries arrive, a second attempt is a new row rather
// than an overwrite of the evidence of the first.
func (e *Engine[TServices]) recordStep(
	execution *types.WorkflowExecution,
	taskID string,
	stepIndex int,
	inputs map[string]any,
	taskExec *types.TaskExecution,
) {
	if e.metrics != nil {
		e.metrics.stepSettled(e.stepAction(execution.WorkflowID, taskID), taskExec)
	}
	if e.runRecorder == nil || taskExec == nil || execution.Ephemeral {
		return
	}

	var outputs map[string]any
	if taskExec.Result != nil {
		outputs = taskExec.Result.Exports
		if outputs == nil {
			outputs = taskExec.Result.Data
		}
	}

	e.runRecorder.StepSettled(execution, RunStep{
		TaskID:      taskID,
		Status:      string(taskExec.Status),
		Attempt:     1,
		StepIndex:   stepIndex,
		Inputs:      inputs,
		Outputs:     outputs,
		Error:       taskExec.Error,
		StartedAt:   taskExec.StartedAt,
		CompletedAt: taskExec.CompletedAt,
	})
}

// SetAssetURLResolver wires the resolver backing `${woofx3_asset_url:...}`
// tokens. Optional — a workflow containing such a token fails to resolve
// (rather than silently resolving to an empty/broken URL) when unset; see
// expression.Resolver.SetAssetURLBase.
func (e *Engine[TServices]) SetAssetURLResolver(resolver AssetURLResolver) {
	e.assetURLResolver = resolver
}

const publishEventAction = "publish_event"

// isSpaceOrControl matches what JavaScript's /\s/ and Unicode control
// characters match, so the api's save-time check (reserved-subjects.ts) and
// this one refuse the same names.
func isSpaceOrControl(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsControl(r) || r == '\uFEFF'
}

func (e *Engine[TServices]) registerPublishAction() {
	e.actionRegistry.RegisterWithSpec(publishEventAction, func(ctx tasks.ActionContext[TServices], params map[string]any) (map[string]any, error) {
		if e.publisher == nil {
			return nil, fmt.Errorf("no event publisher configured")
		}

		eventType, ok := params["eventType"].(string)
		if !ok || eventType == "" {
			return nil, fmt.Errorf("eventType parameter is required")
		}
		if err := validatePublishedEventType(eventType); err != nil {
			return nil, err
		}

		event := &types.Event{
			ID:            uuid.New().String(),
			Type:          eventType,
			Source:        "workflow",
			Time:          time.Now(),
			WorkflowChain: ctx.TriggerEvent.ChainThrough(ctx.WorkflowID),
			Data:          make(map[string]any),
		}

		if data, ok := params["data"].(map[string]any); ok {
			event.Data = data
		}

		if source, ok := params["source"].(string); ok {
			event.Source = source
		}

		stampTrace(ctx.Context, event)
		if err := e.publisher.Publish(event); err != nil {
			return nil, fmt.Errorf("failed to publish event: %w", err)
		}

		e.logger.Info("Published event", "type", eventType, "id", event.ID)

		return map[string]any{
			"eventId":   event.ID,
			"eventType": eventType,
			"published": true,
		}, nil
	}, tasks.ActionSpec{
		SideEffect: true,
		DryRun: func(params map[string]any) (string, error) {
			eventType, ok := params["eventType"].(string)
			if !ok || eventType == "" {
				return "", fmt.Errorf("eventType parameter is required")
			}
			if err := validatePublishedEventType(eventType); err != nil {
				return "", err
			}
			return fmt.Sprintf("would publish a %s event", eventType), nil
		},
	})
}

// HandleOptions tunes how HandleEventWith reports an event.
type HandleOptions struct {
	// NoMatchExpected says another consumer in this service listens for the
	// event, so matching no workflow is routine and is logged at Debug
	// rather than Info.
	NoMatchExpected bool
}

// HandleEvent is HandleEventWith with the default options.
func (e *Engine[TServices]) HandleEvent(event *types.Event) error {
	return e.HandleEventWith(event, HandleOptions{})
}

// HandleEventWith resumes the runs waiting on the event and starts every
// workflow it triggers.
func (e *Engine[TServices]) HandleEventWith(event *types.Event, opts HandleOptions) error {
	// A stopping engine starts nothing: a run begun now would be abandoned
	// within seconds.
	if e.ctx.Err() != nil {
		return errEngineStopped
	}
	e.processWaitingExecutions(event)

	workflows := e.workflowRegistry.GetByEvent(event.Type)
	viewers := make(map[string]expression.LazyLoader)

	// "I received the event, here's what I'm doing about it" — without
	// these lines, the most common debug question ("trigger fired but
	// my workflow didn't run, why?") is invisible. The match step,
	// per-workflow trigger evaluation, and dispatch decision are all
	// independently informative.
	if len(workflows) == 0 {
		if opts.NoMatchExpected {
			e.logger.Debug("Event matched no workflows",
				"event_type", event.Type,
				"event_id", event.ID)
		} else {
			e.logger.Info("Event matched no workflows",
				"event_type", event.Type,
				"event_id", event.ID)
		}
		return nil
	}
	e.logger.Info("Event matched workflows",
		"event_type", event.Type,
		"event_id", event.ID,
		"match_count", len(workflows))

	var ordered []matchedWorkflow
	for _, wf := range workflows {
		viewer := e.viewerFor(viewers, wf, event)
		if err := e.evaluateTrigger(wf, event, viewer); err != nil {
			// `evaluateTrigger` returns errors for legitimate
			// non-matches (event-type mismatch, trigger conditions
			// false). Log them so users can see why a workflow that
			// listens on the right subject still didn't fire.
			e.logger.Info("Trigger evaluation rejected workflow",
				"workflow", wf.ID,
				"workflow_name", wf.Name,
				"event_type", event.Type,
				"event_id", event.ID,
				"reason", err.Error())
			continue
		}
		if e.isStale(wf, event) {
			continue
		}
		if wf.Trigger.Order != nil {
			ordered = append(ordered, matchedWorkflow{wf: wf, viewer: viewer})
			continue
		}
		e.logDispatch(wf, event)
		e.startRun(wf, event, viewer)
	}
	if len(ordered) > 0 {
		runs := e.queueInOrder(ordered, event)
		e.safeGo("ordered queue", runRef{}, func() {
			e.executeInOrder(runs, event)
		})
	}

	return nil
}

func (e *Engine[TServices]) logDispatch(wf *types.WorkflowDefinition, event *types.Event) {
	e.logger.Info("Dispatching workflow",
		"workflow", wf.ID,
		"workflow_name", wf.Name,
		"event_type", event.Type,
		"event_id", event.ID)
}

// matchedWorkflow is a workflow whose trigger accepted an event, with the
// `${viewer.*}` loader its run will read through.
type matchedWorkflow struct {
	wf     *types.WorkflowDefinition
	viewer expression.LazyLoader
}

// queuedRun is a begun run waiting its turn in executeInOrder.
type queuedRun struct {
	wf        *types.WorkflowDefinition
	execution *types.WorkflowExecution
	control   *runControl
}

// queueInOrder begins a run for each of an event's ordered workflows, lowest
// `trigger.order` first and by id among equals, so the order does not depend
// on the registry's map iteration.
//
// Every run is begun now, while only their execution waits its turn, so each
// is in the run history from the moment its event matched. A run the engine
// stops before reaching is then recorded failed like any other run Stop
// abandons, rather than lost without a trace.
func (e *Engine[TServices]) queueInOrder(matched []matchedWorkflow, event *types.Event) []queuedRun {
	slices.SortStableFunc(matched, func(a, b matchedWorkflow) int {
		if byOrder := cmp.Compare(*a.wf.Trigger.Order, *b.wf.Trigger.Order); byOrder != 0 {
			return byOrder
		}
		return strings.Compare(a.wf.ID, b.wf.ID)
	})
	runs := make([]queuedRun, 0, len(matched))
	for _, m := range matched {
		execution := e.beginRun(m.wf, event, event.DryRun, m.viewer, runQueued)
		runs = append(runs, queuedRun{wf: m.wf, execution: execution, control: e.control(execution.ID)})
	}
	return runs
}

// executeInOrder runs an event's queued runs one at a time.
//
// runExecution returns when a run settles or pauses at a wait or sub-workflow,
// so the next run starts then: a wait in one does not hold the rest back. For
// workflows without waits this is the order one workflow holding all of them
// as consecutive steps would run in, which is what an event's alert triggers
// were before each became a workflow of its own.
//
// A run that has not returned when its turn's deadline passes is left running
// and the next one starts, so one step that never returns cannot hold back
// every later workflow on the event.
func (e *Engine[TServices]) executeInOrder(runs []queuedRun, event *types.Event) {
	for i, run := range runs {
		// A stopping engine starts nothing more; see HandleEventWith.
		if e.ctx.Err() != nil {
			e.abandonQueued(runs[i:])
			return
		}
		if !run.control.startQueued() {
			// Cancelled or abandoned while it waited, and settled by whoever
			// did that (see abandonRun).
			continue
		}
		e.logDispatch(run.wf, event)
		finished := e.safeGoThenSignal("run", refTo(run.execution), func() {
			e.runExecution(run.wf, run.execution, event)
		})
		if !e.awaitTurn(run, event, finished) {
			e.abandonQueued(runs[i+1:])
			return
		}
	}
}

// awaitTurn waits for a queued run to return, or for its turn's deadline, and
// reports whether the next run may start: false when the engine is stopping.
func (e *Engine[TServices]) awaitTurn(run queuedRun, event *types.Event, finished <-chan struct{}) bool {
	turn := e.orderedTurnTimeout()
	deadline := time.NewTimer(turn)
	defer deadline.Stop()
	select {
	case <-finished:
		return true
	case <-deadline.C:
		e.logger.Warn("Ordered workflow overran its turn; starting the next one",
			"workflow", run.wf.ID,
			"execution", run.execution.ID,
			"event_type", event.Type,
			"event_id", event.ID,
			"turn", turn)
		return true
	case <-e.ctx.Done():
		return false
	}
}

// abandonQueued gives up on queued runs the engine stopped before reaching.
// Each settles as failed with errEngineStopped, as Stop records any run it
// abandons; one Stop has already abandoned is passed over.
func (e *Engine[TServices]) abandonQueued(runs []queuedRun) {
	for _, run := range runs {
		if !run.control.markStopped() {
			continue
		}
		e.logger.Warn("Abandoning ordered workflow run: engine stopped before its turn",
			"workflow", run.wf.ID,
			"execution", run.execution.ID,
			"event_id", run.execution.TriggerEvent.ID)
		e.abandonRun(run.execution, run.control, nil)
	}
}

func (e *Engine[TServices]) orderedTurnTimeout() time.Duration {
	if e.turnTimeout > 0 {
		return e.turnTimeout
	}
	return DefaultOrderedTurnTimeout
}

// SetOrderedTurnTimeout sets how long an ordered run holds its turn before the
// next one on the same event starts. Zero restores DefaultOrderedTurnTimeout.
func (e *Engine[TServices]) SetOrderedTurnTimeout(timeout time.Duration) {
	e.turnTimeout = timeout
}

// FireByWorkflowID runs the named workflow with a synthesized trigger event.
// Used by non-bus trigger types (schedule, manual) that already know the target
// and so bypass GetByEvent / evaluateTrigger. Dispatch mirrors HandleEvent:
// the run executes on its own goroutine so callers never block on task execution.
func (e *Engine[TServices]) FireByWorkflowID(workflowID string, event *types.Event) error {
	if e.ctx.Err() != nil {
		return errEngineStopped
	}
	def, err := e.workflowRegistry.Get(workflowID)
	if err != nil {
		return fmt.Errorf("FireByWorkflowID: %w", err)
	}
	e.startRun(def, event, e.newViewerLoader(viewerTrigger(def), event))
	return nil
}

func (e *Engine[TServices]) processWaitingExecutions(event *types.Event) {
	e.waitingMu.Lock()
	waiting := e.waitingExecutions[event.Type]
	if len(waiting) == 0 {
		e.waitingMu.Unlock()
		return
	}

	remaining := make([]*WaitingExecution, 0)
	toResume := make([]*WaitingExecution, 0)

	for _, w := range waiting {
		if _, armed := e.armedWaits[w]; !armed {
			continue
		}

		execution, _, _ := e.runs.get(w.ExecutionID)

		if execution == nil {
			continue
		}

		taskExec := execution.Tasks[w.TaskID]
		if taskExec == nil || taskExec.WaitState == nil {
			continue
		}

		// A dry run's events must not move a real run forward. Kept waiting,
		// as for any event that does not satisfy the wait.
		if event.DryRun && !execution.DryRun {
			remaining = append(remaining, w)
			continue
		}

		waitTask := &tasks.WaitTask{}
		resolver := expression.NewResolver()

		satisfied, err := waitTask.ProcessEvent(event, taskExec.WaitState, resolver)
		if err != nil {
			// Kept waiting: one malformed event must not leave the wait deaf to
			// the well-formed ones that follow.
			e.logger.Error("Error processing event for waiting execution",
				"execution", w.ExecutionID, "task", w.TaskID, "error", err)
			remaining = append(remaining, w)
			continue
		}

		if satisfied {
			e.disarmWaitLocked(w)
			toResume = append(toResume, w)
		} else {
			remaining = append(remaining, w)
		}
	}

	if len(remaining) == 0 {
		delete(e.waitingExecutions, event.Type)
	} else {
		e.waitingExecutions[event.Type] = remaining
	}
	e.waitingMu.Unlock()

	for _, w := range toResume {
		e.safeGo("wait resume", runRef{workflowID: w.WorkflowID, executionID: w.ExecutionID}, func() {
			e.resumeWait(w)
		})
	}
}

// armWaitLocked registers a paused wait and starts the timer that ends it at
// its deadline; a zero deadline arms no timer, and the wait lasts until its
// event arrives. Caller holds waitingMu. Returns "", or the wait result that
// settles the run instead when it refuses to arm: "cancelled" once the run has
// been cancelled, "stopped" once the engine has. Cancel and Stop both claim
// every armed wait under waitingMu, so a wait armed after either would pause
// its run with nothing left to settle it; checking here, under the same lock,
// means a run reaching a wait concurrently is either claimed or refused.
//
// armedWaits holds every wait, event-driven or delay, whose outcome is still
// undecided. Removing a wait from it under waitingMu is how an event, the
// wait's timer and Stop agree on which of them settles it: whoever removes it
// owns the resume, and the others back off.
//
// One runtime timer per wait rather than an engine-owned scheduler: the Go
// runtime already keeps timers in a heap, Stop cancels one without a goroutine
// of its own, and the number of paused runs is small enough that a second
// heap would only duplicate that bookkeeping.
func (e *Engine[TServices]) armWaitLocked(w *WaitingExecution, deadline time.Time) string {
	if e.runCancelled(w.ExecutionID) {
		return "cancelled"
	}
	if e.ctx.Err() != nil {
		return "stopped"
	}
	e.armedWaits[w] = struct{}{}
	if !tasks.IsDelay(w.TaskDef.Wait) {
		event := w.TaskDef.Wait.Event
		e.waitingExecutions[event] = append(e.waitingExecutions[event], w)
	}
	if !deadline.IsZero() {
		w.timer = time.AfterFunc(time.Until(deadline), func() {
			e.guard("wait timer", runRef{workflowID: w.WorkflowID, executionID: w.ExecutionID}, func() {
				e.expireWait(w)
			})
		})
	}
	return ""
}

// disarmWaitLocked claims a wait: it stops the wait's timer and removes it
// from armedWaits. Caller holds waitingMu and must already have removed it
// from the event index, or be about to replace that index entry.
func (e *Engine[TServices]) disarmWaitLocked(w *WaitingExecution) {
	delete(e.armedWaits, w)
	if w.timer != nil {
		w.timer.Stop()
	}
}

// expireWait runs when a wait's deadline passes. It settles the wait only if
// nothing else has claimed it first; an event that satisfied the wait while
// this timer was firing has already removed it from armedWaits, and that
// resume stands.
func (e *Engine[TServices]) expireWait(w *WaitingExecution) {
	e.waitingMu.Lock()
	if _, armed := e.armedWaits[w]; !armed {
		e.waitingMu.Unlock()
		return
	}
	e.disarmWaitLocked(w)
	if !tasks.IsDelay(w.TaskDef.Wait) {
		event := w.TaskDef.Wait.Event
		e.waitingExecutions[event] = removeWaitingExecution(e.waitingExecutions[event], w)
		if len(e.waitingExecutions[event]) == 0 {
			delete(e.waitingExecutions, event)
		}
	}

	execution, _, _ := e.runs.get(w.ExecutionID)
	if execution == nil {
		e.waitingMu.Unlock()
		return
	}
	taskExec := execution.Tasks[w.TaskID]
	if taskExec == nil || taskExec.WaitState == nil {
		e.waitingMu.Unlock()
		return
	}
	(&tasks.WaitTask{}).Expire(w.TaskDef.Wait, taskExec.WaitState)
	e.waitingMu.Unlock()

	e.resumeWait(w)
}

func removeWaitingExecution(list []*WaitingExecution, target *WaitingExecution) []*WaitingExecution {
	kept := list[:0]
	for _, w := range list {
		if w != target {
			kept = append(kept, w)
		}
	}
	return kept
}

func (e *Engine[TServices]) evaluateTrigger(wf *types.WorkflowDefinition, event *types.Event, viewer expression.LazyLoader) error {
	if wf.Trigger == nil {
		return fmt.Errorf("workflow has no trigger")
	}

	if wf.Trigger.Type != types.TriggerTypeEvent {
		return fmt.Errorf("only event triggers supported in MVP")
	}

	// `event` may be an exact subject ("twitch.channel.cheer") or a
	// NATS-style pattern ("channel.*", "workflow.>").
	// eventmatch.Matches handles both.
	if !eventmatch.Matches(wf.Trigger.Event, event.Type) {
		return fmt.Errorf("trigger event mismatch: pattern=%q event=%q", wf.Trigger.Event, event.Type)
	}

	unmet := e.unmetTriggerConditions(wf, event, viewer)
	if len(unmet) > 0 {
		return fmt.Errorf("trigger conditions not satisfied: %s", describeUnmet(unmet))
	}

	return nil
}

// UnmetCondition is a trigger condition an event did not satisfy. Error is set
// when the condition could not be evaluated at all, which rejects the event
// the same way a false condition does.
type UnmetCondition struct {
	Field    string `json:"field"`
	Operator string `json:"operator"`
	Value    any    `json:"value"`
	Error    string `json:"error,omitempty"`
}

// unmetTriggerConditions evaluates a workflow's trigger conditions against an
// event, with `${trigger.data.X}` resolving against the event payload -- the
// same syntax as step conditions, and `${viewer.*}` reading through viewer.
// A `${viewer.*}` reference viewer cannot load fails its condition: a
// condition such as "has never chatted" must not hold for everyone while the
// viewer's facts cannot be read.
// Conditions are ANDed; there is no
// `conditionLogic` on TriggerConfig.
//
// Every condition is evaluated rather than stopping at the first false one, so
// a caller testing a workflow is told all the reasons a sample did not match.
// Nothing a condition reads can have a side effect, so evaluating the rest
// changes only the explanation, never the decision.
func (e *Engine[TServices]) unmetTriggerConditions(wf *types.WorkflowDefinition, event *types.Event, viewer expression.LazyLoader) []UnmetCondition {
	if wf.Trigger == nil || len(wf.Trigger.Conditions) == 0 {
		return nil
	}
	resolver := expression.NewResolver()
	resolver.AddSource("trigger", event.TriggerFields())
	resolver.AddLazySource(viewerSource, viewer)

	var unmet []UnmetCondition
	for _, c := range wf.Trigger.Conditions {
		ok, err := expression.Evaluate(&expression.Condition{Field: c.Field, Operator: c.Operator, Value: c.Value}, resolver)
		if err != nil {
			unmet = append(unmet, UnmetCondition{Field: c.Field, Operator: c.Operator, Value: c.Value, Error: err.Error()})
			continue
		}
		if !ok {
			unmet = append(unmet, UnmetCondition{Field: c.Field, Operator: c.Operator, Value: c.Value})
		}
	}
	return unmet
}

func describeUnmet(unmet []UnmetCondition) string {
	parts := make([]string, 0, len(unmet))
	for _, u := range unmet {
		if u.Error != "" {
			parts = append(parts, fmt.Sprintf("%s %s %v (%s)", u.Field, u.Operator, u.Value, u.Error))
			continue
		}
		parts = append(parts, fmt.Sprintf("%s %s %v", u.Field, u.Operator, u.Value))
	}
	return strings.Join(parts, "; ")
}

// beginExecution creates a run, registers it, and announces it.
// refuseLoop fails a just-begun run when the chain of runs that led to its
// event is too long (see checkWorkflowChain), and says so. The run is recorded
// failed with the loop as its error rather than dropped, so the loop shows in
// the run history where the user would look for a workflow that stopped.
func (e *Engine[TServices]) refuseLoop(wf *types.WorkflowDefinition, execution *types.WorkflowExecution, event *types.Event) bool {
	err := checkWorkflowChain(event, wf.ID, e.workflowName)
	if err == nil {
		return false
	}
	e.logger.Warn("Refused a workflow run in a loop",
		"workflow", wf.ID,
		"execution", execution.ID,
		"event_type", event.Type,
		"event_id", event.ID,
		"reason", err.Error())
	e.setExecutionStatus(execution, types.ExecutionStatusFailed, err)
	return true
}

// workflowName is the registered name of a workflow, or its id when it has
// none or is no longer registered.
func (e *Engine[TServices]) workflowName(id string) string {
	if def, err := e.workflowRegistry.Get(id); err == nil && def.Name != "" {
		return def.Name
	}
	return id
}

func (e *Engine[TServices]) beginExecution(wf *types.WorkflowDefinition, event *types.Event) *types.WorkflowExecution {
	return e.beginExecutionAs(wf, event, false, e.newViewerLoader(viewerTrigger(wf), event))
}

// beginExecutionAs is beginExecution for a run that may be a dry run. The mark
// is set before the run is announced or recorded, so the history never holds
// a dry run that reads as a real one. viewer is the run's `${viewer.*}` loader.
func (e *Engine[TServices]) beginExecutionAs(wf *types.WorkflowDefinition, event *types.Event, dryRun bool, viewer expression.LazyLoader) *types.WorkflowExecution {
	return e.beginRun(wf, event, dryRun, viewer, runNow)
}

// runStart says whether a begun run executes at once or waits its turn in an
// event's ordered queue.
type runStart int

const (
	runNow runStart = iota
	runQueued
)

func (e *Engine[TServices]) beginRun(wf *types.WorkflowDefinition, event *types.Event, dryRun bool, viewer expression.LazyLoader, start runStart) *types.WorkflowExecution {
	execution := &types.WorkflowExecution{
		DryRun:       dryRun,
		ID:           uuid.New().String(),
		WorkflowID:   wf.ID,
		Status:       types.ExecutionStatusRunning,
		TriggerEvent: event,
		StartedAt:    time.Now(),
		Tasks:        make(map[string]*types.TaskExecution),
		Variables:    make(map[string]any),
		Ephemeral:    wf.Ephemeral,
	}

	ctl := newRunControl(execution.ID, newRunViewer(viewerTrigger(wf), event, viewer))
	// Marked before the run is in the table Cancel and Stop find runs through,
	// so neither can see a queued run before it reads as queued.
	ctl.queued = start == runQueued
	e.runs.put(execution, ctl)
	e.metrics.runStarted(execution)

	if start == runQueued {
		e.logger.Info("Queued workflow execution for its turn", "workflow", wf.ID, "execution", execution.ID)
	} else {
		e.logger.Info("Starting workflow execution", "workflow", wf.ID, "execution", execution.ID)
	}

	// Announced here rather than through setExecutionStatus: the execution was
	// built already running, and a caller waiting on this run needs to know a
	// workflow matched its event before any task has had a chance to fail.
	e.emitRunLifecycle(execution)
	// Recorded at the same point, so the run exists before any step references
	// it -- step rows carry a foreign key into this one.
	e.recordRunStarted(execution)

	return execution
}

// startRun begins a run of wf for event and executes it on its own goroutine.
// The run is begun before the goroutine starts so the goroutine's guard knows
// which run a panic on it belongs to.
func (e *Engine[TServices]) startRun(wf *types.WorkflowDefinition, event *types.Event, viewer expression.LazyLoader) {
	execution := e.beginExecutionAs(wf, event, event.DryRun, viewer)
	e.safeGo("run", refTo(execution), func() {
		e.runExecution(wf, execution, event)
	})
}

// runExecution runs a begun execution from its first task. Separate from
// startRun so a caller that needs the execution id before any task runs can
// begin the execution itself.
func (e *Engine[TServices]) runExecution(wf *types.WorkflowDefinition, execution *types.WorkflowExecution, event *types.Event) {
	executionID := execution.ID
	if e.refuseLoop(wf, execution, event) {
		return
	}

	// Top-level entry point for the engine: a trigger fired and a workflow
	// run begins here, under the trace of the event that fired it.
	span := e.beginRunSegment(execution, event)
	defer span.End()

	taskExports := make(map[string]map[string]any)

	graph, err := NewDependencyGraph(wf.Tasks)
	if err != nil {
		e.setExecutionStatus(execution, types.ExecutionStatusFailed, err)
		e.logger.Error("Failed to build dependency graph", "workflow", wf.ID, "execution", executionID, "error", err)
		span.RecordError(err)
		span.SetStatus(codes.Error, "build dependency graph")
		return
	}

	executionOrder, err := graph.GetExecutionOrder()
	if err != nil {
		e.setExecutionStatus(execution, types.ExecutionStatusFailed, err)
		e.logger.Error("Failed to resolve execution order", "workflow", wf.ID, "execution", executionID, "error", err)
		span.RecordError(err)
		span.SetStatus(codes.Error, "resolve execution order")
		return
	}

	e.executeTasksFromIndex(execution, executionOrder, 0, taskExports, event)
}

func (e *Engine[TServices]) executeTasksFromIndex(execution *types.WorkflowExecution, executionOrder []*types.TaskDefinition, startIndex int, taskExports map[string]map[string]any, triggerEvent *types.Event) {
	e.runTasksFrom(execution, executionOrder, startIndex, taskExports, triggerEvent, make(map[string]bool))
}

// runTasksFrom runs tasks from startIndex, with skippedTasks holding any tasks
// already excluded by a branch not taken.
//
// Separate from executeTasksFromIndex for resume: a run restarted part-way
// through must carry the branches its earlier conditions excluded, or it would
// run tasks the original run skipped.
func (e *Engine[TServices]) runTasksFrom(execution *types.WorkflowExecution, executionOrder []*types.TaskDefinition, startIndex int, taskExports map[string]map[string]any, triggerEvent *types.Event, skippedTasks map[string]bool) {
	for i := startIndex; i < len(executionOrder); i++ {
		if e.stopIfCancelled(execution) {
			return
		}

		// Independent adjacent tasks run together. `planConcurrentRun` returns
		// a run of one whenever anything makes that unsafe, so the loop body
		// below is unchanged for every workflow that was sequential before.
		if run := planConcurrentRun(executionOrder, i, skippedTasks, e.maxConcurrentTasks()); run.Len() > 1 {
			if !e.executeConcurrentRun(execution, executionOrder, run, taskExports, triggerEvent) {
				return
			}
			i = run.End - 1
			continue
		}

		taskDef := executionOrder[i]

		if skippedTasks[taskDef.ID] {
			skipBranchesOfSkippedCondition(taskDef, skippedTasks)
			taskExec := &types.TaskExecution{
				TaskID:    taskDef.ID,
				Status:    types.TaskStatusSkipped,
				StartedAt: time.Now(),
			}
			now := time.Now()
			taskExec.CompletedAt = &now
			execution.Tasks[taskDef.ID] = taskExec
			// Recorded rather than omitted: that a branch was not taken is part
			// of what the run did, and a timeline with the step missing reads
			// as though it never existed.
			e.recordStep(execution, taskDef.ID, i, nil, taskExec)
			e.logger.Info("Task skipped (branch not taken)", "workflow", execution.WorkflowID, "task", taskDef.ID)
			continue
		}

		taskExec := execution.Tasks[taskDef.ID]
		if taskExec == nil {
			taskExec = &types.TaskExecution{
				TaskID:    taskDef.ID,
				Status:    types.TaskStatusRunning,
				StartedAt: time.Now(),
			}
			execution.Tasks[taskDef.ID] = taskExec
		} else {
			taskExec.Status = types.TaskStatusRunning
		}

		// Checked before any guard or condition is evaluated: a disabled task
		// reads nothing, so an expression that would fail cannot fail the run.
		if taskDef.Disabled {
			if taskDef.Type == types.TaskTypeCondition {
				e.settleCondition(execution, taskDef, taskExec, i, false, true, taskExports, skippedTasks)
				continue
			}
			e.skipDisabledTask(execution, taskDef, taskExec, i)
			continue
		}

		// For non-condition tasks, evaluate conditions as guards (skip if false)
		// Condition tasks use conditions for branching (OnTrue/OnFalse), not skipping
		if taskDef.Type != types.TaskTypeCondition && (taskDef.Condition != nil || len(taskDef.Conditions) > 0) {
			resolver := e.buildResolver(execution, triggerEvent, taskExports)
			condTask := &tasks.ConditionTask{}

			shouldRun, err := condTask.Evaluate(taskDef, resolver)
			if err != nil {
				taskExec.Status = types.TaskStatusFailed
				taskExec.Error = err.Error()
				now := time.Now()
				taskExec.CompletedAt = &now
				e.recordStep(execution, taskDef.ID, i, nil, taskExec)
				e.setExecutionStatus(execution, types.ExecutionStatusFailed, err)
				e.logger.Error("Task condition evaluation failed", "workflow", execution.WorkflowID, "task", taskDef.ID, "error", err)
				e.checkSubWorkflowCompletion(execution.ID)
				return
			}

			if !shouldRun {
				taskExec.Status = types.TaskStatusSkipped
				now := time.Now()
				taskExec.CompletedAt = &now
				taskExec.Result = &types.TaskResult{
					Status: types.TaskStatusSkipped,
					Data: map[string]any{
						"skipped": true,
						"reason":  "condition evaluated to false",
					},
				}
				e.recordStep(execution, taskDef.ID, i, nil, taskExec)
				e.logger.Info("Task skipped (condition false)", "workflow", execution.WorkflowID, "task", taskDef.ID)
				continue
			}
		}

		if taskDef.Type == types.TaskTypeCondition && (taskDef.Condition != nil || len(taskDef.Conditions) > 0) {
			resolver := e.buildResolver(execution, triggerEvent, taskExports)
			condTask := &tasks.ConditionTask{}

			result, err := condTask.Evaluate(taskDef, resolver)
			if err != nil {
				taskExec.Status = types.TaskStatusFailed
				taskExec.Error = err.Error()
				now := time.Now()
				taskExec.CompletedAt = &now
				e.recordStep(execution, taskDef.ID, i, nil, taskExec)
				e.setExecutionStatus(execution, types.ExecutionStatusFailed, err)
				e.logger.Error("Condition evaluation failed", "workflow", execution.WorkflowID, "task", taskDef.ID, "error", err)
				e.checkSubWorkflowCompletion(execution.ID)
				return
			}

			e.settleCondition(execution, taskDef, taskExec, i, result, false, taskExports, skippedTasks)
			continue
		}

		if taskDef.Type == types.TaskTypeWait && taskDef.Wait != nil && execution.DryRun {
			e.completeDryRunWait(execution, taskDef, taskExec, i, taskExports)
			continue
		}

		if taskDef.Type == types.TaskTypeWait && taskDef.Wait != nil {
			waitResult := e.handleWaitTask(execution, taskDef, taskExec, executionOrder, i, taskExports, triggerEvent, skippedTasks)
			if waitResult == "waiting" {
				return
			} else if waitResult == "stopped" {
				taskExec.Status = types.TaskStatusFailed
				taskExec.Error = errEngineStopped.Error()
				now := time.Now()
				taskExec.CompletedAt = &now
				e.recordStep(execution, taskDef.ID, i, nil, taskExec)
				e.setExecutionStatus(execution, types.ExecutionStatusFailed, errEngineStopped)
				e.logger.Warn("Wait task refused: engine stopped", "workflow", execution.WorkflowID, "task", taskDef.ID)
				e.checkSubWorkflowCompletion(execution.ID)
				return
			} else if waitResult == "cancelled" {
				e.cancelPendingTask(execution, taskDef.ID, i)
				e.settleCancelled(execution)
				return
			} else if waitResult == "timeout" {
				// Read from the wait state, not the definition: the state holds
				// the documented default of "fail" when the definition names none.
				if taskExec.WaitState.OnTimeout == tasks.OnTimeoutFail {
					taskExec.Status = types.TaskStatusFailed
					taskExec.Error = errWaitTimeout.Error()
					now := time.Now()
					taskExec.CompletedAt = &now
					e.recordStep(execution, taskDef.ID, i, nil, taskExec)
					e.setExecutionStatus(execution, types.ExecutionStatusFailed, errWaitTimeout)
					e.logger.Error("Wait task timed out", "workflow", execution.WorkflowID, "task", taskDef.ID)
					e.checkSubWorkflowCompletion(execution.ID)
					return
				}
				taskExports[taskDef.ID] = (&tasks.WaitTask{}).GetExports(taskExec.WaitState)
				taskExec.Status = types.TaskStatusSuccess
				now := time.Now()
				taskExec.CompletedAt = &now
				taskExec.Result = &types.TaskResult{Status: types.TaskStatusSuccess, Exports: taskExports[taskDef.ID]}
				e.recordStep(execution, taskDef.ID, i, nil, taskExec)
				e.logger.Info("Wait task timed out, continuing", "workflow", execution.WorkflowID, "task", taskDef.ID)
				continue
			}

			if taskExec.WaitState != nil {
				waitTask := &tasks.WaitTask{}
				taskExports[taskDef.ID] = waitTask.GetExports(taskExec.WaitState)
			}
			taskExec.Status = types.TaskStatusSuccess
			now := time.Now()
			taskExec.CompletedAt = &now
			// Exports go on the result as well as into taskExports: the result is
			// what gets recorded, and a resume can only restore what was recorded.
			taskExec.Result = &types.TaskResult{Status: types.TaskStatusSuccess, Exports: taskExports[taskDef.ID]}
			e.recordStep(execution, taskDef.ID, i, nil, taskExec)
			e.logger.Info("Wait task satisfied", "workflow", execution.WorkflowID, "task", taskDef.ID)
			continue
		}

		if taskDef.Type == types.TaskTypeWorkflow {
			// A task that already started is only checked on, which reads no
			// config, so a resolve error there would fail it for nothing.
			var workflowConfig *types.WorkflowConfig
			if taskExec.WorkflowState == nil {
				var err error
				workflowConfig, err = resolveWorkflowConfig(taskDef, e.buildResolver(execution, triggerEvent, taskExports))
				if err != nil {
					e.failRecordedTask(execution, taskExec, taskDef.ID, i, err, "Workflow task failed")
					return
				}
			}
			workflowResult, err := e.handleWorkflowTask(execution, taskDef, workflowConfig, taskExec, executionOrder, i, taskExports, triggerEvent)
			switch workflowResult {
			case "waiting":
				return
			case "cancelled":
				e.cancelPendingTask(execution, taskDef.ID, i)
				e.settleCancelled(execution)
				return
			case "failed":
				e.failRecordedTask(execution, taskExec, taskDef.ID, i, err, "Workflow task failed")
				return
			}

			// Workflow task completed (either immediately or after waiting)
			if taskExec.WorkflowState != nil && taskExec.WorkflowState.Completed {
				// Export the sub-workflow result
				exports := make(map[string]any)
				exports["executionId"] = taskExec.WorkflowState.ExecutionID
				exports["completed"] = true
				if taskExec.WorkflowState.Result != nil {
					exports["result"] = taskExec.WorkflowState.Result
					exports["variables"] = taskExec.WorkflowState.Result
				}
				taskExports[taskDef.ID] = exports
			} else {
				// Task completed immediately without waiting
				exports := make(map[string]any)
				if taskExec.WorkflowState != nil {
					exports["executionId"] = taskExec.WorkflowState.ExecutionID
				}
				exports["completed"] = false
				taskExports[taskDef.ID] = exports
			}
			taskExec.Status = types.TaskStatusSuccess
			now := time.Now()
			taskExec.CompletedAt = &now
			taskExec.Result = &types.TaskResult{Status: types.TaskStatusSuccess, Exports: taskExports[taskDef.ID]}
			e.recordStep(execution, taskDef.ID, i, nil, taskExec)
			e.logger.Info("Workflow task completed", "workflow", execution.WorkflowID, "task", taskDef.ID)
			continue
		}

		result, params, err := e.executeTaskCancellable(taskDef, execution, triggerEvent, taskExports)
		if errors.Is(err, errRunCancelled) {
			e.cancelPendingTask(execution, taskDef.ID, i)
			e.settleCancelled(execution)
			return
		}

		now := time.Now()
		taskExec.CompletedAt = &now
		taskExec.Result = result

		if err != nil {
			taskExec.Status = types.TaskStatusFailed
			taskExec.Error = err.Error()
			// Recorded before the run is marked failed, so the step that caused
			// the failure is already there when a reader sees the failed run.
			e.recordStep(execution, taskDef.ID, i, params, taskExec)
			e.setExecutionStatus(execution, types.ExecutionStatusFailed, err)
			e.logger.Error("Task failed", "workflow", execution.WorkflowID, "execution", execution.ID, "task", taskDef.ID, "error", err)
			e.checkSubWorkflowCompletion(execution.ID)
			return
		}

		taskExec.Status = types.TaskStatusSuccess

		publishTaskResultExports(taskExports, taskDef.ID, result)
		// After publishing exports, so the recorded outputs are the same values
		// later steps will resolve against.
		e.recordStep(execution, taskDef.ID, i, params, taskExec)

		if result != nil && result.Data != nil {
			e.logger.Info("Task completed", "workflow", execution.WorkflowID, "execution", execution.ID, "task", taskDef.ID, "result", result.Data)
		} else {
			e.logger.Info("Task completed", "workflow", execution.WorkflowID, "execution", execution.ID, "task", taskDef.ID)
		}
	}

	e.setExecutionStatus(execution, types.ExecutionStatusCompleted, nil)

	e.logger.Info("Workflow execution completed", "workflow", execution.WorkflowID, "execution", execution.ID, "status", execution.Status)

	// Check if any parent workflows are waiting for this execution to complete
	e.checkSubWorkflowCompletion(execution.ID)
}

// settleCondition completes a condition task with `result`: it excludes the
// branch not taken, exports the result for `${id.result}` guards, and records
// the step.
//
// A disabled condition settles here as false without evaluating anything, so
// everything downstream of it -- the branch skip, guards, the recorded step a
// resume re-derives the branch from -- behaves exactly as for a condition that
// evaluated false. Only the recorded data says which it was.
func (e *Engine[TServices]) settleCondition(
	execution *types.WorkflowExecution,
	taskDef *types.TaskDefinition,
	taskExec *types.TaskExecution,
	index int,
	result bool,
	disabled bool,
	taskExports map[string]map[string]any,
	skippedTasks map[string]bool,
) {
	condTask := &tasks.ConditionTask{}
	branchTasks := condTask.GetBranchTasks(taskDef, result)
	skippedBranch := condTask.GetBranchTasks(taskDef, !result)

	for _, skipID := range skippedBranch {
		skippedTasks[skipID] = true
	}

	data := map[string]any{
		"result":        result,
		"branchTaken":   branchTasks,
		"branchSkipped": skippedBranch,
	}
	if disabled {
		data["disabled"] = true
	}

	taskExec.Status = types.TaskStatusSuccess
	now := time.Now()
	taskExec.CompletedAt = &now
	taskExec.Result = &types.TaskResult{
		Status: types.TaskStatusSuccess,
		Data:   data,
		Exports: map[string]any{
			"result": result,
		},
	}
	taskExports[taskDef.ID] = taskExec.Result.Exports
	// The recorded result is what a resume re-derives this condition's
	// skipped branch from; without it a resumed run could take a branch
	// the original did not.
	e.recordStep(execution, taskDef.ID, index, nil, taskExec)

	e.logger.Info("Condition evaluated", "workflow", execution.WorkflowID, "task", taskDef.ID, "result", result, "disabled", disabled, "branch", branchTasks)
}

// skipBranchesOfSkippedCondition skips both branches of a condition that is
// itself skipped. Such a condition never settles, so nothing else would skip
// its branches, and they lie under a branch that was not taken.
//
// Every branch task is ordered after its condition (see DependencyGraph), so
// marking them as the condition is passed reaches each before it runs, and
// through them the branches of conditions nested deeper.
func skipBranchesOfSkippedCondition(taskDef *types.TaskDefinition, skippedTasks map[string]bool) {
	if taskDef.Type != types.TaskTypeCondition {
		return
	}
	for _, id := range slices.Concat(taskDef.OnTrue, taskDef.OnFalse) {
		skippedTasks[id] = true
	}
}

// skipDisabledTask completes a disabled non-condition task as skipped, with
// the same outcome and record as a task whose guard evaluated false. Its guard
// is not evaluated and it exports nothing.
//
// Like a branch skip, this does not propagate: a task that depends on a
// disabled one still runs, and finds no exports from it.
func (e *Engine[TServices]) skipDisabledTask(
	execution *types.WorkflowExecution,
	taskDef *types.TaskDefinition,
	taskExec *types.TaskExecution,
	index int,
) {
	now := time.Now()
	taskExec.Status = types.TaskStatusSkipped
	taskExec.CompletedAt = &now
	taskExec.Result = &types.TaskResult{
		Status: types.TaskStatusSkipped,
		Data:   map[string]any{"skipped": true, "reason": "task disabled"},
	}
	e.recordStep(execution, taskDef.ID, index, nil, taskExec)
	e.logger.Info("Task skipped (disabled)", "workflow", execution.WorkflowID, "task", taskDef.ID)
}

// maxConcurrentTasks is the cap on tasks running together in one run.
func (e *Engine[TServices]) maxConcurrentTasks() int {
	if e.maxConcurrency > 0 {
		return e.maxConcurrency
	}
	return DefaultMaxConcurrentTasks
}

// executeConcurrentRun runs every task in `run` at the same time and joins
// before returning. Reports whether the execution should continue.
//
// A failing task fails the execution, as it does sequentially -- `OnError` is
// declared on TaskDefinition but not read anywhere in the engine, so there is
// only one failure behaviour to preserve. Siblings already in flight are left
// to finish rather than cancelled: they are independent by construction, and
// tearing them down halfway would make a task's side effects depend on how
// fast an unrelated sibling failed.
func (e *Engine[TServices]) executeConcurrentRun(
	execution *types.WorkflowExecution,
	executionOrder []*types.TaskDefinition,
	run concurrentRun,
	taskExports map[string]map[string]any,
	triggerEvent *types.Event,
) bool {
	// Guards read exports written by earlier tasks, all of which have
	// completed -- the run boundary is the happens-before edge. Resolving
	// every guard up front keeps that read off the concurrent path entirely.
	toRun := make([]*types.TaskDefinition, 0, run.Len())
	for i := run.Start; i < run.End; i++ {
		taskDef := executionOrder[i]
		taskExec := &types.TaskExecution{
			TaskID:    taskDef.ID,
			Status:    types.TaskStatusRunning,
			StartedAt: time.Now(),
		}
		execution.Tasks[taskDef.ID] = taskExec

		if taskDef.Disabled {
			e.skipDisabledTask(execution, taskDef, taskExec, i)
			continue
		}
		if taskDef.Condition == nil && len(taskDef.Conditions) == 0 {
			toRun = append(toRun, taskDef)
			continue
		}
		resolver := e.buildResolver(execution, triggerEvent, taskExports)
		shouldRun, err := (&tasks.ConditionTask{}).Evaluate(taskDef, resolver)
		if err != nil {
			// Marked and recorded before failExecution settles the run, so the
			// step that failed it is stored before the run is.
			taskExec.Status = types.TaskStatusFailed
			taskExec.Error = err.Error()
			now := time.Now()
			taskExec.CompletedAt = &now
			e.recordStep(execution, taskDef.ID, i, nil, taskExec)
			e.failExecution(execution, taskExec, err, "Task condition evaluation failed", taskDef.ID)
			return false
		}
		if !shouldRun {
			now := time.Now()
			taskExec.Status = types.TaskStatusSkipped
			taskExec.CompletedAt = &now
			taskExec.Result = &types.TaskResult{
				Status: types.TaskStatusSkipped,
				Data:   map[string]any{"skipped": true, "reason": "condition evaluated to false"},
			}
			// `i` is already the absolute position in executionOrder here --
			// this loop runs from run.Start to run.End. The apply loop below
			// indexes into `results` instead, which is why that one adds
			// run.Start and this one must not.
			e.recordStep(execution, taskDef.ID, i, nil, taskExec)
			e.logger.Info("Task skipped (condition false)", "workflow", execution.WorkflowID, "task", taskDef.ID)
			continue
		}
		toRun = append(toRun, taskDef)
	}

	if len(toRun) == 0 {
		return true
	}

	type outcome struct {
		taskDef *types.TaskDefinition
		result  *types.TaskResult
		// params is carried out of the goroutine so the step can be recorded in
		// the ordered pass below rather than concurrently.
		params map[string]any
		err    error
	}
	type indexedOutcome struct {
		idx int
		out outcome
	}
	results := make([]outcome, len(toRun))
	finished := make([]bool, len(toRun))
	// Buffered for every task so a goroutine whose result is abandoned by a
	// cancel can still deliver it and exit.
	done := make(chan indexedOutcome, len(toRun))
	for idx, taskDef := range toRun {
		go func(idx int, taskDef *types.TaskDefinition) {
			// `taskExports` is only read here, and only for tasks that
			// completed before this run began -- no member of the run is
			// referenced by another (planConcurrentRun rejects the run
			// otherwise), so there is nothing to synchronise on the read side.
			result, params, err := e.executeTaskGuarded(taskDef, execution, triggerEvent, taskExports)
			done <- indexedOutcome{idx: idx, out: outcome{taskDef: taskDef, result: result, params: params, err: err}}
		}(idx, taskDef)
	}
	runCtx := e.runContext(execution.ID)
	cancelled := false
collect:
	for remaining := len(toRun); remaining > 0; remaining-- {
		select {
		case got := <-done:
			results[got.idx] = got.out
			finished[got.idx] = true
		case <-runCtx.Done():
			// Tasks that finished keep their outcome below; the rest are
			// abandoned.
			cancelled = true
			break collect
		}
	}

	e.logger.Info("Concurrent task run completed", "workflow", execution.WorkflowID, "execution", execution.ID, "tasks", len(toRun))

	// Apply outcomes in declaration order so the recorded result, the logs and
	// the exports do not depend on which goroutine finished first.
	var firstFailure *outcome
	for i := range results {
		// run.Start + i is the task's position in the execution order. The
		// goroutines above finish in any order; this loop is where position is
		// still known, which is why recording belongs here and not in them.
		stepIndex := run.Start + i

		if !finished[i] {
			e.cancelPendingTask(execution, toRun[i].ID, stepIndex)
			continue
		}

		out := results[i]
		taskExec := execution.Tasks[out.taskDef.ID]
		now := time.Now()
		taskExec.CompletedAt = &now
		taskExec.Result = out.result

		if out.err != nil {
			taskExec.Status = types.TaskStatusFailed
			taskExec.Error = out.err.Error()
			e.recordStep(execution, out.taskDef.ID, stepIndex, out.params, taskExec)
			e.logger.Error("Task failed", "workflow", execution.WorkflowID, "execution", execution.ID, "task", out.taskDef.ID, "error", out.err)
			if firstFailure == nil {
				firstFailure = &results[i]
			}
			continue
		}

		taskExec.Status = types.TaskStatusSuccess
		publishTaskResultExports(taskExports, out.taskDef.ID, out.result)
		e.recordStep(execution, out.taskDef.ID, stepIndex, out.params, taskExec)
		e.logger.Info("Task completed", "workflow", execution.WorkflowID, "execution", execution.ID, "task", out.taskDef.ID)
	}

	if cancelled {
		e.settleCancelled(execution)
		return false
	}
	if firstFailure != nil {
		e.setExecutionStatus(execution, types.ExecutionStatusFailed, firstFailure.err)
		e.checkSubWorkflowCompletion(execution.ID)
		return false
	}
	return true
}

// failRecordedTask fails a task, records the failed step, and then fails the
// run, so the step that failed the run is stored before the run is.
func (e *Engine[TServices]) failRecordedTask(execution *types.WorkflowExecution, taskExec *types.TaskExecution, taskID string, index int, err error, msg string) {
	markTaskFailed(taskExec, err)
	e.recordStep(execution, taskID, index, nil, taskExec)
	e.failRun(execution, err, msg, taskID)
}

// failExecution records a task-level error as an execution failure. Extracted
// so the concurrent path fails identically to the sequential one.
func (e *Engine[TServices]) failExecution(execution *types.WorkflowExecution, taskExec *types.TaskExecution, err error, msg, taskID string) {
	markTaskFailed(taskExec, err)
	e.failRun(execution, err, msg, taskID)
}

func markTaskFailed(taskExec *types.TaskExecution, err error) {
	now := time.Now()
	taskExec.Status = types.TaskStatusFailed
	taskExec.Error = err.Error()
	taskExec.CompletedAt = &now
}

// failRun settles the run as failed by a task and releases a parent waiting on it.
func (e *Engine[TServices]) failRun(execution *types.WorkflowExecution, err error, msg, taskID string) {
	e.setExecutionStatus(execution, types.ExecutionStatusFailed, err)
	e.logger.Error(msg, "workflow", execution.WorkflowID, "task", taskID, "error", err)
	e.checkSubWorkflowCompletion(execution.ID)
}

// setExecutionStatus records a run's state and announces it.
//
// Every assignment to execution.Status goes through here, and that is the
// whole point: a dozen places in this file can end a run, and one of them
// forgetting to announce it would leave whoever triggered that run waiting
// forever, unable to tell a slow workflow from a dead one.
//
// A nil err leaves execution.Error untouched -- one caller fails a run without
// a reason of its own, and inventing one would report something the engine
// never knew.
//
// It deliberately does not call checkSubWorkflowCompletion. Most callers do and
// the dependency-graph and execution-order failures in runExecution never
// have; folding it in here would change sub-workflow behaviour rather than just
// reporting on it.
//
// Two kinds of transition stay outside this funnel on purpose, and should not be
// "fixed" into it: moving to Waiting, which is not an outcome anyone is waiting
// to hear, and the Running assignments that resume a paused run, which would
// announce a second start for a run that already began.
func (e *Engine[TServices]) setExecutionStatus(
	execution *types.WorkflowExecution,
	status types.ExecutionStatus,
	err error,
) {
	if isTerminalStatus(status) {
		// Counted from before the claim, so there is no moment at which the
		// run reads as settled while its outcome is neither counted here nor
		// recorded.
		e.settling.Add(1)
		defer e.settling.Add(-1)
		if ctl := e.control(execution.ID); ctl != nil {
			var claimed bool
			status, err, claimed = ctl.claimSettle(status, err)
			if !claimed {
				e.logger.Debug("Run already settled", "execution", execution.ID, "status", status)
				return
			}
		}
	}
	execution.Status = status
	if err != nil {
		execution.Error = err.Error()
	}
	// Only genuinely terminal states get a completion time. Waiting does not
	// reach here today, but stamping CompletedAt on a paused run would make it
	// look finished to everything that reads these rows.
	if isTerminalStatus(status) {
		now := e.now()
		execution.CompletedAt = &now
		// Stamped before the outcome is announced, so whoever hears it can
		// rely on the run's retention having started.
		e.runs.settle(execution.ID, now)
		e.metrics.runSettled(execution, status, err, now.Sub(execution.StartedAt))
	}
	e.emitRunLifecycle(execution)
	e.recordRunSettled(execution)
}

// emitRunLifecycle publishes a run's current state, correlated with whoever
// asked for the run.
//
// Best-effort on purpose: a publish failure is logged and the run continues.
// The run is the product; telling a dashboard about it is not worth failing a
// workflow that otherwise did its job.
func (e *Engine[TServices]) emitRunLifecycle(execution *types.WorkflowExecution) {
	if e.publisher == nil || execution.Ephemeral {
		return
	}

	var subject cloudevents.Subject
	switch execution.Status {
	case types.ExecutionStatusRunning:
		subject = cloudevents.SubjectWorkflowRunStarted
	case types.ExecutionStatusCompleted:
		subject = cloudevents.SubjectWorkflowRunCompleted
	case types.ExecutionStatusFailed:
		subject = cloudevents.SubjectWorkflowRunFailed
	case types.ExecutionStatusCancelled:
		subject = cloudevents.SubjectWorkflowRunCancelled
	default:
		// A state with no lifecycle event of its own (waiting, and anything a
		// later version adds). Silence is correct: a consumer keyed on the
		// three below would otherwise have to guess what an unknown one means.
		return
	}

	data := map[string]any{
		"workflowId":  execution.WorkflowID,
		"executionId": execution.ID,
	}
	if execution.Error != "" {
		data["error"] = execution.Error
	}

	// Chained through this run like any event it causes: a workflow triggered
	// by runs finishing would otherwise trigger itself by finishing.
	event := &types.Event{
		ID:            uuid.New().String(),
		Type:          string(subject),
		Source:        "workflow",
		Time:          time.Now(),
		WorkflowChain: execution.TriggerEvent.ChainThrough(execution.WorkflowID),
		DryRun:        execution.DryRun,
		Data:          data,
	}
	// Copied from the trigger unchanged. TriggerID is the only join back to the
	// request that caused this run, and carrying SessionID keeps a run
	// attributable to the same broadcast as the event that started it.
	if execution.TriggerEvent != nil {
		event.TriggerID = execution.TriggerEvent.TriggerID
		event.TriggeredBy = execution.TriggerEvent.TriggeredBy
		event.SessionID = execution.TriggerEvent.SessionID
	}

	stampTrace(e.traceContext(execution.ID, execution.TriggerEvent), event)
	if err := e.publisher.Publish(event); err != nil {
		e.logger.Warn("run lifecycle not published",
			"execution", execution.ID,
			"status", execution.Status,
			"error", err)
	}
}

func (e *Engine[TServices]) buildResolver(execution *types.WorkflowExecution, triggerEvent *types.Event, taskExports map[string]map[string]any) *expression.Resolver {
	resolver := expression.NewResolver()

	resolver.AddSource("trigger", triggerEvent.TriggerFields())

	for taskID, exports := range taskExports {
		resolver.AddSource(taskID, exports)
	}
	addViewerSource(resolver, e.stepViewer(execution), taskExports)

	if e.assetURLResolver != nil {
		resolver.SetAssetURLBase(e.assetURLResolver.Resolve() + "/assets")
	}

	return resolver
}

// handleWaitTask pauses the run at a wait, or reports how a paused wait was
// settled when the run is resumed at it.
//
// A paused run is resumed by re-entering the wait task (see resumeWait), so
// every outcome -- event, timeout, delay elapsed -- is applied by runTasksFrom
// in one place.
func (e *Engine[TServices]) handleWaitTask(execution *types.WorkflowExecution, taskDef *types.TaskDefinition, taskExec *types.TaskExecution, executionOrder []*types.TaskDefinition, currentIndex int, taskExports map[string]map[string]any, triggerEvent *types.Event, skippedTasks map[string]bool) string {
	if taskExec.WaitState == nil {
		waitTask := &tasks.WaitTask{}
		taskExec.WaitState = waitTask.InitWaitState(taskDef, execution)
		taskExec.Status = types.TaskStatusWaiting
		execution.Status = types.ExecutionStatusWaiting

		waitingExec := &WaitingExecution{
			ExecutionID:    execution.ID,
			WorkflowID:     execution.WorkflowID,
			TaskID:         taskDef.ID,
			TaskDef:        taskDef,
			ExecutionOrder: executionOrder,
			CurrentIndex:   currentIndex,
			TaskExports:    taskExports,
			TriggerEvent:   triggerEvent,
			SkippedTasks:   skippedTasks,
		}
		deadline := taskExec.WaitState.Timeout

		// Logged before arming: once the timer or an event can claim the wait,
		// the resumed run may already be using this goroutine's state.
		if tasks.IsDelay(taskDef.Wait) {
			e.logger.Info("Task delaying", "workflow", execution.WorkflowID, "task", taskDef.ID, "durationMs", taskDef.Wait.DurationMs)
		} else {
			e.logger.Info("Task waiting for events", "workflow", execution.WorkflowID, "task", taskDef.ID, "event", taskDef.Wait.Event, "timeout", deadline)
		}

		e.waitingMu.Lock()
		refused := e.armWaitLocked(waitingExec, deadline)
		e.waitingMu.Unlock()
		if refused != "" {
			return refused
		}
		return "waiting"
	}

	if taskExec.WaitState.Satisfied {
		return "satisfied"
	}
	if taskExec.WaitState.TimedOut {
		return "timeout"
	}

	// A run only re-enters a wait once an event, its timer or its delay has
	// settled it. Ending the run here, rather than pausing again with nothing
	// left to wake it, keeps a broken invariant from becoming a silent hang.
	// It fails rather than following onTimeout: nothing timed out, and a delay
	// has no onTimeout to follow.
	e.logger.Error("Wait task re-entered before it was settled", "workflow", execution.WorkflowID, "execution", execution.ID, "task", taskDef.ID)
	taskExec.WaitState.TimedOut = true
	taskExec.WaitState.OnTimeout = tasks.OnTimeoutFail
	return "timeout"
}

// handleWorkflowTask starts, or checks on, the sub-workflow a workflow task
// runs. config is the task's sub-workflow as resolveWorkflowConfig resolved
// it; the task definition itself is never written to. The error is set
// exactly when the result is "failed", and says why.
func (e *Engine[TServices]) handleWorkflowTask(execution *types.WorkflowExecution, taskDef *types.TaskDefinition, config *types.WorkflowConfig, taskExec *types.TaskExecution, executionOrder []*types.TaskDefinition, currentIndex int, taskExports map[string]map[string]any, triggerEvent *types.Event) (string, error) {
	if taskExec.WorkflowState == nil {
		workflowID := config.WorkflowID
		wf, err := e.workflowRegistry.Get(workflowID)
		if err != nil {
			return "failed", fmt.Errorf("sub-workflow %s: %w", workflowID, err)
		}

		eventData := config.EventData
		if eventData == nil {
			eventData = make(map[string]any)
		}

		// Determine the NATS subject — use the sub-workflow task's
		// explicit `event` if set, then fall back to the target
		// workflow's trigger event, then a generic default.
		eventSubject := config.Event
		if eventSubject == "" && wf.Trigger != nil {
			eventSubject = wf.Trigger.Event
		}
		if eventSubject == "" {
			eventSubject = "workflow.trigger"
		}

		// Create trigger event for the sub-workflow
		subEvent := &types.Event{
			ID:            uuid.New().String(),
			Type:          eventSubject,
			Source:        "workflow-task",
			Time:          time.Now(),
			WorkflowChain: triggerEvent.ChainThrough(execution.WorkflowID),
			Data:          eventData,
		}

		// Execute the sub-workflow
		subExecutionID := e.executeWorkflowSync(wf, subEvent, execution.DryRun)
		if subExecutionID == "" {
			return "failed", fmt.Errorf("sub-workflow %s did not start", workflowID)
		}

		// Initialize workflow state
		timeout := time.Now().Add(5 * time.Minute) // Default timeout
		if config.Timeout != nil {
			timeout = time.Now().Add(config.Timeout.Duration)
		}

		taskExec.WorkflowState = &types.WorkflowState{
			SubWorkflowID:       workflowID,
			ExecutionID:         subExecutionID,
			WaitUntilCompletion: config.WaitUntilCompletion,
			Timeout:             timeout,
			Completed:           false,
		}

		// If not waiting for completion, we're done
		if !config.WaitUntilCompletion {
			taskExec.WorkflowState.Completed = true
			return "completed", nil
		}

		// If waiting for completion, mark as waiting and register the waiter
		taskExec.Status = types.TaskStatusWaiting
		execution.Status = types.ExecutionStatusWaiting

		e.subWorkflowWaitersMu.Lock()
		// Checked under the lock Cancel claims waiters with, as for waits.
		// The sub-workflow has already started, so it is cancelled too.
		if e.runCancelled(execution.ID) {
			e.subWorkflowWaitersMu.Unlock()
			if _, err := e.Cancel(subExecutionID, "parent run cancelled"); err != nil {
				e.logger.Warn("Sub-workflow run not cancelled", "execution", subExecutionID, "error", err)
			}
			return "cancelled", nil
		}
		waiter := &SubWorkflowWaiter{
			ParentExecutionID: execution.ID,
			ParentWorkflowID:  execution.WorkflowID,
			TaskID:            taskDef.ID,
			TaskDef:           taskDef,
			ExecutionOrder:    executionOrder,
			CurrentIndex:      currentIndex,
			TaskExports:       taskExports,
			TriggerEvent:      triggerEvent,
		}
		e.subWorkflowWaiters[subExecutionID] = append(e.subWorkflowWaiters[subExecutionID], waiter)
		e.subWorkflowWaitersMu.Unlock()

		e.logger.Info("Workflow task waiting for sub-workflow completion", "workflow", execution.WorkflowID, "task", taskDef.ID, "subWorkflow", workflowID, "subExecution", subExecutionID)
		return "waiting", nil
	}

	// Check if the sub-workflow has completed
	subExecutionID := taskExec.WorkflowState.ExecutionID
	subExecution, _, exists := e.runs.get(subExecutionID)

	if !exists {
		return "failed", fmt.Errorf("sub-workflow run %s not found", subExecutionID)
	}

	if time.Now().After(taskExec.WorkflowState.Timeout) {
		return "failed", fmt.Errorf("timed out waiting for sub-workflow run %s", subExecutionID)
	}

	if subExecution.Status == types.ExecutionStatusCompleted {
		taskExec.WorkflowState.Completed = true
		taskExec.WorkflowState.Result = subExecution.Variables
		return "completed", nil
	}

	if subExecution.Status == types.ExecutionStatusFailed {
		return "failed", fmt.Errorf("sub-workflow execution failed: %s", subExecution.Error)
	}

	// Still running or waiting
	return "waiting", nil
}

func (e *Engine[TServices]) executeWorkflowSync(wf *types.WorkflowDefinition, event *types.Event, dryRun bool) string {
	executionID := uuid.New().String()

	execution := &types.WorkflowExecution{
		DryRun:       dryRun,
		ID:           executionID,
		WorkflowID:   wf.ID,
		Status:       types.ExecutionStatusRunning,
		TriggerEvent: event,
		StartedAt:    time.Now(),
		Tasks:        make(map[string]*types.TaskExecution),
		Variables:    make(map[string]any),
	}

	e.runs.put(execution, newRunControl(executionID, newRunViewer(viewerTrigger(wf), event, e.newViewerLoader(viewerTrigger(wf), event))))
	e.metrics.runStarted(execution)

	e.logger.Info("Starting sub-workflow execution", "workflow", wf.ID, "execution", executionID)

	// Announced like a top-level run. This execution reports completed/failed
	// through setExecutionStatus either way, and a terminal event with no
	// matching start would read as a run that ended without ever beginning.
	e.emitRunLifecycle(execution)
	e.recordRunStarted(execution)

	e.safeGo("sub-workflow", refTo(execution), func() {
		e.executeWorkflowInternal(wf, execution, event)
	})

	return executionID
}

func (e *Engine[TServices]) executeWorkflowInternal(wf *types.WorkflowDefinition, execution *types.WorkflowExecution, event *types.Event) {
	if e.refuseLoop(wf, execution, event) {
		e.checkSubWorkflowCompletion(execution.ID)
		return
	}
	taskExports := make(map[string]map[string]any)

	graph, err := NewDependencyGraph(wf.Tasks)
	if err != nil {
		e.setExecutionStatus(execution, types.ExecutionStatusFailed, err)
		e.logger.Error("Failed to build dependency graph", "workflow", wf.ID, "execution", execution.ID, "error", err)
		e.checkSubWorkflowCompletion(execution.ID)
		return
	}

	executionOrder, err := graph.GetExecutionOrder()
	if err != nil {
		e.setExecutionStatus(execution, types.ExecutionStatusFailed, err)
		e.logger.Error("Failed to resolve execution order", "workflow", wf.ID, "execution", execution.ID, "error", err)
		e.checkSubWorkflowCompletion(execution.ID)
		return
	}

	e.executeTasksFromIndex(execution, executionOrder, 0, taskExports, event)
}

func (e *Engine[TServices]) checkSubWorkflowCompletion(subExecutionID string) {
	e.subWorkflowWaitersMu.Lock()
	waiters, exists := e.subWorkflowWaiters[subExecutionID]
	if !exists || len(waiters) == 0 {
		e.subWorkflowWaitersMu.Unlock()
		return
	}

	// The child is read before its waiters are dropped, while the waiters
	// lock still pins it against the sweep.
	subExecution, subControl, exists := e.runs.get(subExecutionID)
	delete(e.subWorkflowWaiters, subExecutionID)
	e.subWorkflowWaitersMu.Unlock()

	if !exists {
		return
	}

	// A sub-workflow the engine abandoned takes its waiting parents with it:
	// Stop abandons runs in no set order, so a sub-workflow it reached first
	// would otherwise fail its parent before Stop got to the parent, and the
	// parent's recorded outcome would depend on which run Stop happened to
	// reach first.
	if subControl != nil && subControl.settledByStop() {
		for _, waiter := range waiters {
			e.abandonWaitingParent(waiter)
		}
		return
	}

	// Resume all parent executions waiting for this sub-workflow
	for _, waiter := range waiters {
		parent := runRef{workflowID: waiter.ParentWorkflowID, executionID: waiter.ParentExecutionID}
		e.safeGo("sub-workflow resume", parent, func() {
			e.resumeSubWorkflowExecution(waiter, subExecution)
		})
	}
}

// abandonWaitingParent settles a parent waiting on a sub-workflow the engine
// abandoned, as Stop settles any run it abandons. The waiter has already been
// claimed, so Stop finds nothing to claim for this parent and leaves settling
// it to whoever did.
func (e *Engine[TServices]) abandonWaitingParent(waiter *SubWorkflowWaiter) {
	execution, ctl, _ := e.runs.get(waiter.ParentExecutionID)
	if execution == nil {
		return
	}
	if ctl != nil {
		ctl.markStopped()
	}
	e.cancelPendingTask(execution, waiter.TaskID, waiter.CurrentIndex)
	e.settleCancelled(execution)
}

func (e *Engine[TServices]) resumeSubWorkflowExecution(waiter *SubWorkflowWaiter, subExecution *types.WorkflowExecution) {
	execution, _, _ := e.runs.get(waiter.ParentExecutionID)

	if execution == nil {
		return
	}

	taskExec := execution.Tasks[waiter.TaskID]
	if taskExec != nil && taskExec.WorkflowState != nil {
		taskExec.WorkflowState.Completed = true
		switch subExecution.Status {
		case types.ExecutionStatusCompleted:
			taskExec.WorkflowState.Result = subExecution.Variables
			taskExec.Status = types.TaskStatusSuccess
		case types.ExecutionStatusFailed:
			// Sub-workflow failed, fail the parent task
			taskExec.Status = types.TaskStatusFailed
			taskExec.Error = fmt.Sprintf("sub-workflow execution failed: %s", subExecution.Error)
		case types.ExecutionStatusCancelled:
			taskExec.Status = types.TaskStatusFailed
			taskExec.Error = fmt.Sprintf("sub-workflow run was cancelled: %s", subExecution.Error)
		default:
			// Shouldn't happen, but handle it
			taskExec.Status = types.TaskStatusFailed
			taskExec.Error = "sub-workflow execution status unknown"
		}
		now := time.Now()
		taskExec.CompletedAt = &now
		e.recordStep(execution, waiter.TaskID, waiter.CurrentIndex, nil, taskExec)
	}

	// If the task failed, mark the execution as failed and return
	if taskExec != nil && taskExec.Status == types.TaskStatusFailed {
		// The reason is already a string here, built by the switch above rather
		// than carried as an error, so it is wrapped to keep the funnel's single
		// signature without rewording what the parent task recorded.
		e.setExecutionStatus(execution, types.ExecutionStatusFailed, errors.New(taskExec.Error))
		e.logger.Error("Workflow execution failed due to sub-workflow failure", "workflow", waiter.ParentWorkflowID, "execution", waiter.ParentExecutionID, "task", waiter.TaskID, "error", taskExec.Error)
		e.checkSubWorkflowCompletion(execution.ID)
		return
	}

	execution.Status = types.ExecutionStatusRunning

	e.logger.Info("Resuming workflow execution after sub-workflow completion", "workflow", waiter.ParentWorkflowID, "execution", waiter.ParentExecutionID, "fromTask", waiter.TaskID, "subExecution", subExecution.ID)

	e.refreshViewer(execution.ID)

	defer e.beginResumedSegment(execution).End()
	e.executeTasksFromIndex(execution, waiter.ExecutionOrder, waiter.CurrentIndex+1, waiter.TaskExports, waiter.TriggerEvent)
}

// resumeWait continues a run whose wait has been settled, by re-entering the
// wait task so runTasksFrom applies the outcome the wait state records.
func (e *Engine[TServices]) resumeWait(w *WaitingExecution) {
	execution, ctl, _ := e.runs.get(w.ExecutionID)

	if execution == nil {
		return
	}

	// An event or a timer claimed this wait as the engine was stopping. The
	// run is not continued, and whoever claimed the wait took it from Stop, so
	// it is settled here or it never would be.
	if e.ctx.Err() != nil {
		if ctl != nil {
			ctl.markStopped()
		}
		e.cancelPendingTask(execution, w.TaskID, w.CurrentIndex)
		e.settleCancelled(execution)
		return
	}

	execution.Status = types.ExecutionStatusRunning

	e.logger.Info("Resuming workflow execution", "workflow", w.WorkflowID, "execution", w.ExecutionID, "fromTask", w.TaskID)

	e.refreshViewer(w.ExecutionID)

	defer e.beginResumedSegment(execution).End()
	e.runTasksFrom(execution, w.ExecutionOrder, w.CurrentIndex, w.TaskExports, w.TriggerEvent, w.SkippedTasks)
}

// executeTask runs one task and returns its result alongside the parameters it
// was resolved with.
//
// The resolved parameters are returned even when the task fails, and that is
// the point: a failed step is the one where "what was this actually asked to
// do?" matters most, and the definition only holds the unresolved template.
func (e *Engine[TServices]) executeTask(ctx context.Context, taskDef *types.TaskDefinition, execution *types.WorkflowExecution, event *types.Event, taskExports map[string]map[string]any) (*types.TaskResult, map[string]any, error) {
	resolver := e.buildResolver(execution, event, taskExports)

	// Diagnostic: log what the resolver will see and what it produced.
	// Workflow authors hit "${trigger.data.X} not substituted" most often
	// because X isn't actually on event.Data (different field name, or
	// nested deeper). Logging both sides makes the mismatch obvious.
	e.logger.Info("Resolving task parameters",
		"workflow", execution.WorkflowID,
		"execution", execution.ID,
		"task", taskDef.ID,
		"action", taskDef.Action,
		"trigger.id", event.ID,
		"trigger.type", event.Type,
		"trigger.source", event.Source,
		"trigger.data", event.Data,
		"taskExports.keys", taskExportKeys(taskExports),
		"parameters.before", taskDef.Parameters,
	)

	resolvedParams, err := resolver.Resolve(taskDef.Parameters)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to resolve parameters: %w", err)
	}

	e.logger.Info("Resolved task parameters",
		"workflow", execution.WorkflowID,
		"task", taskDef.ID,
		"parameters.after", resolvedParams,
	)

	params, ok := resolvedParams.(map[string]any)
	if !ok {
		return nil, nil, fmt.Errorf("resolved parameters must be a map")
	}

	task, err := e.taskRegistry.Create(taskDef, params)
	if err != nil {
		return nil, params, fmt.Errorf("failed to create task: %w", err)
	}

	taskCtx := &tasks.TaskContext{
		Context:      ctx,
		DryRun:       execution.DryRun,
		WorkflowID:   execution.WorkflowID,
		ExecutionID:  execution.ID,
		TaskID:       taskDef.ID,
		TriggerEvent: event,
		MaxEventAge:  e.triggerMaxEventAge(execution.WorkflowID),
		Variables:    execution.Variables,
		TaskExports:  taskExports,
		Logger:       e.logger,
	}

	result, err := task.Execute(taskCtx)
	if err != nil {
		return result, params, err
	}

	if result != nil && taskDef.Exports != nil && result.Data != nil {
		if result.Exports == nil {
			result.Exports = make(map[string]any)
		}
		for exportName, dataPath := range taskDef.Exports {
			value, pathErr := expression.ResolvePath(result.Data, dataPath)
			if pathErr == nil {
				result.Exports[exportName] = value
			}
		}
	}

	return result, params, nil
}

// taskExportKeys returns just the step ids that have published exports,
// for diagnostic logging. Logging the full export map would dump
// arbitrarily large prior-step output into the log; the keys alone are
// enough for an author to know which `${stepId.X}` references are
// available in this scope.
func taskExportKeys(taskExports map[string]map[string]any) []string {
	keys := make([]string, 0, len(taskExports))
	for k := range taskExports {
		keys = append(keys, k)
	}
	return keys
}

// publishTaskResultExports exposes a completed task's outputs for ${taskId.*}
// references. Explicit export mappings win; otherwise the full result Data map
// is published (e.g. function action return values like `{ sent: true }`).
func publishTaskResultExports(taskExports map[string]map[string]any, taskID string, result *types.TaskResult) {
	if result == nil {
		return
	}
	exports := result.Exports
	if exports == nil && result.Data != nil {
		exports = result.Data
	}
	if exports != nil {
		taskExports[taskID] = exports
	}
}

func (e *Engine[TServices]) GetExecution(id string) (*types.WorkflowExecution, error) {
	exec, _, ok := e.runs.get(id)
	if !ok {
		return nil, fmt.Errorf("execution not found: %s", id)
	}
	return exec, nil
}

// SetRetention sets how long settled runs are kept in memory. It returns
// ErrRetentionAfterStart once Start has begun.
func (e *Engine[TServices]) SetRetention(retention RetentionConfig) error {
	if err := retention.Validate(); err != nil {
		return err
	}
	e.retentionMu.Lock()
	defer e.retentionMu.Unlock()
	if e.started {
		return ErrRetentionAfterStart
	}
	e.retention = retention
	return nil
}

// Start runs the engine until ctx is done or Stop is called. Runs execute on
// goroutines of their own; what Start owns is the sweep that evicts settled
// runs, so the sweep ends with the engine.
func (e *Engine[TServices]) Start(ctx context.Context) error {
	e.retentionMu.Lock()
	e.started = true
	sweepInterval := e.retention.SweepInterval
	e.retentionMu.Unlock()

	e.logger.Info("Workflow engine started")
	ticker := time.NewTicker(sweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			e.logger.Info("Workflow engine stopping")
			return nil
		case <-e.ctx.Done():
			e.logger.Info("Workflow engine stopping")
			return nil
		case <-ticker.C:
			e.guard("run sweep", runRef{}, e.sweepSettledRuns)
		}
	}
}

// sweepSettledRuns evicts settled runs past their retention, or over the cap.
//
// A sub-workflow a parent is registered as waiting on is kept, and so is that
// parent: checkSubWorkflowCompletion reads the settled child to resume the
// parent. The waiters lock is held across the sweep so no waiter can be
// registered for a run between deciding to evict it and evicting it.
func (e *Engine[TServices]) sweepSettledRuns() {
	e.subWorkflowWaitersMu.RLock()
	defer e.subWorkflowWaitersMu.RUnlock()

	pinned := make(map[string]bool, len(e.subWorkflowWaiters))
	for childID, waiters := range e.subWorkflowWaiters {
		pinned[childID] = true
		for _, waiter := range waiters {
			pinned[waiter.ParentExecutionID] = true
		}
	}
	evicted := e.runs.sweep(e.now(), e.retention, func(executionID string) bool { return pinned[executionID] })
	if evicted > 0 {
		e.logger.Debug("Evicted settled workflow runs", "count", evicted)
	}
}

// Stop ends the engine, leaving no run without a recorded outcome.
//
// A run's state lives only in this process, so a run that is not finished when
// the process exits cannot be continued by the next one. What Stop can do is
// make sure it is written down as failed rather than left reading as running
// forever, which also makes it a run that can be resumed from its last
// recorded step:
//
//   - A run paused at a wait is abandoned at once. Nothing resumes a wait in a
//     stopped engine.
//   - A run executing tasks gets stopDrainTimeout to finish on its own.
//   - Whatever is still running after that is abandoned too. Its task in
//     flight is given up on, not undone, exactly as for a cancelled run.
//
// An abandoned run settles as failed with errEngineStopped.
func (e *Engine[TServices]) Stop() error {
	e.cancel()

	e.abandonRuns(e.pausedAtWait())
	e.waitForRuns(e.stopDrainTimeout, func(unsettled []*abandonedRun) bool { return len(unsettled) == 0 })

	// Runs are abandoned on every pass, not once: a run can still be
	// registered while this is waiting, by a caller that does not go through
	// HandleEvent.
	settled := e.waitForRuns(e.stopSettleTimeout, func(unsettled []*abandonedRun) bool {
		e.abandonRuns(unsettled)
		return len(unsettled) == 0 && e.settling.Load() == 0
	})
	if !settled {
		e.logger.Warn("Workflow engine stopped with runs whose outcome was not recorded", "runs", len(e.unsettledRuns()))
	}

	e.logger.Info("Workflow engine stopped")
	return nil
}

// abandonedRun is a run Stop may have to give up on.
type abandonedRun struct {
	execution *types.WorkflowExecution
	control   *runControl
}

// unsettledRuns lists the runs that have no outcome yet.
func (e *Engine[TServices]) unsettledRuns() []*abandonedRun {
	return e.runs.snapshotUnsettled()
}

// pausedAtWait lists the unsettled runs that have a wait armed.
func (e *Engine[TServices]) pausedAtWait() []*abandonedRun {
	e.waitingMu.RLock()
	waiting := make(map[string]bool, len(e.armedWaits))
	for w := range e.armedWaits {
		waiting[w.ExecutionID] = true
	}
	e.waitingMu.RUnlock()

	var paused []*abandonedRun
	for _, run := range e.unsettledRuns() {
		if waiting[run.execution.ID] {
			paused = append(paused, run)
		}
	}
	return paused
}

// abandonRuns gives up on runs because the engine is stopping. Sub-workflows
// are not abandoned through their parents: each is a run of its own and is in
// the list in its own right.
func (e *Engine[TServices]) abandonRuns(runs []*abandonedRun) {
	for _, run := range runs {
		if !run.control.markStopped() {
			continue
		}
		e.logger.Warn("Abandoning workflow run: engine stopping", "workflow", run.execution.WorkflowID, "execution", run.execution.ID)
		e.abandonRun(run.execution, run.control, nil)
	}
}

// waitForRuns polls until done reports true for the runs still unsettled, or
// the timeout passes, and reports which.
func (e *Engine[TServices]) waitForRuns(timeout time.Duration, done func(unsettled []*abandonedRun) bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if done(e.unsettledRuns()) {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(stopPollInterval)
	}
}

const stopPollInterval = 20 * time.Millisecond

// resolveWorkflowConfig is the sub-workflow a workflow task starts, resolved
// for this run: its `workflow` block, or one built from its `parameters`. It
// is a new value; the task definition is never written to.
//
// Everything is resolved here, once. Resolving a value a second time would
// evaluate any `${...}` text the first pass produced, such as a chat message
// carried in from the trigger. A parameter that does not resolve, or resolves
// to the wrong type, fails the task rather than being skipped: skipping it
// would start the wrong run, or none, without saying why.
func resolveWorkflowConfig(taskDef *types.TaskDefinition, resolver *expression.Resolver) (*types.WorkflowConfig, error) {
	var config *types.WorkflowConfig
	var err error
	if taskDef.Workflow != nil {
		config, err = resolveWorkflowBlock(taskDef.Workflow, resolver)
	} else {
		config, err = resolveWorkflowParameters(taskDef.Parameters, resolver)
	}
	if err != nil {
		return nil, err
	}
	if config.WorkflowID == "" {
		return nil, errors.New("workflow task missing workflowId")
	}
	return config, nil
}

func resolveWorkflowBlock(block *types.WorkflowConfig, resolver *expression.Resolver) (*types.WorkflowConfig, error) {
	config := *block
	if block.WorkflowID != "" {
		resolved, err := resolver.ResolveString(block.WorkflowID)
		if err != nil {
			return nil, fmt.Errorf("resolve sub-workflow workflowId: %w", err)
		}
		workflowID, ok := resolved.(string)
		if !ok {
			return nil, fmt.Errorf("sub-workflow workflowId must resolve to a string, got %T", resolved)
		}
		config.WorkflowID = workflowID
	}
	if block.EventData != nil {
		resolved, err := resolver.Resolve(block.EventData)
		if err != nil {
			return nil, fmt.Errorf("resolve sub-workflow eventData: %w", err)
		}
		eventData, ok := resolved.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("sub-workflow eventData must resolve to an object, got %T", resolved)
		}
		config.EventData = eventData
	}
	return &config, nil
}

func resolveWorkflowParameters(parameters map[string]any, resolver *expression.Resolver) (*types.WorkflowConfig, error) {
	resolved, err := resolver.Resolve(parameters)
	if err != nil {
		return nil, fmt.Errorf("resolve sub-workflow parameters: %w", err)
	}
	params, ok := resolved.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("sub-workflow parameters must resolve to an object, got %T", resolved)
	}
	config := &types.WorkflowConfig{}
	if err := errors.Join(
		workflowParam(params, "workflowId", "a string", &config.WorkflowID),
		workflowParam(params, "waitUntilCompletion", "a boolean", &config.WaitUntilCompletion),
		workflowParam(params, "event", "a string", &config.Event),
		workflowParam(params, "eventData", "an object", &config.EventData),
	); err != nil {
		return nil, err
	}
	return config, nil
}

// workflowParam copies the resolved parameter key into dst. An absent or null
// parameter leaves dst at its zero value; one of another type is an error
// naming the parameter and the type it needs to be.
func workflowParam[T any](params map[string]any, key, want string, dst *T) error {
	raw, present := params[key]
	if !present || raw == nil {
		return nil
	}
	value, ok := raw.(T)
	if !ok {
		return fmt.Errorf("sub-workflow parameter %q must be %s, got %T", key, want, raw)
	}
	*dst = value
	return nil
}
