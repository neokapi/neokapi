package notified

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

// told is a test that keeps the errors reported to it.
type told struct {
	testing.TB
	ctx    context.Context //nolint:containedctx // stands for the test's own
	errors int
}

func (t *told) Helper()                  {}
func (t *told) Context() context.Context { return t.ctx }
func (t *told) Errorf(string, ...any)    { t.errors++ }

func TestCheckReportsAFailedReadWhileTheTestRuns(t *testing.T) {
	ctx, end := context.WithCancel(t.Context())
	running := &told{TB: t, ctx: ctx}
	r := &Reader{t: running}

	r.check(nil)
	assert.Zero(t, running.errors)
	r.check(errors.New("connection refused"))
	assert.Equal(t, 1, running.errors)

	end()
	r.check(ctx.Err())
	assert.Equal(t, 1, running.errors, "a read the end of the test stopped")
}
