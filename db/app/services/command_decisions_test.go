package services

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/twitchtv/twirp"
	client "github.com/wolfymaster/woofx3/clients/db"
)

const (
	decideOverwrite = client.CommandDecisionAction_COMMAND_DECISION_ACTION_OVERWRITE
	decideAppend    = client.CommandDecisionAction_COMMAND_DECISION_ACTION_APPEND

	ownSteps    = `[{"id":"reply","action":"chat.reply","parameters":{"text":"hi"}}]`
	moduleSteps = `[{"id":"reply","action":"function","function":"m:function:pick"},{"id":"say","action":"chat.reply","parameters":{"text":"${reply.song}"}}]`
)

func applyDecisions(f *commandPermFixture, moduleID string, decisions ...*client.CommandDecision) error {
	_, err := f.svc.ApplyCommandDecisions(context.Background(), &client.ApplyCommandDecisionsRequest{ModuleId: moduleID, Decisions: decisions})
	return err
}

func ownCommand(t *testing.T, f *commandPermFixture, name string) *client.Command {
	t.Helper()
	res, err := f.svc.CreateCommand(context.Background(), &client.CreateCommandRequest{
		Command: name, ActionsJson: ownSteps, Enabled: true, Cooldown: 30, Visibility: "restricted", Usernames: []string{"mod"},
	})
	if err != nil {
		t.Fatalf("create !%s: %v", name, err)
	}
	return res.Command
}

func readCommand(t *testing.T, f *commandPermFixture, name string) *client.Command {
	t.Helper()
	res, err := f.svc.GetCommand(context.Background(), &client.GetCommandRequest{Command: name})
	if err != nil {
		t.Fatalf("read !%s: %v", name, err)
	}
	return res.Command
}

func stepList(t *testing.T, stepsJSON string) []mergeTask {
	t.Helper()
	tasks, err := decodeMergeTasks(stepsJSON)
	if err != nil {
		t.Fatalf("decode steps: %v", err)
	}
	return tasks
}

func TestApplyCommandDecisions_OverwriteReplacesTheStepsAndKeepsTheSettings(t *testing.T) {
	f := newCommandPermFixture(t)
	own := ownCommand(t, f, "song")
	if err := applyDecisions(f, "spotify", &client.CommandDecision{CommandId: own.Id, Command: "song", Action: decideOverwrite, ManifestId: "sr", ActionsJson: moduleSteps}); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	got := readCommand(t, f, "song")
	if ids := taskIDs(stepList(t, got.StepsJson)); !reflect.DeepEqual(ids, []string{"reply", "say"}) {
		t.Errorf("steps = %v, want the module's", ids)
	}
	if got.Id != own.Id || got.CreatedByType != "MODULE" || got.CreatedByRef != "spotify" || got.ManifestId != "sr" {
		t.Errorf("command = %+v, want the same row owned by the module", got)
	}
	if got.Cooldown != 30 || got.Visibility != "restricted" || !reflect.DeepEqual(got.Usernames, []string{"mod"}) {
		t.Errorf("settings changed: %+v", got)
	}
}

func TestApplyCommandDecisions_AppendRunsTheModulesStepsLast(t *testing.T) {
	f := newCommandPermFixture(t)
	own := ownCommand(t, f, "song")
	if err := applyDecisions(f, "spotify", &client.CommandDecision{CommandId: own.Id, Command: "song", Action: decideAppend, ManifestId: "sr", ActionsJson: moduleSteps}); err != nil {
		t.Fatalf("append: %v", err)
	}
	got := readCommand(t, f, "song")
	steps := stepList(t, got.StepsJson)
	if ids := taskIDs(steps); !reflect.DeepEqual(ids, []string{"reply", "reply_2", "say"}) {
		t.Fatalf("steps = %v", ids)
	}
	if after := stringList(steps[1]["dependsOn"]); !reflect.DeepEqual(after, []string{"reply"}) {
		t.Errorf("the module's first step waits for %v, want the command's last", after)
	}
	if text := steps[2]["parameters"].(map[string]any)["text"]; text != "${reply_2.song}" {
		t.Errorf("reference to a renamed step = %q", text)
	}
	if got.CreatedByType != "USER" || got.ManifestId != "" {
		t.Errorf("command = %+v, want the streamer's", got)
	}
	if len(got.Additions) != 1 || got.Additions[0].ModuleId != "spotify" || got.Additions[0].ManifestId != "sr" {
		t.Errorf("additions = %v", got.Additions)
	}

	// Without the module's steps there is nothing of the module's left.
	kept, _ := json.Marshal(steps[:1])
	keptJSON := string(kept)
	if _, err := f.svc.UpdateCommand(context.Background(), &client.UpdateCommandRequest{Id: own.Id, Command: "song", Enabled: true, StepsJson: &keptJSON}); err != nil {
		t.Fatalf("remove the module's steps: %v", err)
	}
	if left := readCommand(t, f, "song").Additions; len(left) != 0 {
		t.Errorf("additions after removing the steps = %v", left)
	}
}

func TestApplyCommandDecisions_AppendToAnotherModulesCommandRecordsBoth(t *testing.T) {
	f := newCommandPermFixture(t)
	res, err := f.svc.CreateCommand(context.Background(), &client.CreateCommandRequest{
		Command: "song", ActionsJson: ownSteps, Enabled: true, CreatedByType: "MODULE", CreatedByRef: "youtube", ManifestId: "yt",
	})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := applyDecisions(f, "spotify", &client.CommandDecision{CommandId: res.Command.Id, Command: "song", Action: decideAppend, ManifestId: "sr", ActionsJson: moduleSteps}); err != nil {
		t.Fatalf("append: %v", err)
	}
	got := readCommand(t, f, "song")
	if len(got.Additions) != 2 || got.Additions[0].ModuleId != "youtube" || got.Additions[1].ModuleId != "spotify" {
		t.Errorf("additions = %v, want both modules'", got.Additions)
	}
}

func TestApplyCommandDecisions_AppliesAllOrNone(t *testing.T) {
	f := newCommandPermFixture(t)
	first, second := ownCommand(t, f, "song"), ownCommand(t, f, "skip")
	err := applyDecisions(f, "spotify",
		&client.CommandDecision{CommandId: first.Id, Command: "song", Action: decideOverwrite, ManifestId: "sr", ActionsJson: moduleSteps},
		&client.CommandDecision{CommandId: second.Id, Command: "next", Action: decideOverwrite, ManifestId: "skip", ActionsJson: moduleSteps},
	)
	var refused twirp.Error
	if !errors.As(err, &refused) || refused.Code() != twirp.FailedPrecondition {
		t.Fatalf("deciding for a command renamed since: err = %v, want failed_precondition", err)
	}
	if got := readCommand(t, f, "song"); got.CreatedByType != "USER" || got.StepsJson != first.StepsJson {
		t.Errorf("the first command changed although the second was refused: %+v", got)
	}
}

func TestModuleCommand_KnowsWhetherTheStreamerEditedIt(t *testing.T) {
	replacement := ownSteps
	for name, tc := range map[string]struct {
		change func(*client.UpdateCommandRequest)
		edited bool
	}{
		"saved as it was": {change: func(*client.UpdateCommandRequest) {}},
		"switched off":    {change: func(r *client.UpdateCommandRequest) { r.Enabled = false }},
		"renamed":         {change: func(r *client.UpdateCommandRequest) { r.Command = "play" }, edited: true},
		"slower":          {change: func(r *client.UpdateCommandRequest) { r.Cooldown = 90 }, edited: true},
		"new steps":       {change: func(r *client.UpdateCommandRequest) { r.StepsJson = &replacement }, edited: true},
		"other people":    {change: func(r *client.UpdateCommandRequest) { r.Usernames = []string{"vip"} }, edited: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCommandPermFixture(t)
			registered := registerModuleCommand(t, f, "spotify", "sr", moduleSteps)
			req := &client.UpdateCommandRequest{
				Id: registered.Id, Command: registered.Command, Enabled: true, StepsJson: &registered.StepsJson,
				Cooldown: registered.Cooldown, Priority: registered.Priority, Visibility: registered.Visibility,
				ArgumentPattern: registered.ArgumentPattern, GroupIds: registered.GroupIds, Usernames: registered.Usernames,
			}
			tc.change(req)
			res, err := f.svc.UpdateCommand(context.Background(), req)
			if err != nil {
				t.Fatalf("update: %v", err)
			}
			var content string
			if err := f.db.Raw("SELECT module_content FROM commands WHERE id = ?", registered.Id).Scan(&content).Error; err != nil {
				t.Fatalf("read module_content: %v", err)
			}
			if got := commandEdited(res.Command, content); got != tc.edited {
				t.Fatalf("edited = %v, want %v (module's %s)", got, tc.edited, content)
			}
		})
	}
}

func TestCreateCommand_RecordOnlyMatchesWhatRegisteringStored(t *testing.T) {
	f := newCommandPermFixture(t)
	req := &client.CreateCommandRequest{
		Command: "SR", ActionsJson: moduleSteps, Enabled: true, Visibility: "public",
		CreatedByType: "MODULE", CreatedByRef: "spotify", ManifestId: "sr",
	}
	created, err := f.svc.CreateCommand(context.Background(), req)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	content := func() string {
		t.Helper()
		var got string
		if err := f.db.Raw("SELECT module_content FROM commands WHERE id = ?", created.Command.Id).Scan(&got).Error; err != nil {
			t.Fatalf("read module_content: %v", err)
		}
		return got
	}
	registered := content()
	if err := f.db.Exec("UPDATE commands SET module_content = ''").Error; err != nil {
		t.Fatalf("forget the module's version: %v", err)
	}
	req.RecordOnly = true
	if _, err := f.svc.CreateCommand(context.Background(), req); err != nil {
		t.Fatalf("record: %v", err)
	}
	if got := content(); !equalJSON(got, registered) {
		t.Fatalf("recorded %s, registering stored %s", got, registered)
	}
}
