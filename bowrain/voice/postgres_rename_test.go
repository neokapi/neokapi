package voice

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A rename through UpdateProfileAt records where the profile went: the old
// id leads to the current one after a second rename, and once the profile is
// deleted no old id leads anywhere. Another workspace's renames are not read.
func TestUpdateProfileAt_RecordsWhereARenamedProfileWent(t *testing.T) {
	store := newVoiceStore(t)
	ctx := t.Context()
	p := newTestProfile("ws-rename", "Docs")
	store = store.InWorkspace(p.Scope)
	require.NoError(t, store.CreateProfile(ctx, p))

	rename := func(id, name string) string {
		t.Helper()
		got, err := store.GetProfile(ctx, id)
		require.NoError(t, err)
		revs, err := store.Revisions(ctx, []string{id})
		require.NoError(t, err)
		got.Name = name
		require.NoError(t, store.UpdateProfileAt(ctx, got, revs[id]))
		return got.ID
	}
	to := func(id string) string {
		t.Helper()
		got, err := store.RenamedTo(ctx, id)
		require.NoError(t, err)
		return got
	}
	assert.Empty(t, to("docs"), "nothing renamed yet")
	require.Equal(t, "handbook", rename("docs", "Handbook"))
	assert.Equal(t, "handbook", to("docs"))
	require.Equal(t, "guide", rename("handbook", "Guide"))
	assert.Equal(t, "guide", to("docs"), "an older id follows the latest rename")
	assert.Equal(t, "guide", to("handbook"))

	other := store.InWorkspace("ws-other")
	got, err := other.RenamedTo(ctx, "docs")
	require.NoError(t, err)
	assert.Empty(t, got, "another workspace reads none of these renames")

	require.NoError(t, store.DeleteProfile(ctx, "guide"))
	assert.Empty(t, to("docs"), "a deleted profile stands under no id")
}
