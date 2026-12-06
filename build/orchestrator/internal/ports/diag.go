package ports

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"syscall"
	"time"

	woofx3config "github.com/wolfymaster/woofx3/common/config"
)

// ownerLookupTimeout bounds the search for what holds a port. The search is
// a courtesy to the user deciding what to do; it never delays the report
// longer than this.
const ownerLookupTimeout = 3 * time.Second

// PortSource is where a port came from, as a supervisor is told.
type PortSource int

const (
	// SourceEnv is a pin in the process environment.
	SourceEnv PortSource = iota + 1
	// SourceDotenv is a pin in the .env file.
	SourceDotenv
	// SourceFile is a pin in .woofx3.json.
	SourceFile
	// SourcePersisted is the saved browser source port.
	SourcePersisted
	// SourceDynamic is a free port picked for this run.
	SourceDynamic
)

var errUnknownPortSource = errors.New("unknown port source")

func (s PortSource) MarshalText() ([]byte, error) {
	switch s {
	case SourceEnv:
		return []byte("env"), nil
	case SourceDotenv:
		return []byte("dotenv"), nil
	case SourceFile:
		return []byte("file"), nil
	case SourcePersisted:
		return []byte("persisted"), nil
	case SourceDynamic:
		return []byte("dynamic"), nil
	}
	return nil, fmt.Errorf("%w: %d", errUnknownPortSource, int(s))
}

// PortProcess is a process that holds a port.
type PortProcess struct {
	// Name is the executable's name; empty when the process is visible but
	// its name is not.
	Name string `json:"name"`
	PID  int    `json:"pid"`
}

// PortOwner is what holds a port, as far as the operating system lets the
// orchestrator see.
type PortOwner struct {
	// Process is nil when no visible process holds the port.
	Process *PortProcess
	// Reserved is a port inside a Windows excluded port range: the system
	// refuses it although no process holds it.
	Reserved bool
}

// PortOwnerFinder looks up what holds a port. It honours ctx's deadline. An
// error comes with whatever part of the owner was found.
type PortOwnerFinder interface {
	FindOwner(ctx context.Context, port int) (PortOwner, error)
}

// PortDiagnosis is why a port cannot be bound. Its JSON names are the
// diagnosis fields of the needs_decision and error status events.
type PortDiagnosis struct {
	Service string `json:"service"`
	Port    int    `json:"port"`
	// Error is the operating system's description of the failure.
	Error string `json:"error"`
	// ErrorCode is the platform error number; 0, and left out, when the
	// failure did not come from the operating system.
	ErrorCode int          `json:"errorCode,omitempty"`
	Source    PortSource   `json:"source"`
	Key       string       `json:"key"`
	Process   *PortProcess `json:"process"`
	Reserved  bool         `json:"reserved"`
}

// diagnosePort describes why held could not be bound with bindErr. The owner
// lookup is best effort: when it fails or runs out of time, the diagnosis
// goes out with what was found.
func diagnosePort(ctx context.Context, finder PortOwnerFinder, logger *slog.Logger, held HeldPort, source PortSource, bindErr error) PortDiagnosis {
	text, code := osErrorOf(bindErr)
	diagnosis := PortDiagnosis{Service: held.Service, Port: held.Port, Error: text, ErrorCode: code, Source: source, Key: held.Key}

	lookupCtx, cancel := context.WithTimeout(ctx, ownerLookupTimeout)
	defer cancel()
	owner, err := finder.FindOwner(lookupCtx, held.Port)
	if err != nil {
		logger.Warn("Could not fully identify what holds the port", "port", held.Port, "error", err)
	}
	diagnosis.Process = owner.Process
	diagnosis.Reserved = owner.Reserved
	return diagnosis
}

// osErrorOf returns the operating system's text and number for err, found
// through the *net.OpError and *os.SyscallError that wrap it, or err's own
// text and 0 when it holds no OS error number.
func osErrorOf(err error) (string, int) {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno.Error(), int(errno)
	}
	return err.Error(), 0
}

// String describes the diagnosis for a log line or an exit message.
func (d PortDiagnosis) String() string {
	source, err := d.Source.MarshalText()
	if err != nil {
		source = []byte("unknown")
	}
	message := fmt.Sprintf("%s cannot listen on %s:%d (%s from %s): %s", d.Service, loopbackHost, d.Port, d.Key, source, d.Error)
	if d.Process != nil {
		message += fmt.Sprintf("; held by %s (pid %d)", d.Process.Name, d.Process.PID)
	}
	if d.Reserved {
		message += "; inside a port range Windows reserves"
	}
	return message
}

// PinSource is the source a pin under key came from: the first of the
// process environment, then .env, that sets it, as config.RuntimeGetenv
// merges them. A pin neither of those sets can only have come from
// .woofx3.json.
func PinSource(sources woofx3config.Sources, key string) PortSource {
	if strings.TrimSpace(sources.Process[key]) != "" {
		return SourceEnv
	}
	if strings.TrimSpace(sources.Dotenv[key]) != "" {
		return SourceDotenv
	}
	return SourceFile
}
