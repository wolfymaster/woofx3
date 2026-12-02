package eventnames

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// visitor is handed the path and current value of each stored event name in a
// JSON document and answers the value to write, when it changes.
type visitor func(path, current string) (next string, changed bool, err error)

var errUnparseable = errors.New("not the expected JSON")

// encode writes JSON without escaping `<`, `>` and `&`, which json.Marshal
// would turn into \u00XX inside values it only means to copy.
func encode(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return string(bytes.TrimRight(buf.Bytes(), "\n")), nil
}

// eventAt reads the string at key in an object, leaving every other field
// alone. A missing or non-string value has no event to visit.
func eventAt(object map[string]json.RawMessage, key string) (string, bool) {
	raw, ok := object[key]
	if !ok {
		return "", false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}

func visitField(object map[string]json.RawMessage, key, path string, visit visitor) (bool, error) {
	current, ok := eventAt(object, key)
	if !ok {
		return false, nil
	}
	next, changed, err := visit(path, current)
	if err != nil || !changed {
		return false, err
	}
	encoded, err := encode(next)
	if err != nil {
		return false, err
	}
	object[key] = json.RawMessage(encoded)
	return true, nil
}

// rewriteTrigger visits `event` of a workflow trigger.
func rewriteTrigger(raw string, visit visitor) (string, bool, error) {
	var trigger map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &trigger); err != nil || trigger == nil {
		return "", false, fmt.Errorf("%w: %v", errUnparseable, err)
	}
	changed, err := visitField(trigger, "event", "trigger.event", visit)
	if err != nil || !changed {
		return raw, false, err
	}
	out, err := encode(trigger)
	return out, err == nil, err
}

// rewriteSteps visits `wait.event` of every step in a list of steps, the shape
// of both workflow steps and command actions. Parameters and templates are
// never read, so text that merely mentions an event name is left as it is.
func rewriteSteps(raw, column string, visit visitor) (string, bool, error) {
	var steps []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &steps); err != nil || steps == nil {
		return "", false, fmt.Errorf("%w: %v", errUnparseable, err)
	}
	touched := false
	for i, step := range steps {
		waitRaw, ok := step["wait"]
		if !ok {
			continue
		}
		var wait map[string]json.RawMessage
		if err := json.Unmarshal(waitRaw, &wait); err != nil || wait == nil {
			continue
		}
		changed, err := visitField(wait, "event", fmt.Sprintf("%s.%d.wait.event", column, i), visit)
		if err != nil {
			return "", false, err
		}
		if !changed {
			continue
		}
		encoded, err := encode(wait)
		if err != nil {
			return "", false, err
		}
		step["wait"] = json.RawMessage(encoded)
		touched = true
	}
	if !touched {
		return raw, false, nil
	}
	out, err := encode(steps)
	return out, err == nil, err
}

var selectionLists = []string{"shown", "hidden"}

// rewriteSelection visits every name in the `shown` and `hidden` lists of the
// event log selection. The lists are sets: a name that lands beside its own
// canonical spelling collapses into one entry.
func rewriteSelection(raw string, visit visitor) (string, bool, error) {
	var selection map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &selection); err != nil || selection == nil {
		return "", false, fmt.Errorf("%w: %v", errUnparseable, err)
	}
	touched := false
	for _, list := range selectionLists {
		listRaw, ok := selection[list]
		if !ok {
			continue
		}
		var names []string
		if err := json.Unmarshal(listRaw, &names); err != nil {
			return "", false, fmt.Errorf("%w: %s: %v", errUnparseable, list, err)
		}
		out := make([]string, 0, len(names))
		seen := map[string]bool{}
		changedList := false
		for _, name := range names {
			next, changed, err := visit(list, name)
			if err != nil {
				return "", false, err
			}
			if changed {
				name, changedList = next, true
			}
			if seen[name] {
				changedList = true
				continue
			}
			seen[name] = true
			out = append(out, name)
		}
		if !changedList {
			continue
		}
		encoded, err := encode(out)
		if err != nil {
			return "", false, err
		}
		selection[list] = json.RawMessage(encoded)
		touched = true
	}
	if !touched {
		return raw, false, nil
	}
	out, err := encode(selection)
	return out, err == nil, err
}
