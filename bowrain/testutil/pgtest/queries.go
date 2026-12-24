package pgtest

import (
	"context"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/neokapi/neokapi/bowrain/storage"
)

// Queries returns the SQL of every statement a test database is sent while fn
// runs, in the order they start. A test holds a read to a number of statements
// that does not grow with what it reads.
func Queries(t testing.TB, db *storage.PgDB, fn func()) []string {
	t.Helper()
	log, ok := db.Pool().Config().ConnConfig.Tracer.(*queryLog)
	if !ok {
		t.Fatal("the database is not a pgtest one, so its statements are not kept")
	}
	log.start()
	defer log.stop()
	fn()
	return log.stop()
}

// queryLog keeps the statements a pool sends while a test asks for them.
type queryLog struct {
	mu   sync.Mutex
	on   bool
	sent []string
}

func (l *queryLog) start() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.on, l.sent = true, nil
}

func (l *queryLog) stop() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.on = false
	return l.sent
}

func (l *queryLog) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.on {
		l.sent = append(l.sent, q.SQL)
	}
	return ctx
}

func (l *queryLog) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
