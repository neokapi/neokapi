package airate

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"
)

// A person waiting on a call cannot wait the minutes a job's call may spend on
// a busy key. A context carries a wait budget for such a call: when the key
// would hold the call past it, the call ends with a BusyError that says how
// long to wait, and the caller answers 429 with that wait as Retry-After. A
// call with no budget, a job's, waits out the key as long as the limiter's
// bound allows.

type budgetKey struct{}

// WithWaitBudget marks ctx as a person's request whose model calls wait at
// most d on their key, in all, before they end with a BusyError. The budget
// holds only while ctx can be cancelled: work detached from the request with
// context.WithoutCancel outlives it, and waits as a job does.
func WithWaitBudget(ctx context.Context, d time.Duration) context.Context {
	return context.WithValue(ctx, budgetKey{}, d)
}

// waitBudget returns the wait budget ctx carries, and whether it has one.
func waitBudget(ctx context.Context) (time.Duration, bool) {
	d, ok := ctx.Value(budgetKey{}).(time.Duration)
	if !ok || ctx.Done() == nil {
		return 0, false
	}
	return d, true
}

// BusyError ends a call whose key would hold it past the context's wait
// budget. Nothing was sent to the provider for it.
type BusyError struct {
	// Key is the provider key the call waited on.
	Key string
	// Wait is how long the key would still hold the call.
	Wait time.Duration
}

func (e *BusyError) Error() string {
	return fmt.Sprintf("the AI provider key is busy; try again in %d s", e.RetryAfterSeconds())
}

// RetryAfter is how long to wait before sending the call again.
func (e *BusyError) RetryAfter() time.Duration { return e.Wait }

// RetryAfterSeconds is the wait in whole seconds, at least one, for a
// Retry-After header.
func (e *BusyError) RetryAfterSeconds() int {
	return max(1, int(math.Ceil(e.Wait.Seconds())))
}

// AsBusy returns the BusyError err carries.
func AsBusy(err error) (*BusyError, bool) {
	return errors.AsType[*BusyError](err)
}
