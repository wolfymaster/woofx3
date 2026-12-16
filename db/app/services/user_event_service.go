package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/twitchtv/twirp"
	client "github.com/wolfymaster/woofx3/clients/db"
	"github.com/wolfymaster/woofx3/db/database/models"
	repo "github.com/wolfymaster/woofx3/db/database/repository"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"
)

// Column widths of user_events. Checked here rather than left to the
// database, because Postgres rejects an over-long value and SQLite stores it,
// and the two dialects must accept the same events.
const (
	userEventIDMaxLen        = 255
	userEventSourceMaxLen    = 255
	userEventTypeMaxLen      = 100
	userEventPlatformMaxLen  = 50
	userEventModuleIDMaxLen  = 255
	userEventUserIDMaxLen    = 100
	userEventUserNameMaxLen  = 100
	userEventSessionIDMaxLen = 100
)

// userEventService implements `client.UserEventService`: the append-only log
// of platform events that Analytics aggregates.
//
// Recording publishes nothing to the outbox. The event being recorded is
// already on the bus, and the log is written at event rate, so echoing each
// row would double the traffic for no new information.
type userEventService struct {
	repo     *repo.UserEventRepository
	sessions *repo.StreamSessionRepository
}

func NewUserEventService(
	userEventRepo *repo.UserEventRepository,
	sessionRepo *repo.StreamSessionRepository,
) client.UserEventService {
	return &userEventService{repo: userEventRepo, sessions: sessionRepo}
}

const (
	leaderboardDefaultLimit = 10
	leaderboardMaxLimit     = 100
	recentDefaultLimit      = 20
	recentMaxLimit          = 100
	// A filter is a client's choice of event types to show, which is a
	// handful; this bounds the IN list a request can make the database build.
	recentMaxEventTypes = 100
	// A session's events go to a timeline in one answer; past this many the
	// caller reports the rest as a count rather than paging.
	sessionEventsDefaultLimit = 500
	sessionEventsMaxLimit     = 1000
)

func (s *userEventService) RecordUserEvent(ctx context.Context, req *client.RecordUserEventRequest) (*client.RecordUserEventResponse, error) {
	if err := validateRecordUserEvent(req); err != nil {
		return nil, err
	}

	eventValue := req.EventValue
	if eventValue == "" {
		eventValue = "{}"
	}
	occurredAt := time.Now().UTC()
	if req.OccurredAt != nil {
		occurredAt = req.OccurredAt.AsTime().UTC()
	}

	event := &models.UserEvent{
		EventID:        req.EventId,
		Source:         req.Source,
		EventType:      req.EventType,
		Platform:       req.Platform,
		ModuleID:       req.ModuleId,
		PlatformUserID: req.PlatformUserId,
		UserName:       req.UserName,
		SessionID:      req.SessionId,
		Amount:         req.Amount,
		EventValue:     eventValue,
		OccurredAt:     occurredAt,
		CreatedAt:      time.Now().UTC(),
	}
	stored, created, err := s.repo.Record(ctx, event)
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to record user event: %w", err))
	}

	message := "User event recorded"
	if !created {
		message = "User event already recorded"
	}
	return &client.RecordUserEventResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: message,
		},
		Event:   userEventToProto(stored),
		Created: created,
	}, nil
}

func (s *userEventService) GetStreamSessionEventTotals(ctx context.Context, req *client.GetStreamSessionEventTotalsRequest) (*client.GetStreamSessionEventTotalsResponse, error) {
	scope, err := s.sessionScope(ctx, "stream_session_id", req.StreamSessionId)
	if err != nil {
		return nil, err
	}
	var totals *repo.SessionEventTotals
	if scope.compacted {
		totals, err = s.repo.CompactedTotals(ctx, scope.id)
	} else {
		totals, err = s.repo.Totals(ctx, scope.window)
	}
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to total user events: %w", err))
	}
	return &client.GetStreamSessionEventTotalsResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Stream session totals retrieved successfully",
		},
		Totals: &client.StreamSessionEventTotals{
			Bits:       totals.Bits,
			Cheers:     totals.Cheers,
			Subs:       totals.Subs,
			GiftedSubs: totals.GiftedSubs,
			Follows:    totals.Follows,
			Raids:      totals.Raids,
			Raiders:    totals.Raiders,
		},
	}, nil
}

func (s *userEventService) GetViewerEventTotals(ctx context.Context, req *client.GetViewerEventTotalsRequest) (*client.GetViewerEventTotalsResponse, error) {
	if req.Platform == "" {
		return nil, twirp.RequiredArgumentError("platform")
	}
	if req.PlatformUserId == "" {
		return nil, twirp.RequiredArgumentError("platform_user_id")
	}
	scope, err := s.optionalSessionScope(ctx, req.StreamSessionId)
	if err != nil {
		return nil, err
	}
	var totals *repo.ViewerEventTotals
	switch {
	case scope == nil:
		totals, err = s.repo.ViewerTotals(ctx, req.Platform, req.PlatformUserId, nil)
	case scope.compacted:
		totals, err = s.repo.CompactedViewerTotals(ctx, scope.id, req.Platform, req.PlatformUserId)
	default:
		totals, err = s.repo.ViewerTotals(ctx, req.Platform, req.PlatformUserId, &scope.window)
	}
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to total viewer events: %w", err))
	}
	return &client.GetViewerEventTotalsResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Viewer totals retrieved successfully",
		},
		Totals: &client.ViewerEventTotals{
			Platform:       req.Platform,
			PlatformUserId: req.PlatformUserId,
			UserName:       totals.UserName,
			Bits:           totals.Bits,
			Cheers:         totals.Cheers,
			GiftedSubs:     totals.GiftedSubs,
			Gifts:          totals.Gifts,
		},
	}, nil
}

func (s *userEventService) ListViewerLeaderboard(ctx context.Context, req *client.ListViewerLeaderboardRequest) (*client.ListViewerLeaderboardResponse, error) {
	var eventType string
	switch req.Metric {
	case client.LeaderboardMetric_LEADERBOARD_METRIC_BITS:
		eventType = models.UserEventTypeCheer
	case client.LeaderboardMetric_LEADERBOARD_METRIC_GIFTED_SUBS:
		eventType = models.UserEventTypeSubscriptionGift
	default:
		return nil, twirp.InvalidArgumentError("metric", "must be bits or gifted subs")
	}

	minTotal := int64(1)
	if req.MinTotal != nil {
		if *req.MinTotal < 1 {
			return nil, twirp.InvalidArgumentError("min_total", "must be at least 1")
		}
		minTotal = *req.MinTotal
	}
	limit := leaderboardDefaultLimit
	if req.Limit != nil {
		if *req.Limit < 1 || *req.Limit > leaderboardMaxLimit {
			return nil, twirp.InvalidArgumentError("limit", fmt.Sprintf("must be from 1 to %d", leaderboardMaxLimit))
		}
		limit = int(*req.Limit)
	}
	scope, err := s.optionalSessionScope(ctx, req.StreamSessionId)
	if err != nil {
		return nil, err
	}

	var entries []*repo.LeaderboardEntry
	switch {
	case scope == nil:
		entries, err = s.repo.Leaderboard(ctx, eventType, nil, minTotal, limit)
	case scope.compacted:
		entries, err = s.repo.CompactedLeaderboard(ctx, scope.id, eventType, minTotal, limit)
	default:
		entries, err = s.repo.Leaderboard(ctx, eventType, &scope.window, minTotal, limit)
	}
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to rank viewers: %w", err))
	}
	out := make([]*client.LeaderboardEntry, 0, len(entries))
	for _, entry := range entries {
		out = append(out, &client.LeaderboardEntry{
			Platform:       entry.Platform,
			PlatformUserId: entry.PlatformUserID,
			UserName:       entry.UserName,
			Total:          entry.Total,
			Events:         entry.Events,
		})
	}
	return &client.ListViewerLeaderboardResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Leaderboard retrieved successfully",
		},
		Entries: out,
	}, nil
}

func (s *userEventService) ListRecentUserEvents(ctx context.Context, req *client.ListRecentUserEventsRequest) (*client.ListRecentUserEventsResponse, error) {
	query := repo.RecentQuery{Limit: recentDefaultLimit, EventTypes: req.EventTypes, SkipTotal: req.SkipTotal}
	if req.Since != nil {
		if err := req.Since.CheckValid(); err != nil {
			return nil, twirp.InvalidArgumentError("since", err.Error())
		}
		since := req.Since.AsTime()
		query.Since = &since
	}
	if req.Limit != nil {
		if *req.Limit < 1 || *req.Limit > recentMaxLimit {
			return nil, twirp.InvalidArgumentError("limit", fmt.Sprintf("must be from 1 to %d", recentMaxLimit))
		}
		query.Limit = int(*req.Limit)
	}
	for _, eventType := range req.EventTypes {
		if eventType == "" || len(eventType) > userEventTypeMaxLen {
			return nil, twirp.InvalidArgumentError("event_types", fmt.Sprintf("each must be 1 to %d bytes", userEventTypeMaxLen))
		}
	}
	if len(req.EventTypes) > recentMaxEventTypes {
		return nil, twirp.InvalidArgumentError("event_types", fmt.Sprintf("must name at most %d types", recentMaxEventTypes))
	}
	if req.Before != nil {
		before, err := userEventPosition(req.Before)
		if err != nil {
			return nil, err
		}
		query.Before = before
	}

	page, err := s.repo.Recent(ctx, query)
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to list recent user events: %w", err))
	}
	out := make([]*client.UserEvent, 0, len(page.Events))
	for _, event := range page.Events {
		out = append(out, userEventToProto(event))
	}
	return &client.ListRecentUserEventsResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Recent user events retrieved successfully",
		},
		Events: out,
		Total:  page.Total,
		More:   page.More,
	}, nil
}

// userEventPosition reads a page boundary. Both halves are required: an
// instant alone cannot say which of the events at it were already returned.
func userEventPosition(position *client.UserEventPosition) (*repo.UserEventPosition, error) {
	if position.OccurredAt == nil {
		return nil, twirp.RequiredArgumentError("before.occurred_at")
	}
	if err := position.OccurredAt.CheckValid(); err != nil {
		return nil, twirp.InvalidArgumentError("before.occurred_at", err.Error())
	}
	id, err := uuid.Parse(position.Id)
	if err != nil {
		return nil, twirp.InvalidArgumentError("before.id", "invalid UUID format")
	}
	return &repo.UserEventPosition{OccurredAt: position.OccurredAt.AsTime(), ID: id}, nil
}

func (s *userEventService) ListStreamSessionUserEvents(ctx context.Context, req *client.ListStreamSessionUserEventsRequest) (*client.ListStreamSessionUserEventsResponse, error) {
	limit := sessionEventsDefaultLimit
	if req.Limit != nil {
		if *req.Limit < 1 || *req.Limit > sessionEventsMaxLimit {
			return nil, twirp.InvalidArgumentError("limit", fmt.Sprintf("must be from 1 to %d", sessionEventsMaxLimit))
		}
		limit = int(*req.Limit)
	}
	scope, err := s.sessionScope(ctx, "stream_session_id", req.StreamSessionId)
	if err != nil {
		return nil, err
	}

	var events []*models.UserEvent
	var total int64
	if scope.compacted {
		events, total, err = s.repo.CompactedSessionEvents(ctx, scope.id, limit)
	} else {
		events, total, err = s.repo.SessionEvents(ctx, scope.window, limit)
	}
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to list session user events: %w", err))
	}
	out := make([]*client.UserEvent, 0, len(events))
	for _, event := range events {
		out = append(out, userEventToProto(event))
	}
	return &client.ListStreamSessionUserEventsResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Stream session user events retrieved successfully",
		},
		Events: out,
		Total:  total,
	}, nil
}

func (s *userEventService) CompactStreamSession(ctx context.Context, req *client.CompactStreamSessionRequest) (*client.CompactStreamSessionResponse, error) {
	sessionID, err := parseSessionID("stream_session_id", req.StreamSessionId)
	if err != nil {
		return nil, err
	}
	result, err := s.repo.Compact(ctx, sessionID, time.Now())
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, twirp.NotFoundError("stream session not found")
		}
		if errors.Is(err, repo.ErrStreamSessionOpen) {
			return nil, twirp.NewError(twirp.FailedPrecondition, "the open stream session cannot be compacted")
		}
		if errors.Is(err, repo.ErrCompactionPruned) {
			return nil, twirp.NewError(twirp.FailedPrecondition, "the stream session's raw events are already pruned; its compaction stands")
		}
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to compact stream session: %w", err))
	}
	return &client.CompactStreamSessionResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Stream session compacted successfully",
		},
		Viewers:        result.Viewers,
		TimelineEvents: result.TimelineEvents,
		CompactedAt:    timestamppb.New(result.Compaction.CompactedAt),
	}, nil
}

// sessionScope is where a read finds one session's events.
type sessionScope struct {
	id uuid.UUID
	// window is the span of time the session owns: from its start until the
	// session that replaced it began, or to the present while it is open.
	window repo.EventWindow
	// compacted is true when the session's compact rows describe it as it
	// stands, and the read takes them instead of the raw events in window.
	compacted bool
}

// sessionScope resolves a session id to the span of time the session owns.
// Splits close one session and open the next at the same instant, so sessions
// tile time and every event falls in exactly one window.
//
// This is how an event is attributed to its canonical session. The stamp on
// the event is not consulted: it names the session that owned the time when
// the event was published, and the session's bounds are the answer now. One
// lookup per read replaces resolving every row, and the window is a range
// scan on user_events' occurred_at index.
//
// A closed session whose compaction still matches its bounds is read from
// its compact rows instead, which survive the raw rows being pruned.
func (s *userEventService) sessionScope(ctx context.Context, field, id string) (*sessionScope, error) {
	sessionID, err := parseSessionID(field, id)
	if err != nil {
		return nil, err
	}
	session, err := s.sessions.GetSessionByID(ctx, sessionID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, twirp.NotFoundError("stream session not found")
		}
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to load stream session: %w", err))
	}
	compaction, err := s.repo.Compaction(ctx, sessionID)
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to load stream session compaction: %w", err))
	}
	return &sessionScope{
		id:        sessionID,
		window:    repo.EventWindow{From: session.StartedAt, To: session.EndedAt},
		compacted: compaction != nil && compaction.Covers(session),
	}, nil
}

// optionalSessionScope is sessionScope for reads where no session means
// lifetime, which is a nil scope.
func (s *userEventService) optionalSessionScope(ctx context.Context, id *string) (*sessionScope, error) {
	if id == nil {
		return nil, nil
	}
	return s.sessionScope(ctx, "stream_session_id", *id)
}

func parseSessionID(field, id string) (uuid.UUID, error) {
	if id == "" {
		return uuid.Nil, twirp.RequiredArgumentError(field)
	}
	sessionID, err := uuid.Parse(id)
	if err != nil {
		return uuid.Nil, twirp.InvalidArgumentError(field, "invalid UUID format")
	}
	return sessionID, nil
}

// validateRecordUserEvent rejects anything the log would store wrongly rather
// than normalising it. An optional field that is present must be non-empty:
// an empty platform_user_id would otherwise read as a viewer with no id
// instead of an event attributed to nobody.
func validateRecordUserEvent(req *client.RecordUserEventRequest) error {
	required := []struct {
		name   string
		value  string
		maxLen int
	}{
		{"event_id", req.EventId, userEventIDMaxLen},
		{"source", req.Source, userEventSourceMaxLen},
		{"event_type", req.EventType, userEventTypeMaxLen},
	}
	for _, field := range required {
		if field.value == "" {
			return twirp.RequiredArgumentError(field.name)
		}
		if len(field.value) > field.maxLen {
			return twirp.InvalidArgumentError(field.name, fmt.Sprintf("must be at most %d bytes", field.maxLen))
		}
	}

	optional := []struct {
		name   string
		value  *string
		maxLen int
	}{
		{"platform", req.Platform, userEventPlatformMaxLen},
		{"module_id", req.ModuleId, userEventModuleIDMaxLen},
		{"platform_user_id", req.PlatformUserId, userEventUserIDMaxLen},
		{"user_name", req.UserName, userEventUserNameMaxLen},
		{"session_id", req.SessionId, userEventSessionIDMaxLen},
	}
	for _, field := range optional {
		if field.value == nil {
			continue
		}
		if *field.value == "" {
			return twirp.InvalidArgumentError(field.name, "must be omitted rather than empty")
		}
		if len(*field.value) > field.maxLen {
			return twirp.InvalidArgumentError(field.name, fmt.Sprintf("must be at most %d bytes", field.maxLen))
		}
	}

	if req.PlatformUserId != nil && req.Platform == nil {
		return twirp.InvalidArgumentError("platform_user_id", "a viewer is identified by platform, so platform is required with it")
	}
	if req.Amount != nil && *req.Amount < 0 {
		return twirp.InvalidArgumentError("amount", "must not be negative")
	}
	if req.EventValue != "" && !json.Valid([]byte(req.EventValue)) {
		return twirp.InvalidArgumentError("event_value", "must be valid JSON")
	}
	return nil
}

func userEventToProto(m *models.UserEvent) *client.UserEvent {
	return &client.UserEvent{
		Id:             m.ID.String(),
		EventId:        m.EventID,
		Source:         m.Source,
		EventType:      m.EventType,
		Platform:       m.Platform,
		ModuleId:       m.ModuleID,
		PlatformUserId: m.PlatformUserID,
		UserName:       m.UserName,
		SessionId:      m.SessionID,
		Amount:         m.Amount,
		EventValue:     m.EventValue,
		OccurredAt:     timestamppb.New(m.OccurredAt),
		CreatedAt:      timestamppb.New(m.CreatedAt),
	}
}
