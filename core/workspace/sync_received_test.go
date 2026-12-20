package workspace_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/workspace"
)

// An operation that records what the venue sent stays in the log, and no push
// carries it: the venue holds what it says. The operations recorded beside it
// travel as before.
func TestAReceivedOperationIsNotPushed(t *testing.T) {
	ctx := t.Context()
	w, err := workspace.OpenLocal(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close() })
	remote := workspace.NewFileRemote(t.TempDir())

	recorded, err := w.Record(ctx,
		workspace.Op{Project: "prj", Kind: "decision.record", Payload: []byte(`{"from":"venue"}`), Received: true},
		workspace.Op{Project: "prj", Kind: "decision.record", Payload: []byte(`{"from":"here"}`)},
	)
	require.NoError(t, err)

	sync := w.NewSync(remote, "prj", nopApplier{}, workspace.SyncOptions{})
	st, err := sync.Status(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, st.ToPush, "only the operation made here is waiting to be pushed")

	_, err = sync.Push(ctx)
	require.NoError(t, err)
	names, err := remote.List(ctx, workspace.RemoteLogDir)
	require.NoError(t, err)
	var pushed []string
	for _, name := range names {
		data, err := remote.Get(ctx, name)
		require.NoError(t, err)
		ops, err := workspace.DecodeSegment(data, "prj")
		require.NoError(t, err)
		for _, op := range ops {
			pushed = append(pushed, op.ID)
		}
	}
	assert.Equal(t, []string{recorded[1].ID}, pushed)

	held, err := w.Select(ctx, workspace.OpQuery{Project: "prj"})
	require.NoError(t, err)
	require.Len(t, held, 2, "the received operation stays in the log, so a rebuild replays it")
	assert.True(t, held[0].Received, "the log keeps the mark with the operation")
	assert.False(t, held[1].Received)
}
