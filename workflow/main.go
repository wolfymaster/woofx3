package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	barkloader "github.com/wolfymaster/woofx3/clients/barkloader"
	db "github.com/wolfymaster/woofx3/clients/db"
	"github.com/wolfymaster/woofx3/common/logging"
	"github.com/wolfymaster/woofx3/common/runtime"
	"github.com/wolfymaster/woofx3/common/runtime/monitor"
	"github.com/wolfymaster/woofx3/common/runtime/service"
)

// dbProxyCallerName is how workflow names itself to db-proxy, which puts it on
// its query logs.
const dbProxyCallerName = "workflow"

func main() {
	env, err := runtime.LoadRuntimeEnv(nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to load runtime env for logging: %v\n", err)
		os.Exit(1)
	}

	sharedLogger, err := logging.New(logging.Config{
		ServiceName:  "workflow",
		LogDirectory: strings.TrimSpace(env["WOOFX3_ROOT_PATH"]) + "/logs",
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to initialize logger: %v\n", err)
		os.Exit(1)
	}
	defer sharedLogger.Close()
	logger := sharedLogger.Slog()
	slogAdapter := &SlogAdapter{logger: logger}

	// Messagebus (does not depend on config values)
	natsSvc := service.NewNATS(logger, "nats", "messagebus").WithMetrics(logging.Meter(), logging.ShortDurationBucketsSeconds())
	// Workflows resolve system canonical ids (woofx3:action:alert and
	// siblings) as soon as they load, and those rows exist only once
	// barkloader has installed the bundled modules. Waiting on its readiness
	// turns a transient resolve failure on a cold start into a slower start.
	natsMonitor := monitor.NewNATS("nats", natsSvc, "workflow", monitor.HeartbeatSubject, 15*time.Second, slogAdapter).
		WaitFor("barkloader")

	// Create application shell; db clients are wired in RuntimeInit after config is loaded.
	app := NewWorkflowApp(logger)

	rt, err := runtime.NewRuntime(&runtime.RuntimeConfig{
		Application: app,
		EnvConfig:   &WorkflowEnvConfig{},
		RuntimeInit: func(ctx context.Context, application runtime.Application) error {
			logger.Info("Workflow runtime initializing")

			appCtx := application.Context()
			cfg := runtime.GetConfig[*WorkflowEnvConfig](appCtx)

			logger.Info("config",
				"barkloaderWsUrl", cfg.BarkloaderWsURL,
				"databaseProxyUrl", cfg.DatabaseProxyURL,
			)

			turnTimeout, err := cfg.orderedTurnTimeout()
			if err != nil {
				return err
			}
			app.engine.SetOrderedTurnTimeout(turnTimeout)

			retention, err := cfg.runRetention()
			if err != nil {
				return err
			}
			if err := app.engine.SetRetention(retention); err != nil {
				return err
			}

			if err := app.engine.SetMetrics(logging.Meter(), logging.ShortDurationBucketsSeconds(), logging.LongDurationBucketsSeconds()); err != nil {
				return err
			}

			// Database
			dbProxyToken, err := cfg.dbProxyToken()
			if err != nil {
				return err
			}
			dbTimeout, err := cfg.dbRequestTimeout()
			if err != nil {
				return err
			}
			rpcMetrics, err := db.NewRPCMetrics(logging.Meter(), db.RPCClient, logging.ShortDurationBucketsSeconds())
			if err != nil {
				return err
			}
			httpClient, err := db.WithServiceToken(newDBHTTPClient(dbTimeout), dbProxyToken, dbProxyCallerName)
			if err != nil {
				return err
			}
			httpClient = db.WithTracePropagation(db.WithRPCMetrics(httpClient, rpcMetrics))
			factHTTPClient, err := db.WithServiceToken(newFactHTTPClient(), dbProxyToken, dbProxyCallerName)
			if err != nil {
				return err
			}
			factHTTPClient = db.WithTracePropagation(db.WithRPCMetrics(factHTTPClient, rpcMetrics))
			dbClient := db.NewDbProxyClient(cfg.DatabaseProxyURL, httpClient)
			// The alert, viewer fact and database record services are not on DbProxyClient,
			// which predates them.
			alertClient := db.NewAlertServiceProtobufClient(cfg.DatabaseProxyURL, httpClient)
			factClient := db.NewViewerFactServiceProtobufClient(cfg.DatabaseProxyURL, factHTTPClient)
			recordClient := db.NewDatabaseRecordServiceProtobufClient(cfg.DatabaseProxyURL, httpClient)
			dbProxyService := service.NewDbProxyService(dbClient, true)
			logger.Info("Database client configured", "url", cfg.DatabaseProxyURL)

			if err := application.Register("db", dbProxyService); err != nil {
				return err
			}

			// Barkloader
			barkloaderConfig := barkloader.DefaultConfig(cfg.BarkloaderWsURL, logger)
			barkloaderConfig.Token = cfg.BarkloaderKey
			barkloaderService := service.NewBarkloaderService(
				barkloader.New(*barkloaderConfig),
				false,
			)
			logger.Info("Barkloader service configured", "url", cfg.BarkloaderWsURL)

			if err := application.Register("barkloader", barkloaderService); err != nil {
				return err
			}

			// Messagebus
			if err := application.Register("nats", natsSvc); err != nil {
				return err
			}

			// Wire runtime services into the application now that config is loaded
			// and the post-config services have been constructed. natsSvc was
			// constructed pre-config in main(); the others are local to this scope.
			app.SetServices(natsSvc, barkloaderService, dbClient, alertClient, factClient, recordClient, cfg.SceneManagerURL)

			runRecorder, err := newAsyncRunRecorder(dbClient.Workflow, defaultRecorderConfig(), logger, time.Now)
			if err != nil {
				return err
			}
			app.SetRunRecorder(runRecorder)

			return nil
		},
		RuntimeTerminate: func(ctx context.Context, application runtime.Application) error {
			logger.Info("Workflow runtime terminating")
			return nil
		},
		HealthMonitor: natsMonitor,
		Logger:        slogAdapter,
	})

	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to create runtime: %v\n", err)
		os.Exit(1)
	}

	rt.Start()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	<-sigChan

	logger.Info("Shutting down workflow service")

	if err := rt.Stop(); err != nil {
		logger.Error("Shutdown error", "error", err)
		os.Exit(1)
	}

	logger.Info("Workflow service stopped")
}

// newDBHTTPClient is the client every db proxy service but the fact service
// shares. Its timeout caps each request, the definition lists included, so a
// db proxy that stops answering surfaces as an error rather than a caller
// waiting forever.
func newDBHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout}
}

// newFactHTTPClient is the fact service's own HTTP client. Fact writes run on
// every bus delivery a definition matches, concurrently across subscriptions,
// so the pool keeps more idle connections per host than the default two
// rather than opening a new connection per write. The timeout backstops the
// per-call contexts; it must outlast the definition list's.
func newFactHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = 16
	return &http.Client{Transport: transport, Timeout: reconcileListTimeout + 5*time.Second}
}
