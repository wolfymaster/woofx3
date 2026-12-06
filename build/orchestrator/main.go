package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	woofx3config "github.com/wolfymaster/woofx3/common/config"
	"github.com/wolfymaster/woofx3/common/logging"

	"orchestrator/internal/clock"
	"orchestrator/internal/config"
	"orchestrator/internal/datadir"
	"orchestrator/internal/ports"
	"orchestrator/internal/secrets"
	"orchestrator/internal/status"
	"orchestrator/internal/supervisor"
)

func main() {
	execPath, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to get executable path: %v\n", err)
		os.Exit(1)
	}
	baseDir := filepath.Dir(execPath)

	options, err := status.ParseOptions(os.Args[1:], os.Getenv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Invalid arguments: %v\n", err)
		os.Exit(2)
	}

	logDirectory := filepath.Join(baseDir, "logs")
	loggingConfig := logging.Config{
		ServiceName:  "orchestrator",
		LogDirectory: logDirectory,
	}
	if options.StatusToStdout {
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

	reporter, err := status.NewReporter(options, os.Stdout, clock.System{}, logger)
	if err != nil {
		fatalExit(sharedLogger, nil, "Failed to open the status output", err)
	}
	defer reporter.Close()

	logger.Info("Starting orchestrator", "baseDir", baseDir)

	// The reader starts before the ports are claimed: a supervisor answers
	// a held port through stdin, and closing stdin must stop the
	// orchestrator while it holds.
	var reader *status.CommandReader
	if options.ExitOnStdinEOF {
		reader = status.StartCommandReader(os.Stdin, logger)
	}

	configPath := filepath.Join(baseDir, "services.json")
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		configPath = config.FindFile(baseDir)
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
	engineSecrets, err := secrets.ResolveSecrets(secrets.EngineSpecs(), sources, stateDir, rand.Reader, logger)
	if err != nil {
		fatalExit(sharedLogger, reporter, "Failed to resolve the engine secrets", err)
	}

	portStore := ports.NewBrowserSourcePortFile(stateDir)
	resolution, err := ports.ResolvePorts(config.RuntimeGetenv(sources, nil), ports.LoopbackOpener{}, portStore)
	if err != nil {
		fatalExit(sharedLogger, reporter, "Failed to resolve the service ports", err)
	}
	claim := ports.NewPortClaim(ports.LoopbackOpener{}, ports.NewPortOwnerFinder(), portStore, reporter, logger,
		func(key string) ports.PortSource { return ports.PinSource(sources, key) })
	claimCtx := context.Background()
	// A held port is only held when a supervisor reads the status and can
	// answer on stdin; otherwise it fails the boot.
	var decisions <-chan ports.PortCommand
	if reader != nil {
		claimCtx = reader.Context()
		if options.StatusToStdout {
			decisions = reader.Commands()
		}
	}
	if err := claim.ClaimHeld(claimCtx, &resolution, decisions); err != nil {
		if errors.Is(err, ports.ErrStoppedWhileHolding) {
			logger.Info("Standard input closed while holding for a port decision, exiting")
			reporter.Stopped()
			return
		}
		fatalExit(sharedLogger, reporter, "Failed to claim the service ports", err)
	}
	// The picked ports were released after picking and the claim may have
	// waited on the user, so they are checked again here, as late as they
	// can be: the health endpoints and the services' environment below are
	// built from them.
	if err := claim.ReclaimDynamic(claimCtx, &resolution); err != nil {
		fatalExit(sharedLogger, reporter, "Failed to claim the service ports", err)
	}
	logger.Info("Resolved the service ports", "ports", resolution.Ports)

	// The health endpoints expand the resolved ports, so they check the
	// ports the services are told to listen on.
	serviceConfig, err := config.Load(configPath, config.RuntimeGetenv(sources, resolution.Env))
	if err != nil {
		fatalExit(sharedLogger, reporter, "Failed to load configuration", err)
	}

	envOverrides, err := supervisor.MergeEnvOverrides(engineSecrets, resolution.Env)
	if err != nil {
		fatalExit(sharedLogger, reporter, "Failed to build the services' environment", err)
	}
	serviceIO := supervisor.ChildIO{EnvOverrides: envOverrides, Ports: &resolution.Ports}
	if options.StatusToStdout {
		serviceIO.OutputDirectory = logging.ResolveLogDirectory(logDirectory)
	}
	if options.ExitOnStdinEOF {
		// The services must not read the stdin whose EOF stops the
		// orchestrator, nor keep it open.
		devNull, err := os.Open(os.DevNull)
		if err != nil {
			fatalExit(sharedLogger, reporter, "Failed to open the null device", err)
		}
		defer devNull.Close()
		serviceIO.Stdin = devNull
	}
	services := supervisor.NewSupervisor(baseDir, logger, reporter, serviceIO)

	toRun := supervisor.ServicesToRun(baseDir, serviceConfig, logger, reporter)
	for _, service := range toRun {
		services.AddService(service)
	}

	if len(toRun) == 0 {
		logger.Info("No enabled services found, exiting")
		reporter.Stopped()
		return
	}

	orderedServices, err := services.GetStartupOrder()
	if err != nil {
		fatalExit(sharedLogger, reporter, "Failed to resolve service dependencies", err)
	}

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	// Nil channels never deliver, so without a reader only a signal or a
	// failed step ends the wait.
	var stdinClosed <-chan struct{}
	var lateCommands <-chan ports.PortCommand
	if reader != nil {
		stdinClosed = reader.Context().Done()
		lateCommands = reader.Commands()
	}

	if err := supervisor.BindServicesToOrchestratorLifetime(); err != nil {
		// The services still run and still stop with the orchestrator; only
		// an orchestrator that is killed outright leaves them behind.
		logger.Warn("Services will outlive the orchestrator if it is killed", "error", err)
	}

	logger.Info("Starting services in dependency order", "count", len(orderedServices))
	services.StartInOrder(orderedServices)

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
		case runOnceFailure = <-services.RunOnceFailed():
			logger.Error("A run-once step failed, stopping services", "error", runOnceFailure)
			break waitForStop
		case command := <-lateCommands:
			logger.Warn("Ignoring a supervisor command: no decision is pending", "command", command)
		}
	}

	services.StopAll()
	if runOnceFailure == nil {
		// A step can fail just as a signal arrives, and select may take the
		// signal; the failure still decides the exit.
		select {
		case runOnceFailure = <-services.RunOnceFailed():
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
	reporter.Stopped()
}

// fatalExit reports a fatal failure and terminates. os.Exit skips deferred
// closers, so the logger and the status output are flushed here before the
// process goes away.
func fatalExit(logger *logging.Logger, reporter *status.Reporter, message string, err error) {
	var conflict *ports.PortConflictError
	if errors.As(err, &conflict) {
		logger.Error(message, "error", err)
		reporter.PortFailure(fmt.Sprintf("%s: %v", message, err), conflict.Diagnosis)
	} else if err != nil {
		logger.Error(message, "error", err)
		reporter.Failure("", fmt.Sprintf("%s: %v", message, err))
	} else {
		logger.Error(message)
		reporter.Failure("", message)
	}
	reporter.Close()
	logger.Close()
	os.Exit(1)
}
