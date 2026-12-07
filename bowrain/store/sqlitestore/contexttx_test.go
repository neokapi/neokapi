package sqlitestore

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/workspace"
)

// A context transaction holds the database's write lock from its first
// statement, which is all LockContext and LockWorkspace rely on: a second
// transaction begins only once the first has committed, and so reads what
// the first wrote.
func TestInContextTx_SerializesWriters(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	first := platstore.ContextObject{Name: workspace.SegmentName("w1", "000000000000000000000001"), Data: []byte("one\n")}

	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- s.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) error {
			if err := tx.PutContextObjects(ctx, p.ID, platstore.Member("a"), []platstore.ContextObject{first}); err != nil {
				return err
			}
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered
	// The first transaction holds its write. It is released a little after
	// the second has begun, so a second that did not wait for it would read
	// before it commits. The outcome does not depend on the delay.
	time.AfterFunc(200*time.Millisecond, func() { close(release) })
	var seen bool
	require.NoError(t, s.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) error {
		_, err := tx.GetContextObject(ctx, p.ID, first.Name)
		seen = err == nil
		return nil
	}))
	require.NoError(t, <-done)
	assert.True(t, seen, "the second transaction began only after the first committed")
}
