package server

import (
	"context"

	"github.com/neokapi/neokapi/bowrain/observe"
)

// goContained runs fn on a goroutine of its own, after the request that
// started it has been answered. A panic in fn is reported with its stack
// (observe.Contain) and ends only fn.
//
// work names the kind of work; it is a metric label and never carries an id.
func (s *Server) goContained(ctx context.Context, work string, fn func(ctx context.Context)) {
	go func() {
		_ = observe.Contain(ctx, work, func() error {
			fn(ctx)
			return nil
		})
	}()
}
