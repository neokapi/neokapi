package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
)

// projectLockRelease bounds the statements that release a project lock, so a
// release still runs when the work's own context is done.
const projectLockRelease = 10 * time.Second

// ProjectLocks serializes work on one project across every server and worker
// instance with a PostgreSQL session advisory lock, keyed by a namespace and
// the project's id.
type ProjectLocks struct {
	db        *sql.DB
	namespace string
}

// NewProjectLocks returns the locks of one namespace: work in two namespaces
// does not wait for each other.
func NewProjectLocks(db *sql.DB, namespace string) *ProjectLocks {
	return &ProjectLocks{db: db, namespace: namespace}
}

// Key is the text the lock of projectID hashes; a test reads the lock by it.
func (l *ProjectLocks) Key(projectID string) string {
	return l.namespace + ":" + projectID
}

// Lock waits for projectID's lock and holds it on a connection of its own
// until the returned release runs. Release ends that connection's session
// rather than returning it to the pool: an advisory lock is held by the
// session, and a session handed back still holding one would keep it.
func (l *ProjectLocks) Lock(ctx context.Context, projectID string) (func(), error) {
	conn, err := l.db.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("lock project %s: %w", projectID, err)
	}
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock(hashtextextended($1, 0))`, l.Key(projectID)); err != nil {
		endSession(ctx, conn)
		return nil, fmt.Errorf("lock project %s: %w", projectID, err)
	}
	key := l.Key(projectID)
	return func() {
		// The unlock releases the lock before release returns. Ending the
		// session alone would too, but only once the server has processed
		// the disconnect, so the next holder could still find it taken.
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), projectLockRelease)
		_, _ = conn.ExecContext(uctx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, key)
		cancel()
		endSession(ctx, conn)
	}, nil
}

// endSession closes the backend session under conn, which releases every
// session lock it holds, and tells database/sql not to reuse the connection.
func endSession(ctx context.Context, conn *sql.Conn) {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), projectLockRelease)
	defer cancel()
	_ = conn.Raw(func(dc any) error {
		if c, ok := dc.(*stdlib.Conn); ok {
			_ = c.Conn().Close(cctx)
		}
		return driver.ErrBadConn
	})
	_ = conn.Close()
}
