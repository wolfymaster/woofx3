package facts

import "testing"

func TestIndexSourcesForEveryPatternShape(t *testing.T) {
	cases := []struct {
		stored string
		events []string
		want   bool
	}{
		{"follow.received", []string{"follow.received"}, true},
		{"*.received", []string{"follow.received"}, true},
		{"command.*.invoked", []string{"command.hello.invoked"}, true},
		{"follow.>", []string{"follow.received"}, true},
		{"follow.received", []string{"bits.cheered"}, false},
		{"*.received", []string{"acme.thing"}, false},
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

func TestIndexKeepsOneSourceListPerPattern(t *testing.T) {
	idx, err := buildIndex([]FactDefinition{
		definition("a", AggregateCount, FactSource{Trigger: "t", EventPattern: "follow.received", IdentityPath: "userId"}),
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
