package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPhase4_RollbackBlock proves per-edit undo: PG now records content history
// on target writes, and the rollback handler restores a prior version
// non-destructively (appending a new history entry).
func TestPhase4_RollbackBlock(t *testing.T) {
	s, _ := newTestServer(t)
	cs := s.ContentStore
	ctx := t.Context()
	fr := model.LocaleID("fr")

	require.NoError(t, cs.CreateProject(ctx, &platstore.Project{ID: "p-rb", Name: "RB", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{fr}}))

	blk := model.NewBlock("b-rb", "hello")
	blk.SetTargetText(fr, "bonjour-v1")
	bid := storeItemBlock(t, cs, "p-rb", "en.json", blk)
	writeTargetText(t, cs, "p-rb", bid, "fr", "bonjour-v2")

	hist, err := cs.GetBlockHistory(ctx, "p-rb", "main", bid, "fr", 10)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(hist), 2, "two edits should produce >=2 history entries")

	var v1seq int64
	for _, h := range hist {
		if h.Text == "bonjour-v1" {
			v1seq = h.Seq
		}
	}
	require.NotZero(t, v1seq, "v1 history entry should exist")

	// Roll back to v1 via the handler.
	e := s.GetEcho()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(fmt.Sprintf(`{"locale":"fr","to_seq":%d}`, v1seq)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	setCallerPermissions(c, platauth.PermAll)
	c.SetPathValues(echo.PathValues{{Name: "id", Value: "p-rb"}, {Name: "ref", Value: "main"}, {Name: "bid", Value: bid}})
	require.NoError(t, s.HandleRollbackBlock(c))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// The target is restored to v1.
	sb, err := cs.GetBlock(ctx, "p-rb", "main", bid)
	require.NoError(t, err)
	assert.Equal(t, "bonjour-v1", sb.TargetText(fr))

	// The rollback is itself recorded (a new history entry), labelled as one.
	hist2, err := cs.GetBlockHistory(ctx, "p-rb", "main", bid, "fr", 10)
	require.NoError(t, err)
	assert.Greater(t, len(hist2), len(hist), "rollback should append a new history entry")
	assert.Equal(t, fmt.Sprintf("rollback:%d", v1seq), hist2[0].EditReason)
}

// TestPhase4T1_HistoryAttribution proves block_history records who edited (actor
// + role) and the correlation id, populated end to end through the router and
// the stream's changes route, and that the id is the record the result names.
func TestPhase4T1_HistoryAttribution(t *testing.T) {
	s, ownerToken := newTestServer(t)
	cs := s.ContentStore
	ctx := t.Context()
	require.NoError(t, cs.CreateProject(ctx, &platstore.Project{ID: "p-attr", Name: "Attr", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"fr"}, WorkspaceID: "test-ws"}))
	bid := storeItemBlock(t, cs, "p-attr", "en.json", model.NewBlock("b-attr", "hello"))

	code, res := postChanges(t, s, ownerToken, "p-attr", setText(at("en.json", bid, "fr"), model.AbsentRevision, "bonjour"))
	require.Equal(t, http.StatusOK, code, "%+v", res)
	require.NotNil(t, res.Record)

	hist, err := cs.GetBlockHistory(ctx, "p-attr", "main", bid, "fr", 10)
	require.NoError(t, err)
	require.NotEmpty(t, hist)
	assert.Equal(t, "test-user", hist[0].Author, "history should attribute the editing user")
	assert.Equal(t, "owner", hist[0].ActorRole, "history should record the actor's workspace role")
	assert.Equal(t, *res.Record, hist[0].CorrelationID, "history carries the correlation id the record is named by")

	req := httptest.NewRequest(http.MethodGet, "/api/v1/test/p-attr/blocks/main/"+bid+"/history?locale=fr", nil)
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	rec := httptest.NewRecorder()
	s.GetEcho().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var shown []namedHistoryEntry
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &shown))
	require.NotEmpty(t, shown)
	assert.Equal(t, "bonjour", shown[0].Text)
	assert.Equal(t, "Test", shown[0].AuthorName, "a reader sees the member's name beside the id")
}

// TestPhase4_RollbackRequiresPermission proves the rollback endpoint is gated by
// PermRollbackChanges (which only project-admins have by default).
func TestPhase4_RollbackRequiresPermission(t *testing.T) {
	s, _ := newTestServer(t)
	e := s.GetEcho()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"locale":"fr","to_seq":1}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	// A translator-level permission set (no rollback permission).
	setCallerPermissions(c, platauth.PermViewContent|platauth.PermTranslate)
	c.SetPathValues(echo.PathValues{{Name: "id", Value: "p-rb"}, {Name: "ref", Value: "main"}, {Name: "bid", Value: "b-rb"}})
	require.Error(t, s.HandleRollbackBlock(c))
	assert.Equal(t, http.StatusForbidden, rec.Code)
}
