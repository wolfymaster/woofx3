package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Bus spellings: which of an event's two names the bus carries in the release
// the rules are generated for.
const (
	busNamesLegacy    = "legacy"
	busNamesCanonical = "canonical"
)

// Grammar bounds on a canonical name.
const (
	minNameSegments = 2
	maxNameSegments = 4
)

// familyPlaceholder is the only parameter segment a rename family may name:
// a command slug, validated by the slug rule rather than the segment pattern
// because a streamer's command may be "1up" or not ASCII.
const familyPlaceholder = "{slug}"

var (
	grammarWord     = regexp.MustCompile(`^[a-z][a-z0-9]*$`)
	canonicalEntity = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)
)

// ruleRenames maps the event names in use before the naming grammar to the
// canonical names, and holds the grammar's vocabulary. The left side of a
// row is the only place an old spelling may appear in the rules.
type ruleRenames struct {
	BusNames      string       `json:"busNames"`
	Grammar       ruleGrammar  `json:"grammar"`
	RetiredPrefix []string     `json:"retiredPrefixes"`
	Names         []ruleRename `json:"names"`
	Families      []ruleRename `json:"families"`
	Outbox        ruleOutbox   `json:"outbox"`
}

// ruleGrammar is the closed vocabulary of a name's last segment: a
// participle for a fact or lifecycle event, an imperative for a command.
type ruleGrammar struct {
	Participles []string `json:"participles"`
	Imperatives []string `json:"imperatives"`
}

type ruleRename struct {
	Old string `json:"old"`
	New string `json:"new"`
}

// ruleOutbox describes the database outbox's subjects,
// <prefix>.<entity>.<operation>.<scope>, whose canonical name is
// <prefix>.<entity with dots folded to underscores>.<operation>. Only a
// listed entity reverses, since an underscore in a canonical name may be
// the entity's own.
type ruleOutbox struct {
	Prefix   string   `json:"prefix"`
	Scope    string   `json:"scope"`
	Entities []string `json:"entities"`
}

func (o ruleOutbox) snakeEntity(entity string) string {
	return strings.ReplaceAll(entity, ".", "_")
}

// busName is the spelling of a catalog name on the bus in the release the
// rules are generated for. Only the explicit rows rename a kind entry's type;
// families never name a catalog entry.
func (r *eventRules) busName(canonical string) string {
	if r.Renames.BusNames != busNamesLegacy {
		return canonical
	}
	for _, row := range r.Renames.Names {
		if row.New == canonical {
			return row.Old
		}
	}
	return canonical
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

func (g ruleGrammar) conformsAsEither(name string, platforms []string) bool {
	return g.conforms(name, platforms, false) || g.conforms(name, platforms, true)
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

func (r *eventRules) validateRenames() error {
	renames := r.Renames
	if renames.BusNames != busNamesLegacy && renames.BusNames != busNamesCanonical {
		return fmt.Errorf("renames.busNames: %q is not %s or %s", renames.BusNames, busNamesLegacy, busNamesCanonical)
	}
	for key, words := range map[string][]string{
		"renames.grammar.participles": renames.Grammar.Participles,
		"renames.grammar.imperatives": renames.Grammar.Imperatives,
	} {
		if err := validateWordList(key, words); err != nil {
			return err
		}
	}
	for _, word := range renames.Grammar.Imperatives {
		if slices.Contains(renames.Grammar.Participles, word) {
			return fmt.Errorf("renames.grammar: %q is both a participle and an imperative", word)
		}
	}
	if err := r.validateRenameRows(); err != nil {
		return err
	}
	if err := r.validateRenameFamilies(); err != nil {
		return err
	}
	if err := r.validateOutbox(); err != nil {
		return err
	}
	for i, prefix := range renames.RetiredPrefix {
		if prefix == "" || strings.ContainsAny(prefix, "*> ") {
			return fmt.Errorf("renames.retiredPrefixes[%d]: %q must be a non-blank subject prefix with no wildcard or space", i, prefix)
		}
	}
	for i, k := range r.Kinds {
		if r.isOldName(k.Type) {
			return fmt.Errorf("kinds[%d].type: %q is an old spelling; key the entry by its new name", i, k.Type)
		}
		if !renames.Grammar.conforms(k.Type, r.platforms, k.Kind == "command") {
			return fmt.Errorf("kinds[%d].type: %q does not follow the naming grammar and is not the right side of a rename", i, k.Type)
		}
	}
	return nil
}

func (r *eventRules) isOldName(name string) bool {
	return slices.ContainsFunc(r.Renames.Names, func(row ruleRename) bool { return row.Old == name })
}

func (r *eventRules) validateRenameRows() error {
	olds := map[string]bool{}
	news := map[string]int{}
	for i, row := range r.Renames.Names {
		key := fmt.Sprintf("renames.names[%d]", i)
		if row.Old == "" || strings.TrimSpace(row.Old) != row.Old || strings.ContainsAny(row.Old, "*> {}") {
			return fmt.Errorf("%s.old: %q must be a non-blank subject with no wildcard, space or placeholder", key, row.Old)
		}
		if !r.Renames.Grammar.conformsAsEither(row.New, r.platforms) {
			return fmt.Errorf("%s.new: %q does not follow the naming grammar", key, row.New)
		}
		if olds[row.Old] {
			return fmt.Errorf("%s.old: duplicate old name %q", key, row.Old)
		}
		olds[row.Old] = true
		if first, taken := news[row.New]; taken {
			return fmt.Errorf("%s.new: %q is already the new name of renames.names[%d]", key, row.New, first)
		}
		news[row.New] = i
		if row.Old == row.New {
			return fmt.Errorf("%s: %q renames to itself", key, row.Old)
		}
	}
	for i, row := range r.Renames.Names {
		if olds[row.New] {
			return fmt.Errorf("renames.names[%d].new: %q is the old name of another row", i, row.New)
		}
	}
	return nil
}

func (r *eventRules) validateRenameFamilies() error {
	for i, row := range r.Renames.Families {
		key := fmt.Sprintf("renames.families[%d]", i)
		if strings.Count(row.Old, familyPlaceholder) != 1 || strings.Count(row.New, familyPlaceholder) != 1 {
			return fmt.Errorf("%s: old and new must each name %s once", key, familyPlaceholder)
		}
		if strings.ContainsAny(strings.ReplaceAll(row.Old, familyPlaceholder, ""), "*> ") {
			return fmt.Errorf("%s.old: %q must hold no wildcard or space", key, row.Old)
		}
		for _, side := range []string{row.Old, row.New} {
			if !slices.Contains(strings.Split(side, "."), familyPlaceholder) {
				return fmt.Errorf("%s: %q must hold %s as a whole segment", key, side, familyPlaceholder)
			}
		}
		sample := strings.ReplaceAll(row.New, familyPlaceholder, "sample")
		if !r.Renames.Grammar.conformsAsEither(sample, r.platforms) {
			return fmt.Errorf("%s.new: %q does not follow the naming grammar", key, row.New)
		}
	}
	return nil
}

func (r *eventRules) validateOutbox() error {
	outbox := r.Renames.Outbox
	if !grammarSegment.MatchString(outbox.Prefix) || !grammarSegment.MatchString(outbox.Scope) {
		return fmt.Errorf("renames.outbox: prefix %q and scope %q must each match %s", outbox.Prefix, outbox.Scope, grammarSegment)
	}
	folded := map[string]string{}
	for i, entity := range outbox.Entities {
		key := fmt.Sprintf("renames.outbox.entities[%d]", i)
		if !canonicalEntity.MatchString(entity) {
			return fmt.Errorf("%s: %q must be dotted lowercase snake_case segments", key, entity)
		}
		snake := outbox.snakeEntity(entity)
		if other, taken := folded[snake]; taken {
			return fmt.Errorf("%s: %q folds to %q, as does %q", key, entity, snake, other)
		}
		folded[snake] = entity
		sample := outbox.Prefix + "." + snake + ".created"
		if !r.Renames.Grammar.conforms(sample, r.platforms, false) {
			return fmt.Errorf("%s: %q does not give a name that follows the naming grammar", key, entity)
		}
	}
	return nil
}
