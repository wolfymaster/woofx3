package main

import (
	"encoding/json"
	"fmt"

	"github.com/wolfymaster/woofx3/common/cloudevents"
	"github.com/wolfymaster/woofx3/common/eventrules"
	"github.com/wolfymaster/woofx3/common/messages"
)

// wireMessage is what ogen generates for every schema of a message contract.
type wireMessage interface {
	json.Unmarshaler
	Validate() error
}

// checkWire decodes raw into T, which refuses a field the contract does not
// list, and validates the result against the contract's bounds. The contracts
// name event types canonically, and a caller that has not moved to them still
// sends the legacy spelling, so the type is read in its canonical spelling.
func checkWire[T any, P interface {
	*T
	wireMessage
}](raw []byte) error {
	var message T
	if err := P(&message).UnmarshalJSON(withCanonicalType(raw)); err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	if err := P(&message).Validate(); err != nil {
		return fmt.Errorf("validate: %w", err)
	}
	return nil
}

// withCanonicalType is raw with its CloudEvent `type` spelled canonically. Raw
// that is not a JSON object with a string type is returned as it is, for the
// contract to refuse.
func withCanonicalType(raw []byte) []byte {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return raw
	}
	var eventType string
	if err := json.Unmarshal(envelope["type"], &eventType); err != nil {
		return raw
	}
	canonical := eventrules.CanonicalName(eventType)
	if canonical == eventType {
		return raw
	}
	spelled, err := json.Marshal(canonical)
	if err != nil {
		return raw
	}
	envelope["type"] = spelled
	rewritten, err := json.Marshal(envelope)
	if err != nil {
		return raw
	}
	return rewritten
}

// checkPublished validates an event the engine is about to publish against
// its contract in shared/contracts/workflow, or shared/contracts/stream for a
// chat command's event, so a producer that drifts fails
// where it publishes rather than in whoever reads the event. An event type
// with no contract passes: those are events a workflow's own actions emit.
//
// The lists below name events in the canonical spelling the subjects and
// contracts use; an event type is compared through it so either spelling
// finds its contract.
func checkPublished(eventType string, raw []byte) error {
	spelled := eventrules.CanonicalName(eventType)
	if isCommandEventType(spelled) {
		return checkWire[messages.ChatCommandEvent](raw)
	}
	switch cloudevents.Subject(spelled) {
	case cloudevents.SubjectWorkflowRunStarted:
		return checkWire[messages.WorkflowRunStartedEvent](raw)
	case cloudevents.SubjectWorkflowRunCompleted:
		return checkWire[messages.WorkflowRunCompletedEvent](raw)
	case cloudevents.SubjectWorkflowRunFailed:
		return checkWire[messages.WorkflowRunFailedEvent](raw)
	case cloudevents.SubjectWorkflowRunCancelled:
		return checkWire[messages.WorkflowRunCancelledEvent](raw)
	case cloudevents.SubjectWorkflowHealthReported:
		return checkWire[messages.WorkflowHealthSnapshotEvent](raw)
	case cloudevents.SubjectWorkflowHealthChanged:
		return checkWire[messages.WorkflowHealthChangedEvent](raw)
	default:
		return nil
	}
}
