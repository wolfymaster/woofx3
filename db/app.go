package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
	gormadapter "github.com/casbin/gorm-adapter/v3"
	"github.com/nats-io/nats.go"
	"gorm.io/gorm"

	"github.com/wolfymaster/woofx3/common/runtime"
	"github.com/wolfymaster/woofx3/db/app/secrets"
	svc "github.com/wolfymaster/woofx3/db/app/services"
	"github.com/wolfymaster/woofx3/db/app/types"
	outbox "github.com/wolfymaster/woofx3/db/app/workers"
	"github.com/wolfymaster/woofx3/db/config"
	"github.com/wolfymaster/woofx3/db/database"
	"github.com/wolfymaster/woofx3/db/database/repository"
)

type DatabaseAppConfig struct {
	Logger *slog.Logger
	// IDs and Now are the process-wide id source and clock; every repository
	// built from the App shares them with the database connection.
	IDs     database.IDSource
	Now     func() time.Time
	Workers outbox.Config
}

type DatabaseApp struct {
	*runtime.BaseApplication
	logger          *slog.Logger
	ids             database.IDSource
	now             func() time.Time
	workers         outbox.Config
	db              *gorm.DB
	moduleStorage   *sql.DB
	casbin          *casbin.Enforcer
	natsConn        *nats.Conn
	eventCache      *outbox.EventCache
	publisherWorker *outbox.PublisherWorker
	ackWorker       *outbox.AckWorker
	cleanupWorker   *outbox.CleanupWorker
	metricsWorker   *outbox.MetricsWorker
	eventPublisher  *outbox.EventPublisher
	secrets         *secrets.Box
	settingSeal     *secrets.SettingSeal
}

func NewDatabaseApp(cfg *DatabaseAppConfig) *DatabaseApp {
	if cfg.IDs == nil || cfg.Now == nil {
		panic("database app: id source and clock are required")
	}
	return &DatabaseApp{
		BaseApplication: runtime.NewBaseApplication(),
		logger:          cfg.Logger,
		ids:             cfg.IDs,
		now:             cfg.Now,
		workers:         cfg.Workers,
	}
}

func (a *DatabaseApp) App() *types.App {
	return &types.App{
		ModuleStorage:   a.moduleStorage,
		Casbin:          a.casbin,
		Db:              a.db,
		IDs:             a.ids,
		Now:             a.now,
		Logger:          a.logger,
		Workers:         a.workers,
		NATSConn:        a.natsConn,
		EventCache:      a.eventCache,
		PublisherWorker: a.publisherWorker,
		AckWorker:       a.ackWorker,
		CleanupWorker:   a.cleanupWorker,
		MetricsWorker:   a.metricsWorker,
		EventPublisher:  a.eventPublisher,
		Secrets:         a.secrets,
		SettingSeal:     a.settingSeal,
	}
}

func (a *DatabaseApp) ModuleStorage() *sql.DB {
	return a.moduleStorage
}

func (a *DatabaseApp) Casbin() *casbin.Enforcer {
	return a.casbin
}

func (a *DatabaseApp) Db() *gorm.DB {
	return a.db
}

func (a *DatabaseApp) EventCache() *outbox.EventCache {
	return a.eventCache
}

func (a *DatabaseApp) Init(ctx context.Context) error {
	a.logger.Info("Initializing database application")

	cfg := runtime.GetConfig[*config.DatabaseEnvConfig](a.Context())
	secretBox, err := secrets.NewBox(cfg.SecretsKey)
	if err != nil {
		return err
	}
	a.secrets = secretBox
	settingSeal, err := secrets.NewSettingSeal(secretBox, svc.SealedSettingKeys())
	if err != nil {
		return err
	}
	a.settingSeal = settingSeal

	services := a.Context().Services

	// Type-safe service access without casting - thanks to generics!
	if databaseSvc, ok := services["database"]; ok {
		if typedSvc, ok := databaseSvc.(interface{ Client() *gorm.DB }); ok {
			a.db = typedSvc.Client()
		} else {
			a.logger.Warn("Database service does not implement Client() *gorm.DB")
		}
	}

	// Init runs only once every service has connected, so module storage is
	// open here; without it the storage routes would serve a nil pool.
	storageSvc, ok := services[svc.ModuleStorageServiceName].(interface{ Client() *sql.DB })
	if !ok || storageSvc.Client() == nil {
		return errors.New("module storage is not open")
	}
	a.moduleStorage = storageSvc.Client()

	if natsSvc, ok := services["nats"]; ok {
		if typedSvc, ok := natsSvc.(interface{ Connection() *nats.Conn }); ok {
			a.natsConn = typedSvc.Connection()
		} else {
			a.logger.Warn("NATS service does not implement Connection() *nats.Conn")
		}
	}

	if workerSvc, ok := services["workers"]; ok {
		if typedSvc, ok := workerSvc.(interface {
			EventCache() *outbox.EventCache
			EventPublisher() *outbox.EventPublisher
		}); ok {
			a.eventCache = typedSvc.EventCache()
			a.eventPublisher = typedSvc.EventPublisher()
		} else {
			a.logger.Warn("Workers service does not implement required interface")
		}
	}

	if a.db != nil {
		// The built-in groups are part of the command-permission contract,
		// so db-proxy does not serve requests until they exist.
		if err := svc.SeedBuiltInGroups(repository.NewGroupRepository(a.db)); err != nil {
			a.logger.Error("Failed to seed built-in groups", "error", err)
			return err
		}

		// Before serving, so no caller reads a credential setting that is
		// still plain text from before its key was sealed.
		sealed, err := svc.SealPlaintextSettings(repository.NewSettingRepository(a.db), a.settingSeal)
		if err != nil {
			a.logger.Error("Failed to seal stored credential settings", "error", err)
			return err
		}
		if sealed > 0 {
			a.logger.Info("Sealed stored credential settings", "count", sealed)
		}

		// Before serving, so no plain-text secret stays at rest and
		// ValidateClient finds a hash for every client, including one an
		// older release created on this schema after a rollback.
		hashed, err := svc.HashStoredClientSecrets(repository.NewClientRepository(a.db), a.logger)
		if err != nil {
			a.logger.Error("Failed to hash stored client secrets", "error", err)
			return err
		}
		if hashed > 0 {
			a.logger.Info("Hashed stored client secrets", "count", hashed)
		}

		casbinEnforcer, err := a.initCasbin(a.db)
		if err != nil {
			a.logger.Error("Failed to initialize Casbin", "error", err)
			return err
		}
		a.casbin = casbinEnforcer
		a.logger.Info("Casbin initialized successfully")

		// Before serving, so the commander's first listing of commands
		// already sees the workflow each one runs.
		commands := svc.NewCommandService(
			repository.NewCommandRepository(a.db),
			repository.NewResourceReferenceRepository(a.db),
			repository.NewCommandPermissionRepository(a.db),
			repository.NewPermissionRepository(a.db),
			repository.NewGroupRepository(a.db),
			a.casbin,
			a.eventPublisher,
			a.logger,
		)
		linked, failed := commands.LinkCommandWorkflows(ctx)
		if linked > 0 || failed > 0 {
			a.logger.Info("Linked commands to workflows", "linked", linked, "failed", failed)
		}

		// Not fatal: the record only informs an uninstall, a scene's next save
		// writes it again, and a stream must not stay down over one scene.
		if err := svc.SyncSceneReferences(ctx, repository.NewSceneRepository(a.db), repository.NewResourceReferenceRepository(a.db)); err != nil {
			a.logger.Error("Failed to record what some scenes use; an uninstall may not list them", "error", err)
		}

		// Not fatal: a stream must not stay down over what one module left off.
		modules := repository.NewModuleRepository(a.db, a.ids, a.now)
		if err := svc.NewModuleRemovalService(
			a.db,
			repository.NewWorkflowRepository(a.db, a.ids),
			modules,
			commands,
			repository.NewResourceReferenceRepository(a.db),
			a.eventPublisher,
			a.moduleStorage,
			a.logger,
			svc.NewSegmentReconciler(repository.NewViewerFactRepository(a.db), repository.NewViewerSegmentRepository(a.db), modules),
		).RestoreWaitingItems(ctx); err != nil {
			a.logger.Error("Failed to switch on some of what waited for an installed module", "error", err)
		}

		// Before merging, which leaves held workflows apart and so relies on
		// every saved state being right.
		repaired, err := svc.RepairHeldWorkflows(a.db, a.eventPublisher, a.logger)
		if err != nil {
			a.logger.Error("Failed to check the saved states of grouped workflows", "error", err)
			return err
		}
		if repaired > 0 {
			a.logger.Info("Repaired the saved states of grouped workflows", "count", repaired)
		}

		merged, unmerged := svc.MergeOwnWorkflows(
			repository.NewWorkflowRepository(a.db, database.RandomIDs{}),
			a.db,
			a.eventPublisher,
			repository.NewResourceReferenceRepository(a.db),
		)
		if merged > 0 || unmerged > 0 {
			a.logger.Info("Merged workflows sharing a trigger", "merged", merged, "failed", unmerged)
		}
	}

	return nil
}

func (a *DatabaseApp) Logger() *slog.Logger {
	return a.logger
}

func (a *DatabaseApp) NATSConn() *nats.Conn {
	return a.natsConn
}

func (a *DatabaseApp) Run(ctx context.Context) error {
	a.logger.Info("Running database application")

	<-ctx.Done()
	return nil
}

func (a *DatabaseApp) Terminate(ctx context.Context) error {
	a.logger.Info("Terminating database application")

	return nil
}

func (a *DatabaseApp) initCasbin(db *gorm.DB) (*casbin.Enforcer, error) {
	adapter, err := gormadapter.NewAdapterByDBUseTableName(db, "", "permissions")
	if err != nil {
		return nil, err
	}

	modelString, err := config.GetCasbinModelString()
	if err != nil {
		return nil, err
	}

	modelObj, err := model.NewModelFromString(modelString)
	if err != nil {
		return nil, err
	}

	enforcer, err := casbin.NewEnforcer(modelObj, adapter)
	if err != nil {
		return nil, err
	}

	return enforcer, nil
}
