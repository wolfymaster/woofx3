package routes

import (
	"net/http"

	client "github.com/wolfymaster/woofx3/clients/db"
	svc "github.com/wolfymaster/woofx3/db/app/services"
	types "github.com/wolfymaster/woofx3/db/app/types"
	repo "github.com/wolfymaster/woofx3/db/database/repository"
)

// ModuleRemovalRoutes registers the ModuleRemovalService Twirp handler. Casbin
// is not applied, as for modules: barkloader and the api service call it, and
// the api authenticates its own callers.
func ModuleRemovalRoutes(mux *http.ServeMux, app *types.App) {
	modules := repo.NewModuleRepository(app.Db, app.IDs, app.Now)
	references := repo.NewResourceReferenceRepository(app.Db)
	commands := svc.NewCommandService(
		repo.NewCommandRepository(app.Db),
		references,
		repo.NewCommandPermissionRepository(app.Db),
		repo.NewPermissionRepository(app.Db),
		repo.NewGroupRepository(app.Db),
		app.Casbin,
		app.EventPublisher,
		app.Logger,
	)
	service := svc.NewModuleRemovalService(
		app.Db,
		repo.NewWorkflowRepository(app.Db, app.IDs),
		modules,
		commands,
		references,
		app.EventPublisher,
		app.ModuleStorage,
		app.Logger,
		svc.NewSegmentReconciler(repo.NewViewerFactRepository(app.Db), repo.NewViewerSegmentRepository(app.Db), modules),
	)
	handler := client.NewModuleRemovalServiceServer(service)
	mux.Handle(handler.PathPrefix(), handler)
}
