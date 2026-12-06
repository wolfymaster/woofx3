// Package supervisor runs the engine's services: it starts them in dependency
// order, checks their health, restarts those that exit, and stops them in
// reverse dependency order within a grace period.
package supervisor

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"orchestrator/internal/clock"
	"orchestrator/internal/config"
	"orchestrator/internal/ports"
)

// Reporter is told how each service is doing and when the engine is ready.
type Reporter interface {
	// Service reports that a service is in status, a ServiceStatus's text.
	Service(name string, status string, pid int, message string)
	// Ready reports the engine ready, with the service ports unless ports is
	// nil.
	Ready(ports *ports.ResolvedPorts)
	// Failure reports an error about the service called name.
	Failure(name string, message string)
}

// silentReporter reports nothing; it stands in for a nil Reporter.
type silentReporter struct{}

func (silentReporter) Service(string, string, int, string) {}
func (silentReporter) Ready(*ports.ResolvedPorts)          {}
func (silentReporter) Failure(string, string)              {}

// supervisorConfig holds the supervisor's timings. defaultSupervisorConfig is
// what the orchestrator runs with.
type supervisorConfig struct {
	// pollInterval paces each service's loop (start requests and health
	// checks) and each wait for a service's dependencies.
	pollInterval time.Duration
	// startFailureDelay is the pause in a service's loop after it failed to
	// start.
	startFailureDelay time.Duration
	// healthRequestTimeout bounds one health check request.
	healthRequestTimeout time.Duration
	// stopPollInterval paces the checks for exited services while stopping.
	stopPollInterval time.Duration
	// stopGracePeriod, dependentStopPeriod and exitRecordPeriod default to,
	// and are described by, the constants of the same names.
	stopGracePeriod     time.Duration
	dependentStopPeriod time.Duration
	exitRecordPeriod    time.Duration
}

func defaultSupervisorConfig() supervisorConfig {
	return supervisorConfig{
		pollInterval:         1 * time.Second,
		startFailureDelay:    5 * time.Second,
		healthRequestTimeout: 5 * time.Second,
		stopPollInterval:     100 * time.Millisecond,
		stopGracePeriod:      stopGracePeriod,
		dependentStopPeriod:  dependentStopPeriod,
		exitRecordPeriod:     exitRecordPeriod,
	}
}

// ServiceProcess is one supervised service. Cmd, Status and LastHealth are
// shared between the service's goroutines and guarded by the supervisor's mu.
type ServiceProcess struct {
	Service config.Service
	// healthURL is the service's health endpoint with its variables expanded,
	// or empty when it has none.
	healthURL string
	// healthTimeout is how long the service has to pass its health check
	// once started.
	healthTimeout time.Duration
	Cmd           serviceHandle
	Status        ServiceStatus
	LastHealth    time.Time
	CanStart      chan bool
}

type Supervisor struct {
	baseDir  string
	services map[string]*ServiceProcess
	logger   *slog.Logger
	config   supervisorConfig

	// ctx is cancelled when StopAll begins. The polling loops and in-flight
	// health checks end with it; stopping the processes does not use it.
	ctx    context.Context
	cancel context.CancelFunc
	// goroutines counts every goroutine the supervisor starts, so StopAll can
	// return only once each service's exit has been recorded and reported.
	goroutines sync.WaitGroup

	// mu guards stopping, stopDeadline, readyReported and every
	// ServiceProcess's Cmd, Status and LastHealth.
	mu       sync.Mutex
	stopping bool
	// stopDeadline is when StopAll kills what is still running; set with
	// stopping.
	stopDeadline time.Time
	// readyReported is set once every service has been healthy at the same
	// time; the ready event is sent once per run.
	readyReported bool

	// runOnceFailed receives the failure of the first run-once step that
	// cannot be started, or exits with anything but status 0 while the
	// supervisor is not stopping.
	runOnceFailed chan error

	clock        clock.Clock
	startProcess processStarter
	checkHealth  func(ctx context.Context, endpoint string) bool
	// httpClient makes the health checks; one client, so they reuse
	// connections.
	httpClient *http.Client
	reporter   Reporter
	childIO    ChildIO
}

// NewSupervisor returns a supervisor of no services yet. reporter may be nil,
// to report nothing.
func NewSupervisor(baseDir string, logger *slog.Logger, reporter Reporter, serviceIO ChildIO) *Supervisor {
	if reporter == nil {
		reporter = silentReporter{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	config := defaultSupervisorConfig()
	supervisor := &Supervisor{
		config:   config,
		baseDir:  baseDir,
		services: make(map[string]*ServiceProcess),
		stopping: false,
		logger:   logger,
		ctx:      ctx,
		cancel:   cancel,
		// One failure is enough to stop the orchestrator; later ones are
		// dropped rather than block the goroutine that records them.
		runOnceFailed: make(chan error, 1),
		clock:         clock.System{},
		startProcess:  startOSProcess,
		httpClient:    &http.Client{Timeout: config.healthRequestTimeout},
		reporter:      reporter,
		childIO:       serviceIO,
	}
	supervisor.checkHealth = supervisor.checkHealthOverHTTP
	return supervisor
}

// RunOnceFailed delivers the failure of a run-once step, one that could not
// be started or exited non-zero, after which the services that depend on it
// never start.
func (s *Supervisor) RunOnceFailed() <-chan error {
	return s.runOnceFailed
}

// AddService adds a service that config.ResolveService has resolved.
func (s *Supervisor) AddService(service config.Service) {
	if service.ResolvedHealthTimeout() <= 0 {
		panic(fmt.Sprintf("service %s was added without being resolved", service.Name))
	}
	s.services[service.Name] = &ServiceProcess{
		Service:       service,
		healthURL:     service.ResolvedHealthURL(),
		healthTimeout: service.ResolvedHealthTimeout(),
		Status:        StatusStopped,
		CanStart:      make(chan bool, 1),
	}
}

func (s *Supervisor) GetStartupOrder() ([]string, error) {
	var result []string
	visited := make(map[string]bool)
	visiting := make(map[string]bool)

	var visit func(string) error
	visit = func(name string) error {
		if visiting[name] {
			return fmt.Errorf("circular dependency detected involving service: %s", name)
		}
		if visited[name] {
			return nil
		}

		serviceProcess, exists := s.services[name]
		if !exists {
			return fmt.Errorf("dependency not found: %s", name)
		}

		visiting[name] = true

		for _, dep := range serviceProcess.Service.Dependencies {
			if err := visit(dep); err != nil {
				return err
			}
		}

		visiting[name] = false
		visited[name] = true
		result = append(result, name)

		return nil
	}

	var names []string
	for name := range s.services {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		if err := visit(name); err != nil {
			return nil, err
		}
	}

	return result, nil
}

func (s *Supervisor) StartInOrder(orderedServices []string) {
	for _, name := range orderedServices {
		serviceProcess := s.services[name]
		s.logger.Info("Starting service", "service", name)
		s.spawn(func() { s.manageService(serviceProcess) })

		if len(serviceProcess.Service.Dependencies) == 0 {
			select {
			case serviceProcess.CanStart <- true:
			default:
			}
		} else {
			s.spawn(func() { s.monitorDependencies(serviceProcess) })
		}
	}
}

// spawn runs f on a goroutine that StopAll waits for.
func (s *Supervisor) spawn(f func()) {
	s.goroutines.Add(1)
	go func() {
		defer s.goroutines.Done()
		f()
	}()
}

func (s *Supervisor) monitorDependencies(serviceProcess *ServiceProcess) {
	for {
		if err := s.clock.Sleep(s.ctx, s.config.pollInterval); err != nil {
			return
		}

		s.mu.Lock()
		allStarted := true
		for _, depName := range serviceProcess.Service.Dependencies {
			if depService, exists := s.services[depName]; exists {
				if !depService.Status.satisfiesDependents() {
					allStarted = false
					break
				}
			} else {
				allStarted = false
				break
			}
		}
		stopped := serviceProcess.Status == StatusStopped
		s.mu.Unlock()

		if allStarted && stopped {
			select {
			case serviceProcess.CanStart <- true:
			default:
			}
			return
		}
	}
}

// process is the service's running process, or nil.
func (s *Supervisor) process(serviceProcess *ServiceProcess) serviceHandle {
	s.mu.Lock()
	defer s.mu.Unlock()
	return serviceProcess.Cmd
}

func (s *Supervisor) manageService(serviceProcess *ServiceProcess) {
	service := serviceProcess.Service
	binaryPath := filepath.Join(s.baseDir, binaryFileName(service))

	for {
		select {
		case <-serviceProcess.CanStart:
			s.mu.Lock()
			startable := serviceProcess.Cmd == nil && !s.stopping && serviceProcess.Status == StatusStopped
			s.mu.Unlock()
			if startable {
				if err := s.startServiceProcess(serviceProcess, binaryPath); err != nil {
					s.logger.Error("Failed to start service", "service", service.Name, "error", err)
					s.reporter.Failure(service.Name, fmt.Sprintf("failed to start: %v", err))
					if service.RunOnce {
						// Nothing starts a step again, and its dependents
						// wait for it: a step that cannot start fails the
						// engine as one that exits non-zero does.
						s.deliverRunOnceFailure(fmt.Errorf("%s: failed to start: %w", service.Name, err))
						return
					}
					if err := s.clock.Sleep(s.ctx, s.config.startFailureDelay); err != nil {
						return
					}
				}
			}
		default:
			s.updateHealth(serviceProcess)
		}
		if err := s.clock.Sleep(s.ctx, s.config.pollInterval); err != nil {
			return
		}
	}
}

func (s *Supervisor) startServiceProcess(serviceProcess *ServiceProcess, binaryPath string) error {
	service := serviceProcess.Service

	if _, err := os.Stat(binaryPath); os.IsNotExist(err) {
		return fmt.Errorf("binary not found: %s", binaryPath)
	}

	files, closeFiles, err := s.childFiles(service.Name)
	if err != nil {
		return err
	}
	attr := &os.ProcAttr{
		Files: files,
		Env:   serviceEnvironment(os.Environ(), s.childIO.EnvOverrides),
	}

	process, err := s.startProcess(binaryPath, serviceArgv(binaryPath, service), attr)
	// The child holds its own copies of the descriptors.
	closeFiles()
	if err != nil {
		return fmt.Errorf("failed to start process: %w", err)
	}

	s.mu.Lock()
	serviceProcess.Cmd = process
	serviceProcess.Status = StatusStarting
	serviceProcess.LastHealth = s.clock.Now()
	startedWhileStopping := s.stopping
	stopDeadline := s.stopDeadline
	s.reporter.Service(service.Name, StatusStarting.String(), process.Pid(), "")
	s.mu.Unlock()
	s.logger.Info("Started service", "service", service.Name, "pid", process.Pid())
	if startedWhileStopping {
		s.spawn(func() { s.stopLateStart(serviceProcess, process, stopDeadline) })
	}

	s.spawn(func() { s.recordExit(serviceProcess, process) })

	return nil
}

// deliverRunOnceFailure hands a run-once step's failure to RunOnceFailed. Only
// the first is kept; one is enough to stop the orchestrator.
func (s *Supervisor) deliverRunOnceFailure(err error) {
	select {
	case s.runOnceFailed <- err:
	default:
	}
}

// recordExit waits for a service's process to exit and records how it ended.
// A service is restarted once its dependencies allow, unless the supervisor is
// stopping. A run-once step never is: it completes on status 0, and any other
// exit is a failure that RunOnceFailed delivers.
func (s *Supervisor) recordExit(serviceProcess *ServiceProcess, process serviceHandle) {
	service := serviceProcess.Service
	exit, err := process.Wait()
	if err != nil {
		s.logger.Error("Service process error", "service", service.Name, "error", err)
		exit = processExit{description: err.Error()}
	} else {
		s.logger.Info("Service exited", "service", service.Name, "state", exit.description)
	}

	s.mu.Lock()
	serviceProcess.Cmd = nil
	stopping := s.stopping
	completed := service.RunOnce && exit.success
	failed := service.RunOnce && !exit.success && !stopping
	nowReady := false
	if completed {
		serviceProcess.Status = StatusCompleted
		s.reporter.Service(service.Name, StatusCompleted.String(), process.Pid(), exit.description)
		nowReady = s.reportReadyLocked()
	} else {
		serviceProcess.Status = StatusStopped
		s.reporter.Service(service.Name, StatusStopped.String(), process.Pid(), exit.description)
	}
	if failed {
		s.reporter.Failure(service.Name, fmt.Sprintf("run-once step failed: %s", exit.description))
	}
	s.mu.Unlock()

	if nowReady {
		s.logger.Info("All services are healthy")
	}
	if failed {
		s.deliverRunOnceFailure(fmt.Errorf("%s: %s", service.Name, exit.description))
	}
	if !service.RunOnce && !stopping {
		s.spawn(func() { s.monitorDependencies(serviceProcess) })
	}
}
