package eventrules

import (
	"strings"
	"testing"
)

func TestMatchesSubjects(t *testing.T) {
	cases := []struct {
		pattern string
		subject string
		want    bool
	}{
		// Exact matches (no wildcards)
		{"foo.bar", "foo.bar", true},
		{"foo.bar", "foo.baz", false},
		{"foo.bar", "foo.bar.baz", false},
		{"foo.bar.baz", "foo.bar", false},

		// Single-token wildcard
		{"channel.*", "bits.cheered", true},
		{"channel.*", "follow.received", true},
		{"channel.*", "channel", false},
		{"channel.*", "chat.message.posted", false},
		{"foo.*", "foo.bar", true},
		{"foo.*", "foo", false},
		{"foo.*", "foo.bar.baz", false},
		{"*.*", "chat.message.posted", true},

		// Multi-token tail
		{"foo.>", "foo.bar", true},
		{"foo.>", "foo.bar.baz", true},
		{"foo.>", "foo", false},
		{"workflow.>", "workflow.change.add", true},
		{">", "anything.at.all", true},

		// Edge cases
		{"", "", true},
		{"", "foo", false},
		{"foo", "", false},
	}

	for _, tc := range cases {
		got := Matches(tc.pattern, tc.subject)
		if got != tc.want {
			t.Errorf("Matches(%q, %q) = %v, want %v", tc.pattern, tc.subject, got, tc.want)
		}
		split := MatchesTokens(strings.Split(tc.pattern, "."), strings.Split(tc.subject, "."))
		if split != tc.want {
			t.Errorf("MatchesTokens(%q, %q) = %v, want %v", tc.pattern, tc.subject, split, tc.want)
		}
	}
}
