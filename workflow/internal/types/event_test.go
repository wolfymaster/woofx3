package types

import (
	"encoding/json"
	"testing"
	"time"
)

func TestEventReadsOccurredAtInEitherSpelling(t *testing.T) {
	want := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, name := range []string{"occurredat", "occurredAt"} {
		t.Run(name, func(t *testing.T) {
			var event Event
			raw := `{"id":"e","type":"t","source":"s","time":"2026-01-02T03:04:06Z","` + name + `":"2026-01-02T03:04:05Z"}`
			if err := json.Unmarshal([]byte(raw), &event); err != nil {
				t.Fatal(err)
			}
			if event.OccurredAt == nil || !event.OccurredAt.Equal(want) {
				t.Fatalf("OccurredAt = %v, want %v", event.OccurredAt, want)
			}
		})
	}
}
