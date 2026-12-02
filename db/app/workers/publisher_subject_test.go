package workers

import "testing"

func TestOutboxSubjectFoldsDottedEntities(t *testing.T) {
	cases := []struct {
		name      string
		entity    string
		operation string
		want      string
	}{
		{"plain", "workflow", "created", "db.workflow.created"},
		{"dotted", "module.resource.instance", "updated", "db.module_resource_instance.updated"},
		{"underscored", "workflow_execution_step", "deleted", "db.workflow_execution_step.deleted"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := outboxSubject(PublishOptions{EntityType: c.entity, Operation: c.operation}); got != c.want {
				t.Errorf("subject = %q, want %q", got, c.want)
			}
		})
	}
}
