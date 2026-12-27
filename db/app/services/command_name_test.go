package services

import (
	"context"
	"testing"

	"github.com/twitchtv/twirp"
	client "github.com/wolfymaster/woofx3/clients/db"
)

func TestCommandNamesAreUnique(t *testing.T) {
	f := newCommandPermFixture(t)
	ctx := context.Background()
	ownCommand(t, f, "hug")
	other := ownCommand(t, f, "wave")

	_, err := f.svc.CreateCommand(ctx, &client.CreateCommandRequest{Command: "HUG", Enabled: true})
	assertTwirpCode(t, err, twirp.AlreadyExists)
	_, err = f.svc.CreateCommand(ctx, &client.CreateCommandRequest{Command: "hug", CreatedByType: "MODULE", CreatedByRef: "cozy", ManifestId: "hug"})
	assertTwirpCode(t, err, twirp.AlreadyExists)
	_, err = f.svc.UpdateCommand(ctx, &client.UpdateCommandRequest{Id: other.Id, Command: "hug", Enabled: true})
	assertTwirpCode(t, err, twirp.AlreadyExists)
	if _, err := f.svc.UpdateCommand(ctx, &client.UpdateCommandRequest{Id: other.Id, Command: "wave", Cooldown: 5, Enabled: true}); err != nil {
		t.Errorf("saving a command under its own name: %v", err)
	}
}

// A module version may give a command another manifest id under the same name.
// The install registers it before it removes what the manifest dropped.
func TestCreateCommand_ModuleKeepsACommandWhoseManifestIDChanged(t *testing.T) {
	f := newCommandPermFixture(t)
	register := func(manifestID string) *client.Command {
		t.Helper()
		res, err := f.svc.CreateCommand(context.Background(), &client.CreateCommandRequest{
			Command: "sr", Enabled: true, CreatedByType: "MODULE", CreatedByRef: "spotify", ManifestId: manifestID,
		})
		if err != nil {
			t.Fatalf("register %s: %v", manifestID, err)
		}
		return res.Command
	}
	first := register("song")
	if again := register("song-request"); again.Id != first.Id || again.ManifestId != "song-request" {
		t.Errorf("got %s with manifest id %q, want %s with the new id", again.Id, again.ManifestId, first.Id)
	}
}
