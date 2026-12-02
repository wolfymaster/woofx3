package workers

import (
	"testing"

	"github.com/wolfymaster/woofx3/common/eventrules"
)

func TestOutboxSubjectsPerEra(t *testing.T) {
	cases := []struct {
		name        string
		entity      string
		operation   string
		era         eventrules.BusNames
		wantSubject string
		wantType    string
	}{
		{"legacy plain", "workflow", "created", eventrules.BusNamesLegacy, "db.workflow.created.system", "workflow.created"},
		{"legacy dotted", "module.resource.instance", "updated", eventrules.BusNamesLegacy, "db.module.resource.instance.updated.system", "module.resource.instance.updated"},
		{"canonical plain", "workflow", "created", eventrules.BusNamesCanonical, "db.workflow.created", "db.workflow.created"},
		{"canonical dotted", "module.resource.instance", "updated", eventrules.BusNamesCanonical, "db.module_resource_instance.updated", "db.module_resource_instance.updated"},
		{"canonical underscored", "workflow_execution_step", "deleted", eventrules.BusNamesCanonical, "db.workflow_execution_step.deleted", "db.workflow_execution_step.deleted"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			opts := PublishOptions{EntityType: c.entity, Operation: c.operation}
			if got := busSubjectFor(opts, c.era); got != c.wantSubject {
				t.Errorf("subject = %q, want %q", got, c.wantSubject)
			}
			if got := outboxTypeFor(opts, c.era); got != c.wantType {
				t.Errorf("type = %q, want %q", got, c.wantType)
			}
		})
	}
}
