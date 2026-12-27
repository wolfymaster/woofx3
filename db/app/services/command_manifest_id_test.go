package services

import (
	"context"
	"testing"

	client "github.com/wolfymaster/woofx3/clients/db"
)

// A streamer may rename a module's command. Installing the module again must
// find that row rather than bring the manifest's name back beside it, also for
// a row registered before manifest ids were recorded.
func TestCreateCommand_ModuleReRegistrationFindsARenamedCommand(t *testing.T) {
	for name, firstID := range map[string]string{"registered with its id": "song", "registered before ids": ""} {
		t.Run(name, func(t *testing.T) {
			f := newCommandPermFixture(t)
			register := func(manifestID string) *client.Command {
				t.Helper()
				res, err := f.svc.CreateCommand(context.Background(), &client.CreateCommandRequest{
					Command: "sr", ActionsJson: "[]", Enabled: true,
					CreatedByType: "MODULE", CreatedByRef: "spotify", ManifestId: manifestID,
				})
				if err != nil {
					t.Fatalf("register: %v", err)
				}
				return res.Command
			}
			first := register(firstID)
			if adopted := register("song"); adopted.Id != first.Id || adopted.ManifestId != "song" {
				t.Fatalf("reinstalling returned %s with manifest id %q, want %s with %q", adopted.Id, adopted.ManifestId, first.Id, "song")
			}

			if _, err := f.svc.UpdateCommand(context.Background(), &client.UpdateCommandRequest{Id: first.Id, Command: "play", Enabled: true}); err != nil {
				t.Fatalf("rename: %v", err)
			}
			again := register("song")
			if again.Id != first.Id || again.Command != "play" {
				t.Fatalf("reinstalling returned %q (%s), want the renamed command %s", again.Command, again.Id, first.Id)
			}
			all, err := f.svc.ListCommands(context.Background(), &client.ListCommandsRequest{})
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			if len(all.Commands) != 1 {
				t.Fatalf("reinstalling left %d commands, want 1", len(all.Commands))
			}
		})
	}
}
