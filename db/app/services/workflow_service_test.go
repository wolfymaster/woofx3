package services

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/google/uuid"
	"github.com/twitchtv/twirp"
	client "github.com/wolfymaster/woofx3/clients/db"
	"github.com/wolfymaster/woofx3/db/database"
	"github.com/wolfymaster/woofx3/db/database/models"
	repo "github.com/wolfymaster/woofx3/db/database/repository"
	"gorm.io/gorm"
)

// newWorkflowTestService backs the workflow service with an in-memory SQLite
// database migrated by the real SQLite chain, so the module upsert runs
// against the schema production has.
func newWorkflowTestService(t *testing.T) (client.WorkflowService, *gorm.DB) {
	t.Helper()
	db := openEmptySQLite(t)
	// One connection: each new :memory: connection is a separate database.
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("sql db: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	if err := gormigrate.New(db, gormigrate.DefaultOptions, sqliteChain(t)).Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return NewWorkflowService(repo.NewWorkflowRepository(db, database.RandomIDs{}), repo.NewCommandRepository(db), db, nil, nil), db
}

func createWorkflow(t *testing.T, svc client.WorkflowService, req *client.CreateWorkflowRequest) *client.Workflow {
	t.Helper()
	if req.TriggerJson == "" {
		req.TriggerJson = `{"type":"event","event":"bits.cheered"}`
	}
	res, err := svc.CreateWorkflow(context.Background(), req)
	if err != nil {
		t.Fatalf("create workflow %q: %v", req.Name, err)
	}
	return res.Workflow
}

// Installing a module should leave it working: its bundled workflows go live
// without the streamer finding and switching on each one.
func TestCreateWorkflow_ModuleWorkflowIsEnabledOnInstall(t *testing.T) {
	svc, _ := newWorkflowTestService(t)
	wf := createWorkflow(t, svc, &client.CreateWorkflowRequest{
		Name:          "woofx3_hype_board/Hype Board: count cheers",
		Enabled:       true,
		CreatedByType: "MODULE",
		CreatedByRef:  "woofx3_hype_board",
		ManifestId:    "count-cheers",
	})
	if !wf.Enabled {
		t.Fatal("a module's bundled workflow was created disabled")
	}
}

// A workflow someone is authoring stays inert until they switch it on, even
// if the request asks for it enabled.
func TestCreateWorkflow_UserWorkflowStartsDisabled(t *testing.T) {
	svc, _ := newWorkflowTestService(t)
	wf := createWorkflow(t, svc, &client.CreateWorkflowRequest{
		Name:    "my cheer alert",
		Enabled: true,
	})
	if wf.Enabled {
		t.Fatal("a user-authored workflow was created enabled")
	}
}

// Upgrading a module registers its workflows again. A streamer who switched
// one off must not find it back on after the upgrade.
func TestCreateWorkflow_ModuleUpgradeKeepsStreamersToggle(t *testing.T) {
	svc, _ := newWorkflowTestService(t)
	register := func() *client.Workflow {
		return createWorkflow(t, svc, &client.CreateWorkflowRequest{
			Name:          "woofx3_hype_board/Hype Board: count cheers",
			Enabled:       true,
			CreatedByType: "MODULE",
			CreatedByRef:  "woofx3_hype_board",
			ManifestId:    "count-cheers",
		})
	}
	first := register()
	off := false
	if _, err := svc.UpdateWorkflow(context.Background(), &client.UpdateWorkflowRequest{
		Id:      first.Id,
		Enabled: &off,
	}); err != nil {
		t.Fatalf("switch workflow off: %v", err)
	}

	second := register()
	if second.Id != first.Id {
		t.Fatalf("upgrade duplicated the workflow: %s -> %s", first.Id, second.Id)
	}
	if second.Enabled {
		t.Fatal("the upgrade reported the workflow enabled while the stored row stays disabled")
	}
	got, err := svc.GetWorkflow(context.Background(), &client.GetWorkflowRequest{Id: first.Id})
	if err != nil {
		t.Fatalf("get workflow: %v", err)
	}
	if got.Workflow.Enabled {
		t.Fatal("a module upgrade switched the streamer's disabled workflow back on")
	}
}

func backdateWorkflow(t *testing.T, db *gorm.DB, id string, at time.Time) {
	t.Helper()
	err := db.Model(&models.WorkflowDefinition{}).
		Where("id = ?", id).
		UpdateColumns(map[string]any{"created_at": at, "updated_at": at}).Error
	if err != nil {
		t.Fatalf("backdate workflow: %v", err)
	}
}

func getWorkflow(t *testing.T, svc client.WorkflowService, id string) *client.Workflow {
	t.Helper()
	resp, err := svc.GetWorkflow(context.Background(), &client.GetWorkflowRequest{Id: id})
	if err != nil {
		t.Fatalf("get workflow: %v", err)
	}
	return resp.Workflow
}

// A workflow reports when it was made and last written, and a write moves only
// the second, so a reader can tell a newer copy of a workflow from an older one.
func TestWorkflowService_ReportsWhenAWorkflowWasMadeAndLastWritten(t *testing.T) {
	svc, db := newWorkflowTestService(t)
	created := createWorkflow(t, svc, &client.CreateWorkflowRequest{Name: "my cheer alert"})
	earlier := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	backdateWorkflow(t, db, created.Id, earlier)

	before := getWorkflow(t, svc, created.Id)
	if !before.CreatedAt.AsTime().Equal(earlier) || !before.UpdatedAt.AsTime().Equal(earlier) {
		t.Fatalf("times not reported: created %v, updated %v", before.CreatedAt.AsTime(), before.UpdatedAt.AsTime())
	}

	if _, err := svc.UpdateWorkflow(context.Background(), &client.UpdateWorkflowRequest{Id: created.Id, Name: "renamed"}); err != nil {
		t.Fatalf("update workflow: %v", err)
	}
	after := getWorkflow(t, svc, created.Id)
	if !after.CreatedAt.AsTime().Equal(earlier) {
		t.Fatalf("a write moved the creation time to %v", after.CreatedAt.AsTime())
	}
	if !after.UpdatedAt.AsTime().After(earlier) {
		t.Fatalf("a write left the update time at %v", after.UpdatedAt.AsTime())
	}
}

// A module's workflows are written by an upsert in raw SQL, which gorm does not
// stamp, so the upsert keeps the times itself.
func TestWorkflowService_ModuleReinstallMovesOnlyTheUpdateTime(t *testing.T) {
	svc, db := newWorkflowTestService(t)
	register := func() *client.Workflow {
		return createWorkflow(t, svc, &client.CreateWorkflowRequest{
			Name:          "woofx3_hype_board/Hype Board: count cheers",
			Enabled:       true,
			CreatedByType: "MODULE",
			CreatedByRef:  "woofx3_hype_board",
			ManifestId:    "count-cheers",
		})
	}
	first := register()
	if first.CreatedAt.AsTime().IsZero() || first.UpdatedAt.AsTime().IsZero() {
		t.Fatalf("install reported no times: created %v, updated %v", first.CreatedAt.AsTime(), first.UpdatedAt.AsTime())
	}
	earlier := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	backdateWorkflow(t, db, first.Id, earlier)

	second := register()
	if !second.CreatedAt.AsTime().Equal(earlier) {
		t.Fatalf("a reinstall moved the creation time to %v", second.CreatedAt.AsTime())
	}
	if !second.UpdatedAt.AsTime().After(earlier) {
		t.Fatalf("a reinstall left the update time at %v", second.UpdatedAt.AsTime())
	}
	stored := getWorkflow(t, svc, first.Id)
	if !stored.UpdatedAt.AsTime().Equal(second.UpdatedAt.AsTime()) {
		t.Fatalf("reinstall reported update time %v, row holds %v", second.UpdatedAt.AsTime(), stored.UpdatedAt.AsTime())
	}
}

func TestBuildWorkflowChangeData_CarriesTheWorkflowsTimes(t *testing.T) {
	created := time.Date(2026, 1, 2, 3, 4, 5, 600, time.UTC)
	updated := created.Add(time.Hour)
	data := buildWorkflowChangeData(&models.WorkflowDefinition{ID: uuid.New(), CreatedAt: created, UpdatedAt: updated}, nil)
	if data["created_at"] != "2026-01-02T03:04:05.0000006Z" || data["updated_at"] != "2026-01-02T04:04:05.0000006Z" {
		t.Fatalf("times not carried: %v, %v", data["created_at"], data["updated_at"])
	}
}

func moduleWorkflowRequest(moduleID, manifestID, event string) *client.CreateWorkflowRequest {
	return &client.CreateWorkflowRequest{
		Name:          moduleID + "/" + manifestID,
		Enabled:       true,
		CreatedByType: "MODULE",
		CreatedByRef:  moduleID,
		ManifestId:    manifestID,
		TriggerJson:   `{"$ref":"","type":"event","event":"` + event + `"}`,
	}
}

func triggerOrder(t *testing.T, wf *client.Workflow) *int {
	t.Helper()
	var trigger storedTrigger
	if err := json.Unmarshal([]byte(wf.GetTriggerJson()), &trigger); err != nil {
		t.Fatalf("read trigger: %v", err)
	}
	return trigger.Order
}

func TestCreateWorkflow_ModuleWorkflowsLineUpPerEvent(t *testing.T) {
	svc, _ := newWorkflowTestService(t)
	tests := []struct {
		moduleID, manifestID, event string
		want                        int
	}{
		{"credits", "cheers", "bits.cheered", 0},
		{"board", "cheers", "bits.cheered", 1},
		{"credits", "chatters", "chat.message.posted", 0},
	}
	for _, tt := range tests {
		t.Run(tt.moduleID+"/"+tt.manifestID, func(t *testing.T) {
			wf := createWorkflow(t, svc, moduleWorkflowRequest(tt.moduleID, tt.manifestID, tt.event))
			order := triggerOrder(t, wf)
			if order == nil || *order != tt.want {
				t.Fatalf("order = %v, want %d", order, tt.want)
			}
		})
	}
}

func TestCreateWorkflow_ModuleWorkflowFollowsTheStreamersOrderedTriggers(t *testing.T) {
	svc, _ := newWorkflowTestService(t)
	createWorkflow(t, svc, &client.CreateWorkflowRequest{
		Name:        "mine",
		TriggerJson: `{"type":"event","event":"bits.cheered","order":4}`,
	})
	wf := createWorkflow(t, svc, moduleWorkflowRequest("credits", "cheers", "bits.cheered"))
	if order := triggerOrder(t, wf); order == nil || *order != 5 {
		t.Fatalf("order = %v, want 5", order)
	}
}

func TestCreateWorkflow_ModuleUpgradeKeepsTheOrder(t *testing.T) {
	svc, _ := newWorkflowTestService(t)
	createWorkflow(t, svc, moduleWorkflowRequest("credits", "cheers", "bits.cheered"))
	createWorkflow(t, svc, moduleWorkflowRequest("board", "cheers", "bits.cheered"))

	upgraded := createWorkflow(t, svc, moduleWorkflowRequest("credits", "cheers", "bits.cheered"))
	if order := triggerOrder(t, upgraded); order == nil || *order != 0 {
		t.Fatalf("order after upgrade = %v, want 0", order)
	}
}

func TestCreateWorkflow_UserWorkflowGetsNoOrderOfItsOwn(t *testing.T) {
	svc, _ := newWorkflowTestService(t)
	wf := createWorkflow(t, svc, &client.CreateWorkflowRequest{Name: "mine"})
	if order := triggerOrder(t, wf); order != nil {
		t.Fatalf("order = %d, want none", *order)
	}
}

func TestCreateWorkflow_ModuleWorkflowWithUnreadableTriggerIsRefused(t *testing.T) {
	svc, _ := newWorkflowTestService(t)
	req := moduleWorkflowRequest("credits", "cheers", "bits.cheered")
	req.TriggerJson = "{"
	if _, err := svc.CreateWorkflow(context.Background(), req); err == nil {
		t.Fatal("expected the unreadable trigger to be refused")
	}
}

func hypeBoardWorkflow(step string) *client.CreateWorkflowRequest {
	return &client.CreateWorkflowRequest{
		Name:          "Hype Board: count cheers",
		Enabled:       true,
		CreatedByType: "MODULE",
		CreatedByRef:  "woofx3_hype_board",
		ManifestId:    "count-cheers",
		TriggerJson:   `{"type":"event","event":"bits.cheered"}`,
		StepsJson:     `[{"id":"` + step + `","type":"action"}]`,
	}
}

func TestCreateWorkflow_ModuleUpgradeReplacesOnlyWhatTheStreamerLeftAlone(t *testing.T) {
	off := false
	for name, tc := range map[string]struct {
		edit *client.UpdateWorkflowRequest
		kept bool
	}{
		"untouched":       {},
		"switched off":    {edit: &client.UpdateWorkflowRequest{Enabled: &off}},
		"steps changed":   {edit: &client.UpdateWorkflowRequest{StepsJson: `[{"id":"mine","type":"action"}]`}, kept: true},
		"trigger changed": {edit: &client.UpdateWorkflowRequest{TriggerJson: `{"type":"event","event":"tip.received"}`}, kept: true},
		"renamed":         {edit: &client.UpdateWorkflowRequest{Name: "Cheers!"}, kept: true},
		"saved as it was": {edit: &client.UpdateWorkflowRequest{StepsJson: `[ { "type": "action", "id": "v1" } ]`}},
	} {
		t.Run(name, func(t *testing.T) {
			svc, _ := newWorkflowTestService(t)
			first := createWorkflow(t, svc, hypeBoardWorkflow("v1"))
			if tc.edit != nil {
				tc.edit.Id = first.Id
				if _, err := svc.UpdateWorkflow(context.Background(), tc.edit); err != nil {
					t.Fatalf("edit: %v", err)
				}
			}
			before := getWorkflow(t, svc, first.Id)

			reported := createWorkflow(t, svc, hypeBoardWorkflow("v2"))

			after := getWorkflow(t, svc, first.Id)
			if reported.Id != first.Id || reported.StepsJson != after.StepsJson {
				t.Fatalf("reported %s %s, stored %s %s", reported.Id, reported.StepsJson, first.Id, after.StepsJson)
			}
			if tc.kept {
				if after.StepsJson != before.StepsJson || after.TriggerJson != before.TriggerJson || after.Name != before.Name {
					t.Fatalf("the upgrade replaced an edited workflow: %+v -> %+v", before, after)
				}
				return
			}
			if !strings.Contains(after.StepsJson, "v2") {
				t.Fatalf("the upgrade left an unedited workflow at %s", after.StepsJson)
			}
		})
	}
}

// Undoing an edit hands the workflow back to the module's upgrades.
func TestCreateWorkflow_ModuleUpgradeReachesAWorkflowPutBack(t *testing.T) {
	svc, _ := newWorkflowTestService(t)
	first := createWorkflow(t, svc, hypeBoardWorkflow("v1"))
	for _, steps := range []string{`[{"id":"mine","type":"action"}]`, hypeBoardWorkflow("v2").StepsJson} {
		if _, err := svc.UpdateWorkflow(context.Background(), &client.UpdateWorkflowRequest{Id: first.Id, StepsJson: steps}); err != nil {
			t.Fatalf("edit: %v", err)
		}
		createWorkflow(t, svc, hypeBoardWorkflow("v2"))
	}
	createWorkflow(t, svc, hypeBoardWorkflow("v3"))
	if got := getWorkflow(t, svc, first.Id).StepsJson; !strings.Contains(got, "v3") {
		t.Fatalf("steps = %s, want the module's v3", got)
	}
}

// A module installed before its version was kept: recording it afterwards lets
// an upgrade reach an untouched workflow and still spare an edited one.
func TestCreateWorkflow_RecordOnlyTellsAnOldInstallsEditsApart(t *testing.T) {
	for name, edited := range map[string]bool{"untouched": false, "edited": true} {
		t.Run(name, func(t *testing.T) {
			svc, db := newWorkflowTestService(t)
			first := createWorkflow(t, svc, hypeBoardWorkflow("v1"))
			if edited {
				if _, err := svc.UpdateWorkflow(context.Background(), &client.UpdateWorkflowRequest{Id: first.Id, StepsJson: `[{"id":"mine","type":"action"}]`}); err != nil {
					t.Fatalf("edit: %v", err)
				}
			}
			if err := db.Exec("UPDATE workflow_definitions SET module_content = ''").Error; err != nil {
				t.Fatalf("forget the module's version: %v", err)
			}
			before := getWorkflow(t, svc, first.Id)
			for _, version := range []string{"v1", "ignored: already known"} {
				record := hypeBoardWorkflow(version)
				record.RecordOnly = true
				if _, err := svc.CreateWorkflow(context.Background(), record); err != nil {
					t.Fatalf("record: %v", err)
				}
			}
			if after := getWorkflow(t, svc, first.Id); after.StepsJson != before.StepsJson || after.Revision != before.Revision {
				t.Fatalf("recording changed the workflow: %+v -> %+v", before, after)
			}

			createWorkflow(t, svc, hypeBoardWorkflow("v2"))

			if got := getWorkflow(t, svc, first.Id).StepsJson; strings.Contains(got, "v2") == edited {
				t.Fatalf("after the upgrade steps = %s", got)
			}
		})
	}
}

func TestCreateWorkflow_RecordOnlyCreatesNothing(t *testing.T) {
	svc, db := newWorkflowTestService(t)
	record := hypeBoardWorkflow("v1")
	record.RecordOnly = true
	if _, err := svc.CreateWorkflow(context.Background(), record); err != nil {
		t.Fatalf("record: %v", err)
	}
	var count int64
	if err := db.Model(&models.WorkflowDefinition{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("%d workflow(s) stored, err %v", count, err)
	}
	record.CreatedByType = "USER"
	_, err := svc.CreateWorkflow(context.Background(), record)
	var refused twirp.Error
	if !errors.As(err, &refused) || refused.Code() != twirp.InvalidArgument || refused.Meta("argument") != "created_by_type" {
		t.Fatalf("a streamer's workflow: err = %v, want created_by_type refused", err)
	}
}
