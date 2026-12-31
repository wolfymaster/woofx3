package services

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestAppendTasks(t *testing.T) {
	decode := func(raw string) []mergeTask {
		tasks, err := decodeMergeTasks(raw)
		if err != nil {
			t.Fatal(err)
		}
		return tasks
	}

	t.Run("renames a taken id and everything naming it", func(t *testing.T) {
		merged := decode(`[{"id":"step_1","type":"action"}]`)
		next := decode(`[
			{"id":"step_1","type":"action","parameters":{"n":100}},
			{"id":"step_2","type":"action","dependsOn":["step_1"],"parameters":{
				"message":"${step_1.text} ${trigger.data.step_1} ${upper(step_1.text)} step_1"}}
		]`)
		out, err := appendTasks(merged, next)
		if err != nil {
			t.Fatal(err)
		}
		written, _ := json.Marshal(out)
		text := string(written)
		for _, want := range []string{
			`"id":"step_1_2"`,
			`"dependsOn":["step_1_2"]`,
			`${step_1_2.text} ${trigger.data.step_1} ${upper(step_1_2.text)} step_1`,
			`"n":100`,
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("missing %s in %s", want, text)
			}
		}
		if got := stringList(out[1]["dependsOn"]); len(got) != 1 || got[0] != "step_1" {
			t.Fatalf("appended steps must start after the last step: %v", got)
		}
	})

	t.Run("starts after a condition, not inside its branch", func(t *testing.T) {
		merged := decode(`[
			{"id":"check","type":"condition","onTrue":["yes"]},
			{"id":"yes","type":"action","dependsOn":["check"]}
		]`)
		out, err := appendTasks(merged, decode(`[{"id":"next","type":"action"}]`))
		if err != nil {
			t.Fatal(err)
		}
		if got := stringList(out[2]["dependsOn"]); len(got) != 1 || got[0] != "check" {
			t.Fatalf("dependsOn = %v, want check", got)
		}
	})

	refused := []struct{ name, merged, next string }{
		{"side by side", `[{"id":"a"},{"id":"b"}]`, `[{"id":"c"}]`},
		{"next side by side", `[{"id":"a"}]`, `[{"id":"b"},{"id":"c"}]`},
		{"waits for two", `[{"id":"a"}]`, `[{"id":"b"},{"id":"c","dependsOn":["b","x"]}]`},
		{"same export", `[{"id":"a","exports":{"x":"1"}}]`, `[{"id":"b","exports":{"x":"2"}}]`},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := appendTasks(decode(tc.merged), decode(tc.next)); !errors.Is(err, errNotMergeable) {
				t.Fatalf("err = %v, want errNotMergeable", err)
			}
		})
	}
}
