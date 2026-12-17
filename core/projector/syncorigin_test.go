package projector_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// TestPulledAndRemoteOps: a workspace tells the operations another machine
// wrote from its own, pushed or not, and knows which of either a remote holds.
func TestPulledAndRemoteOps(t *testing.T) {
	ctx := t.Context()
	remote := workspace.NewFileRemote(t.TempDir())
	opts := workspace.SyncOptions{LocalKinds: projector.LocalKinds, Judge: projector.JudgePulled, CheckpointEvery: -1}

	mine, mineWS, _ := open(t)
	theirs, theirsWS, _ := open(t)
	widen := func(p *projector.Projector, id string) {
		require.NoError(t, p.Rules().WidenRule(ctx, workspace.Rule{ID: "prj_docs\x00" + id, Kind: "term", Origin: key, Payload: []byte(`{}`)}))
	}

	widen(mine, "mine")
	own, err := mineWS.NewestOpID(ctx)
	require.NoError(t, err)
	pulled, err := mineWS.PulledOps(ctx, key)
	require.NoError(t, err)
	assert.Empty(t, pulled)
	known, err := mineWS.RemoteOps(ctx, key)
	require.NoError(t, err)
	assert.NotContains(t, known, own, "nothing is sent yet")

	widen(theirs, "theirs")
	other, err := theirsWS.NewestOpID(ctx)
	require.NoError(t, err)
	_, err = theirsWS.NewSync(remote, key, theirs.Syncer(), opts).Push(ctx)
	require.NoError(t, err)

	sync := mineWS.NewSync(remote, key, mine.Syncer(), opts)
	_, err = sync.Pull(ctx)
	require.NoError(t, err)
	_, err = sync.Push(ctx)
	require.NoError(t, err)

	pulled, err = mineWS.PulledOps(ctx, key)
	require.NoError(t, err)
	assert.True(t, pulled[other])
	assert.False(t, pulled[own], "an operation this workspace wrote is never pulled, though a remote holds it")
	known, err = mineWS.RemoteOps(ctx, key)
	require.NoError(t, err)
	assert.True(t, known[own])
	assert.True(t, known[other])
}
