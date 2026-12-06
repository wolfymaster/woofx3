package supervisor

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"

	"orchestrator/internal/config"
)

type ServiceStatus int

const (
	StatusStopped ServiceStatus = iota
	StatusStarting
	StatusHealthy
	StatusUnhealthy
	// StatusSkipped is a service that is not run: its prebuilt binary is not
	// installed.
	StatusSkipped
	// StatusCompleted is a run-once step that exited with status 0.
	StatusCompleted
)

// String is the status as reported in status events.
func (status ServiceStatus) String() string {
	switch status {
	case StatusStopped:
		return "stopped"
	case StatusStarting:
		return "starting"
	case StatusHealthy:
		return "healthy"
	case StatusUnhealthy:
		return "unhealthy"
	case StatusSkipped:
		return "skipped"
	case StatusCompleted:
		return "completed"
	default:
		panic(fmt.Sprintf("unknown service status %d", int(status)))
	}
}

// satisfiesDependents reports whether the services that depend on one in this
// status may start. A healthy service does. So does an unhealthy one: it is
// running, and its health check either timed out while it started or failed
// later. Holding its dependents back for good would stop the engine on a
// check that may be wrong (a port mismatch, a slow dependency) rather than
// on the service itself, so the check gates them for the service's health
// timeout at most. A run-once step satisfies them only once it has completed.
func (status ServiceStatus) satisfiesDependents() bool {
	return status == StatusHealthy || status == StatusUnhealthy || status == StatusCompleted
}

// countsTowardsReady reports whether a service in this status lets the engine
// be ready: a service is up and passing its check, or a run-once step is done.
func (status ServiceStatus) countsTowardsReady() bool {
	return status == StatusHealthy || status == StatusCompleted
}

// ServicesToRun returns the enabled services, minus prebuilt binaries that are
// not installed. Those are skipped with a warning rather than retried forever:
// a release archive has no edge, and runs its services directly. reporter may
// be nil, to report nothing.
func ServicesToRun(baseDir string, serviceConfig *config.Config, logger *slog.Logger, reporter Reporter) []config.Service {
	if reporter == nil {
		reporter = silentReporter{}
	}
	var out []config.Service
	for _, service := range serviceConfig.Services {
		if !service.Enabled {
			continue
		}
		if service.Type == config.ServiceTypeBinary {
			binaryPath := filepath.Join(baseDir, binaryFileName(service))
			if _, err := os.Stat(binaryPath); err != nil {
				logger.Warn("Skipping service: its prebuilt binary is not installed", "service", service.Name, "path", binaryPath)
				reporter.Service(service.Name, StatusSkipped.String(), 0, "prebuilt binary not installed")
				continue
			}
		}
		out = append(out, service)
	}
	return out
}

// binaryFileName is the file a service runs from, relative to the base dir.
// The release packages every service for the orchestrator's own target, so the
// orchestrator's build OS is the services' OS.
func binaryFileName(service config.Service) string {
	if runtime.GOOS == "windows" {
		return service.Output + ".exe"
	}
	return service.Output
}

// serviceArgv is the argument vector a service is started with.
func serviceArgv(binaryPath string, service config.Service) []string {
	return append([]string{binaryPath}, service.Args...)
}
