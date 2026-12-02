package main

import (
	_ "embed"
	"fmt"
	"strconv"
)

//go:embed templates/event_rules_renames.rs.tmpl
var eventRulesRenamesRustTemplate string

// rustTupleWidth is rustfmt's fn_call_width: a tuple whose contents are longer
// is laid out one element to a line.
const rustTupleWidth = 60

// rustPair lays out a two-string tuple element at four spaces of indent as
// rustfmt does.
func rustPair(first, second string) string {
	flat := fmt.Sprintf("%s, %s", strconv.Quote(first), strconv.Quote(second))
	if len(flat) <= rustTupleWidth {
		return "    (" + flat + "),"
	}
	return fmt.Sprintf("    (\n        %s,\n        %s,\n    ),", strconv.Quote(first), strconv.Quote(second))
}
