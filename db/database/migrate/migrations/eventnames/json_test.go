package eventnames

import (
	"errors"
	"testing"
)

func renameFollow(path, current string) (string, bool, error) {
	if current == "channel.follow" {
		return "follow.received", true, nil
	}
	return "", false, nil
}

func TestRewriteSelectionCollapsesDuplicates(t *testing.T) {
	out, changed, err := rewriteSelection(`{"shown":["channel.follow","follow.received","x"],"hidden":[]}`, renameFollow)
	if err != nil || !changed {
		t.Fatalf("rewriteSelection = %v, %v", changed, err)
	}
	if want := `{"hidden":[],"shown":["follow.received","x"]}`; out != want {
		t.Fatalf("got %s, want %s", out, want)
	}
}

func TestRewriteStepsReadsOnlyWaitEvents(t *testing.T) {
	tests := []struct {
		name, raw, want string
		changed         bool
	}{
		{"a wait is rewritten", `[{"id":"w","wait":{"type":"event","event":"channel.follow"}}]`, `[{"id":"w","wait":{"event":"follow.received","type":"event"}}]`, true},
		{"a template is not", `[{"id":"r","parameters":{"message":"channel.follow"}}]`, `[{"id":"r","parameters":{"message":"channel.follow"}}]`, false},
		{"a delay wait has no event", `[{"wait":{"type":"delay","durationMs":5}}]`, `[{"wait":{"type":"delay","durationMs":5}}]`, false},
		{"an empty list stays empty", `[]`, `[]`, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			out, changed, err := rewriteSteps(test.raw, "steps", renameFollow)
			if err != nil || changed != test.changed || out != test.want {
				t.Fatalf("rewriteSteps = %s, %v, %v; want %s, %v", out, changed, err, test.want, test.changed)
			}
		})
	}
}

func TestRewritersRefuseTheWrongShape(t *testing.T) {
	tests := []struct {
		name    string
		rewrite func(string) error
	}{
		{"steps that are an object", func(raw string) error { _, _, err := rewriteSteps(raw, "steps", renameFollow); return err }},
		{"a trigger that is a list", func(raw string) error { _, _, err := rewriteTrigger(raw, renameFollow); return err }},
		{"a selection that is a list", func(raw string) error { _, _, err := rewriteSelection(raw, renameFollow); return err }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			bad := map[string]string{"steps that are an object": `{"a":1}`, "a trigger that is a list": `[1]`, "a selection that is a list": `[1]`}[test.name]
			if err := test.rewrite(bad); !errors.Is(err, errUnparseable) {
				t.Fatalf("err = %v, want errUnparseable", err)
			}
			if err := test.rewrite(`not json`); !errors.Is(err, errUnparseable) {
				t.Fatalf("err = %v for invalid JSON, want errUnparseable", err)
			}
		})
	}
}

func TestDecide(t *testing.T) {
	tests := []struct {
		name, want string
		outcome    Outcome
	}{
		{"channel.follow", "follow.received", Rewritten},
		{"chat.command.1up", "command.1up.invoked", Rewritten},
		{"chat.command.*", "command.*.invoked", Rewritten},
		{"db.workflow.created.system", "db.workflow.created", Rewritten},
		{"channel.*", "", Unmappable},
		{"channel.>", "", Unmappable},
		{"*.changed", "", Unchanged},
		{">", "", Unchanged},
		{"follow.received", "", Unchanged},
		{"acme.thing.happened", "", Unknown},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := decide(newRun(nil, Dialect{}, modeApply).catalog, test.name)
			if got.outcome != test.outcome || got.next != test.want {
				t.Fatalf("decide(%q) = %+v, want %s %q", test.name, got, test.outcome, test.want)
			}
		})
	}
}
