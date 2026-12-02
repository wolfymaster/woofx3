package workflow

import (
	"context"
	"fmt"

	"github.com/wolfymaster/woofx3/common/eventrules"
)

// PublishEventAction is the publish_event step: it publishes the step's
// payload under the event type the workflow names, which may be an
// expression over the trigger's data. A reserved type is refused at run
// time as well as at registration, since an expression can produce one.
type PublishEventAction struct {
	bus       Bus
	eventType string
}

func NewPublishEventAction(bus Bus, eventType string) *PublishEventAction {
	return &PublishEventAction{bus: bus, eventType: eventType}
}

func (a *PublishEventAction) Execute(ctx context.Context, in ActionInput) error {
	eventType, err := in.Expr.EvalString(a.eventType)
	if err != nil {
		return fmt.Errorf("evaluate event type: %w", err)
	}
	if eventType == "" {
		return fmt.Errorf("publish_event: event type is empty")
	}
	if err := eventrules.MayPublish(eventrules.PublisherWorkflow, eventType); err != nil {
		return fmt.Errorf("publish_event: %q: %w", eventType, err)
	}
	if err := a.bus.Publish(ctx, eventType, in.Payload); err != nil {
		return fmt.Errorf("publish %s: %w", eventType, err)
	}
	return nil
}
