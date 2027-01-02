package services

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/twitchtv/twirp"
	client "github.com/wolfymaster/woofx3/clients/db"
	"github.com/wolfymaster/woofx3/db/app/workers"
	"github.com/wolfymaster/woofx3/db/database/dbtest"
	"github.com/wolfymaster/woofx3/db/database/models"
	repo "github.com/wolfymaster/woofx3/db/database/repository"
	"gorm.io/gorm"
)

var clientClock = time.Date(2026, 10, 22, 9, 30, 0, 0, time.UTC)

const pairedOrigin = "http://localhost:5173"

func newClientSvc(t *testing.T, db *gorm.DB) client.ClientService {
	t.Helper()
	publisher := workers.NewEventPublisher(repo.NewDbEventRepository(db), slog.New(slog.DiscardHandler))
	svc, err := NewClientService(repo.NewClientRepository(db), publisher, func() time.Time { return clientClock })
	if err != nil {
		t.Fatalf("NewClientService: %v", err)
	}
	return svc
}

func clientEvents(t *testing.T, db *gorm.DB) []models.WorkerEvent {
	t.Helper()
	var events []models.WorkerEvent
	if err := db.Where("entity_type = ?", "client").Order("created_at, nats_subject").Find(&events).Error; err != nil {
		t.Fatalf("read outbox: %v", err)
	}
	return events
}

func createClient(t *testing.T, svc client.ClientService, req *client.CreateClientRequest) *client.Client {
	t.Helper()
	resp, err := svc.CreateClient(context.Background(), req)
	if err != nil {
		t.Fatalf("CreateClient: %v", err)
	}
	return resp.Client
}

func TestClientServiceCreatesEachKind(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *gorm.DB) {
		svc := newClientSvc(t, db)

		registered := createClient(t, svc, &client.CreateClientRequest{
			Description: "desktop", Kind: client.ClientKind_CLIENT_KIND_REGISTERED,
			CallbackUrl: "http://cb", CallbackToken: "callback-token",
		})
		paired := createClient(t, svc, &client.CreateClientRequest{
			Description: "Chrome on Windows", Kind: client.ClientKind_CLIENT_KIND_PAIRED, Origin: pairedOrigin,
		})

		if registered.ClientSecret == "" || paired.ClientSecret == "" {
			t.Fatal("a created client came back without its secret")
		}
		if registered.Kind != client.ClientKind_CLIENT_KIND_REGISTERED || registered.Origin != "" {
			t.Errorf("registered client = %v %q", registered.Kind, registered.Origin)
		}
		if paired.Kind != client.ClientKind_CLIENT_KIND_PAIRED || paired.Origin != pairedOrigin {
			t.Errorf("paired client = %v %q", paired.Kind, paired.Origin)
		}
		if !registered.CreatedAt.AsTime().Equal(clientClock) {
			t.Errorf("created_at = %v, want %v", registered.CreatedAt.AsTime(), clientClock)
		}

		listed, err := svc.ListClients(context.Background(), &client.ListClientsRequest{})
		if err != nil {
			t.Fatalf("ListClients: %v", err)
		}
		if len(listed.Clients) != 2 {
			t.Fatalf("listed %d clients, want 2", len(listed.Clients))
		}
		for _, c := range listed.Clients {
			if c.Kind == client.ClientKind_CLIENT_KIND_UNSPECIFIED || !c.CreatedAt.AsTime().Equal(clientClock) {
				t.Errorf("listed client %s lost its kind or created_at: %v %v", c.ClientId, c.Kind, c.CreatedAt.AsTime())
			}
			if c.LastAuthenticatedAt != nil {
				t.Errorf("client %s has a last authentication before any was recorded", c.ClientId)
			}
		}
	})
}

func TestClientServiceRefusesAKindThatDoesNotMatchItsOrigin(t *testing.T) {
	cases := []struct {
		name   string
		kind   client.ClientKind
		origin string
	}{
		{"no kind", client.ClientKind_CLIENT_KIND_UNSPECIFIED, ""},
		{"a paired client without an origin", client.ClientKind_CLIENT_KIND_PAIRED, ""},
		{"a registered client with an origin", client.ClientKind_CLIENT_KIND_REGISTERED, pairedOrigin},
	}
	dbtest.ForEachDialect(t, func(t *testing.T, db *gorm.DB) {
		svc := newClientSvc(t, db)
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := svc.CreateClient(context.Background(), &client.CreateClientRequest{
					Description: "x", Kind: tc.kind, Origin: tc.origin,
				})
				var twerr twirp.Error
				if !errors.As(err, &twerr) || (twerr.Code() != twirp.InvalidArgument && twerr.Code() != twirp.Malformed) {
					t.Fatalf("err = %v, want an invalid argument", err)
				}
			})
		}
		var rows int64
		if err := db.Model(&models.Client{}).Count(&rows).Error; err != nil {
			t.Fatalf("count clients: %v", err)
		}
		if rows != 0 || len(clientEvents(t, db)) != 0 {
			t.Errorf("a refused client left %d rows and %d events", rows, len(clientEvents(t, db)))
		}
	})
}

func TestClientServiceWritesOutboxEventsWithoutSecrets(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *gorm.DB) {
		svc := newClientSvc(t, db)
		created := createClient(t, svc, &client.CreateClientRequest{
			Description: "Chrome on Windows", Kind: client.ClientKind_CLIENT_KIND_PAIRED, Origin: pairedOrigin,
			CallbackToken: "callback-token",
		})
		if _, err := svc.DeleteClient(context.Background(), &client.DeleteClientRequest{Id: created.Id}); err != nil {
			t.Fatalf("DeleteClient: %v", err)
		}

		events := clientEvents(t, db)
		subjects := make([]string, 0, len(events))
		for _, event := range events {
			subjects = append(subjects, event.NATSSubject)
		}
		if strings.Join(subjects, ",") != "db.client.created,db.client.deleted" {
			t.Fatalf("subjects = %v", subjects)
		}
		for _, event := range events {
			if strings.Contains(event.Payload, created.ClientSecret) || strings.Contains(event.Payload, "callback-token") {
				t.Errorf("%s carries a secret: %s", event.NATSSubject, event.Payload)
			}
			var data clientChangeData
			if err := json.Unmarshal([]byte(event.Payload), &data); err != nil {
				t.Fatalf("payload: %v", err)
			}
			want := clientChangeData{
				ID: created.Id, ClientID: created.ClientId, Description: "Chrome on Windows",
				Kind: models.ClientKindPaired, Origin: data.Origin,
			}
			if data != want || data.Origin == nil || *data.Origin != pairedOrigin {
				t.Errorf("%s payload = %+v", event.NATSSubject, data)
			}
		}
	})
}

func TestClientServiceDeletingAMissingClientRecordsNothing(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *gorm.DB) {
		svc := newClientSvc(t, db)

		status, err := svc.DeleteClient(context.Background(), &client.DeleteClientRequest{Id: "999"})
		if err != nil {
			t.Fatalf("DeleteClient: %v", err)
		}
		if status.Code != client.ResponseStatus_OK || len(clientEvents(t, db)) != 0 {
			t.Errorf("status = %v, events = %d", status.Code, len(clientEvents(t, db)))
		}
	})
}

func TestClientServiceRecordsAuthentication(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *gorm.DB) {
		svc := newClientSvc(t, db)
		ctx := context.Background()
		created := createClient(t, svc, &client.CreateClientRequest{
			Description: "desktop", Kind: client.ClientKind_CLIENT_KIND_REGISTERED,
		})

		status, err := svc.RecordClientAuthentication(ctx, &client.RecordClientAuthenticationRequest{ClientId: created.ClientId})
		if err != nil || status.Code != client.ResponseStatus_OK {
			t.Fatalf("RecordClientAuthentication = %v, %v", status, err)
		}
		got, err := svc.GetClient(ctx, &client.GetClientRequest{ClientId: created.ClientId})
		if err != nil {
			t.Fatalf("GetClient: %v", err)
		}
		if got.Client.LastAuthenticatedAt == nil || !got.Client.LastAuthenticatedAt.AsTime().Equal(clientClock) {
			t.Errorf("last_authenticated_at = %v, want %v", got.Client.LastAuthenticatedAt, clientClock)
		}

		missing, err := svc.RecordClientAuthentication(ctx, &client.RecordClientAuthenticationRequest{
			ClientId: "00000000-0000-0000-0000-000000000000",
		})
		if err != nil || missing.Code != client.ResponseStatus_NOT_FOUND {
			t.Errorf("unknown client = %v, %v; want NOT_FOUND", missing, err)
		}
		if _, err := svc.RecordClientAuthentication(ctx, &client.RecordClientAuthenticationRequest{ClientId: "nope"}); err == nil {
			t.Error("a client id that is not a UUID was accepted")
		}
	})
}

func TestNewClientServiceNeedsItsDependencies(t *testing.T) {
	publisher := workers.NewEventPublisher(nil, slog.New(slog.DiscardHandler))
	if _, err := NewClientService(nil, nil, time.Now); err == nil {
		t.Error("no publisher was accepted")
	}
	if _, err := NewClientService(nil, publisher, nil); err == nil {
		t.Error("no clock was accepted")
	}
}

func TestClientServiceConcurrentDeletesOfOneClientBothSucceedAndRecordOnce(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *gorm.DB) {
		svc := newClientSvc(t, db)
		created := createClient(t, svc, &client.CreateClientRequest{
			Description: "desktop", Kind: client.ClientKind_CLIENT_KIND_REGISTERED,
		})

		var wg sync.WaitGroup
		statuses := make([]*client.ResponseStatus, 2)
		errs := make([]error, 2)
		for i := range statuses {
			wg.Add(1)
			go func() {
				defer wg.Done()
				statuses[i], errs[i] = svc.DeleteClient(context.Background(), &client.DeleteClientRequest{Id: created.Id})
			}()
		}
		wg.Wait()

		for i := range statuses {
			if errs[i] != nil || statuses[i].Code != client.ResponseStatus_OK {
				t.Errorf("delete %d = %v, %v; want OK", i, statuses[i], errs[i])
			}
		}
		deletes := 0
		for _, event := range clientEvents(t, db) {
			if event.Operation == "deleted" {
				deletes++
			}
		}
		if deletes != 1 {
			t.Errorf("recorded %d deletions, want 1", deletes)
		}
	})
}

func TestClientServiceSetClientEventsTarget(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *gorm.DB) {
		svc := newClientSvc(t, db)
		registered := createClient(t, svc, &client.CreateClientRequest{
			Description: "dashboard", Kind: client.ClientKind_CLIENT_KIND_REGISTERED,
			CallbackUrl: "https://cb", CallbackToken: "callback-token",
		})

		cases := []struct {
			name       string
			id         string
			url, token string
			wantCode   client.ResponseStatus_Code
		}{
			{"sets a target", registered.Id, "https://events", "events-token", client.ResponseStatus_OK},
			{"replaces it", registered.Id, "https://events-2", "events-token-2", client.ResponseStatus_OK},
			{"clears it", registered.Id, "", "", client.ResponseStatus_OK},
			{"sets on an unknown id", "999999", "https://events", "events-token", client.ResponseStatus_NOT_FOUND},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				resp, err := svc.SetClientEventsTarget(context.Background(), &client.SetClientEventsTargetRequest{
					Id: tc.id, EventsUrl: tc.url, EventsToken: tc.token,
				})
				if err != nil {
					t.Fatalf("SetClientEventsTarget: %v", err)
				}
				if resp.Status.Code != tc.wantCode {
					t.Fatalf("code = %v, want %v", resp.Status.Code, tc.wantCode)
				}
				if tc.wantCode != client.ResponseStatus_OK {
					return
				}
				if resp.Client.EventsUrl != tc.url || resp.Client.EventsToken != tc.token {
					t.Errorf("target = %q %q, want %q %q", resp.Client.EventsUrl, resp.Client.EventsToken, tc.url, tc.token)
				}
				if resp.Client.CallbackUrl != "https://cb" || resp.Client.CallbackToken != "callback-token" {
					t.Errorf("callback changed to %q %q", resp.Client.CallbackUrl, resp.Client.CallbackToken)
				}
			})
		}
	})
}

func TestClientServiceRefusesAHalfEventsTarget(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *gorm.DB) {
		svc := newClientSvc(t, db)
		registered := createClient(t, svc, &client.CreateClientRequest{
			Description: "dashboard", Kind: client.ClientKind_CLIENT_KIND_REGISTERED,
			EventsUrl: "https://events", EventsToken: "events-token",
		})
		if registered.EventsUrl != "https://events" || registered.EventsToken != "events-token" {
			t.Errorf("created target = %q %q", registered.EventsUrl, registered.EventsToken)
		}

		_, createErr := svc.CreateClient(context.Background(), &client.CreateClientRequest{
			Description: "half", Kind: client.ClientKind_CLIENT_KIND_REGISTERED, EventsUrl: "https://events",
		})
		_, setErr := svc.SetClientEventsTarget(context.Background(), &client.SetClientEventsTargetRequest{
			Id: registered.Id, EventsToken: "events-token",
		})
		for name, err := range map[string]error{"create": createErr, "set": setErr} {
			var twerr twirp.Error
			if !errors.As(err, &twerr) || twerr.Code() != twirp.InvalidArgument {
				t.Errorf("%s with half a target: err = %v, want InvalidArgument", name, err)
			}
		}
	})
}

func newAPIKeyRequest() *client.CreateClientRequest {
	return &client.CreateClientRequest{
		Description: "stream deck", Kind: client.ClientKind_CLIENT_KIND_API_KEY,
		Scopes: []string{"stream:read", "stream:control"},
	}
}

func TestClientServiceReturnsAnAPIKeysKindAndScopes(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *gorm.DB) {
		svc := newClientSvc(t, db)
		ctx := context.Background()
		created := createClient(t, svc, newAPIKeyRequest())
		registered := createClient(t, svc, &client.CreateClientRequest{
			Description: "desktop", Kind: client.ClientKind_CLIENT_KIND_REGISTERED,
		})

		validated, err := svc.ValidateClient(ctx, &client.ValidateClientRequest{
			ClientId: created.ClientId, ClientSecret: created.ClientSecret,
		})
		if err != nil || validated.Status.Code != client.ResponseStatus_OK {
			t.Fatalf("ValidateClient = %v, %v", validated, err)
		}
		got, err := svc.GetClient(ctx, &client.GetClientRequest{ClientId: created.ClientId})
		if err != nil {
			t.Fatalf("GetClient: %v", err)
		}
		listed, err := svc.ListClients(ctx, &client.ListClientsRequest{})
		if err != nil {
			t.Fatalf("ListClients: %v", err)
		}
		seen := map[string]*client.Client{"created": created, "validated": validated.Client, "read": got.Client}
		for _, c := range listed.Clients {
			if c.ClientSecret != "" {
				t.Errorf("listed client %s carries its secret", c.ClientId)
			}
			if c.ClientId == created.ClientId {
				seen["listed"] = c
			} else if c.ClientId == registered.ClientId && len(c.Scopes) != 0 {
				t.Errorf("a registered client has scopes %v", c.Scopes)
			}
		}
		if len(seen) != 4 {
			t.Fatal("the API key is not listed")
		}
		for name, c := range seen {
			if c.Kind != client.ClientKind_CLIENT_KIND_API_KEY || strings.Join(c.Scopes, " ") != "stream:read stream:control" {
				t.Errorf("%s API key = %v %v", name, c.Kind, c.Scopes)
			}
		}
	})
}

func TestClientServiceRefusesMismatchedAPIKeys(t *testing.T) {
	cases := []struct {
		name   string
		change func(req *client.CreateClientRequest)
	}{
		{"no scopes", func(req *client.CreateClientRequest) { req.Scopes = nil }},
		{"an empty scope", func(req *client.CreateClientRequest) { req.Scopes = []string{""} }},
		{"an origin", func(req *client.CreateClientRequest) { req.Origin = pairedOrigin }},
		{"a callback", func(req *client.CreateClientRequest) { req.CallbackUrl = "https://cb" }},
		{"an events target", func(req *client.CreateClientRequest) { req.EventsUrl, req.EventsToken = "https://events", "token" }},
		{"scopes on a registered client", func(req *client.CreateClientRequest) {
			req.Kind = client.ClientKind_CLIENT_KIND_REGISTERED
		}},
		{"scopes on a paired client", func(req *client.CreateClientRequest) {
			req.Kind, req.Origin = client.ClientKind_CLIENT_KIND_PAIRED, pairedOrigin
		}},
	}
	dbtest.ForEachDialect(t, func(t *testing.T, db *gorm.DB) {
		svc := newClientSvc(t, db)
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				req := newAPIKeyRequest()
				tc.change(req)
				_, err := svc.CreateClient(context.Background(), req)
				var twerr twirp.Error
				if !errors.As(err, &twerr) || twerr.Code() != twirp.InvalidArgument {
					t.Fatalf("err = %v, want InvalidArgument", err)
				}
			})
		}
	})
}

func TestClientServiceGivesAnAPIKeyNoDeliveryTargetLater(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *gorm.DB) {
		svc := newClientSvc(t, db)
		ctx := context.Background()
		created := createClient(t, svc, newAPIKeyRequest())

		_, targetErr := svc.SetClientEventsTarget(ctx, &client.SetClientEventsTargetRequest{
			Id: created.Id, EventsUrl: "https://events", EventsToken: "token",
		})
		_, updateErr := svc.UpdateClient(ctx, &client.UpdateClientRequest{
			Id: created.Id, Description: "x", CallbackUrl: "https://cb", CallbackToken: "token",
		})
		for name, err := range map[string]error{"SetClientEventsTarget": targetErr, "UpdateClient": updateErr} {
			var twerr twirp.Error
			if !errors.As(err, &twerr) || twerr.Code() != twirp.InvalidArgument {
				t.Errorf("%s: err = %v, want InvalidArgument", name, err)
			}
		}
	})
}

func TestClientServiceValidatesOnlyTheIssuedSpellingOfAClientID(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *gorm.DB) {
		svc := newClientSvc(t, db)
		created := createClient(t, svc, newAPIKeyRequest())
		for _, id := range []string{
			strings.ReplaceAll(created.ClientId, "-", ""), strings.ToUpper(created.ClientId), "{" + created.ClientId + "}",
		} {
			resp, err := svc.ValidateClient(context.Background(), &client.ValidateClientRequest{
				ClientId: id, ClientSecret: created.ClientSecret,
			})
			if err != nil || resp.Status.Code != client.ResponseStatus_NOT_FOUND {
				t.Errorf("ValidateClient(%s) = %v, %v; want NOT_FOUND", id, resp, err)
			}
		}
	})
}
