package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// categoriesSource is the contract's path from the repository root, as the
// generated files name it.
const categoriesSource = "shared/common/contracts/categories.json"

// What a shelf can list in place of groups of its own.
const (
	// splitByModule lists the installed modules, each divided into groups.
	splitByModule = "module"
	// splitByResourceKind lists the kinds of thing a person can make.
	splitByResourceKind = "resourceKind"
)

// The kinds an entry can be. A manifest declares only triggers and actions: a
// lookup is an action that reads something for the steps after it.
const (
	entryTrigger = "trigger"
	entryAction  = "action"
	entryLookup  = "lookup"
)

func entryKinds() []string {
	return []string{entryTrigger, entryAction, entryLookup}
}

var idPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)

// categoryContract is shared/common/contracts/categories.json: what a trigger,
// action or lookup can be (categories), what each of those is about (groups), and
// which first answer a group is found behind (shelves).
type categoryContract struct {
	Limits categoryLimits  `json:"limits"`
	Groups []categoryGroup `json:"groups"`
	// Fallback is the group of an entry nothing else places.
	Fallback   string     `json:"fallback"`
	Shelves    []shelf    `json:"shelves"`
	Categories []category `json:"categories"`
}

// categoryLimits are the most answers a picker puts in front of a person.
type categoryLimits struct {
	// FirstQuestion bounds the shelves of one kind.
	FirstQuestion int `json:"firstQuestion"`
	// Question bounds every deeper list. Entries within it are shown together
	// under their groups; past it the group is asked for first.
	Question int `json:"question"`
}

// categoryGroup is what entries are about. The same groups divide a shared
// shelf and a module.
type categoryGroup struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Icon  string `json:"icon"`
}

type shelf struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Groups are the ones found on this shelf. Set when By is not.
	Groups []string `json:"groups"`
	// By is splitByModule or splitByResourceKind.
	By    string `json:"by"`
	Label string `json:"label"`
	// Phrase says the shelf inside a sentence.
	Phrase string `json:"phrase"`
	Icon   string `json:"icon"`
}

type category struct {
	ID string `json:"id"`
	// Kinds are what an entry of the category can be.
	Kinds       []string `json:"kinds"`
	Description string   `json:"description"`
	Group       string   `json:"group"`
}

// sharedKinds lists which of the category's kinds can also be found outside their
// module.
func (c categoryContract) sharedKinds(t category) []string {
	var shared []string
	for _, kind := range t.Kinds {
		if slices.ContainsFunc(c.Shelves, func(s shelf) bool {
			return s.Kind == kind && slices.Contains(s.Groups, t.Group)
		}) {
			shared = append(shared, kind)
		}
	}
	return shared
}

// categoryNames is what category ids are checked against, so a category never coins a
// second word for something another contract already names.
type categoryNames struct {
	events         []string
	gatewayActions []string
}

func parseCategories(raw []byte, names categoryNames) (categoryContract, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var c categoryContract
	if err := decoder.Decode(&c); err != nil {
		return categoryContract{}, fmt.Errorf("decoding: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return categoryContract{}, errors.New("decoding: trailing data after the contract object")
	}
	if err := c.validateGroups(); err != nil {
		return categoryContract{}, err
	}
	if err := c.validateShelves(); err != nil {
		return categoryContract{}, err
	}
	if err := c.validateCategories(names); err != nil {
		return categoryContract{}, err
	}
	return c, nil
}

type requiredText struct{ field, value string }

func requireTexts(key string, texts ...requiredText) error {
	for _, text := range texts {
		if strings.TrimSpace(text.value) == "" {
			return fmt.Errorf("%s.%s: %w", key, text.field, errRequired)
		}
	}
	return nil
}

func (c categoryContract) hasGroup(id string) bool {
	return slices.ContainsFunc(c.Groups, func(g categoryGroup) bool { return g.ID == id })
}

func (c categoryContract) validateGroups() error {
	if c.Limits.FirstQuestion < 1 || c.Limits.Question < 1 {
		return errors.New("limits: firstQuestion and question must be positive")
	}
	seen := map[string]bool{}
	for i, g := range c.Groups {
		key := fmt.Sprintf("groups[%d] (%s)", i, g.ID)
		if !idPattern.MatchString(g.ID) {
			return fmt.Errorf("%s: id must match %s", key, idPattern)
		}
		if seen[g.ID] {
			return fmt.Errorf("%s: duplicate id", key)
		}
		seen[g.ID] = true
		if err := requireTexts(key, requiredText{"label", g.Label}, requiredText{"icon", g.Icon}); err != nil {
			return err
		}
	}
	if !seen[c.Fallback] {
		return fmt.Errorf("fallback: %q is not a group", c.Fallback)
	}
	return nil
}

func (c categoryContract) validateShelves() error {
	seen := map[string]bool{}
	ofKind := map[string]int{}
	splits := map[string]int{}
	// The shelf a group is on, by kind: a second one would leave an entry
	// with two places.
	behind := map[string]string{}
	for i, s := range c.Shelves {
		key := fmt.Sprintf("shelves[%d] (%s)", i, s.ID)
		if !idPattern.MatchString(s.ID) {
			return fmt.Errorf("%s: id must match %s", key, idPattern)
		}
		if seen[s.ID] {
			return fmt.Errorf("%s: duplicate id", key)
		}
		seen[s.ID] = true
		if err := requireTexts(key, requiredText{"label", s.Label}, requiredText{"phrase", s.Phrase}, requiredText{"icon", s.Icon}); err != nil {
			return err
		}
		if !slices.Contains(entryKinds(), s.Kind) {
			return fmt.Errorf("%s: kind %q is not one of %s", key, s.Kind, strings.Join(entryKinds(), ", "))
		}
		ofKind[s.Kind]++
		if ofKind[s.Kind] > c.Limits.FirstQuestion {
			return fmt.Errorf("%s: more than %d shelves of kind %s", key, c.Limits.FirstQuestion, s.Kind)
		}
		switch s.By {
		case "":
			if len(s.Groups) == 0 {
				return fmt.Errorf("%s: needs groups or by", key)
			}
		case splitByModule, splitByResourceKind:
			if len(s.Groups) > 0 {
				return fmt.Errorf("%s: sets both groups and by", key)
			}
			splits[s.Kind+s.By]++
		default:
			return fmt.Errorf("%s: by %q is not %q or %q", key, s.By, splitByModule, splitByResourceKind)
		}
		if len(s.Groups) > c.Limits.Question {
			return fmt.Errorf("%s: more than %d groups", key, c.Limits.Question)
		}
		for _, group := range s.Groups {
			if !c.hasGroup(group) {
				return fmt.Errorf("%s: %q is not a group", key, group)
			}
			if other, ok := behind[s.Kind+group]; ok {
				return fmt.Errorf("%s: group %q is already in %q", key, group, other)
			}
			behind[s.Kind+group] = s.ID
		}
	}
	for _, kind := range entryKinds() {
		for _, by := range []string{splitByModule, splitByResourceKind} {
			if splits[kind+by] != 1 {
				return fmt.Errorf("shelves: kind %s needs exactly one shelf by %s, has %d", kind, by, splits[kind+by])
			}
		}
	}
	return nil
}

func (c categoryContract) validateCategories(names categoryNames) error {
	if len(c.Categories) == 0 {
		return fmt.Errorf("categories: %w", errRequired)
	}
	seen := map[string]bool{}
	for i, t := range c.Categories {
		key := fmt.Sprintf("categories[%d] (%s)", i, t.ID)
		if !idPattern.MatchString(t.ID) {
			return fmt.Errorf("%s: id must match %s", key, idPattern)
		}
		if seen[t.ID] {
			return fmt.Errorf("%s: duplicate id", key)
		}
		seen[t.ID] = true
		if err := requireTexts(key, requiredText{"description", t.Description}); err != nil {
			return err
		}
		if len(t.Kinds) == 0 {
			return fmt.Errorf("%s.kinds: %w", key, errRequired)
		}
		for i, kind := range t.Kinds {
			if !slices.Contains(entryKinds(), kind) {
				return fmt.Errorf("%s: kind %q is not one of %s", key, kind, strings.Join(entryKinds(), ", "))
			}
			if slices.Contains(t.Kinds[:i], kind) {
				return fmt.Errorf("%s: kind %q is listed twice", key, kind)
			}
		}
		if err := names.check(t); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		if !c.hasGroup(t.Group) {
			return fmt.Errorf("%s: %q is not a group", key, t.Group)
		}
	}
	return nil
}

// check keeps a category from coining a second word for something another contract
// names. A trigger category in a namespace of the event contract is one event's type,
// or the namespace the events it covers share. An action category in a namespace of
// the platform gateway is one of the gateway's action ids. Outside those namespaces a
// category names what several modules' own events or actions have in common.
func (n categoryNames) check(t category) error {
	namespace, _, _ := strings.Cut(t.ID, ".")
	covers := func(name string) bool { return name == t.ID || strings.HasPrefix(name, t.ID+".") }
	shares := func(name string) bool { return strings.HasPrefix(name, namespace+".") }
	if slices.Contains(t.Kinds, entryTrigger) && !slices.ContainsFunc(n.events, covers) && slices.ContainsFunc(n.events, shares) {
		return fmt.Errorf("%q is an event namespace, so the category must be an event type or a namespace of event types", namespace)
	}
	if slices.Contains(t.Kinds, entryAction) && !slices.Contains(n.gatewayActions, t.ID) && slices.ContainsFunc(n.gatewayActions, shares) {
		return fmt.Errorf("%q is a platform gateway namespace, so the category must be one of its action ids", namespace)
	}
	return nil
}
