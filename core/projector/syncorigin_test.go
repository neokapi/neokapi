package projector_test

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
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

// TestPulledOps_TheNameOfASegmentDecidesNothing: whoever can write to a
// remote chooses a segment's name, and with it the writer id it carries. A
// segment under this workspace's writer id that this workspace did not push
// holds operations from elsewhere, and a copy of a segment it pushed, under
// another writer id, holds its own.
func TestPulledOps_TheNameOfASegmentDecidesNothing(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	remote := workspace.NewFileRemote(dir)
	opts := workspace.SyncOptions{LocalKinds: projector.LocalKinds, Judge: projector.JudgePulled, CheckpointEvery: -1}

	mine, mineWS, _ := open(t)
	theirs, theirsWS, _ := open(t)
	widen := func(p *projector.Projector, id string) {
		require.NoError(t, p.Rules().WidenRule(ctx, workspace.Rule{ID: "prj_docs\x00" + id, Kind: "term", Origin: key, Payload: []byte(`{}`)}))
	}

	widen(mine, "mine")
	own, err := mineWS.NewestOpID(ctx)
	require.NoError(t, err)
	_, err = mineWS.NewSync(remote, key, mine.Syncer(), opts).Push(ctx)
	require.NoError(t, err)
	mineSeg := onlySegment(t, dir)

	// They push to a remote of their own, so the only copy of their
	// operation here is the one under this workspace's writer id.
	widen(theirs, "theirs")
	other, err := theirsWS.NewestOpID(ctx)
	require.NoError(t, err)
	elsewhere := t.TempDir()
	_, err = theirsWS.NewSync(workspace.NewFileRemote(elsewhere), key, theirs.Syncer(), opts).Push(ctx)
	require.NoError(t, err)
	theirSeg := onlySegment(t, elsewhere)

	mineWriter, theirWriter := workspace.SegmentWriter(mineSeg), workspace.SegmentWriter(theirSeg)
	require.NotEqual(t, mineWriter, theirWriter)
	copySegment(t, elsewhere, dir, theirSeg, mineWriter+"/"+path.Base(theirSeg))
	copySegment(t, dir, dir, mineSeg, theirWriter+"/"+path.Base(mineSeg))

	_, err = mineWS.NewSync(remote, key, mine.Syncer(), opts).Pull(ctx)
	require.NoError(t, err)
	pulled, err := mineWS.PulledOps(ctx, key)
	require.NoError(t, err)
	assert.True(t, pulled[other], "an operation from elsewhere is pulled, whatever writer id its segment names")
	assert.False(t, pulled[own], "an operation this workspace pushed is its own, whatever writer id a copy names")
}

// segments lists the operation segments a file remote holds, by object name.
func segments(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	root := filepath.Join(dir, workspace.RemoteLogDir)
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".jsonl") {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		out = append(out, filepath.ToSlash(rel))
		return err
	}))
	return out
}

func onlySegment(t *testing.T, dir string) string {
	t.Helper()
	segs := segments(t, dir)
	require.Len(t, segs, 1)
	return segs[0]
}

func copySegment(t *testing.T, fromDir, dir, from, to string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(fromDir, from))
	require.NoError(t, err)
	to = workspace.RemoteLogDir + to
	require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, to)), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, to), data, 0o644))
}
