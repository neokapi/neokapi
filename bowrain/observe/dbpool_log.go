package observe

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// DBPoolLogMessage is the message of the pool's periodic log line. A
// CloudWatch metric filter matches on it, so it is part of the log's
// contract: change it with the filter.
const DBPoolLogMessage = "db pool"

// dbPoolCounters are the pool's cumulative counters at one reading.
type dbPoolCounters struct {
	waits            int64
	waitTime         time.Duration
	acquires         int64
	emptyAcquires    int64
	emptyWaitTime    time.Duration
	canceledAcquires int64
}

// StartDBPoolLog writes the state of a pool as one INFO line every interval,
// until the returned stop is called. name tells the server's pool from the
// worker's. pool may be nil for a handle that has no pgx pool.
//
// The line carries gauges (open, in_use, idle, max) and, for the interval
// just ended, how many callers waited for a connection and for how long, in
// milliseconds. database/sql counts the waits for its own limit; pgx counts
// acquires that found the pool empty. CloudWatch reads both from the log, so
// a pool that runs dry shows on a dashboard and can raise an alarm without a
// Prometheus scraper.
func StartDBPoolLog(db *sql.DB, pool *pgxpool.Pool, name string, every time.Duration) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(every)
		defer t.Stop()
		last := readDBPoolCounters(db, pool)
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			last = logDBPool(ctx, db, pool, name, last)
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
}

func readDBPoolCounters(db *sql.DB, pool *pgxpool.Pool) dbPoolCounters {
	st := db.Stats()
	c := dbPoolCounters{waits: st.WaitCount, waitTime: st.WaitDuration}
	if pool != nil {
		ps := pool.Stat()
		c.acquires = ps.AcquireCount()
		c.emptyAcquires = ps.EmptyAcquireCount()
		c.emptyWaitTime = ps.EmptyAcquireWaitTime()
		c.canceledAcquires = ps.CanceledAcquireCount()
	}
	return c
}

// logDBPool writes one line and returns the counters it read, for the next
// interval's differences.
func logDBPool(ctx context.Context, db *sql.DB, pool *pgxpool.Pool, name string, last dbPoolCounters) dbPoolCounters {
	st := db.Stats()
	now := readDBPoolCounters(db, pool)
	attrs := []any{
		"pool", name,
		"open", st.OpenConnections,
		"in_use", st.InUse,
		"idle", st.Idle,
		"max_open", st.MaxOpenConnections,
		"waits", now.waits - last.waits,
		"wait_ms", (now.waitTime - last.waitTime).Milliseconds(),
	}
	if pool != nil {
		attrs = append(attrs,
			"acquires", now.acquires-last.acquires,
			"empty_acquires", now.emptyAcquires-last.emptyAcquires,
			"empty_acquire_wait_ms", (now.emptyWaitTime - last.emptyWaitTime).Milliseconds(),
			"canceled_acquires", now.canceledAcquires-last.canceledAcquires,
		)
	}
	slog.InfoContext(ctx, DBPoolLogMessage, attrs...)
	return now
}
