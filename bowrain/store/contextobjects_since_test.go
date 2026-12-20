package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/workspace"
)

// A listing from a position names only what was created at or after it under
// the directory, in this project, whatever order the names sort in.
func TestListContextObjectsSince_ListsWhatArrived(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p, other := createTestProject(t, s), createTestProject(t, s)
	put := func(project string, names ...string) {
		t.Helper()
		var batch []platstore.ContextObject
		for _, name := range names {
			batch = append(batch, platstore.ContextObject{Name: name, Data: []byte(name + "\n")})
		}
		require.NoError(t, s.PutContextObjects(ctx, project, platstore.Member("m"), batch))
	}
	seg := workspace.SegmentName
	late := seg("zz", "000000000000000000000001")
	put(p.ID, late)

	names, position, changes, err := s.ListContextObjectsSince(ctx, p.ID, workspace.RemoteLogDir, 0)
	require.NoError(t, err)
	assert.False(t, changes, "every name is listed")
	assert.Contains(t, names, late)
	assert.Positive(t, position)
	all, err := s.ListContextObjects(ctx, p.ID, workspace.RemoteLogDir)
	require.NoError(t, err)
	assert.Equal(t, all, names)

	early := seg("aa", "000000000000000000000002")
	put(p.ID, early, late)
	put(other.ID, seg("bb", "000000000000000000000003"))
	names, next, changes, err := s.ListContextObjectsSince(ctx, p.ID, workspace.RemoteLogDir, position)
	require.NoError(t, err)
	assert.True(t, changes)
	assert.Contains(t, names, early)
	assert.NotContains(t, names, seg("bb", "000000000000000000000003"))
	assert.GreaterOrEqual(t, next, position)
	blobs, _, changes, err := s.ListContextObjectsSince(ctx, p.ID, workspace.RemoteBlobDir, position)
	require.NoError(t, err)
	assert.True(t, changes)
	assert.Empty(t, blobs)

	_, _, _, err = s.ListContextObjectsSince(ctx, p.ID, "other/", position)
	require.Error(t, err)
}

// An object whose transaction began before a listing and committed after it
// is listed from the position that listing returned.
func TestListContextObjectsSince_ALateCommitIsNotSkipped(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	slowName := workspace.SegmentName("slow", "000000000000000000000001")
	quickName := workspace.SegmentName("quick", "000000000000000000000002")

	slow, err := s.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer slow.Rollback() //nolint:errcheck // committed below; a failed test leaves it to roll back
	_, err = putContextObjectsTx(ctx, slow, p.ID, platstore.Member("m"), []platstore.ContextObject{{Name: slowName, Data: []byte("slow\n")}})
	require.NoError(t, err)
	require.NoError(t, s.PutContextObjects(ctx, p.ID, platstore.Member("m"), []platstore.ContextObject{{Name: quickName, Data: []byte("quick\n")}}))

	names, position, _, err := s.ListContextObjectsSince(ctx, p.ID, workspace.RemoteLogDir, 0)
	require.NoError(t, err)
	assert.Contains(t, names, quickName)
	assert.NotContains(t, names, slowName, "the slow write is not visible yet")
	require.NoError(t, slow.Commit())

	names, _, changes, err := s.ListContextObjectsSince(ctx, p.ID, workspace.RemoteLogDir, position)
	require.NoError(t, err)
	assert.True(t, changes)
	assert.Contains(t, names, slowName)
}

// A position this database has not issued is answered with every name.
func TestListContextObjectsSince_APositionNotReachedListsEveryName(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	name := workspace.SegmentName("w1", "000000000000000000000001")
	require.NoError(t, s.PutContextObjects(ctx, p.ID, platstore.Member("m"), []platstore.ContextObject{{Name: name, Data: []byte("one\n")}}))
	const future = int64(1) << 60
	names, position, changes, err := s.ListContextObjectsSince(ctx, p.ID, workspace.RemoteLogDir, future)
	require.NoError(t, err)
	assert.False(t, changes)
	assert.Contains(t, names, name)
	assert.Less(t, position, future)
}
