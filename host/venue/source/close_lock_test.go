package source

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change/filehome"
	"github.com/neokapi/neokapi/core/storage/filelock"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// Close waits for the checkout's sync lock for a stated bound. While another
// writer still holds it at the bound, Close stops waiting and reports that it
// could not save the sync state, and why.
func TestCloseReportsASaveItCouldNotMakeWhileTheSyncLockIsHeld(t *testing.T) {
	proj, _ := newServerProject(t, &bproject.ServerSpec{URL: "https://bowrain.example/acme/proj123", Stream: "main"}, nil)
	held, err := filehome.Lock(t.Context(), bproject.SyncCachePathFor(proj.Layout))
	require.NoError(t, err)
	defer held.Close()
	defer held.Unlock()

	saved := closeLockBound
	closeLockBound = 100 * time.Millisecond
	defer func() { closeLockBound = saved }()

	c := &BowrainSourceConnector{project: proj}
	got := make(chan error, 1)
	go func() { got <- c.Close() }()
	select {
	case err := <-got:
		require.ErrorIs(t, err, filelock.ErrStillHeld)
		assert.Contains(t, err.Error(), "could not save the checkout's sync state")
		assert.Contains(t, err.Error(), "held its lock for more than 100ms")
	case <-time.After(10 * time.Second):
		t.Fatal("Close kept waiting for the held sync lock")
	}
}
