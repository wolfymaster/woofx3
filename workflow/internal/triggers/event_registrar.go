package triggers

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/wolfymaster/woofx3/common/eventrules"
	"github.com/wolfymaster/woofx3/workflow/internal/types"
)

// Subscription is the minimal surface we need from a NATS subscription handle.
type Subscription interface {
	Unsubscribe() error
}

// Subscriber is the minimal surface we need from the NATS client: given a subject
// and a handler (raw payload + concrete subject), return an unsubscribable handle.
// This keeps us decoupled from the natsclient package for testing.
type Subscriber interface {
	Subscribe(subject string, handler func(payload []byte, subject string)) (Subscription, error)
}

// EventHandler is what the registrar calls when a subscribed subject fires.
// It is the bridge into the engine (typically `app.handleTriggerEvent`).
type EventHandler func(payload []byte, subject string)

// Logger is the minimal surface EventTriggerRegistrar needs for recording
// subscribe/unsubscribe activity and non-fatal errors (e.g. failed Unsubscribe
// during an update). A nil logger is a no-op.
type Logger interface {
	Info(msg string, keysAndValues ...any)
	Warn(msg string, keysAndValues ...any)
	Error(msg string, keysAndValues ...any)
}

// EventTriggerRegistrar maintains one NATS subscription per distinct event subject,
// ref-counted by the set of workflow IDs that reference it. Safe for concurrent use.
//
// A trigger is stored in either spelling of an event name, and the bus carries
// the spelling of its era, so a trigger subscribes to the era's spelling of
// every name its pattern covers (see SubjectsFor).
type EventTriggerRegistrar struct {
	mu        sync.Mutex
	sub       Subscriber
	onEvent   EventHandler
	logger    Logger
	era       eventrules.BusNames
	subjects  map[string]*subjectEntry // subject -> entry
	workflows map[string][]string      // workflowID -> last-registered subjects
}

type subjectEntry struct {
	sub          Subscription
	refWorkflows map[string]struct{}
}

// NewEventTriggerRegistrar constructs the registrar. `onEvent` is invoked for every
// message received on any subscribed subject; it should forward into the engine's
// event-handling path (see `workflow/app.go:handleTriggerEvent`). `logger` may be
// nil; when non-nil it records non-fatal errors encountered during bookkeeping
// (e.g. failed Unsubscribe during an update).
func NewEventTriggerRegistrar(sub Subscriber, onEvent EventHandler, logger Logger, era eventrules.BusNames) *EventTriggerRegistrar {
	return &EventTriggerRegistrar{
		sub:       sub,
		onEvent:   onEvent,
		logger:    logger,
		era:       era,
		subjects:  make(map[string]*subjectEntry),
		workflows: make(map[string][]string),
	}
}

// SubjectsFor is the set of bus subjects that carry every event the pattern
// covers in the era: the era's spelling of each canonical name the pattern
// maps to. A subject another one in the set already covers is dropped, so a
// pattern such as channel.* subscribes once. Names the rules do not know, and
// patterns like ">" that may match them, are kept as written.
func SubjectsFor(pattern string, era eventrules.BusNames) []string {
	var subjects []string
	for _, canonical := range eventrules.CanonicalPattern(pattern) {
		subject := busSubject(canonical, era)
		if !slices.Contains(subjects, subject) {
			subjects = append(subjects, subject)
		}
	}
	return slices.DeleteFunc(subjects, func(subject string) bool {
		return slices.ContainsFunc(subjects, func(other string) bool {
			return other != subject && eventrules.Matches(other, subject)
		})
	})
}

// wildcardProbe stands in for a `*` token while a family pattern such as
// command.*.invoked is mapped to the era's spelling: the rules map a family
// member only when its parameter is a plain slug.
const wildcardProbe = "wildcardprobe"

// busSubject is the era's spelling of a canonical name or pattern. The rules
// library spells a name, not a pattern, so a pattern is mapped through a
// member of its family and its wildcard put back.
func busSubject(canonical string, era eventrules.BusNames) string {
	if !eventrules.IsPattern(canonical) {
		return eventrules.BusName(canonical, era)
	}
	if era == eventrules.BusNamesCanonical {
		return canonical
	}
	probe := strings.ReplaceAll(canonical, "*", wildcardProbe)
	mapped := eventrules.BusName(probe, era)
	if mapped == probe {
		return canonical
	}
	return strings.ReplaceAll(mapped, wildcardProbe, "*")
}

// MatchesEvent reports whether an event of the given type is one the stored
// trigger pattern covers, whichever spelling each side is in.
func MatchesEvent(pattern, eventType string) bool {
	if eventrules.Matches(pattern, eventType) {
		return true
	}
	canonical := eventrules.CanonicalName(eventType)
	if !eventrules.IsPattern(pattern) {
		return eventrules.CanonicalName(pattern) == canonical
	}
	return slices.ContainsFunc(eventrules.CanonicalPattern(pattern), func(covered string) bool {
		return eventrules.Matches(covered, canonical)
	})
}

func (r *EventTriggerRegistrar) Register(workflowID string, trigger *types.TriggerConfig) error {
	if trigger == nil {
		if r.logger != nil {
			r.logger.Warn("triggers: skipping register, trigger is nil", "workflow_id", workflowID)
		}
		return nil
	}
	if trigger.Type != types.TriggerTypeEvent {
		if r.logger != nil {
			r.logger.Warn("triggers: skipping register, trigger.type != \"event\"",
				"workflow_id", workflowID,
				"type", trigger.Type)
		}
		return nil
	}
	// Refused rather than skipped: a workflow on an event trigger with no
	// event can never fire, and the error is how its owner finds out.
	if trigger.Event == "" {
		return errors.New("event trigger names no event")
	}
	subjects := SubjectsFor(trigger.Event, r.era)
	r.mu.Lock()
	defer r.mu.Unlock()

	// If this workflow was previously registered under different subjects (updated
	// workflow case), release the old ones first. A failure to unsubscribe an
	// old subject must not abort the move; the caller's intent is to switch to the
	// new subjects, so we log and press on to keep the workflow registered somewhere.
	if prev, ok := r.workflows[workflowID]; ok {
		if slices.Equal(prev, subjects) {
			return nil
		}
		if err := r.releaseLocked(workflowID, prev); err != nil && r.logger != nil {
			r.logger.Error("triggers: release prior subjects failed; continuing with new registration",
				"workflow_id", workflowID,
				"prev_subjects", prev,
				"error", err)
		}
	}

	for i, subject := range subjects {
		if err := r.attachLocked(workflowID, subject); err != nil {
			// Undo the subjects already attached so a refused registration
			// leaves no subscription behind.
			if undoErr := r.releaseLocked(workflowID, subjects[:i]); undoErr != nil && r.logger != nil {
				r.logger.Error("triggers: undo of partial registration failed",
					"workflow_id", workflowID,
					"error", undoErr)
			}
			return fmt.Errorf("cannot subscribe to event %q: %w", subject, err)
		}
	}
	r.workflows[workflowID] = subjects
	return nil
}

// attachLocked adds the workflow to the subject's subscription, opening it
// first when no workflow holds it. Caller holds r.mu.
func (r *EventTriggerRegistrar) attachLocked(workflowID, subject string) error {
	entry, ok := r.subjects[subject]
	if !ok {
		sub, err := r.sub.Subscribe(subject, func(payload []byte, subject string) {
			if r.onEvent != nil {
				r.onEvent(payload, subject)
			}
		})
		if err != nil {
			return err
		}
		entry = &subjectEntry{sub: sub, refWorkflows: make(map[string]struct{})}
		r.subjects[subject] = entry
		if r.logger != nil {
			r.logger.Info("triggers: subscribed to event subject",
				"workflow_id", workflowID,
				"subject", subject)
		}
	} else if r.logger != nil {
		r.logger.Info("triggers: attached workflow to existing subscription",
			"workflow_id", workflowID,
			"subject", subject)
	}
	entry.refWorkflows[workflowID] = struct{}{}
	return nil
}

func (r *EventTriggerRegistrar) Unregister(workflowID string, trigger *types.TriggerConfig) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	subjects, ok := r.workflows[workflowID]
	if !ok {
		return nil
	}
	return r.releaseLocked(workflowID, subjects)
}

// releaseLocked must be called with r.mu held. Every subject is released even
// when one fails to unsubscribe; the errors are joined.
func (r *EventTriggerRegistrar) releaseLocked(workflowID string, subjects []string) error {
	delete(r.workflows, workflowID)
	var errs []error
	for _, subject := range subjects {
		entry, ok := r.subjects[subject]
		if !ok {
			continue
		}
		delete(entry.refWorkflows, workflowID)
		if len(entry.refWorkflows) == 0 {
			// Drop in-memory state first so a failed Unsubscribe can't leave a dead
			// entry that later Registers would reuse, silently skipping Subscribe.
			delete(r.subjects, subject)
			if err := entry.sub.Unsubscribe(); err != nil {
				errs = append(errs, fmt.Errorf("unsubscribe from %s: %w", subject, err))
			}
		}
	}
	return errors.Join(errs...)
}
