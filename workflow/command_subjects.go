package main

import (
	"github.com/wolfymaster/woofx3/common/cloudevents"
	"github.com/wolfymaster/woofx3/common/eventrules"
)

// servedSubjects are the subjects a command is served on: the one callers
// send and its legacy spelling, for a caller that has not moved. A command is
// sent on one subject, so serving both with one handler never handles a
// request twice. The legacy spelling comes from the rename rows, so the pair
// cannot drift from them.
func servedSubjects(command cloudevents.Subject) []string {
	canonical := string(command)
	legacy := eventrules.LegacyName(canonical)
	if legacy == canonical {
		return []string{canonical}
	}
	return []string{canonical, legacy}
}
