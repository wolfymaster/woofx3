package services

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/twitchtv/twirp"
	client "github.com/wolfymaster/woofx3/clients/db"
)

func claimNamespace(svc *moduleService, moduleID, namespace, version string) (*client.ModuleResponse, error) {
	return svc.CreateModule(context.Background(), &client.CreateModuleRequest{
		Name:           moduleID,
		ModuleId:       moduleID,
		Version:        version,
		Manifest:       "{}",
		ModuleKey:      moduleID + ":" + version + ":abcdef0",
		CreatedByType:  "CLIENT",
		CreatedByRef:   "client-1",
		EventNamespace: namespace,
	})
}

func TestEventNamespaceClaims(t *testing.T) {
	t.Run("a claim is recorded and read back", func(t *testing.T) {
		svc := newProvenanceSvc(t)
		res, err := claimNamespace(svc, "kofi_mod", "kofi", "1.0.0")
		if err != nil {
			t.Fatalf("CreateModule: %v", err)
		}
		if got := res.Module.GetEventNamespace(); got != "kofi" {
			t.Fatalf("event namespace = %q, want kofi", got)
		}
	})

	t.Run("a second module claiming it is refused naming the namespace and holder", func(t *testing.T) {
		svc := newProvenanceSvc(t)
		if _, err := claimNamespace(svc, "kofi_mod", "kofi", "1.0.0"); err != nil {
			t.Fatalf("first claim: %v", err)
		}
		_, err := claimNamespace(svc, "other_mod", "kofi", "1.0.0")
		var twerr twirp.Error
		if !errors.As(err, &twerr) || twerr.Code() != twirp.AlreadyExists {
			t.Fatalf("second claim: got %v, want AlreadyExists", err)
		}
		if msg := twerr.Msg(); msg == "" || !strings.Contains(msg, `"kofi"`) || !strings.Contains(msg, "kofi_mod") {
			t.Fatalf("message %q names neither the namespace nor its holder", msg)
		}
	})

	t.Run("an update keeps its own claim", func(t *testing.T) {
		svc := newProvenanceSvc(t)
		if _, err := claimNamespace(svc, "kofi_mod", "kofi", "1.0.0"); err != nil {
			t.Fatalf("first claim: %v", err)
		}
		res, err := claimNamespace(svc, "kofi_mod", "kofi", "1.1.0")
		if err != nil {
			t.Fatalf("update: %v", err)
		}
		if got := res.Module.GetEventNamespace(); got != "kofi" {
			t.Fatalf("event namespace after update = %q, want kofi", got)
		}
	})

	t.Run("an update that drops the claim releases it", func(t *testing.T) {
		svc := newProvenanceSvc(t)
		if _, err := claimNamespace(svc, "kofi_mod", "kofi", "1.0.0"); err != nil {
			t.Fatalf("first claim: %v", err)
		}
		if _, err := claimNamespace(svc, "kofi_mod", "", "1.1.0"); err != nil {
			t.Fatalf("update without a claim: %v", err)
		}
		if _, err := claimNamespace(svc, "other_mod", "kofi", "1.0.0"); err != nil {
			t.Fatalf("claim after release: %v", err)
		}
	})

	t.Run("modules without a claim never collide", func(t *testing.T) {
		svc := newProvenanceSvc(t)
		for _, id := range []string{"a_mod", "b_mod", "c_mod"} {
			if _, err := claimNamespace(svc, id, "", "1.0.0"); err != nil {
				t.Fatalf("%s: %v", id, err)
			}
		}
	})

	t.Run("deleting the module releases its claim", func(t *testing.T) {
		svc := newProvenanceSvc(t)
		if _, err := claimNamespace(svc, "kofi_mod", "kofi", "1.0.0"); err != nil {
			t.Fatalf("first claim: %v", err)
		}
		if _, err := svc.DeleteModule(context.Background(), &client.DeleteModuleRequest{Name: "kofi_mod"}); err != nil {
			t.Fatalf("DeleteModule: %v", err)
		}
		if _, err := claimNamespace(svc, "other_mod", "kofi", "1.0.0"); err != nil {
			t.Fatalf("claim after delete: %v", err)
		}
	})
}
