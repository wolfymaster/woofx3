package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Grammar bounds on a canonical name.
const (
	minNameSegments = 2
	maxNameSegments = 4
)

var grammarWord = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

// ruleGrammar is the closed vocabulary of a name's last segment: a
// participle for a fact or lifecycle event, an imperative for a command.
type ruleGrammar struct {
	Participles []string `json:"participles"`
	Imperatives []string `json:"imperatives"`
}

// conforms reports whether name follows the naming grammar: two to four
// segments of lowercase snake_case naming no platform, the last a participle
// (or, for a command, an imperative) optionally preceded by one qualifier
// ("gift_upgraded").
func (g ruleGrammar) conforms(name string, platforms []string, command bool) bool {
	segments := strings.Split(name, ".")
	if len(segments) < minNameSegments || len(segments) > maxNameSegments {
		return false
	}
	for _, segment := range segments {
		if !grammarSegment.MatchString(segment) || slices.Contains(platforms, segment) {
			return false
		}
	}
	last := segments[len(segments)-1]
	word := last[strings.LastIndex(last, "_")+1:]
	if command {
		return slices.Contains(g.Imperatives, word)
	}
	return slices.Contains(g.Participles, word)
}

func validateWordList(key string, words []string) error {
	if len(words) == 0 {
		return fmt.Errorf("%s: %w", key, errRequired)
	}
	seen := map[string]bool{}
	for i, word := range words {
		if !grammarWord.MatchString(word) {
			return fmt.Errorf("%s[%d]: %q must match %s", key, i, word, grammarWord)
		}
		if seen[word] {
			return fmt.Errorf("%s[%d]: duplicate word %q", key, i, word)
		}
		seen[word] = true
	}
	return nil
}

func (r *eventRules) validateGrammar() error {
	for key, words := range map[string][]string{
		"grammar.participles": r.Grammar.Participles,
		"grammar.imperatives": r.Grammar.Imperatives,
	} {
		if err := validateWordList(key, words); err != nil {
			return err
		}
	}
	for _, word := range r.Grammar.Imperatives {
		if slices.Contains(r.Grammar.Participles, word) {
			return fmt.Errorf("grammar: %q is both a participle and an imperative", word)
		}
	}
	for i, k := range r.Kinds {
		if !r.Grammar.conforms(k.Type, r.platforms, k.Kind == "command") {
			return fmt.Errorf("kinds[%d].type: %q does not follow the naming grammar", i, k.Type)
		}
	}
	return nil
}
