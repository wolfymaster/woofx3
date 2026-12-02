package tasks

import (
	"fmt"
	"time"

	"github.com/wolfymaster/woofx3/common/eventrules"
	"github.com/wolfymaster/woofx3/workflow/internal/expression"
	"github.com/wolfymaster/woofx3/workflow/internal/types"
)

const (
	WaitTypeEvent       = "event"
	WaitTypeAggregation = "aggregation"
	WaitTypeDelay       = "delay"

	OnTimeoutContinue = "continue"
	OnTimeoutFail     = "fail"

	AggregateCount     = "count"
	AggregateSum       = "sum"
	AggregateThreshold = "threshold"

	// MinWaitTimeout is the shortest timeout an event wait accepts. A number in
	// a definition's timeout is read as nanoseconds, so `30000` meant as thirty
	// seconds is 30µs; refusing anything under a second turns that mistake into
	// an error instead of a wait that can never be met. Mirrored by
	// WAIT_TIMEOUT_MIN_MS in shared/clients/typescript/api/workflow-definition.ts.
	MinWaitTimeout = time.Second

	// MinDelayMs and MaxDelayMs bound a delay wait. A paused run holds its
	// state in memory until it resumes, so a delay longer than a day is more
	// likely a unit mistake than an intent, and it would be lost to a restart
	// anyway. Mirrored by WAIT_DELAY_MIN_MS / WAIT_DELAY_MAX_MS in
	// shared/clients/typescript/api/workflow-definition.ts.
	MinDelayMs int64 = 1
	MaxDelayMs int64 = 24 * 60 * 60 * 1000
)

// ValidateWaitConfig rejects a wait that could never behave as written, so a
// broken definition is refused when it is registered rather than discovered
// by a run that hangs or ends in a way nobody asked for.
//
// An empty type is read as "event": definitions written before the type was
// checked left it out, and the engine has always treated them as event waits.
// Empty values (an empty event, no conditions, a zero timeout or durationMs)
// count as absent, so a field an editor cleared rather than removed is not
// refused.
func ValidateWaitConfig(cfg *types.WaitConfig) error {
	if cfg == nil {
		return fmt.Errorf("wait task requires a wait config")
	}

	switch cfg.Type {
	case WaitTypeDelay:
		return validateDelayConfig(cfg)
	case "", WaitTypeEvent, WaitTypeAggregation:
	default:
		return fmt.Errorf("unknown wait type %q (expected %q, %q or %q)", cfg.Type, WaitTypeEvent, WaitTypeAggregation, WaitTypeDelay)
	}

	if cfg.Event == "" {
		return fmt.Errorf("%s wait requires an event", waitTypeName(cfg))
	}
	if cfg.Type == WaitTypeAggregation && cfg.Aggregation == nil {
		return fmt.Errorf("aggregation wait requires an aggregation config")
	}
	if cfg.Aggregation != nil {
		switch cfg.Aggregation.Strategy {
		case AggregateCount, AggregateSum, AggregateThreshold:
		default:
			return fmt.Errorf("unknown aggregation strategy %q (expected %q, %q or %q)", cfg.Aggregation.Strategy, AggregateCount, AggregateSum, AggregateThreshold)
		}
	}
	if cfg.DurationMs != 0 {
		return fmt.Errorf("durationMs only applies to a delay wait")
	}
	if HasTimeout(cfg) && cfg.Timeout.Duration < MinWaitTimeout {
		return fmt.Errorf("wait timeout must be at least %s, got %s", MinWaitTimeout, cfg.Timeout.Duration)
	}
	switch cfg.OnTimeout {
	case "", OnTimeoutContinue, OnTimeoutFail:
	default:
		return fmt.Errorf("unknown onTimeout %q (expected %q or %q)", cfg.OnTimeout, OnTimeoutContinue, OnTimeoutFail)
	}
	return nil
}

// validateDelayConfig refuses event fields on a delay: a delay always ends by
// resuming the run, so a timeout or event on it would be silently ignored and
// the creator left believing it does something.
func validateDelayConfig(cfg *types.WaitConfig) error {
	if cfg.DurationMs < MinDelayMs || cfg.DurationMs > MaxDelayMs {
		return fmt.Errorf("delay durationMs must be between %d and %d, got %d", MinDelayMs, MaxDelayMs, cfg.DurationMs)
	}
	if cfg.Event != "" || len(cfg.Conditions) > 0 || cfg.Aggregation != nil {
		return fmt.Errorf("delay wait does not take an event, conditions or aggregation")
	}
	if HasTimeout(cfg) || cfg.OnTimeout != "" {
		return fmt.Errorf("delay wait does not take a timeout or onTimeout")
	}
	return nil
}

func waitTypeName(cfg *types.WaitConfig) string {
	if cfg.Type == "" {
		return WaitTypeEvent
	}
	return cfg.Type
}

// HasTimeout reports whether an event wait names a timeout. Without one the
// wait lasts until its event arrives, however long that takes: definitions
// saved before timeouts were enforced rely on that, e.g. a run started by
// stream.online that waits for stream.offline.
func HasTimeout(cfg *types.WaitConfig) bool {
	return cfg != nil && cfg.Timeout != nil && cfg.Timeout.Duration != 0
}

// IsDelay reports whether a wait resumes after a fixed time rather than on an
// event.
func IsDelay(cfg *types.WaitConfig) bool {
	return cfg != nil && cfg.Type == WaitTypeDelay
}

type WaitTask struct {
	config *types.WaitConfig
}

func NewWaitTask() TaskFactory {
	return func(_ *types.TaskDefinition, _ map[string]any) (Task, error) {
		return &WaitTask{}, nil
	}
}

func (t *WaitTask) Type() types.TaskType {
	return types.TaskTypeWait
}

func (t *WaitTask) Execute(ctx *TaskContext) (*types.TaskResult, error) {
	return &types.TaskResult{
		Status: types.TaskStatusWaiting,
		Data: map[string]any{
			"waiting": true,
		},
	}, nil
}

func (t *WaitTask) InitWaitState(taskDef *types.TaskDefinition, execution *types.WorkflowExecution) *types.WaitState {
	waitConfig := taskDef.Wait
	if waitConfig == nil {
		return nil
	}

	if IsDelay(waitConfig) {
		return &types.WaitState{
			Timeout:        time.Now().Add(time.Duration(waitConfig.DurationMs) * time.Millisecond),
			ReceivedEvents: make([]*types.Event, 0),
		}
	}

	// The zero time means no deadline: the engine arms no timer for it.
	var timeout time.Time
	if HasTimeout(waitConfig) {
		timeout = time.Now().Add(waitConfig.Timeout.Duration)
	}

	onTimeout := OnTimeoutFail
	if waitConfig.OnTimeout != "" {
		onTimeout = waitConfig.OnTimeout
	}

	state := &types.WaitState{
		Event:          waitConfig.Event,
		Conditions:     waitConfig.Conditions,
		Timeout:        timeout,
		OnTimeout:      onTimeout,
		ReceivedEvents: make([]*types.Event, 0),
		Satisfied:      false,
	}

	if waitConfig.Aggregation != nil {
		windowEnd := timeout
		if waitConfig.Aggregation.TimeWindow != nil && waitConfig.Aggregation.TimeWindow.Duration > 0 {
			windowEnd = time.Now().Add(waitConfig.Aggregation.TimeWindow.Duration)
		}

		state.Aggregation = &types.AggregationState{
			Strategy:    waitConfig.Aggregation.Strategy,
			Field:       waitConfig.Aggregation.Field,
			Count:       0,
			Sum:         0,
			Threshold:   waitConfig.Aggregation.Threshold,
			WindowStart: time.Now(),
			WindowEnd:   windowEnd,
		}
	}

	return state
}

func (t *WaitTask) ProcessEvent(event *types.Event, waitState *types.WaitState, resolver *expression.Resolver) (bool, error) {
	if eventrules.CanonicalName(event.Type) != eventrules.CanonicalName(waitState.Event) {
		return false, nil
	}

	if !t.matchesConditions(event, waitState.Conditions, resolver) {
		return false, nil
	}

	if waitState.Aggregation == nil {
		waitState.ReceivedEvents = append(waitState.ReceivedEvents, event)
		waitState.Satisfied = true
		return true, nil
	}

	return t.processAggregation(event, waitState)
}

func (t *WaitTask) matchesConditions(event *types.Event, conditions []types.ConditionConfig, resolver *expression.Resolver) bool {
	if len(conditions) == 0 {
		return true
	}

	eventResolver := expression.NewResolver()
	eventResolver.AddSource("event", map[string]any{
		"id":     event.ID,
		"type":   event.Type,
		"source": event.Source,
		"time":   event.Time,
		"data":   event.Data,
	})

	for _, cond := range conditions {
		exprCond := &expression.Condition{
			Field:    cond.Field,
			Operator: cond.Operator,
			Value:    cond.Value,
		}

		matched, err := expression.Evaluate(exprCond, eventResolver)
		if err != nil || !matched {
			return false
		}
	}

	return true
}

func (t *WaitTask) processAggregation(event *types.Event, waitState *types.WaitState) (bool, error) {
	agg := waitState.Aggregation

	if !agg.WindowEnd.IsZero() && time.Now().After(agg.WindowEnd) {
		return false, nil
	}

	// Every strategy keeps both count and sum current, since a wait exports
	// both whatever decides it. Only sum and threshold are decided by a number,
	// so only they refuse an event without one, which then adds to neither and
	// is not received: it is not in the wait's events, and never becomes its
	// lastEvent or data. Count still counts it and adds nothing to the sum.
	value, err := t.extractNumericValue(event, waitState)
	if err != nil && (agg.Strategy == AggregateSum || agg.Strategy == AggregateThreshold) {
		return false, err
	}
	waitState.ReceivedEvents = append(waitState.ReceivedEvents, event)
	agg.Count++
	if err == nil {
		agg.Sum += value
	}

	switch agg.Strategy {
	case AggregateCount:
		if float64(agg.Count) >= agg.Threshold {
			waitState.Satisfied = true
			return true, nil
		}

	case AggregateSum:
		if agg.Sum >= agg.Threshold {
			waitState.Satisfied = true
			return true, nil
		}

	case AggregateThreshold:
		if value >= agg.Threshold {
			waitState.Satisfied = true
			return true, nil
		}
	}

	return false, nil
}

// The number this event contributes to the aggregate, read from the configured
// `field` — a dot path rooted at the event, as in `data.amount`.
//
// With no field configured the conventional payload keys are tried, so a sum
// over events that carry an obvious amount keeps working without one. What is
// deliberately not kept is a fallback to 1 for an unreadable value: a `sum`
// that cannot find its number is a misconfigured workflow, and counting 1 per
// event silently turns it into a `count` that looks like it is working.
func (t *WaitTask) extractNumericValue(event *types.Event, waitState *types.WaitState) (float64, error) {
	agg := waitState.Aggregation
	if agg == nil {
		return 0, fmt.Errorf("no aggregation config")
	}

	if agg.Field != "" {
		value, err := expression.ResolvePath(map[string]any{"data": event.Data}, agg.Field)
		if err != nil {
			return 0, fmt.Errorf("aggregation field %q not found on %q event", agg.Field, event.Type)
		}
		return toFloat64(value)
	}

	for _, key := range []string{"amount", "value"} {
		if value, ok := event.Data[key]; ok {
			return toFloat64(value)
		}
	}

	return 0, fmt.Errorf(
		"aggregation strategy %q needs a `field`: %q event carries no `amount` or `value`",
		agg.Strategy, event.Type,
	)
}

func toFloat64(v any) (float64, error) {
	switch val := v.(type) {
	case int:
		return float64(val), nil
	case int32:
		return float64(val), nil
	case int64:
		return float64(val), nil
	case float32:
		return float64(val), nil
	case float64:
		return val, nil
	default:
		return 0, fmt.Errorf("cannot convert %T to float64", v)
	}
}

// Expire settles a wait whose deadline has passed. A delay is satisfied by
// reaching it; any other wait has timed out and its onTimeout decides the rest.
func (t *WaitTask) Expire(waitConfig *types.WaitConfig, waitState *types.WaitState) {
	if IsDelay(waitConfig) {
		waitState.Satisfied = true
		return
	}
	waitState.TimedOut = true
}

func (t *WaitTask) GetExports(waitState *types.WaitState) map[string]any {
	exports := map[string]any{
		"satisfied": waitState.Satisfied,
		"timedOut":  waitState.TimedOut,
		"events":    waitState.ReceivedEvents,
	}

	if waitState.Aggregation != nil {
		exports["count"] = waitState.Aggregation.Count
		exports["sum"] = waitState.Aggregation.Sum
	}

	if len(waitState.ReceivedEvents) > 0 {
		lastEvent := waitState.ReceivedEvents[len(waitState.ReceivedEvents)-1]
		exports["lastEvent"] = lastEvent
		exports["data"] = lastEvent.Data
	} else {
		exports["data"] = expression.OpenRecord{}
	}

	return exports
}

// RestoreWaitExports returns a wait's recorded exports as a run reads them.
// A wait that ended without an event exports an empty, open `data`, so a later
// `${wait.data.x}` reads as empty rather than failing; recording it as JSON
// keeps the emptiness but not the openness, which this puts back.
func RestoreWaitExports(recorded map[string]any) map[string]any {
	if _, hasEvent := recorded["lastEvent"]; hasEvent {
		return recorded
	}
	restored := make(map[string]any, len(recorded)+1)
	for key, value := range recorded {
		restored[key] = value
	}
	restored["data"] = expression.OpenRecord{}
	return restored
}
