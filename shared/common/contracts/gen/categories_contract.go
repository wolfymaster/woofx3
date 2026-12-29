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

// splitByModule is the one way a top category can be split other than by its
// own children: into the installed modules.
const splitByModule = "module"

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
// action or lookup can be (topics), how the pickers are laid out (categories),
// and which category each topic is shown in.
type categoryContract struct {
	Limits     categoryLimits `json:"limits"`
	Categories []category     `json:"categories"`
	Topics     []topic        `json:"topics"`
}

// categoryLimits are the most answers a picker puts in front of a person.
type categoryLimits struct {
	// FirstQuestion bounds the top categories of one kind.
	FirstQuestion int `json:"firstQuestion"`
	// Question bounds every deeper list.
	Question int `json:"question"`
}

type category struct {
	ID string `json:"id"`
	// Parent is empty on a top category.
	Parent string `json:"parent"`
	// Kind is set on a top category only; its descendants hold the same kind.
	Kind string `json:"kind"`
	// By is splitByModule on the top category that lists installed modules. Its
	// children are the groups a module with many entries is divided into.
	By    string `json:"by"`
	Label string `json:"label"`
	// Title is the category's heading where Label, an answer to a question,
	// does not read as one.
	Title    string `json:"title"`
	Question string `json:"question"`
	// Phrase says the category inside a sentence.
	Phrase string `json:"phrase"`
	Icon   string `json:"icon"`
}

type topic struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	// Category is the shared category the topic is shown in. Empty means none.
	Category string `json:"category"`
	// Group divides a module with many entries. Empty means no group.
	Group string `json:"group"`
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
	tops, err := c.validateCategories()
	if err != nil {
		return categoryContract{}, err
	}
	if err := c.validateTopics(tops, names); err != nil {
		return categoryContract{}, err
	}
	return c, nil
}

// validateCategories returns the top category of every category id.
func (c categoryContract) validateCategories() (map[string]category, error) {
	if c.Limits.FirstQuestion < 1 || c.Limits.Question < 1 {
		return nil, errors.New("limits: firstQuestion and question must be positive")
	}
	tops := map[string]category{}
	topsOfKind := map[string]int{}
	moduleTops := map[string]int{}
	children := map[string]int{}
	for i, cat := range c.Categories {
		key := fmt.Sprintf("categories[%d] (%s)", i, cat.ID)
		if !categoryIDPattern.MatchString(cat.ID) {
			return nil, fmt.Errorf("%s: id must match %s", key, categoryIDPattern)
		}
		if _, ok := tops[cat.ID]; ok {
			return nil, fmt.Errorf("%s: duplicate id", key)
		}
		for _, text := range []struct{ field, value string }{
			{"label", cat.Label}, {"question", cat.Question}, {"icon", cat.Icon},
		} {
			if strings.TrimSpace(text.value) == "" {
				return nil, fmt.Errorf("%s.%s: %w", key, text.field, errRequired)
			}
		}
		if cat.Parent != "" {
			// Parents come first, which also rules out a cycle.
			top, ok := tops[cat.Parent]
			if !ok {
				return nil, fmt.Errorf("%s: parent %q is not a category listed before it", key, cat.Parent)
			}
			if cat.Kind != "" || cat.By != "" {
				return nil, fmt.Errorf("%s: only a top category sets kind or by", key)
			}
			children[cat.Parent]++
			if children[cat.Parent] > c.Limits.Question {
				return nil, fmt.Errorf("%s: %q has more than %d categories", key, cat.Parent, c.Limits.Question)
			}
			tops[cat.ID] = top
			continue
		}
		if !slices.Contains(topicKinds(), cat.Kind) {
			return nil, fmt.Errorf("%s: kind %q is not one of %s", key, cat.Kind, strings.Join(topicKinds(), ", "))
		}
		if cat.By != "" && cat.By != splitByModule {
			return nil, fmt.Errorf("%s: by %q is not %q", key, cat.By, splitByModule)
		}
		if cat.By == splitByModule {
			moduleTops[cat.Kind]++
		}
		topsOfKind[cat.Kind]++
		if topsOfKind[cat.Kind] > c.Limits.FirstQuestion {
			return nil, fmt.Errorf("%s: more than %d top categories of kind %s", key, c.Limits.FirstQuestion, cat.Kind)
		}
		tops[cat.ID] = cat
	}
	for _, kind := range topicKinds() {
		if moduleTops[kind] != 1 {
			return nil, fmt.Errorf("categories: kind %s needs exactly one top category split by module, has %d", kind, moduleTops[kind])
		}
	}
	return tops, nil
}

func (c categoryContract) validateTopics(tops map[string]category, names topicNames) error {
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
		if strings.TrimSpace(t.Description) == "" {
			return fmt.Errorf("%s.description: %w", key, errRequired)
		}
		if !slices.Contains(topicKinds(), t.Kind) {
			return fmt.Errorf("%s: kind %q is not one of %s", key, t.Kind, strings.Join(topicKinds(), ", "))
		}
		if err := names.check(t); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		if t.Category != "" {
			top, ok := tops[t.Category]
			if !ok || top.Kind != t.Kind || top.By == splitByModule {
				return fmt.Errorf("%s: category %q is not a shared %s category", key, t.Category, t.Kind)
			}
		}
		if t.Group != "" {
			top, ok := tops[t.Group]
			if !ok || top.Kind != t.Kind || top.By != splitByModule || top.ID == t.Group {
				return fmt.Errorf("%s: group %q is not a %s group inside a module", key, t.Group, t.Kind)
			}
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
