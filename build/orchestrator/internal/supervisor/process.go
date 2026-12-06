package supervisor

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"orchestrator/internal/ports"
)

// childOutputFileName is the file in the log directory that receives a
// service's stdout and stderr when the orchestrator's stdout is not theirs.
func childOutputFileName(serviceName string) string {
	return serviceName + ".output.log"
}

// serviceHandle is a started service process.
type serviceHandle interface {
	Pid() int
	// RequestStop asks the process to shut down gracefully. It returns once
	// the request is delivered, not once the process has exited.
	RequestStop() error
	Kill() error
	// Wait blocks until the process exits and says how it did.
	Wait() (processExit, error)
}

// processExit is how a service process ended.
type processExit struct {
	// description is the exit as the OS reports it, such as "exit status 1".
	description string
	// success is an exit with status 0.
	success bool
}

// processStarter starts a service process.
type processStarter func(path string, argv []string, attr *os.ProcAttr) (serviceHandle, error)

// osProcess is a service process started by startOSProcess. How it is started
// and asked to stop depends on the platform: see process_windows.go and
// process_other.go.
type osProcess struct {
	process *os.Process
}

func (p osProcess) Pid() int    { return p.process.Pid }
func (p osProcess) Kill() error { return p.process.Kill() }

func (p osProcess) Wait() (processExit, error) {
	state, err := p.process.Wait()
	if err != nil {
		return processExit{}, err
	}
	return processExit{description: state.String(), success: state.Success()}, nil
}

// serviceEnvironment is base with overrides set over it. Each overridden key
// is removed from base before the override is appended, because a process
// may read either of two entries for one key: Go's os.Getenv in the child
// takes the first.
func serviceEnvironment(base []string, overrides map[string]string) []string {
	if len(overrides) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		if _, overridden := overrides[key]; overridden {
			continue
		}
		out = append(out, entry)
	}
	keys := make([]string, 0, len(overrides))
	for key := range overrides {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		out = append(out, key+"="+overrides[key])
	}
	return out
}

// MergeEnvOverrides joins sets of variables the orchestrator sets for the
// services. Each set owns its keys; one key in two would let either win.
func MergeEnvOverrides(sets ...map[string]string) (map[string]string, error) {
	merged := make(map[string]string)
	for _, set := range sets {
		for key, value := range set {
			if _, duplicate := merged[key]; duplicate {
				return nil, fmt.Errorf("%s is set by two parts of the orchestrator", key)
			}
			merged[key] = value
		}
	}
	return merged, nil
}

// ChildIO is what the services inherit from the orchestrator: what their
// standard streams are connected to, and their environment. The zero value
// shares the orchestrator's own.
type ChildIO struct {
	// Stdin replaces the orchestrator's stdin for the services when set.
	Stdin *os.File
	// OutputDirectory, when set, receives each service's stdout and stderr in
	// a file of its own instead of the orchestrator's.
	OutputDirectory string
	// EnvOverrides are set in each service's environment over the
	// orchestrator's own (see serviceEnvironment).
	EnvOverrides map[string]string
	// Ports are the ports the services are told to listen on, reported with
	// ready. Nil reports none.
	Ports *ports.ResolvedPorts
}

// childFiles are the stdin, stdout and stderr a service starts with, and a
// function that closes the ones opened for it.
func (s *Supervisor) childFiles(serviceName string) ([]*os.File, func(), error) {
	stdin := os.Stdin
	if s.childIO.Stdin != nil {
		stdin = s.childIO.Stdin
	}
	if s.childIO.OutputDirectory == "" {
		return []*os.File{stdin, os.Stdout, os.Stderr}, func() {}, nil
	}

	if err := os.MkdirAll(s.childIO.OutputDirectory, 0o755); err != nil {
		return nil, nil, fmt.Errorf("create service output directory: %w", err)
	}
	path := filepath.Join(s.childIO.OutputDirectory, childOutputFileName(serviceName))
	output, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return nil, nil, fmt.Errorf("open service output file: %w", err)
	}
	closeOutput := func() {
		if err := output.Close(); err != nil {
			s.logger.Warn("Could not close the service output file", "service", serviceName, "error", err)
		}
	}
	return []*os.File{stdin, output, output}, closeOutput, nil
}
