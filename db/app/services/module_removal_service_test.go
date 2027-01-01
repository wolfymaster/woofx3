package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/libtnb/sqlite"
	client "github.com/wolfymaster/woofx3/clients/db"
	"github.com/wolfymaster/woofx3/db/app/workers"
	"github.com/wolfymaster/woofx3/db/database"
	"github.com/wolfymaster/woofx3/db/database/models"
	repo "github.com/wolfymaster/woofx3/db/database/repository"
	"gorm.io/gorm"
)

const (
	keepIt        = client.RemovalAction_REMOVAL_ACTION_KEEP
	keepWithout   = client.RemovalAction_REMOVAL_ACTION_KEEP_WITHOUT_STEPS
	removeIt      = client.RemovalAction_REMOVAL_ACTION_REMOVE
	hypeKey       = "hype:1.0.0:abc"
	hypeSound     = "modules/hype/abc/assets/horn blast.mp3"
	followTrigger = `{"type":"event","event":"user.followed"}`
	chatStep      = `{"id":"chat","type":"action","action":"chat.reply","parameters":{"message":"hi"}}`
	hypeStep      = `{"id":"boost","type":"action","action":"function","$ref":"hype:action:boost","function":"hype:function:boost","dependsOn":["chat"]}`
)

// removalFixture is an engine with the module "hype" installed, on the schema
// production has.
type removalFixture struct {
	t         *testing.T
	db        *gorm.DB
	storage   *sql.DB
	svc       *moduleRemovalService
	workflows client.WorkflowService
	modules   *moduleService
}

func newRemovalFixture(t *testing.T) *removalFixture {
	t.Helper()
	_, db := newWorkflowTestService(t)
	if err := db.Exec("PRAGMA foreign_keys = ON").Error; err != nil {
		t.Fatalf("foreign keys: %v", err)
	}
	storageDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	storage, err := storageDB.DB()
	if err != nil {
		t.Fatalf("storage db: %v", err)
	}
	storage.SetMaxOpenConns(1)
	if err := EnsureStorageSchema(context.Background(), storage); err != nil {
		t.Fatalf("storage schema: %v", err)
	}

	logger := slog.New(slog.DiscardHandler)
	publisher := workers.NewEventPublisher(repo.NewDbEventRepository(db), logger)
	refs := repo.NewResourceReferenceRepository(db)
	modules := repo.NewModuleRepository(db, database.RandomIDs{}, time.Now)
	groups := repo.NewGroupRepository(db)
	if err := SeedBuiltInGroups(groups); err != nil {
		t.Fatalf("seed groups: %v", err)
	}
	commandRepo := repo.NewCommandRepository(db)
	commands := NewCommandService(commandRepo, refs, repo.NewCommandPermissionRepository(db),
		repo.NewPermissionRepository(db), groups, newTestEnforcer(t, db), publisher, logger)
	f := &removalFixture{
		t: t, db: db, storage: storage,
		svc: NewModuleRemovalService(db, repo.NewWorkflowRepository(db, database.RandomIDs{}), modules, commands, refs, publisher, storage, logger,
			func(context.Context) error { return nil }),
		workflows: NewWorkflowService(repo.NewWorkflowRepository(db, database.RandomIDs{}), commandRepo, db, publisher, refs),
		modules:   newTestModuleService(t, modules, refs, repo.NewModuleResourceInstanceRepository(db), publisher, NewKindSettingsValidators()),
	}
	f.install("1.0.0")
	return f
}

func (f *removalFixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

// install registers what an install of the module does: the module, a trigger,
// one workflow and one command.
func (f *removalFixture) install(version string) {
	f.t.Helper()
	ctx := context.Background()
	_, err := f.modules.CreateModule(ctx, &client.CreateModuleRequest{
		Name: "Hype Board", ModuleId: "hype", ModuleKey: strings.Replace(hypeKey, "1.0.0", version, 1), Version: version, Manifest: "{}", CreatedByType: "USER",
	})
	f.must(err)
	_, err = f.modules.RegisterTriggers(ctx, &client.RegisterTriggersRequest{
		ModuleId: "hype", CreatedByType: "MODULE", CreatedByRef: "hype",
		Triggers: []*client.TriggerInput{{ManifestId: "full", Name: "Board full", Event: "hype.full", ConfigSchema: "[]", Transport: "eventbus"}},
	})
	f.must(err)
	_, err = f.workflows.CreateWorkflow(ctx, &client.CreateWorkflowRequest{
		Name: "hype/Big tip " + version, StepsJson: "[" + chatStep + "]", TriggerJson: followTrigger,
		CreatedByType: "MODULE", CreatedByRef: "hype", ManifestId: "tip", Enabled: true,
	})
	f.must(err)
	command := &client.CreateCommandRequest{
		Command: "hype", ActionsJson: "[" + chatStep + "]", Enabled: true, Visibility: "public",
		CreatedByType: "MODULE", CreatedByRef: "hype", ManifestId: "hype-cmd",
	}
	// Barkloader only records a command whose steps another command holds.
	var kept int64
	f.must(f.db.Model(&models.Command{}).Where("additions LIKE '%hype-cmd%'").Count(&kept).Error)
	command.RecordOnly = kept > 0
	_, err = f.svc.commands.CreateCommand(ctx, command)
	f.must(err)
	_, err = f.svc.RestoreModuleItems(ctx, &client.RestoreModuleItemsRequest{ModuleId: "hype"})
	f.must(err)
}

// own makes a workflow the streamer switched on themselves.
func (f *removalFixture) own(name, steps, trigger string) string {
	f.t.Helper()
	wf := createWorkflow(f.t, f.workflows, &client.CreateWorkflowRequest{Name: name, StepsJson: steps, TriggerJson: trigger})
	on := true
	_, err := f.workflows.UpdateWorkflow(context.Background(), &client.UpdateWorkflowRequest{Id: wf.Id, Enabled: &on})
	f.must(err)
	return wf.Id
}

func (f *removalFixture) workflowNamed(name string) *models.WorkflowDefinition {
	f.t.Helper()
	var wf models.WorkflowDefinition
	f.must(f.db.Where("name = ?", name).First(&wf).Error)
	return &wf
}

func (f *removalFixture) workflow(id string) *client.Workflow {
	f.t.Helper()
	res, err := f.workflows.GetWorkflow(context.Background(), &client.GetWorkflowRequest{Id: id})
	f.must(err)
	return res.Workflow
}

func (f *removalFixture) count(model any) int64 {
	f.t.Helper()
	var n int64
	f.must(f.db.Model(model).Count(&n).Error)
	return n
}

func (f *removalFixture) plan() *client.PlanModuleRemovalResponse {
	f.t.Helper()
	plan, err := f.svc.PlanModuleRemoval(context.Background(), &client.PlanModuleRemovalRequest{ModuleId: "hype"})
	f.must(err)
	return plan
}

// remove removes the module, deciding by item name; an unnamed item is kept.
func (f *removalFixture) remove(decisions map[string]client.RemovalAction, change func(*client.RemoveModuleRequest)) error {
	f.t.Helper()
	req := &client.RemoveModuleRequest{ModuleId: "hype"}
	for _, item := range f.plan().Items {
		action, ok := decisions[item.Name]
		if !ok {
			action = keepIt
		}
		req.Decisions = append(req.Decisions, &client.RemovalDecision{Type: item.Type, Id: item.Id, Action: action})
	}
	if change != nil {
		change(req)
	}
	_, err := f.svc.RemoveModule(context.Background(), req)
	return err
}

func (f *removalFixture) edit(wf *models.WorkflowDefinition, steps string) {
	f.t.Helper()
	_, err := f.workflows.UpdateWorkflow(context.Background(), &client.UpdateWorkflowRequest{Id: wf.ID.String(), StepsJson: steps})
	f.must(err)
}

func TestRemoveModule_TakesWhatNobodyTouched(t *testing.T) {
	f := newRemovalFixture(t)
	own := f.own("Mine", "["+chatStep+"]", `{"type":"event","event":"channel.raided"}`)

	plan := f.plan()
	if len(plan.Items) != 0 || plan.Untouched != 3 {
		t.Fatalf("plan = %d items, %d untouched; want 0 and 3", len(plan.Items), plan.Untouched)
	}
	f.must(f.remove(nil, nil))

	for _, model := range []any{&models.Command{}, &models.Trigger{}, &models.Module{}} {
		if n := f.count(model); n != 0 {
			t.Errorf("%T: %d left", model, n)
		}
	}
	if n := f.count(&models.WorkflowDefinition{}); n != 1 || !f.workflow(own).Enabled {
		t.Errorf("%d workflows left; want only the streamer's own, still on", n)
	}
}

func TestPlanModuleRemoval_AsksAboutWhatIsTheStreamers(t *testing.T) {
	f := newRemovalFixture(t)
	f.edit(f.workflowNamed("hype/Big tip 1.0.0"), `[{"id":"chat","type":"action","action":"chat.reply","parameters":{"message":"mine"}}]`)
	f.own("Raid", "["+chatStep+","+hypeStep+"]", `{"type":"event","event":"channel.raided"}`)
	f.own("Finale", "["+chatStep+"]", `{"type":"event","event":"hype.full","$ref":"hype:trigger:full"}`)
	f.own("Reads it", "["+chatStep+","+hypeStep+`,{"id":"say","type":"action","action":"chat.reply","parameters":{"message":"${boost.level}"},"dependsOn":["boost"]}]`, `{"type":"event","event":"bits.cheered"}`)
	f.own("Alert", `[{"id":"a","type":"action","action":"alert","parameters":{"sound":"${woofx3_asset_url:`+hypeSound+`}","layout":{"widgets":{"w":{"widget":"hype:widget:meter"}}}}}]`, `{"type":"event","event":"sub.new"}`)

	scene := &models.Scene{ID: uuid.New(), Name: "Main", Kind: models.SceneKindScene, LayoutJSON: "{}", BehaviorsJSON: "{}", InputsJSON: "[]",
		WidgetsJSON: `[{"id":"w","widgetCanonicalId":"hype:widget:meter","settings":{"html":"<img src=\"modules/hype/abc/a.png\">"}}]`}
	f.must(f.db.Create(scene).Error)

	plan := f.plan()
	if len(plan.Overlays) != 1 || !slices.Equal(plan.ShownFileKeys, []string{"modules/hype/abc/a.png"}) {
		t.Errorf("overlays %v, files %v; want the scene and its image", plan.Overlays, plan.ShownFileKeys)
	}
	got := map[string]string{}
	for _, item := range plan.Items {
		raw, err := json.Marshal([]any{item.FromModule, item.UsesTrigger, item.ModuleSteps, item.TotalSteps, item.ModuleWidgets, item.CanKeepWithoutSteps, item.FileKeys})
		f.must(err)
		got[item.Name] = string(raw)
	}
	want := map[string]string{
		"Big tip 1.0.0": `[true,false,0,1,0,false,null]`,
		"Raid":          `[false,false,1,2,0,true,null]`,
		"Finale":        `[false,true,0,1,0,false,null]`,
		"Reads it":      `[false,false,1,3,0,false,null]`,
		"Alert":         `[false,false,0,1,1,false,["` + hypeSound + `"]]`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("plan:\n got %v\nwant %v", got, want)
	}
}

func TestRemoveModule_RefusesUnlessEverythingIsDecided(t *testing.T) {
	f := newRemovalFixture(t)
	f.own("Raid", "["+chatStep+","+hypeStep+"]", followTrigger)
	f.own("Finale", "["+chatStep+"]", `{"type":"event","event":"hype.full","$ref":"hype:trigger:full"}`)
	before := f.count(&models.WorkflowDefinition{})

	for name, attempt := range map[string]func() error{
		"undecided": func() error {
			return f.remove(nil, func(r *client.RemoveModuleRequest) { r.Decisions = r.Decisions[:1] })
		},
		"cannot run without": func() error {
			return f.remove(map[string]client.RemovalAction{"Finale": keepWithout}, nil)
		},
	} {
		if err := attempt(); err == nil {
			t.Errorf("%s: removed", name)
		}
	}
	if after := f.count(&models.WorkflowDefinition{}); after != before || f.count(&models.Module{}) != 1 {
		t.Error("a refused removal changed something")
	}
}

func TestRemoveModule_KeptItemWaitsAndComesBack(t *testing.T) {
	f := newRemovalFixture(t)
	raid := f.own("Raid", "["+chatStep+","+hypeStep+"]", followTrigger)
	off := f.own("Off", "["+chatStep+","+hypeStep+"]", `{"type":"event","event":"bits.cheered"}`)
	no, yes := false, true
	_, err := f.workflows.UpdateWorkflow(context.Background(), &client.UpdateWorkflowRequest{Id: off, Enabled: &no})
	f.must(err)
	steps := f.workflow(raid).StepsJson

	f.must(f.remove(nil, nil))

	wf := f.workflow(raid)
	if wf.Enabled || len(wf.WaitingFor) != 1 || wf.WaitingFor[0].Name != "Hype Board" || wf.StepsJson != steps {
		t.Fatalf("kept = %+v; want it whole, off and waiting for Hype Board", wf)
	}
	if _, err := f.workflows.UpdateWorkflow(context.Background(), &client.UpdateWorkflowRequest{Id: raid, Enabled: &yes}); err == nil {
		t.Error("switched on without its module")
	}
	_, err = f.workflows.UpdateWorkflow(context.Background(), &client.UpdateWorkflowRequest{Id: raid, Name: "Raid!", Enabled: &no})
	f.must(err)

	f.install("2.0.0")
	if wf := f.workflow(raid); !wf.Enabled || len(wf.WaitingFor) != 0 {
		t.Errorf("after a reinstall = %+v; want it on again", wf)
	}
	if f.workflow(off).Enabled {
		t.Error("a workflow that was off came back on")
	}
}

func TestRestoreWaitingItems_OnlyForAnInstalledModule(t *testing.T) {
	f := newRemovalFixture(t)
	raid := f.own("Raid", "["+hypeStep+"]", followTrigger)
	f.must(f.remove(nil, nil))
	f.must(f.svc.RestoreWaitingItems(context.Background()))
	if f.workflow(raid).Enabled {
		t.Fatal("switched on without its module")
	}
	// An install that stopped before it restored anything.
	_, err := f.modules.CreateModule(context.Background(), &client.CreateModuleRequest{
		Name: "Hype Board", ModuleId: "hype", ModuleKey: hypeKey, Version: "1.0.0", Manifest: "{}", CreatedByType: "USER",
	})
	f.must(err)
	f.must(f.svc.RestoreWaitingItems(context.Background()))
	if wf := f.workflow(raid); !wf.Enabled || len(wf.WaitingFor) != 0 {
		t.Errorf("after a start = %+v; want it on again", wf)
	}
}

func TestRemoveModule_SucceedsOnceTheModuleIsGone(t *testing.T) {
	f := newRemovalFixture(t)
	f.svc.reconcileSegments = func(context.Context) error { return errors.New("no segments") }
	f.must(f.remove(nil, nil))
}

func TestUpdateWorkflow_StaysOffOnceItNoLongerNeedsTheModule(t *testing.T) {
	f := newRemovalFixture(t)
	raid := f.own("Raid", "["+chatStep+","+hypeStep+"]", followTrigger)
	f.must(f.remove(nil, nil))
	_, err := f.workflows.UpdateWorkflow(context.Background(), &client.UpdateWorkflowRequest{Id: raid, StepsJson: "[" + chatStep + "]"})
	f.must(err)
	if wf := f.workflow(raid); wf.Enabled || len(wf.WaitingFor) != 0 {
		t.Errorf("= %+v; want it off and free to switch on", wf)
	}
}

func TestRemoveModule_KeepWithoutSteps(t *testing.T) {
	f := newRemovalFixture(t)
	raid := f.own("Raid", "["+chatStep+","+hypeStep+`,{"id":"end","type":"action","action":"wait","dependsOn":["boost"]}]`, followTrigger)
	f.must(f.remove(map[string]client.RemovalAction{"Raid": keepWithout}, nil))
	wf := f.workflow(raid)
	tasks, err := decodeMergeTasks(wf.StepsJson)
	f.must(err)
	if !wf.Enabled || len(tasks) != 2 || !slices.Equal(stringList(tasks[1]["dependsOn"]), []string{"chat"}) {
		t.Errorf("= on %t, steps %s; want on, with the last step after chat", wf.Enabled, wf.StepsJson)
	}
}

func TestRemoveModule_KeptEditStandsInAfterReinstallAndSwaps(t *testing.T) {
	f := newRemovalFixture(t)
	mine := `[{"id":"chat","type":"action","action":"chat.reply","parameters":{"message":"mine"}}]`
	tip := f.workflowNamed("hype/Big tip 1.0.0")
	f.edit(tip, mine)
	var cmd models.Command
	f.must(f.db.First(&cmd, "command = ?", "hype").Error)
	_, err := f.svc.commands.UpdateCommand(context.Background(), &client.UpdateCommandRequest{
		Id: cmd.ID.String(), Command: "cuddle", Enabled: true, Visibility: "public", StepsJson: &mine,
	})
	f.must(err)

	f.must(f.remove(nil, nil))
	if wf := f.workflow(tip.ID.String()); !wf.Enabled || wf.CreatedByType != "USER" || wf.ManifestId != "" || wf.Name != "Big tip 1.0.0" {
		t.Fatalf("kept = %+v; want the streamer's own, still on", wf)
	}

	f.install("2.0.0")
	if n := f.count(&models.WorkflowDefinition{}); n != 2 {
		t.Errorf("%d workflows after a reinstall; want the kept one and the command's", n)
	}
	if n := f.count(&models.Command{}); n != 1 {
		t.Errorf("%d commands after a reinstall; want 1", n)
	}
	versions, err := f.svc.ListModuleVersions(context.Background(), &client.ListModuleVersionsRequest{ModuleId: "hype"})
	f.must(err)
	if len(versions.Versions) != 2 || !versions.Versions[0].CanSwap || !versions.Versions[1].CanSwap {
		t.Fatalf("versions = %v; want both, swappable", versions.Versions)
	}

	for _, version := range versions.Versions {
		_, err := f.svc.UseModuleVersion(context.Background(), &client.UseModuleVersionRequest{ModuleId: "hype", Type: version.Type, Id: version.Id})
		f.must(err)
	}
	if wf := f.workflow(tip.ID.String()); wf.Name != "hype/Big tip 2.0.0" || wf.CreatedByType != "MODULE" {
		t.Errorf("swapped = %+v; want the module's newest version", wf)
	}
	f.must(f.db.First(&cmd, "id = ?", cmd.ID).Error)
	if cmd.Command != "hype" || cmd.CreatedByType != "MODULE" {
		t.Errorf("swapped command = %q owned by %s", cmd.Command, cmd.CreatedByType)
	}
	versions, err = f.svc.ListModuleVersions(context.Background(), &client.ListModuleVersionsRequest{ModuleId: "hype"})
	f.must(err)
	if len(versions.Versions) != 0 {
		t.Errorf("after swapping: %v; want none", versions.Versions)
	}
	if items := f.plan().Items; len(items) != 0 {
		t.Errorf("swapped items still count as changed: %v", items)
	}
}

func TestMerge_KeptWorkflowIsStillFoundOnReinstall(t *testing.T) {
	f := newRemovalFixture(t)
	f.edit(f.workflowNamed("hype/Big tip 1.0.0"), `[{"id":"chat","type":"action","action":"chat.reply","parameters":{"message":"mine"}}]`)
	f.must(f.remove(nil, nil))
	f.own("Also on follow", "["+chatStep+"]", followTrigger)
	if n := f.count(&models.WorkflowDefinition{}); n != 1 {
		t.Fatalf("%d workflows; want the two joined into one", n)
	}
	f.install("2.0.0")
	var follow int64
	f.must(f.db.Model(&models.WorkflowDefinition{}).Where("trigger LIKE '%user.followed%'").Count(&follow).Error)
	if follow != 1 {
		t.Errorf("%d workflows on a follow; want no second copy", follow)
	}
	versions, err := f.svc.ListModuleVersions(context.Background(), &client.ListModuleVersionsRequest{ModuleId: "hype"})
	f.must(err)
	if len(versions.Versions) != 1 || versions.Versions[0].CanSwap {
		t.Errorf("versions = %v; want one that cannot be swapped", versions.Versions)
	}
}

func TestRemoveModule_CopiesFiles(t *testing.T) {
	f := newRemovalFixture(t)
	alert := f.own("Alert", `[{"id":"a","type":"action","action":"alert","parameters":{"sound":"${woofx3_asset_url:`+hypeSound+`}"}}]`, `{"type":"event","event":"sub.new"}`)

	if err := f.remove(nil, nil); err == nil || !strings.Contains(err.Error(), "was not copied") {
		t.Fatalf("err = %v; want a refusal over the missing copy", err)
	}
	id := uuid.New().String()
	f.must(f.remove(nil, func(r *client.RemoveModuleRequest) {
		r.Files = []*client.RemovalFile{{FromKey: hypeSound, ResourceId: id, RepositoryKey: "user/" + id + "/horn.mp3", Name: "horn.mp3", Kind: "audio", ContentType: "audio/mpeg", Size: 4}}
	}))
	wf := f.workflow(alert)
	if !wf.Enabled || !strings.Contains(wf.StepsJson, "${woofx3_asset_url:user/"+id+"/horn.mp3}") {
		t.Errorf("= on %t, %s; want on, with the copy", wf.Enabled, wf.StepsJson)
	}
	var file models.Resource
	f.must(f.db.First(&file, "id = ?", id).Error)
	if file.ParentID == nil || file.Status != models.ResourceStatusReady {
		t.Errorf("file = %+v; want it ready, in the module's folder", file)
	}
}

func TestRemoveModule_SavedData(t *testing.T) {
	for _, deleteIt := range []bool{false, true} {
		f := newRemovalFixture(t)
		ctx := context.Background()
		_, err := f.modules.CreateResourceInstance(ctx, &client.CreateResourceInstanceRequest{ModuleName: "hype", Kind: "counter", InstanceId: "deaths", DisplayName: "Deaths"})
		f.must(err)
		_, err = f.storage.Exec(`INSERT INTO module_storage (namespace, key, value, created_at) VALUES ('hype', 'k', '1', 0)`)
		f.must(err)
		if plan := f.plan(); len(plan.Instances) != 1 || !plan.HasSavedValues {
			t.Fatalf("plan = %v; want the counter and saved values", plan)
		}
		f.must(f.remove(nil, func(r *client.RemoveModuleRequest) { r.DeleteSavedData = deleteIt }))

		listed, err := f.modules.ListAllResourceInstances(ctx, &client.ListAllResourceInstancesRequest{})
		f.must(err)
		if len(listed.Instances) != 0 {
			t.Error("the counter of a removed module is still listed")
		}
		if installed, err := f.modules.ListModules(ctx, &client.ListModulesRequest{}); err != nil || len(installed.Modules) != 0 {
			t.Errorf("modules = %v, %v; want none", installed, err)
		}

		f.install("2.0.0")
		listed, err = f.modules.ListAllResourceInstances(ctx, &client.ListAllResourceInstancesRequest{})
		f.must(err)
		var stored int
		f.must(f.storage.QueryRow(`SELECT COUNT(*) FROM module_storage`).Scan(&stored))
		want := 1
		if deleteIt {
			want = 0
		}
		if len(listed.Instances) != want || stored != want {
			t.Errorf("delete=%t: %d counters and %d values after a reinstall; want %d", deleteIt, len(listed.Instances), stored, want)
		}
	}
}

func TestDeleteModule_KeepsInstancesOfAFailedReinstall(t *testing.T) {
	f := newRemovalFixture(t)
	ctx := context.Background()
	_, err := f.modules.CreateResourceInstance(ctx, &client.CreateResourceInstanceRequest{ModuleName: "hype", Kind: "counter", InstanceId: "deaths"})
	f.must(err)
	f.must(f.remove(nil, nil))
	f.install("2.0.0")
	_, err = f.modules.DeleteModule(ctx, &client.DeleteModuleRequest{Name: "Hype Board"})
	f.must(err)
	if n := f.count(&models.ModuleResourceInstance{}); n != 1 {
		t.Errorf("%d instances left; want 1", n)
	}
}

func TestRetireModuleWorkflow(t *testing.T) {
	for _, edited := range []bool{false, true} {
		f := newRemovalFixture(t)
		wf := f.workflowNamed("hype/Big tip 1.0.0")
		if edited {
			f.edit(wf, "[]")
		}
		_, err := f.svc.RetireModuleWorkflow(context.Background(), &client.RetireModuleWorkflowRequest{ModuleId: "hype", ManifestId: "tip"})
		f.must(err)
		var left int64
		f.must(f.db.Model(&models.WorkflowDefinition{}).Where("id = ? AND created_by_type = 'USER'", wf.ID).Count(&left).Error)
		if (left == 1) != edited {
			t.Errorf("edited=%t: %d left as the streamer's", edited, left)
		}
	}
}

func TestWithoutSteps(t *testing.T) {
	tests := []struct {
		name, steps, want string
		gone              []string
		ok                bool
	}{
		{"two in a row", `[{"id":"a"},{"id":"b","dependsOn":["a"]},{"id":"c","dependsOn":["b"]},{"id":"d","dependsOn":["c"]}]`,
			`[{"id":"a"},{"dependsOn":["a"],"id":"d"}]`, []string{"b", "c"}, true},
		{"in a branch", `[{"id":"if","type":"condition","onTrue":["a","b"],"onFalse":[]},{"id":"a"},{"id":"b","dependsOn":["a"]}]`,
			`[{"id":"if","onFalse":[],"onTrue":["b"],"type":"condition"},{"dependsOn":[],"id":"b"}]`, []string{"a"}, true},
		{"nothing left", `[{"id":"a"}]`, "", []string{"a"}, false},
		{"its result is read", `[{"id":"a","exports":{"level":"x"}},{"id":"b","parameters":{"t":"at ${level}"}}]`, "", []string{"a"}, false},
		{"a field of the same name is not it", `[{"id":"a"},{"id":"b","parameters":{"t":"${trigger.data.a}"}}]`,
			`[{"id":"b","parameters":{"t":"${trigger.data.a}"}}]`, []string{"a"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok, err := withoutSteps(tt.steps, tt.gone)
			if err != nil || ok != tt.ok || (ok && got != tt.want) {
				t.Errorf("= %s, %t, %v; want %s, %t", got, ok, err, tt.want, tt.ok)
			}
		})
	}
}
