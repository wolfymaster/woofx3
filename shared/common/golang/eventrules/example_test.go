package eventrules_test

import (
	"fmt"
	"time"

	"github.com/wolfymaster/woofx3/common/eventrules"
)

func ExampleClassify() {
	catalog := eventrules.StaticCatalog()
	facts, err := eventrules.Classify(catalog, eventrules.Envelope{
		Type:     "channel.cheer",
		Source:   "twitch",
		Platform: "twitch",
		Time:     "2026-01-02T03:04:05Z",
		Data:     map[string]any{"userId": "1001", "userName": "fan", "amount": float64(100)},
	})
	if err != nil {
		fmt.Println("malformed:", err)
		return
	}
	now := time.Date(2026, 1, 2, 3, 4, 35, 0, time.UTC)
	fmt.Println(facts.Actor.Login, *facts.Amount)
	fmt.Println(eventrules.Metric(facts), eventrules.StreamTally(facts), eventrules.IsFresh(facts, now, nil))
	fmt.Println(eventrules.MayPublish(eventrules.PublisherWorkflow, "channel.cheer"))
	// Output:
	// fan 100
	// true true true
	// refused: platformEvent ("channel.")
}
