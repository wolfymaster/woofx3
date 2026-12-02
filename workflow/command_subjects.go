package main

import (
	"github.com/wolfymaster/woofx3/common/cloudevents"
	"github.com/wolfymaster/woofx3/common/eventrules"
)

// servedSubjects are the subjects a command is served on: the one callers
// send today and its canonical spelling. A command is sent on one subject, so
// serving both with one handler never handles a request twice. The canonical
// spelling comes from the rename rows, so the pair cannot drift from them.
func servedSubjects(command cloudevents.Subject) []string {
	legacy := string(command)
	canonical := eventrules.CanonicalName(legacy)
	if canonical == legacy {
		return []string{legacy}
	}
	return []string{legacy, canonical}
}
