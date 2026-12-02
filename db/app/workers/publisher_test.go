package workers

import (
	"context"
	"encoding/json"
	"github.com/wolfymaster/woofx3/common/eventrules"
	"io"
	"log/slog"
	"testing"
	"time"

	cloudevents "github.com/cloudevents/sdk-go/v2"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/wolfymaster/woofx3/common/messages"
	"github.com/wolfymaster/woofx3/db/database"
	"github.com/wolfymaster/woofx3/db/database/migrate/migrations"
	"github.com/wolfymaster/woofx3/db/database/models"
	"github.com/wolfymaster/woofx3/db/database/repository"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"gorm.io/gorm"
)

// openOutboxDB opens an in-memory SQLite database the way db-proxy does and
// migrates it with the real SQLite chain.
func openOutboxDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := database.InitializeDB("sqlite:///:memory:", slog.New(slog.NewTextHandler(io.Discard, nil)), database.RandomIDs{})
	if err != nil {
		t.Fatalf("InitializeDB: %v", err)
	}
	chain, err := migrations.For(database.DialectSQLite)
	if err != nil {
		t.Fatalf("migrations.For: %v", err)
	}
	if err := gormigrate.New(db, migrations.Options, chain).Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

// The outbox row has no id until the client gives it one: the SQLite schema
// has no column default for it.
func TestPublishStoresTheEventOnSQLite(t *testing.T) {
	db := openOutboxDB(t)
	publisher := NewEventPublisher(repository.NewDbEventRepository(db), slog.New(slog.NewTextHandler(io.Discard, nil)))

	for _, entityID := range []string{"c1", "c2"} {
		err := publisher.Publish(PublishOptions{
			EntityType:      "command",
			EntityID:        entityID,
			Operation:       "created",
			Data:            map[string]string{"id": entityID},
			AutoAcknowledge: true,
		})
		if err != nil {
			t.Fatalf("Publish %s: %v", entityID, err)
		}
	}

	var events []models.WorkerEvent
	if err := db.Order("entity_id").Find(&events).Error; err != nil {
		t.Fatalf("read outbox: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("outbox holds %d events, want 2", len(events))
	}
	if events[0].ID == "" || events[1].ID == "" || events[0].ID == events[1].ID {
		t.Fatalf("event ids = %q, %q, want two distinct ids", events[0].ID, events[1].ID)
	}
}

func validEdge() *messages.ViewerSegmentEdge {
	return &messages.ViewerSegmentEdge{
		SegmentId:  "user:segment:chatty",
		Platform:   "twitch",
		ViewerId:   "v1",
		ViewerName: "Wolfy",
		SessionId:  "s1",
		Facts: messages.ViewerSegmentEdgeFacts{"user": {"messages": messages.FactChange{
			Before: messages.NewFloat64FactReading(1),
			After:  messages.NewNullFactReading(struct{}{}),
		}}},
		Cause: messages.EdgeCause{Source: "twitch", EventId: "e1"},
	}
}

// The envelope the worker builds from a row is the one the contract names, so
// the data validated at publish and the attributes added here are one message.
func TestEncodeCloudEventIsTheContractsEnvelope(t *testing.T) {
	db := openOutboxDB(t)
	publisher := NewEventPublisher(repository.NewDbEventRepository(db), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := publisher.PublishEventIn(context.Background(), db, "viewer.segment.entered", "user:segment:chatty",
		map[string]string{"platform": "twitch", "sessionid": "s1"}, validEdge()); err != nil {
		t.Fatalf("PublishEventIn: %v", err)
	}
	var event models.WorkerEvent
	if err := db.First(&event).Error; err != nil {
		t.Fatalf("read event: %v", err)
	}

	wire, err := encodeCloudEvent(&event)
	if err != nil {
		t.Fatalf("encodeCloudEvent: %v", err)
	}
	var envelope messages.ViewerSegmentEnteredEvent
	if err := envelope.UnmarshalJSON(wire); err != nil {
		t.Fatalf("the envelope does not decode as the contract's: %v\n%s", err, wire)
	}
	if err := envelope.Validate(); err != nil {
		t.Fatalf("the envelope breaks the contract: %v\n%s", err, wire)
	}
}

func TestPublishEventInCarriesItsSubjectAsTypeAndItsExtensionsOntoTheWire(t *testing.T) {
	db := openOutboxDB(t)
	publisher := NewEventPublisher(repository.NewDbEventRepository(db), slog.New(slog.NewTextHandler(io.Discard, nil)))

	if err := publisher.PublishEventIn(context.Background(), db, "viewer.segment.entered", "user:segment:chatty",
		map[string]string{"bad_name": "x"}, validEdge()); err == nil {
		t.Fatal("an extension name the SDK would drop was accepted")
	}
	if err := publisher.PublishEventIn(context.Background(), db, "viewer", "user:segment:chatty", nil, validEdge()); err == nil {
		t.Fatal("a subject with no operation was accepted")
	}
	broken := validEdge()
	broken.ViewerId = ""
	if err := publisher.PublishEventIn(context.Background(), db, "viewer.segment.entered", "user:segment:chatty", nil, broken); err == nil {
		t.Fatal("data that breaks its contract was written to the outbox")
	}
	if err := publisher.PublishEventIn(context.Background(), db, "viewer.segment.entered", "user:segment:chatty", nil, nil); err == nil {
		t.Fatal("an event with no data was written to the outbox")
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		return publisher.PublishEventIn(context.Background(), tx, "viewer.segment.entered", "user:segment:chatty",
			map[string]string{"platform": "twitch", "sessionid": "s1"}, validEdge())
	})
	if err != nil {
		t.Fatalf("PublishEventIn: %v", err)
	}

	var event models.WorkerEvent
	if err := db.First(&event).Error; err != nil {
		t.Fatalf("read event: %v", err)
	}
	if event.NATSSubject != "viewer.segment.entered" || event.EventType != "viewer.segment.entered" ||
		event.EntityType != "viewer.segment" || event.Operation != "entered" || !event.AutoAcknowledge {
		t.Fatalf("stored event = %+v", event)
	}
	ce := cloudevents.NewEvent()
	if err := setEventExtensions(&ce, &event); err != nil {
		t.Fatalf("setEventExtensions: %v", err)
	}
	wire, err := json.Marshal(ce)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(wire, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded["platform"] != "twitch" || decoded["sessionid"] != "s1" {
		t.Fatalf("wire event = %s, want platform and sessionid extensions", wire)
	}

	plain := models.WorkerEvent{ID: "e2"}
	ce = cloudevents.NewEvent()
	if err := setEventExtensions(&ce, &plain); err != nil || len(ce.Extensions()) != 0 {
		t.Fatalf("an event without extensions got %v, %v", ce.Extensions(), err)
	}
}

func TestPublishCarriesTheCallersTraceOntoTheWire(t *testing.T) {
	previous := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(previous) })
	provider := sdktrace.NewTracerProvider()
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	ctx, span := provider.Tracer("test").Start(context.Background(), "request")
	defer span.End()

	db := openOutboxDB(t)
	publisher := NewEventPublisher(repository.NewDbEventRepository(db), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := publisher.PublishEventIn(ctx, db, "viewer.segment.entered", "user:segment:chatty",
		map[string]string{"platform": "twitch"}, validEdge()); err != nil {
		t.Fatalf("PublishEventIn: %v", err)
	}
	var event models.WorkerEvent
	if err := db.First(&event).Error; err != nil {
		t.Fatalf("read event: %v", err)
	}
	wire, err := encodeCloudEvent(&event)
	if err != nil {
		t.Fatalf("encodeCloudEvent: %v", err)
	}

	var envelope map[string]any
	if err := json.Unmarshal(wire, &envelope); err != nil {
		t.Fatal(err)
	}
	traceparent, _ := envelope["traceparent"].(string)
	extracted := otel.GetTextMapPropagator().Extract(context.Background(), propagation.MapCarrier{"traceparent": traceparent})
	if got := trace.SpanContextFromContext(extracted).TraceID(); got != span.SpanContext().TraceID() {
		t.Fatalf("wire trace id = %s, want %s (traceparent %q)", got, span.SpanContext().TraceID(), traceparent)
	}
	if envelope["platform"] != "twitch" {
		t.Fatalf("caller extension lost: %v", envelope)
	}
}

func TestStampEnvelopeNamesSurviveEncoding(t *testing.T) {
	edgeJSON, err := json.Marshal(validEdge())
	if err != nil {
		t.Fatal(err)
	}
	event := models.WorkerEvent{
		ID: "e1", EventType: "viewer.segment.entered", EntityID: "x", Operation: "entered",
		Payload: string(edgeJSON), CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	wire, err := encodeCloudEvent(&event)
	if err != nil {
		t.Fatalf("encodeCloudEvent: %v", err)
	}
	var envelope map[string]any
	if err := json.Unmarshal(wire, &envelope); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"origin":      "engine",
		"occurredAt":  envelope["time"],
		"dataschema":  "urn:woofx3:event:viewer.segment.entered@1",
		"entityid":    "x",
		"specversion": "1.0.0",
	}
	for name, value := range want {
		if value == nil || envelope[name] != value {
			t.Errorf("envelope[%q] = %v, want %v\n%s", name, envelope[name], value, wire)
		}
	}
	for _, absent := range []string{"simulated", "platformEventId"} {
		if _, ok := envelope[absent]; ok {
			t.Errorf("%q must be absent on a db event", absent)
		}
	}
	var contract messages.ViewerSegmentEnteredEvent
	if err := contract.UnmarshalJSON(wire); err != nil {
		t.Fatalf("stamped envelope does not decode as the contract's: %v\n%s", err, wire)
	}
	if err := contract.Validate(); err != nil {
		t.Fatalf("stamped envelope breaks the contract: %v\n%s", err, wire)
	}
	var rules eventrules.Envelope
	if err := json.Unmarshal(wire, &rules); err != nil {
		t.Fatal(err)
	}
	stamp, err := eventrules.FromLegacy(rules)
	if err != nil || stamp.Origin != eventrules.EnvelopeOriginEngine || stamp.Simulated {
		t.Fatalf("FromLegacy = %+v, %v; want an unsimulated engine event", stamp, err)
	}
}
