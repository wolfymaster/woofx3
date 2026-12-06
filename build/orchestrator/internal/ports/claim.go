package ports

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
)

// ErrStoppedWhileHolding is the supervisor going away while the boot was
// held on a port.
var ErrStoppedWhileHolding = errors.New("stopped while holding for a port decision")

// PortConflictError is a port that cannot be bound and that no supervisor
// can decide on, which stops the orchestrator.
type PortConflictError struct {
	Diagnosis PortDiagnosis
}

func (e *PortConflictError) Error() string {
	return e.Diagnosis.String()
}

// Reporter is told when the boot holds on a port and how the hold ends.
type Reporter interface {
	NeedsDecision(diagnosis PortDiagnosis, commands []PortCommand)
	ConflictCleared()
	PortChanged(service string, oldPort, newPort int)
}

// PortClaim makes sure every service port can be bound before any service
// starts. A pinned or saved port that cannot be bound is never swapped for
// another silently: the boot holds on it until the supervisor decides, or
// fails when there is no supervisor to ask.
type PortClaim struct {
	opener   PortOpener
	finder   PortOwnerFinder
	store    BrowserSourcePortStore
	reporter Reporter
	logger   *slog.Logger
	// pinSource is where the pin under a configuration key came from.
	pinSource func(key string) PortSource
}

func NewPortClaim(
	opener PortOpener,
	finder PortOwnerFinder,
	store BrowserSourcePortStore,
	reporter Reporter,
	logger *slog.Logger,
	pinSource func(key string) PortSource,
) *PortClaim {
	return &PortClaim{opener: opener, finder: finder, store: store, reporter: reporter, logger: logger, pinSource: pinSource}
}

// ClaimHeld checks every pinned and saved port and settles, one at a time,
// each that cannot be bound. With commands, the boot holds on such a port:
// it reports needs_decision and acts on the commands until the port is
// free, moved, or ctx ends (the supervisor has gone), which returns
// ErrStoppedWhileHolding. Without commands, it returns a
// *PortConflictError for the first such port.
func (c *PortClaim) ClaimHeld(ctx context.Context, resolution *PortResolution, commands <-chan PortCommand) error {
	held := append(resolution.HeldFrom(PortPinned), resolution.HeldFrom(PortPersisted)...)
	var unavailable []HeldPort
	for _, port := range held {
		failure, err := c.check(port)
		if err != nil {
			return err
		}
		if failure != nil {
			c.logger.Warn("A service port is unavailable", "error", failure)
			unavailable = append(unavailable, port)
		}
	}

	heldForDecision := false
	for _, port := range unavailable {
		failure, err := c.check(port)
		if err != nil {
			return err
		}
		if failure == nil {
			continue
		}
		diagnosis := c.diagnose(ctx, port, failure.Err)
		if commands == nil {
			return &PortConflictError{Diagnosis: diagnosis}
		}
		heldForDecision = true
		if err := c.holdForDecision(ctx, resolution, port, diagnosis, commands); err != nil {
			return err
		}
	}
	if heldForDecision {
		c.reporter.ConflictCleared()
	}
	return nil
}

// holdForDecision reports diagnosis and waits, with no time limit, for a
// command that clears port.
func (c *PortClaim) holdForDecision(ctx context.Context, resolution *PortResolution, port HeldPort, diagnosis PortDiagnosis, commands <-chan PortCommand) error {
	offered := []PortCommand{CommandRetry}
	if port.Origin == PortPersisted {
		offered = append(offered, CommandChangePort)
	}
	c.logger.Warn("Holding the boot for a decision about a port", "diagnosis", diagnosis.String())
	c.reporter.NeedsDecision(diagnosis, offered)
	for {
		var command PortCommand
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", ErrStoppedWhileHolding, context.Cause(ctx))
		case command = <-commands:
		}

		switch command {
		case CommandRetry:
			failure, err := c.check(port)
			if err != nil {
				return err
			}
			if failure == nil {
				c.logger.Info("The held port is free now", "service", port.Name, "port", port.Port)
				return nil
			}
			diagnosis = c.diagnose(ctx, port, failure.Err)
			c.reporter.NeedsDecision(diagnosis, offered)
		case CommandChangePort:
			if port.Origin != PortPersisted {
				c.logger.Warn("Ignoring change_port: the port is pinned in the configuration", "service", port.Name, "key", port.Key)
				continue
			}
			return c.changePort(resolution, port)
		default:
			c.logger.Warn("Ignoring an unknown command while holding", "command", int(command))
		}
	}
}

// changePort moves the saved browser source port to a free port and saves
// it, so the next boot reuses it too.
func (c *PortClaim) changePort(resolution *PortResolution, port HeldPort) error {
	picked, err := pickFreePorts(c.opener, 1, resolution.inUse())
	if err != nil {
		return fmt.Errorf("moving the browser source port: %w", err)
	}
	if err := c.store.Save(picked[0]); err != nil {
		return fmt.Errorf("saving the browser source port: %w", err)
	}
	if err := resolution.movePort(port.Name, picked[0]); err != nil {
		return err
	}
	c.logger.Info("Moved the browser source port", "oldPort", port.Port, "newPort", picked[0])
	c.reporter.PortChanged(port.Service, port.Port, picked[0])
	return nil
}

// check binds and releases port. It returns the failure when port cannot be
// bound, and an error only when it could not be released.
func (c *PortClaim) check(port HeldPort) (*PortUnavailableError, error) {
	err := CheckHeldPorts(c.opener, []HeldPort{port})
	var unavailable *PortUnavailableError
	if errors.As(err, &unavailable) {
		return unavailable, nil
	}
	return nil, err
}

func (c *PortClaim) diagnose(ctx context.Context, port HeldPort, bindErr error) PortDiagnosis {
	source := SourceDynamic
	switch port.Origin {
	case PortPersisted:
		source = SourcePersisted
	case PortPinned:
		source = c.pinSource(port.Key)
	}
	return diagnosePort(ctx, c.finder, c.logger, port, source, bindErr)
}
