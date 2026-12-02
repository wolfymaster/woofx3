package monitor

import (
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/wolfymaster/woofx3/common/messages"
)

// encodeHeartbeat builds the message a service publishes on the heartbeat
// subject. It refuses to return a message that does not fit the contract.
func encodeHeartbeat(appName string, ready bool, now time.Time) ([]byte, error) {
	event := messages.HeartbeatEvent{
		Specversion: messages.EventSpecVersion100,
		ID:          messages.EventId(uuid.NewString()),
		Type:        messages.HeartbeatEventTypeServiceHeartbeatReported,
		Source:      messages.EventSource(appName),
		Subject:     messages.HeartbeatEventSubjectServiceHeartbeatReported,
		Time:        messages.EventTime(now.UTC().Format(time.RFC3339Nano)),
		Data: messages.HeartbeatData{
			Application: messages.EntityId(appName),
			Ready:       ready,
		},
	}
	if err := event.Validate(); err != nil {
		return nil, fmt.Errorf("heartbeat for %q does not fit its contract: %w", appName, err)
	}
	return event.MarshalJSON()
}

// decodeHeartbeat reads a message from the heartbeat subject. Anything that
// does not fit the contract is an error, never a heartbeat of some other shape.
func decodeHeartbeat(payload []byte) (messages.HeartbeatData, error) {
	var event messages.HeartbeatEvent
	if err := event.UnmarshalJSON(payload); err != nil {
		return messages.HeartbeatData{}, fmt.Errorf("decoding heartbeat: %w", err)
	}
	if err := event.Validate(); err != nil {
		return messages.HeartbeatData{}, fmt.Errorf("validating heartbeat: %w", err)
	}
	return event.Data, nil
}
