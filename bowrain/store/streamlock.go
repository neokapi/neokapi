package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

// Writers to a project stream take turns with a push applying to it.
//
// A push applies in one transaction and takes its row locks item by item. A
// write-back, or any other block write, takes the same rows in the order it
// read them. Each can hold a row the other waits on, and Postgres then fails one
// of them with "deadlock detected": the push, or the server run writing back.
//
// So each takes a transaction-scoped advisory lock on the stream before its
// first write. A push, and a removal made directly, hold it exclusively. Block
// writes and recorded decisions share it with each other, so they still run
// side by side, and wait for an applying push to commit. A write-back that waited finds the rows the push
// removed or changed, and its guarded update skips them. The lock is released
// when the transaction ends.

const (
	lockStreamExclusive = `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`
	lockStreamShared    = `SELECT pg_advisory_xact_lock_shared(hashtextextended($1, 0))`

	tryLockStreamExclusive = `SELECT pg_try_advisory_xact_lock(hashtextextended($1, 0))`
	tryLockStreamShared    = `SELECT pg_try_advisory_xact_lock_shared(hashtextextended($1, 0))`
)

// streamRetry is how long a bounded write waits between two attempts at the
// stream's lock.
const streamRetry = 100 * time.Millisecond

// beginStreamWrite begins a transaction that holds the stream's write lock
// (lockStream). On a context bounded by platstore.WithStreamWait it tries for
// the lock until the bound is up, then returns platstore.ErrStreamBusy.
//
// Between two attempts a bounded write holds no connection. Waiting inside a
// transaction under lock_timeout (storage.BoundedLock) would take one
// connection from the pool per waiting request, so a screen full of reviewers
// during one push would leave none for any other request.
func beginStreamWrite(ctx context.Context, db *storage.PgDB, projectID, stream string, exclusive bool) (*sql.Tx, error) {
	wait, bounded := platstore.StreamWaitOf(ctx)
	if !bounded {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return nil, fmt.Errorf("begin stream write: %w", err)
		}
		if err := lockStream(ctx, tx, projectID, stream, exclusive); err != nil {
			_ = tx.Rollback()
			return nil, err
		}
		return tx, nil
	}
	query := tryLockStreamShared
	if exclusive {
		query = tryLockStreamExclusive
	}
	deadline := time.Now().Add(wait)
	for {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return nil, fmt.Errorf("begin stream write: %w", err)
		}
		var held bool
		if err := tx.QueryRowContext(ctx, query, streamLockKey(projectID, stream)).Scan(&held); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("lock stream %q of project %s for writing: %w", storeutil.DefaultStream(stream), projectID, err)
		}
		if held {
			return tx, nil
		}
		_ = tx.Rollback()
		left := time.Until(deadline)
		if left <= 0 {
			return nil, platstore.ErrStreamBusy
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(min(streamRetry, left)):
		}
	}
}

// lockStream takes the stream's write lock for the rest of tx: exclusively for a
// push or a removal, shared for a block write.
func lockStream(ctx context.Context, tx Runner, projectID, stream string, exclusive bool) error {
	query := lockStreamShared
	if exclusive {
		query = lockStreamExclusive
	}
	if _, err := tx.ExecContext(ctx, query, streamLockKey(projectID, stream)); err != nil {
		return fmt.Errorf("lock stream %q of project %s for writing: %w", storeutil.DefaultStream(stream), projectID, err)
	}
	return nil
}

// streamLockKey names a project stream's write lock. Two streams whose keys hash
// alike take turns they did not need to, and nothing else.
func streamLockKey(projectID, stream string) string {
	return "stream-writes:" + projectID + ":" + storeutil.DefaultStream(stream)
}
