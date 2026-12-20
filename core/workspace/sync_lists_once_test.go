package workspace_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/workspace"
)

// countingRemote counts the listings of each directory it answers.
type countingRemote struct {
	workspace.Remote
	lists map[string]int
}

func (r *countingRemote) List(ctx context.Context, dir string) ([]string, error) {
	r.lists[dir]++
	return r.Remote.List(ctx, dir)
}

// A push right after a pull through the same Sync, as `kapi context sync`
// runs them, takes the segment names the pull listed. A push lists the
// remote's blobs only when an operation names one, and lists its checkpoints
// only when one may be due.
func TestAPullAndPushListEachDirectoryOnce(t *testing.T) {
	ctx := t.Context()
	remote := &countingRemote{Remote: workspace.NewFileRemote(t.TempDir()), lists: map[string]int{}}
	w := listingWorkspace(t)
	opts := listingOptions()
	opts.CheckpointEvery = 100
	sync := w.NewSync(remote, "prj", nopApplier{}, opts)

	_, err := w.Record(ctx, workspace.Op{Project: "prj", Kind: "context.keep", Payload: []byte(`{"n":1}`)})
	require.NoError(t, err)
	_, err = sync.Pull(ctx)
	require.NoError(t, err)
	pushed, err := sync.Push(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, pushed.Pushed)
	assert.Equal(t, map[string]int{workspace.RemoteLogDir: 1, workspace.RemoteCheckpointsDir: 1}, remote.lists,
		"one listing of the log for both, no blobs, and the checkpoints once")

	clear(remote.lists)
	_, err = w.Record(ctx, workspace.Op{Project: "prj", Kind: "context.keep", Payload: []byte(`{"n":2}`)})
	require.NoError(t, err)
	_, err = sync.Push(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{workspace.RemoteLogDir: 1}, remote.lists,
		"a push with no pull before it reads the log itself, and no checkpoint is due")

	clear(remote.lists)
	address, err := w.PutBlob(ctx, []byte("a voice profile"))
	require.NoError(t, err)
	_, err = w.Record(ctx, workspace.Op{Project: "prj", Kind: "context.keep", Payload: []byte(`{"blob":"` + address + `"}`)})
	require.NoError(t, err)
	pushed, err = sync.Push(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, pushed.Blobs)
	assert.Equal(t, 1, remote.lists[workspace.RemoteBlobDir], "an operation that names a blob lists the remote's blobs")
}
