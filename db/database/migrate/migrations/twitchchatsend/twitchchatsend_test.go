package twitchchatsend

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/libtnb/sqlite"
	"gorm.io/gorm"
)

func TestRewrite(t *testing.T) {
	tests := []struct {
		name  string
		steps string
		want  string
		count int
	}{
		{
			name:  "function step becomes chat.reply",
			steps: `[{"id":"a","type":"action","action":"function","function":"woofx3_twitch:function:sendChatMessage","parameters":{"message":"hi ${trigger.data.chatter}"}}]`,
			want:  `[{"id":"a","type":"action","action":"chat.reply","parameters":{"message":"hi ${trigger.data.chatter}"}}]`,
			count: 1,
		},
		{
			name:  "module action id becomes chat.reply",
			steps: `[{"id":"a","type":"action","action":"woofx3_twitch:action:twitch.chat.send","parameters":{"message":"yo"}}]`,
			want:  `[{"id":"a","type":"action","action":"chat.reply","parameters":{"message":"yo"}}]`,
			count: 1,
		},
		{
			name:  "other function is untouched",
			steps: `[{"id":"a","action":"function","function":"woofx3_twitch:function:shoutout","parameters":{"user":"x"}}]`,
			want:  `[{"id":"a","action":"function","function":"woofx3_twitch:function:shoutout","parameters":{"user":"x"}}]`,
		},
		{
			name:  "step without a message is untouched",
			steps: `[{"id":"a","action":"function","function":"woofx3_twitch:function:sendChatMessage"}]`,
			want:  `[{"id":"a","action":"function","function":"woofx3_twitch:function:sendChatMessage"}]`,
		},
		{
			name:  "already migrated list is untouched",
			steps: `[{"id":"a","action":"chat.reply","parameters":{"message":"hi"}}]`,
			want:  `[{"id":"a","action":"chat.reply","parameters":{"message":"hi"}}]`,
		},
		{
			name:  "nested step is found",
			steps: `[{"id":"g","parallel":[{"id":"a","action":"function","function":"woofx3_twitch:function:sendChatMessage","parameters":{"message":"hi"}}]}]`,
			want:  `[{"id":"g","parallel":[{"id":"a","action":"chat.reply","parameters":{"message":"hi"}}]}]`,
			count: 1,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, count, err := Rewrite(test.steps)
			if err != nil {
				t.Fatalf("Rewrite: %v", err)
			}
			if count != test.count {
				t.Errorf("count = %d, want %d", count, test.count)
			}
			assertJSONEqual(t, got, test.want)
		})
	}
}

func TestRewriteRejectsBrokenJSON(t *testing.T) {
	if _, _, err := Rewrite(`[{`); err == nil {
		t.Fatal("Rewrite accepted broken JSON")
	}
}

func TestApplyRewritesBothTablesAndIsIdempotent(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	for _, statement := range []string{
		`CREATE TABLE workflow_definitions (id TEXT PRIMARY KEY, steps TEXT)`,
		`CREATE TABLE commands (id TEXT PRIMARY KEY, actions TEXT)`,
		`INSERT INTO workflow_definitions VALUES ('w1', '[{"id":"a","action":"function","function":"woofx3_twitch:function:sendChatMessage","parameters":{"message":"hi"}}]')`,
		`INSERT INTO workflow_definitions VALUES ('w2', NULL)`,
		`INSERT INTO workflow_definitions VALUES ('w3', '{')`,
		`INSERT INTO commands VALUES ('c1', '[{"id":"action-1","action":"function","function":"woofx3_twitch:function:sendChatMessage","parameters":{"message":"yo"}}]')`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	targets := []Target{
		{Table: "workflow_definitions", Column: "steps", JSON: "?"},
		{Table: "commands", Column: "actions", JSON: "?"},
	}

	for run, want := range []int{2, 0} {
		got, err := Apply(db, targets)
		if err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		if got != want {
			t.Errorf("run %d rewrote %d, want %d", run, got, want)
		}
	}

	var steps, actions string
	db.Raw(`SELECT steps FROM workflow_definitions WHERE id = 'w1'`).Scan(&steps)
	db.Raw(`SELECT actions FROM commands WHERE id = 'c1'`).Scan(&actions)
	assertJSONEqual(t, steps, `[{"id":"a","action":"chat.reply","parameters":{"message":"hi"}}]`)
	assertJSONEqual(t, actions, `[{"id":"action-1","action":"chat.reply","parameters":{"message":"yo"}}]`)
}

func TestRepair(t *testing.T) {
	const legacyRow = `[{"id":"action-1","$ref":"woofx3_twitch:action:twitch.chat.send","type":"action","action":"function","function":"woofx3_twitch:function:sendChatMessage","parameters":{"message":"awoo"}},` +
		`{"id":"send-chat-message","$ref":"woofx3:action:chat.reply","type":"action","action":"chat.reply","dependsOn":["action-1"],"parameters":{"message":"test","platform":"origin"}}]`
	tests := []struct {
		name  string
		steps string
		want  string
		count int
	}{
		{
			name:  "legacy step saved again keeps its sibling and gets the new ref",
			steps: legacyRow,
			want: `[{"id":"action-1","$ref":"woofx3:action:chat.reply","type":"action","action":"chat.reply","parameters":{"message":"awoo"}},` +
				`{"id":"send-chat-message","$ref":"woofx3:action:chat.reply","type":"action","action":"chat.reply","dependsOn":["action-1"],"parameters":{"message":"test","platform":"origin"}}]`,
			count: 1,
		},
		{
			name:  "converted step still naming the Twitch ref is corrected",
			steps: `[{"id":"a","$ref":"woofx3_twitch:action:twitch.chat.send","action":"chat.reply","parameters":{"message":"hi"}}]`,
			want:  `[{"id":"a","$ref":"woofx3:action:chat.reply","action":"chat.reply","parameters":{"message":"hi"}}]`,
			count: 1,
		},
		{
			name:  "legacy step without a ref gains one",
			steps: `[{"id":"a","action":"function","function":"woofx3_twitch:function:sendChatMessage","parameters":{"message":"hi"}}]`,
			want:  `[{"id":"a","$ref":"woofx3:action:chat.reply","action":"chat.reply","parameters":{"message":"hi"}}]`,
			count: 1,
		},
		{
			name:  "chat.reply with another ref or none is untouched",
			steps: `[{"id":"a","action":"chat.reply","parameters":{"message":"hi"}},{"id":"b","$ref":"woofx3:action:chat.reply","action":"chat.reply","parameters":{"message":"hi"}}]`,
			want:  `[{"id":"a","action":"chat.reply","parameters":{"message":"hi"}},{"id":"b","$ref":"woofx3:action:chat.reply","action":"chat.reply","parameters":{"message":"hi"}}]`,
		},
		{
			name:  "legacy step without a message is untouched",
			steps: `[{"id":"a","$ref":"woofx3_twitch:action:twitch.chat.send","action":"function","function":"woofx3_twitch:function:sendChatMessage"}]`,
			want:  `[{"id":"a","$ref":"woofx3_twitch:action:twitch.chat.send","action":"function","function":"woofx3_twitch:function:sendChatMessage"}]`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, count, err := Repair(test.steps)
			if err != nil {
				t.Fatalf("Repair: %v", err)
			}
			if count != test.count {
				t.Errorf("count = %d, want %d", count, test.count)
			}
			assertJSONEqual(t, got, test.want)
		})
	}
}

func TestApplyRepairIsIdempotent(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	for _, statement := range []string{
		`CREATE TABLE workflow_definitions (id TEXT PRIMARY KEY, steps TEXT)`,
		`CREATE TABLE commands (id TEXT PRIMARY KEY, actions TEXT)`,
		`INSERT INTO commands VALUES ('c1', '[{"id":"action-1","$ref":"woofx3_twitch:action:twitch.chat.send","type":"action","action":"function","function":"woofx3_twitch:function:sendChatMessage","parameters":{"message":"awoo"}}]')`,
		`INSERT INTO workflow_definitions VALUES ('w1', '[{"id":"a","$ref":"woofx3_twitch:action:twitch.chat.send","action":"chat.reply","parameters":{"message":"hi"}}]')`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	targets := []Target{
		{Table: "workflow_definitions", Column: "steps", JSON: "?"},
		{Table: "commands", Column: "actions", JSON: "?"},
	}

	for run, want := range []int{2, 0} {
		got, err := ApplyRepair(db, targets)
		if err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		if got != want {
			t.Errorf("run %d repaired %d, want %d", run, got, want)
		}
	}

	var steps, actions string
	db.Raw(`SELECT steps FROM workflow_definitions WHERE id = 'w1'`).Scan(&steps)
	db.Raw(`SELECT actions FROM commands WHERE id = 'c1'`).Scan(&actions)
	assertJSONEqual(t, steps, `[{"id":"a","$ref":"woofx3:action:chat.reply","action":"chat.reply","parameters":{"message":"hi"}}]`)
	assertJSONEqual(t, actions, `[{"id":"action-1","$ref":"woofx3:action:chat.reply","type":"action","action":"chat.reply","parameters":{"message":"awoo"}}]`)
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
