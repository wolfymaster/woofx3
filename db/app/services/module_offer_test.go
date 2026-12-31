package services

import (
	"context"
	"strings"
	"testing"
	"time"

	client "github.com/wolfymaster/woofx3/clients/db"
	"github.com/wolfymaster/woofx3/db/database"
	"github.com/wolfymaster/woofx3/db/database/dbtest"
	"github.com/wolfymaster/woofx3/db/database/models"
	repo "github.com/wolfymaster/woofx3/db/database/repository"
	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"
)

func TestOffersFollowTheirModuleOnEveryDialect(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *gorm.DB) {
		ctx := context.Background()
		modules := repo.NewModuleRepository(db, database.RandomIDs{}, func() time.Time { return time.Now().UTC() })
		svc := newTestModuleService(t, modules, nil, nil, nil, NewKindSettingsValidators())

		steps := []struct {
			name string
			sent *client.Offer
			want *client.Offer
		}{
			{"install", &client.Offer{Category: "chat.send", Lookup: true, AlsoOutsideApp: true, Icon: "message", Label: "Send"}, &client.Offer{Category: "chat.send", Lookup: true, AlsoOutsideApp: true, Icon: "message", Label: "Send"}},
			{"update to never offered", &client.Offer{Internal: true}, &client.Offer{Internal: true}},
			{"update to a kind of thing", &client.Offer{ResourceKind: "greeter:wave"}, &client.Offer{ResourceKind: "greeter:wave"}},
			{"update to a category again", &client.Offer{Category: "chat.reply"}, &client.Offer{Category: "chat.reply"}},
			{"update by a registrar that sends none", nil, &client.Offer{}},
		}
		for _, step := range steps {
			if _, err := svc.RegisterTriggers(ctx, &client.RegisterTriggersRequest{
				ModuleId: "greeter",
				Triggers: []*client.TriggerInput{{Name: "Greeted", ManifestId: "greeted", Event: "greeter.greeted", ConfigSchema: "[]", Offer: step.sent}},
			}); err != nil {
				t.Fatalf("%s: register trigger: %v", step.name, err)
			}
			if _, err := svc.RegisterActions(ctx, &client.RegisterActionsRequest{
				ModuleId: "greeter",
				Actions:  []*client.ActionInput{{Name: "Greet", ManifestId: "greet", ParamsSchema: "[]", Offer: step.sent}},
			}); err != nil {
				t.Fatalf("%s: register action: %v", step.name, err)
			}

			triggers, err := svc.ListTriggers(ctx, &client.ListTriggersRequest{})
			if err != nil || len(triggers.Triggers) != 1 {
				t.Fatalf("%s: got %d triggers (%v), want 1", step.name, len(triggers.GetTriggers()), err)
			}
			if got := triggers.Triggers[0].Offer; !proto.Equal(got, step.want) {
				t.Errorf("%s: trigger offer = %v, want %v", step.name, got, step.want)
			}
			actions, err := svc.ListActions(ctx, &client.ListActionsRequest{})
			if err != nil || len(actions.Actions) != 1 {
				t.Fatalf("%s: got %d actions (%v), want 1", step.name, len(actions.GetActions()), err)
			}
			if got := actions.Actions[0].Offer; !proto.Equal(got, step.want) {
				t.Errorf("%s: action offer = %v, want %v", step.name, got, step.want)
			}
		}

		_, err := svc.RegisterTriggers(ctx, &client.RegisterTriggersRequest{
			ModuleId: "greeter",
			Triggers: []*client.TriggerInput{{Name: "Both", ManifestId: "both", ConfigSchema: "[]", Offer: &client.Offer{Category: "chat.send", Internal: true}}},
		})
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "check constraint") {
			t.Errorf("a category on an internal trigger: got %v, want the table's check to refuse it", err)
		}

		if _, err := svc.DeleteTriggersByModuleId(ctx, &client.DeleteByModuleIdRequest{ModuleId: "greeter"}); err != nil {
			t.Fatalf("uninstall triggers: %v", err)
		}
		if _, err := svc.DeleteActionsByModuleId(ctx, &client.DeleteByModuleIdRequest{ModuleId: "greeter"}); err != nil {
			t.Fatalf("uninstall actions: %v", err)
		}
		for _, table := range []string{models.Trigger{}.TableName(), models.Action{}.TableName()} {
			var left int64
			if err := db.Table(table).Count(&left).Error; err != nil || left != 0 {
				t.Errorf("%d %s left after uninstall (%v)", left, table, err)
			}
		}
	})
}
