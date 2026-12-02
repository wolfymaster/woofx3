package types

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"time"
)

// MaxEventAgeNever is the MaxEventAge text that accepts events of any age.
const MaxEventAgeNever = "never"

// isoDuration is the days-to-seconds subset of ISO 8601 durations, the same
// subset the event rules file uses for its default window. Months and years
// are refused: their length depends on the calendar.
var isoDuration = regexp.MustCompile(`^P(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?$`)

// MaxEventAge is a trigger's parsed freshness override: either no limit, or
// the oldest an event may be when it arrives. The text form lives on
// TriggerConfig.MaxEventAge.
type MaxEventAge struct {
	Never bool
	Limit time.Duration
}

// ParseMaxEventAge reads a trigger's MaxEventAge text. Empty means the
// trigger has no override and yields nil. Garbage, zero and negative
// durations are errors rather than the default, so a typo cannot quietly
// leave a trigger on a window its author did not choose.
func ParseMaxEventAge(text string) (*MaxEventAge, error) {
	if text == "" {
		return nil, nil
	}
	if text == MaxEventAgeNever {
		return &MaxEventAge{Never: true}, nil
	}
	match := isoDuration.FindStringSubmatch(text)
	if match == nil || text == "P" || text[len(text)-1] == 'T' {
		return nil, fmt.Errorf("maxEventAge %q must be an ISO 8601 duration such as PT5M, or %q", text, MaxEventAgeNever)
	}
	units := []time.Duration{24 * time.Hour, time.Hour, time.Minute, time.Second}
	var total time.Duration
	for i, unit := range units {
		if match[i+1] == "" {
			continue
		}
		n, err := strconv.ParseInt(match[i+1], 10, 64)
		if err != nil || n > int64((math.MaxInt64-total)/unit) {
			return nil, fmt.Errorf("maxEventAge %q is too long", text)
		}
		total += time.Duration(n) * unit
	}
	if total <= 0 {
		return nil, fmt.Errorf("maxEventAge %q must be longer than zero", text)
	}
	return &MaxEventAge{Limit: total}, nil
}
