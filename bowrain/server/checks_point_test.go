package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
)

// These tests pin how the check endpoints choose what to run and what to read:
// the checker set comes from the point the item sits at, so a project governing
// two products by two voices judges each by the voice that governs it (the
// selection host/check.go makes per file), and the stream, block id, item and
// locale come from the request.

// seedCheckPoint stores a collection bound to a voice profile, an item inside
// it, and one block whose source carries the term under test.
func seedCheckPoint(t *testing.T, cs platstore.ContentStore, projectID, collection, profileID, itemName, source string) {
	t.Helper()
	ctx := t.Context()

	col := &platstore.Collection{
		ProjectID:       projectID,
		Name:            collection,
		Kind:            platstore.CollectionUploaded,
		ItemLabel:       "page",
		Stream:          "main",
		ConnectorConfig: map[string]string{coreprofile.PropertyProfileID: profileID},
	}
	require.NoError(t, cs.CreateCollection(ctx, col))
	require.NoError(t, cs.StoreItem(ctx, projectID, "main", &platstore.Item{
		Name: itemName, Format: "txt", ItemType: "file", CollectionID: col.ID,
	}))

	b := &model.Block{ID: "b-" + collection, Translatable: true}
	b.SetSourceText(source)
	b.SetTargetText("fr", "Le logiciel bon marché est prêt")
	require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, "main", itemName, []*model.Block{b}))
}

// TestChecksAtPoint_GovernanceSelectsTheCheckers proves the checker set is
// chosen where the content sits: the same source text raises a vocabulary
// finding under the voice governing one collection and passes clean under the
// voice governing another.
func TestChecksAtPoint_GovernanceSelectsTheCheckers(t *testing.T) {
	ctx := t.Context()
	srv, cs, _ := newOriginTestServer(t)
	srv.wsStores.termsFactory = func() terms.Store {
		return &testTermStore{terms.NewInMemoryStore()}
	}
	proj := seedOriginProject(t, cs, "two-points")
	seedCheckStream(t, cs, proj.ID, "main")

	srv.VoiceStore = &editorFakeVoiceStore{profiles: map[string]*coreprofile.VoiceProfile{
		"bp-strict": (&coreprofile.VoiceProfile{ID: "bp-strict", Name: "Strict"}).Carry("voice file",
			[]coreprofile.TermRule{{Term: "cheap", Replacement: "affordable"}}),
		"bp-open": {ID: "bp-open", Name: "Open"},
	}}

	const source = "the cheap software is ready"
	seedCheckPoint(t, cs, proj.ID, "strict-docs", "bp-strict", "strict.txt", source)
	seedCheckPoint(t, cs, proj.ID, "open-docs", "bp-open", "open.txt", source)

	strict, err := srv.checksAtPoint(ctx, proj.ID, "main", "strict.txt", originTestWS, "acme", "fr")
	require.NoError(t, err)
	open, err := srv.checksAtPoint(ctx, proj.ID, "main", "open.txt", originTestWS, "acme", "fr")
	require.NoError(t, err)

	require.NotNil(t, strict.Voice)
	require.NotNil(t, open.Voice)
	assert.Equal(t, "bp-strict", strict.Voice.ID, "the voice bound on this item's collection governs it")
	assert.Equal(t, "bp-open", open.Voice.ID)

	block := &model.Block{ID: "b1", Translatable: true}
	block.SetSourceText(source)
	block.SetTargetText("fr", "Le logiciel bon marché est prêt")

	strictIssues, err := runChecksOnBlock(ctx, block, strict)
	require.NoError(t, err)
	openIssues, err := runChecksOnBlock(ctx, block, open)
	require.NoError(t, err)

	assert.True(t, hasIssueContaining(strictIssues, "cheap"),
		"the vocabulary governing this point is part of its checker set: %+v", strictIssues)
	assert.False(t, hasIssueContaining(openIssues, "cheap"),
		"a point whose voice forbids nothing must not inherit another point's rules: %+v", openIssues)
}

// TestChecksAtPoint_UngovernedPointKeepsTheStandardSet: an item in no
// collection, in a workspace with no voice bound, is still checked. Governance
// adds checkers; it is not a precondition for having any.
func TestChecksAtPoint_UngovernedPointKeepsTheStandardSet(t *testing.T) {
	ctx := t.Context()
	srv, cs, _ := newOriginTestServer(t)
	srv.wsStores.termsFactory = func() terms.Store {
		return &testTermStore{terms.NewInMemoryStore()}
	}
	proj := seedOriginProject(t, cs, "ungoverned")
	seedCheckStream(t, cs, proj.ID, "main")
	require.NoError(t, cs.StoreItem(ctx, proj.ID, "main", &platstore.Item{
		Name: "loose.txt", Format: "txt", ItemType: "file",
	}))

	checks, err := srv.checksAtPoint(ctx, proj.ID, "main", "loose.txt", originTestWS, "acme", "fr")
	require.NoError(t, err)
	assert.Nil(t, checks.Voice, "nothing is bound here")
	assert.Equal(t, model.LocaleID("en"), checks.SourceLocale)

	block := model.NewBlock("b1", "Hello world")
	block.SetTargetText("fr", "Bonjour  le monde")
	issues, err := runChecksOnBlock(ctx, block, checks)
	require.NoError(t, err)
	assert.True(t, hasIssueOfType(issues, "double-spaces"),
		"the standard per-locale checks run whatever governs the point")
}

// TestChecksAtPoint_ProtectedTermsJoinTheSet: a project that declares
// do-not-translate terms has them checked in the editor, in the same pass, and
// not only after a batch job has run.
func TestChecksAtPoint_ProtectedTermsJoinTheSet(t *testing.T) {
	ctx := t.Context()
	srv, cs, _ := newOriginTestServer(t)
	srv.wsStores.termsFactory = func() terms.Store {
		return &testTermStore{terms.NewInMemoryStore()}
	}
	proj := seedOriginProject(t, cs, "protected")
	seedCheckStream(t, cs, proj.ID, "main")
	proj.Properties = map[string]string{"dnt_terms": "Kapi"}
	require.NoError(t, cs.UpdateProject(ctx, proj))

	checks, err := srv.checksAtPoint(ctx, proj.ID, "main", "", originTestWS, "acme", "fr")
	require.NoError(t, err)
	require.Equal(t, []string{"Kapi"}, checks.DNT)

	block := model.NewBlock("b1", "Kapi is ready")
	block.SetTargetText("fr", "Le truc est prêt")
	issues, err := runChecksOnBlock(ctx, block, checks)
	require.NoError(t, err)
	assert.True(t, hasIssueContaining(issues, "Kapi"),
		"a protected term dropped from the target is reported: %+v", issues)
}

// TestHandleCheckBlock_HonoursTheRequestedStream: the endpoint read "main"
// whatever stream the request named, so a block on a branch was reported as
// missing while a same-named block on main was checked in its place. The stream
// comes from the request, and the block id and locale from the body the editor
// actually posts.
func TestHandleCheckBlock_HonoursTheRequestedStream(t *testing.T) {
	ctx := t.Context()
	srv, cs, _ := newOriginTestServer(t)
	srv.wsStores.termsFactory = func() terms.Store {
		return &testTermStore{terms.NewInMemoryStore()}
	}
	proj := seedOriginProject(t, cs, "streamed")
	seedCheckStream(t, cs, proj.ID, "v2")
	seedCheckStream(t, cs, proj.ID, "main")
	require.NoError(t, cs.StoreItem(ctx, proj.ID, "v2", &platstore.Item{
		Name: "hello.txt", Format: "txt", ItemType: "file",
	}))
	b := &model.Block{ID: "only-on-v2", Translatable: true}
	b.SetSourceText("Hello world")
	b.SetTargetText("fr", "Bonjour  le monde")
	require.NoError(t, cs.StoreBlocksForItem(ctx, proj.ID, "v2", "hello.txt", []*model.Block{b}))
	// The store mints the id it stores under; ask it what the block is called.
	stored, err := cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: proj.ID, Stream: "v2", ItemName: "hello.txt"})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	blockID := stored[0].Block.ID

	e := echo.New()
	body := `{"block_id":"` + blockID + `","locale":"fr"}`

	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost,
		"/api/v1/acme/"+proj.ID+"/actions/v2/qa-check-block", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	c := originCtx(e, r, rec, proj.ID, [2]string{"ref", "v2"})
	require.NoError(t, srv.HandleCheckBlock(c))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var issues []CheckIssueResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &issues))
	assert.True(t, hasIssueOfType(issues, "double-spaces"),
		"the block on the requested stream is the one checked: %s", rec.Body.String())

	// The same request against main finds nothing to check, rather than
	// silently answering about another stream's block.
	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost,
		"/api/v1/acme/"+proj.ID+"/actions/main/qa-check-block", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	c = originCtx(e, r, rec, proj.ID, [2]string{"ref", "main"})
	require.NoError(t, srv.HandleCheckBlock(c))
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
}

// TestHandleCheckFile_ReadsTheBodyTheEditorPosts: the item and the locale
// arrive in the request body, and the checks run over the named stream.
func TestHandleCheckFile_ReadsTheBodyTheEditorPosts(t *testing.T) {
	ctx := t.Context()
	srv, cs, _ := newOriginTestServer(t)
	srv.wsStores.termsFactory = func() terms.Store {
		return &testTermStore{terms.NewInMemoryStore()}
	}
	proj := seedOriginProject(t, cs, "file-checks")
	seedCheckStream(t, cs, proj.ID, "main")
	require.NoError(t, cs.StoreItem(ctx, proj.ID, "main", &platstore.Item{
		Name: "hello.txt", Format: "txt", ItemType: "file",
	}))
	b := &model.Block{ID: "b1", Translatable: true}
	b.SetSourceText("Hello world")
	b.SetTargetText("fr", "Bonjour  le monde")
	require.NoError(t, cs.StoreBlocksForItem(ctx, proj.ID, "main", "hello.txt", []*model.Block{b}))

	e := echo.New()
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost,
		"/api/v1/acme/"+proj.ID+"/actions/main/qa-check",
		strings.NewReader(`{"item":"hello.txt","locale":"fr"}`))
	r.Header.Set("Content-Type", "application/json")
	c := originCtx(e, r, rec, proj.ID, [2]string{"ref", "main"})
	require.NoError(t, srv.HandleCheckFile(c))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var results []FileCheckResultResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &results))
	require.Len(t, results, 1)
	assert.NotEmpty(t, results[0].BlockID)
	assert.True(t, hasIssueOfType(results[0].Issues, "double-spaces"), rec.Body.String())
}

func hasIssueOfType(issues []CheckIssueResponse, category string) bool {
	for _, i := range issues {
		if i.Type == category {
			return true
		}
	}
	return false
}

func hasIssueContaining(issues []CheckIssueResponse, text string) bool {
	for _, i := range issues {
		if strings.Contains(i.Message, text) || strings.Contains(i.OriginalText, text) {
			return true
		}
	}
	return false
}

// The SQLite fixture has no branching API; seed the stream row a server store
// creates so strict governance resolution can inspect its binding.
func seedCheckStream(t *testing.T, cs *sqlitestore.SQLiteStore, projectID, stream string) {
	t.Helper()
	_, err := cs.DB().ExecContext(t.Context(),
		`INSERT INTO streams (project_id, name, created_at) VALUES (?, ?, '2026-01-01T00:00:00Z')`,
		projectID, stream)
	require.NoError(t, err)
}

func TestChecksAtPointUnavailableContextFails(t *testing.T) {
	for _, unavailable := range []string{"terms", "stream", "voice"} {
		t.Run(unavailable, func(t *testing.T) {
			srv, cs, _ := newOriginTestServer(t)
			proj := seedOriginProject(t, cs, "unavailable")
			if unavailable != "terms" {
				srv.wsStores.termsFactory = func() terms.Store {
					return &testTermStore{terms.NewInMemoryStore()}
				}
			}
			if unavailable != "stream" {
				seedCheckStream(t, cs, proj.ID, "main")
			}
			if unavailable == "voice" {
				proj.Properties = map[string]string{coreprofile.PropertyProfileID: "missing"}
				require.NoError(t, cs.UpdateProject(t.Context(), proj))
			}
			// A named stream that cannot be read fails the resolution; the
			// project's main stream needs no row of its own.
			stream := "main"
			if unavailable == "stream" {
				stream = "feature"
			}
			_, err := srv.checksAtPoint(t.Context(), proj.ID, stream, "", originTestWS, "acme", "fr")
			require.ErrorContains(t, err, "check "+unavailable)
		})
	}
}

// A project's main stream with no row of its own resolves with no stream
// properties, so the checks of a project nobody branched still run.
func TestChecksAtPointResolvesAnImplicitMainStream(t *testing.T) {
	srv, cs, _ := newOriginTestServer(t)
	proj := seedOriginProject(t, cs, "implicit-main")
	srv.wsStores.termsFactory = func() terms.Store { return &testTermStore{terms.NewInMemoryStore()} }
	checks, err := srv.checksAtPoint(t.Context(), proj.ID, "main", "", originTestWS, "acme", "fr")
	require.NoError(t, err)
	assert.Equal(t, model.LocaleID("fr"), checks.TargetLocale)
}

func TestHandleCheckFileUnavailableTermsReturnsServiceError(t *testing.T) {
	srv, cs, _ := newOriginTestServer(t)
	proj := seedOriginProject(t, cs, "terms-unavailable")
	seedCheckStream(t, cs, proj.ID, "main")
	require.NoError(t, cs.StoreItem(t.Context(), proj.ID, "main", &platstore.Item{
		Name: "hello.txt", Format: "txt", ItemType: "file",
	}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/checks", strings.NewReader(`{"item":"hello.txt","locale":"fr"}`))
	req.Header.Set("Content-Type", "application/json")
	c := originCtx(echo.New(), req, rec, proj.ID, [2]string{"ref", "main"})
	err := srv.HandleCheckFile(c)
	require.Error(t, err)
	srv.httpErrorHandler(c, err)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "check terms")
}

func TestRunChecksOnBlockCancellationIsNotCleanContent(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	block := model.NewBlock("b", "Hello world")
	issues, err := runChecksOnBlock(ctx, block, pointChecks{TargetLocale: "fr"})
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, issues)
	assert.True(t, blockFailsChecks(ctx, block, "fr", nil))
}
