package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	woofx3config "github.com/wolfymaster/woofx3/common/config"
	"github.com/wolfymaster/woofx3/common/logging"

	"orchestrator/internal/datadir"
)

func main() {
	execPath, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to get executable path: %v\n", err)
		os.Exit(1)
	}
	baseDir := filepath.Dir(execPath)

	options, err := parseSupervisionOptions(os.Args[1:], os.Getenv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Invalid arguments: %v\n", err)
		os.Exit(2)
	}

	logDirectory := filepath.Join(baseDir, "logs")
	loggingConfig := logging.Config{
		ServiceName:  "orchestrator",
		LogDirectory: logDirectory,
	}
	if options.statusToStdout {
		// Stdout carries the status lines alone.
		loggingConfig.EnableFileTransport = true
	}
	sharedLogger, err := logging.New(loggingConfig)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to initialize logger: %v\n", err)
		os.Exit(1)
	}
	defer sharedLogger.Close()
	logger := sharedLogger.Slog()

	reporter, err := newStatusReporter(options, os.Stdout, systemClock{}, logger)
	if err != nil {
		fatalExit(sharedLogger, nil, "Failed to open the status output", err)
	}
	defer reporter.Close()

	logger.Info("Starting orchestrator", "baseDir", baseDir)

	// The reader starts before the ports are claimed: a supervisor answers
	// a held port through stdin, and closing stdin must stop the
	// orchestrator while it holds.
	var reader *commandReader
	if options.exitOnStdinEOF {
		reader = startCommandReader(os.Stdin, logger)
	}

	configPath := filepath.Join(baseDir, "services.json")
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		configPath = findConfigFile(baseDir)
		if configPath == "" {
			fatalExit(sharedLogger, reporter, "services.json not found", nil)
		}
	}

	sources, err := woofx3config.LoadSources(woofx3config.ResolveLocation(""))
	if err != nil {
		fatalExit(sharedLogger, reporter, "Failed to load the runtime configuration", err)
	}
	workDir, err := os.Getwd()
	if err != nil {
		fatalExit(sharedLogger, reporter, "Failed to get the working directory", err)
	}
	if err := datadir.CopyLegacyData(workDir, woofx3config.DataDir(), logger); err != nil {
		fatalExit(sharedLogger, reporter, "Failed to copy existing engine data into the data directory", err)
	}

	stateDir := datadir.StateDir(workDir, woofx3config.DataDir())
	secrets, err := ResolveSecrets(engineSecretSpecs(), sources, stateDir, rand.Reader, logger)
	if err != nil {
		fatalExit(sharedLogger, reporter, "Failed to resolve the engine secrets", err)
	}

	portStore := NewBrowserSourcePortFile(stateDir)
	ports, err := ResolvePorts(runtimeGetenv(sources, nil), loopbackOpener{}, portStore)
	if err != nil {
		fatalExit(sharedLogger, reporter, "Failed to resolve the service ports", err)
	}
	claim := NewPortClaim(loopbackOpener{}, NewPortOwnerFinder(), portStore, reporter, logger,
		func(key string) PortSource { return pinSource(sources, key) })
	claimCtx := context.Background()
	// A held port is only held when a supervisor reads the status and can
	// answer on stdin; otherwise it fails the boot.
	var decisions <-chan PortCommand
	if reader != nil {
		claimCtx = reader.Context()
		if options.statusToStdout {
			decisions = reader.Commands()
		}
	}
	if err := claim.ClaimHeld(claimCtx, &ports, decisions); err != nil {
		if errors.Is(err, ErrStoppedWhileHolding) {
			logger.Info("Standard input closed while holding for a port decision, exiting")
			reporter.stopped()
			return
		}
		fatalExit(sharedLogger, reporter, "Failed to claim the service ports", err)
	}
	// The picked ports were released after picking and the claim may have
	// waited on the user, so they are checked again here, as late as they
	// can be: the health endpoints and the services' environment below are
	// built from them.
	if err := claim.ReclaimDynamic(claimCtx, &ports); err != nil {
		fatalExit(sharedLogger, reporter, "Failed to claim the service ports", err)
	}
	logger.Info("Resolved the service ports", "ports", ports.Ports)

	// The health endpoints expand the resolved ports, so they check the
	// ports the services are told to listen on.
	config, err := loadConfig(configPath, runtimeGetenv(sources, ports.Env))
	if err != nil {
		fatalExit(sharedLogger, reporter, "Failed to load configuration", err)
	}

	envOverrides, err := mergeEnvOverrides(secrets, ports.Env)
	if err != nil {
		fatalExit(sharedLogger, reporter, "Failed to build the services' environment", err)
	}
	serviceIO := childIO{envOverrides: envOverrides, ports: &ports.Ports}
	if options.statusToStdout {
		serviceIO.outputDirectory = logging.ResolveLogDirectory(logDirectory)
	}
	if options.exitOnStdinEOF {
		// The services must not read the stdin whose EOF stops the
		// orchestrator, nor keep it open.
		devNull, err := os.Open(os.DevNull)
		if err != nil {
			fatalExit(sharedLogger, reporter, "Failed to open the null device", err)
		}
		defer devNull.Close()
		serviceIO.stdin = devNull
	}
	supervisor := NewSupervisor(baseDir, logger, reporter, serviceIO)

	for _, service := range servicesToRun(baseDir, config, logger, reporter) {
		supervisor.AddService(service)
	}

	if len(supervisor.services) == 0 {
		logger.Info("No enabled services found, exiting")
		reporter.stopped()
		return
	}

	orderedServices, err := supervisor.GetStartupOrder()
	if err != nil {
		fatalExit(sharedLogger, reporter, "Failed to resolve service dependencies", err)
	}

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	// Nil channels never deliver, so without a reader only a signal or a
	// failed step ends the wait.
	var stdinClosed <-chan struct{}
	var lateCommands <-chan PortCommand
	if reader != nil {
		stdinClosed = reader.Context().Done()
		lateCommands = reader.Commands()
	}

	if err := bindServicesToOrchestratorLifetime(); err != nil {
		// The services still run and still stop with the orchestrator; only
		// an orchestrator that is killed outright leaves them behind.
		logger.Warn("Services will outlive the orchestrator if it is killed", "error", err)
	}

	logger.Info("Starting services in dependency order", "count", len(orderedServices))
	supervisor.StartInOrder(orderedServices)

	var runOnceFailure error
waitForStop:
	for {
		select {
		case <-sigChan:
			logger.Info("Shutdown signal received, stopping services")
			break waitForStop
		case <-stdinClosed:
			logger.Info("Standard input closed, stopping services")
			break waitForStop
		case runOnceFailure = <-supervisor.RunOnceFailed():
			logger.Error("A run-once step failed, stopping services", "error", runOnceFailure)
			break waitForStop
		case command := <-lateCommands:
			logger.Warn("Ignoring a supervisor command: no decision is pending", "command", command)
		}
	}

	supervisor.StopAll()
	if runOnceFailure == nil {
		// A step can fail just as a signal arrives, and select may take the
		// signal; the failure still decides the exit.
		select {
		case runOnceFailure = <-supervisor.RunOnceFailed():
		default:
		}
	}
	if runOnceFailure != nil {
		// The services that depend on the step never started, so the engine
		// cannot come up: exit non-zero, as a failed deploy, rather than wait
		// for a signal while reporting nothing more.
		fatalExit(sharedLogger, reporter, "Stopped because a run-once step failed", runOnceFailure)
	}
	logger.Info("All services stopped, exiting")
	reporter.stopped()
}

// fatalExit reports a fatal failure and terminates. os.Exit skips deferred
// closers, so the logger and the status output are flushed here before the
// process goes away.
func fatalExit(logger *logging.Logger, reporter *statusReporter, message string, err error) {
	var conflict *PortConflictError
	if errors.As(err, &conflict) {
		logger.Error(message, "error", err)
		reporter.portFailure(fmt.Sprintf("%s: %v", message, err), conflict.Diagnosis)
	} else if err != nil {
		logger.Error(message, "error", err)
		reporter.failure("", fmt.Sprintf("%s: %v", message, err))
	} else {
		logger.Error(message)
		reporter.failure("", message)
	}
	reporter.Close()
	logger.Close()
	os.Exit(1)
}

func findConfigFile(startDir string) string {
	dir := startDir
	for {
		configPath := filepath.Join(dir, "services.json")
		if _, err := os.Stat(configPath); err == nil {
			return configPath
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

// runtimeGetenv looks up WOOFX3_* settings the way the services do: the
// overrides the orchestrator sets in their environment, then the process
// environment, then .env, then .woofx3.json, as loaded from the working
// directory the services inherit. Health endpoints expanded with it follow a
// port set in .woofx3.json (apiPort) as well as one set by variable, so they
// check the port the service actually listens on.
func runtimeGetenv(sources woofx3config.Sources, overrides map[string]string) func(string) string {
	env := woofx3config.MergeByPrecedence(sources.File, sources.Dotenv, sources.Process, overrides)
	return func(key string) string { return env[key] }
}

// pinSource is the source a pin under key came from: the first of the
// process environment, then .env, that sets it, as runtimeGetenv merges
// them. A pin neither of those sets can only have come from .woofx3.json.
func pinSource(sources woofx3config.Sources, key string) PortSource {
	if strings.TrimSpace(sources.Process[key]) != "" {
		return SourceEnv
	}
	if strings.TrimSpace(sources.Dotenv[key]) != "" {
		return SourceDotenv
	}
	return SourceFile
}

// mergeEnvOverrides joins sets of variables the orchestrator sets for the
// services. Each set owns its keys; one key in two would let either win.
func mergeEnvOverrides(sets ...map[string]string) (map[string]string, error) {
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

// loadConfig reads services.json and resolves each enabled service's health
// endpoint with getenv, so a configuration that leaves one unusable stops the
// orchestrator before it starts anything.
func loadConfig(path string, getenv func(string) string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	var config Config
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("failed to parse config JSON: %w", err)
	}

	for i, service := range config.Services {
		// A disabled service's endpoint may name variables that only the
		// deployments running it set.
		if !service.Enabled {
			continue
		}
		resolved, err := resolveService(service, getenv)
		if err != nil {
			return nil, err
		}
		config.Services[i] = resolved
	}

	return &config, nil
}

// resolveService fills in the fields of service that loadConfig derives from
// its configuration.
func resolveService(service Service, getenv func(string) string) (Service, error) {
	if service.RunOnce && (service.HealthEndpoint != "" || service.HealthTimeout != "") {
		return Service{}, fmt.Errorf("service %s: a run_once step has no health check; its exit status is its outcome", service.Name)
	}
	service.healthTimeout = defaultHealthTimeout
	if service.HealthTimeout != "" {
		timeout, err := time.ParseDuration(service.HealthTimeout)
		if err != nil {
			return Service{}, fmt.Errorf("service %s: health_timeout: %w", service.Name, err)
		}
		if timeout <= 0 {
			return Service{}, fmt.Errorf("service %s: health_timeout %q is not positive", service.Name, service.HealthTimeout)
		}
		service.healthTimeout = timeout
	}
	if service.HealthEndpoint != "" {
		healthURL, err := resolveEndpoint(service.HealthEndpoint, getenv)
		if err != nil {
			return Service{}, fmt.Errorf("service %s: health_endpoint: %w", service.Name, err)
		}
		service.healthURL = healthURL
	}
	return service, nil
}

type Config struct {
	Services []Service `json:"services"`
	Build    Build     `json:"build"`
}

type Service struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Path    string `json:"path"`
	Enabled bool   `json:"enabled"`
	Entry   string `json:"entry,omitempty"`
	Output  string `json:"output"`
	// Args are passed to the binary after its own path.
	Args           []string `json:"args,omitempty"`
	Dependencies   []string `json:"dependencies,omitempty"`
	HealthEndpoint string   `json:"health_endpoint,omitempty"`
	// HealthTimeout is how long the service has, once started, to pass its
	// health check before it is reported unhealthy: a Go duration such as
	// "90s". Empty means defaultHealthTimeout.
	HealthTimeout string `json:"health_timeout,omitempty"`
	// RunOnce marks a step that runs to completion rather than a service that
	// keeps running, such as the database migration. It is started once, the
	// services that depend on it start once it exits with status 0, and any
	// other exit, or a failure to start it, stops the orchestrator. It is
	// never restarted, never asked to stop, and has no health check.
	RunOnce bool `json:"run_once,omitempty"`

	// healthURL and healthTimeout are HealthEndpoint, with its variables
	// expanded, and HealthTimeout, parsed, as set by resolveService.
	// healthURL is empty when the service has no health endpoint.
	healthURL     string
	healthTimeout time.Duration
}

// serviceTypeBinary marks a service the build does not produce: a prebuilt
// binary that the packager installs beside the others (the Caddy edge, in the
// container image). A package that did not install it runs without it.
const serviceTypeBinary = "binary"

// servicesToRun returns the enabled services, minus prebuilt binaries that are
// not installed. Those are skipped with a warning rather than retried forever:
// a release archive has no edge, and runs its services directly.
func servicesToRun(baseDir string, config *Config, logger *slog.Logger, reporter *statusReporter) []Service {
	var out []Service
	for _, service := range config.Services {
		if !service.Enabled {
			continue
		}
		if service.Type == serviceTypeBinary {
			binaryPath := filepath.Join(baseDir, binaryFileName(service))
			if _, err := os.Stat(binaryPath); err != nil {
				logger.Warn("Skipping service: its prebuilt binary is not installed", "service", service.Name, "path", binaryPath)
				reporter.service(service.Name, StatusSkipped, 0, "prebuilt binary not installed")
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
func binaryFileName(service Service) string {
	if runtime.GOOS == "windows" {
		return service.Output + ".exe"
	}
	return service.Output
}

// serviceArgv is the argument vector a service is started with.
func serviceArgv(binaryPath string, service Service) []string {
	return append([]string{binaryPath}, service.Args...)
}

type Build struct {
	OutputDir string   `json:"output_dir"`
	Targets   []string `json:"targets"`
}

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

// defaultHealthTimeout is how long a starting service with a health endpoint
// has to pass its check, unless its health_timeout says otherwise, before it
// is reported unhealthy and its dependents start anyway.
const defaultHealthTimeout = 30 * time.Second

// stopGracePeriod is how long the services have, after the orchestrator is
// asked to stop, to exit on their own before whatever is left is killed. A
// host that stops the engine must allow more than this before it kills the
// container.
const stopGracePeriod = 25 * time.Second

// dependentStopPeriod is the part of stopGracePeriod the services that depend
// on others get to themselves, before the services they depend on are asked
// to stop. It must cover the workflow engine's Stop (DefaultStopDrainTimeout
// plus DefaultStopSettleTimeout in workflow/internal/engine/engine.go), which
// records through db-proxy the runs it could not finish, and the run
// recorder's drain after it (DefaultRecorderDrainTimeout in
// workflow/async_run_recorder.go). What is left of
// stopGracePeriod must cover db-proxy's final flush of module storage to its
// replica (closeTimeout in db/app/services/module_storage_service.go); a kill
// mid-flush loses the writes since the last sync. The connectors host's
// default shutdown deadline (shutdownDeadlineMs in
// connectors/src/config/host.ts) is longer than this: a connectors stop that
// drags on may find the bus and db-proxy gone.
const dependentStopPeriod = 8 * time.Second

// exitRecordPeriod bounds how long StopAll waits, once it has killed what was
// left, for the supervisor's goroutines to record and report each exit. A
// killed process exits at once unless the OS cannot reap it; the bound keeps
// such a process from holding the orchestrator open.
const exitRecordPeriod = 5 * time.Second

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
	Service Service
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

	clock        clock
	startProcess processStarter
	checkHealth  func(ctx context.Context, endpoint string) bool
	// httpClient makes the health checks; one client, so they reuse
	// connections.
	httpClient *http.Client
	reporter   *statusReporter
	childIO    childIO
}

// childIO is what the services inherit from the orchestrator: what their
// standard streams are connected to, and their environment. The zero value
// shares the orchestrator's own.
type childIO struct {
	// stdin replaces the orchestrator's stdin for the services when set.
	stdin *os.File
	// outputDirectory, when set, receives each service's stdout and stderr in
	// a file of its own instead of the orchestrator's.
	outputDirectory string
	// envOverrides are set in each service's environment over the
	// orchestrator's own (see serviceEnvironment).
	envOverrides map[string]string
	// ports are the ports the services are told to listen on, reported with
	// ready. Nil reports none.
	ports *ResolvedPorts
}

// NewSupervisor returns a supervisor of no services yet. reporter may be nil,
// to report nothing.
func NewSupervisor(baseDir string, logger *slog.Logger, reporter *statusReporter, serviceIO childIO) *Supervisor {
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
		clock:         systemClock{},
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

// AddService adds a service that resolveService has resolved.
func (s *Supervisor) AddService(service Service) {
	if service.healthTimeout <= 0 {
		panic(fmt.Sprintf("service %s was added without being resolved", service.Name))
	}
	s.services[service.Name] = &ServiceProcess{
		Service:       service,
		healthURL:     service.healthURL,
		healthTimeout: service.healthTimeout,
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

// StopAll stops the services in waves, in reverse dependency order, and kills
// whatever is still running once the grace period is over. It returns once
// every service's exit has been reported, so the caller's own final status
// comes after them.
//
// A service shutting down still has work to write down and announce, and it
// can do neither after the database proxy and the bus have gone, so each
// service is asked to stop only once every service that depends on it has
// exited (see stopWaves). The waves before the last share the dependent stop
// period; the last, the services everything else depends on, has what is
// left of the grace period.
//
// A run-once step is never asked to stop: cut off partway, a migration can
// leave a half-applied schema. It has until the end of the grace period to
// finish, and is killed only then.
func (s *Supervisor) StopAll() {
	deadline := s.clock.Now().Add(s.config.stopGracePeriod)
	s.mu.Lock()
	s.stopping = true
	s.stopDeadline = deadline
	s.mu.Unlock()
	s.cancel()

	waves := s.stopWaves()
	dependentsDeadline := s.clock.Now().Add(s.config.dependentStopPeriod)
	for i, wave := range waves {
		s.signalStop(wave)
		waveDeadline := dependentsDeadline
		if i == len(waves)-1 {
			waveDeadline = deadline
		}
		s.waitForExit(wave, waveDeadline)
	}
	s.waitForExit(s.serviceNames(), deadline)

	for name, serviceProcess := range s.services {
		if process := s.process(serviceProcess); process != nil {
			s.logger.Warn("Service did not exit within the grace period, killing it", "service", name)
			process.Kill()
		}
	}

	s.waitForGoroutines()
}

// stopWaves groups the services that are asked to stop, run-once steps left
// out, so that each wave holds only services whose dependents are all in
// earlier waves. A service's wave is how long the longest chain of services
// depending on it is: services nothing depends on come first, the services
// everything rests on (db-proxy, the message bus) last. A dependency on a
// run-once step does not count: a step is not running once its dependents
// have started, so it needs nothing kept up for it.
func (s *Supervisor) stopWaves() [][]string {
	dependents := make(map[string][]string)
	for name, serviceProcess := range s.services {
		if serviceProcess.Service.RunOnce {
			continue
		}
		for _, dependency := range serviceProcess.Service.Dependencies {
			dependents[dependency] = append(dependents[dependency], name)
		}
	}

	depth := make(map[string]int)
	visiting := make(map[string]bool)
	var depthOf func(name string) int
	depthOf = func(name string) int {
		if known, ok := depth[name]; ok {
			return known
		}
		if visiting[name] {
			// GetStartupOrder refuses a cycle before any service starts. Were
			// one here anyway, its members share a wave rather than the
			// shutdown failing and leaving the engine running.
			return 0
		}
		visiting[name] = true
		deepest := 0
		for _, dependent := range dependents[name] {
			deepest = max(deepest, depthOf(dependent)+1)
		}
		visiting[name] = false
		depth[name] = deepest
		return deepest
	}

	var waves [][]string
	for _, name := range s.serviceNames() {
		if s.services[name].Service.RunOnce {
			continue
		}
		wave := depthOf(name)
		for len(waves) <= wave {
			waves = append(waves, nil)
		}
		waves[wave] = append(waves[wave], name)
	}
	return waves
}

// serviceNames is every service's name, sorted.
func (s *Supervisor) serviceNames() []string {
	names := make([]string, 0, len(s.services))
	for name := range s.services {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// waitForGoroutines waits up to the exit record period for the supervisor's
// goroutines to end. It uses the wall clock rather than s.clock: what it waits
// for is the OS reaping killed processes.
func (s *Supervisor) waitForGoroutines() {
	done := make(chan struct{})
	go func() {
		s.goroutines.Wait()
		close(done)
	}()
	timer := time.NewTimer(s.config.exitRecordPeriod)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		s.logger.Warn("Services were killed but their exits were not recorded in time", "waited", s.config.exitRecordPeriod)
	}
}

// process is the service's running process, or nil.
func (s *Supervisor) process(serviceProcess *ServiceProcess) serviceHandle {
	s.mu.Lock()
	defer s.mu.Unlock()
	return serviceProcess.Cmd
}

// signalStop asks each named service that is running to stop.
func (s *Supervisor) signalStop(names []string) {
	for _, name := range names {
		process := s.process(s.services[name])
		if process == nil {
			continue
		}
		s.requestStop(name, process)
	}
}

// requestStop asks a service's process to stop, and kills it when it cannot
// be asked.
func (s *Supervisor) requestStop(name string, process serviceHandle) {
	s.logger.Info("Stopping service", "service", name)
	if err := process.RequestStop(); err != nil {
		s.logger.Warn("Could not ask service to stop, killing it", "service", name, "error", err)
		process.Kill()
	}
}

// stopLateStart stops a process that was started while StopAll was already
// under way, as StopAll does: a stop request (none to a run-once step), then a
// kill at the deadline. The
// phase of StopAll that would have signalled it may have looked before it
// existed, so it cannot be left to StopAll.
func (s *Supervisor) stopLateStart(serviceProcess *ServiceProcess, process serviceHandle, deadline time.Time) {
	name := serviceProcess.Service.Name
	if !serviceProcess.Service.RunOnce {
		s.requestStop(name, process)
	}
	running := func() bool { return s.process(serviceProcess) == process }
	for running() && s.clock.Now().Before(deadline) {
		s.clock.Sleep(context.Background(), s.config.stopPollInterval)
	}
	if running() {
		s.logger.Warn("Service did not exit within the grace period, killing it", "service", name)
		process.Kill()
	}
}

// waitForExit returns once none of the named services is running, or at the
// deadline.
func (s *Supervisor) waitForExit(names []string, deadline time.Time) {
	// s.ctx is already cancelled while stopping.
	for s.anyRunning(names) && s.clock.Now().Before(deadline) {
		s.clock.Sleep(context.Background(), s.config.stopPollInterval)
	}
}

func (s *Supervisor) anyRunning(names []string) bool {
	for _, name := range names {
		if s.process(s.services[name]) != nil {
			return true
		}
	}
	return false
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
					s.reporter.failure(service.Name, fmt.Sprintf("failed to start: %v", err))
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

// updateHealth moves a running service between starting, healthy and
// unhealthy by its health check, or straight to healthy once started when it
// has none. An unhealthy service is still checked, and becomes healthy again
// when its check passes.
func (s *Supervisor) updateHealth(serviceProcess *ServiceProcess) {
	service := serviceProcess.Service
	healthURL := serviceProcess.healthURL
	if service.RunOnce {
		// A step is starting while it runs; recordExit settles its outcome.
		return
	}

	s.mu.Lock()
	process := serviceProcess.Cmd
	status := serviceProcess.Status
	lastHealth := serviceProcess.LastHealth
	s.mu.Unlock()
	if process == nil {
		return
	}

	switch {
	case status == StatusStarting && healthURL == "":
		if s.transition(serviceProcess, process, StatusStarting, StatusHealthy) {
			s.logger.Info("Service started (no health check)", "service", service.Name)
		}
	case status == StatusStarting:
		if s.checkHealth(s.ctx, healthURL) {
			if s.transition(serviceProcess, process, StatusStarting, StatusHealthy) {
				s.logger.Info("Service is healthy", "service", service.Name)
			}
		} else if s.clock.Now().Sub(lastHealth) > serviceProcess.healthTimeout {
			if s.transition(serviceProcess, process, StatusStarting, StatusUnhealthy) {
				s.logger.Warn("Service health check timeout, starting its dependents anyway", "service", service.Name, "endpoint", healthURL)
			}
		}
	case status == StatusHealthy && healthURL != "":
		if !s.checkHealth(s.ctx, healthURL) {
			if s.transition(serviceProcess, process, StatusHealthy, StatusUnhealthy) {
				s.logger.Warn("Service became unhealthy", "service", service.Name)
			}
		} else {
			s.mu.Lock()
			serviceProcess.LastHealth = s.clock.Now()
			s.mu.Unlock()
		}
	case status == StatusUnhealthy && healthURL != "":
		if s.checkHealth(s.ctx, healthURL) {
			if s.transition(serviceProcess, process, StatusUnhealthy, StatusHealthy) {
				s.logger.Info("Service is healthy", "service", service.Name)
			}
		}
	}
}

// transition moves the service from one status to another, unless its
// process has changed or its status has moved on since the caller looked: a
// health check that passes just as the process exits must not mark the
// stopped service healthy. It reports the change and, the first time every
// service is healthy, that the engine is ready.
//
// Status events about a service are emitted under s.mu, with the change they
// report, so they go out in the order the changes were made: a health check
// passing as the process exits cannot be reported after its stopped event.
// The reporter's lock is only ever taken inside s.mu, never the other way.
func (s *Supervisor) transition(serviceProcess *ServiceProcess, process serviceHandle, from ServiceStatus, to ServiceStatus) bool {
	s.mu.Lock()
	if serviceProcess.Cmd != process || serviceProcess.Status != from {
		s.mu.Unlock()
		return false
	}
	serviceProcess.Status = to
	if to == StatusHealthy {
		serviceProcess.LastHealth = s.clock.Now()
	}
	s.reporter.service(serviceProcess.Service.Name, to, process.Pid(), "")
	nowReady := s.reportReadyLocked()
	s.mu.Unlock()

	if nowReady {
		s.logger.Info("All services are healthy")
	}
	return true
}

// reportReadyLocked reports that the engine is ready, the first time every
// service counts towards it, and says whether it did.
func (s *Supervisor) reportReadyLocked() bool {
	if s.readyReported {
		return false
	}
	for _, serviceProcess := range s.services {
		if !serviceProcess.Status.countsTowardsReady() {
			return false
		}
	}
	s.readyReported = true
	s.reporter.ready(s.childIO.ports)
	return true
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
		Env:   serviceEnvironment(os.Environ(), s.childIO.envOverrides),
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
	s.reporter.service(service.Name, StatusStarting, process.Pid(), "")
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
		s.reporter.service(service.Name, StatusCompleted, process.Pid(), exit.description)
		nowReady = s.reportReadyLocked()
	} else {
		serviceProcess.Status = StatusStopped
		s.reporter.service(service.Name, StatusStopped, process.Pid(), exit.description)
	}
	if failed {
		s.reporter.failure(service.Name, fmt.Sprintf("run-once step failed: %s", exit.description))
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

// childFiles are the stdin, stdout and stderr a service starts with, and a
// function that closes the ones opened for it.
func (s *Supervisor) childFiles(serviceName string) ([]*os.File, func(), error) {
	stdin := os.Stdin
	if s.childIO.stdin != nil {
		stdin = s.childIO.stdin
	}
	if s.childIO.outputDirectory == "" {
		return []*os.File{stdin, os.Stdout, os.Stderr}, func() {}, nil
	}

	if err := os.MkdirAll(s.childIO.outputDirectory, 0o755); err != nil {
		return nil, nil, fmt.Errorf("create service output directory: %w", err)
	}
	path := filepath.Join(s.childIO.outputDirectory, childOutputFileName(serviceName))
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

// resolveEndpoint fills ${NAME} and ${NAME:-default} in a health endpoint
// from getenv, so services.json can follow a port the deployment configures,
// and checks that the result is an absolute http(s) URL. A variable that is
// unset or empty takes its default; one without a default is an error rather
// than an empty port, which would only show as a check that never passes.
func resolveEndpoint(endpoint string, getenv func(string) string) (string, error) {
	var unset []string
	expanded := os.Expand(endpoint, func(reference string) string {
		name, fallback, hasDefault := strings.Cut(reference, ":-")
		if value := getenv(name); value != "" {
			return value
		}
		if !hasDefault {
			unset = append(unset, name)
		}
		return fallback
	})
	if len(unset) > 0 {
		return "", fmt.Errorf("%q uses %s, which is unset and has no default", endpoint, strings.Join(unset, ", "))
	}

	parsed, err := url.Parse(expanded)
	if err != nil {
		return "", fmt.Errorf("%q expands to %q, which is not a URL: %w", endpoint, expanded, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("%q expands to %q, which is not an http or https URL", endpoint, expanded)
	}
	if parsed.Hostname() == "" || strings.HasSuffix(parsed.Host, ":") {
		return "", fmt.Errorf("%q expands to %q, which has no host or an empty port", endpoint, expanded)
	}
	return expanded, nil
}

// checkHealthOverHTTP reports whether a GET of endpoint answers 200. A
// cancelled ctx ends the request at once.
func (s *Supervisor) checkHealthOverHTTP(ctx context.Context, endpoint string) bool {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		s.logger.Warn("Health endpoint is not a valid request", "endpoint", endpoint, "error", err)
		return false
	}
	response, err := s.httpClient.Do(request)
	if err != nil {
		return false
	}
	defer response.Body.Close()

	return response.StatusCode == http.StatusOK
}

// engineSecretSpecs lists the secrets every service that reads one refuses to
// start without, so each is resolved, and generated on first run, by the
// orchestrator.
func engineSecretSpecs() []SecretSpec {
	return []SecretSpec{
		{Name: "barkloader-key", EnvKey: "WOOFX3_BARKLOADER_KEY", ConfigKey: "barkloaderKey", Kind: SecretToken},
		{Name: "scene-manager-token-secret", EnvKey: "WOOFX3_SCENE_MANAGER_TOKEN_SECRET", ConfigKey: "sceneManagerTokenSecret", Kind: SecretToken},
		{Name: "messagebus-token", EnvKey: "WOOFX3_MESSAGEBUS_TOKEN", ConfigKey: "messagebusToken", Kind: SecretToken},
		{Name: "db-proxy-token", EnvKey: "WOOFX3_DB_PROXY_TOKEN", ConfigKey: "dbProxyToken", Kind: SecretToken},
		{Name: "secrets-key", EnvKey: "WOOFX3_SECRETS_KEY", ConfigKey: "secretsKey", Kind: SecretAESKey},
	}
}
