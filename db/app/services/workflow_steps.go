package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// errNotMergeable marks a workflow whose steps can't be appended to as one list.
var errNotMergeable = errors.New("steps do not read as one list")

type mergeTask = map[string]any

func decodeMergeTasks(stepsJSON string) ([]mergeTask, error) {
	decoder := json.NewDecoder(strings.NewReader(stepsJSON))
	// Keeps numbers as written, since these tasks are written straight back.
	decoder.UseNumber()
	var tasks []mergeTask
	if err := decoder.Decode(&tasks); err != nil {
		return nil, fmt.Errorf("read steps: %w", err)
	}
	return tasks, nil
}

func stringList(value any) []string {
	items, _ := value.([]any)
	list := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			list = append(list, text)
		}
	}
	return list
}

func taskID(task mergeTask) string {
	id, _ := task["id"].(string)
	return id
}

// topLevelEnds returns the first and last tasks of the list outside any condition's
// branches, or errNotMergeable when those tasks aren't a single chain, since there
// would be no one place to attach the next workflow's steps.
func topLevelEnds(tasks []mergeTask) (first, last mergeTask, err error) {
	inBranch := map[string]bool{}
	for _, task := range tasks {
		for _, id := range append(stringList(task["onTrue"]), stringList(task["onFalse"])...) {
			inBranch[id] = true
		}
	}
	dependedOn := map[string]bool{}
	for _, task := range tasks {
		if inBranch[taskID(task)] {
			continue
		}
		depends := stringList(task["dependsOn"])
		if len(depends) > 1 {
			return nil, nil, errNotMergeable
		}
		if len(depends) == 0 {
			if first != nil {
				return nil, nil, errNotMergeable
			}
			first = task
			continue
		}
		dependedOn[depends[0]] = true
	}
	for _, task := range tasks {
		if inBranch[taskID(task)] || dependedOn[taskID(task)] {
			continue
		}
		if last != nil {
			return nil, nil, errNotMergeable
		}
		last = task
	}
	if first == nil || last == nil {
		return nil, nil, errNotMergeable
	}
	return first, last, nil
}

var expressionPattern = regexp.MustCompile(`\$\{[^{}]*\}`)

// renameReferences rewrites step ids inside every `${...}` expression under value.
// An id after a dot (`trigger.data.step_1`) is a field name, not a step.
func renameReferences(value any, renames map[string]string) any {
	switch typed := value.(type) {
	case string:
		return expressionPattern.ReplaceAllStringFunc(typed, func(expression string) string {
			for from, to := range renames {
				pattern := regexp.MustCompile(`(^|[^.\w-])` + regexp.QuoteMeta(from) + `($|[^\w-])`)
				expression = pattern.ReplaceAllString(expression, "${1}"+to+"${2}")
			}
			return expression
		})
	case []any:
		for index, item := range typed {
			typed[index] = renameReferences(item, renames)
		}
		return typed
	case map[string]any:
		for key, item := range typed {
			typed[key] = renameReferences(item, renames)
		}
		return typed
	}
	return value
}

// appendTasks adds next's tasks after merged's so they start once merged's finish,
// renaming any step id already taken, along with everything pointing at it.
func appendTasks(merged, next []mergeTask) ([]mergeTask, error) {
	if len(next) == 0 {
		return merged, nil
	}
	first, _, err := topLevelEnds(next)
	if err != nil {
		return nil, err
	}
	var last mergeTask
	if len(merged) > 0 {
		if _, last, err = topLevelEnds(merged); err != nil {
			return nil, err
		}
	}

	taken := map[string]bool{}
	exported := map[string]bool{}
	for _, task := range merged {
		taken[taskID(task)] = true
		for name := range exportsOf(task) {
			exported[name] = true
		}
	}
	for _, task := range next {
		for name := range exportsOf(task) {
			if exported[name] {
				return nil, fmt.Errorf("%w: both export %q", errNotMergeable, name)
			}
		}
	}

	renames := map[string]string{}
	for _, task := range next {
		id := taskID(task)
		if !taken[id] {
			continue
		}
		candidate := ""
		for suffix := 2; candidate == "" || taken[candidate]; suffix++ {
			candidate = id + "_" + strconv.Itoa(suffix)
		}
		renames[id] = candidate
		taken[candidate] = true
	}
	renamed := func(id string) string {
		if to, ok := renames[id]; ok {
			return to
		}
		return id
	}
	for _, task := range next {
		id := taskID(task)
		for key, value := range task {
			switch key {
			case "id":
			case "dependsOn", "onTrue", "onFalse":
				items := stringList(value)
				list := make([]any, 0, len(items))
				for _, item := range items {
					list = append(list, renamed(item))
				}
				task[key] = list
			default:
				task[key] = renameReferences(value, renames)
			}
		}
		task["id"] = renamed(id)
	}
	if last != nil {
		first["dependsOn"] = []any{taskID(last)}
	}
	return append(merged, next...), nil
}

func exportsOf(task mergeTask) map[string]any {
	exports, _ := task["exports"].(map[string]any)
	return exports
}
