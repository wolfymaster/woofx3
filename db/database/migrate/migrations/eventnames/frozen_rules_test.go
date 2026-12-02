package eventnames

import (
	"slices"
	"testing"

	"github.com/wolfymaster/woofx3/common/eventrules"
)

// The frozen table must say what the live rules said when it was copied; once
// the rules drop their rename section this file goes with it.
func TestFrozenTableMatchesTheLiveRenameRules(t *testing.T) {
	for old, renamed := range frozenRenames {
		if got := eventrules.CanonicalName(old); got != renamed {
			t.Errorf("CanonicalName(%q) = %q, frozen table says %q", old, got, renamed)
		}
	}
	patterns := []string{"channel.*", "channel.>", "user.*", "chat.command.*", "chat.command.>", "db.workflow.created.*",
		"db.module.resource.instance.>", "*.changed", ">", "stream.*", "queue.*", "channelpoints.>"}
	for _, pattern := range patterns {
		want := eventrules.CanonicalPattern(pattern)
		got := canonicalPattern(pattern)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("canonicalPattern(%q) = %v, live rules say %v", pattern, got, want)
		}
	}
}
