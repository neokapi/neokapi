package panics_test

import (
	"context"
	"runtime"
	"sync"
	"testing"

	"github.com/neokapi/neokapi/core/panics"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fails() { panic("out of range") }

func TestCatch(t *testing.T) {
	assert.Nil(t, panics.Catch(func() {}))

	caught := panics.Catch(fails)
	require.NotNil(t, caught)
	assert.Equal(t, "out of range", caught.Value)
	assert.Contains(t, caught.Stack(), "panics_test.fails", "the stack names the function that panicked")
	assert.NotEmpty(t, caught.StackTrace())
}

// A panic raised with a cancellation is a panic: a caller that asks whether
// the work was cancelled is told no.
func TestCatch_IsNeverACancellation(t *testing.T) {
	caught := panics.Catch(func() { panic(context.Canceled) })
	require.NotNil(t, caught)
	assert.NotErrorIs(t, error(caught), context.Canceled)
}

func TestCatch_LeavesGoexitAlone(t *testing.T) {
	returned := false
	var wg sync.WaitGroup
	wg.Go(func() {
		_ = panics.Catch(runtime.Goexit)
		returned = true
	})
	wg.Wait()
	assert.False(t, returned, "the goroutine ended instead of carrying on")
}

func TestRelay_RaisesOnTheWaiter(t *testing.T) {
	var relay panics.Relay
	var wg sync.WaitGroup
	wg.Go(func() { relay.Run(fails) })
	wg.Go(func() { relay.Run(func() {}) })
	wg.Wait()

	caught := panics.Catch(relay.Raise)
	require.NotNil(t, caught)
	assert.Equal(t, "out of range", caught.Value)
	assert.Contains(t, caught.Stack(), "panics_test.fails", "the stack is the one the panic started on")
}

func TestRelay_RaisesNothingWithoutAPanic(t *testing.T) {
	var relay panics.Relay
	relay.Run(func() {})
	assert.NotPanics(t, relay.Raise)
}
