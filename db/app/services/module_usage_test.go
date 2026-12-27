package services

import (
	"context"
	"log/slog"
	"testing"

	"github.com/google/uuid"
	client "github.com/wolfymaster/woofx3/clients/db"
	"github.com/wolfymaster/woofx3/db/database/models"
	repo "github.com/wolfymaster/woofx3/db/database/repository"
)

// A module's own command and workflow go with it, so neither keeps it from
// being uninstalled. The streamer's do.
func TestCheckModuleResourceUsage_CountsOnlyWhatStaysBehind(t *testing.T) {
	svc, db := newPublishingModuleSvc(t)
	refs := repo.NewResourceReferenceRepository(db)
	groups, permissions := repo.NewGroupRepository(db), repo.NewPermissionRepository(db)
	commands := NewCommandService(repo.NewCommandRepository(db), refs, repo.NewCommandPermissionRepository(db),
		permissions, groups, newTestEnforcer(t, db), nil, slog.New(slog.DiscardHandler))

	module := mustCreateModule(t, svc, moduleRequest("spotify", "Spotify Songs", "1.0.0"))
	const function = "spotify:function:pick"
	if err := db.Create(&models.ModuleResource{
		ID: uuid.New(), ModuleID: uuid.MustParse(module.Id), ResourceType: "function",
		ManifestID: "pick", ResourceName: function, OriginalVersion: "1.0.0", CurrentVersion: "1.0.0",
	}).Error; err != nil {
		t.Fatalf("record the function: %v", err)
	}
	if err := refs.ReplaceEdgesForSource(context.Background(), "workflow", uuid.New(), []models.ResourceReference{{
		ID: uuid.New(), SourceType: "workflow", SourceID: uuid.New(), SourceName: "spotify/greet",
		SourceCreatedByType: "MODULE", SourceCreatedByRef: "spotify", TargetType: "function", TargetName: function,
	}}); err != nil {
		t.Fatalf("record the module's workflow: %v", err)
	}
	create := func(name, ownerType, ownerRef string) {
		t.Helper()
		if _, err := commands.CreateCommand(context.Background(), &client.CreateCommandRequest{
			Command: name, Enabled: true, CreatedByType: ownerType, CreatedByRef: ownerRef, Visibility: "public",
			ActionsJson: `[{"id":"a","action":"function","function":"` + function + `"}]`,
		}); err != nil {
			t.Fatalf("create !%s: %v", name, err)
		}
	}
	usedBy := func() []string {
		t.Helper()
		res, err := svc.CheckModuleResourceUsage(context.Background(), &client.CheckModuleResourceUsageRequest{ModuleId: module.Id})
		if err != nil {
			t.Fatalf("check usage: %v", err)
		}
		var names []string
		for _, resource := range res.InUse {
			for _, source := range resource.UsedBy {
				names = append(names, source.SourceName)
			}
		}
		return names
	}

	create("sr", "MODULE", "spotify")
	if names := usedBy(); len(names) != 0 {
		t.Errorf("the module's own %v keep it installed", names)
	}
	create("song", "", "")
	if names := usedBy(); len(names) != 1 || names[0] != "!song" {
		t.Errorf("used by %v, want only the streamer's !song", names)
	}
}
