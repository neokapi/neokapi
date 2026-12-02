package host

import (
	"context"
	"runtime"
	"sync"
)

// orderedEach runs work over the items 0..n-1 on up to workers goroutines and
// hands each result to collect, on the calling goroutine, in item order. A
// report assembled by collect is therefore the one a serial loop assembles.
//
// At most a few results per worker wait for collect at any time, so a slow item
// holds back a bounded amount of finished work. The first error collect returns
// cancels the context work receives, waits for the running items to return, and
// is returned. With one worker, or one item, work and collect alternate on the
// calling goroutine.
func orderedEach[T any](ctx context.Context, n, workers int, work func(ctx context.Context, i int) T, collect func(i int, r T) error) error {
	if workers > n {
		workers = n
	}
	if workers <= 1 {
		for i := range n {
			if err := collect(i, work(ctx, i)); err != nil {
				return err
			}
		}
		return nil
	}

	ctx, cancel := context.WithCancel(ctx)
	results := make([]chan T, n)
	for i := range results {
		results[i] = make(chan T, 1)
	}
	// window holds a slot for each item handed out and not yet collected.
	window := make(chan struct{}, 4*workers)
	next := make(chan int)
	var wg sync.WaitGroup
	defer func() {
		cancel()
		wg.Wait()
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(next)
		for i := range n {
			select {
			case window <- struct{}{}:
			case <-ctx.Done():
				return
			}
			select {
			case next <- i:
			case <-ctx.Done():
				return
			}
		}
	}()
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				results[i] <- work(ctx, i)
			}
		}()
	}

	for i := range n {
		r := <-results[i]
		<-window
		if err := collect(i, r); err != nil {
			return err
		}
	}
	return nil
}

// checkWorkers is how many files a check reads and analyzes at once.
func checkWorkers() int {
	return runtime.GOMAXPROCS(0)
}
