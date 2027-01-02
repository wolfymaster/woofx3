package services

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	client "github.com/wolfymaster/woofx3/clients/db"
	"github.com/wolfymaster/woofx3/db/database/models"
)

// waitingModule is one removed module an item cannot run without, as
// waiting_for stores it. Name is what the module was called.
type waitingModule struct {
	ModuleID string `json:"moduleId"`
	Name     string `json:"name"`
}

// keptItem is one module workflow another workflow stands in for, as
// workflow_definitions.kept_from stores it.
type keptItem struct {
	ModuleID   string `json:"moduleId"`
	ManifestID string `json:"manifestId"`
	// ModuleContent is the module's own version, in the form of
	// WorkflowDefinition.ModuleContent.
	ModuleContent string `json:"moduleContent"`
	// Joined is set once the workflow also holds the steps of another, which
	// the module's version would drop.
	Joined bool `json:"joined,omitempty"`
}

// decodeList reads a JSON array column whose empty value is "".
func decodeList[T any](column, text string) ([]T, error) {
	if text == "" {
		return nil, nil
	}
	var list []T
	if err := json.Unmarshal([]byte(text), &list); err != nil {
		return nil, fmt.Errorf("read %s: %w", column, err)
	}
	return list, nil
}

func encodeList[T any](column string, list []T) (string, error) {
	if len(list) == 0 {
		return "", nil
	}
	written, err := json.Marshal(list)
	if err != nil {
		return "", fmt.Errorf("write %s: %w", column, err)
	}
	return string(written), nil
}

// waitingProtos is waiting_for on the wire. Text that cannot be read still
// keeps the item off, so it is named after nothing rather than dropped.
func waitingProtos(waitingFor string) []*client.WaitingModule {
	list, err := decodeList[waitingModule]("waiting_for", waitingFor)
	if err != nil {
		return []*client.WaitingModule{{}}
	}
	protos := make([]*client.WaitingModule, len(list))
	for i, module := range list {
		protos[i] = &client.WaitingModule{ModuleId: module.ModuleID, Name: module.Name}
	}
	return protos
}

// waitFor adds a module to waiting_for.
func waitFor(waitingFor, moduleID, name string) (string, error) {
	list, err := decodeList[waitingModule]("waiting_for", waitingFor)
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(list, func(m waitingModule) bool { return m.ModuleID == moduleID }) {
		return waitingFor, nil
	}
	return encodeList("waiting_for", append(list, waitingModule{ModuleID: moduleID, Name: name}))
}

// stopWaitingFor takes a module out of waiting_for.
func stopWaitingFor(waitingFor, moduleID string) (string, error) {
	list, err := decodeList[waitingModule]("waiting_for", waitingFor)
	if err != nil {
		return "", err
	}
	return encodeList("waiting_for", slices.DeleteFunc(list, func(m waitingModule) bool { return m.ModuleID == moduleID }))
}

// stillWaiting is waiting_for without the modules the item no longer uses, for
// an item whose trigger or steps just changed.
func stillWaiting(waitingFor, stepsJSON, triggerJSON string) (string, error) {
	list, err := decodeList[waitingModule]("waiting_for", waitingFor)
	if err != nil {
		return "", err
	}
	var needed []waitingModule
	for _, module := range list {
		use, err := findModuleUse(module.ModuleID, stepsJSON, triggerJSON)
		if err != nil {
			return "", err
		}
		if use.needed() {
			needed = append(needed, module)
		}
	}
	return encodeList("waiting_for", needed)
}

// moduleUse is what a workflow's trigger and steps use of one module.
type moduleUse struct {
	trigger    bool
	stepIDs    []string
	totalSteps int
	widgets    int
	fileKeys   []string
}

// needed reports whether the workflow cannot run without the module. A widget
// is not enough: an alert plays without one that is gone.
func (u moduleUse) needed() bool {
	return u.trigger || len(u.stepIDs) > 0
}

func (u moduleUse) any() bool {
	return u.needed() || u.widgets > 0 || len(u.fileKeys) > 0
}

// findModuleUse reads what a workflow uses of the module moduleID.
func findModuleUse(moduleID, stepsJSON, triggerJSON string) (moduleUse, error) {
	var use moduleUse
	tasks, err := decodeMergeTasks(stepsJSON)
	if err != nil {
		return use, err
	}
	var trigger map[string]any
	if triggerJSON != "" {
		if err := json.Unmarshal([]byte(triggerJSON), &trigger); err != nil {
			return use, fmt.Errorf("read trigger: %w", err)
		}
	}
	use.totalSteps = len(tasks)
	ref, _ := trigger["$ref"].(string)
	use.trigger = isOfModule(moduleID, ref)
	for _, task := range tasks {
		ref, _ := task["$ref"].(string)
		function, _ := task["function"].(string)
		if isOfModule(moduleID, ref) || isOfModule(moduleID, function) {
			use.stepIDs = append(use.stepIDs, taskID(task))
		}
	}

	files := moduleFilePattern(moduleID)
	widgetPrefix := moduleID + ":widget:"
	walkStrings(tasks, func(key, text string) {
		if (key == "widget" || key == "widgetCanonicalId") && strings.HasPrefix(text, widgetPrefix) {
			use.widgets++
		}
		for _, found := range files.FindAllString(text, -1) {
			if !slices.Contains(use.fileKeys, found) {
				use.fileKeys = append(use.fileKeys, found)
			}
		}
	})
	return use, nil
}

// isOfModule reports whether a canonical id names a resource of the module.
func isOfModule(moduleID, canonicalID string) bool {
	return strings.HasPrefix(canonicalID, moduleID+":")
}

// moduleFilePattern matches the repository keys of a module's files inside a
// text: the whole of `${woofx3_asset_url:<key>}`, or the end of a file's URL.
func moduleFilePattern(moduleID string) *regexp.Regexp {
	return regexp.MustCompile(`modules/` + regexp.QuoteMeta(moduleID) + `/[^}"'?#\\]+`)
}

// walkStrings calls visit for every string at any depth of value, with the
// object key it is under.
func walkStrings(value any, visit func(key, text string)) {
	var walk func(key string, value any)
	walk = func(key string, value any) {
		switch typed := value.(type) {
		case string:
			visit(key, typed)
		case []mergeTask:
			for _, item := range typed {
				walk(key, item)
			}
		case []any:
			for _, item := range typed {
				walk(key, item)
			}
		case map[string]any:
			for name, item := range typed {
				walk(name, item)
			}
		}
	}
	walk("", value)
}

// withoutSteps takes the steps with ids in gone out of a workflow: what waited
// for one waits for what it waited for. ok is false when that would leave no
// step, or a step that reads what a gone one produced or decides.
func withoutSteps(stepsJSON string, gone []string) (written string, ok bool, err error) {
	tasks, err := decodeMergeTasks(stepsJSON)
	if err != nil {
		return "", false, err
	}
	waitsFor := make(map[string][]string, len(gone))
	exported := make(map[string]bool)
	var kept []mergeTask
	for _, task := range tasks {
		if !slices.Contains(gone, taskID(task)) {
			kept = append(kept, task)
			continue
		}
		if len(stringList(task["onTrue"]))+len(stringList(task["onFalse"])) > 0 {
			return "", false, nil
		}
		waitsFor[taskID(task)] = stringList(task["dependsOn"])
		for name := range exportsOf(task) {
			exported[name] = true
		}
	}
	if len(kept) == 0 {
		return "", false, nil
	}

	readsGone := false
	walkStrings(kept, func(_, text string) {
		for _, expression := range expressionPattern.FindAllString(text, -1) {
			for _, match := range expressionWord.FindAllStringSubmatch(expression, -1) {
				readsGone = readsGone || slices.Contains(gone, match[1]) || exported[match[1]]
			}
		}
	})
	if readsGone {
		return "", false, nil
	}

	for _, task := range kept {
		for _, key := range [...]string{"onTrue", "onFalse"} {
			if _, set := task[key]; set {
				task[key] = slices.DeleteFunc(stringList(task[key]), func(id string) bool { return slices.Contains(gone, id) })
			}
		}
		if _, set := task["dependsOn"]; set {
			task["dependsOn"] = resolveWaits(stringList(task["dependsOn"]), waitsFor)
		}
	}
	raw, err := json.Marshal(kept)
	if err != nil {
		return "", false, fmt.Errorf("write steps: %w", err)
	}
	return string(raw), true, nil
}

// expressionWord is a name an expression reads: a step, or a step's export. A
// field after a dot is neither.
var expressionWord = regexp.MustCompile(`(?:^|[^.\w-])([\w-]+)`)

// resolveWaits replaces each id that waitsFor names with the ids it waited for,
// however many gone steps are in a row.
func resolveWaits(ids []string, waitsFor map[string][]string) []string {
	resolved := []string{}
	visited := make(map[string]bool)
	var add func(id string)
	add = func(id string) {
		if visited[id] {
			return
		}
		visited[id] = true
		before, gone := waitsFor[id]
		if !gone {
			resolved = append(resolved, id)
			return
		}
		for _, earlier := range before {
			add(earlier)
		}
	}
	for _, id := range ids {
		add(id)
	}
	return resolved
}

// withCopiedFiles points a workflow's steps at copies of a module's files.
func withCopiedFiles(stepsJSON, moduleID string, copies map[string]string) (string, error) {
	tasks, err := decodeMergeTasks(stepsJSON)
	if err != nil {
		return "", err
	}
	files := moduleFilePattern(moduleID)
	var missing string
	replaced := replaceStrings(tasks, func(text string) string {
		return files.ReplaceAllStringFunc(text, func(key string) string {
			to, ok := copies[key]
			if !ok {
				missing = key
			}
			return to
		})
	})
	if missing != "" {
		return "", fmt.Errorf("the module's file %q was not copied", missing)
	}
	raw, err := json.Marshal(replaced)
	if err != nil {
		return "", fmt.Errorf("write steps: %w", err)
	}
	return string(raw), nil
}

func replaceStrings(value any, replace func(string) string) any {
	switch typed := value.(type) {
	case string:
		return replace(typed)
	case []mergeTask:
		for i, item := range typed {
			for key, field := range item {
				typed[i][key] = replaceStrings(field, replace)
			}
		}
	case []any:
		for i, item := range typed {
			typed[i] = replaceStrings(item, replace)
		}
	case map[string]any:
		for key, item := range typed {
			typed[key] = replaceStrings(item, replace)
		}
	}
	return value
}

// joinKept is what the survivor of a merge stands in for: everything any
// member did, none of which can be swapped back on its own any more.
func joinKept(members []*models.WorkflowDefinition) (string, error) {
	var all []keptItem
	for _, member := range members {
		kept, err := decodeList[keptItem]("kept_from", member.KeptFrom)
		if err != nil {
			return "", fmt.Errorf("workflow %s: %w", member.ID, err)
		}
		for _, item := range kept {
			item.Joined = true
			all = append(all, item)
		}
	}
	return encodeList("kept_from", all)
}
