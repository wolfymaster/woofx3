package routes

import (
	"net/http"

	"github.com/wolfymaster/woofx3/db/app/middleware"
	"github.com/wolfymaster/woofx3/db/app/types"
)

// SetupAllRoutes registers all application routes with the provided mux
func SetupAllRoutes(mux *http.ServeMux, app *types.App, casbinMiddleware *middleware.CasbinMiddleware) error {
	PingRoutes(mux, app)
	UserRoutes(mux, app)
	WorkflowRoutes(mux, app, casbinMiddleware)
	PermissionRoutes(mux, app)
	SettingsRoutes(mux, app)
	CommandRoutes(mux, app, casbinMiddleware)
	GroupRoutes(mux, app, casbinMiddleware)
	if err := ModuleRoutes(mux, app); err != nil {
		return err
	}
	ModuleRemovalRoutes(mux, app)
	ModuleSettingRoutes(mux, app)
	StorageRoutes(mux, app)
	if err := ClientRoutes(mux, app); err != nil {
		return err
	}
	SceneRoutes(mux, app, casbinMiddleware)
	OverlayTokenRoutes(mux, app, casbinMiddleware)
	if err := AlertRoutes(mux, app, casbinMiddleware); err != nil {
		return err
	}
	WidgetStatusRoutes(mux, app, casbinMiddleware)
	SceneEventRoutes(mux, app, casbinMiddleware)
	ResourceRoutes(mux, app, casbinMiddleware)
	StreamSessionRoutes(mux, app, casbinMiddleware)
	UserEventRoutes(mux, app, casbinMiddleware)
	StreamGaugeRoutes(mux, app, casbinMiddleware)
	ViewerFactRoutes(mux, app, casbinMiddleware)
	UserPageSubmissionRoutes(mux, app, casbinMiddleware)
	if err := DatabaseRecordRoutes(mux, app); err != nil {
		return err
	}
	LocalUISettingRoutes(mux, app, casbinMiddleware)
	if err := WorkflowGroupRoutes(mux, app, casbinMiddleware); err != nil {
		return err
	}
	return nil
}
