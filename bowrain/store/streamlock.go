package store

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

// Writers to a project stream take turns with a push applying to it, through a
// transaction-scoped advisory lock on the stream. Without it, a push and a
// write-back that take block rows in different orders deadlock. A push, and
// a removal made directly, hold the lock exclusively. Block writes and recorded
// decisions share it, so they wait only for an applying push.
//
// A push takes its stream's lock before any other (PushApplier.HoldStream).
// The workspace's context lock, which admission and a voice profile write
// take, comes after it, so two pushes to one stream wait in the same order.

const (
	lockStreamExclusive = `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`
	lockStreamShared    = `SELECT pg_advisory_xact_lock_shared(hashtextextended($1, 0))`
)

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
