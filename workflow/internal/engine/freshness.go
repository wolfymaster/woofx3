package engine

import (
	"time"

	"github.com/wolfymaster/woofx3/common/eventrules"
	"github.com/wolfymaster/woofx3/workflow/internal/types"
)

// DefaultClockSkewThreshold is how far in the future an event's occurredAt may
// be before the engine says so. A publisher's clock a little ahead of the
// engine's is normal and counts as age 0; one far ahead means every event it
// sends is judged fresh for longer than it should be.
const DefaultClockSkewThreshold = 5 * time.Second

// isStale reports whether an event arrived too old for wf's trigger to act on.
// Age is judged once, here, when the event reaches the trigger: a run that
// then waits behind others is not re-judged. A trigger's MaxEventAge replaces
// the rules' default window.
//
// A kind the static catalog does not hold, such as a module's own event, is
// never judged: its origin is unknown to the engine.
func (e *Engine[TServices]) isStale(wf *types.WorkflowDefinition, event *types.Event) bool {
	override, err := types.ParseMaxEventAge(wf.Trigger.MaxEventAge)
	if err != nil {
		e.logger.Error("Trigger has an unusable maxEventAge; judging the event by the default window",
			"workflow", wf.ID,
			"error", err.Error())
		override = nil
	}
	if override != nil && override.Never {
		return false
	}
	occurredAt := event.Time
	if event.OccurredAt != nil {
		occurredAt = *event.OccurredAt
	}
	// The catalog holds names in the bus spelling of this release.
	envelope := eventrules.Envelope{Type: eventrules.BusName(event.Type, eventrules.CurrentBusNames), Source: event.Source, Platform: event.Platform}
	if !occurredAt.IsZero() {
		envelope.Time = occurredAt.Format(time.RFC3339Nano)
	}
	facts, err := eventrules.Classify(e.catalog, envelope)
	if err != nil {
		e.logger.Error("Event cannot be judged for freshness; treating it as fresh",
			"event_type", event.Type,
			"event_id", event.ID,
			"error", err.Error())
		return false
	}
	now := e.now()
	e.noteClockSkew(event.Source, occurredAt, now)
	var limit *time.Duration
	if override != nil {
		limit = &override.Limit
	}
	if eventrules.IsFresh(facts, now, limit) {
		return false
	}
	e.logger.Debug("Dropped a stale event for a workflow",
		"workflow", wf.ID,
		"event_type", event.Type,
		"event_id", event.ID,
		"age", now.Sub(occurredAt).String())
	return true
}

// triggerMaxEventAge is the maxEventAge text of a workflow's trigger, empty
// when it has none or the workflow is no longer registered.
func (e *Engine[TServices]) triggerMaxEventAge(workflowID string) string {
	wf, err := e.workflowRegistry.Get(workflowID)
	if err != nil || wf.Trigger == nil {
		return ""
	}
	return wf.Trigger.MaxEventAge
}

// noteClockSkew warns, once per source, that a source stamps events further
// ahead of the engine's clock than the threshold.
func (e *Engine[TServices]) noteClockSkew(source string, occurredAt, now time.Time) {
	if occurredAt.Sub(now) <= e.clockSkewThreshold {
		return
	}
	e.skewMu.Lock()
	_, warned := e.skewWarned[source]
	e.skewWarned[source] = struct{}{}
	e.skewMu.Unlock()
	if warned {
		return
	}
	e.logger.Warn("Event source stamps events ahead of the engine's clock",
		"source", source,
		"ahead", occurredAt.Sub(now).String(),
		"threshold", e.clockSkewThreshold.String())
}
