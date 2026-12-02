// Package eventrules answers every rule about an event from one place: what
// kind of event it is, whether it counts toward a metric, alerts, is logged,
// wakes an engine, how long it is kept, whether it is fresh, and who may
// publish or declare it.
//
// rules_gen.go is generated from shared/common/contracts/event-rules.json by
// shared/common/contracts/gen; run scripts/gen-contracts.sh after editing the
// rules. This file is the hand-written runtime. The TypeScript and Rust
// runtimes expose the same functions and pass the same vectors in
// shared/common/contracts/testdata/event-rules. A repository that keeps its
// own copy of this package generates it with `gen event-rules-go`, which
// copies this file with only its package clause changed. See
// docs/services/contracts.md.
package eventrules

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
)

var (
	// ErrMalformedEnvelope is a CloudEvent envelope Classify cannot read: no
	// type, or a time that is not an RFC 3339 timestamp.
	ErrMalformedEnvelope = errors.New("malformed event envelope")
	// ErrUnknownType is a trigger naming a type the catalog does not hold.
	ErrUnknownType = errors.New("unknown event type")
	// ErrPattern is a trigger that is a subscription pattern, not one type.
	ErrPattern = errors.New("event type is a pattern")
	// ErrDuplicateEntry is a kind entry for a type the catalog already holds.
	ErrDuplicateEntry = errors.New("duplicate kind entry")
	// ErrInvalidEntry is a kind entry with an empty or pattern type, or an
	// axis value the rules do not define.
	ErrInvalidEntry = errors.New("invalid kind entry")
	// ErrMalformedEmits is a trigger's emits that is not a data shape: not
	// JSON, or not an object with a fields list.
	ErrMalformedEmits = errors.New("malformed emits")
)

// maxSafeInteger is JavaScript's Number.MAX_SAFE_INTEGER. An amount above it
// is refused so all three runtimes read the same amounts.
const maxSafeInteger = 1<<53 - 1

// Envelope is the part of a CloudEvent Classify reads. Platform and Time are
// empty when the event names none.
type Envelope struct {
	Type     string `json:"type"`
	Source   string `json:"source"`
	Platform string `json:"platform"`
	Time     string `json:"time"`
	Origin   string `json:"origin"`
	// Simulated is true only on an event a dashboard or API simulation produced.
	Simulated bool           `json:"simulated"`
	Data      map[string]any `json:"data"`
}

// EnvelopeOrigin is who produced an event: the `origin` envelope extension.
// It is not Origin, which is who asserts a kind of event in the rules.
type EnvelopeOrigin string

const (
	EnvelopeOriginPlatform  EnvelopeOrigin = "platform"
	EnvelopeOriginModule    EnvelopeOrigin = "module"
	EnvelopeOriginEngine    EnvelopeOrigin = "engine"
	EnvelopeOriginDashboard EnvelopeOrigin = "dashboard"
	EnvelopeOriginWorkflow  EnvelopeOrigin = "workflow"
	EnvelopeOriginSchedule  EnvelopeOrigin = "schedule"
)

// Valid reports whether v is one of the EnvelopeOrigin values.
func (v EnvelopeOrigin) Valid() bool {
	switch v {
	case EnvelopeOriginPlatform, EnvelopeOriginModule, EnvelopeOriginEngine,
		EnvelopeOriginDashboard, EnvelopeOriginWorkflow, EnvelopeOriginSchedule:
		return true
	}
	return false
}

// Stamp is the provenance a consumer reads off an envelope: who produced the
// event and whether it was a simulation.
type Stamp struct {
	Origin    EnvelopeOrigin
	Simulated bool
}

// FromLegacy is the Stamp of env. An envelope that names an origin is read as
// stamped. One from an engine that does not stamp is inferred: a platform and
// a source that is not a simulation source is a platform event; a platform
// with a simulation source is a simulated dashboard event; anything else is
// the engine's own. Old engines only: it goes once every engine stamps.
func FromLegacy(env Envelope) (Stamp, error) {
	if env.Origin != "" {
		origin := EnvelopeOrigin(env.Origin)
		if !origin.Valid() {
			return Stamp{}, fmt.Errorf("%w: origin %q", ErrMalformedEnvelope, env.Origin)
		}
		return Stamp{Origin: origin, Simulated: env.Simulated}, nil
	}
	if env.Platform == "" {
		return Stamp{Origin: EnvelopeOriginEngine}, nil
	}
	if slices.Contains(simulatedSources(), env.Source) {
		return Stamp{Origin: EnvelopeOriginDashboard, Simulated: true}, nil
	}
	return Stamp{Origin: EnvelopeOriginPlatform}, nil
}

// Catalog holds the kind entries Classify looks types up in: the static ones
// from the rules and any added at run time, such as a module's own events.
type Catalog struct {
	entries map[string]KindEntry
}

// catalogKey is the spelling a catalog files a type under, so either spelling
// of a renamed type finds the same entry.
func catalogKey(eventType string) string {
	return BusName(eventType, CurrentBusNames)
}

// StaticCatalog is the catalog of the rules this package was generated from.
// The generator refuses duplicate entries, so it cannot fail.
func StaticCatalog() Catalog {
	entries := staticEntries()
	c := Catalog{entries: make(map[string]KindEntry, len(entries))}
	for _, e := range entries {
		c.entries[catalogKey(e.Type)] = e
	}
	return c
}

// With returns a catalog holding c's entries and entries. A type c already
// holds, or one listed twice, is ErrDuplicateEntry: a second answer for one
// type must stop whoever builds the catalog rather than shadow the first.
func (c Catalog) With(entries ...KindEntry) (Catalog, error) {
	next := Catalog{entries: make(map[string]KindEntry, len(c.entries)+len(entries))}
	for eventType, e := range c.entries {
		next.entries[eventType] = e
	}
	for _, e := range entries {
		if err := validateEntry(e); err != nil {
			return Catalog{}, err
		}
		key := catalogKey(e.Type)
		if _, ok := next.entries[key]; ok {
			return Catalog{}, fmt.Errorf("%w: %q", ErrDuplicateEntry, e.Type)
		}
		next.entries[key] = e
	}
	return next, nil
}

func validateEntry(e KindEntry) error {
	if e.Type == "" || IsPattern(e.Type) {
		return fmt.Errorf("%w: type %q must name one event type", ErrInvalidEntry, e.Type)
	}
	if !e.Domain.Valid() || !e.Kind.Valid() || !e.Audience.Valid() || !e.Unit.Valid() || !e.Origin.Valid() || !e.Retention.Valid() {
		return fmt.Errorf("%w: %q has an axis value the rules do not define", ErrInvalidEntry, e.Type)
	}
	if e.Lifecycle != "" && !e.Lifecycle.Valid() {
		return fmt.Errorf("%w: %q has lifecycle %q", ErrInvalidEntry, e.Type, e.Lifecycle)
	}
	return nil
}

// KindFromTrigger is the entry of the one type a trigger names.
func KindFromTrigger(c Catalog, trigger string) (KindEntry, error) {
	if IsPattern(trigger) {
		return KindEntry{}, fmt.Errorf("%w: %q", ErrPattern, trigger)
	}
	e, ok := c.entries[catalogKey(trigger)]
	if !ok {
		return KindEntry{}, fmt.Errorf("%w: %q", ErrUnknownType, trigger)
	}
	return e, nil
}

// Classify reads what the rules need to know about one event. An unknown
// type is not an error: its Facts have no Entry and every policy answers
// false for it, so a consumer never fails on an event it does not know.
// Whether the event is simulated is its FromLegacy stamp's answer.
func Classify(c Catalog, env Envelope) (Facts, error) {
	if env.Type == "" {
		return Facts{}, fmt.Errorf("%w: no type", ErrMalformedEnvelope)
	}
	stamp, err := FromLegacy(env)
	if err != nil {
		return Facts{}, err
	}
	f := Facts{Type: env.Type, Platform: env.Platform, Simulated: stamp.Simulated}
	if env.Time != "" {
		t, err := time.Parse(time.RFC3339Nano, env.Time)
		if err != nil {
			return Facts{}, fmt.Errorf("%w: time %q: %w", ErrMalformedEnvelope, env.Time, err)
		}
		f.Time = &t
	}
	e, ok := c.entries[catalogKey(env.Type)]
	if !ok {
		return f, nil
	}
	f.Entry = &e
	f.Exempt = e.MetricUnless != "" && valueAt(env.Data, e.MetricUnless) == true
	f.Actor = ActorAt(e.Actor, env.Data)
	if e.Amount != nil {
		f.Amount = quantity(valueAt(env.Data, e.Amount.Path))
	}
	return f, nil
}

// ActorAt is the actor paths names in data, or nil when it names none: the
// id is missing or empty, or anonymousWhen is true.
func ActorAt(paths *ActorPaths, data map[string]any) *Actor {
	if paths == nil {
		return nil
	}
	if paths.AnonymousWhen != "" && valueAt(data, paths.AnonymousWhen) == true {
		return nil
	}
	id, ok := text(valueAt(data, paths.ID))
	if !ok {
		return nil
	}
	actor := &Actor{ID: id}
	if paths.Login != "" {
		if login, ok := text(valueAt(data, paths.Login)); ok {
			actor.Login = login
		}
	}
	return actor
}

// valueAt is the value at a dotted path of the payload, or nil.
func valueAt(data map[string]any, path string) any {
	var value any = data
	for _, key := range strings.Split(path, ".") {
		object, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		value = object[key]
	}
	return value
}

func text(value any) (string, bool) {
	s, ok := value.(string)
	return s, ok && s != ""
}

// quantity is a non-negative whole number a payload carries, or nil.
func quantity(value any) *int64 {
	var n float64
	switch v := value.(type) {
	case float64:
		n = v
	case int:
		n = float64(v)
	case int64:
		n = float64(v)
	default:
		return nil
	}
	if n < 0 || n > maxSafeInteger || n != float64(int64(n)) {
		return nil
	}
	whole := int64(n)
	return &whole
}

// RetentionRule is how long the event log keeps an event. MaxAge is nil when
// its class keeps events forever.
type RetentionRule struct {
	Class  RetentionClass
	MaxAge *time.Duration
}

// Retention is the event's retention; an unknown type is kept as a log event.
func Retention(f Facts) RetentionRule {
	rule := RetentionRule{Class: RetentionClassLog}
	if f.Entry != nil {
		rule.Class = f.Entry.Retention
	}
	if maxAge, ok := retentionMaxAge(rule.Class); ok {
		rule.MaxAge = &maxAge
	}
	return rule
}

// IsFresh reports whether an event is recent enough to act on at now. Only
// events the freshness rule applies to are judged, and an event with no time
// cannot be. maxAge overrides the rules' default when not nil.
func IsFresh(f Facts, now time.Time, maxAge *time.Duration) bool {
	if f.Time == nil || !freshnessApplies(f) {
		return true
	}
	limit := freshnessDefaultMaxAge
	if maxAge != nil {
		limit = *maxAge
	}
	return now.Sub(*f.Time) <= limit
}

// IsPattern reports whether subject is a NATS subscription pattern: one of
// its tokens is a "*" or ">" wildcard.
func IsPattern(subject string) bool {
	for _, token := range strings.Split(subject, ".") {
		if token == "*" || token == ">" {
			return true
		}
	}
	return false
}

// ProxySubscriptions are the static types a platform proxy subscribes to on
// a sleeping engine's behalf, in catalog order.
func ProxySubscriptions() []string {
	return StaticTypes(ProxySubscription)
}

// StaticTypes are the static types policy answers true for, in catalog order,
// as it answers for an event of the type with no platform that is not
// simulated: the type lists consumers derive from a policy, such as the
// session total types.
func StaticTypes(policy func(Facts) bool) []string {
	var types []string
	for _, e := range staticEntries() {
		if policy(Facts{Entry: &e, Type: e.Type}) {
			types = append(types, e.Type)
		}
	}
	return types
}

// Provenance is where an installed module came from.
type Provenance string

const (
	// ProvenanceUser is a module a user uploaded or installed.
	ProvenanceUser Provenance = "user"
	// ProvenanceSystem is a module bundled with the engine.
	ProvenanceSystem Provenance = "system"
)

// RefusalCode says why a publish or a declaration is refused.
type RefusalCode string

const (
	// RefusalMalformed is a subject with a wildcard, whitespace or a control
	// character, which no subject can carry.
	RefusalMalformed RefusalCode = "malformed"
	// RefusalCommand is a subject the engine treats as a command.
	RefusalCommand RefusalCode = "command"
	// RefusalPlatformEvent is a platform event, which a creator fires through
	// a simulation instead.
	RefusalPlatformEvent RefusalCode = "platformEvent"
	// RefusalReserved is an event the engine asserts itself.
	RefusalReserved RefusalCode = "reserved"
)

// Refusal is the error MayPublish and MayDeclare return. Namespace is the
// prefix of the namespace that refused, empty for RefusalMalformed.
type Refusal struct {
	Code      RefusalCode
	Namespace string
}

func (r *Refusal) Error() string {
	if r.Namespace == "" {
		return fmt.Sprintf("refused: %s", r.Code)
	}
	return fmt.Sprintf("refused: %s (%q)", r.Code, r.Namespace)
}

func refusalOf(ns Namespace) *Refusal {
	switch {
	case ns.Kind == KindCommand:
		return &Refusal{Code: RefusalCommand, Namespace: ns.Prefix}
	case ns.Origin == OriginPlatform:
		return &Refusal{Code: RefusalPlatformEvent, Namespace: ns.Prefix}
	default:
		return &Refusal{Code: RefusalReserved, Namespace: ns.Prefix}
	}
}

// spellings are the names a name is judged under: as given, and canonical, so
// a legacy spelling is held to the canonical rules too.
func spellings(name string) []string {
	canonical := CanonicalName(name)
	if canonical == name {
		return []string{name}
	}
	return []string{name, canonical}
}

// MayPublish returns nil when publisher may publish eventType, otherwise a
// *Refusal. A namespace ending in "." holds every name it starts, any other
// exactly its name, so "workflow.cancel" leaves "workflow.cancelled" open. A
// legacy spelling is refused wherever its canonical spelling is.
func MayPublish(publisher Publisher, eventType string) error {
	if isMalformedSubject(eventType) {
		return &Refusal{Code: RefusalMalformed}
	}
	for _, name := range spellings(eventType) {
		for _, ns := range namespaces() {
			if namespaceHolds(ns.Prefix, name) && !slices.Contains(ns.Publishers, publisher) {
				return refusalOf(ns)
			}
		}
	}
	return nil
}

// isMalformedSubject must refuse what isMalformedSubject in the TypeScript
// runtime and is_malformed_subject in the Rust runtime refuse. U+FEFF is
// listed because JavaScript's \s matches it and unicode.IsSpace does not.
func isMalformedSubject(subject string) bool {
	return strings.ContainsFunc(subject, func(r rune) bool {
		return r == '*' || r == '>' || r == '\uFEFF' || unicode.IsSpace(r) || unicode.IsControl(r)
	})
}

func namespaceHolds(prefix, eventType string) bool {
	if strings.HasSuffix(prefix, ".") {
		return strings.HasPrefix(eventType, prefix)
	}
	return eventType == prefix
}

// MayDeclare returns nil when a module of provenance with id moduleID may
// declare trigger as an event it publishes, otherwise a *Refusal. Every
// namespace matches as a prefix here, stricter than MayPublish, since a
// manifest has no reason to declare a near-twin of a reserved name. A legacy
// spelling is refused wherever its canonical spelling is.
func MayDeclare(moduleID, trigger string, provenance Provenance) error {
	for _, name := range spellings(trigger) {
		for _, ns := range namespaces() {
			if !strings.HasPrefix(name, ns.Prefix) || mayDeclareIn(ns, moduleID, name, provenance) {
				continue
			}
			return refusalOf(ns)
		}
	}
	return nil
}

func mayDeclareIn(ns Namespace, moduleID, trigger string, provenance Provenance) bool {
	switch ns.DeclaredBy {
	case DeclaredByAnyModule:
		return true
	case DeclaredBySystemModule:
		return provenance == ProvenanceSystem || inOwnNamespace(ns, moduleID, trigger)
	default:
		return false
	}
}

// inOwnNamespace reports whether trigger lies in <prefix><moduleID>., the
// namespace a module declares its own events in. A dotted id has none, or
// module "a" could speak for module "a.b"; nor does an id the engine
// publishes under itself.
func inOwnNamespace(ns Namespace, moduleID, trigger string) bool {
	if ns.OwnNamespace == nil || moduleID == "" || strings.Contains(moduleID, ".") ||
		slices.Contains(ns.OwnNamespace.ReservedSegments, moduleID) {
		return false
	}
	name, ok := strings.CutPrefix(trigger, ns.Prefix+moduleID+".")
	return ok && name != ""
}

// emitsIdentityViewer is the identity annotation on an emits field that names
// the viewer an event is about.
const emitsIdentityViewer = "viewer"

// ViewerField is one field of a trigger's emits annotated as naming a viewer.
// Type is the data shape type, "string" for one viewer.
type ViewerField struct {
	Path          string
	Type          string
	AnonymousWhen string
	DisplayName   string
}

// EmitsViewerFields are the fields of a trigger's emits, a data shape in
// JSON, annotated `"identity": "viewer"`, in order. Blank emits has none. A
// field that is not an object with a non-empty string path is skipped, as the
// data shape parser skips it.
func EmitsViewerFields(emits string) ([]ViewerField, error) {
	if strings.TrimSpace(emits) == "" {
		return nil, nil
	}
	var shape struct {
		Fields []any `json:"fields"`
	}
	if err := json.Unmarshal([]byte(emits), &shape); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMalformedEmits, err)
	}
	if shape.Fields == nil {
		return nil, fmt.Errorf("%w: no fields list", ErrMalformedEmits)
	}
	var viewers []ViewerField
	for _, raw := range shape.Fields {
		field, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		path, ok := text(field["path"])
		if !ok || field["identity"] != emitsIdentityViewer {
			continue
		}
		viewer := ViewerField{Path: path}
		viewer.Type, _ = field["type"].(string)
		viewer.AnonymousWhen, _ = field["anonymousWhen"].(string)
		viewer.DisplayName, _ = field["displayName"].(string)
		viewers = append(viewers, viewer)
	}
	return viewers, nil
}

// EmitsActor is where a trigger's events name their actor, read from its
// emits. marked is false when no field is annotated as a viewer. A marked
// trigger names one actor only through exactly one viewer field of type
// string; with several viewer fields, or an array of viewers, paths is nil:
// the trigger is about viewers but names no single one to attribute to.
func EmitsActor(emits string) (paths *ActorPaths, marked bool, err error) {
	fields, err := EmitsViewerFields(emits)
	if err != nil || len(fields) == 0 {
		return nil, false, err
	}
	if len(fields) > 1 || fields[0].Type != "string" {
		return nil, true, nil
	}
	field := fields[0]
	return &ActorPaths{ID: field.Path, Login: field.DisplayName, AnonymousWhen: field.AnonymousWhen}, true, nil
}

// NATS-style subject matching, shared by the engine's trigger routing and the
// canonical pattern expansion so wildcard rules cannot drift between them.
// `*` matches exactly one token and a final `>` one or more; a pattern with no
// wildcard is plain equality.

// Matches reports whether `subject` is matched by the NATS-style `pattern`.
//
// Examples:
//
//	Matches("foo.bar", "foo.bar")        // true  (exact)
//	Matches("foo.*", "foo.bar")          // true  (single-token wildcard)
//	Matches("foo.>", "foo.bar.baz")      // true  (multi-token tail)
//	Matches("foo.bar", "foo.baz")        // false
//	Matches("channel.>", "channel.cheer")   // true  (every channel event)
func Matches(pattern, subject string) bool {
	pp := strings.Split(pattern, ".")
	sp := strings.Split(subject, ".")
	return matchTokens(pp, sp)
}

// MatchesTokens is Matches over a pattern and a subject already split on
// dots, for a caller matching one subject against many patterns it split
// once.
func MatchesTokens(pattern, subject []string) bool {
	return matchTokens(pattern, subject)
}

func matchTokens(pattern, subject []string) bool {
	if len(pattern) == 0 {
		return len(subject) == 0
	}
	// `>` matches one or more remaining tokens — must have at least one.
	if pattern[0] == ">" {
		return len(subject) > 0
	}
	if len(subject) == 0 {
		return false
	}
	if pattern[0] == "*" || pattern[0] == subject[0] {
		return matchTokens(pattern[1:], subject[1:])
	}
	return false
}
