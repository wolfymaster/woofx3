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

// What a category can list in place of groups of its own.
const (
	// splitByModule lists the installed modules, each divided into groups.
	splitByModule = "module"
	// splitByResourceKind lists the kinds of thing a person can make.
	splitByResourceKind = "resourceKind"
)

// The kinds a topic can be. A manifest declares only triggers and actions: a
// lookup is an action that reads something for the steps after it.
const (
	topicTrigger = "trigger"
	topicAction  = "action"
	topicLookup  = "lookup"
)

func topicKinds() []string {
	return []string{topicTrigger, topicAction, topicLookup}
}

var categoryIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)

// categoryContract is shared/common/contracts/categories.json: what a trigger,
// action or lookup can be (topics), what each of those is about (groups), and
// which first answer a group is found behind (categories).
type categoryContract struct {
	Limits categoryLimits `json:"limits"`
	Groups []topicGroup   `json:"groups"`
	// Fallback is the group of an entry nothing else places.
	Fallback   string     `json:"fallback"`
	Categories []category `json:"categories"`
	Topics     []topic    `json:"topics"`
}

// categoryLimits are the most answers a picker puts in front of a person.
type categoryLimits struct {
	// FirstQuestion bounds the categories of one kind.
	FirstQuestion int `json:"firstQuestion"`
	// Question bounds every deeper list. Entries within it are shown together
	// under their groups; past it the group is asked for first.
	Question int `json:"question"`
}

// topicGroup is what entries are about. The same groups divide a shared
// category and a module.
type topicGroup struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Icon  string `json:"icon"`
}

type category struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Groups are the ones found behind this category. Set when By is not.
	Groups []string `json:"groups"`
	// By is splitByModule or splitByResourceKind.
	By    string `json:"by"`
	Label string `json:"label"`
	// Phrase says the category inside a sentence.
	Phrase string `json:"phrase"`
	Icon   string `json:"icon"`
}

type topic struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	// Group is empty when an entry goes with the kind of thing it works on.
	Group string `json:"group"`
}

// isShared reports whether an entry of the topic can also be found outside its
// module: always for one that goes with a kind of thing.
func (c categoryContract) isShared(t topic) bool {
	return t.Group == "" || slices.ContainsFunc(c.Categories, func(cat category) bool {
		return cat.Kind == t.Kind && slices.Contains(cat.Groups, t.Group)
	})
}

// topicNames is what topic ids are checked against, so a topic never coins a
// second word for something another contract already names.
type topicNames struct {
	events         []string
	gatewayActions []string
}

func parseCategories(raw []byte, names topicNames) (categoryContract, error) {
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
	if err := c.validateCategories(); err != nil {
		return categoryContract{}, err
	}
	if err := c.validateTopics(names); err != nil {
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
	return slices.ContainsFunc(c.Groups, func(g topicGroup) bool { return g.ID == id })
}

func (c categoryContract) validateGroups() error {
	if c.Limits.FirstQuestion < 1 || c.Limits.Question < 1 {
		return errors.New("limits: firstQuestion and question must be positive")
	}
	seen := map[string]bool{}
	for i, g := range c.Groups {
		key := fmt.Sprintf("groups[%d] (%s)", i, g.ID)
		if !categoryIDPattern.MatchString(g.ID) {
			return fmt.Errorf("%s: id must match %s", key, categoryIDPattern)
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

func (c categoryContract) validateCategories() error {
	seen := map[string]bool{}
	ofKind := map[string]int{}
	splits := map[string]int{}
	// The category a group is behind, by kind: a second one would leave an entry
	// with two places.
	behind := map[string]string{}
	for i, cat := range c.Categories {
		key := fmt.Sprintf("categories[%d] (%s)", i, cat.ID)
		if !categoryIDPattern.MatchString(cat.ID) {
			return fmt.Errorf("%s: id must match %s", key, categoryIDPattern)
		}
		if seen[cat.ID] {
			return fmt.Errorf("%s: duplicate id", key)
		}
		seen[cat.ID] = true
		if err := requireTexts(key, requiredText{"label", cat.Label}, requiredText{"phrase", cat.Phrase}, requiredText{"icon", cat.Icon}); err != nil {
			return err
		}
		if !slices.Contains(topicKinds(), cat.Kind) {
			return fmt.Errorf("%s: kind %q is not one of %s", key, cat.Kind, strings.Join(topicKinds(), ", "))
		}
		ofKind[cat.Kind]++
		if ofKind[cat.Kind] > c.Limits.FirstQuestion {
			return fmt.Errorf("%s: more than %d categories of kind %s", key, c.Limits.FirstQuestion, cat.Kind)
		}
		switch cat.By {
		case "":
			if len(cat.Groups) == 0 {
				return fmt.Errorf("%s: needs groups or by", key)
			}
		case splitByModule, splitByResourceKind:
			if len(cat.Groups) > 0 {
				return fmt.Errorf("%s: sets both groups and by", key)
			}
			splits[cat.Kind+cat.By]++
		default:
			return fmt.Errorf("%s: by %q is not %q or %q", key, cat.By, splitByModule, splitByResourceKind)
		}
		if len(cat.Groups) > c.Limits.Question {
			return fmt.Errorf("%s: more than %d groups", key, c.Limits.Question)
		}
		for _, group := range cat.Groups {
			if !c.hasGroup(group) {
				return fmt.Errorf("%s: %q is not a group", key, group)
			}
			if other, ok := behind[cat.Kind+group]; ok {
				return fmt.Errorf("%s: group %q is already in %q", key, group, other)
			}
			behind[cat.Kind+group] = cat.ID
		}
	}
	for _, kind := range topicKinds() {
		for _, by := range []string{splitByModule, splitByResourceKind} {
			if splits[kind+by] != 1 {
				return fmt.Errorf("categories: kind %s needs exactly one category by %s, has %d", kind, by, splits[kind+by])
			}
		}
	}
	return nil
}

func (c categoryContract) validateTopics(names topicNames) error {
	if len(c.Topics) == 0 {
		return fmt.Errorf("topics: %w", errRequired)
	}
	seen := map[string]bool{}
	for i, t := range c.Topics {
		key := fmt.Sprintf("topics[%d] (%s)", i, t.ID)
		if !categoryIDPattern.MatchString(t.ID) {
			return fmt.Errorf("%s: id must match %s", key, categoryIDPattern)
		}
		if seen[t.ID] {
			return fmt.Errorf("%s: duplicate id", key)
		}
		seen[t.ID] = true
		if err := requireTexts(key, requiredText{"description", t.Description}); err != nil {
			return err
		}
		if !slices.Contains(topicKinds(), t.Kind) {
			return fmt.Errorf("%s: kind %q is not one of %s", key, t.Kind, strings.Join(topicKinds(), ", "))
		}
		if err := names.check(t); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		if t.Group != "" && !c.hasGroup(t.Group) {
			return fmt.Errorf("%s: %q is not a group", key, t.Group)
		}
	}
	return nil
}

// check holds a trigger topic to the event contract: it is one event's type,
// or the namespace the events it covers share. An action topic in a namespace
// of the platform gateway is one of the gateway's action ids.
func (n topicNames) check(t topic) error {
	switch t.Kind {
	case topicTrigger:
		for _, event := range n.events {
			if event == t.ID || strings.HasPrefix(event, t.ID+".") {
				return nil
			}
		}
		return errors.New("a trigger topic must be an event type or a namespace of event types")
	case topicAction:
		if slices.Contains(n.gatewayActions, t.ID) {
			return nil
		}
		namespace, _, _ := strings.Cut(t.ID, ".")
		for _, action := range n.gatewayActions {
			if strings.HasPrefix(action, namespace+".") {
				return fmt.Errorf("%q is a platform gateway namespace, so the topic must be one of its action ids", namespace)
			}
		}
	}
	return nil
}
