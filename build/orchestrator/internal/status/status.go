// Package status is the orchestrator's side of its protocol with a desktop
// supervisor: the options that turn it on, the status events written as JSON
// lines, and the commands read back from stdin.
package status

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"orchestrator/internal/clock"
	"orchestrator/internal/ports"
)

// statusModeEnv selects where machine-readable status goes. A desktop shell
// that starts the orchestrator reads it to show progress and to know when the
// engine can take requests.
const statusModeEnv = "WOOFX3_SUPERVISOR_STATUS"

// statusModeStdoutJSONL writes status as JSON lines on stdout. Stdout then
// carries nothing else: the orchestrator logs to its file only, and each
// service's output goes to its own file in the log directory.
const statusModeStdoutJSONL = "stdout-jsonl"

// Options are the opt-in supervision features. The zero value is
// the orchestrator run by hand or by a container: no status, services share
// the orchestrator's stdio, and only a signal stops it.
type Options struct {
	StatusToStdout bool
	StatusFile     string
	ExitOnStdinEOF bool
}

// ParseOptions reads the supervision flags and statusModeEnv.
func ParseOptions(args []string, getenv func(string) string) (Options, error) {
	var options Options

	flags := flag.NewFlagSet("orchestrator", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&options.StatusFile, "status-file", "", "append status as JSON lines to this file")
	flags.BoolVar(&options.ExitOnStdinEOF, "exit-on-stdin-eof", false, "stop the services and exit when stdin closes")
	if err := flags.Parse(args); err != nil {
		return Options{}, err
	}
	if flags.NArg() > 0 {
		return Options{}, fmt.Errorf("unexpected arguments: %v", flags.Args())
	}

	switch mode := getenv(statusModeEnv); mode {
	case "":
	case statusModeStdoutJSONL:
		options.StatusToStdout = true
	default:
		return Options{}, fmt.Errorf("%s=%q is not supported (supported: %s)", statusModeEnv, mode, statusModeStdoutJSONL)
	}

	return options, nil
}

// Status events. A consumer must ignore event types, service statuses and
// fields it does not know, so that more can be added.
const (
	EventService = "service"
	EventReady   = "ready"
	EventStopped = "stopped"
	EventError   = "error"
	// EventNeedsDecision holds the boot on a port until the supervisor
	// sends one of the event's commands.
	EventNeedsDecision   = "needs_decision"
	EventConflictCleared = "conflict_cleared"
	EventPortChanged     = "port_changed"
)

// timedEvent is a status event that takes the time it is emitted at.
type timedEvent interface {
	withTime(at string) any
}

// Event is a service, ready, stopped or error status line.
type Event struct {
	Event   string `json:"event"`
	Time    string `json:"time"`
	Name    string `json:"name,omitempty"`
	Status  string `json:"status,omitempty"`
	PID     int    `json:"pid,omitempty"`
	Message string `json:"message,omitempty"`
	// Ports is set on ready: where a supervisor reaches each service.
	Ports *ports.ResolvedPorts `json:"ports,omitempty"`
	// PortDiagnosis is set on an error about a port no supervisor can
	// decide on.
	*ports.PortDiagnosis
}

func (e Event) withTime(at string) any {
	e.Time = at
	return e
}

type needsDecisionEvent struct {
	Event string `json:"event"`
	Time  string `json:"time"`
	ports.PortDiagnosis
	Commands []ports.PortCommand `json:"commands"`
}

func (e needsDecisionEvent) withTime(at string) any {
	e.Time = at
	return e
}

type conflictClearedEvent struct {
	Event string `json:"event"`
	Time  string `json:"time"`
}

func (e conflictClearedEvent) withTime(at string) any {
	e.Time = at
	return e
}

type portChangedEvent struct {
	Event   string `json:"event"`
	Time    string `json:"time"`
	Service string `json:"service"`
	OldPort int    `json:"oldPort"`
	NewPort int    `json:"newPort"`
}

func (e portChangedEvent) withTime(at string) any {
	e.Time = at
	return e
}

// Reporter writes status events as JSON lines. A nil reporter, or one
// without writers, reports nothing, so the supervisor reports unconditionally.
type Reporter struct {
	mu      sync.Mutex
	writers []io.Writer
	closers []io.Closer
	clock   clock.Clock
	logger  *slog.Logger
	// writeFailed keeps a broken writer from logging a warning per event.
	writeFailed bool
}

// NewReporter opens the destinations the options ask for. It returns nil
// when they ask for none.
func NewReporter(options Options, stdout io.Writer, clock clock.Clock, logger *slog.Logger) (*Reporter, error) {
	if !options.StatusToStdout && options.StatusFile == "" {
		return nil, nil
	}
	reporter := &Reporter{clock: clock, logger: logger}
	if options.StatusToStdout {
		reporter.writers = append(reporter.writers, stdout)
	}
	if options.StatusFile != "" {
		if err := os.MkdirAll(filepath.Dir(options.StatusFile), 0o755); err != nil {
			return nil, fmt.Errorf("create status file directory: %w", err)
		}
		file, err := os.OpenFile(options.StatusFile, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
		if err != nil {
			return nil, fmt.Errorf("open status file: %w", err)
		}
		reporter.writers = append(reporter.writers, file)
		reporter.closers = append(reporter.closers, file)
	}
	return reporter, nil
}

// Service reports that a service is in status.
func (r *Reporter) Service(name string, status string, pid int, message string) {
	r.emit(Event{Event: EventService, Name: name, Status: status, PID: pid, Message: message})
}

// Ready reports the engine ready, with the service ports unless ports is nil.
func (r *Reporter) Ready(ports *ports.ResolvedPorts) {
	r.emit(Event{Event: EventReady, Ports: ports})
}

func (r *Reporter) Stopped() {
	r.emit(Event{Event: EventStopped})
}

// Failure reports an error, about one service when name is set and about the
// orchestrator otherwise.
func (r *Reporter) Failure(name string, message string) {
	r.emit(Event{Event: EventError, Name: name, Message: message})
}

// PortFailure reports a port no supervisor can decide on, which stops the
// orchestrator.
func (r *Reporter) PortFailure(message string, diagnosis ports.PortDiagnosis) {
	r.emit(Event{Event: EventError, Message: message, PortDiagnosis: &diagnosis})
}

// NeedsDecision reports the boot held on a port until one of commands
// arrives.
func (r *Reporter) NeedsDecision(diagnosis ports.PortDiagnosis, commands []ports.PortCommand) {
	r.emit(needsDecisionEvent{Event: EventNeedsDecision, PortDiagnosis: diagnosis, Commands: commands})
}

func (r *Reporter) ConflictCleared() {
	r.emit(conflictClearedEvent{Event: EventConflictCleared})
}

func (r *Reporter) PortChanged(service string, oldPort, newPort int) {
	r.emit(portChangedEvent{Event: EventPortChanged, Service: service, OldPort: oldPort, NewPort: newPort})
}

func (r *Reporter) emit(event timedEvent) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.writers) == 0 {
		return
	}

	line, err := json.Marshal(event.withTime(r.clock.Now().UTC().Format(time.RFC3339Nano)))
	if err != nil {
		panic(fmt.Sprintf("status event does not marshal: %v", err))
	}
	line = append(line, '\n')

	var failures []error
	for _, writer := range r.writers {
		if _, err := writer.Write(line); err != nil {
			failures = append(failures, err)
		}
	}
	if len(failures) > 0 && !r.writeFailed {
		r.writeFailed = true
		r.logger.Warn("Could not write supervisor status", "error", errors.Join(failures...))
	}
}

func (r *Reporter) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, closer := range r.closers {
		if err := closer.Close(); err != nil {
			r.logger.Warn("Could not close the status output", "error", err)
		}
	}
	r.closers = nil
	r.writers = nil
}
