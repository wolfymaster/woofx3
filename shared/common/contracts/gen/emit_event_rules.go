package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"go/format"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/template"
)

//go:embed templates/eventrules.go.tmpl
var eventRulesGoTemplate string

//go:embed templates/event-rules.ts.tmpl
var eventRulesTSTemplate string

//go:embed templates/event_rules.rs.tmpl
var eventRulesRustTemplate string

// goPackageName is what a Go package clause may name.
var goPackageName = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

// rulesEnum is one closed value set, emitted as a typed enum in each
// language.
type rulesEnum struct {
	Type   string
	Doc    string
	TSList string
	Values []rulesEnumValue
}

type rulesEnumValue struct {
	Value     string
	GoConst   string
	RsVariant string
}

type rulesPolicy struct {
	Name string
	// Doc completes "<name> reports whether the event ...".
	Doc  string
	Go   lowered
	TS   lowered
	Rust lowered
}

type rulesData struct {
	Source     string
	Package    string
	Version    int
	Enums      []rulesEnum
	Kinds      []ruleKind
	Namespaces []ruleNamespace
	Simulated  []string
	Retention  []retentionClass
	Renames    ruleRenames
	FreshMs    int64
	Freshness  rulesPolicy
	Policies   []rulesPolicy
}

// rustReservedVariants are the PascalCase words Rust does not accept as an enum
// variant; a value spelling one gets its enum's name appended.
func rustReservedVariants() map[string]bool {
	return map[string]bool{"Self": true}
}

func rulesEnumOf(typeName, doc, tsList string, values []string) rulesEnum {
	e := rulesEnum{Type: typeName, Doc: doc, TSList: tsList}
	for _, value := range values {
		variant := pascalName(value)
		if rustReservedVariants()[variant] {
			variant += typeName
		}
		e.Values = append(e.Values, rulesEnumValue{Value: value, GoConst: typeName + goName(value), RsVariant: variant})
	}
	return e
}

func (r eventRules) enums() []rulesEnum {
	classes := make([]string, 0, len(r.retention))
	for _, class := range r.retention {
		classes = append(classes, class.Name)
	}
	return []rulesEnum{
		rulesEnumOf("Domain", "is the area of the product an event belongs to.", "DOMAINS", r.Axes.Domain),
		rulesEnumOf("Kind", "says what an event is: a fact, a lifecycle step, a state change or a command.", "KINDS", r.Axes.Kind),
		rulesEnumOf("Audience", "says whose channel an event happened on.", "AUDIENCES", r.Axes.Audience),
		rulesEnumOf("Unit", "is what an event's amount counts.", "UNITS", r.Axes.Unit),
		rulesEnumOf("Origin", "says who asserts an event: a platform, a module or the engine.", "ORIGINS", r.Axes.Origin),
		rulesEnumOf("Lifecycle", "names the step of a lifecycle an event marks.", "LIFECYCLES", r.Axes.Lifecycle),
		rulesEnumOf("RetentionClass", "says how long the event log keeps an event.", "RETENTION_CLASSES", classes),
		rulesEnumOf("Publisher", "names who publishes an event on the bus.", "PUBLISHERS", publisherKinds()),
		rulesEnumOf("DeclaredBy", "says which modules may declare an event under a namespace.", "DECLARED_BY", declaredByKinds()),
	}
}

// enumLookup finds the generated names of one axis value.
func enumLookup(enums []rulesEnum) func(typeName, value string) (rulesEnumValue, error) {
	return func(typeName, value string) (rulesEnumValue, error) {
		for _, e := range enums {
			if e.Type != typeName {
				continue
			}
			for _, v := range e.Values {
				if v.Value == value {
					return v, nil
				}
			}
		}
		return rulesEnumValue{}, fmt.Errorf("no value %q in enum %s", value, typeName)
	}
}

// axisType is the generated enum type of each axis fact.
func axisType(axis string) string {
	return pascalName(axis)
}

func policyDocs() map[string]string {
	return map[string]string{
		"metric":            "counts toward a metric: viewer activity totals add it up",
		"sessionTotal":      "counts toward a stream session's totals",
		"streamTally":       "counts toward the live stream tallies of the platform it came from",
		"alertable":         "may drive an alert",
		"alertDefaultOn":    "drives an alert unless the streamer turns it off",
		"alwaysLogged":      "is written to the event log whatever the streamer selected",
		"logOffered":        "is offered to the streamer for the event log",
		"browserDefault":    "is pushed to a stream event subscriber that names no types",
		"wakesEngine":       "wakes a sleeping engine",
		"proxySubscription": "is one a platform proxy subscribes to on a sleeping engine's behalf",
	}
}

func (r eventRules) data(pkg string, d dialect, pick func(*rulesPolicy) *lowered) rulesData {
	data := rulesData{
		Source: eventRulesSource, Package: pkg, Version: r.RulesVersion, Enums: r.enums(),
		Kinds: r.busKinds(), Namespaces: r.Namespaces, Simulated: r.SimulatedSources,
		Retention: r.retention, Renames: r.Renames, FreshMs: r.freshnessMaxMs,
	}
	*pick(&data.Freshness) = lowerPredicate(r.freshnessPolicy, d)
	docs := policyDocs()
	for _, name := range sortedKeys(r.policies) {
		policy := rulesPolicy{Name: name, Doc: docs[name]}
		*pick(&policy) = lowerPredicate(r.policies[name], d)
		data.Policies = append(data.Policies, policy)
	}
	return data
}

// busKinds are the kind entries keyed by the spelling the bus carries, so a
// runtime without the rename functions classifies what is published today.
func (r eventRules) busKinds() []ruleKind {
	kinds := slices.Clone(r.Kinds)
	for i := range kinds {
		kinds[i].Type = r.busName(kinds[i].Type)
	}
	return kinds
}

func goDialect(lookup func(string, string) (rulesEnumValue, error)) dialect {
	access := func(fact string) string {
		spec := facts()[fact]
		if spec.onEntry {
			return "e." + spec.goField
		}
		return "f." + spec.goField
	}
	compare := func(fact string, spec factSpec, value string) string {
		if spec.kind == factPlatform {
			return access(fact) + " == " + strconv.Quote(value)
		}
		v, err := lookup(axisType(spec.axis), value)
		if err != nil {
			panic(err)
		}
		return access(fact) + " == " + v.GoConst
	}
	return dialect{
		bind:       func(name, expr string) string { return name + " := " + expr },
		and:        "&&",
		or:         "||",
		not:        func(operand string) string { return "!" + operand },
		policyCall: func(policy string) string { return goName(policy) + "(f)" },
		boolFact: func(fact string) string {
			if fact == "tallied" {
				return `e.TallyPlatform != ""`
			}
			return access(fact)
		},
		compare: compare,
		compareAny: func(fact string, spec factSpec, values []string) string {
			parts := make([]string, 0, len(values))
			for _, value := range values {
				parts = append(parts, compare(fact, spec, value))
			}
			return "(" + strings.Join(parts, " || ") + ")"
		},
		compareFacts: func(fact, otherFact string) string {
			return access(fact) + ` != "" && ` + access(fact) + " == " + access(otherFact)
		},
	}
}

func tsDialect() dialect {
	access := func(fact string) string {
		spec := facts()[fact]
		if spec.onEntry {
			return "e." + spec.tsField
		}
		return "f." + spec.tsField
	}
	compare := func(fact string, _ factSpec, value string) string {
		return access(fact) + " === " + strconv.Quote(value)
	}
	return dialect{
		bind:       func(name, expr string) string { return "const " + name + " = " + expr + ";" },
		and:        "&&",
		or:         "||",
		not:        func(operand string) string { return "!" + operand },
		policyCall: func(policy string) string { return policy + "(f)" },
		boolFact: func(fact string) string {
			if fact == "tallied" {
				return "e.tallyPlatform !== null"
			}
			return access(fact)
		},
		compare: compare,
		compareAny: func(fact string, spec factSpec, values []string) string {
			parts := make([]string, 0, len(values))
			for _, value := range values {
				parts = append(parts, compare(fact, spec, value))
			}
			return "(" + strings.Join(parts, " || ") + ")"
		},
		compareFacts: func(fact, otherFact string) string {
			return access(fact) + " !== null && " + access(fact) + " === " + access(otherFact)
		},
	}
}

func rustDialect(lookup func(string, string) (rulesEnumValue, error)) dialect {
	access := func(fact string) string {
		spec := facts()[fact]
		if spec.onEntry {
			return "e." + spec.rsField
		}
		return "f." + spec.rsField
	}
	variant := func(spec factSpec, value string) string {
		v, err := lookup(axisType(spec.axis), value)
		if err != nil {
			panic(err)
		}
		return axisType(spec.axis) + "::" + v.RsVariant
	}
	return dialect{
		bind:       func(name, expr string) string { return "let " + name + " = " + expr + ";" },
		and:        "&&",
		or:         "||",
		not:        func(operand string) string { return "!" + operand },
		policyCall: func(policy string) string { return rustFieldName(policy) + "(f)" },
		boolFact: func(fact string) string {
			if fact == "tallied" {
				return "e.tally_platform.is_some()"
			}
			return access(fact)
		},
		compare: func(fact string, spec factSpec, value string) string {
			switch {
			case spec.kind == factPlatform:
				return access(fact) + ".as_deref() == Some(" + strconv.Quote(value) + ")"
			case spec.optional:
				return access(fact) + " == Some(" + variant(spec, value) + ")"
			default:
				return access(fact) + " == " + variant(spec, value)
			}
		},
		compareAny: func(fact string, spec factSpec, values []string) string {
			parts := make([]string, 0, len(values))
			for _, value := range values {
				if spec.kind == factPlatform {
					parts = append(parts, strconv.Quote(value))
				} else {
					parts = append(parts, variant(spec, value))
				}
			}
			alternatives := strings.Join(parts, " | ")
			switch {
			case spec.kind == factPlatform:
				return "matches!(" + access(fact) + ".as_deref(), Some(" + alternatives + "))"
			case spec.optional:
				return "matches!(" + access(fact) + ", Some(" + alternatives + "))"
			default:
				return "matches!(" + access(fact) + ", " + alternatives + ")"
			}
		},
		compareFacts: func(fact, otherFact string) string {
			return access(fact) + ".is_some() && " + access(fact) + " == " + access(otherFact)
		},
	}
}

func templateFuncs(lookup func(string, string) (rulesEnumValue, error)) template.FuncMap {
	return template.FuncMap{
		"quote":  strconv.Quote,
		"goName": goName,
		"rsName": rustFieldName,
		"goConst": func(typeName, value string) (string, error) {
			v, err := lookup(typeName, value)
			return v.GoConst, err
		},
		"rsVariant": func(typeName, value string) (string, error) {
			v, err := lookup(typeName, value)
			return typeName + "::" + v.RsVariant, err
		},
		"quoteSegments": func(name string) string {
			segments := strings.Split(name, ".")
			quoted := make([]string, len(segments))
			for i, segment := range segments {
				quoted[i] = strconv.Quote(segment)
			}
			return "[" + strings.Join(quoted, ", ") + "]"
		},
		"rustPacked":   rustPacked,
		"rustPair":     rustPair,
		"snakeEntity":  func(entity string) string { return strings.ReplaceAll(entity, ".", "_") },
		"hasDotSuffix": func(prefix string) bool { return strings.HasSuffix(prefix, ".") },
	}
}

func executeRulesTemplate(name, source string, lookup func(string, string) (rulesEnumValue, error), data rulesData) ([]byte, error) {
	tmpl, err := template.New(name).Funcs(templateFuncs(lookup)).Parse(source)
	if err != nil {
		return nil, fmt.Errorf("parsing %s template: %w", name, err)
	}
	var out bytes.Buffer
	if err := tmpl.Execute(&out, data); err != nil {
		return nil, fmt.Errorf("executing %s template: %w", name, err)
	}
	return out.Bytes(), nil
}

// emitEventRulesGo writes the rules as Go in package pkg. The output differs
// between packages only in its package clause, so a copy emitted into another
// repository is the in-repo code.
func emitEventRulesGo(r eventRules, pkg string) ([]byte, error) {
	if !goPackageName.MatchString(pkg) {
		return nil, fmt.Errorf("%q is not a Go package name matching %s", pkg, goPackageName)
	}
	lookup := enumLookup(r.enums())
	data := r.data(pkg, goDialect(lookup), func(p *rulesPolicy) *lowered { return &p.Go })
	source, err := executeRulesTemplate("go", eventRulesGoTemplate, lookup, data)
	if err != nil {
		return nil, err
	}
	formatted, err := format.Source(source)
	if err != nil {
		return nil, fmt.Errorf("formatting generated Go: %w", err)
	}
	return formatted, nil
}

func emitEventRulesTS(r eventRules) ([]byte, error) {
	lookup := enumLookup(r.enums())
	data := r.data("", tsDialect(), func(p *rulesPolicy) *lowered { return &p.TS })
	return executeRulesTemplate("ts", eventRulesTSTemplate, lookup, data)
}

func emitEventRulesRust(r eventRules) ([]byte, error) {
	lookup := enumLookup(r.enums())
	data := r.data("", rustDialect(lookup), func(p *rulesPolicy) *lowered { return &p.Rust })
	rules, err := executeRulesTemplate("rust", eventRulesRustTemplate, lookup, data)
	if err != nil {
		return nil, err
	}
	renames, err := executeRulesTemplate("rust renames", eventRulesRenamesRustTemplate, lookup, data)
	if err != nil {
		return nil, err
	}
	return append(rules, renames...), nil
}

// rustPacked lays out the quoted words as rustfmt packs the short elements of
// an array: as many to a line as fit in rustMaxWidth columns, each line
// ending in a comma. The elements sit at indent spaces.
func rustPacked(indent int, words []string) string {
	var lines []string
	var line string
	for _, word := range words {
		item := strconv.Quote(word) + ","
		if line != "" && indent+len(line)+1+len(item) > rustMaxWidth {
			lines = append(lines, line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += item
	}
	lines = append(lines, line)
	pad := strings.Repeat(" ", indent)
	return pad + strings.Join(lines, "\n"+pad)
}
