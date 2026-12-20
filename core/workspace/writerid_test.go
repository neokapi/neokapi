package workspace_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/workspace"
)

// A workspace keeps one writer id per project and remote, minted on first use
// and the same on every later read, also after the workspace is opened again.
func TestWriterIDIsMintedPerProjectAndRemote(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	w, err := workspace.OpenLocal(ctx, dir)
	require.NoError(t, err)
	one := workspace.NewFileRemote(t.TempDir()).Describe()
	two := workspace.NewFileRemote(t.TempDir()).Describe()

	a, err := w.WriterID(ctx, "prj_a", one)
	require.NoError(t, err)
	b, err := w.WriterID(ctx, "prj_b", one)
	require.NoError(t, err)
	aTwo, err := w.WriterID(ctx, "prj_a", two)
	require.NoError(t, err)
	require.Len(t, a, 16, "80 random bits in Crockford base32")
	assert.NotEqual(t, a, b, "each project gets a writer id of its own")
	assert.NotEqual(t, a, aTwo, "each remote gets a writer id of its own")
	again, err := w.WriterID(ctx, "prj_a", one)
	require.NoError(t, err)
	assert.Equal(t, a, again)
	require.NoError(t, w.Close())

	w, err = workspace.OpenLocal(ctx, dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close() })
	reopened, err := w.WriterID(ctx, "prj_a", one)
	require.NoError(t, err)
	assert.Equal(t, a, reopened)

	_, err = w.WriterID(ctx, "", one)
	require.Error(t, err, "a writer id belongs to a project")
	_, err = w.WriterID(ctx, "prj_a", workspace.RemoteDescriptor{})
	require.Error(t, err, "a writer id belongs to a remote")
}

// One project pushed to two remotes writes each under a writer id of its own.
// Each remote's log holds only that remote's id, the workspace reads every
// pushed operation as its own, a pull from either remote brings nothing back
// to merge, and a second push writes nothing.
func TestOneProjectPushedToTwoRemotesUsesTwoWriterIDs(t *testing.T) {
	ctx := t.Context()
	w, err := workspace.OpenLocal(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close() })
	_, err = w.Record(ctx,
		workspace.Op{Project: "prj", Kind: "context.keep", Payload: []byte(`{"n":1}`)},
		workspace.Op{Project: "prj", Kind: "context.keep", Payload: []byte(`{"n":2}`)},
	)
	require.NoError(t, err)

	remotes := []workspace.Remote{workspace.NewFileRemote(t.TempDir()), workspace.NewFileRemote(t.TempDir())}
	writers := map[string]bool{}
	for _, remote := range remotes {
		s := w.NewSync(remote, "prj", nopApplier{}, workspace.SyncOptions{})
		pushed, err := s.Push(ctx)
		require.NoError(t, err)
		require.Equal(t, 2, pushed.Pushed)

		writer, err := s.WriterID(ctx)
		require.NoError(t, err)
		writers[writer] = true
		names, err := remote.List(ctx, workspace.RemoteLogDir)
		require.NoError(t, err)
		require.NotEmpty(t, names)
		for _, name := range names {
			assert.Equal(t, writer, workspace.SegmentWriter(name), "the remote holds only this remote's writer id")
		}
	}
	assert.Len(t, writers, 2, "two remotes, two writer ids")

	pulled, err := w.PulledOps(ctx, "prj")
	require.NoError(t, err)
	assert.Empty(t, pulled, "every operation pushed to either remote is this workspace's own")
	for _, remote := range remotes {
		s := w.NewSync(remote, "prj", nopApplier{}, workspace.SyncOptions{Judge: demoteNothing})
		report, err := s.Pull(ctx)
		require.NoError(t, err)
		assert.Zero(t, report.Merged, "a pull finds this workspace's own segments and merges nothing")
		again, err := s.Push(ctx)
		require.NoError(t, err)
		assert.Zero(t, again.Pushed, "a second push to the remote writes nothing")
	}
	pulled, err = w.PulledOps(ctx, "prj")
	require.NoError(t, err)
	assert.Empty(t, pulled, "after the pulls, every operation is still this workspace's own")
}

// demoteNothing judges every pulled operation sound.
func demoteNothing(context.Context, *workspace.Workspace, []workspace.Op) ([]string, error) {
	return nil, nil
}

// Forgetting a remote forgets the writer id this workspace held there.
func TestForgetDropsTheWriterID(t *testing.T) {
	ctx := t.Context()
	w, err := workspace.OpenLocal(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close() })
	s := w.NewSync(workspace.NewFileRemote(t.TempDir()), "prj", nopApplier{}, workspace.SyncOptions{})
	before, err := s.WriterID(ctx)
	require.NoError(t, err)
	require.NoError(t, s.Forget(ctx))
	after, err := s.WriterID(ctx)
	require.NoError(t, err)
	assert.NotEqual(t, before, after)
}
