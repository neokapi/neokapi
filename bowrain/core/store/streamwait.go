package store

import (
	"context"
	"errors"
	"time"
)

// A push holds its stream for as long as it applies, which can be minutes for
// a large one, and every other write to the stream waits for it. A worker's
// write waits as long as it takes. A person's request cannot: the client gives
// up first, and what it asked for would land after it was told otherwise.

// ErrStreamBusy is a write that waited as long as it may for a push being
// applied to the stream. Nothing was written, and the same write can be sent
// again.
var ErrStreamBusy = errors.New("a push is being applied to this stream; try again in a moment")

// StreamWait is how long a write made for a person's request waits for a push.
const StreamWait = 5 * time.Second

type streamWaitKey struct{}

// WithStreamWait bounds how long a write made with ctx waits for a push being
// applied to its stream. A write that waits longer returns ErrStreamBusy. A
// write on a context without a bound waits until the push has ended.
func WithStreamWait(ctx context.Context, wait time.Duration) context.Context {
	return context.WithValue(ctx, streamWaitKey{}, wait)
}

// StreamWaitOf returns the bound WithStreamWait set, and whether it set one.
func StreamWaitOf(ctx context.Context) (time.Duration, bool) {
	wait, ok := ctx.Value(streamWaitKey{}).(time.Duration)
	return wait, ok
}
