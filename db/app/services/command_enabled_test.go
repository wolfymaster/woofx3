package services

import (
	"context"
	"testing"

	client "github.com/wolfymaster/woofx3/clients/db"
)

// Chat asks for the enabled commands, so this is what keeps one that is turned
// off from running, also one that was created that way.
func TestListCommands_LeavesOutDisabledOnesUnlessAsked(t *testing.T) {
	f := newCommandPermFixture(t)
	for name, enabled := range map[string]bool{"hug": true, "lurk": false} {
		if _, err := f.svc.CreateCommand(context.Background(), &client.CreateCommandRequest{Command: name, Enabled: enabled}); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}
	for includeDisabled, want := range map[bool]int{true: 2, false: 1} {
		res, err := f.svc.ListCommands(context.Background(), &client.ListCommandsRequest{IncludeDisabled: includeDisabled})
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(res.Commands) != want {
			t.Errorf("include_disabled=%t lists %d command(s), want %d", includeDisabled, len(res.Commands), want)
		}
	}
}
