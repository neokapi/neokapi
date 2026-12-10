package flow

import (
	"context"
	"errors"

	"golang.org/x/sync/errgroup"
)

// runDocuments returns the number of documents submitted and any errors.
// Fail-fast runs cancel on the first error. Other runs collect errors in
// input order and stop submitting work only when the caller cancels.
func runDocuments(ctx context.Context, count, limit int, failFast bool, process func(context.Context, int) error) (int, error) {
	group, workCtx := errgroup.WithContext(ctx)
	group.SetLimit(limit)
	var failures []error
	if !failFast {
		failures = make([]error, count)
	}
	run := func(i int) error {
		// Waiting for a worker slot may have outlasted the run.
		if workCtx.Err() != nil {
			return nil
		}
		err := process(workCtx, i)
		if failFast {
			return err
		}
		failures[i] = err
		return nil
	}

	submitted := 0
	var serialErr error
	for i := range count {
		if workCtx.Err() != nil {
			break
		}
		submitted++
		if limit == 1 || count == 1 {
			if serialErr = run(i); serialErr != nil {
				break
			}
			continue
		}
		group.Go(func() error { return run(i) })
	}
	if err := group.Wait(); err != nil {
		return submitted, err
	}
	if serialErr != nil {
		return submitted, serialErr
	}
	if err := ctx.Err(); err != nil {
		failures = append(failures, err)
	}
	return submitted, errors.Join(failures...)
}
