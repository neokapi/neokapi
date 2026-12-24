package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProfilePointSlug(t *testing.T) {
	tests := []struct {
		name   string
		coords map[string]string
		want   string
	}{
		{"no coordinates is the default point", nil, "default"},
		{"an empty map is the default point", map[string]string{}, "default"},
		{"one axis", map[string]string{"product": "bowrain"}, "product~bowrain"},
		{
			"axes sort alphabetically, not in authored order",
			map[string]string{"product": "bowrain", "channel": "docs"},
			"channel~docs.product~bowrain",
		},
		{
			"a hyphen in a value cannot collide with an axis name",
			map[string]string{"a": "b-c"},
			"a~b-c",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, profilePointSlug(tt.coords))
		})
	}
}

// The point's name joins its coordinate values in axis order, so a point on the
// product axis alone reads as the profile key a recipe declares it under.
func TestProfilePointName(t *testing.T) {
	assert.Empty(t, profilePointName(nil))
	assert.Equal(t, "bowrain", profilePointName(map[string]string{"product": "bowrain"}))
	assert.Equal(t, "de-bowrain", profilePointName(map[string]string{"product": "bowrain", "market": "de"}))
	assert.Equal(t, "de-bowrain", profilePointName(map[string]string{"market": "de", "product": "bowrain"}))
}

func TestProfilePointsGroupsCollectionsByPoint(t *testing.T) {
	points := newProfilePoints()
	project := &store.Project{ID: "p1", Name: "Web"}

	points.add(project, &store.Collection{
		ID: "c1", Name: "marketing", ItemLabel: "page", Owner: "recipe",
		Context: map[string]string{"product": "bowrain", "channel": "app"},
		ConnectorConfig: map[string]string{
			coreprofile.PropertyProfileID: "v-app",
			coreprofile.PropertyChannel:   "app",
		},
	})
	points.add(project, &store.Collection{
		ID: "c2", Name: "help", ItemLabel: "article",
		Context:         map[string]string{"product": "bowrain", "channel": "app"},
		ConnectorConfig: map[string]string{coreprofile.PropertyProfileID: "v-app"},
	})
	points.add(project, &store.Collection{ID: "c3", Name: "uploads", ItemLabel: "item"})

	voices := map[string]*ContextProfileVoice{"v-app": {ID: "v-app", Name: "App voice", Version: 2}}
	profiles := points.profiles(voices)

	require.Len(t, profiles, 2, "two collections at one point are one profile, plus the default")
	assert.True(t, profiles[0].IsDefault, "the default profile sorts first")
	assert.Equal(t, "Brand", profiles[0].Label)
	assert.Len(t, profiles[0].Collections, 1)
	assert.True(t, profiles[0].Declared, "a collection with no coordinates declares the default point")

	point := profiles[1]
	assert.Equal(t, "channel~app.product~bowrain", point.Slug)
	assert.Equal(t, "app-bowrain", point.Name)
	assert.Equal(t, "app", point.Channel)
	assert.Len(t, point.Collections, 2)
	require.NotNil(t, point.Voice)
	assert.Equal(t, "App voice", point.Voice.Name)
	assert.Equal(t, 2, point.Voice.Version)
	assert.Equal(t, []string{"channel", "product"}, points.axes())

	// Owner is normalized, so a row that never carried one reads "workspace"
	// rather than empty.
	assert.Equal(t, "recipe", point.Collections[1].Owner, "marketing sorts after help")
	assert.Equal(t, "workspace", point.Collections[0].Owner)
}

// A workspace that has never been pushed to still has its own point.
func TestProfilePointsAlwaysHasTheDefault(t *testing.T) {
	profiles := newProfilePoints().profiles(nil)
	require.Len(t, profiles, 1)
	assert.Equal(t, "default", profiles[0].Slug)
	assert.True(t, profiles[0].IsDefault)
	assert.False(t, profiles[0].Declared, "nothing has been pushed")
	assert.Empty(t, profiles[0].Collections)
}

func TestUnboundVoiceProfiles(t *testing.T) {
	voices := map[string]*ContextProfileVoice{
		"v1": {ID: "v1", Name: "Support voice"},
		"v2": {ID: "v2", Name: "Core voice"},
	}
	out := unboundVoiceProfiles(voices, map[string]bool{"v2": true})

	require.Len(t, out, 1, "a bound voice is reported on its point, not here")
	assert.Equal(t, "voice~v1", out[0].Slug)
	assert.Equal(t, "Support voice", out[0].Label)
	assert.False(t, out[0].Declared)
	assert.Empty(t, out[0].Coordinates)
}

// Check standing is scoped by the voice the score resolved through, so a
// profile bound to no voice, and a voice nothing has checked, both report none.
func TestAttachCheckStanding(t *testing.T) {
	srv := setupVoiceLoopServer(t)
	ctx := t.Context()

	project := &store.Project{
		ID: "proj-standing", Name: "Web", WorkspaceID: "test-ws",
		DefaultSourceLanguage: "en",
	}
	require.NoError(t, srv.ContentStore.CreateProject(ctx, project))
	quiet := &store.Project{ID: "proj-quiet", Name: "Forum", WorkspaceID: "test-ws", DefaultSourceLanguage: "en"}
	require.NoError(t, srv.ContentStore.CreateProject(ctx, quiet))
	// A project in another workspace is not this workspace's standing.
	other := &store.Project{
		ID: "proj-elsewhere", Name: "Other", WorkspaceID: "other-ws",
		DefaultSourceLanguage: "en",
	}
	require.NoError(t, srv.ContentStore.CreateProject(ctx, other))

	cs := srv.ContentStore.(*bstore.PostgresStore)
	putVoiceDay(t, cs, project.ID, 1, store.VoiceDay{Locale: "fr", ProfileID: "v-app", VoiceTally: scoredTexts(9, 20)})
	putVoiceDay(t, cs, project.ID, 0,
		store.VoiceDay{Locale: "de", ProfileID: "v-app", VoiceTally: store.VoiceTally{Texts: 1, Score: 80,
			Lost: map[coreprofile.Dimension]store.VoiceLoss{coreprofile.DimensionTone: {Points: 20, Penalty: 20, Issues: 1}}}},
		store.VoiceDay{Locale: "fr", ProfileID: "v-app", VoiceTally: scoredTexts(1, 90)},
	)
	// The states of a project nobody has changed for a while still stand.
	putVoiceDay(t, cs, quiet.ID, 60, store.VoiceDay{Locale: "fr", ProfileID: "v-quiet", VoiceTally: scoredTexts(3, 70)})
	putVoiceDay(t, cs, other.ID, 0, store.VoiceDay{Locale: "fr", ProfileID: "v-app", VoiceTally: scoredTexts(1, 10)})

	profiles := []ContextProfile{
		{Slug: "default", Voice: &ContextProfileVoice{ID: "v-app"}},
		{Slug: "channel~print", Voice: &ContextProfileVoice{ID: "v-print"}},
		{Slug: "channel~docs"},
		{Slug: "channel~forum", Voice: &ContextProfileVoice{ID: "v-quiet"}},
	}
	all, err := srv.Services.Project.ListWorkspaceProjects(ctx, "test-ws")
	require.NoError(t, err)
	srv.attachCheckStanding(ctx, all, "test-ws", profiles)

	require.NotNil(t, profiles[0].Checks)
	assert.Equal(t, 85, profiles[0].Checks.Score)
	assert.Equal(t, 2, profiles[0].Checks.ScoredBlocks)
	assert.Equal(t, 1, profiles[0].Checks.Findings)
	require.NotNil(t, profiles[0].Checks.LastCheckedAt)
	assert.WithinDuration(t, time.Now(), *profiles[0].Checks.LastCheckedAt, time.Minute)

	assert.Nil(t, profiles[1].Checks, "a voice nothing has checked has no standing")
	assert.Nil(t, profiles[2].Checks, "a point with no voice resolves no check")
	require.NotNil(t, profiles[3].Checks)
	assert.Equal(t, 70, profiles[3].Checks.Score)
	assert.WithinDuration(t, time.Now().AddDate(0, 0, -60), *profiles[3].Checks.LastCheckedAt, 24*time.Hour)
}

// The endpoint is a read over the real stores, so it runs against the
// container-backed database like the rest of the package (skipped in -short).
func TestListContextProfilesEndpoint(t *testing.T) {
	srv, token := newTestServer(t)
	e := srv.GetEcho()
	ctx := t.Context()

	project := &store.Project{
		ID: "proj-profiles", Name: "Web", WorkspaceID: "test-ws",
		DefaultSourceLanguage: "en",
	}
	require.NoError(t, srv.ContentStore.CreateProject(ctx, project))
	require.NoError(t, srv.ContentStore.CreateCollection(ctx, &store.Collection{
		ID: "col-docs", ProjectID: project.ID, Name: "docs", Stream: "main",
		Context: map[string]string{"product": "bowrain", "channel": "docs"},
		Owner:   "recipe",
	}))
	require.NoError(t, srv.ContentStore.CreateCollection(ctx, &store.Collection{
		ID: "col-uploads", ProjectID: project.ID, Name: "uploads", Stream: "main",
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/test/profiles", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var resp ContextProfilesResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))

	assert.Equal(t, []string{"channel", "product"}, resp.Axes)
	assert.Equal(t, "workspace", resp.ScanScope, "a scan carries no coordinates")
	require.Len(t, resp.Profiles, 2)
	assert.True(t, resp.Profiles[0].IsDefault)
	assert.Equal(t, "docs-bowrain", resp.Profiles[1].Name)
	assert.Equal(t, map[string]string{"product": "bowrain", "channel": "docs"}, resp.Profiles[1].Coordinates)
}
