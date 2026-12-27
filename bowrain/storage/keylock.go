package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// KeyLockOptions describes one kind of lock taken through KeyLocks.
type KeyLockOptions struct {
	// Prefix goes before the key in the database, so that two kinds of lock with
	// the same key do not wait for each other.
	Prefix string
	// Conns is how many database connections the locks take at a time in this
	// process. The rest of the pool stays free for the work done under a lock.
	Conns int
	// Wait bounds the wait for a lock.
	Wait time.Duration
}

// KeyLocks locks keys, such as workspace ids, for longer than one transaction.
// Two locks apply: one in this process, and a PostgreSQL advisory lock that
// covers the other instances of the server. The zero value is ready for use.
//
// The second takes a database connection until the unlock, and the work under
// the lock needs others meanwhile. So one caller for each key takes a
// connection, and KeyLockOptions.Conns of them in this process.
type KeyLocks struct {
	mu    sync.Mutex
	keys  map[string]chan struct{}
	conns chan struct{}
}

// keyUnlockBudget bounds the release of a lock.
const keyUnlockBudget = 5 * time.Second

// Lock locks key against every other holder and returns the unlock. Without a
// database only the lock in this process applies.
func (l *KeyLocks) Lock(ctx context.Context, db *sql.DB, key string, opts KeyLockOptions) (unlock func(), err error) {
	wait, cancel := context.WithTimeout(ctx, opts.Wait)
	defer cancel()
	room, conns := l.rooms(key, opts.Conns)
	leave, err := enter(wait, room)
	if err != nil {
		return nil, fmt.Errorf("lock %s%s: %w", opts.Prefix, key, err)
	}
	if db == nil {
		return leave, nil
	}
	giveBack, err := enter(wait, conns)
	if err != nil {
		leave()
		return nil, fmt.Errorf("lock %s%s: %w", opts.Prefix, key, err)
	}
	conn, err := db.Conn(wait)
	if err != nil {
		giveBack()
		leave()
		return nil, fmt.Errorf("lock %s%s: %w", opts.Prefix, key, err)
	}
	if _, err := conn.ExecContext(wait, `SELECT pg_advisory_lock(hashtextextended($1, 0))`, opts.Prefix+key); err != nil {
		closeSession(conn)
		giveBack()
		leave()
		return nil, fmt.Errorf("lock %s%s: %w", opts.Prefix, key, err)
	}
	return func() {
		defer leave()
		defer giveBack()
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), keyUnlockBudget)
		defer cancel()
		if _, err := conn.ExecContext(uctx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, opts.Prefix+key); err != nil {
			slog.WarnContext(ctx, "ending the database session that has a lock", "lock", opts.Prefix+key, "error", err)
			closeSession(conn)
			return
		}
		_ = conn.Close()
	}, nil
}

// rooms returns the channel that admits one holder of key, and the one that
// admits a caller to a database connection.
func (l *KeyLocks) rooms(key string, conns int) (room, connRoom chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.keys == nil {
		l.keys = map[string]chan struct{}{}
		l.conns = make(chan struct{}, max(conns, 1))
	}
	if l.keys[key] == nil {
		l.keys[key] = make(chan struct{}, 1)
	}
	return l.keys[key], l.conns
}

// enter takes a place in room, waiting for one until ctx is done, and returns
// what gives it back.
func enter(ctx context.Context, room chan struct{}) (leave func(), err error) {
	select {
	case room <- struct{}{}:
		return func() { <-room }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// closeSession closes the database session behind conn instead of returning it to
// the pool, which releases a session lock it may still have.
func closeSession(conn *sql.Conn) {
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	_ = conn.Close()
}
