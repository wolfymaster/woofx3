package facts

import "testing"

// A fact source stored in either spelling of an event name counts the event
// in either spelling.
func TestIndexSourcesForEverySpellingPairing(t *testing.T) {
	cases := []struct {
		stored string
		events []string
		want   bool
	}{
		{"channel.follow", []string{"channel.follow", "follow.received"}, true},
		{"follow.received", []string{"channel.follow", "follow.received"}, true},
		{"channel.*", []string{"channel.follow", "follow.received", "bits.cheered"}, true},
		{"channel.>", []string{"channel.follow", "follow.received"}, true},
		{"follow.>", []string{"follow.received", "channel.follow"}, true},
		{"chat.command.*", []string{"chat.command.hello", "command.hello.invoked"}, true},
		{"command.*.invoked", []string{"chat.command.hello", "command.hello.invoked"}, true},
		{"channel.follow", []string{"bits.cheered", "channel.cheer"}, false},
		{"follow.received", []string{"bits.cheered", "channel.cheer"}, false},
		{"channel.*", []string{"acme.thing"}, false},
	}
	for _, c := range cases {
		idx, err := buildIndex([]FactDefinition{
			definition("f", AggregateCount, FactSource{Trigger: "t", EventPattern: c.stored, IdentityPath: "userId"}),
		})
		if err != nil {
			t.Fatalf("buildIndex(%q): %v", c.stored, err)
		}
		for _, event := range c.events {
			t.Run(c.stored+"<-"+event, func(t *testing.T) {
				if got := len(idx.sourcesFor(event)) == 1; got != c.want {
					t.Fatalf("source %q counts event %q = %v, want %v", c.stored, event, got, c.want)
				}
			})
		}
	}
}

func TestIndexKeepsOneSourceListAcrossSpellings(t *testing.T) {
	idx, err := buildIndex([]FactDefinition{
		definition("a", AggregateCount, FactSource{Trigger: "t", EventPattern: "channel.follow", IdentityPath: "userId"}),
		definition("b", AggregateCount, FactSource{Trigger: "t", EventPattern: "follow.received", IdentityPath: "userId"}),
	})
	if err != nil {
		t.Fatalf("buildIndex: %v", err)
	}
	got := idx.sourcesFor("follow.received")
	if len(got) != 2 || got[0].factID != "a" || got[1].factID != "b" {
		t.Fatalf("sources = %v, want a then b", got)
	}
}
