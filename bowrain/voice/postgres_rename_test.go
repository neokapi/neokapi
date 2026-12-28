package voice

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreprofile "github.com/neokapi/neokapi/core/profile"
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

// The digest of a workspace's profiles moves with every write that changes
// what a binding resolves to, and with none in another workspace.
func TestProfilesDigest_MovesWithTheProfiles(t *testing.T) {
	root := newVoiceStore(t)
	ctx := t.Context()
	store := root.InWorkspace("ws-digest")
	last := ""
	moved := func() bool {
		t.Helper()
		now, err := store.ProfilesDigest(ctx)
		require.NoError(t, err)
		was := last
		last = now
		return was != now
	}
	edit := func(id string, change func(p *coreprofile.VoiceProfile)) {
		t.Helper()
		p, err := store.GetProfile(ctx, id)
		require.NoError(t, err)
		change(p)
		require.NoError(t, store.UpdateProfileAt(ctx, p, revisionOf(t, store, id)))
	}
	require.True(t, moved(), "a workspace without a profile has a digest too")

	require.NoError(t, store.CreateProfile(ctx, newTestProfile("ws-digest", "Docs")))
	assert.True(t, moved(), "a new profile")
	edit("docs", func(p *coreprofile.VoiceProfile) { p.Description = "another" })
	assert.True(t, moved(), "an edit")
	edit("docs", func(p *coreprofile.VoiceProfile) { p.Name = "Handbook" })
	assert.True(t, moved(), "another name")

	require.NoError(t, root.InWorkspace("ws-other").CreateProfile(ctx, newTestProfile("ws-other", "Docs")))
	assert.False(t, moved(), "a profile of another workspace")

	require.NoError(t, store.DeleteProfile(ctx, "handbook"))
	assert.True(t, moved(), "no profile")
	require.NoError(t, store.CreateProfile(ctx, newTestProfile("ws-digest", "Handbook")))
	first := last
	assert.True(t, moved(), "a profile with the name of a removed one")
	assert.NotEqual(t, first, last)

	_, err := root.ProfilesDigest(ctx)
	require.ErrorIs(t, err, ErrNoWorkspace)
}
