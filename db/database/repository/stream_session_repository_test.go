package repository

import (
	"testing"
	"time"
)

func TestStreamSessionNoSegmentIsNilNotAnError(t *testing.T) {
	db := openFactDb(t)
	sessions := NewStreamSessionRepository(db)
	now := time.Now().UTC()
	session, _, err := sessions.EnsureOpenSession(now)
	if err != nil {
		t.Fatalf("ensure session: %v", err)
	}

	tests := []struct {
		name  string
		setup func(t *testing.T)
		open  bool
		ended bool
	}{
		{"never live", func(t *testing.T) {}, false, false},
		{"live", func(t *testing.T) {
			if _, err := sessions.OpenSegment(session.ID, now); err != nil {
				t.Fatalf("open segment: %v", err)
			}
		}, true, false},
		{"went down", func(t *testing.T) {
			if _, err := sessions.CloseOpenSegment(now.Add(time.Minute)); err != nil {
				t.Fatalf("close segment: %v", err)
			}
		}, false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.setup(t)
			open, err := sessions.GetOpenSegment()
			if err != nil || (open != nil) != tc.open {
				t.Errorf("GetOpenSegment = %v, %v; want present=%v, no error", open, err, tc.open)
			}
			ended, err := sessions.LastEndedSegment(session.ID)
			if err != nil || (ended != nil) != tc.ended {
				t.Errorf("LastEndedSegment = %v, %v; want present=%v, no error", ended, err, tc.ended)
			}
		})
	}
}
