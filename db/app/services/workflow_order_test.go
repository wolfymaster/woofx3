package services

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/twitchtv/twirp"
	client "github.com/wolfymaster/woofx3/clients/db"
	"github.com/wolfymaster/woofx3/db/database"
	"github.com/wolfymaster/woofx3/db/database/models"
	repo "github.com/wolfymaster/woofx3/db/database/repository"
	"gorm.io/gorm"
)

const reply = `{"id":"step_1","type":"action","action":"chat.reply","parameters":{}}`

func cheerTrigger(extra string) string {
	return `{"type":"event","event":"bits.cheered"` + extra + `}`
}

func ownWorkflow(t *testing.T, svc client.WorkflowService, name, trigger, steps string, enabled bool) *client.Workflow {
	t.Helper()
	wf := createWorkflow(t, svc, &client.CreateWorkflowRequest{Name: name, TriggerJson: trigger, StepsJson: steps})
	if !enabled {
		return wf
	}
	return setEnabled(t, svc, wf.Id)
}

func setEnabled(t *testing.T, svc client.WorkflowService, id string) *client.Workflow {
	t.Helper()
	on := true
	res, err := svc.UpdateWorkflow(context.Background(), &client.UpdateWorkflowRequest{Id: id, Enabled: &on})
	if err != nil {
		t.Fatalf("enable workflow: %v", err)
	}
	return res.Workflow
}

func workflowCount(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var count int64
	if err := db.Model(&models.WorkflowDefinition{}).Count(&count).Error; err != nil {
		t.Fatalf("count workflows: %v", err)
	}
	return count
}

func TestTriggerIdentity(t *testing.T) {
	a := `{"field":"${trigger.data.amount}","operator":"gte","value":100}`
	b := `{"field":"${trigger.data.userName}","operator":"eq","value":"wolfy"}`
	cases := []struct {
		name        string
		left, right string
		same        bool
	}{
		{"no conditions match", cheerTrigger(""), cheerTrigger(`,"conditions":[]`), true},
		{"order is not identity", cheerTrigger(`,"order":1`), cheerTrigger(`,"order":9`), true},
		{"condition order is not identity", cheerTrigger(`,"conditions":[` + a + `,` + b + `]`), cheerTrigger(`,"conditions":[` + b + `,` + a + `]`), true},
		{"a different value differs", cheerTrigger(`,"conditions":[` + a + `]`), cheerTrigger(""), false},
		{"another event differs", cheerTrigger(""), `{"type":"event","event":"follow.received"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			left, ok := triggerIdentity(tc.left)
			if !ok {
				t.Fatal("left has no identity")
			}
			right, ok := triggerIdentity(tc.right)
			if !ok {
				t.Fatal("right has no identity")
			}
			if (left == right) != tc.same {
				t.Fatalf("same = %v, want %v", left == right, tc.same)
			}
		})
	}
	for _, unlisted := range []string{
		`{`,
		`{"type":"command","event":"command.x.invoked"}`,
		`{"type":"schedule","event":"x"}`,
		`{"type":"event","event":"x","debounce":5}`,
	} {
		if _, ok := triggerIdentity(unlisted); ok {
			t.Fatalf("%s should have no identity", unlisted)
		}
	}
}

// Two alerts on the same thing both play, each as its own, so one failing or being
// switched off or deleted leaves the other as it was.
func TestWorkflowsSharingATriggerStaySeparate(t *testing.T) {
	svc, db := newWorkflowTestService(t)
	steps := `[` + reply + `]`
	first := ownWorkflow(t, svc, "first", cheerTrigger(""), steps, true)
	second := ownWorkflow(t, svc, "second", cheerTrigger(""), steps, true)
	workflows := repo.NewWorkflowRepository(db, database.RandomIDs{})
	if err := PlaceOwnWorkflows(context.Background(), workflows, db, nil, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}

	orders := map[int]bool{}
	for _, id := range []string{first.Id, second.Id} {
		stored, err := svc.GetWorkflow(context.Background(), &client.GetWorkflowRequest{Id: id})
		if err != nil {
			t.Fatalf("workflow %s is gone: %v", id, err)
		}
		if stored.Workflow.StepsJson != steps {
			t.Fatalf("steps = %s, want only its own", stored.Workflow.StepsJson)
		}
		order := triggerOrder(t, stored.Workflow)
		if order == nil {
			t.Fatal("a workflow without an order doesn't wait its turn")
		}
		orders[*order] = true
	}
	if len(orders) != 2 {
		t.Fatalf("orders = %v, want one each", orders)
	}
}

func TestUpdateWorkflow_ExpectedRevision(t *testing.T) {
	svc, _ := newWorkflowTestService(t)
	ctx := context.Background()
	wf := ownWorkflow(t, svc, "first", cheerTrigger(`,"order":0`), `[`+reply+`]`, false)
	updateSteps := func(expected *int32) (*client.WorkflowResponse, error) {
		return svc.UpdateWorkflow(ctx, &client.UpdateWorkflowRequest{
			Id:               wf.Id,
			StepsJson:        `[` + strings.Replace(reply, `"step_1"`, `"step_2"`, 1) + `]`,
			ExpectedRevision: expected,
		})
	}

	stale := wf.Revision - 1
	if _, err := updateSteps(&stale); err == nil {
		t.Fatal("a save from an older revision must be refused")
	} else {
		wantTwirpCode(t, err, twirp.Aborted)
	}
	stored, err := svc.GetWorkflow(ctx, &client.GetWorkflowRequest{Id: wf.Id})
	if err != nil {
		t.Fatal(err)
	}
	if stored.Workflow.StepsJson != wf.StepsJson || stored.Workflow.Revision != wf.Revision {
		t.Fatal("a refused save must change nothing")
	}

	saved, err := updateSteps(&wf.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Workflow.Revision != wf.Revision+1 {
		t.Fatalf("revision = %d, want %d", saved.Workflow.Revision, wf.Revision+1)
	}
	on := setEnabled(t, svc, wf.Id)
	if on.Revision != saved.Workflow.Revision {
		t.Fatalf("switching on moved the revision to %d, want %d", on.Revision, saved.Workflow.Revision)
	}
}

func TestWithOwnWorkflowOrder(t *testing.T) {
	own := uuid.New()
	module := func(trigger string) *models.WorkflowDefinition {
		return &models.WorkflowDefinition{ID: uuid.New(), Trigger: trigger, CreatedByType: "MODULE"}
	}
	withCondition := `,"conditions":[{"field":"${trigger.data.bits}","operator":"gte","value":100}]`
	tests := []struct {
		name    string
		trigger string
		stored  []*models.WorkflowDefinition
		want    *int
	}{
		{"unordered with nothing else starts the event", cheerTrigger(""), nil, intPtr(0)},
		{"unordered goes after what is on the event", cheerTrigger(""), []*models.WorkflowDefinition{
			module(cheerTrigger(withCondition + `,"order":4`)),
		}, intPtr(5)},
		{"goes before the earliest module on its trigger", cheerTrigger(`,"order":9`), []*models.WorkflowDefinition{
			module(cheerTrigger(`,"order":3`)), module(cheerTrigger(`,"order":2`)),
		}, intPtr(1)},
		{"a tie with a module is not left to ids", cheerTrigger(`,"order":2`), []*models.WorkflowDefinition{
			module(cheerTrigger(`,"order":2`)),
		}, intPtr(1)},
		{"already first stays", cheerTrigger(`,"order":1`), []*models.WorkflowDefinition{
			module(cheerTrigger(`,"order":2`)),
		}, intPtr(1)},
		{"a module on other conditions doesn't move it", cheerTrigger(`,"order":7`), []*models.WorkflowDefinition{
			module(cheerTrigger(withCondition + `,"order":2`)),
		}, intPtr(7)},
		{"a trigger without an identity is left alone", `{"type":"command","event":"command.hi.invoked"}`, nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			written, err := withOwnWorkflowOrder(tt.trigger, tt.stored, own)
			if err != nil {
				t.Fatal(err)
			}
			var got storedTrigger
			if err := json.Unmarshal([]byte(written), &got); err != nil {
				t.Fatal(err)
			}
			switch {
			case tt.want == nil && got.Order != nil:
				t.Fatalf("order = %d, want none", *got.Order)
			case tt.want != nil && (got.Order == nil || *got.Order != *tt.want):
				t.Fatalf("order = %v, want %d", got.Order, *tt.want)
			}
		})
	}
}

func intPtr(n int) *int {
	return &n
}

func TestUpdateWorkflow_RunsOwnStepsBeforeAModulesOnTheSameTrigger(t *testing.T) {
	svc, db := newWorkflowTestService(t)
	wf := ownWorkflow(t, svc, "mine", cheerTrigger(`,"order":5`), `[`+reply+`]`, false)
	moduleRow := &models.WorkflowDefinition{
		ID: uuid.New(), Name: "m/thanks", Steps: `[` + reply + `]`, Trigger: cheerTrigger(`,"order":2`),
		CreatedByType: "MODULE", CreatedByRef: "m", ManifestID: "thanks", Taxonomy: "[]", Enabled: true,
	}
	if err := db.Create(moduleRow).Error; err != nil {
		t.Fatal(err)
	}

	on := setEnabled(t, svc, wf.Id)
	if order := triggerOrder(t, on); order == nil || *order != 1 {
		t.Fatalf("order = %v, want 1", order)
	}
	if on.Revision != wf.Revision+1 {
		t.Fatalf("revision = %d, want %d: the move changed the trigger", on.Revision, wf.Revision+1)
	}
}

func TestPlaceOwnWorkflows(t *testing.T) {
	svc, db := newWorkflowTestService(t)
	unordered := &models.WorkflowDefinition{
		ID: uuid.New(), Name: "old", Steps: `[` + reply + `]`, Trigger: cheerTrigger(""),
		CreatedByType: "USER", Taxonomy: "[]", Enabled: false,
	}
	if err := db.Create(unordered).Error; err != nil {
		t.Fatal(err)
	}
	workflows := repo.NewWorkflowRepository(db, database.RandomIDs{})
	if err := PlaceOwnWorkflows(context.Background(), workflows, db, nil, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}

	stored, err := svc.GetWorkflow(context.Background(), &client.GetWorkflowRequest{Id: unordered.ID.String()})
	if err != nil {
		t.Fatal(err)
	}
	if order := triggerOrder(t, stored.Workflow); order == nil || *order != 0 {
		t.Fatalf("order = %v, want 0", order)
	}
}
