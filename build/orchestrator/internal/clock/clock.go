// Package clock is the orchestrator's time source, injected so that tests run
// its polling loops and timestamps on a fake one.
package clock

import (
	"context"
	"time"
)

// Clock is the time source of the supervisor's polling, so tests can run its
// loops without waiting on the wall clock.
type Clock interface {
	Now() time.Time
	// Sleep waits for d, or until ctx is done, and returns ctx's error in
	// that case.
	Sleep(ctx context.Context, d time.Duration) error
}

// System is the wall clock.
type System struct{}

func (System) Now() time.Time { return time.Now() }

func (System) Sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
