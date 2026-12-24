package server

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
)

// maxSharedReads is how many reads a sharedReads runs at a time.
const maxSharedReads = 2

// sharedReads runs long reads of the database for many callers. Everybody who
// asks for the same key while it is being read waits for one read and gets its
// answer, so an answer must hold nothing that is one caller's alone, and nobody
// may change it. At most maxSharedReads run at a time and the others wait their
// turn. A caller that gives up leaves the read to those who still wait for it,
// and the last one to leave cancels it. Its zero value is ready to use.
type sharedReads[T any] struct {
	mu    sync.Mutex
	turns chan struct{}
	open  map[string]*sharedRead[T]
}

// sharedRead is one read and its answer, which is there once done is closed.
type sharedRead[T any] struct {
	waiting int
	cancel  context.CancelFunc
	done    chan struct{}
	answer  T
	err     error
}

// do answers key with what read answers, or with the answer of the read of the
// same key that is under way. joined reports the second: that read began before
// the caller asked, so it may have missed what the caller asks about. read must
// end when its context does.
func (r *sharedReads[T]) do(ctx context.Context, key string, read func(context.Context) (T, error)) (answer T, joined bool, err error) {
	r.mu.Lock()
	one := r.open[key]
	joined = one != nil
	if !joined {
		if r.open == nil {
			r.open, r.turns = map[string]*sharedRead[T]{}, make(chan struct{}, maxSharedReads)
		}
		// The read outlives the caller that began it while another waits.
		reading, cancel := context.WithCancel(context.WithoutCancel(ctx))
		one = &sharedRead[T]{cancel: cancel, done: make(chan struct{})}
		r.open[key] = one
		go r.run(reading, key, one, read)
	}
	one.waiting++
	r.mu.Unlock()

	select {
	case <-one.done:
		return one.answer, joined, one.err
	case <-ctx.Done():
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if one.waiting--; one.waiting == 0 {
		one.cancel()
		r.closed(key, one)
	}
	return answer, joined, ctx.Err()
}

// run reads once it is its turn.
func (r *sharedReads[T]) run(ctx context.Context, key string, one *sharedRead[T], read func(context.Context) (T, error)) {
	defer func() {
		if p := recover(); p != nil {
			// The callers' own goroutines are the ones a request's panic is
			// caught in.
			slog.ErrorContext(ctx, "shared read panicked", "panic", p, "stack", string(debug.Stack()))
			one.err = fmt.Errorf("shared read panicked: %v", p)
		}
		r.mu.Lock()
		r.closed(key, one)
		r.mu.Unlock()
		one.cancel()
		close(one.done)
	}()
	select {
	case r.turns <- struct{}{}:
		defer func() { <-r.turns }()
	case <-ctx.Done():
		one.err = ctx.Err()
		return
	}
	one.answer, one.err = read(ctx)
}

// closed takes the read off the open ones, so the next caller begins another.
func (r *sharedReads[T]) closed(key string, one *sharedRead[T]) {
	if r.open[key] == one {
		delete(r.open, key)
	}
}
