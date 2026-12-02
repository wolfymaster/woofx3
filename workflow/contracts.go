package main

import (
	"encoding/json"
	"fmt"
	"strings"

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
// list, and validates the result against the contract's bounds.
func checkWire[T any, P interface {
	*T
	wireMessage
}](raw []byte) error {
	var message T
	if err := P(&message).UnmarshalJSON(raw); err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	if err := P(&message).Validate(); err != nil {
		return fmt.Errorf("validate: %w", err)
	}
	return nil
}

// checkPublished validates an event the engine is about to publish against
// its contract in shared/contracts/workflow, or shared/contracts/stream for a
// chat command's event, so a producer that drifts fails
// where it publishes rather than in whoever reads the event. An event type
// with no contract passes: those are events a workflow's own actions emit.
//
// The lists below name events in the spelling the subjects and contracts use
// today; an event type is compared through its legacy spelling so either
// spelling finds its contract.
func checkPublished(eventType string, raw []byte) error {
	spelled := eventrules.LegacyName(eventType)
	if strings.HasPrefix(spelled, commandEventSubjectPrefix) {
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
	case cloudevents.SubjectWorkflowHealthSnapshot:
		return checkWire[messages.WorkflowHealthSnapshotEvent](raw)
	case cloudevents.SubjectWorkflowHealthChanged:
		return checkWire[messages.WorkflowHealthChangedEvent](raw)
	default:
		return nil
	}
}
