package engine

import (
	"testing"

	"github.com/wolfymaster/woofx3/workflow/internal/types"
)

func TestRegisteringATriggerWithAnUnusableMaxEventAgeIsRefused(t *testing.T) {
	for _, text := range []string{"garbage", "PT0S", "-PT1M", "P1M"} {
		t.Run(text, func(t *testing.T) {
			engine := newExecEngine(t)
			err := engine.RegisterWorkflow(&types.WorkflowDefinition{
				ID:      "wf",
				Name:    "wf",
				Trigger: &types.TriggerConfig{Type: "event", Event: "channel.cheer", MaxEventAge: text},
			})
			if err == nil {
				t.Fatalf("a trigger with maxEventAge %q was accepted", text)
			}
		})
	}
}
