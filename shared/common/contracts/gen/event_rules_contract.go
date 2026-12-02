package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// eventRulesSource is the rules file's path from the repository root, as the
// generated files name it.
const eventRulesSource = "shared/common/contracts/event-rules.json"

// platformGatewayFile is read from the rules file's directory for the
// platform ids that tallyPlatform and the platform fact may name, so the
// rules never keep a second list of platforms.
const platformGatewayFile = "platform-gateway.json"

// defaultRetentionClass is the class of a kind entry that names none; the
// rules file's retentionDefaults must define it.
const defaultRetentionClass = "log"

// publisherKinds name who publishes on the bus. They are fixed by the
// generator rather than listed in the rules because each runtime's
// mayPublish takes one as its argument.
func publisherKinds() []string {
	return []string{"engine", "workflow"}
}

// declaredByKinds say which modules may declare an event under a namespace:
// any module, only a bundled system module, or none. Fixed by the generator
// because mayDeclare gives each its own rule.
func declaredByKinds() []string {
	return []string{"anyModule", "systemModule", "noModule"}
}

// requiredPolicies are the policies every runtime exposes by name. The rules
// must define exactly these, so a policy cannot be added to one language's
// API without the others.
func requiredPolicies() []string {
	return []string{
		"alertDefaultOn", "alertable", "alwaysLogged", "browserDefault", "logOffered",
		"metric", "proxySubscription", "sessionTotal", "streamTally", "wakesEngine",
	}
}

// grandfatheredCeiling holds every name the rules may ever grandfather: the
// wire names in use before the naming grammar existed. A name dropped from
// the rules' grandfathered list may not come back, and a name not listed
// here can never be added, so the list only shrinks. This list never grows.
func grandfatheredCeiling() map[string]bool {
	names := []string{
		"user.message", "channel.cheer", "channel.follow", "channel.hypetrain", "channel.raid",
		"channelpoints.redeem", "stream.online", "stream.offline", "channel.subscribe",
		"channel.subscriptionGift", "channel.resub", "channel.giftPaidUpgrade", "channel.primePaidUpgrade",
		"channel.unraid", "channel.payItForward", "channel.announcement", "channel.charityDonation",
		"channel.bitsBadgeTier", "channel.watchStreak", "channel.sharedSubscribe",
		"channel.sharedSubscriptionGift", "channel.sharedRaid", "channel.sharedResub",
		"channel.sharedGiftPaidUpgrade", "channel.sharedPrimePaidUpgrade", "channel.sharedPayItForward",
		"channel.sharedAnnouncement", "channel.ad_break.upcoming", "channel.ad_break.begin",
		"channel.ad_break.end", "queue.next",
	}
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

// irregularPastVerbs are the past forms of the grammar's final segment that
// do not end in "ed".
func irregularPastVerbs() map[string]bool {
	return map[string]bool{
		"begun": true, "done": true, "given": true, "held": true, "left": true, "lost": true,
		"made": true, "paid": true, "sent": true, "set": true, "taken": true, "won": true,
	}
}

// eventRules is shared/common/contracts/event-rules.json. Unknown keys are
// refused so a field added to the JSON cannot be silently left out of the
// generated code.
type eventRules struct {
	RulesVersion      int                        `json:"rulesVersion"`
	Axes              ruleAxes                   `json:"axes"`
	SimulatedSources  []string                   `json:"simulatedSources"`
	Namespaces        []ruleNamespace            `json:"namespaces"`
	Kinds             []ruleKind                 `json:"kinds"`
	Policies          map[string]json.RawMessage `json:"policies"`
	RetentionDefaults map[string]string          `json:"retentionDefaults"`
	Freshness         ruleFreshness              `json:"freshness"`
	Grandfathered     []string                   `json:"grandfathered"`

	// Filled by validation.
	platforms       []string
	policies        map[string]predicate
	freshnessPolicy predicate
	retention       []retentionClass
	freshnessMaxMs  int64
}

type ruleAxes struct {
	Domain    []string `json:"domain"`
	Kind      []string `json:"kind"`
	Audience  []string `json:"audience"`
	Unit      []string `json:"unit"`
	Origin    []string `json:"origin"`
	Lifecycle []string `json:"lifecycle"`
}

// byName returns the axes keyed by the fact that reads them.
func (a ruleAxes) byName() map[string][]string {
	return map[string][]string{
		"domain": a.Domain, "kind": a.Kind, "audience": a.Audience,
		"unit": a.Unit, "origin": a.Origin, "lifecycle": a.Lifecycle,
	}
}

type ruleNamespace struct {
	Prefix       string           `json:"prefix"`
	Kind         string           `json:"kind"`
	Origin       string           `json:"origin"`
	Publishers   []string         `json:"publishers"`
	DeclaredBy   string           `json:"declaredBy"`
	OwnNamespace *ownNamespaceDef `json:"ownNamespace"`
}

// ownNamespaceDef lets a module declare events under <prefix><its id>., except
// when its id is one of the segments the engine publishes under itself.
type ownNamespaceDef struct {
	ReservedSegments []string `json:"reservedSegments"`
}

type ruleKind struct {
	Type          string      `json:"type"`
	Domain        string      `json:"domain"`
	Kind          string      `json:"kind"`
	Audience      string      `json:"audience"`
	Unit          string      `json:"unit"`
	Lifecycle     string      `json:"lifecycle"`
	TallyPlatform string      `json:"tallyPlatform"`
	Actor         *ruleActor  `json:"actor"`
	Amount        *ruleAmount `json:"amount"`
	// MetricUnless is the payload path of a boolean that, when true, keeps
	// the event out of the metrics: the exempt fact.
	MetricUnless string `json:"metricUnless"`
	Retention    string `json:"retention"`

	// Origin is the origin of the namespace the type falls under, filled by
	// validation; the rules file never states it.
	Origin string `json:"-"`
}

// ruleActor names the payload paths of the viewer an event is attributed to.
// The event has no viewer when anonymousWhen holds true.
type ruleActor struct {
	ID            string `json:"id"`
	Login         string `json:"login"`
	AnonymousWhen string `json:"anonymousWhen"`
}

type ruleAmount struct {
	Path string `json:"path"`
}

type ruleFreshness struct {
	DefaultMaxAge string          `json:"defaultMaxAge"`
	AppliesTo     json.RawMessage `json:"appliesTo"`
}

// retentionClass is one key of retentionDefaults; maxAgeMs is nil when the
// class keeps events forever.
type retentionClass struct {
	Name     string
	MaxAgeMs *int64
}

var (
	ruleTypePattern  = regexp.MustCompile(`^[a-z][a-zA-Z0-9_]*(\.[a-z][a-zA-Z0-9_]*)+$`)
	axisValuePattern = regexp.MustCompile(`^[a-z][a-zA-Z0-9]*(\.[a-z][a-zA-Z0-9]*)*$`)
	payloadPath      = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*(\.[a-zA-Z][a-zA-Z0-9_]*)*$`)
	policyName       = regexp.MustCompile(`^[a-z][a-zA-Z0-9]*$`)
	grammarSegment   = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
	isoDuration      = regexp.MustCompile(`^P(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?$`)
)

// foreverDuration is the retention of a class that never expires events.
const foreverDuration = "forever"

func parseEventRules(raw, platformGatewayRaw []byte) (eventRules, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var r eventRules
	if err := decoder.Decode(&r); err != nil {
		return eventRules{}, fmt.Errorf("decoding: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return eventRules{}, errors.New("decoding: trailing data after the rules object")
	}
	gateway, err := parsePlatformGateway(platformGatewayRaw)
	if err != nil {
		return eventRules{}, fmt.Errorf("%s: %w", platformGatewayFile, err)
	}
	for _, p := range gateway.Platforms {
		r.platforms = append(r.platforms, p.ID)
	}
	if err := r.validate(); err != nil {
		return eventRules{}, err
	}
	return r, nil
}

func (r *eventRules) validate() error {
	if r.RulesVersion < 1 {
		return errors.New("rulesVersion: must be a positive integer")
	}
	for name, values := range r.Axes.byName() {
		if err := validateAxis("axes."+name, values); err != nil {
			return err
		}
	}
	if err := validateEnum("simulatedSources", r.SimulatedSources); err != nil {
		return err
	}
	if err := r.validateRetention(); err != nil {
		return err
	}
	if err := r.validateNamespaces(); err != nil {
		return err
	}
	if err := r.validateKinds(); err != nil {
		return err
	}
	if err := r.validateGrandfathered(); err != nil {
		return err
	}
	if err := r.validatePolicies(); err != nil {
		return err
	}
	return r.validateFreshness()
}

func validateAxis(key string, values []string) error {
	if len(values) == 0 {
		return fmt.Errorf("%s: %w", key, errRequired)
	}
	seen := map[string]bool{}
	for i, value := range values {
		if !axisValuePattern.MatchString(value) {
			return fmt.Errorf("%s[%d]: %q must match %s", key, i, value, axisValuePattern)
		}
		if seen[value] {
			return fmt.Errorf("%s[%d]: duplicate value %q", key, i, value)
		}
		seen[value] = true
	}
	return nil
}

func checkAxisValue(key, axis string, values []string, value string) error {
	if !slices.Contains(values, value) {
		return fmt.Errorf("%s: %q is not a value of axis %s (%s)", key, value, axis, strings.Join(values, ", "))
	}
	return nil
}

func (r *eventRules) validateRetention() error {
	if len(r.RetentionDefaults) == 0 {
		return fmt.Errorf("retentionDefaults: %w", errRequired)
	}
	if _, ok := r.RetentionDefaults[defaultRetentionClass]; !ok {
		return fmt.Errorf("retentionDefaults: must define %q, the class of an entry that names none", defaultRetentionClass)
	}
	names := make([]string, 0, len(r.RetentionDefaults))
	for name := range r.RetentionDefaults {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		key := "retentionDefaults." + name
		if !enumValuePattern.MatchString(name) {
			return fmt.Errorf("%s: class name must match %s", key, enumValuePattern)
		}
		class := retentionClass{Name: name}
		if value := r.RetentionDefaults[name]; value != foreverDuration {
			ms, err := parseISODuration(value)
			if err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
			class.MaxAgeMs = &ms
		}
		r.retention = append(r.retention, class)
	}
	return nil
}

// parseISODuration reads the days-to-seconds subset of ISO 8601 durations
// (P7D, PT1M, P1DT12H) as milliseconds. Months and years are refused: their
// length depends on the calendar.
func parseISODuration(value string) (int64, error) {
	match := isoDuration.FindStringSubmatch(value)
	if match == nil || value == "P" || strings.HasSuffix(value, "T") {
		return 0, fmt.Errorf("%q is not a duration of the form PnDTnHnMnS", value)
	}
	unitsMs := []int64{24 * 60 * 60 * 1000, 60 * 60 * 1000, 60 * 1000, 1000}
	var total int64
	for i, unitMs := range unitsMs {
		if match[i+1] == "" {
			continue
		}
		n, err := strconv.ParseInt(match[i+1], 10, 64)
		if err != nil || n > maxSafeInteger/unitMs {
			return 0, fmt.Errorf("%q is too long a duration", value)
		}
		total += n * unitMs
	}
	if total <= 0 || total > maxSafeInteger {
		return 0, fmt.Errorf("%q must be a positive duration that TypeScript holds exactly", value)
	}
	return total, nil
}

func (r *eventRules) validateNamespaces() error {
	if len(r.Namespaces) == 0 {
		return fmt.Errorf("namespaces: %w", errRequired)
	}
	seen := map[string]bool{}
	for i, ns := range r.Namespaces {
		key := fmt.Sprintf("namespaces[%d]", i)
		if ns.Prefix == "" || strings.TrimSpace(ns.Prefix) != ns.Prefix || strings.ContainsAny(ns.Prefix, "*> ") {
			return fmt.Errorf("%s.prefix: %q must be a non-blank subject prefix with no wildcard or space", key, ns.Prefix)
		}
		if seen[ns.Prefix] {
			return fmt.Errorf("%s.prefix: duplicate namespace %q", key, ns.Prefix)
		}
		seen[ns.Prefix] = true
		if err := checkAxisValue(key+".kind", "kind", r.Axes.Kind, ns.Kind); err != nil {
			return err
		}
		if err := checkAxisValue(key+".origin", "origin", r.Axes.Origin, ns.Origin); err != nil {
			return err
		}
		if len(ns.Publishers) == 0 {
			return fmt.Errorf("%s.publishers: %w", key, errRequired)
		}
		seenPublishers := map[string]bool{}
		for j, publisher := range ns.Publishers {
			if !slices.Contains(publisherKinds(), publisher) {
				return fmt.Errorf("%s.publishers[%d]: %q is not one of %s", key, j, publisher, strings.Join(publisherKinds(), ", "))
			}
			if seenPublishers[publisher] {
				return fmt.Errorf("%s.publishers[%d]: duplicate publisher %q", key, j, publisher)
			}
			seenPublishers[publisher] = true
		}
		if !slices.Contains(declaredByKinds(), ns.DeclaredBy) {
			return fmt.Errorf("%s.declaredBy: %q is not one of %s", key, ns.DeclaredBy, strings.Join(declaredByKinds(), ", "))
		}
		if ns.OwnNamespace != nil {
			if !strings.HasSuffix(ns.Prefix, ".") {
				return fmt.Errorf("%s.ownNamespace: only a namespace ending in \".\" can hold modules' own namespaces", key)
			}
			if err := validateEnum(key+".ownNamespace.reservedSegments", ns.OwnNamespace.ReservedSegments); err != nil {
				return err
			}
		}
	}
	return nil
}

// namespaceOf is the first namespace holding eventType: an entry ending in
// "." holds every name it starts, any other exactly that name. The runtimes
// match the same way (mayPublish and classify).
func (r *eventRules) namespaceOf(eventType string) (ruleNamespace, bool) {
	for _, ns := range r.Namespaces {
		if namespaceHolds(ns.Prefix, eventType) {
			return ns, true
		}
	}
	return ruleNamespace{}, false
}

func namespaceHolds(prefix, eventType string) bool {
	if strings.HasSuffix(prefix, ".") {
		return strings.HasPrefix(eventType, prefix)
	}
	return eventType == prefix
}

func (r *eventRules) validateKinds() error {
	if len(r.Kinds) == 0 {
		return fmt.Errorf("kinds: %w", errRequired)
	}
	seen := map[string]bool{}
	for i := range r.Kinds {
		k := &r.Kinds[i]
		key := fmt.Sprintf("kinds[%d]", i)
		if !ruleTypePattern.MatchString(k.Type) {
			return fmt.Errorf("%s.type: %q must match %s", key, k.Type, ruleTypePattern)
		}
		if seen[k.Type] {
			return fmt.Errorf("%s.type: duplicate entry %q", key, k.Type)
		}
		seen[k.Type] = true
		ns, ok := r.namespaceOf(k.Type)
		if !ok {
			return fmt.Errorf("%s.type: %q falls under no namespace", key, k.Type)
		}
		k.Origin = ns.Origin
		for _, axis := range []struct{ name, value string }{
			{"domain", k.Domain}, {"kind", k.Kind}, {"audience", k.Audience}, {"unit", k.Unit},
		} {
			if err := checkAxisValue(key+"."+axis.name, axis.name, r.Axes.byName()[axis.name], axis.value); err != nil {
				return err
			}
		}
		if k.Lifecycle != "" {
			if err := checkAxisValue(key+".lifecycle", "lifecycle", r.Axes.Lifecycle, k.Lifecycle); err != nil {
				return err
			}
		}
		if k.TallyPlatform != "" && !slices.Contains(r.platforms, k.TallyPlatform) {
			return fmt.Errorf("%s.tallyPlatform: %q is not a platform of %s", key, k.TallyPlatform, platformGatewayFile)
		}
		if k.Retention == "" {
			k.Retention = defaultRetentionClass
		}
		if _, ok := r.RetentionDefaults[k.Retention]; !ok {
			return fmt.Errorf("%s.retention: %q is not a class of retentionDefaults", key, k.Retention)
		}
		if err := k.validatePaths(key); err != nil {
			return err
		}
	}
	return nil
}

func (k ruleKind) validatePaths(key string) error {
	var paths []struct{ key, path string }
	if k.Actor != nil {
		if k.Actor.ID == "" {
			return fmt.Errorf("%s.actor.id: %w", key, errRequired)
		}
		paths = append(paths, struct{ key, path string }{key + ".actor.id", k.Actor.ID})
		if k.Actor.Login != "" {
			paths = append(paths, struct{ key, path string }{key + ".actor.login", k.Actor.Login})
		}
		if k.Actor.AnonymousWhen != "" {
			paths = append(paths, struct{ key, path string }{key + ".actor.anonymousWhen", k.Actor.AnonymousWhen})
		}
	}
	if k.Amount != nil {
		paths = append(paths, struct{ key, path string }{key + ".amount.path", k.Amount.Path})
	}
	if k.MetricUnless != "" {
		paths = append(paths, struct{ key, path string }{key + ".metricUnless", k.MetricUnless})
	}
	for _, p := range paths {
		if !payloadPath.MatchString(p.path) {
			return fmt.Errorf("%s: %q must be a dotted payload path matching %s", p.key, p.path, payloadPath)
		}
	}
	return nil
}

// conformsToGrammar reports whether a name follows the naming grammar new
// event types must: <domain-noun>[.<noun>].<past_verb>, two to four
// lowercase snake_case segments, ending in a past-tense verb, naming no
// platform.
func conformsToGrammar(name string, platforms []string) bool {
	segments := strings.Split(name, ".")
	if len(segments) < 2 || len(segments) > 4 {
		return false
	}
	for _, segment := range segments {
		if !grammarSegment.MatchString(segment) || slices.Contains(platforms, segment) {
			return false
		}
	}
	last := segments[len(segments)-1]
	return strings.HasSuffix(last, "ed") || irregularPastVerbs()[last]
}

func (r *eventRules) validateGrandfathered() error {
	ceiling := grandfatheredCeiling()
	listed := map[string]bool{}
	for i, name := range r.Grandfathered {
		key := fmt.Sprintf("grandfathered[%d]", i)
		if listed[name] {
			return fmt.Errorf("%s: duplicate name %q", key, name)
		}
		listed[name] = true
		if !ceiling[name] {
			return fmt.Errorf("%s: %q was never a grandfathered name; the list may only shrink", key, name)
		}
		if !r.hasKind(name) {
			return fmt.Errorf("%s: %q names no kind entry; remove it from the list", key, name)
		}
	}
	for i, k := range r.Kinds {
		if !listed[k.Type] && !conformsToGrammar(k.Type, r.platforms) {
			return fmt.Errorf("kinds[%d].type: %q does not follow the naming grammar <domain-noun>[.<noun>].<past_verb> and is not grandfathered", i, k.Type)
		}
	}
	return nil
}

func (r *eventRules) hasKind(eventType string) bool {
	for _, k := range r.Kinds {
		if k.Type == eventType {
			return true
		}
	}
	return false
}

func (r *eventRules) validatePolicies() error {
	required := requiredPolicies()
	for _, name := range required {
		if _, ok := r.Policies[name]; !ok {
			return fmt.Errorf("policies.%s: %w", name, errRequired)
		}
	}
	r.policies = map[string]predicate{}
	for _, name := range sortedKeys(r.Policies) {
		if !slices.Contains(required, name) {
			return fmt.Errorf("policies.%s: unknown policy; the policies are %s", name, strings.Join(required, ", "))
		}
		if !policyName.MatchString(name) {
			return fmt.Errorf("policies.%s: name must match %s", name, policyName)
		}
		p, err := r.parsePredicate("policies."+name, r.Policies[name])
		if err != nil {
			return err
		}
		r.policies[name] = p
	}
	for _, name := range sortedKeys(r.Policies) {
		if err := r.checkCycle(name, nil); err != nil {
			return err
		}
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// checkCycle refuses a policy that reaches itself through the policies it
// names, which no runtime could evaluate.
func (r *eventRules) checkCycle(name string, path []string) error {
	for i, earlier := range path {
		if earlier == name {
			return fmt.Errorf("policies: cycle %s", strings.Join(append(path[i:], name), " -> "))
		}
	}
	path = append(path, name)
	for _, ref := range r.policies[name].policyRefs() {
		if err := r.checkCycle(ref, path); err != nil {
			return err
		}
	}
	return nil
}

func (r *eventRules) validateFreshness() error {
	ms, err := parseISODuration(r.Freshness.DefaultMaxAge)
	if err != nil {
		return fmt.Errorf("freshness.defaultMaxAge: %w", err)
	}
	r.freshnessMaxMs = ms
	if len(r.Freshness.AppliesTo) == 0 {
		return fmt.Errorf("freshness.appliesTo: %w", errRequired)
	}
	p, err := r.parsePredicate("freshness.appliesTo", r.Freshness.AppliesTo)
	if err != nil {
		return err
	}
	r.freshnessPolicy = p
	return nil
}
