package triggers

import (
	"slices"
	"testing"

	"github.com/wolfymaster/woofx3/common/eventrules"
	"github.com/wolfymaster/woofx3/workflow/internal/types"
)

// spellingPairs lists one name in both spellings; every pairing of a stored
// spelling with an event spelling has to behave alike.
var spellingPairs = []struct {
	name      string
	legacy    string
	canonical string
}{
	{"plain rename", "channel.follow", "follow.received"},
	{"second rename", "channel.cheer", "bits.cheered"},
	{"chat message", "user.message", "chat.message.posted"},
	{"family member", "chat.command.hello", "command.hello.invoked"},
	{"unrenamed", "acme.thing", "acme.thing"},
}

func TestMatchesEventEveryPairing(t *testing.T) {
	for _, pair := range spellingPairs {
		for _, stored := range []string{pair.legacy, pair.canonical} {
			for _, event := range []string{pair.legacy, pair.canonical} {
				t.Run(pair.name+"/"+stored+"<-"+event, func(t *testing.T) {
					if !MatchesEvent(stored, event) {
						t.Fatalf("trigger %q does not match event %q", stored, event)
					}
				})
			}
		}
	}
}

func TestMatchesEventPatternsAndMisses(t *testing.T) {
	cases := []struct {
		pattern string
		event   string
		want    bool
	}{
		{"channel.*", "channel.follow", true},
		{"channel.*", "follow.received", true},
		{"channel.*", "bits.cheered", true},
		{"channel.*", "raid.received", true},
		{"channel.*", "acme.thing", false},
		{"channel.>", "follow.received", true},
		{"follow.>", "follow.received", true},
		{"chat.command.*", "command.hello.invoked", true},
		{"command.*.invoked", "chat.command.hello", true},
		{">", "follow.received", true},
		{"channel.follow", "bits.cheered", false},
		{"follow.received", "channel.cheer", false},
		{"acme.thing", "acme.other", false},
	}
	for _, c := range cases {
		t.Run(c.pattern+"<-"+c.event, func(t *testing.T) {
			if got := MatchesEvent(c.pattern, c.event); got != c.want {
				t.Fatalf("MatchesEvent(%q, %q) = %v, want %v", c.pattern, c.event, got, c.want)
			}
		})
	}
}

func TestSubjectsForPerEra(t *testing.T) {
	cases := []struct {
		pattern   string
		legacy    []string
		canonical []string
	}{
		{"channel.follow", []string{"channel.follow"}, []string{"follow.received"}},
		{"follow.received", []string{"channel.follow"}, []string{"follow.received"}},
		{"chat.command.*", []string{"chat.command.*"}, []string{"command.*.invoked"}},
		{"command.*.invoked", []string{"chat.command.*"}, []string{"command.*.invoked"}},
		{"acme.thing", []string{"acme.thing"}, []string{"acme.thing"}},
		{">", []string{">"}, []string{">"}},
		{"follow.>", []string{"follow.>"}, []string{"follow.>"}},
	}
	for _, c := range cases {
		t.Run(c.pattern, func(t *testing.T) {
			if got := SubjectsFor(c.pattern, eventrules.BusNamesLegacy); !slices.Equal(got, c.legacy) {
				t.Errorf("legacy era: %v, want %v", got, c.legacy)
			}
			if got := SubjectsFor(c.pattern, eventrules.BusNamesCanonical); !slices.Equal(got, c.canonical) {
				t.Errorf("canonical era: %v, want %v", got, c.canonical)
			}
		})
	}
}

func TestSubjectsForRetiredWildcardCoversBothSpellingsOfEachName(t *testing.T) {
	legacy := SubjectsFor("channel.*", eventrules.BusNamesLegacy)
	canonical := SubjectsFor("channel.*", eventrules.BusNamesCanonical)
	if len(legacy) != len(canonical) {
		t.Fatalf("legacy era has %d subjects, canonical era %d", len(legacy), len(canonical))
	}
	if !slices.Contains(legacy, "channel.follow") || !slices.Contains(canonical, "follow.received") {
		t.Fatalf("channel.* lost the follow event: legacy %v canonical %v", legacy, canonical)
	}
}

// Every stored spelling of a trigger subscribes to the subject the era's bus
// carries for every spelling of the event.
func TestRegistrarSubscribesToTheEventsSubjectEveryPairing(t *testing.T) {
	eras := []eventrules.BusNames{eventrules.BusNamesLegacy, eventrules.BusNamesCanonical}
	for _, era := range eras {
		for _, pair := range spellingPairs {
			for _, stored := range []string{pair.legacy, pair.canonical} {
				t.Run(string(era)+"/"+pair.name+"/"+stored, func(t *testing.T) {
					fs := newFakeSubscriber()
					r := NewEventTriggerRegistrar(fs, nil, nil, era)
					if err := r.Register("wf", &types.TriggerConfig{Type: "event", Event: stored}); err != nil {
						t.Fatalf("register: %v", err)
					}
					for _, event := range []string{pair.legacy, pair.canonical} {
						subject := eventrules.BusName(event, era)
						if fs.subscribed[subject] != 1 {
							t.Errorf("event %q travels on %q, subscriptions %v", event, subject, fs.subscribed)
						}
					}
				})
			}
		}
	}
}

// Overlapping triggers never open a second subscription to one subject, so a
// bus delivers an event once per subject however the triggers are spelled.
func TestRegistrarOverlappingTriggersShareSubjects(t *testing.T) {
	for _, era := range []eventrules.BusNames{eventrules.BusNamesLegacy, eventrules.BusNamesCanonical} {
		t.Run(string(era), func(t *testing.T) {
			fs := newFakeSubscriber()
			r := NewEventTriggerRegistrar(fs, nil, nil, era)
			for id, stored := range map[string]string{"a": "channel.*", "b": "follow.received", "c": "channel.follow"} {
				if err := r.Register(id, &types.TriggerConfig{Type: "event", Event: stored}); err != nil {
					t.Fatalf("register %s: %v", id, err)
				}
			}
			subject := eventrules.BusName("follow.received", era)
			if fs.subscribed[subject] != 1 {
				t.Fatalf("subject %q subscribed %d times, want 1 (%v)", subject, fs.subscribed[subject], fs.subscribed)
			}
			for _, subject := range []string{"channel.follow", "follow.received"} {
				if fs.subscribed[subject] > 1 {
					t.Errorf("%q subscribed %d times", subject, fs.subscribed[subject])
				}
			}
			for _, id := range []string{"a", "b", "c"} {
				if err := r.Unregister(id, nil); err != nil {
					t.Fatalf("unregister %s: %v", id, err)
				}
			}
			if len(r.subjects) != 0 || len(r.workflows) != 0 {
				t.Fatalf("registrar still holds %v / %v", r.subjects, r.workflows)
			}
		})
	}
}

func TestRegistrarRespellingOneTriggerKeepsOneSubscription(t *testing.T) {
	fs := newFakeSubscriber()
	r := NewEventTriggerRegistrar(fs, nil, nil, eventrules.BusNamesLegacy)
	for _, stored := range []string{"channel.follow", "follow.received"} {
		if err := r.Register("wf", &types.TriggerConfig{Type: "event", Event: stored}); err != nil {
			t.Fatalf("register %q: %v", stored, err)
		}
	}
	if fs.subscribed["channel.follow"] != 1 || fs.unsubscribed["channel.follow"] != 0 {
		t.Fatalf("subscribed %v, unsubscribed %v", fs.subscribed, fs.unsubscribed)
	}
}
