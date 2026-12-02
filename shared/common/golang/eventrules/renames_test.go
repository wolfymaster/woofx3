package eventrules

import (
	"slices"
	"testing"
)

type renamesVectors struct {
	CanonicalName    []struct{ Name, Want string }
	LegacyName       []struct{ Name, Want string }
	CanonicalPattern []struct {
		Pattern string
		Want    []string
	}
	BusName []struct{ Name, Legacy, Canonical string }
	Grammar []string
	Guards  struct {
		Publish []struct {
			Publisher string
			Type      string
			Verdict   verdictVector
		}
		Declare []struct {
			ModuleID   string `json:"moduleId"`
			Provenance string
			Trigger    string
			Verdict    verdictVector
		}
	}
}

type verdictVector struct {
	Ok   bool
	Code string
}

func refusalCode(err error) (string, bool) {
	if err == nil {
		return "", true
	}
	refusal, ok := err.(*Refusal)
	if !ok {
		return err.Error(), false
	}
	return string(refusal.Code), false
}

func TestRenameVectors(t *testing.T) {
	v := readVectors[renamesVectors](t, "renames.json")
	for _, c := range v.CanonicalName {
		t.Run("canonicalName "+c.Name, func(t *testing.T) {
			if got := CanonicalName(c.Name); got != c.Want {
				t.Errorf("CanonicalName(%q) = %q, want %q", c.Name, got, c.Want)
			}
		})
	}
	for _, c := range v.LegacyName {
		t.Run("legacyName "+c.Name, func(t *testing.T) {
			if got := LegacyName(c.Name); got != c.Want {
				t.Errorf("LegacyName(%q) = %q, want %q", c.Name, got, c.Want)
			}
		})
	}
	for _, c := range v.CanonicalPattern {
		t.Run("canonicalPattern "+c.Pattern, func(t *testing.T) {
			if got := CanonicalPattern(c.Pattern); !slices.Equal(got, c.Want) {
				t.Errorf("CanonicalPattern(%q) = %v, want %v", c.Pattern, got, c.Want)
			}
		})
	}
	for _, c := range v.BusName {
		for era, want := range map[BusNames]string{BusNamesLegacy: c.Legacy, BusNamesCanonical: c.Canonical} {
			t.Run("busName "+c.Name+" "+string(era), func(t *testing.T) {
				if got := BusName(c.Name, era); got != want {
					t.Errorf("BusName(%q, %s) = %q, want %q", c.Name, era, got, want)
				}
			})
		}
	}
	for _, name := range v.Grammar {
		t.Run("grammar "+name, func(t *testing.T) {
			if got := CanonicalName(name); got != name {
				t.Errorf("CanonicalName(%q) = %q, want the name itself", name, got)
			}
		})
	}
}

func TestBusNamesThisRelease(t *testing.T) {
	if CurrentBusNames != BusNamesCanonical {
		t.Fatalf("CurrentBusNames = %q, want canonical", CurrentBusNames)
	}
	if got := BusName("channel.follow", CurrentBusNames); got != "follow.received" {
		t.Errorf("BusName(channel.follow) = %q, want follow.received", got)
	}
}

func TestLegacySpellingMeetsCanonicalRules(t *testing.T) {
	v := readVectors[renamesVectors](t, "renames.json")
	for _, c := range v.Guards.Declare {
		t.Run("declare "+c.Trigger+" as "+c.ModuleID, func(t *testing.T) {
			code, ok := refusalCode(MayDeclare(c.ModuleID, c.Trigger, Provenance(c.Provenance)))
			if ok != c.Verdict.Ok || code != c.Verdict.Code {
				t.Errorf("MayDeclare = (%q, ok %v), want %+v", code, ok, c.Verdict)
			}
		})
	}
	for _, c := range v.Guards.Publish {
		t.Run("publish "+c.Type, func(t *testing.T) {
			code, ok := refusalCode(MayPublish(Publisher(c.Publisher), c.Type))
			if ok != c.Verdict.Ok || code != c.Verdict.Code {
				t.Errorf("MayPublish = (%q, ok %v), want %+v", code, ok, c.Verdict)
			}
		})
	}
}
