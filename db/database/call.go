package database

import "context"

// Call names who is behind a database query: the db-proxy caller and the RPC
// it made. It rides on the request context so the query logger can attribute
// a SQL line to the part of the engine that caused it.
type Call struct {
	Caller string
	RPC    string
}

type callContextKey struct{}

// WithCall returns ctx carrying call.
func WithCall(ctx context.Context, call Call) context.Context {
	return context.WithValue(ctx, callContextKey{}, call)
}

// CallFrom returns the call on ctx, and false when the query did not come from
// a db-proxy request or the repository was not handed that request's context.
func CallFrom(ctx context.Context) (Call, bool) {
	call, ok := ctx.Value(callContextKey{}).(Call)
	return call, ok
}
