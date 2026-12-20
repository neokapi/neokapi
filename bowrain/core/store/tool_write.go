package store

import "context"

type toolWriteKey struct{}

// WithToolWrite marks the writes made on ctx as a tool's: the block history
// names no person as the author of the translations they write, and records
// the request's actor, when there is one, as the member who directed the
// tool (directed_by).
func WithToolWrite(ctx context.Context) context.Context {
	return context.WithValue(ctx, toolWriteKey{}, true)
}

// ToolWrite reports whether ctx carries WithToolWrite.
func ToolWrite(ctx context.Context) bool {
	v, _ := ctx.Value(toolWriteKey{}).(bool)
	return v
}
