package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---------------------------------------------------------------------------
// Pure aggregation helpers (no store; always run)
// ---------------------------------------------------------------------------

func TestRollupTrend(t *testing.T) {
	assert.Equal(t, "flat", rollupTrend(coreprofile.DriftResult{RecentCount: 0, RecentAvg: 0, BaselineAvg: 90}))
	assert.Equal(t, "up", rollupTrend(coreprofile.DriftResult{RecentCount: 5, RecentAvg: 85, BaselineAvg: 80}))
	assert.Equal(t, "down", rollupTrend(coreprofile.DriftResult{RecentCount: 5, RecentAvg: 74, BaselineAvg: 82}))
	assert.Equal(t, "flat", rollupTrend(coreprofile.DriftResult{RecentCount: 5, RecentAvg: 80.4, BaselineAvg: 80}))
}

func TestRollupPaginateProjects(t *testing.T) {
	projects := []*platstore.Project{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	assert.Len(t, paginateProjects(projects, 0, 2), 2)
	assert.Equal(t, "c", paginateProjects(projects, 2, 10)[0].ID)
	assert.Empty(t, paginateProjects(projects, 5, 2))
}

func TestRollupPageParams(t *testing.T) {
	e := echo.New()
	params := func(q string) (int, int) {
		c := e.NewContext(httptest.NewRequest(http.MethodGet, "/?"+q, nil), httptest.NewRecorder())
		return rollupPageParams(c)
	}
	limit, offset := params("")
	assert.Equal(t, defaultRollupLimit, limit)
	assert.Equal(t, 0, offset)

	limit, offset = params("limit=5&offset=10")
	assert.Equal(t, 5, limit)
	assert.Equal(t, 10, offset)

	limit, _ = params("limit=9999")
	assert.Equal(t, maxRollupLimit, limit) // clamped

	limit, offset = params("limit=-3&offset=-3")
	assert.Equal(t, defaultRollupLimit, limit) // invalid ignored
	assert.Equal(t, 0, offset)
}

// A project whose voice is bound and cannot be used, or could not be read just
// now, keeps its row, and the row says which of the two it is.
func TestVoiceRollupEntry_SaysWhyItNamesNoVoice(t *testing.T) {
	held := &editorFakeVoiceStore{profiles: map[string]*coreprofile.VoiceProfile{"bp": {ID: "bp", Name: "Docs"}}}
	for name, tc := range map[string]struct {
		voices coreprofile.Store
		bound  string
		state  string
		named  string
	}{
		"bound":           {held, "bp", "", "Docs"},
		"none is bound":   {held, "", "", ""},
		"it is gone":      {held, "gone", voiceUnusable, ""},
		"it was not read": {failingVoiceStore{err: errors.New("connection reset")}, "bp", voiceUnread, ""},
	} {
		t.Run(name, func(t *testing.T) {
			srv, cs, _ := newOriginTestServer(t)
			srv.VoiceStore = tc.voices
			p := &platstore.Project{ID: "p1", Name: "Harbour", WorkspaceID: originTestWS, Properties: map[string]string{coreprofile.PropertyProfileID: tc.bound}}
			row := srv.voiceRollupEntry(t.Context(), p, originTestWS, cs, nil, nil, coreprofile.DriftConfig{})
			assert.Equal(t, tc.state, row.VoiceState)
			assert.Equal(t, tc.named, row.ProfileName)
			assert.Equal(t, "Harbour", row.ProjectName)
		})
	}
}

// ---------------------------------------------------------------------------
// Handler-level: the recorded states + workspace isolation.
// Container-gated (initTestStores → pgtest, skipped in -short).
// ---------------------------------------------------------------------------

func TestVoiceRollup_AggregatesAndIsolates(t *testing.T) {
	srv := setupVoiceLoopServer(t)
	e := srv.GetEcho()
	ctx := context.Background()

	const wsA = "ws-rollup-a"
	const wsB = "ws-rollup-b"

	mkProject := func(name, ws string) *platstore.Project {
		p := &platstore.Project{Name: name, WorkspaceID: ws, DefaultSourceLanguage: "en-US"}
		require.NoError(t, srv.Services.Project.CreateProject(ctx, p))
		return p
	}
	alpha := mkProject("Alpha", wsA)     // has a state recorded
	mkProject("Bravo", wsA)              // never scored — asserted via the response
	charlie := mkProject("Charlie", wsB) // other workspace — must not leak

	cs := srv.ContentStore.(*bstore.PostgresStore)
	putVoiceDay(t, cs, alpha.ID, 0,
		platstore.VoiceDay{Locale: "de", ProfileID: "vp-1", Texts: 1, Score: 80,
			Lost: map[coreprofile.Dimension]platstore.VoiceLoss{
				coreprofile.DimensionVocabulary: {Points: 30, Penalty: 30, Issues: 2},
				coreprofile.DimensionTone:       {Points: 10, Penalty: 10, Issues: 1},
			}},
		platstore.VoiceDay{Locale: "fr", ProfileID: "vp-1", Texts: 1, Score: 90,
			Lost: map[coreprofile.Dimension]platstore.VoiceLoss{
				coreprofile.DimensionVocabulary: {Points: 10, Penalty: 10, Issues: 1},
			}},
	)
	putVoiceDay(t, cs, charlie.ID, 0, platstore.VoiceDay{Locale: "fr", ProfileID: "vp-1", VoiceTally: scoredTexts(1, 40)}) // wsB: never in a wsA rollup

	call := func(ws, query string) VoiceRollupResponse {
		req := httptest.NewRequest(http.MethodGet, "/?"+query, nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		c.Set("workspace_id", ws)
		setCallerPermissions(c, platauth.PermViewContent)
		require.NoError(t, srv.HandleGetVoiceRollup(c))
		require.Equal(t, http.StatusOK, rec.Code)
		var resp VoiceRollupResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		return resp
	}

	resp := call(wsA, "days=30")
	// Only wsA's projects, ordered by name; Charlie (wsB) is isolated out.
	require.Len(t, resp.Projects, 2)
	assert.Equal(t, 2, resp.Total)
	assert.Equal(t, "Alpha", resp.Projects[0].ProjectName)
	assert.Equal(t, "Bravo", resp.Projects[1].ProjectName)
	for _, p := range resp.Projects {
		assert.NotEqual(t, "Charlie", p.ProjectName)
	}

	// Alpha: overall mean(80,90)=85 over 2 translations, dims in canonical order.
	al := resp.Projects[0]
	require.NotNil(t, al.Overall)
	assert.Equal(t, 85, *al.Overall)
	assert.Equal(t, 2, al.ScoredBlocks)
	require.NotNil(t, al.LastScoredAt)
	require.Len(t, al.Dimensions, 5)
	assert.Equal(t, coreprofile.DimensionTone, al.Dimensions[0].Dimension)
	assert.Equal(t, 95, al.Dimensions[0].Score) // mean(90,100)
	assert.Equal(t, coreprofile.DimensionVocabulary, al.Dimensions[2].Dimension)
	assert.Equal(t, 80, al.Dimensions[2].Score) // mean(70,90)
	assert.Equal(t, 3, al.Dimensions[2].Issues) // 2+1
	assert.Equal(t, "flat", al.Trend)           // single date → no baseline movement

	// Bravo: never scored → null overall, no activity, unknown trend.
	br := resp.Projects[1]
	assert.Nil(t, br.Overall)
	assert.Equal(t, 0, br.ScoredBlocks)
	assert.Nil(t, br.LastScoredAt)
	assert.Empty(t, br.Trend)

	// Pagination: first page of one is Alpha, total still 2.
	page := call(wsA, "limit=1")
	require.Len(t, page.Projects, 1)
	assert.Equal(t, "Alpha", page.Projects[0].ProjectName)
	assert.Equal(t, 2, page.Total)
	assert.Equal(t, 1, page.Limit)

	// wsB sees only Charlie.
	other := call(wsB, "")
	require.Len(t, other.Projects, 1)
	assert.Equal(t, "Charlie", other.Projects[0].ProjectName)
}
