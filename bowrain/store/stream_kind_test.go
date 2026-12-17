package store

import (
	"testing"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A stream keeps the kind it was created with (#4487): an overlay reads back
// as one from a get and a list, and a branch stream and main as none.
func TestStreamKind_RoundTrips(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)

	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "main"}))
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "feature/x", Parent: "main"}))
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{
		ProjectID: p.ID, Name: "pr-7", Parent: "main", Kind: platstore.StreamKindOverlay,
	}))

	got, err := s.GetStream(ctx, p.ID, "pr-7")
	require.NoError(t, err)
	assert.True(t, got.IsOverlay())

	branch, err := s.GetStream(ctx, p.ID, "feature/x")
	require.NoError(t, err)
	assert.False(t, branch.IsOverlay())
	assert.Empty(t, branch.Kind)

	// An update leaves the kind as it was: it is no setting.
	got.Description = "pull request 7"
	got.Kind = ""
	require.NoError(t, s.UpdateStream(ctx, got))
	again, err := s.GetStream(ctx, p.ID, "pr-7")
	require.NoError(t, err)
	assert.True(t, again.IsOverlay(), "the kind is set at creation and never changes")
	assert.Equal(t, "pull request 7", again.Description)

	streams, err := s.ListStreams(ctx, p.ID, true)
	require.NoError(t, err)
	kinds := map[string]platstore.StreamKind{}
	for _, st := range streams {
		kinds[st.Name] = st.Kind
	}
	assert.Equal(t, map[string]platstore.StreamKind{
		"main": "", "feature/x": "", "pr-7": platstore.StreamKindOverlay,
	}, kinds)
}

// An overlay keeps the origin its first preview recorded, so a forge finds
// its overlay by the reference its own events carry. A branch stream has no
// origin, whatever its properties hold.
func TestStreamOrigin_RoundTrips(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "main"}))

	origin := venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "neokapi/demo#7"}
	overlay := &platstore.Stream{ProjectID: p.ID, Name: "pr/7", Parent: "main", Kind: platstore.StreamKindOverlay}
	overlay.SetOrigin(origin)
	require.NoError(t, s.CreateStream(ctx, overlay))
	branch := &platstore.Stream{ProjectID: p.ID, Name: "feature/x", Parent: "main"}
	branch.SetOrigin(origin)
	require.NoError(t, s.CreateStream(ctx, branch))

	got, err := s.GetStream(ctx, p.ID, "pr/7")
	require.NoError(t, err)
	assert.Equal(t, origin, got.Origin())
	other, err := s.GetStream(ctx, p.ID, "feature/x")
	require.NoError(t, err)
	assert.Equal(t, venue.OverlayOrigin{}, other.Origin())
}
