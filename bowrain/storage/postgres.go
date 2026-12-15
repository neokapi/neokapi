package storage

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
)

// DefaultMaxConns limits a pool when the DSN omits pool_max_conns.
const DefaultMaxConns int32 = 25

// PgDB owns a SQL handle and the optional pgx pool that supplies its connections.
type PgDB struct {
	*sql.DB
	connStr string
	pool    *pgxpool.Pool // nil when opened via sql.Open (no pgx pool)
}

// Pool returns the pool used by native pgx callers. It is nil for a SQL-only handle.
func (db *PgDB) Pool() *pgxpool.Pool {
	return db.pool
}

// WrapPgDB takes ownership of a SQL handle and its optional pgx pool.
func WrapPgDB(db *sql.DB, connStr string, pool *pgxpool.Pool) *PgDB {
	return &PgDB{DB: db, connStr: connStr, pool: pool}
}

// AfterConnectFunc is the type for pgx AfterConnect hooks.
type AfterConnectFunc func(ctx context.Context, conn *pgx.Conn) error

// OpenPostgres opens a PostgreSQL database with the given connection string.
// The connection string should be a PostgreSQL DSN or URL, e.g.:
//
//	"postgres://user:pass@host:5432/dbname?sslmode=disable"
func OpenPostgres(connStr string) (*PgDB, error) {
	return OpenPostgresWithPool(connStr, nil)
}

// OpenPostgresWithPool opens a PostgreSQL database via pgxpool, optionally
// wiring an AfterConnect hook for per-connection session setup. The pool
// is exposed via PgDB.Pool() for subsystems that need native pgx access.
func OpenPostgresWithPool(connStr string, afterConnect AfterConnectFunc) (*PgDB, error) {
	poolConfig, err := pgxpool.ParseConfig(connStr)
	if err != nil {
		return nil, fmt.Errorf("parse postgres config: %w", err)
	}

	// pgxpool.ParseConfig fills MaxConns with max(4, NumCPU) when the
	// connection string is silent, which is a container-sized number, not a
	// server-sized one. Name the ceiling here so the deployment's concurrency
	// does not depend on how many cores the scheduler handed the task.
	if !dsnSetsPoolMaxConns(connStr) {
		poolConfig.MaxConns = DefaultMaxConns
	}

	if afterConnect != nil {
		poolConfig.AfterConnect = afterConnect
	}
	CancelQueriesOnContextEnd(poolConfig)

	pool, err := pgxpool.NewWithConfig(context.Background(), poolConfig)
	if err != nil {
		return nil, fmt.Errorf("create postgres pool: %w", err)
	}

	db := WrapPgDB(stdlib.OpenDBFromPool(pool), connStr, pool)
	ConfigureSQLOverPool(db.DB, poolConfig.MaxConns)

	if err := db.PingContext(context.Background()); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}

	return db, nil
}

// cancelDeadlineDelay is how long a connection whose context ended waits for
// the server to answer the cancel request before the connection is closed.
const cancelDeadlineDelay = 3 * time.Second

// CancelQueriesOnContextEnd makes a query whose context ends stop on the
// server too. pgx's default handler only sets a deadline on the socket: the
// client gives up and closes the connection, and PostgreSQL keeps running
// the query until it tries to send a result. A cancelled request then leaves
// its query holding a CPU for as long as the query takes. This handler sends
// PostgreSQL a cancel request at once and closes the connection only when
// the server has not answered within cancelDeadlineDelay.
//
// A connection whose query was cancelled stays usable: the server ends the
// query with an error, and pgx reads the connection back to idle before the
// pool hands it out again. A connection the deadline closed is discarded by
// the pool.
func CancelQueriesOnContextEnd(cfg *pgxpool.Config) {
	cfg.ConnConfig.BuildContextWatcherHandler = func(c *pgconn.PgConn) ctxwatch.Handler {
		return &pgconn.CancelRequestContextWatcherHandler{Conn: c, DeadlineDelay: cancelDeadlineDelay}
	}
}

// ConfigureSQLOverPool sets the SQL connection limit to the pgx pool size.
// With a higher limit, SQL callers can block inside pgx while database/sql
// has connections available to callers on its own wait queue.
//
// pgx owns idle connections so native pgx callers can acquire them too.
func ConfigureSQLOverPool(db *sql.DB, poolMaxConns int32) {
	db.SetMaxOpenConns(int(poolMaxConns))
	db.SetMaxIdleConns(0)
}

// dsnSetsPoolMaxConns reports whether the connection string names a pool size
// itself, in either form pgxpool accepts: a URL query parameter, or a
// keyword/value pair. When it does, that number is the operator's — a
// deployment budgets connections across its replicas against the server's
// max_connections, and a default must not raise it.
func dsnSetsPoolMaxConns(connStr string) bool {
	const key = "pool_max_conns"
	if u, err := url.Parse(connStr); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") {
		return u.Query().Has(key)
	}
	for field := range strings.FieldsSeq(connStr) {
		if k, _, ok := strings.Cut(field, "="); ok && k == key {
			return true
		}
	}
	return false
}

// Close releases the SQL handle and then the pool that owns its connections.
func (db *PgDB) Close() error {
	err := db.DB.Close()
	if db.pool != nil {
		db.pool.Close()
	}
	return err
}

// ConnStr returns the connection string used to open the database.
func (db *PgDB) ConnStr() string {
	return db.connStr
}
