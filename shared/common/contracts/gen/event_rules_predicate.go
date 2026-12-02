package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// The predicate language of event-rules.json is closed: all, any, not, eq,
// in, a policy name and a boolean fact name. It has no string operations, so
// a policy cannot sniff a prefix or name an event type; whatever it needs to
// know about an event is a fact.

type predicateOp int

const (
	opAll predicateOp = iota
	opAny
	opNot
	opEq
	opIn
	opPolicy
	opBoolFact
)

type predicate struct {
	op       predicateOp
	children []predicate
	// fact is the fact eq and in compare, or the boolean fact opBoolFact reads.
	fact string
	// values are the literals eq (one) or in (several) compare against.
	values []string
	// otherFact is the fact eq compares against instead of a literal.
	otherFact string
	// policy is the policy opPolicy evaluates.
	policy string
}

// policyRefs lists the policies p names, directly or below.
func (p predicate) policyRefs() []string {
	if p.op == opPolicy {
		return []string{p.policy}
	}
	var refs []string
	for _, child := range p.children {
		refs = append(refs, child.policyRefs()...)
	}
	return refs
}

type factKind int

const (
	// factAxis holds one value of an axis, or none when optional.
	factAxis factKind = iota
	// factPlatform holds a platform id of platform-gateway.json, or none.
	factPlatform
	factBool
)

// factSpec is one fact a predicate may read. onEntry facts come from the
// event's kind entry, the others from its envelope.
type factSpec struct {
	kind     factKind
	axis     string
	optional bool
	onEntry  bool
	goField  string
	tsField  string
	rsField  string
}

// facts are the facts the runtimes compute; each runtime's Facts and
// KindEntry types carry them under these field names.
func facts() map[string]factSpec {
	return map[string]factSpec{
		"domain":        {kind: factAxis, axis: "domain", onEntry: true, goField: "Domain", tsField: "domain", rsField: "domain"},
		"kind":          {kind: factAxis, axis: "kind", onEntry: true, goField: "Kind", tsField: "kind", rsField: "kind"},
		"audience":      {kind: factAxis, axis: "audience", onEntry: true, goField: "Audience", tsField: "audience", rsField: "audience"},
		"unit":          {kind: factAxis, axis: "unit", onEntry: true, goField: "Unit", tsField: "unit", rsField: "unit"},
		"origin":        {kind: factAxis, axis: "origin", onEntry: true, goField: "Origin", tsField: "origin", rsField: "origin"},
		"lifecycle":     {kind: factAxis, axis: "lifecycle", optional: true, onEntry: true, goField: "Lifecycle", tsField: "lifecycle", rsField: "lifecycle"},
		"platform":      {kind: factPlatform, optional: true, goField: "Platform", tsField: "platform", rsField: "platform"},
		"tallyPlatform": {kind: factPlatform, optional: true, onEntry: true, goField: "TallyPlatform", tsField: "tallyPlatform", rsField: "tally_platform"},
		"simulated":     {kind: factBool, goField: "Simulated", tsField: "simulated", rsField: "simulated"},
		// exempt is whether the payload holds true at the entry's metricUnless path.
		"exempt": {kind: factBool, goField: "Exempt", tsField: "exempt", rsField: "exempt"},
		// tallied is whether the entry names a tally platform.
		"tallied": {kind: factBool, onEntry: true},
		// highVolume is whether the entry marks an event that fires at chat rate.
		"highVolume": {kind: factBool, onEntry: true, goField: "HighVolume", tsField: "highVolume", rsField: "high_volume"},
	}
}

func (r *eventRules) parsePredicate(key string, raw json.RawMessage) (predicate, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var name string
		if err := json.Unmarshal(trimmed, &name); err != nil {
			return predicate{}, fmt.Errorf("%s: %w", key, err)
		}
		if _, ok := r.Policies[name]; ok {
			return predicate{op: opPolicy, policy: name}, nil
		}
		if spec, ok := facts()[name]; ok && spec.kind == factBool {
			return predicate{op: opBoolFact, fact: name}, nil
		}
		return predicate{}, fmt.Errorf("%s: %q is neither a policy nor a boolean fact", key, name)
	}
	var node map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &node); err != nil {
		return predicate{}, fmt.Errorf("%s: a predicate is a policy or fact name or an object with one of all, any, not, eq, in", key)
	}
	if len(node) != 1 {
		return predicate{}, fmt.Errorf("%s: a predicate object has exactly one of all, any, not, eq, in", key)
	}
	op := sortedKeys(node)[0]
	body := node[op]
	switch op {
	case "all", "any":
		return r.parseList(key+"."+op, op, body)
	case "not":
		child, err := r.parsePredicate(key+".not", body)
		if err != nil {
			return predicate{}, err
		}
		return predicate{op: opNot, children: []predicate{child}}, nil
	case "eq":
		return r.parseEq(key+".eq", body)
	case "in":
		return r.parseIn(key+".in", body)
	default:
		return predicate{}, fmt.Errorf("%s: unknown operator %q; the operators are all, any, not, eq, in", key, op)
	}
}

func (r *eventRules) parseList(key, op string, body json.RawMessage) (predicate, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(body, &items); err != nil || len(items) == 0 {
		return predicate{}, fmt.Errorf("%s: must be a non-empty list of predicates", key)
	}
	p := predicate{op: opAll}
	if op == "any" {
		p.op = opAny
	}
	for i, item := range items {
		child, err := r.parsePredicate(fmt.Sprintf("%s[%d]", key, i), item)
		if err != nil {
			return predicate{}, err
		}
		p.children = append(p.children, child)
	}
	return p, nil
}

// comparedFact resolves the fact eq and in compare, which must hold a value
// rather than a boolean.
func comparedFact(key string, raw json.RawMessage) (string, factSpec, error) {
	var name string
	if err := json.Unmarshal(raw, &name); err != nil {
		return "", factSpec{}, fmt.Errorf("%s[0]: must be a fact name", key)
	}
	spec, ok := facts()[name]
	if !ok {
		return "", factSpec{}, fmt.Errorf("%s[0]: %q is not a fact", key, name)
	}
	if spec.kind == factBool {
		return "", factSpec{}, fmt.Errorf("%s[0]: %q is a boolean fact; name it bare instead", key, name)
	}
	return name, spec, nil
}

// checkLiteral refuses a value the fact can never hold.
func (r *eventRules) checkLiteral(key string, spec factSpec, value string) error {
	if spec.kind == factPlatform {
		if !slices.Contains(r.platforms, value) {
			return fmt.Errorf("%s: %q is not a platform of %s", key, value, platformGatewayFile)
		}
		return nil
	}
	return checkAxisValue(key, spec.axis, r.Axes.byName()[spec.axis], value)
}

func (r *eventRules) parseEq(key string, body json.RawMessage) (predicate, error) {
	var operands []json.RawMessage
	if err := json.Unmarshal(body, &operands); err != nil || len(operands) != 2 {
		return predicate{}, fmt.Errorf("%s: must be [fact, value] or [fact, {\"fact\": name}]", key)
	}
	name, spec, err := comparedFact(key, operands[0])
	if err != nil {
		return predicate{}, err
	}
	var literal string
	if err := json.Unmarshal(operands[1], &literal); err == nil {
		if err := r.checkLiteral(key+"[1]", spec, literal); err != nil {
			return predicate{}, err
		}
		return predicate{op: opEq, fact: name, values: []string{literal}}, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(operands[1]))
	decoder.DisallowUnknownFields()
	var ref struct {
		Fact string `json:"fact"`
	}
	if err := decoder.Decode(&ref); err != nil {
		return predicate{}, fmt.Errorf("%s[1]: must be a value or {\"fact\": name}", key)
	}
	other, ok := facts()[ref.Fact]
	if !ok {
		return predicate{}, fmt.Errorf("%s[1].fact: %q is not a fact", key, ref.Fact)
	}
	// Only platform facts are compared with each other; two axes never share
	// values, so comparing them could only ever be false.
	if spec.kind != factPlatform || other.kind != factPlatform || ref.Fact == name {
		return predicate{}, fmt.Errorf("%s: only two different platform facts can be compared with each other", key)
	}
	return predicate{op: opEq, fact: name, otherFact: ref.Fact}, nil
}

func (r *eventRules) parseIn(key string, body json.RawMessage) (predicate, error) {
	var operands []json.RawMessage
	if err := json.Unmarshal(body, &operands); err != nil || len(operands) != 2 {
		return predicate{}, fmt.Errorf("%s: must be [fact, [values]]", key)
	}
	name, spec, err := comparedFact(key, operands[0])
	if err != nil {
		return predicate{}, err
	}
	var values []string
	if err := json.Unmarshal(operands[1], &values); err != nil || len(values) < 2 {
		return predicate{}, fmt.Errorf("%s[1]: must be a list of at least two values; use eq for one", key)
	}
	seen := map[string]bool{}
	for i, value := range values {
		if seen[value] {
			return predicate{}, fmt.Errorf("%s[1][%d]: duplicate value %q", key, i, value)
		}
		seen[value] = true
		if err := r.checkLiteral(fmt.Sprintf("%s[1][%d]", key, i), spec, value); err != nil {
			return predicate{}, err
		}
	}
	return predicate{op: opIn, fact: name, values: values}, nil
}

// dialect renders predicates in one target language.
type dialect struct {
	bind       func(name, expr string) string
	and, or    string
	not        func(operand string) string
	policyCall func(policy string) string
	boolFact   func(fact string) string
	// compare renders fact == value for a literal value.
	compare func(fact string, spec factSpec, value string) string
	// compareAny renders fact in values.
	compareAny func(fact string, spec factSpec, values []string) string
	// compareFacts renders fact == otherFact, false when either is absent.
	compareFacts func(fact, otherFact string) string
}

// lowered is a predicate as straight-line code: one binding per node below
// the root, then the root's expression. Each line stays short, so the Rust
// output is already laid out as rustfmt would.
type lowered struct {
	Lines     []string
	Result    string
	UsesEntry bool
}

func lowerPredicate(p predicate, d dialect) lowered {
	var l lowered
	counter := 0
	l.Result = l.lower(p, d, &counter)
	return l
}

func (l *lowered) lower(p predicate, d dialect, counter *int) string {
	switch p.op {
	case opAll, opAny:
		operands := make([]string, 0, len(p.children))
		for _, child := range p.children {
			operands = append(operands, l.bound(child, d, counter))
		}
		joiner := d.and
		if p.op == opAny {
			joiner = d.or
		}
		return strings.Join(operands, " "+joiner+" ")
	case opNot:
		return d.not(l.bound(p.children[0], d, counter))
	case opPolicy:
		return d.policyCall(p.policy)
	case opBoolFact:
		l.UsesEntry = l.UsesEntry || facts()[p.fact].onEntry
		return d.boolFact(p.fact)
	case opEq:
		spec := facts()[p.fact]
		l.UsesEntry = l.UsesEntry || spec.onEntry
		if p.otherFact != "" {
			l.UsesEntry = l.UsesEntry || facts()[p.otherFact].onEntry
			return d.compareFacts(p.fact, p.otherFact)
		}
		return d.compare(p.fact, spec, p.values[0])
	case opIn:
		spec := facts()[p.fact]
		l.UsesEntry = l.UsesEntry || spec.onEntry
		return d.compareAny(p.fact, spec, p.values)
	}
	panic(fmt.Sprintf("unknown predicate op %d", p.op))
}

// bound renders p and binds it to a fresh name, returning the name.
func (l *lowered) bound(p predicate, d dialect, counter *int) string {
	expr := l.lower(p, d, counter)
	*counter++
	name := fmt.Sprintf("p%d", *counter)
	l.Lines = append(l.Lines, d.bind(name, expr))
	return name
}
