package observe

import (
	"context"
	"log/slog"

	"github.com/neokapi/neokapi/core/panics"
)

// Contain runs one unit of background work and returns its error. When the
// work panics, the panic is reported (ReportPanic) and returned as a
// *panics.Error, so the loop that runs the work carries on with the next unit.
// Its text is for logs: a message a user sees must not carry it.
//
// work names the kind of work, such as "extraction" or "stale-job sweep". It
// is a metric label, so it never carries an id.
//
// A panic is contained on the goroutine fn runs on. Work that starts
// goroutines passes theirs back with a panics.Relay.
func Contain(ctx context.Context, work string, fn func() error) error {
	var err error
	if caught := panics.Catch(func() { err = fn() }); caught != nil {
		ReportPanic(ctx, work, caught)
		return caught
	}
	return err
}

// ReportPanic logs a caught panic with its stack, counts it, and sends it to
// the error tracker under the correlation id ctx carries.
func ReportPanic(ctx context.Context, work string, caught *panics.Error) {
	PanicsContainedTotal.WithLabelValues(work).Inc()
	slog.ErrorContext(ctx, "background work panicked", "work", work,
		"panic", caught.Error(), "stack", caught.Stack())
	ref, _ := RequestIDFromContext(ctx)
	CaptureError(caught, ref, map[string]string{"kind": "panic", "work": work})
}
