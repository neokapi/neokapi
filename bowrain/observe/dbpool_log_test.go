package observe

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/storage"
)

// lockedBuffer is a bytes.Buffer the logger and the test may share.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// The pool's log line is what the CloudWatch metric filters read: its
// message and field names are the contract this test pins.
func TestStartDBPoolLog_WritesTheContractFields(t *testing.T) {
	dsn := os.Getenv("BOWRAIN_TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("set BOWRAIN_TEST_POSTGRES_URL to run the pool log test")
	}
	db, err := storage.OpenPostgres(dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	var buf lockedBuffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	stop := StartDBPoolLog(db.DB, db.Pool(), "test", 20*time.Millisecond)
	require.NoError(t, db.PingContext(t.Context()))
	require.Eventually(t, func() bool { return strings.Contains(buf.String(), DBPoolLogMessage) },
		5*time.Second, 10*time.Millisecond)
	stop()
	stop() // stopping twice is safe

	var line map[string]any
	for l := range strings.SplitSeq(strings.TrimSpace(buf.String()), "\n") {
		if strings.Contains(l, DBPoolLogMessage) {
			require.NoError(t, json.Unmarshal([]byte(l), &line))
			break
		}
	}
	assert.Equal(t, DBPoolLogMessage, line["msg"])
	assert.Equal(t, "test", line["pool"])
	for _, k := range []string{"open", "in_use", "idle", "max_open", "waits", "wait_ms",
		"acquires", "empty_acquires", "empty_acquire_wait_ms", "canceled_acquires"} {
		_, ok := line[k].(float64)
		assert.True(t, ok, "field %s is a number: %v", k, line[k])
	}
	assert.EqualValues(t, storage.DefaultMaxConns, line["max_open"])
}
