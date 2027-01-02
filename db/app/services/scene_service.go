package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/twitchtv/twirp"
	client "github.com/wolfymaster/woofx3/clients/db"
	refsvc "github.com/wolfymaster/woofx3/db/app/services/resource_reference"
	"github.com/wolfymaster/woofx3/db/app/workers"
	"github.com/wolfymaster/woofx3/db/database/models"
	repo "github.com/wolfymaster/woofx3/db/database/repository"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// sceneService implements `client.SceneService` (Twirp-generated).
//
// Mirrors `workflowService` in shape — typed audit fields go through
// columns, the heavy `widgets_json` / `layout_json` payloads pass
// through as opaque strings the engine never inspects.
//
// Outbox publishing is opt-in via `publisher`. When set, every CRUD
// op emits a `db.scene.<op>.system` event so downstream
// consumers (Convex projector, future cache layers) can react. When
// nil, the service is silent — useful for tests and for early-boot
// pre-NATS scenarios.
type sceneService struct {
	repo *repo.SceneRepository
	// Deleting a scene has to revoke the tokens that address it; without this
	// they keep resolving to an id nothing answers for.
	overlayTokenRepo *repo.OverlayTokenRepository
	// Records the widgets a scene places and the themes they select, so an
	// uninstall knows what is on screen. Optional, as for workflows.
	refRepo   *repo.ResourceReferenceRepository
	publisher *workers.EventPublisher
	logger    *slog.Logger
}

func NewSceneService(
	sceneRepo *repo.SceneRepository,
	overlayTokenRepo *repo.OverlayTokenRepository,
	refRepo *repo.ResourceReferenceRepository,
	publisher *workers.EventPublisher,
	logger *slog.Logger,
) client.SceneService {
	return &sceneService{
		repo:             sceneRepo,
		overlayTokenRepo: overlayTokenRepo,
		refRepo:          refRepo,
		publisher:        publisher,
		logger:           logger,
	}
}

// syncSceneEdges recomputes the resource_references edges for a scene.
// Failures are logged but do not fail the parent request: the edges are a
// secondary index and the scene row is already written.
func (s *sceneService) syncSceneEdges(ctx context.Context, scene *models.Scene) {
	if s.refRepo == nil {
		return
	}
	if err := replaceSceneEdges(ctx, s.refRepo, scene); err != nil {
		s.logger.Error("Failed to record what a scene uses", "scene_id", scene.ID, "error", err)
	}
}

// SyncSceneReferences recomputes what every scene and alert uses. Run at
// startup, because edges are otherwise written only when a scene is saved: one
// saved by a release that recorded less would hide what it uses. A scene that
// fails is in the returned error and the rest are still recorded.
func SyncSceneReferences(ctx context.Context, scenes *repo.SceneRepository, refs *repo.ResourceReferenceRepository) error {
	var failed []error
	for _, kind := range []string{models.SceneKindScene, models.SceneKindAlert} {
		stored, err := scenes.ListByKind(ctx, kind)
		if err != nil {
			failed = append(failed, fmt.Errorf("list %ss: %w", kind, err))
			continue
		}
		for _, scene := range stored {
			if err := replaceSceneEdges(ctx, refs, scene); err != nil {
				failed = append(failed, fmt.Errorf("record what %s %s uses: %w", kind, scene.ID, err))
			}
		}
	}
	return errors.Join(failed...)
}

func replaceSceneEdges(ctx context.Context, refs *repo.ResourceReferenceRepository, scene *models.Scene) error {
	src := refsvc.SceneSource{
		ID:                  scene.ID,
		Name:                scene.Name,
		SourceCreatedByType: scene.CreatedByType,
		SourceCreatedByRef:  scene.CreatedByRef,
	}
	return refs.ReplaceEdgesForSource(ctx, "scene", scene.ID, refsvc.ExtractSceneEdges(src, sceneWidgetDocuments(scene)...))
}

// sceneWidgetDocuments is what a scene shows and, when it has a draft, what
// it will show once that is published.
func sceneWidgetDocuments(scene *models.Scene) []string {
	documents := []string{scene.WidgetsJSON}
	if scene.DraftWidgetsJSON != nil {
		documents = append(documents, *scene.DraftWidgetsJSON)
	}
	return documents
}

func (s *sceneService) CreateScene(ctx context.Context, req *client.CreateSceneRequest) (*client.SceneResponse, error) {
	if req.Name == "" {
		return nil, twirp.RequiredArgumentError("name")
	}

	widgetsJSON := req.WidgetsJson
	if widgetsJSON == "" {
		widgetsJSON = "[]"
	}
	layoutJSON := req.LayoutJson
	if layoutJSON == "" {
		layoutJSON = "{}"
	}
	createdByType := req.CreatedByType
	if createdByType == "" {
		createdByType = "USER"
	}
	kind := req.Kind
	if kind == "" {
		kind = models.SceneKindScene
	}
	if !isSceneKind(kind) {
		return nil, twirp.InvalidArgumentError("kind", `must be "scene" or "alert"`)
	}
	behaviorsJSON := req.BehaviorsJson
	if behaviorsJSON == "" {
		behaviorsJSON = "{}"
	}
	if !isJSONObject(behaviorsJSON) {
		return nil, twirp.InvalidArgumentError("behaviors_json", "must be a JSON object")
	}
	inputsJSON := req.InputsJson
	if inputsJSON == "" {
		inputsJSON = "[]"
	}
	if problem := invalidInputs(inputsJSON); problem != "" {
		return nil, twirp.InvalidArgumentError("inputs_json", problem)
	}

	if err := s.requireUniqueName(ctx, kind, req.Name, nil); err != nil {
		return nil, err
	}

	scene := &models.Scene{
		Kind:          kind,
		BehaviorsJSON: behaviorsJSON,
		InputsJSON:    inputsJSON,
		Name:          req.Name,
		Description:   req.Description,
		WidgetsJSON:   widgetsJSON,
		LayoutJSON:    layoutJSON,
		CreatedByType: createdByType,
		CreatedByRef:  req.CreatedByRef,
	}

	if err := s.repo.Create(ctx, scene); err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to create scene: %w", err))
	}
	s.syncSceneEdges(ctx, scene)

	s.publishChange(ctx, scene, "created")

	return &client.SceneResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Scene created successfully",
		},
		Scene: s.sceneToProto(scene),
	}, nil
}

// requireUniqueName refuses a name another row of the same kind holds, as
// AlreadyExists with a message a person can act on. The unique index still
// guards a concurrent writer that passes this check first; that writer gets
// the index's error.
func (s *sceneService) requireUniqueName(ctx context.Context, kind, name string, excludeID *uuid.UUID) error {
	taken, err := s.repo.NameTaken(ctx, kind, name, excludeID)
	if err != nil {
		return twirp.InternalErrorWith(fmt.Errorf("failed to check scene name: %w", err))
	}
	if taken {
		noun := "a scene"
		if kind == models.SceneKindAlert {
			noun = "an alert"
		}
		return twirp.NewError(twirp.AlreadyExists, fmt.Sprintf("%s named %q already exists", noun, name))
	}
	return nil
}

func (s *sceneService) GetScene(ctx context.Context, req *client.GetSceneRequest) (*client.SceneResponse, error) {
	id, err := uuid.Parse(req.Id)
	if err != nil {
		return nil, twirp.InvalidArgumentError("id", "invalid UUID format")
	}

	scene, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return nil, twirp.NotFoundError("scene not found")
	}

	return &client.SceneResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Scene retrieved successfully",
		},
		Scene: s.sceneToProto(scene),
	}, nil
}

// isJSONObject reports whether text is valid JSON whose top level is an object.
func isJSONObject(text string) bool {
	if !json.Valid([]byte(text)) {
		return false
	}
	trimmed := strings.TrimLeft(text, " \t\r\n")
	return strings.HasPrefix(trimmed, "{")
}

func isSceneKind(kind string) bool {
	return kind == models.SceneKindScene || kind == models.SceneKindAlert
}

// invalidInputs says why text is not a composition's inputs, or "" when it
// is: a JSON array of input fields, each an object with a non-empty `id`
// (unique among them) and `type` and a string `label`, the fields every
// input renderer needs. Other fields are the field type's own and pass as
// they are.
func invalidInputs(text string) string {
	var fields []map[string]any
	if err := json.Unmarshal([]byte(text), &fields); err != nil {
		return "must be a JSON array of objects"
	}
	seen := make(map[string]bool, len(fields))
	for i, field := range fields {
		id, _ := field["id"].(string)
		fieldType, _ := field["type"].(string)
		_, labelIsText := field["label"].(string)
		if id == "" || fieldType == "" || !labelIsText {
			return fmt.Sprintf("input %d needs a non-empty id and type and a string label", i)
		}
		if seen[id] {
			return fmt.Sprintf("input id %q is declared twice", id)
		}
		seen[id] = true
	}
	return ""
}

// The columns holding a scene's documents; writing any of them without
// editor state clears the stored editor state.
var sceneDocumentColumns = []string{
	"widgets_json", "layout_json", "behaviors_json", "inputs_json",
	"draft_widgets_json", "draft_layout_json", "draft_behaviors_json",
}

func (s *sceneService) UpdateScene(ctx context.Context, req *client.UpdateSceneRequest) (*client.SceneResponse, error) {
	id, err := uuid.Parse(req.Id)
	if err != nil {
		return nil, twirp.InvalidArgumentError("id", "invalid UUID format")
	}
	if req.EditorStateJson != "" && req.ClearEditorState {
		return nil, twirp.InvalidArgumentError("clear_editor_state", "cannot be set together with editor_state_json")
	}
	if req.EditorStateJson != "" && !isJSONObject(req.EditorStateJson) {
		return nil, twirp.InvalidArgumentError("editor_state_json", "must be a JSON object")
	}
	if req.BehaviorsJson != "" && !isJSONObject(req.BehaviorsJson) {
		return nil, twirp.InvalidArgumentError("behaviors_json", "must be a JSON object")
	}
	writesDraft := !req.ClearDraft && req.DraftWidgetsJson != "" && req.DraftLayoutJson != ""
	if req.DraftBehaviorsJson != "" && !writesDraft {
		return nil, twirp.InvalidArgumentError("draft_behaviors_json", "is stored only with a draft")
	}
	if req.DraftBehaviorsJson != "" && !isJSONObject(req.DraftBehaviorsJson) {
		return nil, twirp.InvalidArgumentError("draft_behaviors_json", "must be a JSON object")
	}
	if req.InputsJson != "" {
		if problem := invalidInputs(req.InputsJson); problem != "" {
			return nil, twirp.InvalidArgumentError("inputs_json", problem)
		}
	}
	scene, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return nil, twirp.NotFoundError("scene not found")
	}

	// Patch semantics — empty string means "leave unchanged" for now.
	// Same convention as `UpdateWorkflowRequest`; revisit when the
	// rest of the request migrates to `optional` scalars.
	columns := map[string]any{}
	if req.Name != "" {
		if err := s.requireUniqueName(ctx, scene.Kind, req.Name, &scene.ID); err != nil {
			return nil, err
		}
		columns["name"] = req.Name
	}
	if req.Description != "" {
		columns["description"] = req.Description
	}
	if req.WidgetsJson != "" {
		columns["widgets_json"] = req.WidgetsJson
	}
	if req.LayoutJson != "" {
		columns["layout_json"] = req.LayoutJson
	}
	if req.BehaviorsJson != "" {
		columns["behaviors_json"] = req.BehaviorsJson
	}
	if req.InputsJson != "" {
		columns["inputs_json"] = req.InputsJson
	}
	if req.ClearDraft {
		columns["draft_widgets_json"], columns["draft_layout_json"], columns["draft_behaviors_json"] = nil, nil, nil
	} else if writesDraft {
		draftBehaviors := req.DraftBehaviorsJson
		if draftBehaviors == "" {
			draftBehaviors = "{}"
		}
		columns["draft_widgets_json"], columns["draft_layout_json"] = req.DraftWidgetsJson, req.DraftLayoutJson
		columns["draft_behaviors_json"] = draftBehaviors
	}
	changesDocuments := false
	for _, column := range sceneDocumentColumns {
		if _, ok := columns[column]; ok {
			changesDocuments = true
		}
	}
	// Editor state describes the documents stored beside it. A document
	// write that carries no state (an external save) makes the stored state
	// describe other documents, so it is cleared and the editor starts over.
	if req.EditorStateJson != "" {
		columns["editor_state_json"] = req.EditorStateJson
	} else if req.ClearEditorState || changesDocuments {
		columns["editor_state_json"] = nil
	}

	// Only the named columns are written, in one statement: a concurrent
	// writer's columns survive, and documents, draft and editor state are
	// stored together or not at all.
	if len(columns) > 0 {
		if err := s.repo.UpdateColumns(ctx, id, columns); err != nil {
			return nil, twirp.InternalErrorWith(fmt.Errorf("failed to update scene: %w", err))
		}
	}
	scene, err = s.repo.GetByID(ctx, id)
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to reload scene: %w", err))
	}
	s.syncSceneEdges(ctx, scene)

	s.publishChange(ctx, scene, "updated")

	return &client.SceneResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Scene updated successfully",
		},
		Scene: s.sceneToProto(scene),
	}, nil
}

func (s *sceneService) DeleteScene(ctx context.Context, req *client.DeleteSceneRequest) (*client.ResponseStatus, error) {
	id, err := uuid.Parse(req.Id)
	if err != nil {
		return nil, twirp.InvalidArgumentError("id", "invalid UUID format")
	}
	scene, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return nil, twirp.NotFoundError("scene not found")
	}

	// Revoke first. A token that outlives its scene still resolves -- the
	// overlay shell renders empty and the only explanation is a log line, which
	// from a browser source is indistinguishable from a scene with nothing to
	// show. Revoking rather than deleting matches how tokens are retired
	// everywhere else (see `tombstone`): the row is the operator's history, and
	// the outbox event it emits is what poisons the resolver caches holding the
	// old mapping.
	//
	// Done before the delete so a failure here leaves the scene intact and the
	// operation retryable, rather than a deleted scene with live tokens.
	revoked, err := s.revokeTokensForScene(ctx, scene)
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to revoke overlay tokens for scene: %w", err))
	}

	if err := s.repo.Delete(ctx, scene); err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to delete scene: %w", err))
	}
	if s.refRepo != nil {
		if err := s.refRepo.DeleteEdgesBySource(ctx, "scene", scene.ID); err != nil {
			// The scene is already gone. A record left behind can only make an
			// uninstall name a scene that no longer exists.
			s.logger.Error("Failed to forget what a deleted scene used", "scene_id", scene.ID, "error", err)
		}
	}

	s.publishChange(ctx, scene, "deleted")

	return &client.ResponseStatus{
		Code:    client.ResponseStatus_OK,
		Message: fmt.Sprintf("Scene deleted successfully; revoked %d overlay token(s)", revoked),
	}, nil
}

// revokeTokensForScene tombstones every still-active token addressing the
// scene, returning how many were retired.
//
// Already-revoked tokens are left alone so their `revoked_at` keeps saying
// when they were actually retired, and no duplicate outbox event is emitted
// for them.
func (s *sceneService) revokeTokensForScene(ctx context.Context, scene *models.Scene) (int, error) {
	if s.overlayTokenRepo == nil {
		return 0, nil
	}
	sceneID := scene.ID
	tokens, err := s.overlayTokenRepo.List(ctx, &sceneID, false)
	if err != nil {
		return 0, err
	}
	revoked := 0
	for _, token := range tokens {
		if token.Status == models.OverlayTokenStatusRevoked {
			continue
		}
		if err := tombstone(ctx, s.overlayTokenRepo, token); err != nil {
			return revoked, err
		}
		s.publishOverlayTokenChange(ctx, token, "updated")
		revoked++
	}
	return revoked, nil
}

// publishOverlayTokenChange mirrors overlayTokenService.publishChange so a
// cascade emits the same event shape a direct revoke does -- subscribers
// poisoning their caches cannot tell, and should not have to.
func (s *sceneService) publishOverlayTokenChange(ctx context.Context, token *models.OverlayToken, op string) {
	if s.publisher == nil {
		return
	}
	s.publisher.Publish(ctx, workers.PublishOptions{
		EntityType:      "overlay_token",
		EntityID:        token.ID.String(),
		Operation:       op,
		Data:            buildOverlayTokenChangeData(token),
		AutoAcknowledge: true,
	})
}

func (s *sceneService) ListScenes(ctx context.Context, req *client.ListScenesRequest) (*client.ListScenesResponse, error) {
	kind := req.Kind
	if kind == "" {
		kind = models.SceneKindScene
	}
	if !isSceneKind(kind) {
		return nil, twirp.InvalidArgumentError("kind", `must be "scene" or "alert"`)
	}
	scenes, err := s.repo.ListByKind(ctx, kind)
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to list scenes: %w", err))
	}

	out := make([]*client.Scene, len(scenes))
	for i, sc := range scenes {
		out[i] = s.sceneToProto(sc)
	}

	return &client.ListScenesResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Scenes retrieved successfully",
		},
		Scenes:     out,
		TotalCount: int32(len(out)),
		Page:       req.Page,
		PageSize:   req.PageSize,
	}, nil
}

func (s *sceneService) sceneToProto(m *models.Scene) *client.Scene {
	scene := &client.Scene{
		Id:            m.ID.String(),
		Kind:          m.Kind,
		BehaviorsJson: m.BehaviorsJSON,
		InputsJson:    m.InputsJSON,
		Name:          m.Name,
		Description:   m.Description,
		WidgetsJson:   m.WidgetsJSON,
		LayoutJson:    m.LayoutJSON,
		CreatedByType: m.CreatedByType,
		CreatedByRef:  m.CreatedByRef,
		CreatedAt:     timestamppb.New(m.CreatedAt),
		UpdatedAt:     timestamppb.New(m.UpdatedAt),
	}
	if m.DraftWidgetsJSON != nil && m.DraftLayoutJSON != nil {
		scene.DraftWidgetsJson = *m.DraftWidgetsJSON
		scene.DraftLayoutJson = *m.DraftLayoutJSON
		scene.DraftBehaviorsJson = "{}"
		if m.DraftBehaviorsJSON != nil {
			scene.DraftBehaviorsJson = *m.DraftBehaviorsJSON
		}
		scene.HasDraft = true
	}
	if m.EditorStateJSON != nil {
		scene.EditorStateJson = *m.EditorStateJSON
	}
	return scene
}

func (s *sceneService) publishChange(ctx context.Context, scene *models.Scene, op string) {
	if s.publisher == nil {
		return
	}
	s.publisher.Publish(ctx, workers.PublishOptions{
		EntityType:      "scene",
		EntityID:        scene.ID.String(),
		Operation:       op,
		Data:            buildSceneChangeData(scene),
		AutoAcknowledge: true,
	})
}

func buildSceneChangeData(scene *models.Scene) map[string]interface{} {
	return map[string]interface{}{
		"id":              scene.ID.String(),
		"kind":            scene.Kind,
		"name":            scene.Name,
		"description":     scene.Description,
		"widgets_json":    scene.WidgetsJSON,
		"layout_json":     scene.LayoutJSON,
		"behaviors_json":  scene.BehaviorsJSON,
		"inputs_json":     scene.InputsJSON,
		"created_by_type": scene.CreatedByType,
		"created_by_ref":  scene.CreatedByRef,
		"created_at":      scene.CreatedAt.UTC().Format(time.RFC3339Nano),
		"updated_at":      scene.UpdatedAt.UTC().Format(time.RFC3339Nano),
	}
}

var (
	sceneBackupVersions = map[string]bool{"published": true, "draft": true}
	sceneBackupColumns  = map[string]bool{"widgets": true, "layout": true, "behaviors": true}
	sceneBackupReasons  = map[string]bool{
		models.SceneBackupReasonUnreadableColumn:     true,
		models.SceneBackupReasonUnreadablePlacements: true,
	}
)

// CreateSceneBackups sets aside stored data a repair is about to replace. The
// scene need not exist any more: a backup is worth keeping either way.
func (s *sceneService) CreateSceneBackups(ctx context.Context, req *client.CreateSceneBackupsRequest) (*client.ResponseStatus, error) {
	sceneID, err := uuid.Parse(req.SceneId)
	if err != nil {
		return nil, twirp.InvalidArgumentError("scene_id", "invalid UUID format")
	}
	if len(req.Backups) == 0 {
		return nil, twirp.RequiredArgumentError("backups")
	}
	rows := make([]*models.SceneBackup, 0, len(req.Backups))
	for i, backup := range req.Backups {
		if !sceneBackupVersions[backup.Version] {
			return nil, twirp.InvalidArgumentError(fmt.Sprintf("backups[%d].version", i), "must be published or draft")
		}
		if !sceneBackupColumns[backup.Column] {
			return nil, twirp.InvalidArgumentError(fmt.Sprintf("backups[%d].column", i), "must be widgets, layout or behaviors")
		}
		if !sceneBackupReasons[backup.Reason] {
			return nil, twirp.InvalidArgumentError(fmt.Sprintf("backups[%d].reason", i), "must be unreadable_column or unreadable_placements")
		}
		rows = append(rows, &models.SceneBackup{
			SceneID:      sceneID,
			Version:      backup.Version,
			SourceColumn: backup.Column,
			Reason:       backup.Reason,
			Content:      backup.Content,
		})
	}
	if err := s.repo.CreateBackups(ctx, rows); err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("failed to store scene backups: %w", err))
	}
	return &client.ResponseStatus{
		Code:    client.ResponseStatus_OK,
		Message: fmt.Sprintf("Stored %d scene backup(s)", len(rows)),
	}, nil
}
