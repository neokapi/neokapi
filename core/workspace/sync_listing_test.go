package workspace_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/workspace"
)

// positionedRemote is a remote that lists from a position
// (workspace.RemoteChanges): the number of objects it had been given. It
// records each listing of the log it answered.
type positionedRemote struct {
	workspace.Remote
	arrived []string
	// listed is how many names each listing of the log answered with, and
	// asked the position each one named.
	listed []int
	asked  []string
	// failGets makes every read of an object fail.
	failGets bool
}

func newPositionedRemote(t *testing.T) *positionedRemote {
	t.Helper()
	return &positionedRemote{Remote: workspace.NewFileRemote(t.TempDir())}
}

func (r *positionedRemote) Put(ctx context.Context, objs ...workspace.Object) error {
	if err := r.Remote.Put(ctx, objs...); err != nil {
		return err
	}
	for _, o := range objs {
		r.arrived = append(r.arrived, o.Name)
	}
	return nil
}

func (r *positionedRemote) Get(ctx context.Context, name string) ([]byte, error) {
	if r.failGets {
		return nil, errors.New("the connection dropped")
	}
	return r.Remote.Get(ctx, name)
}

func (r *positionedRemote) ListSince(_ context.Context, dir, since string) (workspace.Listing, error) {
	out := workspace.Listing{Position: strconv.Itoa(len(r.arrived))}
	from, err := strconv.Atoi(since)
	if err != nil || from > len(r.arrived) {
		from = 0
	} else {
		out.Changes = true
	}
	for _, name := range r.arrived[from:] {
		if strings.HasPrefix(name, dir) {
			out.Names = append(out.Names, name)
		}
	}
	slices.Sort(out.Names)
	r.listed = append(r.listed, len(out.Names))
	r.asked = append(r.asked, since)
	return out, nil
}

func listingWorkspace(t *testing.T) *workspace.Workspace {
	t.Helper()
	w, err := workspace.OpenLocal(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close() })
	return w
}

func listingOptions() workspace.SyncOptions {
	return workspace.SyncOptions{
		LocalKinds: []string{workspace.OpGateVerdict}, CheckpointEvery: -1,
		Judge: func(context.Context, *workspace.Workspace, []workspace.Op) ([]string, error) { return nil, nil },
	}
}

// pushOne records one operation in a workspace of its own and pushes it, as
// another machine does.
func pushOne(t *testing.T, remote workspace.Remote, n int) {
	t.Helper()
	ctx := t.Context()
	w := listingWorkspace(t)
	_, err := w.Record(ctx, workspace.Op{Project: "prj", Kind: "context.keep", Payload: []byte(`{"n":` + strconv.Itoa(n) + `}`)})
	require.NoError(t, err)
	_, err = w.NewSync(remote, "prj", nopApplier{}, listingOptions()).Push(ctx)
	require.NoError(t, err)
}

// A pull with nothing new is answered with no names, however many segments
// the remote holds. A segment whose name sorts before every one seen is still
// pulled, because a position follows arrival and a name does not.
func TestAPullListsOnlyWhatArrivedSinceTheLast(t *testing.T) {
	ctx := t.Context()
	remote := newPositionedRemote(t)
	for n := range 5 {
		pushOne(t, remote, n)
	}
	here := listingWorkspace(t)
	sync := here.NewSync(remote, "prj", nopApplier{}, listingOptions())
	remote.listed, remote.asked = nil, nil

	pulled, err := sync.Pull(ctx)
	require.NoError(t, err)
	assert.Equal(t, 5, pulled.Merged)
	pulled, err = sync.Pull(ctx)
	require.NoError(t, err)
	assert.Zero(t, pulled.Merged)
	assert.False(t, pulled.Empty, "a remote with nothing new still holds segments")
	assert.Equal(t, []int{5, 0}, remote.listed)
	assert.Equal(t, []string{"", "5"}, remote.asked)

	first := "00000000000000000000000001"[:24]
	data, err := workspace.EncodeSegment([]workspace.Op{{ID: first, Project: "prj", Kind: "context.keep", Payload: []byte(`{"n":9}`), At: time.Now()}})
	require.NoError(t, err)
	require.NoError(t, remote.Put(ctx, workspace.Object{Name: workspace.SegmentName("0", first), Data: data}))
	pulled, err = sync.Pull(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, pulled.Merged)
	assert.Equal(t, []int{5, 0, 1}, remote.listed)
}

// A pull that fails to read a segment keeps no position past it, so the next
// pull lists it again.
func TestAFailedPullKeepsItsPosition(t *testing.T) {
	ctx := t.Context()
	remote := newPositionedRemote(t)
	pushOne(t, remote, 1)
	sync := listingWorkspace(t).NewSync(remote, "prj", nopApplier{}, listingOptions())
	_, err := sync.Pull(ctx)
	require.NoError(t, err)

	pushOne(t, remote, 2)
	remote.failGets = true
	_, err = sync.Pull(ctx)
	require.Error(t, err)
	remote.failGets = false
	pulled, err := sync.Pull(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, pulled.Merged)
}

// Every name is listed again once the position has stood for RelistEvery,
// and after the records it covers are discarded.
func TestAPositionIsNotUsedForever(t *testing.T) {
	ctx := t.Context()
	for _, tt := range []struct {
		name   string
		every  time.Duration
		forget func(t *testing.T, w *workspace.Workspace, s *workspace.Sync)
		merged int
	}{
		{name: "it has stood long enough", every: -1},
		{name: "the sync state is forgotten", forget: func(t *testing.T, _ *workspace.Workspace, s *workspace.Sync) {
			require.NoError(t, s.Forget(t.Context()))
		}},
		{name: "the project is forgotten", merged: 2, forget: func(t *testing.T, w *workspace.Workspace, _ *workspace.Sync) {
			require.NoError(t, w.Forget(t.Context(), "prj"))
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			remote := newPositionedRemote(t)
			pushOne(t, remote, 1)
			pushOne(t, remote, 2)
			w := listingWorkspace(t)
			opts := listingOptions()
			opts.RelistEvery = tt.every
			sync := w.NewSync(remote, "prj", nopApplier{}, opts)
			_, err := sync.Pull(ctx)
			require.NoError(t, err)
			if tt.forget != nil {
				tt.forget(t, w, sync)
			}
			remote.listed, remote.asked = nil, nil
			pulled, err := sync.Pull(ctx)
			require.NoError(t, err)
			assert.Equal(t, []string{""}, remote.asked)
			assert.Equal(t, []int{2}, remote.listed)
			assert.Equal(t, tt.merged, pulled.Merged)
		})
	}
}

// An older kapi sharing the workspace deletes the records of what was pulled
// and knows nothing of the position beside them.
func TestAPositionWithoutItsRecordsIsNotUsed(t *testing.T) {
	ctx := t.Context()
	remote := newPositionedRemote(t)
	pushOne(t, remote, 1)
	pushOne(t, remote, 2)
	w := listingWorkspace(t)
	sync := w.NewSync(remote, "prj", nopApplier{}, listingOptions())
	_, err := sync.Pull(ctx)
	require.NoError(t, err)
	_, err = workspace.RegistryForTest(w).ExecContext(ctx, `DELETE FROM workspace_sync_segments`)
	require.NoError(t, err)
	remote.asked = nil
	_, err = sync.Pull(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{""}, remote.asked)
}
