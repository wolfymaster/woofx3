package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	client "github.com/wolfymaster/woofx3/clients/db"
	"github.com/wolfymaster/woofx3/common/logging"
	"github.com/wolfymaster/woofx3/common/runtime"
	"github.com/wolfymaster/woofx3/common/runtime/monitor"
	"github.com/wolfymaster/woofx3/common/runtime/service"
	"github.com/wolfymaster/woofx3/db/app/middleware"
	"github.com/wolfymaster/woofx3/db/app/routes"
	"github.com/wolfymaster/woofx3/db/app/services"
	"github.com/wolfymaster/woofx3/db/app/workers"
	"github.com/wolfymaster/woofx3/db/config"
	"github.com/wolfymaster/woofx3/db/database"
)

func main() {
	env, err := runtime.LoadRuntimeEnv(nil)
	if err != nil {
		panic("failed to load runtime env for logging: " + err.Error())
	}

	sharedLogger, err := logging.New(logging.Config{
		ServiceName:             "db",
		LogDirectory:            strings.TrimSpace(env["WOOFX3_ROOT_PATH"]) + "/logs",
		AllowRuntimeLevelChange: true,
	})
	if err != nil {
		panic("failed to initialize logger: " + err.Error())
	}
	defer sharedLogger.Close()
	logger := sharedLogger.Slog()

	workersConfig, err := workers.LoadConfig()
	if err != nil {
		logger.Error("db-proxy cannot start", "error", err)
		sharedLogger.Close()
		os.Exit(1)
	}
	ids := database.RandomIDs{}
	now := func() time.Time { return time.Now().UTC() }
	app := NewDatabaseApp(&DatabaseAppConfig{Logger: logger, IDs: ids, Now: now, Workers: workersConfig})
	natsSvc := service.NewNATS(logger, "nats", "messagebus").WithMetrics(logging.Meter(), logging.ShortDurationBucketsSeconds())
	natsMonitor := monitor.NewNATS("nats", natsSvc, "db", monitor.HeartbeatSubject, 15*time.Second, logger)
	dbEnvConfig := &config.DatabaseEnvConfig{}

	rt, err := runtime.NewRuntime(&runtime.RuntimeConfig{
		Application: app,
		EnvConfig:   dbEnvConfig,
		RuntimeInit: func(ctx context.Context, application runtime.Application) error {
			logger.Info("Database runtime initializing")

			appCtx := application.Context()
			cfg := runtime.GetConfig[*config.DatabaseEnvConfig](appCtx)
			databaseURL := cfg.DatabaseURL
			httpHost := cfg.DatabaseProxyHost
			httpPort := cfg.DatabaseProxyPort
			// Checked before anything connects: a bad token or limit stops the start.
			serverConfig, err := cfg.HTTPServer()
			if err != nil {
				return err
			}
			serviceAuth, err := middleware.NewServiceAuth(cfg.DbProxyToken, cfg.AllowedHosts(), logger)
			if err != nil {
				return err
			}

			if cfg.LogLevel != "" {
				var parsedLevel slog.Level
				if err := parsedLevel.UnmarshalText([]byte(cfg.LogLevel)); err == nil {
					if err := sharedLogger.SetLevel(parsedLevel); err != nil {
						logger.Warn("Failed to set runtime log level", "error", err, "level", cfg.LogLevel)
					}
				} else {
					logger.Warn("Invalid log level in config", "error", err, "level", cfg.LogLevel)
				}
			}

			databaseSvc := services.NewDatabaseService(databaseURL, logger, ids)
			if err := application.Register("database", databaseSvc); err != nil {
				return err
			}

			storageSvc := services.NewModuleStorageService(services.ModuleStorageConfig{
				Path:            runtime.ResolveDataPath(cfg.StoragePath),
				ReplicaURL:      cfg.StorageReplicaURL,
				AccessKeyID:     cfg.StorageReplicaAccessKeyID,
				SecretAccessKey: cfg.StorageReplicaSecretAccessKey,
			}, logger)
			if err := application.Register(services.ModuleStorageServiceName, storageSvc); err != nil {
				return err
			}

			if err := application.Register("nats", natsSvc); err != nil {
				return err
			}

			workerSvc := services.NewWorkerService(logger, databaseSvc, natsSvc, ids, workersConfig)
			if err := application.Register("workers", workerSvc); err != nil {
				return err
			}

			rpcMetrics, err := client.NewRPCMetrics(logging.Meter(), client.RPCServer, logging.ShortDurationBucketsSeconds())
			if err != nil {
				return err
			}
			httpSvc, err := services.NewHTTPServerService(app, httpHost, httpPort, serverConfig, serviceAuth, logger, routes.SetupAllRoutes)
			if err != nil {
				return err
			}
			httpSvc.WithRPCMetrics(rpcMetrics)
			if err := application.Register("http", httpSvc); err != nil {
				return err
			}

			return nil
		},
		RuntimeTerminate: func(ctx context.Context, application runtime.Application) error {
			logger.Info("Database runtime terminating")
			return nil
		},
		HealthMonitor: natsMonitor,
		Logger:        logger,
	})

	if err != nil {
		panic("failed to create runtime: " + err.Error())
	}

	rt.Start()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	<-sigChan

	logger.Info("Shutting down database service")

	if err := rt.Stop(); err != nil {
		logger.Error("Shutdown error", "error", err)
		os.Exit(1)
	}

	logger.Info("Database service stopped")
}
