package eventnames

import (
	"slices"
	"testing"
)

func TestCanonicalNameMapsStoredNames(t *testing.T) {
	tests := []struct{ name, want string }{
		{"user.message", "chat.message.posted"},
		{"channel.follow", "follow.received"},
		{"chat.command.1up", "command.1up.invoked"},
		{"chat.command.Bad", "chat.command.Bad"},
		{"chat.command.a.b", "chat.command.a.b"},
		{"db.workflow.created.system", "db.workflow.created"},
		{"db.module.resource.instance.created.system", "db.module_resource_instance.created"},
		{"db.Bad.created.system", "db.Bad.created.system"},
		{"follow.received", "follow.received"},
		{"acme.thing.happened", "acme.thing.happened"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := canonicalName(test.name); got != test.want {
				t.Fatalf("canonicalName(%q) = %q, want %q", test.name, got, test.want)
			}
		})
	}
}

func TestCanonicalPatternExpandsLegacyPatterns(t *testing.T) {
	tests := []struct {
		pattern string
		want    []string
	}{
		{"chat.command.*", []string{"command.*.invoked"}},
		{"chat.command.>", []string{"command.*.invoked"}},
		{"db.workflow.created.*", []string{"db.workflow.created"}},
		{"db.module.resource.instance.>", []string{"db.module_resource_instance.>"}},
		{"*.changed", []string{"*.changed"}},
		{">", []string{">"}},
		{"follow.received", []string{"follow.received"}},
		{"channel.follow", []string{"follow.received"}},
	}
	for _, test := range tests {
		t.Run(test.pattern, func(t *testing.T) {
			if got := canonicalPattern(test.pattern); !slices.Equal(got, test.want) {
				t.Fatalf("canonicalPattern(%q) = %v, want %v", test.pattern, got, test.want)
			}
		})
	}
}
