package workers

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	cloudevents "github.com/cloudevents/sdk-go/v2"
	"github.com/nats-io/nats.go"

	"github.com/wolfymaster/woofx3/db/database/models"
	"github.com/wolfymaster/woofx3/db/database/repository"
)

// wireSpecVersion is the `specversion` every bus contract names. It is not a
// CloudEvents value, so the SDK refuses to set it and it is written onto the
// encoded envelope instead.
const wireSpecVersion = "1.0.0"

type PublisherWorker struct {
	repo          *repository.DbEventRepository
	natsConn      *nats.Conn
	cache         *EventCache
	logger        *slog.Logger
	pollInterval  time.Duration
	retryInterval time.Duration
	batchSize     int
	defaultTTL    time.Duration
	ctx           context.Context
	cancel        context.CancelFunc
}

func NewPublisherWorker(
	repo *repository.DbEventRepository,
	natsConn *nats.Conn,
	cache *EventCache,
	logger *slog.Logger,
	config Config,
) *PublisherWorker {
	ctx, cancel := context.WithCancel(context.Background())

	return &PublisherWorker{
		repo:          repo,
		natsConn:      natsConn,
		cache:         cache,
		logger:        logger,
		pollInterval:  config.PollInterval,
		retryInterval: config.RetryInterval,
		batchSize:     config.BatchSize,
		defaultTTL:    config.DefaultTTL,
		ctx:           ctx,
		cancel:        cancel,
	}
}

func (w *PublisherWorker) Start() {
	natsStatus := "disconnected"
	if w.natsConn != nil && w.natsConn.IsConnected() {
		natsStatus = "connected"
	}

	w.logger.Info("publisher worker starting",
		"poll_interval", w.pollInterval,
		"retry_interval", w.retryInterval,
		"batch_size", w.batchSize,
		"default_ttl", w.defaultTTL,
		"nats_status", natsStatus,
	)

	if w.natsConn == nil {
		w.logger.Error("NATS connection is nil - worker cannot publish events")
		return
	}

	if !w.natsConn.IsConnected() {
		w.logger.Warn("NATS connection is not connected - events may fail to publish")
	}

	go w.pollDatabase()
	go w.pollCache()
}

func (w *PublisherWorker) Stop() {
	w.logger.Info("publisher worker stopping")
	w.cancel()
}

func (w *PublisherWorker) pollDatabase() {
	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-w.ctx.Done():
			w.logger.Info("database poller stopped")
			return

		case <-ticker.C:
			if err := w.processNewEvents(); err != nil {
				w.logger.Error("failed to process new events", "error", err)
			}
		}
	}
}

func (w *PublisherWorker) processNewEvents() error {
	w.logger.Debug("polling database for pending events")

	events, err := w.repo.FetchPending(w.ctx, w.batchSize)
	if err != nil {
		return fmt.Errorf("fetch pending events: %w", err)
	}

	if len(events) == 0 {
		w.logger.Debug("no pending events found")
		return nil
	}

	w.logger.Info("found pending events to publish",
		"count", len(events),
		"batch_size", w.batchSize)

	for _, event := range events {
		w.logger.Info("processing event",
			"event_id", event.ID,
			"event_type", event.EventType,
			"entity_type", event.EntityType,
			"operation", event.Operation,
			"subject", event.NATSSubject,
			"auto_ack", event.AutoAcknowledge)

		if err := w.publishEvent(event); err != nil {
			w.logger.Error("failed to publish event",
				"event_id", event.ID,
				"event_type", event.EventType,
				"error", err,
			)
		}
	}

	return nil
}

func (w *PublisherWorker) publishEvent(event *models.WorkerEvent) error {
	w.logger.Debug("preparing cloudevent",
		"event_id", event.ID,
		"payload_size", len(event.Payload))

	ceBytes, err := encodeCloudEvent(event)
	if err != nil {
		w.logger.Error("failed to encode cloudevent",
			"event_id", event.ID,
			"error", err)
		return err
	}

	if w.natsConn == nil {
		w.logger.Error("NATS connection is nil, cannot publish event",
			"event_id", event.ID,
			"subject", event.NATSSubject)
		return fmt.Errorf("nats connection is nil")
	}

	if !w.natsConn.IsConnected() {
		w.logger.Error("NATS connection is not connected, cannot publish event",
			"event_id", event.ID,
			"subject", event.NATSSubject)
		return fmt.Errorf("nats connection not connected")
	}

	w.logger.Info("publishing event to NATS",
		"event_id", event.ID,
		"subject", event.NATSSubject,
		"cloudevent_size", len(ceBytes))

	if err := w.natsConn.Publish(event.NATSSubject, ceBytes); err != nil {
		w.logger.Error("NATS publish failed",
			"event_id", event.ID,
			"subject", event.NATSSubject,
			"error", err)
		return fmt.Errorf("nats publish: %w", err)
	}

	w.logger.Info("successfully published to NATS",
		"event_id", event.ID,
		"subject", event.NATSSubject)

	if event.AutoAcknowledge {
		if err := w.repo.MarkPublished(event.ID); err != nil {
			w.logger.Error("failed to mark published",
				"event_id", event.ID,
				"error", err,
			)
			return err
		}

		w.logger.Info("event published and marked complete (auto-ack)",
			"event_id", event.ID,
			"event_type", event.EventType,
			"subject", event.NATSSubject,
		)
	} else {
		if err := w.repo.MarkPublishing(event.ID); err != nil {
			w.logger.Error("failed to mark publishing",
				"event_id", event.ID,
				"error", err,
			)
			return err
		}

		w.cache.Add(event, w.defaultTTL)

		w.logger.Info("event published, waiting for acknowledgment",
			"event_id", event.ID,
			"event_type", event.EventType,
			"subject", event.NATSSubject,
			"ack_subject", *event.AckSubject,
			"ttl", w.defaultTTL,
		)
	}

	return nil
}

func (w *PublisherWorker) pollCache() {
	ticker := time.NewTicker(w.retryInterval)
	defer ticker.Stop()

	for {
		select {
		case <-w.ctx.Done():
			w.logger.Info("cache poller stopped")
			return

		case <-ticker.C:
			w.processExpiredEvents()
			w.processMaxRetriesExceeded()
		}
	}
}

func (w *PublisherWorker) processExpiredEvents() {
	expired := w.cache.GetExpired()

	if len(expired) == 0 {
		return
	}

	w.logger.Debug("retrying expired events", "count", len(expired))

	for _, cached := range expired {
		if err := w.retryEvent(cached); err != nil {
			w.logger.Error("failed to retry event",
				"event_id", cached.Event.ID,
				"attempts", cached.Attempts,
				"error", err,
			)
		}
	}
}

func (w *PublisherWorker) processMaxRetriesExceeded() {
	exceeded := w.cache.GetMaxRetriesExceeded()

	for _, cached := range exceeded {
		w.logger.Warn("event exceeded max retries",
			"event_id", cached.Event.ID,
			"attempts", cached.Attempts,
			"max_attempts", cached.Event.MaxAttempts,
		)

		errorMsg := fmt.Sprintf("exceeded max attempts (%d)", cached.Event.MaxAttempts)
		if err := w.repo.MarkFailed(cached.Event.ID, errorMsg); err != nil {
			w.logger.Error("failed to mark event as failed",
				"event_id", cached.Event.ID,
				"error", err,
			)
		}

		w.cache.Remove(cached.Event.ID)
	}
}

func (w *PublisherWorker) retryEvent(cached *CachedEvent) error {
	event := cached.Event

	ceBytes, err := encodeCloudEvent(event)
	if err != nil {
		return err
	}

	if err := w.natsConn.Publish(event.NATSSubject, ceBytes); err != nil {
		return fmt.Errorf("nats publish: %w", err)
	}

	w.cache.UpdateAttempts(event.ID)

	if err := w.repo.IncrementAttempts(event.ID); err != nil {
		w.logger.Error("failed to increment attempts",
			"event_id", event.ID,
			"error", err,
		)
	}

	w.logger.Debug("event retried",
		"event_id", event.ID,
		"event_type", event.EventType,
		"attempts", cached.Attempts+1,
	)

	return nil
}

// encodeCloudEvent is the wire form of an outbox row. The attributes it sets
// and the extensions the row was written with are the envelope of the
// contracts in shared/contracts/outbox.
func encodeCloudEvent(event *models.WorkerEvent) ([]byte, error) {
	ce := cloudevents.NewEvent()
	ce.SetID(event.ID)
	ce.SetSource("db-proxy")
	ce.SetType(event.EventType)
	ce.SetTime(event.CreatedAt)

	// CloudEvents extension names must be lowercase a-z and digits only: the
	// SDK silently drops other names when it marshals, so consumers would
	// never receive them. client_id and entity_type stay on WorkerEvent (they
	// build the subject) because no consumer reads them off the wire.
	ce.SetExtension("entityid", event.EntityID)
	ce.SetExtension("operation", event.Operation)

	// acksubject is the reply subject for manual acknowledgment, which the
	// AckWorker subscribes to as db.ack.>. Only a producer that chose
	// !AutoAcknowledge has one.
	if event.AckSubject != nil {
		ce.SetExtension("acksubject", *event.AckSubject)
	}
	if err := setEventExtensions(&ce, event); err != nil {
		return nil, err
	}

	var payloadData interface{}
	if err := json.Unmarshal([]byte(event.Payload), &payloadData); err != nil {
		return nil, fmt.Errorf("event %s: unmarshal payload: %w", event.ID, err)
	}
	ce.SetData(cloudevents.ApplicationJSON, payloadData)

	ceBytes, err := json.Marshal(ce)
	if err != nil {
		return nil, fmt.Errorf("event %s: marshal cloudevent: %w", event.ID, err)
	}

	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(ceBytes, &envelope); err != nil {
		return nil, fmt.Errorf("event %s: decode cloudevent: %w", event.ID, err)
	}
	envelope["specversion"] = json.RawMessage(strconv.Quote(wireSpecVersion))
	if err := stampEnvelope(envelope, event); err != nil {
		return nil, err
	}
	wire, err := json.Marshal(envelope)
	if err != nil {
		return nil, fmt.Errorf("event %s: encode envelope: %w", event.ID, err)
	}
	return wire, nil
}

// Envelope extension names every publisher stamps with the same spelling. They
// are camelCase like sessionId, which deviates from the CloudEvents rule of
// lowercase names, so the SDK would drop them: they are written onto the
// encoded envelope instead.
const (
	extOrigin     = "origin"
	extOccurredAt = "occurredAt"
	extDataschema = "dataschema"

	originEngine = "engine"
	// The version a type's dataschema names until its payload shape changes;
	// matches dataschemaFor in the TypeScript BaseEvent.
	initialSchemaVersion = 1
)

// stampEnvelope adds the provenance attributes of an engine-originated event:
// the db outbox is never a simulation and has no platform event id, so
// `simulated` and `platformEventId` stay absent. occurredAt is the row's
// creation time, which `time` already carries.
func stampEnvelope(envelope map[string]json.RawMessage, event *models.WorkerEvent) error {
	occurredAt, ok := envelope["time"]
	if !ok {
		return fmt.Errorf("event %s: encoded envelope has no time", event.ID)
	}
	envelope[extOrigin] = json.RawMessage(strconv.Quote(originEngine))
	envelope[extOccurredAt] = occurredAt
	envelope[extDataschema] = json.RawMessage(strconv.Quote(
		fmt.Sprintf("urn:woofx3:event:%s@%d", event.EventType, initialSchemaVersion)))
	return nil
}

// setEventExtensions sets the extensions an event was written with (see
// EventPublisher.PublishEventIn).
func setEventExtensions(ce *cloudevents.Event, event *models.WorkerEvent) error {
	if event.Extensions == nil {
		return nil
	}
	var extensions map[string]string
	if err := json.Unmarshal([]byte(*event.Extensions), &extensions); err != nil {
		return fmt.Errorf("event %s: decode extensions: %w", event.ID, err)
	}
	for name, value := range extensions {
		ce.SetExtension(name, value)
	}
	return nil
}
