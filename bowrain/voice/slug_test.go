package voice

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// A profile's id is its name slug within its workspace. A create takes the id
// its name spells, and the same slug in another workspace is another profile.
// A second name spelling the same slug is refused. A rename moves the profile
// and its versions to the id the new name spells.
func TestPostgresVoiceStore_IDsAreNameSlugsWithinAWorkspace(t *testing.T) {
	ctx := t.Context()
	base := newVoiceStore(t)
	a := base.InWorkspace("ws-a")
	b := base.InWorkspace("ws-b")

	pa := newTestProfile("ws-a", "Brand Voice")
	require.NoError(t, a.CreateProfile(ctx, pa))
	assert.Equal(t, "brand-voice", pa.ID)
	pb := newTestProfile("ws-b", "Brand Voice")
	pb.Description = "the other workspace's"
	require.NoError(t, b.CreateProfile(ctx, pb))

	got, err := a.GetProfile(ctx, "brand-voice")
	require.NoError(t, err)
	assert.Equal(t, "desc", got.Description)
	got, err = b.GetProfile(ctx, "brand-voice")
	require.NoError(t, err)
	assert.Equal(t, "the other workspace's", got.Description)

	_, err = base.GetProfile(ctx, "brand-voice")
	require.ErrorIs(t, err, ErrNoWorkspace, "an id names a profile only within a workspace")
	require.ErrorIs(t, a.CreateProfile(ctx, newTestProfile("ws-a", "brand  voice!")), ErrProfileExists)
	require.ErrorIs(t, a.CreateProfile(ctx, newTestProfile("ws-a", "日本語")), ErrNoSlug)

	got, err = a.GetProfile(ctx, "brand-voice")
	require.NoError(t, err)
	got.Name = "House Voice"
	require.NoError(t, a.UpdateProfileAt(ctx, got, revisionOf(t, a, "brand-voice")))
	assert.Equal(t, "house-voice", got.ID)
	_, err = a.GetProfile(ctx, "brand-voice")
	require.ErrorIs(t, err, ErrProfileNotFound)
	versions, err := a.ListProfileVersions(ctx, "house-voice")
	require.NoError(t, err)
	require.Len(t, versions, 1, "the version moves with the profile")
	assert.Equal(t, "Brand Voice", versions[0].Snapshot.Name)
}

// Replace is the one writer of a projected workspace's rows: it writes the
// profiles it is given with their versions, leaves one whose revision it
// holds, and deletes one it is not given, versions and all.
func TestPostgresVoiceStore_ReplaceWritesTheProjection(t *testing.T) {
	ctx := t.Context()
	store := newVoiceStore(t).InWorkspace("ws-proj")
	v1 := &coreprofile.VoiceProfile{ID: "house", Name: "House", Description: "Plain.", Version: 1, Scope: "ws-proj"}
	v2 := &coreprofile.VoiceProfile{ID: "house", Name: "House", Description: "Plain and direct.", Version: 2, Scope: "ws-proj"}
	promo := &coreprofile.VoiceProfile{ID: "promo", Name: "Promo", Description: "Bright.", Version: 1, Scope: "ws-proj"}

	require.NoError(t, store.Replace(ctx, []ProjectedProfile{
		{Profile: v2, History: []*coreprofile.VoiceProfile{v1}, Revision: "r-house-2"},
		{Profile: promo, Revision: "r-promo-1"},
	}, nil))
	got, err := store.GetProfile(ctx, "house")
	require.NoError(t, err)
	assert.Equal(t, "Plain and direct.", got.Description)
	assert.Equal(t, 2, got.Version)
	versions, err := store.ListProfileVersions(ctx, "house")
	require.NoError(t, err)
	require.Len(t, versions, 1)
	assert.Equal(t, "Plain.", versions[0].Snapshot.Description)
	revs, err := store.Revisions(ctx, []string{"house", "promo"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"house": "r-house-2", "promo": "r-promo-1"}, revs)

	// A profile no log ever recorded is never deleted: the projection
	// leaving it out says nothing about it.
	err = store.Replace(ctx, []ProjectedProfile{
		{Profile: v2, History: []*coreprofile.VoiceProfile{v1}, Revision: "r-house-2"},
	}, map[string]bool{"house": true})
	require.ErrorIs(t, err, ErrUnrecorded)
	_, err = store.GetProfile(ctx, "promo")
	require.NoError(t, err, "a refused Replace changes nothing")

	require.NoError(t, store.Replace(ctx, []ProjectedProfile{
		{Profile: v2, History: []*coreprofile.VoiceProfile{v1}, Revision: "r-house-2"},
	}, map[string]bool{"house": true, "promo": true}))
	_, err = store.GetProfile(ctx, "promo")
	require.ErrorIs(t, err, ErrProfileNotFound)
	versions, err = store.ListProfileVersions(ctx, "house")
	require.NoError(t, err)
	assert.Len(t, versions, 1)
}
