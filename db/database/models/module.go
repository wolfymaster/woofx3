package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Module struct {
	ID        uuid.UUID `gorm:"type:uuid;default:uuid_generate_v4();primaryKey"`
	ModuleKey string    `gorm:"column:module_key;type:text;not null;uniqueIndex"`
	// Manifest-local module id (e.g. twitch_platform). Canonical ids and
	// sandbox registry keys use this, not Name.
	ModuleID      string           `gorm:"column:module_id;type:text;not null;default:''"`
	Name          string           `gorm:"column:name;type:text;not null;uniqueIndex"`
	Version       string           `gorm:"column:version;type:text;not null"`
	Manifest      string           `gorm:"column:manifest;type:text"`
	State         string           `gorm:"column:state;type:text;default:'active';not null"`
	ArchiveKey    string           `gorm:"column:archive_key;type:text"`
	CreatedByType string           `gorm:"column:created_by_type;type:text;not null;default:'USER'"`
	CreatedByRef  string           `gorm:"column:created_by_ref;type:text;not null;default:''"`
	InstalledAt   time.Time        `gorm:"column:installed_at;default:CURRENT_TIMESTAMP;not null"`
	UpdatedAt     time.Time        `gorm:"column:updated_at;default:CURRENT_TIMESTAMP;not null"`
	Functions     []ModuleFunction `gorm:"foreignKey:ModuleID;references:ID"`

	// The marketplace listing the module was installed from and that
	// listing's edition. Nil for any other install. Recorded because the
	// module key's first segment is the manifest id, which every edition of
	// a listing shares.
	MarketplaceListingID *string `gorm:"column:marketplace_listing_id;type:text"`
	MarketplaceEdition   *int32  `gorm:"column:marketplace_edition;type:integer"`

	// The resource (an uploaded module archive) the module was installed
	// from. Nil for any other install. At most one of this and
	// MarketplaceListingID is set. While it is set the resource cannot be
	// deleted (see ResourceRepository.DeleteSubtree).
	UploadResourceID *string `gorm:"column:upload_resource_id;type:text"`

	// The license key the marketplace listing was downloaded with, sealed
	// with the engine's secrets key (secrets.Box). Nil for any other install
	// and for one made without a key. Only set with MarketplaceListingID.
	MarketplaceLicenseKeySealed *string `gorm:"column:marketplace_license_key_sealed;type:text"`

	// The event namespace the module's manifest claims, "" for none. Unique
	// among non-empty values (a partial index, migration 0086).
	EventNamespace string `gorm:"column:event_namespace;type:text;not null;default:''"`
}

// ModuleStateRemoved is the State of a module that was uninstalled while the
// streamer kept what they made with it. The row stays only to hold its
// resource instances until the module is installed again, and reads as absent
// everywhere else.
const ModuleStateRemoved = "removed"

func (Module) TableName() string { return "modules" }

func (m *Module) BeforeUpdate(tx *gorm.DB) error {
	m.UpdatedAt = time.Now()
	return nil
}

func (m *Module) Create(db *gorm.DB) error {
	return db.Create(m).Error
}

func (m *Module) Update(db *gorm.DB) error {
	return db.Save(m).Error
}

func (m *Module) Delete(db *gorm.DB) error {
	return db.Delete(m).Error
}

func GetModuleByID(db *gorm.DB, id uuid.UUID) (*Module, error) {
	var mod Module
	err := db.Preload("Functions").First(&mod, "id = ?", id).Error
	return &mod, err
}

func GetModuleByName(db *gorm.DB, name string) (*Module, error) {
	var mod Module
	err := db.Preload("Functions").Where("module_id = ? OR name = ?", name, name).First(&mod).Error
	return &mod, err
}

func GetModulesByState(db *gorm.DB, state string) ([]*Module, error) {
	var modules []*Module
	err := db.Preload("Functions").Where("state = ?", state).Find(&modules).Error
	return modules, err
}

func GetAllModules(db *gorm.DB) ([]*Module, error) {
	var modules []*Module
	err := db.Preload("Functions").Find(&modules).Error
	return modules, err
}

type ModuleFunction struct {
	ID       uuid.UUID `gorm:"type:uuid;default:uuid_generate_v4();primaryKey"`
	ModuleID uuid.UUID `gorm:"column:module_id;type:uuid;not null;index"`
	// Stable manifest-local function id (e.g. "play_alert"). Forms the
	// canonical id `{moduleId}:function:{manifest_id}`. Used by every
	// reference and lookup; symmetric with `triggers.manifest_id` and
	// `actions.manifest_id`.
	ManifestID string `gorm:"column:manifest_id;type:text;not null;default:''"`
	// Display name for UI presentation; never used as an identifier.
	Name       string `gorm:"column:name;type:text;not null;default:''"`
	FileName   string `gorm:"column:file_name;type:text;not null"`
	FileKey    string `gorm:"column:file_key;type:text;not null"`
	EntryPoint string `gorm:"column:entry_point;type:text;default:'main'"`
	Runtime    string `gorm:"column:runtime;type:text;not null"`
	// ArchivedAt is set when a module upgrade drops this function from
	// the manifest. Archived rows stay resolvable (existing workflow
	// steps that invoke this function by canonical id keep working) but
	// are excluded from catalog listings. Nil means active.
	ArchivedAt *time.Time `gorm:"column:archived_at"`
}

func (ModuleFunction) TableName() string { return "functions" }

// Offer is how the UI offers a trigger or action, as its module's manifest
// wrote it; see module_offer.proto. The table refuses a row with more
// than one of Category, ResourceKind and Internal set.
type Offer struct {
	Category       string `gorm:"column:category;type:text;not null;default:''"`
	ResourceKind   string `gorm:"column:resource_kind;type:text;not null;default:''"`
	Internal       bool   `gorm:"column:internal;not null;default:false"`
	Lookup         bool   `gorm:"column:lookup;not null;default:false"`
	AlsoOutsideApp bool   `gorm:"column:also_outside_app;not null;default:false"`
	Icon           string `gorm:"column:icon;type:text;not null;default:''"`
	Label          string `gorm:"column:label;type:text;not null;default:''"`
}

type Trigger struct {
	ID uuid.UUID `gorm:"type:uuid;default:uuid_generate_v4();primaryKey"`
	// Taxonomy is a JSON-encoded string array of open, dotted hierarchical
	// classification terms (e.g. `["platform.twitch.chat"]`). Marshaled /
	// unmarshaled at the proto boundary, mirroring Widget.AlertTypes.
	Taxonomy     string `gorm:"column:taxonomy;type:jsonb;not null;default:'[]'"`
	Name         string `gorm:"column:name;type:text;not null"`
	Description  string `gorm:"column:description;type:text;not null"`
	Event        string `gorm:"column:event;type:text;not null"`
	ConfigSchema string `gorm:"column:config_schema;type:jsonb;not null;default:'[]'"`
	// Emits is a JSON-encoded DataShape naming what `trigger.data` carries
	// when this trigger fires. Nothing validates a payload against it — see
	// module_trigger.proto Trigger.emits for why it is not called a schema
	// and why it is separate from ConfigSchema.
	Emits string `gorm:"column:emits;type:jsonb;not null;default:'{}'"`
	// Sentence is the module author's one-line English template for a
	// configured instance of this trigger, e.g. "{reward} is redeemed", where
	// each `{fieldId}` names a field in ConfigSchema. Empty means the author
	// declared none. See module_trigger.proto Trigger.sentence.
	Sentence      string `gorm:"column:sentence;type:text;not null;default:''"`
	Offer         Offer  `gorm:"embedded"`
	AllowVariants bool   `gorm:"column:allow_variants;default:false"`
	CreatedByType string `gorm:"column:created_by_type;type:text;not null;default:'MODULE'"`
	CreatedByRef  string `gorm:"column:created_by_ref;type:text;not null;default:''"`
	ManifestID    string `gorm:"column:manifest_id;type:text;not null;default:''"`
	// Transport is the manifest trigger `type`: "eventbus" for a trigger the
	// bus fires, "webhook" for one fired by inbound HTTP through Handler.
	Transport string `gorm:"column:transport;type:text;not null;default:'eventbus'"`
	// Handler is the canonical id of a webhook trigger's handler function.
	// Empty for every other transport.
	Handler string `gorm:"column:handler;type:text;not null;default:''"`
	// ArchivedAt is set when a module upgrade drops this trigger from
	// the manifest. Archived rows stay resolvable by canonical id
	// (existing workflows keep working) but are excluded from catalog
	// listings. Nil means active.
	ArchivedAt *time.Time `gorm:"column:archived_at"`
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

func (Trigger) TableName() string { return "triggers" }

type Action struct {
	ID            uuid.UUID `gorm:"type:uuid;default:uuid_generate_v4();primaryKey"`
	Name          string    `gorm:"column:name;type:text;not null"`
	Description   string    `gorm:"column:description;type:text;not null"`
	Call          string    `gorm:"column:call;type:text;not null"`
	ParamsSchema  string    `gorm:"column:params_schema;type:jsonb;not null;default:'{}'"`
	CreatedByType string    `gorm:"column:created_by_type;type:text;not null;default:'MODULE'"`
	CreatedByRef  string    `gorm:"column:created_by_ref;type:text;not null;default:''"`
	ManifestID    string    `gorm:"column:manifest_id;type:text;not null;default:''"`
	// Type names the engine action handler this action dispatches to
	// (`function`, `alert`, `print`, …). For function-type actions
	// `Call` holds the canonical function id; for non-function
	// built-ins (e.g. `alert`) `Call` is empty and `Type` IS the
	// dispatch.
	Type string `gorm:"column:type;type:text;not null;default:'function'"`
	// Taxonomy is a JSON-encoded string array of open, dotted hierarchical
	// classification terms. See Trigger.Taxonomy.
	Taxonomy string `gorm:"column:taxonomy;type:jsonb;not null;default:'[]'"`
	// Returns is a JSON-encoded DataShape naming what this action's function
	// hands back. Replaces the ConfigField-shaped output_schema — see
	// module_action.proto Action.returns.
	Returns string `gorm:"column:returns;type:jsonb;not null;default:'{}'"`
	// Sentence is the module author's one-line English template for a
	// configured step that runs this action, e.g. "Add {amount} to {counter}",
	// where each `{fieldId}` names a field in ParamsSchema. Empty means the
	// author declared none. See module_action.proto Action.sentence.
	Sentence string `gorm:"column:sentence;type:text;not null;default:''"`
	Offer    Offer  `gorm:"embedded"`
	// ArchivedAt is set when a module upgrade drops this action from the
	// manifest. Archived rows stay resolvable by canonical id (existing
	// workflows keep working) but are excluded from catalog listings.
	// Nil means active.
	ArchivedAt *time.Time `gorm:"column:archived_at"`
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

func (Action) TableName() string { return "actions" }

// Asset is the engine's record of a static media file bundled with a
// module. Mirrors `Trigger` and `Action` in shape — decoupled from
// `modules` (no FK), idempotent registration via
// `(created_by_type, created_by_ref, manifest_id)`.
//
// `RepositoryKey` is the path the engine wrote the bytes to in its
// configured repository (file / S3 / future Convex storage). The URL
// the editor / overlay actually fetches from comes from the
// deployer's URL pipeline — the engine doesn't carry one on the row.
type Asset struct {
	ID            uuid.UUID `gorm:"type:uuid;default:uuid_generate_v4();primaryKey"`
	Name          string    `gorm:"column:name;type:text;not null"`
	Description   string    `gorm:"column:description;type:text;not null;default:''"`
	ManifestPath  string    `gorm:"column:manifest_path;type:text;not null"`
	RepositoryKey string    `gorm:"column:repository_key;type:text;not null"`
	Kind          string    `gorm:"column:kind;type:text;not null;default:''"`
	ContentType   string    `gorm:"column:content_type;type:text;not null;default:''"`
	CreatedByType string    `gorm:"column:created_by_type;type:text;not null;default:'MODULE'"`
	CreatedByRef  string    `gorm:"column:created_by_ref;type:text;not null;default:''"`
	ManifestID    string    `gorm:"column:manifest_id;type:text;not null;default:''"`
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (Asset) TableName() string { return "assets" }

// Widget is the engine's record of a visual component bundled with a
// module. Mirrors the module-extension surface pattern (Trigger, Action,
// Asset) in shape — decoupled from `modules` (no FK), idempotent
// registration via (created_by_type, created_by_ref, manifest_id).
//
// `AlertTypes` is a JSON-serialized string array of wire-format event
// type strings the widget renders (e.g. `["follow","raid"]`). Stored as
// JSONB, same pattern as triggers.config_schema and actions.params_schema.
//
// `SettingsSchema` is a serialized JSON document describing the widget's
// configuration surface (WidgetSettingDefinition[]). Engine treats it as
// opaque; the UI parses it.
//
// `Surfaces` is a JSON-serialized list of where the widget can be placed
// ("scene", "alert"); `HostsSurface` names the surface its placements host.
type Widget struct {
	ID          uuid.UUID `gorm:"type:uuid;default:uuid_generate_v4();primaryKey"`
	Name        string    `gorm:"column:name;type:text;not null"`
	Description string    `gorm:"column:description;type:text;not null;default:''"`
	Directory   string    `gorm:"column:directory;type:text;not null"`
	// Entry document path relative to the widget asset root; empty
	// means the frame assembler falls back to "index.html".
	Entry          string `gorm:"column:entry;type:text;not null;default:''"`
	AlertTypes     string `gorm:"column:alert_types;type:jsonb;not null;default:'[]'"`
	SettingsSchema string `gorm:"column:settings_schema;type:jsonb;not null;default:'[]'"`
	Surfaces       string `gorm:"column:surfaces;type:jsonb;not null;default:'[\"scene\"]'"`
	HostsSurface   string `gorm:"column:hosts_surface;type:text;not null;default:''"`
	// Taxonomy is a JSON-encoded string array of open, dotted hierarchical
	// classification terms. See Trigger.Taxonomy.
	Taxonomy string `gorm:"column:taxonomy;type:jsonb;not null;default:'[]'"`
	// BehaviorKinds is a JSON-encoded `{"transitions": [...], "effects":
	// [...]}` of `{"id", "label"}`: the kinds the widget plays on its own
	// content.
	BehaviorKinds string `gorm:"column:behavior_kinds;type:jsonb;not null;default:'{\"transitions\":[],\"effects\":[]}'"`
	CreatedByType string `gorm:"column:created_by_type;type:text;not null;default:'MODULE'"`
	CreatedByRef  string `gorm:"column:created_by_ref;type:text;not null;default:''"`
	ManifestID    string `gorm:"column:manifest_id;type:text;not null;default:''"`
	// ArchivedAt is set when a module upgrade drops this widget from the
	// manifest. Archived rows stay resolvable by canonical id (existing
	// workflows/scenes keep working) but are excluded from catalog
	// listings. Nil means active.
	ArchivedAt *time.Time `gorm:"column:archived_at"`
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

func (Widget) TableName() string { return "widgets" }

type ModuleResource struct {
	ID              uuid.UUID  `gorm:"type:uuid;default:uuid_generate_v4();primaryKey"`
	ModuleID        uuid.UUID  `gorm:"column:module_id;type:uuid;not null;index"`
	ResourceType    string     `gorm:"column:resource_type;type:text;not null"`
	ResourceID      *uuid.UUID `gorm:"column:resource_id;type:uuid"`
	ManifestID      string     `gorm:"column:manifest_id;type:text;not null"`
	ResourceName    string     `gorm:"column:resource_name;type:text;not null"`
	OriginalVersion string     `gorm:"column:original_version;type:text;not null"`
	CurrentVersion  string     `gorm:"column:current_version;type:text;not null"`
	InstalledAt     time.Time  `gorm:"column:installed_at;default:CURRENT_TIMESTAMP;not null"`
	UpdatedAt       time.Time  `gorm:"column:updated_at;default:CURRENT_TIMESTAMP;not null"`
}

func (ModuleResource) TableName() string { return "module_resources" }
