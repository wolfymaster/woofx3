package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"github.com/twitchtv/twirp"
	client "github.com/wolfymaster/woofx3/clients/db"
	"github.com/wolfymaster/woofx3/db/app/secrets"
	"github.com/wolfymaster/woofx3/db/app/workers"
	"github.com/wolfymaster/woofx3/db/database/models"
	repo "github.com/wolfymaster/woofx3/db/database/repository"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"
)

type moduleService struct {
	repo         *repo.ModuleRepository
	refRepo      *repo.ResourceReferenceRepository
	instanceRepo *repo.ModuleResourceInstanceRepository
	publisher    *workers.EventPublisher
	// secrets seals each module's marketplace license key at rest.
	secrets *secrets.Box
	logger  *slog.Logger
	// kindValidators check the settings of the kinds the db service owns.
	kindValidators *KindSettingsValidators
	// reconcileSegments runs after triggers are registered or removed, which
	// can make the facts viewer segments read active or not. Optional.
	reconcileSegments func(ctx context.Context) error
}

// SetSegmentReconciler sets the pass run after every trigger registration or
// removal (see NewSegmentReconciler).
func (s *moduleService) SetSegmentReconciler(reconcile func(ctx context.Context) error) {
	s.reconcileSegments = reconcile
}

// triggersChanged runs the segment reconciler, if any, after a trigger
// write. The write has committed by then; a failure is returned so the
// caller retries, and a retry of the idempotent write reconciles again.
func (s *moduleService) triggersChanged(ctx context.Context) error {
	if s.reconcileSegments == nil {
		return nil
	}
	if err := s.reconcileSegments(ctx); err != nil {
		return twirp.InternalErrorWith(fmt.Errorf("reconcile viewer segments: %w", err))
	}
	return nil
}

func NewModuleService(
	moduleRepo *repo.ModuleRepository,
	refRepo *repo.ResourceReferenceRepository,
	instanceRepo *repo.ModuleResourceInstanceRepository,
	publisher *workers.EventPublisher,
	kindValidators *KindSettingsValidators,
	box *secrets.Box,
	logger *slog.Logger,
) (*moduleService, error) {
	if box == nil {
		return nil, errors.New("modules need a secrets box: marketplace license keys must never be stored in plain text")
	}
	if logger == nil {
		return nil, errors.New("modules need a logger")
	}
	return &moduleService{
		repo:           moduleRepo,
		refRepo:        refRepo,
		instanceRepo:   instanceRepo,
		publisher:      publisher,
		secrets:        box,
		logger:         logger,
		kindValidators: kindValidators,
	}, nil
}

func (s *moduleService) CreateModule(ctx context.Context, req *client.CreateModuleRequest) (*client.ModuleResponse, error) {
	manifestModuleID := resolveManifestModuleID(req)
	if manifestModuleID == "" {
		return nil, fmt.Errorf("module_id is required (manifest.json id or module_key prefix)")
	}
	if err := validateMarketplaceProvenance(req); err != nil {
		return nil, err
	}
	if err := validateUploadProvenance(req); err != nil {
		return nil, err
	}
	sealedLicenseKey, err := s.sealLicenseKey(manifestModuleID, req.MarketplaceLicenseKey)
	if err != nil {
		return nil, err
	}

	// Idempotency layer 1: same composite module_key already installed → return as-is.
	if req.ModuleKey != "" {
		existing, err := s.repo.GetByModuleKey(ctx, req.ModuleKey)
		if err == nil && existing != nil {
			return &client.ModuleResponse{
				Status: &client.ResponseStatus{
					Code:    client.ResponseStatus_OK,
					Message: "Module already installed",
				},
				Module: s.moduleToProto(existing),
			}, nil
		}
	}

	// Idempotency layer 2: the module is already installed under a different
	// module_key. This happens when a prior install half-succeeded (module
	// row persisted, downstream RPCs failed) or the user is upgrading to a
	// new version/hash without an explicit update call. Rewriting the row in
	// place keeps the `modules_name_key` constraint happy and lets install
	// retries converge. Functions are diffed against the manifest, not
	// replaced wholesale: kept ids update in place, new ids insert, and ids
	// the new manifest drops are archived (not deleted) — a workflow step
	// that invokes a dropped function by canonical id keeps resolving
	// instead of failing at execution time. See migration 0029.
	existing, err := s.installedModule(ctx, manifestModuleID, req.Name)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		if existing, err = s.repo.GetRemoved(ctx, manifestModuleID); err != nil {
			return nil, twirp.InternalErrorWith(fmt.Errorf("look up what %q left: %w", manifestModuleID, err))
		}
	}
	var ownRowID *uuid.UUID
	if existing != nil {
		ownRowID = &existing.ID
	}
	if err := s.requireFreeEventNamespace(ctx, req.EventNamespace, ownRowID); err != nil {
		return nil, err
	}
	if existing != nil {
		if err := s.replaceModule(ctx, existing, manifestModuleID, req, sealedLicenseKey); err != nil {
			return nil, s.claimConflictOr(ctx, err, req.EventNamespace, ownRowID)
		}
		return &client.ModuleResponse{
			Status: &client.ResponseStatus{
				Code:    client.ResponseStatus_OK,
				Message: "Module replaced",
			},
			Module: s.moduleToProto(existing),
		}, nil
	}

	m := models.Module{
		ModuleKey:     req.ModuleKey,
		ModuleID:      manifestModuleID,
		Name:          req.Name,
		Version:       req.Version,
		Manifest:      req.Manifest,
		ArchiveKey:    req.ArchiveKey,
		State:         "active",
		CreatedByType: req.CreatedByType,
		CreatedByRef:  req.CreatedByRef,

		MarketplaceListingID:        req.MarketplaceListingId,
		MarketplaceEdition:          req.MarketplaceEdition,
		MarketplaceLicenseKeySealed: sealedLicenseKey,
		UploadResourceID:            req.UploadResourceId,
		EventNamespace:              req.EventNamespace,
	}

	for _, f := range req.Functions {
		m.Functions = append(m.Functions, models.ModuleFunction{
			ManifestID: f.ManifestId,
			Name:       f.Name,
			FileName:   f.FileName,
			FileKey:    f.FileKey,
			EntryPoint: f.EntryPoint,
			Runtime:    f.Runtime,
		})
	}

	if err := s.repo.Create(ctx, &m); err != nil {
		return nil, s.claimConflictOr(ctx, err, req.EventNamespace, nil)
	}

	if s.publisher != nil && len(m.Functions) > 0 {
		s.publisher.Publish(ctx, workers.PublishOptions{
			Context:         ctx,
			EntityType:      "module.function",
			Operation:       "registered",
			Data:            buildFunctionRegisteredData(m.ID.String(), m.ModuleID, m.ModuleKey, m.Name, m.Version, m.Functions),
			AutoAcknowledge: true,
		})
	}

	return &client.ModuleResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Module created successfully",
		},
		Module: s.moduleToProto(&m),
	}, nil
}

// replaceModule rewrites the installed row `existing` to the version in req,
// in one transaction: the row, the archive of functions the new manifest
// drops, the function upserts and the registration event all commit
// together or not at all. A failure leaves the previous install exactly as
// it was, which is what lets barkloader restore it by installing it again.
func (s *moduleService) replaceModule(ctx context.Context, existing *models.Module, manifestModuleID string, req *client.CreateModuleRequest, sealedLicenseKey *string) error {
	existing.ModuleKey = req.ModuleKey
	existing.ModuleID = manifestModuleID
	if req.Name != "" {
		existing.Name = req.Name
	}
	existing.Version = req.Version
	existing.Manifest = req.Manifest
	existing.ArchiveKey = req.ArchiveKey
	existing.State = "active"
	existing.EventNamespace = req.EventNamespace
	if req.CreatedByType != "" {
		existing.CreatedByType = req.CreatedByType
	}
	if req.CreatedByRef != "" {
		existing.CreatedByRef = req.CreatedByRef
	}
	if req.MarketplaceListingId != nil {
		existing.MarketplaceListingID = req.MarketplaceListingId
		existing.MarketplaceEdition = req.MarketplaceEdition
		existing.MarketplaceLicenseKeySealed = sealedLicenseKey
		existing.UploadResourceID = nil
	}
	if req.UploadResourceId != nil {
		existing.UploadResourceID = req.UploadResourceId
		existing.MarketplaceListingID = nil
		existing.MarketplaceEdition = nil
		existing.MarketplaceLicenseKeySealed = nil
	}

	newManifestIDs := make(map[string]bool, len(req.Functions))
	for _, f := range req.Functions {
		if f.ManifestId != "" {
			newManifestIDs[f.ManifestId] = true
		}
	}

	functions := make([]models.ModuleFunction, 0, len(req.Functions))
	err := s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		modules := s.repo.WithDB(tx)
		if err := modules.Update(ctx, existing); err != nil {
			return err
		}

		priorFunctions, err := modules.ListActiveFunctionsByModuleID(ctx, existing.ID)
		if err != nil {
			return err
		}
		for _, prior := range priorFunctions {
			if prior.ManifestID != "" && !newManifestIDs[prior.ManifestID] {
				if err := modules.ArchiveFunctionByManifestID(ctx, existing.ID, prior.ManifestID); err != nil {
					return err
				}
			}
		}

		for _, f := range req.Functions {
			fn := models.ModuleFunction{
				ModuleID:   existing.ID,
				ManifestID: f.ManifestId,
				Name:       f.Name,
				FileName:   f.FileName,
				FileKey:    f.FileKey,
				EntryPoint: f.EntryPoint,
				Runtime:    f.Runtime,
			}
			if err := modules.UpsertFunction(ctx, &fn); err != nil {
				return err
			}
			functions = append(functions, fn)
		}

		if s.publisher == nil || len(functions) == 0 {
			return nil
		}
		return s.publisher.PublishIn(ctx, tx, workers.PublishOptions{
			EntityType:      "module.function",
			Operation:       "registered",
			Data:            buildFunctionRegisteredData(existing.ID.String(), existing.ModuleID, existing.ModuleKey, existing.Name, existing.Version, functions),
			AutoAcknowledge: true,
		})
	})
	if err != nil {
		return fmt.Errorf("replace module %q: %w", manifestModuleID, err)
	}
	existing.Functions = functions
	return nil
}

func (s *moduleService) UpdateModule(ctx context.Context, req *client.UpdateModuleRequest) (*client.ModuleResponse, error) {
	moduleID, err := uuid.Parse(req.Id)
	if err != nil {
		return nil, err
	}

	m, err := s.repo.GetByID(ctx, moduleID)
	if err != nil {
		return nil, err
	}

	m.Version = req.Version
	m.Manifest = req.Manifest
	m.ArchiveKey = req.ArchiveKey

	err = s.repo.Update(ctx, m)
	if err != nil {
		return nil, err
	}

	// Replace functions: delete existing, create new
	err = s.repo.DeleteFunctionsByModuleID(ctx, moduleID)
	if err != nil {
		return nil, err
	}

	var functions []models.ModuleFunction
	for _, f := range req.Functions {
		functions = append(functions, models.ModuleFunction{
			ModuleID:   moduleID,
			ManifestID: f.ManifestId,
			Name:       f.Name,
			FileName:   f.FileName,
			FileKey:    f.FileKey,
			EntryPoint: f.EntryPoint,
			Runtime:    f.Runtime,
		})
	}

	err = s.repo.CreateFunctions(ctx, functions)
	if err != nil {
		return nil, err
	}

	m.Functions = functions

	if s.publisher != nil && len(m.Functions) > 0 {
		s.publisher.Publish(ctx, workers.PublishOptions{
			Context:         ctx,
			EntityType:      "module.function",
			Operation:       "registered",
			Data:            buildFunctionRegisteredData(m.ID.String(), m.ModuleID, m.ModuleKey, m.Name, m.Version, m.Functions),
			AutoAcknowledge: true,
		})
	}

	return &client.ModuleResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Module updated successfully",
		},
		Module: s.moduleToProto(m),
	}, nil
}

func (s *moduleService) DeleteModule(ctx context.Context, req *client.DeleteModuleRequest) (*client.ResponseStatus, error) {
	m, err := s.repo.GetByName(ctx, req.Name)
	if err != nil {
		return nil, err
	}

	// Capture function metadata BEFORE deleting the module row — once the
	// module is gone the FK cascade removes function rows and we can no
	// longer build the dereg event payload.
	functions := append([]models.ModuleFunction(nil), m.Functions...)

	if err := s.deleteOrRetire(ctx, m); err != nil {
		return nil, err
	}

	if s.publisher != nil && len(functions) > 0 {
		s.publisher.Publish(ctx, workers.PublishOptions{
			Context:         ctx,
			EntityType:      "module.function",
			Operation:       "deregistered",
			Data:            buildFunctionDeregisteredData(m.ModuleID, m.ModuleKey, m.Name, m.Version, functions),
			AutoAcknowledge: true,
		})
	}

	return &client.ResponseStatus{
		Code:    client.ResponseStatus_OK,
		Message: "Module deleted successfully",
	}, nil
}

// deleteOrRetire deletes a module, unless that would take the streamer's
// instances along: a failed install of a module that was removed before rolls
// back to the row that held them.
func (s *moduleService) deleteOrRetire(ctx context.Context, m *models.Module) error {
	if s.instanceRepo == nil {
		return s.repo.Delete(ctx, m)
	}
	instances, err := s.instanceRepo.CountByModuleID(ctx, m.ID)
	if err != nil {
		return fmt.Errorf("count instances: %w", err)
	}
	if instances == 0 {
		return s.repo.Delete(ctx, m)
	}
	return s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		modules := s.repo.WithDB(tx)
		if err := modules.DeleteFunctionsByModuleID(ctx, m.ID); err != nil {
			return err
		}
		return modules.Retire(ctx, m)
	})
}

func (s *moduleService) GetModule(ctx context.Context, req *client.GetModuleRequest) (*client.ModuleResponse, error) {
	moduleID, err := uuid.Parse(req.Id)
	if err != nil {
		return nil, err
	}

	m, err := s.repo.GetByID(ctx, moduleID)
	if err != nil {
		return nil, err
	}

	return &client.ModuleResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Module retrieved successfully",
		},
		Module: s.moduleToProto(m),
	}, nil
}

func (s *moduleService) GetModuleByName(ctx context.Context, req *client.GetModuleByNameRequest) (*client.ModuleResponse, error) {
	m, err := s.repo.GetByName(ctx, req.Name)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, twirp.NotFoundError(fmt.Sprintf("module %q not found", req.Name))
		}
		return nil, err
	}

	return &client.ModuleResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Module retrieved successfully",
		},
		Module: s.moduleToProto(m),
	}, nil
}

func (s *moduleService) GetModuleByModuleKey(ctx context.Context, req *client.GetModuleByModuleKeyRequest) (*client.ModuleResponse, error) {
	m, err := s.repo.GetByModuleKey(ctx, req.ModuleKey)
	if err != nil {
		return nil, err
	}

	return &client.ModuleResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Module retrieved successfully",
		},
		Module: s.moduleToProto(m),
	}, nil
}

// GetModuleByModuleId looks a module up by its stable manifest module id
// (manifest.json `id`) — see the proto comment on
// GetModuleByModuleIdRequest for how this differs from GetModuleByName
// (display name) and GetModuleByModuleKey (composite, version-pinned key).
func (s *moduleService) GetModuleByModuleId(ctx context.Context, req *client.GetModuleByModuleIdRequest) (*client.ModuleResponse, error) {
	m, err := s.repo.GetByModuleID(ctx, req.ModuleId)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, twirp.NotFoundError(fmt.Sprintf("module with module_id %q not found", req.ModuleId))
		}
		return nil, err
	}

	return &client.ModuleResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Module retrieved successfully",
		},
		Module: s.moduleToProto(m),
	}, nil
}

func (s *moduleService) ListModules(ctx context.Context, req *client.ListModulesRequest) (*client.ListModulesResponse, error) {
	var modules []*models.Module
	var err error

	if req.State != "" {
		modules, err = s.repo.GetByState(ctx, req.State)
	} else {
		modules, err = s.repo.GetAll(ctx)
	}

	if err != nil {
		return nil, err
	}

	protoModules := make([]*client.Module, len(modules))
	for i, m := range modules {
		protoModules[i] = s.moduleToProto(m)
	}

	return &client.ListModulesResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Modules retrieved successfully",
		},
		Modules: protoModules,
	}, nil
}

func (s *moduleService) SetModuleState(ctx context.Context, req *client.SetModuleStateRequest) (*client.ModuleResponse, error) {
	if req.State != "active" && req.State != "disabled" {
		return nil, fmt.Errorf("invalid state: %s, must be 'active' or 'disabled'", req.State)
	}

	m, err := s.repo.GetByName(ctx, req.Name)
	if err != nil {
		return nil, err
	}

	m.State = req.State

	err = s.repo.Update(ctx, m)
	if err != nil {
		return nil, err
	}

	return &client.ModuleResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Module state updated successfully",
		},
		Module: s.moduleToProto(m),
	}, nil
}

func (s *moduleService) RegisterTriggers(ctx context.Context, req *client.RegisterTriggersRequest) (*client.ListTriggersResponse, error) {
	// Default module-installer registration pairing; optional overrides let
	// non-module registrars (SYSTEM services, integrations) upsert into the
	// shared triggers table under their own (type, ref) namespace.
	createdByType := "MODULE"
	createdByRef := moduleRegistrationRef(req.ModuleId, req.ModuleKey)
	if req.CreatedByType != "" && req.CreatedByRef != "" {
		createdByType = req.CreatedByType
		createdByRef = req.CreatedByRef
	}
	saved := make([]*models.Trigger, 0, len(req.Triggers))
	for _, in := range req.Triggers {
		taxonomyJSON, err := json.Marshal(in.Taxonomy)
		if err != nil {
			return nil, fmt.Errorf("marshal taxonomy for trigger %q: %w", in.Name, err)
		}
		t := &models.Trigger{
			Taxonomy:      string(taxonomyJSON),
			Name:          in.Name,
			Description:   in.Description,
			Event:         in.Event,
			ConfigSchema:  in.ConfigSchema,
			Emits:         in.Emits,
			Sentence:      in.Sentence,
			Offer:         offerFromProto(in.Offer),
			AllowVariants: in.AllowVariants,
			CreatedByType: createdByType,
			CreatedByRef:  createdByRef,
			ManifestID:    in.ManifestId,
			Transport:     in.Transport,
			Handler:       in.Handler,
		}
		if err := s.repo.UpsertTrigger(ctx, t); err != nil {
			return nil, fmt.Errorf("upsert trigger %q: %w", in.Name, err)
		}
		saved = append(saved, t)
	}

	if s.publisher != nil {
		s.publisher.Publish(ctx, workers.PublishOptions{
			Context:         ctx,
			EntityType:      "module.trigger",
			Operation:       "registered",
			Data:            buildTriggerRegisteredData(createdByRef, req.ModuleKey, req.ModuleName, req.Version, saved),
			AutoAcknowledge: true,
		})
	}
	if err := s.triggersChanged(ctx); err != nil {
		return nil, err
	}

	protoTriggers := make([]*client.Trigger, len(saved))
	for i, t := range saved {
		protoTriggers[i] = triggerToProto(t)
	}
	return &client.ListTriggersResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Triggers registered successfully",
		},
		Triggers: protoTriggers,
	}, nil
}

func (s *moduleService) ListTriggers(ctx context.Context, req *client.ListTriggersRequest) (*client.ListTriggersResponse, error) {
	triggers, err := s.repo.ListTriggers(ctx, req.CreatedByType, req.CreatedByRef)
	if err != nil {
		return nil, err
	}

	protoTriggers := make([]*client.Trigger, len(triggers))
	for i, t := range triggers {
		protoTriggers[i] = triggerToProto(t)
	}

	return &client.ListTriggersResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Triggers retrieved successfully",
		},
		Triggers: protoTriggers,
	}, nil
}

// GetTriggerByCanonicalId resolves a canonical id
// (`{moduleId}:trigger:{manifestId}`) to its row. Used by barkloader's
// install path to bake the trigger's NATS subject into a workflow that
// references a trigger from another module. Returns NotFound if no
// matching trigger row exists.
func (s *moduleService) GetTriggerByCanonicalId(ctx context.Context, req *client.GetByCanonicalIdRequest) (*client.TriggerResponse, error) {
	moduleID, kind, manifestID, err := parseCanonicalID(req.CanonicalId)
	if err != nil {
		return nil, twirp.InvalidArgumentError("canonical_id", err.Error())
	}
	if kind != "trigger" {
		return nil, twirp.InvalidArgumentError("canonical_id", fmt.Sprintf("expected kind 'trigger', got %q", kind))
	}
	t, err := s.repo.GetTriggerByModuleAndManifestID(ctx, moduleID, manifestID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, twirp.NotFoundError(fmt.Sprintf("no trigger %q", req.CanonicalId))
		}
		return nil, err
	}
	return &client.TriggerResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Trigger retrieved successfully",
		},
		Trigger: triggerToProto(t),
	}, nil
}

func (s *moduleService) DeleteTriggersByModuleId(ctx context.Context, req *client.DeleteByModuleIdRequest) (*client.ResponseStatus, error) {
	// Capture rows for the dereg event before deleting them. List then
	// delete is racy if something else writes triggers under this prefix
	// in between, but for module-delete (the only caller today) the prefix
	// is going away so any new writes would be a bug.
	triggers, err := s.repo.ListTriggersByModulePrefix(ctx, req.ModuleId, req.CreatedByType)
	if err != nil {
		return nil, err
	}
	deleted, err := s.repo.DeleteTriggersByModulePrefix(ctx, req.ModuleId, req.CreatedByType)
	if err != nil {
		return nil, err
	}
	if s.publisher != nil && len(triggers) > 0 {
		s.publisher.Publish(ctx, workers.PublishOptions{
			Context:         ctx,
			EntityType:      "module.trigger",
			Operation:       "deregistered",
			Data:            buildTriggerDeregisteredData(req.ModuleId, req.ModuleKey, triggers),
			AutoAcknowledge: true,
		})
	}
	if err := s.triggersChanged(ctx); err != nil {
		return nil, err
	}
	return &client.ResponseStatus{
		Code:    client.ResponseStatus_OK,
		Message: fmt.Sprintf("Deleted %d triggers for %q", deleted, req.ModuleId),
	}, nil
}

// offerFromProto reads an absent offer as one that declares nothing.
func offerFromProto(o *client.Offer) models.Offer {
	return models.Offer{
		Category:       o.GetCategory(),
		ResourceKind:   o.GetResourceKind(),
		Internal:       o.GetInternal(),
		Lookup:         o.GetLookup(),
		AlsoOutsideApp: o.GetAlsoOutsideApp(),
		Icon:           o.GetIcon(),
		Label:          o.GetLabel(),
	}
}

func offerToProto(o models.Offer) *client.Offer {
	return &client.Offer{
		Category:       o.Category,
		ResourceKind:   o.ResourceKind,
		Internal:       o.Internal,
		Lookup:         o.Lookup,
		AlsoOutsideApp: o.AlsoOutsideApp,
		Icon:           o.Icon,
		Label:          o.Label,
	}
}

func triggerToProto(t *models.Trigger) *client.Trigger {
	var taxonomy []string
	if t.Taxonomy != "" {
		json.Unmarshal([]byte(t.Taxonomy), &taxonomy)
	}
	if taxonomy == nil {
		taxonomy = []string{}
	}
	return &client.Trigger{
		Id:            t.ID.String(),
		Taxonomy:      taxonomy,
		Name:          t.Name,
		Description:   t.Description,
		Event:         t.Event,
		ConfigSchema:  t.ConfigSchema,
		Emits:         t.Emits,
		Sentence:      t.Sentence,
		Offer:         offerToProto(t.Offer),
		AllowVariants: t.AllowVariants,
		CreatedByType: t.CreatedByType,
		CreatedByRef:  t.CreatedByRef,
		ManifestId:    t.ManifestID,
		Transport:     t.Transport,
		Handler:       t.Handler,
	}
}

func (s *moduleService) RegisterActions(ctx context.Context, req *client.RegisterActionsRequest) (*client.ListActionsResponse, error) {
	// Default module-installer registration pairing; optional overrides let
	// non-module registrars (SYSTEM services, integrations) upsert into the
	// shared actions table under their own (type, ref) namespace.
	createdByType := "MODULE"
	createdByRef := moduleRegistrationRef(req.ModuleId, req.ModuleKey)
	if req.CreatedByType != "" && req.CreatedByRef != "" {
		createdByType = req.CreatedByType
		createdByRef = req.CreatedByRef
	}
	saved := make([]*models.Action, 0, len(req.Actions))
	for _, in := range req.Actions {
		taxonomyJSON, err := json.Marshal(in.Taxonomy)
		if err != nil {
			return nil, fmt.Errorf("marshal taxonomy for action %q: %w", in.Name, err)
		}
		a := &models.Action{
			Name:          in.Name,
			Description:   in.Description,
			Call:          in.Call,
			ParamsSchema:  in.ParamsSchema,
			CreatedByType: createdByType,
			CreatedByRef:  createdByRef,
			ManifestID:    in.ManifestId,
			Type:          in.Type,
			Taxonomy:      string(taxonomyJSON),
			Returns:       in.Returns,
			Sentence:      in.Sentence,
			Offer:         offerFromProto(in.Offer),
		}
		if err := s.repo.UpsertAction(ctx, a); err != nil {
			return nil, fmt.Errorf("upsert action %q: %w", in.Name, err)
		}
		saved = append(saved, a)
	}

	if s.publisher != nil {
		s.publisher.Publish(ctx, workers.PublishOptions{
			Context:         ctx,
			EntityType:      "module.action",
			Operation:       "registered",
			Data:            buildActionRegisteredData(createdByRef, req.ModuleKey, req.ModuleName, req.Version, saved),
			AutoAcknowledge: true,
		})
	}

	protoActions := make([]*client.Action, len(saved))
	for i, a := range saved {
		protoActions[i] = actionToProto(a)
	}
	return &client.ListActionsResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Actions registered successfully",
		},
		Actions: protoActions,
	}, nil
}

func (s *moduleService) ListActions(ctx context.Context, req *client.ListActionsRequest) (*client.ListActionsResponse, error) {
	actions, err := s.repo.ListActions(ctx, req.CreatedByType, req.CreatedByRef)
	if err != nil {
		return nil, err
	}

	protoActions := make([]*client.Action, len(actions))
	for i, a := range actions {
		protoActions[i] = actionToProto(a)
	}

	return &client.ListActionsResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Actions retrieved successfully",
		},
		Actions: protoActions,
	}, nil
}

// GetActionByCanonicalId mirrors GetTriggerByCanonicalId for actions.
// Used by barkloader's install path to bake an action's resolved
// `call` (canonical function id) into a workflow step that references
// an action from another module.
func (s *moduleService) GetActionByCanonicalId(ctx context.Context, req *client.GetByCanonicalIdRequest) (*client.ActionResponse, error) {
	moduleID, kind, manifestID, err := parseCanonicalID(req.CanonicalId)
	if err != nil {
		return nil, twirp.InvalidArgumentError("canonical_id", err.Error())
	}
	if kind != "action" {
		return nil, twirp.InvalidArgumentError("canonical_id", fmt.Sprintf("expected kind 'action', got %q", kind))
	}
	a, err := s.repo.GetActionByModuleAndManifestID(ctx, moduleID, manifestID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, twirp.NotFoundError(fmt.Sprintf("no action %q", req.CanonicalId))
		}
		return nil, err
	}
	return &client.ActionResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Action retrieved successfully",
		},
		Action: actionToProto(a),
	}, nil
}

// parseCanonicalID splits a canonical id `{moduleId}:{kind}:{manifest_id}`
// into its three segments. Mirrors barkloader's
// `looks_like_canonical_id` validation. Returns an error when the id
// doesn't have exactly three non-empty segments.
func parseCanonicalID(canonicalID string) (moduleID, kind, manifestID string, err error) {
	parts := strings.Split(canonicalID, ":")
	if len(parts) != 3 {
		return "", "", "", fmt.Errorf("expected `{moduleId}:{kind}:{manifestId}`, got %q", canonicalID)
	}
	if parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", "", fmt.Errorf("canonical id %q has empty segment", canonicalID)
	}
	return parts[0], parts[1], parts[2], nil
}

func (s *moduleService) DeleteActionsByModuleId(ctx context.Context, req *client.DeleteByModuleIdRequest) (*client.ResponseStatus, error) {
	// Capture rows for the dereg event before deleting them.
	actions, err := s.repo.ListActionsByModulePrefix(ctx, req.ModuleId, req.CreatedByType)
	if err != nil {
		return nil, err
	}
	deleted, err := s.repo.DeleteActionsByModulePrefix(ctx, req.ModuleId, req.CreatedByType)
	if err != nil {
		return nil, err
	}
	if s.publisher != nil && len(actions) > 0 {
		s.publisher.Publish(ctx, workers.PublishOptions{
			Context:         ctx,
			EntityType:      "module.action",
			Operation:       "deregistered",
			Data:            buildActionDeregisteredData(req.ModuleId, req.ModuleKey, actions),
			AutoAcknowledge: true,
		})
	}
	return &client.ResponseStatus{
		Code:    client.ResponseStatus_OK,
		Message: fmt.Sprintf("Deleted %d actions for %q", deleted, req.ModuleId),
	}, nil
}

func actionToProto(a *models.Action) *client.Action {
	var taxonomy []string
	if a.Taxonomy != "" {
		json.Unmarshal([]byte(a.Taxonomy), &taxonomy)
	}
	if taxonomy == nil {
		taxonomy = []string{}
	}
	return &client.Action{
		Id:            a.ID.String(),
		Name:          a.Name,
		Description:   a.Description,
		Call:          a.Call,
		ParamsSchema:  a.ParamsSchema,
		CreatedByType: a.CreatedByType,
		CreatedByRef:  a.CreatedByRef,
		ManifestId:    a.ManifestID,
		Type:          a.Type,
		Taxonomy:      taxonomy,
		Returns:       a.Returns,
		Sentence:      a.Sentence,
		Offer:         offerToProto(a.Offer),
	}
}

// resolveManifestModuleID returns the manifest-local module id (e.g.
// twitch_platform) from the install request, falling back to the first
// segment of module_key when omitted (legacy callers).
// moduleRegistrationRef picks the value stored as `created_by_ref` on a
// module's trigger / action / widget / asset / background-task rows.
//
// It is deliberately the version-free manifest id: registration upserts on
// (created_by_type, created_by_ref, name), so keying on the bare id lets a
// module upgrade update its rows in place instead of orphaning every
// workflow reference that points at them.
//
// The fallback exists for callers predating the `module_id` field, which
// put the bare id in `module_key`. Once every registrar sets `module_id`
// it can be dropped.
func moduleRegistrationRef(moduleID, moduleKey string) string {
	if moduleID != "" {
		return moduleID
	}
	return moduleKey
}

// validateMarketplaceProvenance refuses a listing id without an edition, an
// edition without a listing id, a blank listing id and an edition below 1: a
// row records where it came from completely or not at all.
func validateMarketplaceProvenance(req *client.CreateModuleRequest) error {
	if req.MarketplaceLicenseKey != nil {
		if req.MarketplaceListingId == nil {
			return twirp.InvalidArgumentError("marketplace_license_key", "is only set together with marketplace_listing_id")
		}
		if *req.MarketplaceLicenseKey == "" {
			return twirp.InvalidArgumentError("marketplace_license_key", "must not be blank")
		}
	}
	if req.MarketplaceListingId == nil && req.MarketplaceEdition == nil {
		return nil
	}
	if req.MarketplaceListingId == nil || req.MarketplaceEdition == nil {
		return twirp.InvalidArgumentError("marketplace_listing_id", "marketplace_listing_id and marketplace_edition are set together")
	}
	if *req.MarketplaceListingId == "" {
		return twirp.InvalidArgumentError("marketplace_listing_id", "must not be blank")
	}
	if *req.MarketplaceEdition < 1 {
		return twirp.InvalidArgumentError("marketplace_edition", "must be 1 or more")
	}
	return nil
}

// validateUploadProvenance refuses a blank or malformed upload resource id,
// and one sent together with marketplace provenance: an install comes from
// one place.
func validateUploadProvenance(req *client.CreateModuleRequest) error {
	if req.UploadResourceId == nil {
		return nil
	}
	if req.MarketplaceListingId != nil {
		return twirp.InvalidArgumentError("upload_resource_id", "is never set together with marketplace_listing_id")
	}
	if _, err := uuid.Parse(*req.UploadResourceId); err != nil {
		return twirp.InvalidArgumentError("upload_resource_id", "invalid UUID format")
	}
	return nil
}

// installedModule finds the row an install replaces. A module's identity is
// its manifest id, which stays the same across versions and marketplace
// editions (a later edition may rename the module); the name is display only.
//
// A row found only by name is adopted when it has no module_id, for rows
// written before module_id was recorded. A name held by a different module
// is refused with AlreadyExists rather than taken over: replacing that row
// would hand the new upload everything keyed to it (functions, settings,
// secrets, storage), including the system module's.
func (s *moduleService) installedModule(ctx context.Context, manifestModuleID, name string) (*models.Module, error) {
	var byID *models.Module
	found, err := s.repo.GetByModuleID(ctx, manifestModuleID)
	switch {
	case err == nil:
		byID = found
	case !errors.Is(err, gorm.ErrRecordNotFound):
		return nil, twirp.InternalErrorWith(fmt.Errorf("look up module %q: %w", manifestModuleID, err))
	}
	if name == "" {
		return byID, nil
	}
	if err := s.refuseNameThatIsAnotherModulesID(ctx, manifestModuleID, name); err != nil {
		return nil, err
	}

	byName, err := s.repo.GetByDisplayName(ctx, name)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return byID, nil
	}
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("look up module name %q: %w", name, err))
	}
	if byID != nil && byName.ID == byID.ID {
		return byID, nil
	}
	if byID == nil && byName.ModuleID == "" {
		return byName, nil
	}
	return nil, twirp.NewError(twirp.AlreadyExists, fmt.Sprintf("module name %q already used by %s", name, nameHolder(byName)))
}

// requireFreeEventNamespace refuses a claimed event namespace another installed
// module holds, as AlreadyExists naming the namespace and the holder. A module
// re-claiming its own namespace on update passes. The partial unique index on
// modules.event_namespace is what stops two concurrent installs both passing
// this check.
func (s *moduleService) requireFreeEventNamespace(ctx context.Context, namespace string, ownRowID *uuid.UUID) error {
	if namespace == "" {
		return nil
	}
	holder, err := s.repo.GetByEventNamespace(ctx, namespace)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return twirp.InternalErrorWith(fmt.Errorf("look up event namespace %q: %w", namespace, err))
	}
	if ownRowID != nil && holder.ID == *ownRowID {
		return nil
	}
	return twirp.NewError(twirp.AlreadyExists, fmt.Sprintf("event namespace %q is already claimed by %s", namespace, nameHolder(holder)))
}

// claimConflictOr turns a write that failed on the unique index of a claimed
// namespace into the AlreadyExists a person can act on; any other failure is
// returned as it came.
func (s *moduleService) claimConflictOr(ctx context.Context, writeErr error, namespace string, ownRowID *uuid.UUID) error {
	if conflict := s.requireFreeEventNamespace(ctx, namespace, ownRowID); conflict != nil {
		return conflict
	}
	return writeErr
}

// refuseNameThatIsAnotherModulesID refuses a name equal to a different
// module's manifest id. DeleteModule and GetModuleByName resolve their
// argument against both the module_id and the name column, so such a name
// would let a delete by this module's name (barkloader's fresh-install
// rollback, an uninstall) resolve to the other module's row.
func (s *moduleService) refuseNameThatIsAnotherModulesID(ctx context.Context, manifestModuleID, name string) error {
	if name == manifestModuleID {
		return nil
	}
	holder, err := s.repo.GetByModuleID(ctx, name)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return twirp.InternalErrorWith(fmt.Errorf("look up module %q: %w", name, err))
	}
	return twirp.NewError(twirp.AlreadyExists, fmt.Sprintf("module name %q is the id of module %s", name, nameHolder(holder)))
}

// nameHolder names the module that holds a name, for the AlreadyExists
// message: its manifest id, or its name for a row with none.
func nameHolder(m *models.Module) string {
	if m.ModuleID == "" {
		return fmt.Sprintf("the module installed as %q", m.Name)
	}
	return m.ModuleID
}

func resolveManifestModuleID(req *client.CreateModuleRequest) string {
	if req.ModuleId != "" {
		return req.ModuleId
	}
	if req.ModuleKey != "" {
		if seg := strings.SplitN(req.ModuleKey, ":", 2)[0]; seg != "" {
			return seg
		}
	}
	return ""
}

// licenseSealScope is the secrets.Box scope of a module's marketplace license
// key. With the manifest module id as the name, a sealed key opens only on
// the module row it was written for.
const licenseSealScope = "module_license"

// sealLicenseKey is the stored form of a license key for module `moduleID`,
// or nil without one.
func (s *moduleService) sealLicenseKey(moduleID string, key *string) (*string, error) {
	if key == nil {
		return nil, nil
	}
	sealed, err := s.secrets.Seal(licenseSealScope, moduleID, *key)
	if err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("seal license key of module %q: %w", moduleID, err))
	}
	return &sealed, nil
}

// moduleToProto is the module with its license key opened. A key that does
// not open (a changed WOOFX3_SECRETS_KEY) reads as no key, as an unreadable
// secret module setting does: the module itself stays readable, and the key
// can be claimed again from the marketplace. The key is never logged.
func (s *moduleService) moduleToProto(m *models.Module) *client.Module {
	proto := moduleToProto(m)
	if m.MarketplaceLicenseKeySealed == nil {
		return proto
	}
	key, err := s.secrets.Open(licenseSealScope, m.ModuleID, *m.MarketplaceLicenseKeySealed)
	if err != nil {
		s.logger.Warn("Marketplace license key cannot be opened", "module_id", m.ModuleID, "error", err)
		return proto
	}
	proto.MarketplaceLicenseKey = &key
	return proto
}

func moduleToProto(m *models.Module) *client.Module {
	protoFunctions := make([]*client.ModuleFunction, len(m.Functions))
	for i, f := range m.Functions {
		protoFunctions[i] = &client.ModuleFunction{
			Id:         f.ID.String(),
			ModuleId:   f.ModuleID.String(),
			ManifestId: f.ManifestID,
			Name:       f.Name,
			FileName:   f.FileName,
			FileKey:    f.FileKey,
			EntryPoint: f.EntryPoint,
			Runtime:    f.Runtime,
		}
	}

	return &client.Module{
		Id:             m.ID.String(),
		ModuleKey:      m.ModuleKey,
		ModuleId:       m.ModuleID,
		Name:           m.Name,
		Version:        m.Version,
		Manifest:       m.Manifest,
		State:          m.State,
		ArchiveKey:     m.ArchiveKey,
		Functions:      protoFunctions,
		InstalledAt:    timestamppb.New(m.InstalledAt),
		UpdatedAt:      timestamppb.New(m.UpdatedAt),
		EventNamespace: m.EventNamespace,
		CreatedByType:  m.CreatedByType,
		CreatedByRef:   m.CreatedByRef,

		MarketplaceListingId: m.MarketplaceListingID,
		MarketplaceEdition:   m.MarketplaceEdition,
		UploadResourceId:     m.UploadResourceID,
	}
}

// Module Resource RPCs

func (s *moduleService) CreateModuleResource(ctx context.Context, req *client.CreateModuleResourceRequest) (*client.ModuleResourceResponse, error) {
	moduleID, err := uuid.Parse(req.ModuleId)
	if err != nil {
		return nil, fmt.Errorf("invalid module_id: %w", err)
	}

	var resourceID *uuid.UUID
	if req.ResourceId != "" {
		parsed, err := uuid.Parse(req.ResourceId)
		if err != nil {
			return nil, fmt.Errorf("invalid resource_id: %w", err)
		}
		resourceID = &parsed
	}

	res := &models.ModuleResource{
		ModuleID:        moduleID,
		ResourceType:    req.ResourceType,
		ResourceID:      resourceID,
		ManifestID:      req.ManifestId,
		ResourceName:    req.ResourceName,
		OriginalVersion: req.Version,
		CurrentVersion:  req.Version,
	}

	// Upsert on (module_id, resource_type, manifest_id) — see migration
	// 0028. A module reinstall/upgrade that keeps the same resource id
	// updates the ledger row in place (current_version moves,
	// original_version stays put) instead of appending a duplicate.
	if err := s.repo.UpsertModuleResource(ctx, res); err != nil {
		return nil, err
	}

	return &client.ModuleResourceResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Module resource created successfully",
		},
		Resource: moduleResourceToProto(res),
	}, nil
}

func (s *moduleService) ListModuleResources(ctx context.Context, req *client.ListModuleResourcesRequest) (*client.ListModuleResourcesResponse, error) {
	moduleID, err := uuid.Parse(req.ModuleId)
	if err != nil {
		return nil, fmt.Errorf("invalid module_id: %w", err)
	}

	resources, err := s.repo.ListModuleResources(ctx, moduleID, req.ResourceType)
	if err != nil {
		return nil, err
	}

	protoResources := make([]*client.ModuleResource, len(resources))
	for i, r := range resources {
		protoResources[i] = moduleResourceToProto(r)
	}

	return &client.ListModuleResourcesResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Module resources retrieved successfully",
		},
		Resources: protoResources,
	}, nil
}

func (s *moduleService) DeleteModuleResources(ctx context.Context, req *client.DeleteModuleResourcesRequest) (*client.ResponseStatus, error) {
	moduleID, err := uuid.Parse(req.ModuleId)
	if err != nil {
		return nil, fmt.Errorf("invalid module_id: %w", err)
	}

	if err := s.repo.DeleteModuleResources(ctx, moduleID); err != nil {
		return nil, err
	}

	return &client.ResponseStatus{
		Code:    client.ResponseStatus_OK,
		Message: "Module resources deleted successfully",
	}, nil
}

// DeleteResourceByManifestId hard-deletes a single background task —
// the one resource kind where that's safe on removal, since nothing
// resolves a background task by canonical id at runtime the way
// workflows resolve triggers/actions/functions (see the proto comment).
// Used by barkloader's diff-based upgrade path when a background task
// present in the previously installed manifest is absent from the newly
// installed one.
func (s *moduleService) DeleteResourceByManifestId(ctx context.Context, req *client.DeleteResourceByManifestIdRequest) (*client.ResponseStatus, error) {
	if req.ResourceType != "background_task" {
		return nil, twirp.InvalidArgumentError("resource_type", fmt.Sprintf("unsupported resource_type %q (only background_task hard-deletes; other kinds archive)", req.ResourceType))
	}
	if err := s.repo.DeleteBackgroundTaskByManifestID(ctx, req.ModuleId, req.ManifestId); err != nil {
		return nil, err
	}

	// Ledger cleanup is best-effort: the module row's UUID is only
	// resolvable if the module itself still exists (it always does at
	// this call site — mid-upgrade — but treat a lookup miss as
	// non-fatal rather than failing the whole delete).
	if m, err := s.repo.GetByModuleID(ctx, req.ModuleId); err == nil && m != nil {
		if err := s.repo.DeleteModuleResourceByManifestID(ctx, m.ID, req.ResourceType, req.ManifestId); err != nil {
			log.Printf("DeleteResourceByManifestId: ledger cleanup failed for %s %s/%s: %v", req.ModuleId, req.ResourceType, req.ManifestId, err)
		}
	}

	return &client.ResponseStatus{
		Code:    client.ResponseStatus_OK,
		Message: "Resource deleted successfully",
	}, nil
}

// ArchiveResourceByManifestId archives (soft-deletes) a single
// trigger/action/widget/function — identified by the stable manifest
// module id and the resource's manifest-local id. Used by barkloader's
// diff-based upgrade path when a resource present in the previously
// installed manifest is absent from the newly installed one: archiving
// instead of deleting keeps it resolvable by canonical id, so any
// workflow or command that already references it keeps working, while
// hiding it from catalog listings going forward. See migration
// 0029_archived_at_columns.
func (s *moduleService) ArchiveResourceByManifestId(ctx context.Context, req *client.ArchiveResourceByManifestIdRequest) (*client.ResponseStatus, error) {
	switch req.ResourceType {
	case "trigger":
		archived, err := s.repo.ArchiveTriggerByManifestID(ctx, req.ModuleId, req.ManifestId)
		if err != nil {
			return nil, err
		}
		// Announced like a delete so subscribers stop offering the trigger
		// now rather than at their next sync. A webhook trigger's public URL
		// is disabled off this event.
		if archived != nil && s.publisher != nil {
			s.publisher.Publish(ctx, workers.PublishOptions{
				Context:         ctx,
				EntityType:      "module.trigger",
				Operation:       "deregistered",
				Data:            buildTriggerDeregisteredData(req.ModuleId, "", []*models.Trigger{archived}),
				AutoAcknowledge: true,
			})
		}
		if err := s.triggersChanged(ctx); err != nil {
			return nil, err
		}
	case "action":
		if err := s.repo.ArchiveActionByManifestID(ctx, req.ModuleId, req.ManifestId); err != nil {
			return nil, err
		}
	case "widget":
		if err := s.repo.ArchiveWidgetByManifestID(ctx, req.ModuleId, req.ManifestId); err != nil {
			return nil, err
		}
	case "function":
		m, err := s.repo.GetByModuleID(ctx, req.ModuleId)
		if err != nil {
			return nil, fmt.Errorf("resolve module %q for function archive: %w", req.ModuleId, err)
		}
		if err := s.repo.ArchiveFunctionByManifestID(ctx, m.ID, req.ManifestId); err != nil {
			return nil, err
		}
	default:
		return nil, twirp.InvalidArgumentError("resource_type", fmt.Sprintf("unsupported resource_type %q", req.ResourceType))
	}

	return &client.ResponseStatus{
		Code:    client.ResponseStatus_OK,
		Message: "Resource archived successfully",
	}, nil
}

func (s *moduleService) UpdateModuleResourceVersion(ctx context.Context, req *client.UpdateModuleResourceVersionRequest) (*client.ModuleResourceResponse, error) {
	id, err := uuid.Parse(req.Id)
	if err != nil {
		return nil, fmt.Errorf("invalid id: %w", err)
	}

	res, err := s.repo.UpdateModuleResourceVersion(ctx, id, req.Version)
	if err != nil {
		return nil, err
	}

	return &client.ModuleResourceResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Module resource version updated successfully",
		},
		Resource: moduleResourceToProto(res),
	}, nil
}

// SetModuleMarketplaceLicenseKey seals and stores a license key on a module
// installed from the same listing, for a module that has none or another one.
// The row must already name `marketplace_listing_id`: a key is never attached
// to a module of another origin.
func (s *moduleService) SetModuleMarketplaceLicenseKey(ctx context.Context, req *client.SetModuleMarketplaceLicenseKeyRequest) (*client.ResponseStatus, error) {
	moduleID, err := uuid.Parse(req.ModuleId)
	if err != nil {
		return nil, twirp.InvalidArgumentError("module_id", "must be a module row id")
	}
	if req.MarketplaceLicenseKey == "" {
		return nil, twirp.InvalidArgumentError("marketplace_license_key", "must not be blank")
	}
	m, err := s.repo.GetByID(ctx, moduleID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, twirp.NotFoundError("module not found")
		}
		return nil, twirp.InternalErrorWith(fmt.Errorf("read module %s: %w", req.ModuleId, err))
	}
	if m.MarketplaceListingID == nil || *m.MarketplaceListingID != req.MarketplaceListingId {
		return nil, twirp.InvalidArgumentError("marketplace_listing_id", "is not the listing this module was installed from")
	}
	sealed, err := s.sealLicenseKey(m.ModuleID, &req.MarketplaceLicenseKey)
	if err != nil {
		return nil, err
	}
	m.MarketplaceLicenseKeySealed = sealed
	if err := s.repo.Update(ctx, m); err != nil {
		return nil, twirp.InternalErrorWith(fmt.Errorf("store license key of module %q: %w", m.ModuleID, err))
	}
	return &client.ResponseStatus{Code: client.ResponseStatus_OK, Message: "Module license key stored"}, nil
}

func (s *moduleService) CompleteModuleInstall(ctx context.Context, req *client.CompleteModuleInstallRequest) (*client.ResponseStatus, error) {
	operation := "installed"
	if req.Status == "failed" {
		operation = "install_failed"
	}

	var clientID, moduleKey string
	if req.RequestContext != nil {
		clientID = req.RequestContext.ClientId
		moduleKey = req.RequestContext.ModuleKey
		fmt.Printf("CompleteModuleInstall: RequestContext present client_id=%q module_key=%q\n", clientID, moduleKey)
	} else {
		fmt.Printf("CompleteModuleInstall: RequestContext is NIL\n")
	}

	// Pull catalog metadata (author, taxonomy, description) out of the
	// stored manifest so the UI's moduleRepository row can render real
	// values instead of falling back to "Unknown" / blank. Best-effort —
	// any lookup or parse failure leaves the defaults from
	// moduleCatalogFields in place rather than blocking the event.
	author, description := "Unknown", ""
	taxonomy := []string{}
	modulePrefix := ""
	var origin map[string]any
	if moduleID, err := uuid.Parse(req.ModuleId); err == nil {
		if m, err := s.repo.GetByID(ctx, moduleID); err == nil && m != nil {
			author, taxonomy, description = moduleCatalogFields(m.Manifest)
			modulePrefix = m.ModuleID
			origin = moduleInstallOrigin(m)
		}
	}
	if modulePrefix == "" {
		modulePrefix = moduleIDFromCreatedByRef(moduleKey)
	}

	if s.publisher != nil {
		data := map[string]interface{}{
			"module_id":     req.ModuleId,
			"module_prefix": modulePrefix,
			"module_name":   req.ModuleName,
			"module_key":    moduleKey,
			"version":       req.Version,
			"status":        req.Status,
			"error":         req.Error,
			"author":        author,
			"taxonomy":      taxonomy,
			"description":   description,
		}
		for key, value := range origin {
			data[key] = value
		}
		if len(req.CommandConflicts) > 0 {
			conflicts := make([]map[string]string, len(req.CommandConflicts))
			for i, c := range req.CommandConflicts {
				conflicts[i] = map[string]string{
					"manifest_id":     c.ManifestId,
					"name":            c.Name,
					"command":         c.Command,
					"command_id":      c.CommandId,
					"owner_module_id": c.OwnerModuleId,
				}
			}
			data["command_conflicts"] = conflicts
		}
		s.publisher.Publish(ctx, workers.PublishOptions{
			Context:         ctx,
			ClientID:        clientID,
			EntityType:      "module",
			EntityID:        req.ModuleId,
			Operation:       operation,
			Data:            data,
			AutoAcknowledge: true,
		})
	}

	return &client.ResponseStatus{
		Code:    client.ResponseStatus_OK,
		Message: fmt.Sprintf("Module install %s notification sent", operation),
	}, nil
}

// Install sources an install event names. Must match ModuleInstallSource in
// shared/clients/typescript/api/webhooks.ts.
const (
	moduleInstallSourceMarketplace = "marketplace"
	moduleInstallSourceUpload      = "upload"
)

// moduleInstallOrigin is the part of an install event saying where the
// installed module came from, read off its row: `source`, plus
// `upload_resource_id` for an upload. Nil for a module with no recorded
// origin.
func moduleInstallOrigin(m *models.Module) map[string]any {
	if m.UploadResourceID != nil {
		return map[string]any{
			"source":             moduleInstallSourceUpload,
			"upload_resource_id": *m.UploadResourceID,
		}
	}
	if m.MarketplaceListingID != nil {
		return map[string]any{"source": moduleInstallSourceMarketplace}
	}
	return nil
}

// resolveResourceDisplayName looks up the human-readable `name` of an
// in-use module resource by querying the underlying domain table. The
// `module_resources` ledger only stores the canonical id (e.g.
// `twitch_platform:trigger:twitch.channel.cheer`) — that's the stable
// identity but it's not what the UI should show users. Falls back to
// the canonical id when no underlying row can be resolved (legacy
// rows, cross-module references, or resource types we don't yet
// resolve here).
//
// `moduleIDSegment` is the first segment of the composite moduleKey
// (the bare manifest id, e.g. `twitch_platform`). `module.Functions`
// is the preloaded function slice from GetByID.
//
// Workflows and commands are not yet resolved — they fall back to the
// canonical id. Adding them requires a workflow lookup by
// (created_by_ref, manifest_id) and a command lookup by id.
func (s *moduleService) resolveResourceDisplayName(ctx context.Context,
	module *models.Module,
	moduleIDSegment string,
	r *models.ModuleResource,
) string {
	switch r.ResourceType {
	case "trigger":
		if t, err := s.repo.GetTriggerByModuleAndManifestID(ctx, moduleIDSegment, r.ManifestID); err == nil && t != nil && t.Name != "" {
			return t.Name
		}
	case "action":
		if a, err := s.repo.GetActionByModuleAndManifestID(ctx, moduleIDSegment, r.ManifestID); err == nil && a != nil && a.Name != "" {
			return a.Name
		}
	case "function":
		for _, f := range module.Functions {
			if f.ManifestID == r.ManifestID && f.Name != "" {
				return f.Name
			}
		}
	}
	return r.ResourceName
}

// CheckModuleResourceUsage returns every resource owned by the given module
// that is referenced by a resource outside the module. Intra-module edges are
// ignored so a module can safely delete itself along with its own workflows
// and commands that happen to reference its own actions/functions/triggers.
func (s *moduleService) CheckModuleResourceUsage(ctx context.Context, req *client.CheckModuleResourceUsageRequest) (*client.CheckModuleResourceUsageResponse, error) {
	moduleID, err := uuid.Parse(req.ModuleId)
	if err != nil {
		return nil, fmt.Errorf("invalid module_id: %w", err)
	}

	module, err := s.repo.GetByID(ctx, moduleID)
	if err != nil {
		return nil, fmt.Errorf("load module: %w", err)
	}

	resources, err := s.repo.ListModuleResources(ctx, moduleID, "")
	if err != nil {
		return nil, fmt.Errorf("list module resources: %w", err)
	}

	// Build a lookup from (target_type, target_name) -> module_resource so we
	// can attribute each reference back to the exact row it points at.
	type key struct{ t, n string }
	resourceByKey := make(map[key]*models.ModuleResource, len(resources))
	types := make(map[string]struct{})
	names := make(map[string]struct{})
	for _, r := range resources {
		resourceByKey[key{r.ResourceType, r.ResourceName}] = r
		types[r.ResourceType] = struct{}{}
		names[r.ResourceName] = struct{}{}
	}

	typeList := make([]string, 0, len(types))
	for t := range types {
		typeList = append(typeList, t)
	}
	nameList := make([]string, 0, len(names))
	for n := range names {
		nameList = append(nameList, n)
	}

	usageByResource := make(map[uuid.UUID]*client.ResourceUsage)
	if s.refRepo != nil && len(resources) > 0 {
		refs, err := s.refRepo.FindExternalReferencesToModule(ctx, moduleIDFromCreatedByRef(module.ModuleKey), typeList, nameList)
		if err != nil {
			return nil, fmt.Errorf("find external references: %w", err)
		}

		// Bare manifest id segment (e.g. "twitch_platform" from
		// "twitch_platform:1.0.0:abc1234") used to look up triggers /
		// actions for display-name resolution. ManifestID + this segment
		// is the (created_by_ref-prefix, manifest_id) tuple that
		// uniquely identifies a module resource row.
		moduleIDSegment := moduleIDFromCreatedByRef(module.ModuleKey)

		for _, ref := range refs {
			res, ok := resourceByKey[key{ref.TargetType, ref.TargetName}]
			if !ok {
				continue
			}
			usage, ok := usageByResource[res.ID]
			if !ok {
				usage = &client.ResourceUsage{
					ResourceId:          res.ID.String(),
					ResourceType:        res.ResourceType,
					ResourceName:        res.ResourceName,
					ResourceDisplayName: s.resolveResourceDisplayName(ctx, module, moduleIDSegment, res),
				}
				usageByResource[res.ID] = usage
			}
			usage.UsedBy = append(usage.UsedBy, &client.UsageRef{
				SourceType: ref.SourceType,
				SourceId:   ref.SourceID.String(),
				SourceName: ref.SourceName,
				Context:    ref.Context,
			})
		}
	}

	inUse := make([]*client.ResourceUsage, 0, len(usageByResource))
	for _, u := range usageByResource {
		inUse = append(inUse, u)
	}

	return &client.CheckModuleResourceUsageResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: fmt.Sprintf("Found %d in-use resource(s)", len(inUse)),
		},
		InUse: inUse,
	}, nil
}

// CompleteModuleDelete mirrors CompleteModuleInstall: it publishes a NATS
// event so the API layer can forward the result to the UI via webhook. The
// actual deletion work happens in barkloader; this RPC only records the
// outcome.
func (s *moduleService) CompleteModuleDelete(ctx context.Context, req *client.CompleteModuleDeleteRequest) (*client.ResponseStatus, error) {
	operation := "deleted"
	if req.Status == "failed" {
		operation = "delete_failed"
	}

	var clientID, moduleKey string
	if req.RequestContext != nil {
		clientID = req.RequestContext.ClientId
		moduleKey = req.RequestContext.ModuleKey
	}

	// The module row is already gone by the time delete completes, so the
	// version-free id comes from the composite key's leading segment.
	modulePrefix := moduleIDFromCreatedByRef(moduleKey)

	inUsePayload := make([]map[string]interface{}, 0, len(req.InUseResources))
	for _, r := range req.InUseResources {
		usedBy := make([]map[string]string, 0, len(r.UsedBy))
		for _, u := range r.UsedBy {
			usedBy = append(usedBy, map[string]string{
				"source_type": u.SourceType,
				"source_id":   u.SourceId,
				"source_name": u.SourceName,
				"context":     u.Context,
			})
		}
		inUsePayload = append(inUsePayload, map[string]interface{}{
			"resource_id":           r.ResourceId,
			"resource_type":         r.ResourceType,
			"resource_name":         r.ResourceName,
			"resource_display_name": r.ResourceDisplayName,
			"used_by":               usedBy,
		})
	}

	if s.publisher != nil {
		s.publisher.Publish(ctx, workers.PublishOptions{
			Context:    ctx,
			ClientID:   clientID,
			EntityType: "module",
			EntityID:   req.ModuleId,
			Operation:  operation,
			Data: map[string]interface{}{
				"module_id":        req.ModuleId,
				"module_prefix":    modulePrefix,
				"module_name":      req.ModuleName,
				"module_key":       moduleKey,
				"status":           req.Status,
				"error":            req.Error,
				"in_use_resources": inUsePayload,
			},
			AutoAcknowledge: true,
		})
	}

	return &client.ResponseStatus{
		Code:    client.ResponseStatus_OK,
		Message: fmt.Sprintf("Module delete %s notification sent", operation),
	}, nil
}

func moduleResourceToProto(r *models.ModuleResource) *client.ModuleResource {
	resourceID := ""
	if r.ResourceID != nil {
		resourceID = r.ResourceID.String()
	}

	return &client.ModuleResource{
		Id:              r.ID.String(),
		ModuleId:        r.ModuleID.String(),
		ResourceType:    r.ResourceType,
		ResourceId:      resourceID,
		ManifestId:      r.ManifestID,
		ResourceName:    r.ResourceName,
		OriginalVersion: r.OriginalVersion,
		CurrentVersion:  r.CurrentVersion,
		InstalledAt:     timestamppb.New(r.InstalledAt),
		UpdatedAt:       timestamppb.New(r.UpdatedAt),
	}
}

// ---------------------------------------------------------------------
// Widget RPCs.
//
// Module-extension surface for placeable visual components (widgets).
// Mirrors the asset surface shape: idempotent upsert keyed on
// (created_by_type, created_by_ref, manifest_id), outbox events on
// `module.widget.{registered,deregistered}` so downstream consumers
// (Convex editor, etc.) can react.
// ---------------------------------------------------------------------

func (s *moduleService) RegisterWidgets(ctx context.Context, req *client.RegisterWidgetsRequest) (*client.ListWidgetsResponse, error) {
	createdByType := "MODULE"
	createdByRef := moduleRegistrationRef(req.ModuleId, req.ModuleKey)
	if req.CreatedByType != "" && req.CreatedByRef != "" {
		createdByType = req.CreatedByType
		createdByRef = req.CreatedByRef
	}
	saved := make([]*models.Widget, 0, len(req.Widgets))
	for _, in := range req.Widgets {
		alertTypesJSON, err := json.Marshal(in.AlertTypes)
		if err != nil {
			return nil, fmt.Errorf("marshal alert_types for widget %q: %w", in.Name, err)
		}
		if len(in.Surfaces) == 0 {
			return nil, fmt.Errorf("widget %q declares no surfaces", in.Name)
		}
		surfacesJSON, err := json.Marshal(in.Surfaces)
		if err != nil {
			return nil, fmt.Errorf("marshal surfaces for widget %q: %w", in.Name, err)
		}
		taxonomyJSON, err := json.Marshal(in.Taxonomy)
		if err != nil {
			return nil, fmt.Errorf("marshal taxonomy for widget %q: %w", in.Name, err)
		}
		behaviorKindsJSON, err := json.Marshal(behaviorKindsOfInput(in.BehaviorKinds))
		if err != nil {
			return nil, fmt.Errorf("marshal behavior kinds for widget %q: %w", in.Name, err)
		}
		w := &models.Widget{
			Name:           in.Name,
			Description:    in.Description,
			Directory:      in.Directory,
			Entry:          in.Entry,
			AlertTypes:     string(alertTypesJSON),
			SettingsSchema: in.SettingsSchema,
			Surfaces:       string(surfacesJSON),
			HostsSurface:   in.HostsSurface,
			Taxonomy:       string(taxonomyJSON),
			BehaviorKinds:  string(behaviorKindsJSON),
			CreatedByType:  createdByType,
			CreatedByRef:   createdByRef,
			ManifestID:     in.ManifestId,
		}
		if err := s.repo.UpsertWidget(ctx, w); err != nil {
			return nil, fmt.Errorf("upsert widget %q: %w", in.Name, err)
		}
		saved = append(saved, w)
	}

	if s.publisher != nil {
		s.publisher.Publish(ctx, workers.PublishOptions{
			Context:         ctx,
			EntityType:      "module.widget",
			Operation:       "registered",
			Data:            buildWidgetRegisteredData(createdByRef, req.ModuleKey, req.ModuleName, req.Version, saved),
			AutoAcknowledge: true,
		})
	}

	protoWidgets := make([]*client.Widget, len(saved))
	for i, w := range saved {
		protoWidgets[i] = widgetToProto(w)
	}
	return &client.ListWidgetsResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Widgets registered successfully",
		},
		Widgets: protoWidgets,
	}, nil
}

func (s *moduleService) ListWidgets(ctx context.Context, req *client.ListWidgetsRequest) (*client.ListWidgetsResponse, error) {
	widgets, err := s.repo.ListWidgets(ctx, req.CreatedByType, req.CreatedByRef)
	if err != nil {
		return nil, err
	}
	protoWidgets := make([]*client.Widget, len(widgets))
	for i, w := range widgets {
		protoWidgets[i] = widgetToProto(w)
	}
	return &client.ListWidgetsResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Widgets retrieved successfully",
		},
		Widgets: protoWidgets,
	}, nil
}

func (s *moduleService) GetWidgetByCanonicalId(ctx context.Context, req *client.GetByCanonicalIdRequest) (*client.WidgetResponse, error) {
	moduleID, kind, manifestID, err := parseCanonicalID(req.CanonicalId)
	if err != nil {
		return nil, twirp.InvalidArgumentError("canonical_id", err.Error())
	}
	if kind != "widget" {
		return nil, twirp.InvalidArgumentError("canonical_id", fmt.Sprintf("expected kind 'widget', got %q", kind))
	}
	w, err := s.repo.GetWidgetByModuleAndManifestID(ctx, moduleID, manifestID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, twirp.NotFoundError(fmt.Sprintf("no widget %q", req.CanonicalId))
		}
		return nil, err
	}
	return &client.WidgetResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Widget retrieved successfully",
		},
		Widget: widgetToProto(w),
	}, nil
}

func (s *moduleService) DeleteWidgetsByModuleId(ctx context.Context, req *client.DeleteByModuleIdRequest) (*client.ResponseStatus, error) {
	widgets, err := s.repo.ListWidgetsByModulePrefix(ctx, req.ModuleId, req.CreatedByType)
	if err != nil {
		return nil, err
	}
	deleted, err := s.repo.DeleteWidgetsByModulePrefix(ctx, req.ModuleId, req.CreatedByType)
	if err != nil {
		return nil, err
	}
	if s.publisher != nil && len(widgets) > 0 {
		s.publisher.Publish(ctx, workers.PublishOptions{
			Context:         ctx,
			EntityType:      "module.widget",
			Operation:       "deregistered",
			Data:            buildWidgetDeregisteredData(req.ModuleId, req.ModuleKey, widgets),
			AutoAcknowledge: true,
		})
	}
	return &client.ResponseStatus{
		Code:    client.ResponseStatus_OK,
		Message: fmt.Sprintf("Deleted %d widgets for %q", deleted, req.ModuleId),
	}, nil
}

func (s *moduleService) RegisterBackgroundTasks(ctx context.Context, req *client.RegisterBackgroundTasksRequest) (*client.ListBackgroundTasksResponse, error) {
	createdByType := "MODULE"
	createdByRef := moduleRegistrationRef(req.ModuleId, req.ModuleKey)
	saved := make([]*models.BackgroundTask, 0, len(req.Tasks))
	for _, in := range req.Tasks {
		t := &models.BackgroundTask{
			Name:          in.Name,
			Description:   in.Description,
			Function:      in.Function,
			Schedule:      in.Schedule,
			CreatedByType: createdByType,
			CreatedByRef:  createdByRef,
			ManifestID:    in.ManifestId,
		}
		if err := s.repo.UpsertBackgroundTask(ctx, t); err != nil {
			return nil, fmt.Errorf("upsert background_task %q: %w", in.ManifestId, err)
		}
		saved = append(saved, t)
	}

	if s.publisher != nil {
		s.publisher.Publish(ctx, workers.PublishOptions{
			Context:         ctx,
			EntityType:      "module.background_task",
			Operation:       "registered",
			Data:            buildBackgroundTaskRegisteredData(createdByRef, req.ModuleKey, req.ModuleName, req.Version, saved),
			AutoAcknowledge: true,
		})
	}

	protoTasks := make([]*client.BackgroundTask, len(saved))
	for i, t := range saved {
		protoTasks[i] = backgroundTaskToProto(t)
	}
	return &client.ListBackgroundTasksResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Background tasks registered successfully",
		},
		Tasks: protoTasks,
	}, nil
}

func (s *moduleService) ListBackgroundTasks(ctx context.Context, req *client.ListBackgroundTasksRequest) (*client.ListBackgroundTasksResponse, error) {
	tasks, err := s.repo.ListBackgroundTasks(ctx, req.CreatedByType, req.CreatedByRef)
	if err != nil {
		return nil, fmt.Errorf("list background_tasks: %w", err)
	}
	protoTasks := make([]*client.BackgroundTask, len(tasks))
	for i, t := range tasks {
		protoTasks[i] = backgroundTaskToProto(t)
	}
	return &client.ListBackgroundTasksResponse{
		Status: &client.ResponseStatus{Code: client.ResponseStatus_OK},
		Tasks:  protoTasks,
	}, nil
}

func (s *moduleService) DeleteBackgroundTasksByModuleId(ctx context.Context, req *client.DeleteByModuleIdRequest) (*client.ResponseStatus, error) {
	tasks, err := s.repo.ListBackgroundTasksByModulePrefix(ctx, req.ModuleId, req.CreatedByType)
	if err != nil {
		return nil, fmt.Errorf("list background_tasks for delete: %w", err)
	}
	deleted, err := s.repo.DeleteBackgroundTasksByModulePrefix(ctx, req.ModuleId, req.CreatedByType)
	if err != nil {
		return nil, fmt.Errorf("delete background_tasks: %w", err)
	}
	if s.publisher != nil {
		s.publisher.Publish(ctx, workers.PublishOptions{
			Context:         ctx,
			EntityType:      "module.background_task",
			Operation:       "deregistered",
			Data:            buildBackgroundTaskDeregisteredData(req.ModuleId, req.ModuleKey, tasks),
			AutoAcknowledge: true,
		})
	}
	return &client.ResponseStatus{
		Code:    client.ResponseStatus_OK,
		Message: fmt.Sprintf("Deleted %d background tasks for %q", deleted, req.ModuleId),
	}, nil
}

func backgroundTaskToProto(t *models.BackgroundTask) *client.BackgroundTask {
	return &client.BackgroundTask{
		Id:            t.ID.String(),
		ModuleId:      moduleIDFromCreatedByRef(t.CreatedByRef),
		ManifestId:    t.ManifestID,
		Name:          t.Name,
		Description:   t.Description,
		Function:      t.Function,
		Schedule:      t.Schedule,
		CreatedByType: t.CreatedByType,
		CreatedByRef:  t.CreatedByRef,
	}
}

func widgetToProto(w *models.Widget) *client.Widget {
	var alertTypes []string
	if w.AlertTypes != "" {
		json.Unmarshal([]byte(w.AlertTypes), &alertTypes)
	}
	if alertTypes == nil {
		alertTypes = []string{}
	}
	return &client.Widget{
		Id:             w.ID.String(),
		ModuleId:       moduleIDFromCreatedByRef(w.CreatedByRef),
		ManifestId:     w.ManifestID,
		Name:           w.Name,
		Description:    w.Description,
		Directory:      w.Directory,
		Entry:          w.Entry,
		AlertTypes:     alertTypes,
		SettingsSchema: w.SettingsSchema,
		Surfaces:       widgetSurfaces(w),
		HostsSurface:   w.HostsSurface,
		Taxonomy:       widgetTaxonomy(w),
		BehaviorKinds:  widgetBehaviorKinds(w).proto(),
		CreatedByType:  w.CreatedByType,
		CreatedByRef:   w.CreatedByRef,
	}
}

// widgetSurfaces decodes a widget row's stored surface list.
func widgetSurfaces(w *models.Widget) []string {
	var surfaces []string
	if w.Surfaces != "" {
		json.Unmarshal([]byte(w.Surfaces), &surfaces)
	}
	if surfaces == nil {
		surfaces = []string{}
	}
	return surfaces
}

// widgetTaxonomy decodes a widget row's stored classification terms.
func widgetTaxonomy(w *models.Widget) []string {
	var taxonomy []string
	if w.Taxonomy != "" {
		json.Unmarshal([]byte(w.Taxonomy), &taxonomy)
	}
	if taxonomy == nil {
		taxonomy = []string{}
	}
	return taxonomy
}

// behaviorKinds is the kinds a widget declares it plays itself, as the
// widgets.behavior_kinds column and the widget outbox payloads carry them.
// Both lists are always present, empty when the widget declares none.
type behaviorKinds struct {
	Transitions []behaviorKind `json:"transitions"`
	Effects     []behaviorKind `json:"effects"`
}

type behaviorKind struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// behaviorKindsOfInput copies a registration's declared kinds. Barkloader
// validated them against the manifest rules, so they are stored as given; a
// widget that sent none declares none.
func behaviorKindsOfInput(in *client.WidgetBehaviorKinds) behaviorKinds {
	kinds := behaviorKinds{Transitions: []behaviorKind{}, Effects: []behaviorKind{}}
	if in == nil {
		return kinds
	}
	for _, k := range in.Transitions {
		kinds.Transitions = append(kinds.Transitions, behaviorKind{ID: k.Id, Label: k.Label})
	}
	for _, k := range in.Effects {
		kinds.Effects = append(kinds.Effects, behaviorKind{ID: k.Id, Label: k.Label})
	}
	return kinds
}

// widgetBehaviorKinds decodes a widget row's declared kinds.
func widgetBehaviorKinds(w *models.Widget) behaviorKinds {
	var kinds behaviorKinds
	if w.BehaviorKinds != "" {
		json.Unmarshal([]byte(w.BehaviorKinds), &kinds)
	}
	if kinds.Transitions == nil {
		kinds.Transitions = []behaviorKind{}
	}
	if kinds.Effects == nil {
		kinds.Effects = []behaviorKind{}
	}
	return kinds
}

func (kinds behaviorKinds) proto() *client.WidgetBehaviorKinds {
	convert := func(list []behaviorKind) []*client.WidgetBehaviorKind {
		out := make([]*client.WidgetBehaviorKind, 0, len(list))
		for _, k := range list {
			out = append(out, &client.WidgetBehaviorKind{Id: k.ID, Label: k.Label})
		}
		return out
	}
	return &client.WidgetBehaviorKinds{Transitions: convert(kinds.Transitions), Effects: convert(kinds.Effects)}
}

// ---------------------------------------------------------------------
// Asset RPCs.
//
// Module-extension surface for static media (images / audio / video /
// fonts / data). Mirrors the action surface shape: idempotent upsert
// keyed on (created_by_type, created_by_ref, manifest_id), outbox
// events on `module.asset.{registered,deregistered}` so downstream
// consumers (Convex editor, etc.) can react.
// ---------------------------------------------------------------------

func (s *moduleService) RegisterAssets(ctx context.Context, req *client.RegisterAssetsRequest) (*client.ListAssetsResponse, error) {
	createdByType := "MODULE"
	createdByRef := moduleRegistrationRef(req.ModuleId, req.ModuleKey)
	if req.CreatedByType != "" && req.CreatedByRef != "" {
		createdByType = req.CreatedByType
		createdByRef = req.CreatedByRef
	}
	saved := make([]*models.Asset, 0, len(req.Assets))
	for _, in := range req.Assets {
		a := &models.Asset{
			Name:          in.Name,
			Description:   in.Description,
			ManifestPath:  in.ManifestPath,
			RepositoryKey: in.RepositoryKey,
			Kind:          in.Kind,
			ContentType:   in.ContentType,
			CreatedByType: createdByType,
			CreatedByRef:  createdByRef,
			ManifestID:    in.ManifestId,
		}
		if err := s.repo.UpsertAsset(ctx, a); err != nil {
			return nil, fmt.Errorf("upsert asset %q: %w", in.Name, err)
		}
		saved = append(saved, a)
	}

	if s.publisher != nil {
		s.publisher.Publish(ctx, workers.PublishOptions{
			Context:         ctx,
			EntityType:      "module.asset",
			Operation:       "registered",
			Data:            buildAssetRegisteredData(createdByRef, req.ModuleKey, req.ModuleName, req.Version, saved),
			AutoAcknowledge: true,
		})
	}

	protoAssets := make([]*client.Asset, len(saved))
	for i, a := range saved {
		protoAssets[i] = assetToProto(a)
	}
	return &client.ListAssetsResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Assets registered successfully",
		},
		Assets: protoAssets,
	}, nil
}

func (s *moduleService) ListAssets(ctx context.Context, req *client.ListAssetsRequest) (*client.ListAssetsResponse, error) {
	assets, err := s.repo.ListAssets(ctx, req.CreatedByType, req.CreatedByRef)
	if err != nil {
		return nil, err
	}
	protoAssets := make([]*client.Asset, len(assets))
	for i, a := range assets {
		protoAssets[i] = assetToProto(a)
	}
	return &client.ListAssetsResponse{
		Status: &client.ResponseStatus{
			Code:    client.ResponseStatus_OK,
			Message: "Assets retrieved successfully",
		},
		Assets: protoAssets,
	}, nil
}

func (s *moduleService) DeleteAssetsByModuleId(ctx context.Context, req *client.DeleteByModuleIdRequest) (*client.ResponseStatus, error) {
	// Capture rows for the deregistration event before deletion —
	// mirrors DeleteActionsByModuleId.
	assets, err := s.repo.ListAssetsByModulePrefix(ctx, req.ModuleId, req.CreatedByType)
	if err != nil {
		return nil, err
	}
	deleted, err := s.repo.DeleteAssetsByModulePrefix(ctx, req.ModuleId, req.CreatedByType)
	if err != nil {
		return nil, err
	}
	if s.publisher != nil && len(assets) > 0 {
		s.publisher.Publish(ctx, workers.PublishOptions{
			Context:         ctx,
			EntityType:      "module.asset",
			Operation:       "deregistered",
			Data:            buildAssetDeregisteredData(req.ModuleId, req.ModuleKey, assets),
			AutoAcknowledge: true,
		})
	}
	return &client.ResponseStatus{
		Code:    client.ResponseStatus_OK,
		Message: fmt.Sprintf("Deleted %d assets for %q", deleted, req.ModuleId),
	}, nil
}

func assetToProto(a *models.Asset) *client.Asset {
	return &client.Asset{
		Id:            a.ID.String(),
		ModuleId:      moduleIDFromCreatedByRef(a.CreatedByRef),
		ManifestId:    a.ManifestID,
		Name:          a.Name,
		Description:   a.Description,
		ManifestPath:  a.ManifestPath,
		RepositoryKey: a.RepositoryKey,
		Kind:          a.Kind,
		ContentType:   a.ContentType,
		CreatedByType: a.CreatedByType,
		CreatedByRef:  a.CreatedByRef,
	}
}
