package eventnames

import (
	"slices"
	"strings"
	"unicode"

	"github.com/wolfymaster/woofx3/common/eventrules"
)

func hasWildcard(subject string) bool {
	return slices.ContainsFunc(strings.Split(subject, "."), func(token string) bool { return token == "*" || token == ">" })
}

// isSlug is the rule for a command's subject segment: lowercase, and none of
// "." "*" ">" or whitespace.
func isSlug(segment string) bool {
	return segment != "" && segment == strings.ToLower(segment) && !strings.ContainsFunc(segment, func(r rune) bool {
		return r == '.' || r == '*' || r == '>' || r == '\uFEFF' || unicode.IsSpace(r)
	})
}

func isOutboxSegment(segment string) bool {
	if segment == "" || segment[0] < 'a' || segment[0] > 'z' {
		return false
	}
	return !strings.ContainsFunc(segment, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_'
	})
}

func mapFamily(tokens []string) (string, bool) {
	if len(tokens) != len(frozenFamilyOld) {
		return "", false
	}
	slug := ""
	for i, token := range frozenFamilyOld {
		if token == frozenSlugToken {
			if !isSlug(tokens[i]) {
				return "", false
			}
			slug = tokens[i]
		} else if token != tokens[i] {
			return "", false
		}
	}
	mapped := make([]string, len(frozenFamilyNew))
	for i, token := range frozenFamilyNew {
		if token == frozenSlugToken {
			token = slug
		}
		mapped[i] = token
	}
	return strings.Join(mapped, "."), true
}

func familyWildcard(tokens []string) string {
	wild := make([]string, len(tokens))
	for i, token := range tokens {
		if token == frozenSlugToken {
			token = "*"
		}
		wild[i] = token
	}
	return strings.Join(wild, ".")
}

// canonicalName is the canonical name of a stored event name: a legacy name
// maps to its new one; a canonical or foreign name is returned as it is.
func canonicalName(name string) string {
	if renamed, ok := frozenRenames[name]; ok {
		return renamed
	}
	tokens := strings.Split(name, ".")
	if mapped, ok := mapFamily(tokens); ok {
		return mapped
	}
	last := len(tokens) - 1
	if last >= 3 && tokens[0] == frozenOutboxPrefix && tokens[last] == frozenOutboxScope && !slices.ContainsFunc(tokens, func(t string) bool { return !isOutboxSegment(t) }) {
		return frozenOutboxPrefix + "." + strings.Join(tokens[1:last-1], "_") + "." + tokens[last-1]
	}
	return name
}

// outboxPattern maps a legacy outbox pattern to its canonical subject:
// `db.<entity>.<operation>.*` names one operation of one entity, and
// `db.<entity>.>` every operation of a known entity.
func outboxPattern(tokens []string) (string, bool) {
	last := len(tokens) - 1
	if last < 2 || tokens[0] != frozenOutboxPrefix || slices.ContainsFunc(tokens[1:last], func(t string) bool { return !isOutboxSegment(t) }) {
		return "", false
	}
	switch tokens[last] {
	case "*":
		name := strings.Join(tokens[:last], ".") + "." + frozenOutboxScope
		mapped := canonicalName(name)
		return mapped, last >= 3 && mapped != name
	case ">":
		entity := strings.Join(tokens[1:last], ".")
		if slices.Contains(frozenOutboxEntities, entity) {
			return frozenOutboxPrefix + "." + strings.ReplaceAll(entity, ".", "_") + ".>", true
		}
	}
	return "", false
}

// canonicalPattern returns the canonical subjects that cover what a legacy
// subscription pattern covers. A pattern over legacy names only expands to the
// canonical names its matches map to; one that may also match names the table
// does not know is kept as well. No returned subject is covered by another.
func canonicalPattern(pattern string) []string {
	if !hasWildcard(pattern) {
		return []string{canonicalName(pattern)}
	}
	tokens := strings.Split(pattern, ".")
	if mapped, ok := outboxPattern(tokens); ok {
		return []string{mapped}
	}
	var found []string
	for old, renamed := range frozenRenames {
		if eventrules.Matches(pattern, old) {
			found = append(found, renamed)
		}
	}
	if eventrules.Matches(pattern, familyWildcard(frozenFamilyOld)) {
		found = append(found, familyWildcard(frozenFamilyNew))
	} else if one, ok := mapFamily(tokens); ok {
		found = append(found, one)
	}
	retired := tokens[0] != "*" && tokens[0] != ">" && slices.ContainsFunc(frozenRetiredPrefixes, func(prefix []string) bool {
		return len(tokens) >= len(prefix) && slices.Equal(tokens[:len(prefix)], prefix)
	})
	if !retired {
		found = append(found, pattern)
	}
	slices.Sort(found)
	found = slices.Compact(found)
	var kept []string
	for _, subject := range found {
		covered := slices.ContainsFunc(found, func(other string) bool { return other != subject && eventrules.Matches(other, subject) })
		if !covered {
			kept = append(kept, subject)
		}
	}
	return kept
}
