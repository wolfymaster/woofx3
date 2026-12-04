package chatreplysteps

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/libtnb/sqlite"
	"gorm.io/gorm"
)

const lurkStep = `{"id":"run","type":"action","action":"function","function":"woofx3_chat_essentials:function:lurk","parameters":{}}`
const lurkReply = `{"id":"run-reply","type":"action","action":"chat.reply","dependsOn":["run"],"parameters":{"message":"${run.message}"}}`

func TestAddReplies(t *testing.T) {
	tests := []struct {
		name  string
		steps string
		want  string
		count int
	}{
		{"function step gains a reply", `[` + lurkStep + `]`, `[` + lurkStep + `,` + lurkReply + `]`, 1},
		{
			"reply lands right after its step",
			`[` + lurkStep + `,{"id":"other","action":"print"}]`,
			`[` + lurkStep + `,` + lurkReply + `,{"id":"other","action":"print"}]`,
			1,
		},
		{
			"existing reply is kept",
			`[` + lurkStep + `,{"id":"say","action":"chat.reply","parameters":{"message":"${run.message}"}}]`,
			`[` + lurkStep + `,{"id":"say","action":"chat.reply","parameters":{"message":"${run.message}"}}]`,
			0,
		},
		{
			"reply to another step does not count",
			`[` + lurkStep + `,{"id":"say","action":"chat.reply","parameters":{"message":"${other.message}"}}]`,
			`[` + lurkStep + `,` + lurkReply + `,{"id":"say","action":"chat.reply","parameters":{"message":"${other.message}"}}]`,
			1,
		},
		{"unlisted function", `[{"id":"a","action":"function","function":"woofx3_points:function:give_points"}]`, `[{"id":"a","action":"function","function":"woofx3_points:function:give_points"}]`, 0},
		{"step without an id", `[{"action":"function","function":"woofx3_dadjoke:function:dadjoke"}]`, `[{"action":"function","function":"woofx3_dadjoke:function:dadjoke"}]`, 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, count, err := AddReplies(test.steps)
			if err != nil {
				t.Fatalf("AddReplies: %v", err)
			}
			if count != test.count {
				t.Errorf("count = %d, want %d", count, test.count)
			}
			assertJSONEqual(t, got, test.want)
		})
	}
}

func TestAddRepliesRejectsBrokenJSON(t *testing.T) {
	if _, _, err := AddReplies(`[{`); err == nil {
		t.Fatal("AddReplies accepted broken JSON")
	}
}

func TestApplyIsIdempotent(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	for _, statement := range []string{
		`CREATE TABLE commands (id TEXT PRIMARY KEY, actions TEXT)`,
		`INSERT INTO commands VALUES ('c1', '[` + lurkStep + `]')`,
		`INSERT INTO commands VALUES ('c2', NULL)`,
		`INSERT INTO commands VALUES ('c3', '{')`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	targets := []Target{{Table: "commands", Column: "actions", JSON: "?"}}
	for run, want := range []int{1, 0} {
		got, err := Apply(db, targets)
		if err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		if got != want {
			t.Errorf("run %d added %d, want %d", run, got, want)
		}
	}
	var actions string
	db.Raw(`SELECT actions FROM commands WHERE id = 'c1'`).Scan(&actions)
	assertJSONEqual(t, actions, `[`+lurkStep+`,`+lurkReply+`]`)
}

func assertJSONEqual(t *testing.T, got, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatalf("got is not JSON: %v: %s", err, got)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("want is not JSON: %v", err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("got %s, want %s", got, want)
	}
}
