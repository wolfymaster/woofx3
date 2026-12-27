package services

import (
	"context"
	"testing"

	client "github.com/wolfymaster/woofx3/clients/db"
	"github.com/wolfymaster/woofx3/db/database/models"
	"google.golang.org/protobuf/proto"
)

func (f *commandPermFixture) mayGet(t *testing.T, username, command string) bool {
	t.Helper()
	body, err := proto.Marshal(&client.GetCommandRequest{Command: command, Username: &username})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	ok, err := f.svc.HasPermission(context.Background(), f.enforcer, "GetCommand", body)
	if err != nil {
		t.Fatalf("GetCommand permission for %q: %v", command, err)
	}
	return ok
}

func TestCreateCommand_StoresLowercase(t *testing.T) {
	f := newCommandPermFixture(t)
	f.createCommand(t, "DISCORD", nil, []string{"wolfymaster"})

	for _, word := range []string{"discord", "Discord", "DISCORD"} {
		res, err := f.svc.GetCommand(context.Background(), &client.GetCommandRequest{Command: word})
		if err != nil {
			t.Fatalf("get %q: %v", word, err)
		}
		if res.Command.Command != "discord" {
			t.Fatalf("get %q returned %q, want it stored in lowercase", word, res.Command.Command)
		}
		if !f.mayGet(t, "wolfymaster", word) {
			t.Fatalf("the granted user was refused %q", word)
		}
		if f.mayGet(t, "randomchatter", word) {
			t.Fatalf("a user with no grant was allowed %q", word)
		}
	}
}

// A row written before names were stored in lowercase keeps its grants in any
// case, and saving it moves both the row and its grants to the lowercase name.
func TestUpdateCommand_LowercasesAMixedCaseRow(t *testing.T) {
	f := newCommandPermFixture(t)
	f.createCommand(t, "discord", nil, []string{"wolfymaster"})
	if err := f.db.Model(&models.Command{}).Where("command = ?", "discord").Update("command", "Discord").Error; err != nil {
		t.Fatalf("store the mixed-case row: %v", err)
	}
	if err := f.db.Model(&models.Permission{}).Where("v1 = ?", "command/discord").Update("v1", "command/Discord").Error; err != nil {
		t.Fatalf("store the mixed-case grant: %v", err)
	}
	if err := f.svc.reloadPolicy(); err != nil {
		t.Fatal(err)
	}
	if !f.mayGet(t, "wolfymaster", "DISCORD") {
		t.Fatal("the granted user was refused a mixed-case command")
	}
	if f.mayGet(t, "randomchatter", "DISCORD") {
		t.Fatal("a user with no grant was allowed a mixed-case command")
	}

	before, err := f.svc.GetCommand(context.Background(), &client.GetCommandRequest{Command: "discord"})
	if err != nil {
		t.Fatalf("get command: %v", err)
	}
	res, err := f.svc.UpdateCommand(context.Background(), &client.UpdateCommandRequest{
		Id: before.Command.Id, Command: "Discord", Enabled: true, Usernames: []string{"wolfymaster"},
	})
	if err != nil {
		t.Fatalf("update command: %v", err)
	}
	if res.Command.Command != "discord" {
		t.Fatalf("saved as %q, want lowercase", res.Command.Command)
	}
	if !f.can(t, "wolfymaster", "discord") || f.can(t, "wolfymaster", "Discord") {
		t.Fatal("the grant did not move to the lowercase name")
	}
}

func TestCreateCommand_ModuleReRegistrationIgnoresCase(t *testing.T) {
	f := newCommandPermFixture(t)
	first := registerModuleCommand(t, f, "spotify", "SR", "[]")
	second := registerModuleCommand(t, f, "spotify", "SR", "[]")
	if first.Command != "sr" || second.Id != first.Id {
		t.Fatalf("registered %q as %s, then %s", first.Command, first.Id, second.Id)
	}
}
