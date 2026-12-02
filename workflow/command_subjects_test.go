package main

import (
	"slices"
	"testing"

	"github.com/wolfymaster/woofx3/common/cloudevents"
)

func TestServedSubjects(t *testing.T) {
	cases := []struct {
		command cloudevents.Subject
		want    []string
	}{
		{cloudevents.SubjectWorkflowExecute, []string{"workflow.execute", "workflow.run.start"}},
		{cloudevents.SubjectWorkflowCancel, []string{"workflow.cancel", "workflow.run.cancel"}},
		{cloudevents.SubjectWorkflowReplay, []string{"workflow.replay", "workflow.run.replay"}},
		{cloudevents.SubjectActionExecute, []string{"action.execute", "workflow.action.execute"}},
		{cloudevents.SubjectWorkflowCommandExecute, []string{"workflow.command.execute"}},
	}
	for _, c := range cases {
		t.Run(string(c.command), func(t *testing.T) {
			if got := servedSubjects(c.command); !slices.Equal(got, c.want) {
				t.Fatalf("servedSubjects = %v, want %v", got, c.want)
			}
		})
	}
}

// Both subjects of a command reach one handler, so a request on either gets
// the same answer.
func TestCancelOnEitherSubjectGetsTheSameReply(t *testing.T) {
	app := conditionalWorkflowApp(t)
	var replies []string
	for _, subject := range servedSubjects(cloudevents.SubjectWorkflowCancel) {
		replies = append(replies, string(app.handleWorkflowCancelRequest(fakeMsg{subject: subject, data: []byte(`{"executionId":"nope"}`)})))
	}
	if len(replies) != 2 || replies[0] != replies[1] || replies[0] != `{"outcome":"not_found"}` {
		t.Fatalf("replies = %v", replies)
	}
}
