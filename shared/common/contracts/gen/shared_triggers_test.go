package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// bundledTrigger is what the bundled manifest says of one trigger, as far as
// filtering its event by platform goes.
type bundledTrigger struct {
	Event  string `json:"event"`
	Schema []struct {
		EventPath string `json:"eventPath"`
		Scope     string `json:"scope"`
	} `json:"schema"`
}

func (t bundledTrigger) filtersPlatform() bool {
	for _, field := range t.Schema {
		if field.Scope == "envelope" && field.EventPath == "platform" {
			return true
		}
	}
	return false
}

// eventsWithoutSharedTrigger lists the events several platforms send that no
// bundled trigger offers with a platform setting. Each needs one, so that a
// follow is one trigger and not one per platform.
func eventsWithoutSharedTrigger(kinds []ruleKind, triggers []bundledTrigger) []string {
	var missing []string
	for _, kind := range kinds {
		if len(kind.Sources) < 2 {
			continue
		}
		offered := slices.ContainsFunc(triggers, func(t bundledTrigger) bool {
			return t.Event == kind.Type && t.filtersPlatform()
		})
		if !offered {
			missing = append(missing, kind.Type)
		}
	}
	return missing
}

func readBundledTriggers(t *testing.T) []bundledTrigger {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", bundledManifestFile))
	if err != nil {
		t.Fatalf("reading bundled manifest: %v", err)
	}
	var manifest struct {
		Triggers []bundledTrigger `json:"triggers"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("bundled manifest: %v", err)
	}
	return manifest.Triggers
}

func TestAnEventOfSeveralPlatformsHasASharedTrigger(t *testing.T) {
	rules, err := readEventRules(filepath.Join("..", eventRulesFile))
	if err != nil {
		t.Fatalf("readEventRules: %v", err)
	}
	triggers := readBundledTriggers(t)
	if missing := eventsWithoutSharedTrigger(rules.Kinds, triggers); len(missing) > 0 {
		t.Errorf("events of several platforms with no bundled trigger that filters by platform: %v", missing)
	}

	severalPlatforms := map[string][]string{"one": {"a"}, "two": {"b"}}
	cases := []struct {
		event string
		want  bool
	}{
		{event: "follow.received", want: true},
		{event: "raid.received", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.event, func(t *testing.T) {
			missing := eventsWithoutSharedTrigger([]ruleKind{{Type: tc.event, Sources: severalPlatforms}}, triggers)
			if got := len(missing) == 0; got != tc.want {
				t.Errorf("has a shared trigger = %v, want %v", got, tc.want)
			}
		})
	}
}
