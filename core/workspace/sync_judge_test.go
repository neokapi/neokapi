package workspace_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/workspace"
)

// nopApplier applies nothing and writes no checkpoint.
type nopApplier struct{}

func (nopApplier) Apply(context.Context, bool) error { return nil }
func (nopApplier) Checkpoint(context.Context, []string) ([]byte, string, error) {
	return nil, "", nil
}
func (nopApplier) CheckpointMark([]byte) (string, []string, []string, error) {
	return "", nil, nil, nil
}
func (nopApplier) InstallCheckpoint(context.Context, []byte) error { return nil }

// A remote that does not govern what it holds carries no verdict a
// workspace may trust, so the workspace judges what it pulls from one: with
// no judge the pull merges nothing, and what the judge demotes is named by a
// verdict the workspace records beside the merge and keeps to itself. The
// judge sees only what the log does not hold.
func TestAnUngovernedPullIsJudged(t *testing.T) {
	ctx := t.Context()
	open := func() *workspace.Workspace {
		w, err := workspace.OpenLocal(ctx, t.TempDir())
		require.NoError(t, err)
		t.Cleanup(func() { _ = w.Close() })
		return w
	}
	a, b := open(), open()
	remote := workspace.NewFileRemote(t.TempDir())
	local := []string{workspace.OpGateVerdict}

	recorded, err := a.Record(ctx,
		workspace.Op{Project: "prj", Kind: "context.keep", Payload: []byte(`{"n":1}`)},
		workspace.Op{Project: "prj", Kind: "context.keep", Payload: []byte(`{"n":2}`)},
	)
	require.NoError(t, err)
	_, err = a.NewSync(remote, "prj", nopApplier{}, workspace.SyncOptions{LocalKinds: local}).Push(ctx)
	require.NoError(t, err)

	_, err = b.NewSync(remote, "prj", nopApplier{}, workspace.SyncOptions{LocalKinds: local}).Pull(ctx)
	require.ErrorIs(t, err, workspace.ErrNoJudge)
	held, err := b.Select(ctx, workspace.OpQuery{Project: "prj"})
	require.NoError(t, err)
	assert.Empty(t, held, "with no judge nothing is merged")

	var judged [][]string
	demoteSecond := func(_ context.Context, _ *workspace.Workspace, pulled []workspace.Op) ([]string, error) {
		var ids []string
		for _, op := range pulled {
			ids = append(ids, op.ID)
		}
		judged = append(judged, ids)
		return []string{recorded[1].ID}, nil
	}
	syncB := b.NewSync(remote, "prj", nopApplier{}, workspace.SyncOptions{LocalKinds: local, Judge: demoteSecond})
	pulled, err := syncB.Pull(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, pulled.Merged, "the verdict beside the merge is not counted as pulled")
	require.Len(t, judged, 1)
	assert.Equal(t, []string{recorded[0].ID, recorded[1].ID}, judged[0])

	held, err = b.Select(ctx, workspace.OpQuery{Project: "prj"})
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{recorded[1].ID: true}, workspace.Demoted(held), "the judge's demotion is a verdict in the log")

	// The verdict stays here: B's push carries only its own write.
	_, err = b.Record(ctx, workspace.Op{Project: "prj", Kind: "context.keep", Payload: []byte(`{"n":3}`)})
	require.NoError(t, err)
	pushed, err := syncB.Push(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, pushed.Pushed)

	// A pulls B's write back with the operations it recorded itself, and
	// judges only the one it does not hold.
	judged = nil
	_, err = a.NewSync(remote, "prj", nopApplier{}, workspace.SyncOptions{LocalKinds: local, Judge: demoteSecond}).Pull(ctx)
	require.NoError(t, err)
	require.Len(t, judged, 1)
	assert.Len(t, judged[0], 1, "what the log holds is not judged again")
	mine, err := a.Select(ctx, workspace.OpQuery{Project: "prj"})
	require.NoError(t, err)
	assert.Empty(t, workspace.Demoted(mine), "a judge naming an operation the log holds demotes nothing")
}

// An operation under an id the log does not hold is judged even when the log
// holds another operation at its content address: what the log records or
// replaces is decided by the id, never by what the remote says it is.
func TestAnUngovernedPullJudgesAnOperationAtAHeldAddress(t *testing.T) {
	ctx := t.Context()
	open := func() *workspace.Workspace {
		w, err := workspace.OpenLocal(ctx, t.TempDir())
		require.NoError(t, err)
		t.Cleanup(func() { _ = w.Close() })
		return w
	}
	a, b := open(), open()
	remote := workspace.NewFileRemote(t.TempDir())
	local := []string{workspace.OpGateVerdict}

	// A's write is older than B's at the same address, so recording it
	// replaces B's: the older id stands in every log.
	// The ids are minted a second apart so their order does not rest on
	// the random part of two ids minted in one millisecond.
	at := time.Now().Add(-time.Minute)
	older, err := a.Record(ctx, workspace.Op{ID: workspace.NewOpID(at, ""), Project: "prj", Kind: "terms.write", Address: "terms:berth", Payload: []byte(`{"n":1}`)})
	require.NoError(t, err)
	mine, err := b.Record(ctx, workspace.Op{ID: workspace.NewOpID(at.Add(time.Second), ""), Project: "prj", Kind: "terms.write", Address: "terms:berth", Payload: []byte(`{"n":2}`)})
	require.NoError(t, err)
	require.Greater(t, mine[0].ID, older[0].ID)
	other, err := a.Record(ctx, workspace.Op{Project: "prj", Kind: "context.observe", Payload: []byte(`{}`)})
	require.NoError(t, err)
	_, err = a.NewSync(remote, "prj", nopApplier{}, workspace.SyncOptions{LocalKinds: local}).Push(ctx)
	require.NoError(t, err)

	var judged []string
	judge := func(_ context.Context, _ *workspace.Workspace, pulled []workspace.Op) ([]string, error) {
		for _, op := range pulled {
			judged = append(judged, op.ID)
		}
		return nil, nil
	}
	_, err = b.NewSync(remote, "prj", nopApplier{}, workspace.SyncOptions{LocalKinds: local, Judge: judge}).Pull(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{older[0].ID, other[0].ID}, judged, "the operation that replaces one at a held address is judged")
	held, err := b.Select(ctx, workspace.OpQuery{Project: "prj", KindPrefix: "terms."})
	require.NoError(t, err)
	require.Len(t, held, 1)
	assert.Equal(t, older[0].ID, held[0].ID, "the older id replaced the held one")
}
