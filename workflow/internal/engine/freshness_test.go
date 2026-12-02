package engine

import (
	"sync"
	"testing"
	"time"

	"github.com/wolfymaster/woofx3/workflow/internal/tasks"
	"github.com/wolfymaster/woofx3/workflow/internal/types"
)

// freshnessNow is the engine's clock in these tests.
var freshnessNow = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

type freshnessHarness struct {
	engine *Engine[execSvcs]
	mu     sync.Mutex
	runs   int
}

func newFreshnessHarness(t *testing.T, eventType, maxEventAge string) *freshnessHarness {
	t.Helper()
	h := &freshnessHarness{engine: newExecEngine(t)}
	h.engine.now = func() time.Time { return freshnessNow }
	if err := h.engine.RegisterAction("count", func(tasks.ActionContext[execSvcs], map[string]any) (map[string]any, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.runs++
		return map[string]any{}, nil
	}); err != nil {
		t.Fatalf("RegisterAction: %v", err)
	}
	t.Cleanup(func() { _ = h.engine.Stop() })
	if err := h.engine.RegisterWorkflow(&types.WorkflowDefinition{
		ID:      "wf",
		Name:    "wf",
		Trigger: &types.TriggerConfig{Type: "event", Event: eventType, MaxEventAge: maxEventAge},
		Tasks:   []types.TaskDefinition{{ID: "s", Type: types.TaskTypeAction, Action: "count", Parameters: map[string]any{}}},
	}); err != nil {
		t.Fatalf("RegisterWorkflow: %v", err)
	}
	return h
}

// started waits for the engine to finish its runs and returns how many ran.
func (h *freshnessHarness) started(t *testing.T) int {
	t.Helper()
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.runs
}

func TestHandleEventDropsEventsOlderThanTheWindow(t *testing.T) {
	ago := func(d time.Duration) *time.Time {
		at := freshnessNow.Add(-d)
		return &at
	}
	tests := []struct {
		name        string
		maxEventAge string
		eventType   string
		occurredAt  *time.Time
		time        time.Time
		wantRuns    int
	}{
		{name: "fresh event runs", occurredAt: ago(10 * time.Second), wantRuns: 1},
		{name: "exactly at the limit runs", occurredAt: ago(time.Minute), wantRuns: 1},
		{name: "just over the limit is dropped", occurredAt: ago(time.Minute + time.Millisecond), wantRuns: 0},
		{name: "future occurredAt counts as age zero", occurredAt: ago(-time.Hour), wantRuns: 1},
		{name: "override accepts an older event", maxEventAge: "PT10M", occurredAt: ago(5 * time.Minute), wantRuns: 1},
		{name: "override still refuses beyond itself", maxEventAge: "PT10M", occurredAt: ago(11 * time.Minute), wantRuns: 0},
		{name: "never accepts any age", maxEventAge: "never", occurredAt: ago(1000 * time.Hour), wantRuns: 1},
		{name: "no occurredAt falls back to time", time: freshnessNow.Add(-time.Hour), wantRuns: 0},
		{name: "no timestamps at all is fresh", wantRuns: 1},
		{name: "a type outside the catalog is never judged", eventType: "thing.happened", occurredAt: ago(time.Hour), wantRuns: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			eventType := "channel.cheer"
			if tc.eventType != "" {
				eventType = tc.eventType
			}
			h := newFreshnessHarness(t, eventType, tc.maxEventAge)
			event := &types.Event{ID: "e1", Type: eventType, Source: "twitch", Platform: "twitch", Time: tc.time, OccurredAt: tc.occurredAt}
			if err := h.engine.HandleEvent(event); err != nil {
				t.Fatalf("HandleEvent: %v", err)
			}
			if got := h.started(t); got != tc.wantRuns {
				t.Errorf("runs = %d; want %d", got, tc.wantRuns)
			}
		})
	}
}

type warnCounter struct {
	quietLogger
	warns int
}

func (w *warnCounter) Warn(string, ...any) { w.warns++ }

func TestClockSkewIsReportedOncePerSource(t *testing.T) {
	logger := &warnCounter{}
	engine := New[execSvcs](logger)
	ahead := freshnessNow.Add(DefaultClockSkewThreshold + time.Second)
	within := freshnessNow.Add(DefaultClockSkewThreshold)

	engine.noteClockSkew("twitch", within, freshnessNow)
	engine.noteClockSkew("twitch", ahead, freshnessNow)
	engine.noteClockSkew("twitch", ahead, freshnessNow)
	engine.noteClockSkew("kick", ahead, freshnessNow)

	if logger.warns != 2 {
		t.Errorf("warnings = %d; want one for each of two skewed sources", logger.warns)
	}
}

// A stale event is dropped whichever spelling of its name arrives, and a
// trigger stored in the other spelling still sees a fresh one.
func TestHandleEventJudgesFreshnessInEitherSpelling(t *testing.T) {
	for _, stored := range []string{"channel.cheer", "bits.cheered"} {
		for _, arrives := range []string{"channel.cheer", "bits.cheered"} {
			for _, age := range []struct {
				name     string
				d        time.Duration
				wantRuns int
			}{{"fresh", time.Second, 1}, {"stale", time.Hour, 0}} {
				t.Run(stored+"<-"+arrives+"/"+age.name, func(t *testing.T) {
					h := newFreshnessHarness(t, stored, "")
					at := freshnessNow.Add(-age.d)
					event := &types.Event{ID: "e1", Type: arrives, Source: "twitch", Platform: "twitch", OccurredAt: &at}
					if err := h.engine.HandleEvent(event); err != nil {
						t.Fatalf("HandleEvent: %v", err)
					}
					if got := h.started(t); got != age.wantRuns {
						t.Errorf("runs = %d; want %d", got, age.wantRuns)
					}
				})
			}
		}
	}
}
