package middleware

import (
	"net/http"
	"regexp"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/wolfymaster/woofx3/db/database"
)

// CallerHeader is the request header in which a db-proxy client names itself
// (`api`, `connectors`, `workflow`, ...). It is attribution for logs and
// spans, not authentication: the service token is what admits a request.
const CallerHeader = "X-Woofx3-Caller"

const (
	// CallerUnknown is recorded for a request that names no caller, such as a
	// client built before the header existed.
	CallerUnknown = "unknown"
	// CallerInvalid is recorded for a header that is not a plain lower-case
	// name, so arbitrary client text never reaches the logs.
	CallerInvalid = "invalid"
)

var callerName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// AttributeCall puts the caller and the RPC path on the request context and on
// the request span, so every query logged under the request says who made it.
// Run it behind ServiceAuth: only admitted requests are attributed.
func AttributeCall(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := database.Call{Caller: callerOf(r), RPC: r.URL.Path}
		trace.SpanFromContext(r.Context()).SetAttributes(attribute.String("woofx3.caller", call.Caller))
		next.ServeHTTP(w, r.WithContext(database.WithCall(r.Context(), call)))
	})
}

func callerOf(r *http.Request) string {
	value := r.Header.Get(CallerHeader)
	switch {
	case value == "":
		return CallerUnknown
	case callerName.MatchString(value):
		return value
	default:
		return CallerInvalid
	}
}
