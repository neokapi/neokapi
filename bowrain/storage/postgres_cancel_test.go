package storage

import (
	"context"
	"errors"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestCancelledQueryStopsOnServer pins that a query whose context ends stops
// on PostgreSQL, not only in the client, and that the connection it ran on
// goes back to the pool in a state the next query can use.
//
// With pgx's default handler the client closes its socket and PostgreSQL
// keeps running the query: on 2026-12-15 the queries of cancelled requests
// and stopped tasks held prod's database at full CPU for up to 22 minutes.
func TestCancelledQueryStopsOnServer(t *testing.T) {
	dsn := os.Getenv("BOWRAIN_TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("set BOWRAIN_TEST_POSTGRES_URL to run the query cancellation test")
	}
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	q := u.Query()
	// One connection, so every query below runs on the connection the
	// cancelled query used.
	q.Set("pool_max_conns", "1")
	u.RawQuery = q.Encode()

	db, err := OpenPostgres(u.String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	var pid int
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT pg_backend_pid()`).Scan(&pid))

	// A marker no other test's query carries, so the activity check below
	// sees only this test's sleep.
	const sleep = `SELECT pg_sleep(30) /* cancelled-query-stops-on-server */`
	for range 5 {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		_, err := db.ExecContext(ctx, sleep)
		cancel()
		require.Error(t, err)
		require.True(t, errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil, "the query ended with its context: %v", err)

		// The next query runs on the same connection and finds the sleep gone.
		var samePID, running int
		require.NoError(t, db.QueryRowContext(t.Context(), `SELECT pg_backend_pid()`).Scan(&samePID))
		require.Equal(t, pid, samePID, "the cancelled query's connection is reused, not replaced")
		require.NoError(t, db.QueryRowContext(t.Context(),
			`SELECT count(*) FROM pg_stat_activity WHERE state = 'active' AND query LIKE '%cancelled-query-stops-on-server%' AND pid <> pg_backend_pid()`).Scan(&running))
		require.Zero(t, running, "the cancelled query still runs on the server")
	}
}
