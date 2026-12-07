package projector_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// VoiceProfilesAsOf folds the voice writes up to an instant into the profiles
// the store held then, and over the whole log it is the store the projector
// wrote: the same guidance at the same revision.
func TestVoiceProfilesAsOfIsTheStoreTheProjectorWrote(t *testing.T) {
	p, ws, _ := open(t)
	ctx := t.Context()
	vc := p.Voice()

	require.NoError(t, vc.CreateProfile(ctx, &coreprofile.VoiceProfile{ID: "house", Name: "House", Description: "Plain."}))
	require.NoError(t, vc.CreateProfile(ctx, &coreprofile.VoiceProfile{ID: "promo", Name: "Promo", Description: "Bright."}))
	require.NoError(t, vc.UpdateProfile(ctx, &coreprofile.VoiceProfile{ID: "house", Name: "House", Description: "Plain and direct."}))
	require.NoError(t, vc.DeleteProfile(ctx, "promo"))

	ops, err := ws.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: projector.KindVoice})
	require.NoError(t, err)
	require.Len(t, ops, 4, "one operation per write")
	workspace.SortOps(ops)

	before, err := projector.VoiceProfilesAsOf(ctx, ws, key, ops[0].At.Add(-time.Nanosecond))
	require.NoError(t, err)
	assert.Empty(t, before, "nothing was written before the first write")

	whole, err := projector.VoiceProfilesAsOf(ctx, ws, key, time.Time{})
	require.NoError(t, err)
	assert.NotContains(t, whole, "promo", "a deleted profile is not held")
	held, err := vc.GetProfile(ctx, "house")
	require.NoError(t, err)
	require.Contains(t, whole, "house")
	assert.Equal(t, held.Version, whole["house"].Version, "the revision the store numbers")
	assert.Equal(t, coreprofile.RenderVoiceGuideCompact(held), coreprofile.RenderVoiceGuideCompact(whole["house"]),
		"the guidance every producer renders")
}

// FoldVoice keeps each held profile's revisions, oldest first, and names the
// operation that removed a profile the log no longer holds.
func TestFoldVoiceKeepsTheRevisionsAndTheRemovals(t *testing.T) {
	p, ws, _ := open(t)
	ctx := t.Context()
	vc := p.Voice()

	require.NoError(t, vc.CreateProfile(ctx, &coreprofile.VoiceProfile{ID: "house", Name: "House", Description: "Plain."}))
	require.NoError(t, vc.CreateProfile(ctx, &coreprofile.VoiceProfile{ID: "promo", Name: "Promo", Description: "Bright."}))
	require.NoError(t, vc.UpdateProfile(ctx, &coreprofile.VoiceProfile{ID: "house", Name: "House", Description: "Plain."}))
	require.NoError(t, vc.UpdateProfile(ctx, &coreprofile.VoiceProfile{ID: "house", Name: "House", Description: "Plain and direct."}))
	require.NoError(t, vc.DeleteProfile(ctx, "promo"))

	fold, err := projector.FoldVoice(ctx, ws, key, time.Time{})
	require.NoError(t, err)
	history := fold.History["house"]
	require.Len(t, history, 2, "a put the store holds word for word is no revision")
	assert.Equal(t, 1, history[0].Profile.Version)
	assert.Equal(t, "Plain.", history[0].Profile.Description)
	assert.Equal(t, 2, history[1].Profile.Version)
	assert.Same(t, fold.Profiles["house"], history[1].Profile)
	assert.NotEmpty(t, history[1].Op)
	assert.NotContains(t, fold.History, "promo")
	assert.NotEmpty(t, fold.Removed["promo"])
}
