package store_test

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// A read that finds no snapshot creates the row and holds its claim, so no
// instance's refresh takes the same row and counts the same change. Refreshes
// that claim whatever is due, with no quiet period, run while the reads
// create their rows.
func TestClaimReviewPlanSnapshot_ANewRowIsNeverDueToAnotherInstance(t *testing.T) {
	ctx := t.Context()
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	const rows = 60
	for i := range rows {
		require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
			ID: fmt.Sprintf("p-%d", i), Name: "P", DefaultSourceLanguage: "en", WorkspaceID: "ws", Properties: map[string]string{},
		}))
	}

	stop := make(chan struct{})
	var taken atomic.Int32
	var failed atomic.Pointer[error]
	var refreshes sync.WaitGroup
	for range 4 {
		refreshes.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				claims, err := cs.ClaimDueReviewPlanSnapshots(ctx, 0, 0, time.Minute, 10)
				if err != nil {
					failed.CompareAndSwap(nil, &err)
					return
				}
				taken.Add(int32(len(claims)))
			}
		})
	}
	for i := range rows {
		_, ok, err := cs.ClaimReviewPlanSnapshot(ctx, fmt.Sprintf("p-%d", i), "main", "ws", "ws", time.Minute)
		require.NoError(t, err)
		assert.True(t, ok, "the read that creates a row holds its claim")
	}
	close(stop)
	refreshes.Wait()
	if err := failed.Load(); err != nil {
		require.NoError(t, *err, "a refresh's claim")
	}
	assert.Zero(t, taken.Load(), "no refresh took a row a read created")
}
