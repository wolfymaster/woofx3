package types

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type WorkflowDefinition struct {
	ID          string           `json:"id" yaml:"id"`
	Name        string           `json:"name" yaml:"name"`
	Description string           `json:"description,omitempty" yaml:"description,omitempty"`
	Trigger     *TriggerConfig   `json:"trigger" yaml:"trigger"`
	Tasks       []TaskDefinition `json:"tasks" yaml:"tasks"`
	Options     *WorkflowOptions `json:"options,omitempty" yaml:"options,omitempty"`
	// Ephemeral marks a definition assembled for one run and never registered
	// -- an action list run on request (Engine.RunActions). Not serialized:
	// nothing persists such a definition, so nothing reads it back.
	Ephemeral bool `json:"-" yaml:"-"`
}

// TriggerType is how a workflow is started. It is read from a definition's
// `trigger.type` as written; an unknown one is refused when the workflow's
// trigger is registered (triggers.CompositeRegistrar).
type TriggerType string

const (
	// TriggerTypeEvent starts the workflow on every bus event matching the
	// trigger's Event.
	TriggerTypeEvent TriggerType = "event"
	// TriggerTypeSchedule starts the workflow on the trigger's cron Schedule.
	TriggerTypeSchedule TriggerType = "schedule"
	// TriggerTypeCommand is the trigger type of a workflow a chat command
	// runs. No registrar subscribes it: the command's commander starts it by
	// id (Engine.RunCommand) once the command has matched and passed its
	// checks, so the `command.<slug>.invoked` event the same invocation
	// announces cannot start it a second time. Event names that subject, for
	// the run's `${trigger.data...}`. Must match commandTriggerType in
	// db/app/services/command_workflow.go.
	TriggerTypeCommand TriggerType = "command"
)

// TaskType is what kind of step a task is, and so which task handler runs it.
type TaskType string

const (
	TaskTypeAction    TaskType = "action"
	TaskTypeLog       TaskType = "log"
	TaskTypeWait      TaskType = "wait"
	TaskTypeCondition TaskType = "condition"
	TaskTypeWorkflow  TaskType = "workflow"
)

type TriggerConfig struct {
	Type TriggerType `json:"type" yaml:"type"`
	// Event is the NATS subject this trigger listens for. The same value
	// lives on the trigger row (`triggers.event`); the workflow's
	// persisted trigger JSON carries it so the engine can subscribe
	// without a runtime lookup. Conditions are evaluated against the
	// matching event payload before the workflow starts.
	Event      string            `json:"event,omitempty" yaml:"event,omitempty"`
	Schedule   string            `json:"schedule,omitempty" yaml:"schedule,omitempty"`
	Conditions []ConditionConfig `json:"conditions,omitempty" yaml:"conditions,omitempty"`
	// Order puts the workflow in line with the other ordered workflows on
	// the same event: for each event they run one at a time, lowest Order
	// first, each starting once the one before it settles or pauses at a
	// wait. Nil runs it alongside everything else, as soon as the event
	// arrives. An event's alert triggers are ordered this way, so the alerts
	// they raise queue up in the order the streamer arranged them. Only an
	// event trigger is ordered; a command trigger's workflow is started by
	// Engine.RunCommand, which ignores Order.
	Order *int `json:"order,omitempty" yaml:"order,omitempty"`
	// MaxEventAge overrides the default freshness window for this trigger:
	// an ISO 8601 duration, or "never" to accept events of any age. Empty
	// means the default. See ParseMaxEventAge.
	MaxEventAge string `json:"maxEventAge,omitempty" yaml:"maxEventAge,omitempty"`
}

type ConditionConfig struct {
	Field    string `json:"field" yaml:"field"`
	Operator string `json:"operator" yaml:"operator"`
	Value    any    `json:"value" yaml:"value"`
}

type TaskDefinition struct {
	ID         string         `json:"id" yaml:"id"`
	Type       TaskType       `json:"type" yaml:"type"`
	Action     string         `json:"action,omitempty" yaml:"action,omitempty"` // Registered action handler; required when Type is TaskTypeAction
	DependsOn  []string       `json:"dependsOn,omitempty" yaml:"dependsOn,omitempty"`
	Parameters map[string]any `json:"parameters" yaml:"parameters"`
	// $ref records the canonical id of the source declaration (e.g.
	// the module action this step instantiates). Engine ignores it;
	// the resource_reference extractor uses it for the graph.
	Ref string `json:"$ref,omitempty" yaml:"$ref,omitempty"`
	// Function is the canonical function id (e.g.
	// `twitch_platform:function:play_alert`) when `Action == "function"`.
	// Top-level handler config — mirrors how `Wait` and `Workflow`
	// configs sit at the top level next to `Type`. Future action
	// handlers add their own top-level fields the same way.
	Function       string            `json:"function,omitempty" yaml:"function,omitempty"`
	Exports        map[string]string `json:"exports,omitempty" yaml:"exports,omitempty"`
	OnError        string            `json:"onError,omitempty" yaml:"onError,omitempty"`
	Timeout        *Duration         `json:"timeout,omitempty" yaml:"timeout,omitempty"`
	Wait           *WaitConfig       `json:"wait,omitempty" yaml:"wait,omitempty"`
	Condition      *ConditionConfig  `json:"condition,omitempty" yaml:"condition,omitempty"`           // Single condition (backward compatible)
	Conditions     []ConditionConfig `json:"conditions,omitempty" yaml:"conditions,omitempty"`         // Multiple conditions
	ConditionLogic string            `json:"conditionLogic,omitempty" yaml:"conditionLogic,omitempty"` // "and" (default) or "or"
	OnTrue         []string          `json:"onTrue,omitempty" yaml:"onTrue,omitempty"`
	OnFalse        []string          `json:"onFalse,omitempty" yaml:"onFalse,omitempty"`
	Workflow       *WorkflowConfig   `json:"workflow,omitempty" yaml:"workflow,omitempty"`
	// Disabled switches the task off without removing it from the workflow. A
	// disabled `condition` settles as false without evaluating, so its onTrue
	// branch is skipped and `${id.result}` reads false; any other disabled
	// task is skipped. See docs/services/workflow/tasks.md.
	Disabled bool `json:"disabled,omitempty" yaml:"disabled,omitempty"`
}

type WaitConfig struct {
	Type        string             `json:"type" yaml:"type"`                                   // "event", "aggregation" or "delay"
	Event       string             `json:"event,omitempty" yaml:"event,omitempty"`             // NATS subject to wait for
	Conditions  []ConditionConfig  `json:"conditions,omitempty" yaml:"conditions,omitempty"`   // Conditions to match
	Aggregation *AggregationConfig `json:"aggregation,omitempty" yaml:"aggregation,omitempty"` // Aggregation settings
	Timeout     *Duration          `json:"timeout,omitempty" yaml:"timeout,omitempty"`         // Wait timeout
	OnTimeout   string             `json:"onTimeout,omitempty" yaml:"onTimeout,omitempty"`     // "continue" or "fail"
	// DurationMs is how long a "delay" wait pauses the run. Milliseconds rather
	// than a Duration so the value a creator types in the editor is the value
	// stored, with no unit parsing between them.
	DurationMs int64 `json:"durationMs,omitempty" yaml:"durationMs,omitempty"`
}

type WorkflowConfig struct {
	WorkflowID          string         `json:"workflowId" yaml:"workflowId"`                   // ID of the workflow to trigger
	WaitUntilCompletion bool           `json:"waitUntilCompletion" yaml:"waitUntilCompletion"` // Whether to wait for completion
	Event               string         `json:"event,omitempty" yaml:"event,omitempty"`         // NATS subject to publish to trigger the workflow
	EventData           map[string]any `json:"eventData,omitempty" yaml:"eventData,omitempty"` // Data to pass to the workflow
	Timeout             *Duration      `json:"timeout,omitempty" yaml:"timeout,omitempty"`     // Timeout when waiting for completion
}

type AggregationConfig struct {
	Strategy   string    `json:"strategy" yaml:"strategy"`     // "count", "sum", "threshold"
	Field      string    `json:"field,omitempty" yaml:"field"` // Field for sum strategy
	Threshold  float64   `json:"threshold" yaml:"threshold"`   // Threshold value
	TimeWindow *Duration `json:"timeWindow,omitempty" yaml:"timeWindow,omitempty"`
}

type Duration struct {
	time.Duration
}

func (d *Duration) UnmarshalJSON(b []byte) error {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	switch value := v.(type) {
	case float64:
		d.Duration = time.Duration(value)
		return nil
	case string:
		var err error
		d.Duration, err = time.ParseDuration(value)
		return err
	default:
		return fmt.Errorf("invalid duration")
	}
}

func (d *Duration) UnmarshalYAML(unmarshal func(any) error) error {
	var v string
	if err := unmarshal(&v); err != nil {
		return err
	}
	var err error
	d.Duration, err = time.ParseDuration(v)
	return err
}

type WorkflowOptions struct {
	Timeout       *Duration `json:"timeout,omitempty" yaml:"timeout,omitempty"`
	MaxConcurrent int       `json:"maxConcurrent,omitempty" yaml:"maxConcurrent,omitempty"`
}

type Event struct {
	ID     string    `json:"id"`
	Type   string    `json:"type"`
	Source string    `json:"source"`
	Time   time.Time `json:"time"`
	// OccurredAt is the CloudEvents extension attribute for when the event
	// happened at its source; Time is when it was published. Nil on an event
	// from a publisher that does not stamp it, which reads as Time.
	OccurredAt *time.Time `json:"occurredAt,omitempty"`
	// Platform is the CloudEvents extension attribute naming where the
	// event came from ("twitch", ...). Event types are platform-agnostic,
	// so this is how a workflow subscribed to `follow.received` narrows to
	// one platform. Empty for events with no originating platform (module
	// lifecycle, db outbox, scheduler).
	Platform string `json:"platform,omitempty"`
	// Origin and Simulated are the CloudEvents extension attributes saying who
	// produced the event and whether it was a simulation. Every path by which a
	// run causes an event copies Simulated onto it (see IsSimulated), so what a
	// test sets off is never taken for something that happened on stream.
	Origin    string `json:"origin,omitempty"`
	Simulated bool   `json:"simulated,omitempty"`
	// SessionID is the CloudEvents extension attribute naming the stream
	// session the event happened during. Stamped by the publisher, so a
	// workflow can scope to one broadcast without asking a resolver.
	//
	// Not a stable key: a session can be split or merged after the fact, so a
	// reader aggregating over it resolves to a canonical session rather than
	// grouping on this directly. Empty when the publishing process did not
	// know a session. See docs/services/db/stream-sessions.md.
	SessionID string `json:"sessionId,omitempty"`
	// TriggerID is the CloudEvents extension attribute correlating this event
	// with whoever asked for it. A caller that wants to know what its event
	// caused mints one before publishing and waits on it; the engine copies it
	// onto the run lifecycle events it emits, which is the only thing joining
	// an asynchronous outcome back to the request that started it.
	//
	// Empty for events nobody is waiting on, which is nearly all of them.
	TriggerID string `json:"triggerId,omitempty"`
	// TriggeredBy names what caused the event ("dashboard", "twitch", ...).
	// Distinct from Source, which names the service that published it: the api
	// publishes on behalf of several different origins.
	TriggeredBy string `json:"triggeredBy,omitempty"`
	// WorkflowChain is the CloudEvents extension attribute naming the workflow
	// runs that led to this event, oldest first, as comma-separated workflow
	// ids. Every path by which a run causes an event -- a published event, a
	// module function's announced events, a sub-workflow -- stamps it with the
	// run's own chain plus the run's workflow, which is what lets the engine
	// see a loop it would otherwise run forever. A string because CloudEvents
	// extension values are scalars.
	//
	// Empty for an event nothing in a workflow caused: a platform event, a
	// dashboard request, a background task.
	WorkflowChain string `json:"workflowChain,omitempty"`
	// TraceParent and TraceState are the CloudEvents Distributed Tracing
	// extension attributes: the W3C trace context of whatever published the
	// event. The engine reads and sets them; module code never sees them.
	TraceParent string `json:"traceparent,omitempty"`
	TraceState  string `json:"tracestate,omitempty"`
	// DryRun is the CloudEvents extension attribute marking an event a dry
	// run caused: its `workflow.run.*` lifecycle. A workflow the event
	// triggers runs as a dry run too, so a dry run cannot set off a real
	// run of a workflow listening for it. The attribute only ever removes
	// side effects, so it needs no trust in whoever set it.
	DryRun  bool           `json:"dryRun,omitempty"`
	Data    map[string]any `json:"data"`
	Subject string         `json:"subject,omitempty"`
}

// Chain is WorkflowChain as a list, oldest first.
func (e *Event) Chain() []string {
	if e == nil || e.WorkflowChain == "" {
		return nil
	}
	return strings.Split(e.WorkflowChain, ",")
}

// ChainThrough is the WorkflowChain for an event a run of `workflowID`
// causes while handling this one. Safe on a nil event, which a run started
// with no trigger event has.
func (e *Event) ChainThrough(workflowID string) string {
	if workflowID == "" || strings.Contains(workflowID, ",") {
		panic(fmt.Sprintf("workflow id %q cannot be a chain link", workflowID))
	}
	if e == nil || e.WorkflowChain == "" {
		return workflowID
	}
	return e.WorkflowChain + "," + workflowID
}

// IsSimulated says whether what a run causes while handling this event is part
// of a simulation. Safe on a nil event, which a run started with no trigger
// event has.
func (e *Event) IsSimulated() bool {
	return e != nil && e.Simulated
}

// TriggerFields is the `${trigger.*}` view of an event, shared by trigger
// conditions and step expression resolution so the two cannot drift.
func (e *Event) TriggerFields() map[string]any {
	return map[string]any{
		"id":          e.ID,
		"type":        e.Type,
		"source":      e.Source,
		"time":        e.Time,
		"platform":    e.Platform,
		"sessionId":   e.SessionID,
		"triggerId":   e.TriggerID,
		"triggeredBy": e.TriggeredBy,
		"data":        e.Data,
	}
}

type TaskStatus string

const (
	TaskStatusPending TaskStatus = "pending"
	TaskStatusRunning TaskStatus = "running"
	TaskStatusWaiting TaskStatus = "waiting"
	TaskStatusSuccess TaskStatus = "success"
	TaskStatusFailed  TaskStatus = "failed"
	TaskStatusSkipped TaskStatus = "skipped"
	// TaskStatusCancelled marks a task the run was cancelled during: a wait
	// that was pending, or an action whose result the engine stopped waiting
	// for. An abandoned action is not undone; whatever it already did stands.
	TaskStatusCancelled TaskStatus = "cancelled"
)

type TaskResult struct {
	Status  TaskStatus     `json:"status"`
	Data    map[string]any `json:"data,omitempty"`
	Exports map[string]any `json:"exports,omitempty"`
	Error   string         `json:"error,omitempty"`
}

type ExecutionStatus string

const (
	ExecutionStatusRunning   ExecutionStatus = "running"
	ExecutionStatusWaiting   ExecutionStatus = "waiting"
	ExecutionStatusCompleted ExecutionStatus = "completed"
	ExecutionStatusFailed    ExecutionStatus = "failed"
	ExecutionStatusCancelled ExecutionStatus = "cancelled"
)

type WorkflowExecution struct {
	ID           string
	WorkflowID   string
	Status       ExecutionStatus
	TriggerEvent *Event
	StartedAt    time.Time
	CompletedAt  *time.Time
	Tasks        map[string]*TaskExecution
	Variables    map[string]any
	Error        string
	// DryRun marks a run whose side-effecting actions record what they would
	// do instead of doing it, and whose waits complete at once. Set only by
	// the engine, from a manual run request; a sub-workflow inherits it.
	DryRun bool
	// Ephemeral marks a run of a task list that has no workflow row behind it.
	// Such a run is not recorded and announces no lifecycle: both are keyed by
	// workflow id, and there is no workflow here to attribute them to.
	Ephemeral bool
}

type TaskExecution struct {
	TaskID        string
	Status        TaskStatus
	StartedAt     time.Time
	CompletedAt   *time.Time
	Result        *TaskResult
	Error         string
	WaitState     *WaitState
	WorkflowState *WorkflowState
}

type WaitState struct {
	Event          string            `json:"event"`
	Conditions     []ConditionConfig `json:"conditions,omitempty"`
	Timeout        time.Time         `json:"timeout"`
	OnTimeout      string            `json:"onTimeout"`
	Aggregation    *AggregationState `json:"aggregation,omitempty"`
	ReceivedEvents []*Event          `json:"receivedEvents,omitempty"`
	Satisfied      bool              `json:"satisfied"`
	TimedOut       bool              `json:"timedOut"`
}

type AggregationState struct {
	Strategy    string    `json:"strategy"`
	Field       string    `json:"field,omitempty"`
	Count       int       `json:"count"`
	Sum         float64   `json:"sum"`
	Threshold   float64   `json:"threshold"`
	WindowStart time.Time `json:"windowStart"`
	WindowEnd   time.Time `json:"windowEnd"`
}

type WorkflowState struct {
	SubWorkflowID       string         `json:"subWorkflowId"`         // ID of the sub-workflow to execute
	ExecutionID         string         `json:"executionId,omitempty"` // Execution ID of the triggered sub-workflow
	WaitUntilCompletion bool           `json:"waitUntilCompletion"`   // Whether waiting for completion
	Timeout             time.Time      `json:"timeout"`               // Timeout for waiting
	Completed           bool           `json:"completed"`             // Whether the sub-workflow has completed
	Result              map[string]any `json:"result,omitempty"`      // Result from the sub-workflow (variables)
}
