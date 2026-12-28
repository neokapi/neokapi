package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/host/screens/screentypes"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/bowrain/testutil/sqlitetest"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
)

// overviewParityDir is the fixture the desktop's TestOverviewReaderParity writes: the
// sample samples/audience-context as the desktop reads it, and the Overview and
// the Reader it draws.
var overviewParityDir = filepath.Join("..", "..", "host", "screens", "testdata", "overview-parity")

// overviewParityPushed is pushed.json.
type overviewParityPushed struct {
	SourceLanguage string `json:"source_language"`
	Collections    []struct {
		Name        string                    `json:"name"`
		Coordinates map[string]string         `json:"coordinates"`
		Voice       *coreprofile.VoiceProfile `json:"voice"`
		CarriedFrom string                    `json:"carried_from"`
		Carried     []coreprofile.TermRule    `json:"carried"`
	} `json:"collections"`
	Items []struct {
		Name       string `json:"name"`
		Format     string `json:"format"`
		Collection string `json:"collection"`
		Blocks     []struct {
			ID           string      `json:"id"`
			Translatable bool        `json:"translatable"`
			Runs         []model.Run `json:"runs"`
		} `json:"blocks"`
	} `json:"items"`
	Concepts []termtypes.Concept `json:"concepts"`
}

// readGolden decodes one of the fixture's files into out.
func readGolden(t *testing.T, name string, out any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(overviewParityDir, name))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, out))
}

// overviewReaderSQLiteServer serves the Overview, Reader and context object routes over
// a SQLite content store, signed in as caller, with the voices and terms the
// parity project binds.
func overviewReaderSQLiteServer(t *testing.T, caller *decideCaller) (*Server, *echo.Echo, *sqlitestore.SQLiteStore) {
	t.Helper()
	cs, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "content.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	srv := &Server{ContentStore: cs, wsStores: newWorkspaceStores()}
	srv.wsStores.termsFactory = func() terms.Store { return &testTermStore{terms.NewInMemoryStore()} }
	e := echo.New()
	g := e.Group("/api/v1/:ws", func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			c.Set("user_id", caller.userID)
			c.Set("workspace_id", "ws")
			setCallerPermissions(c, caller.perms)
			setCallerReach(c, caller.reach)
			return next(c)
		}
	})
	srv.registerContextObjectRoutes(g)
	srv.registerOverviewReaderRoutes(g)
	return srv, e, cs
}

// seedOverviewParity stores the parity project as a push leaves it: each
// collection bound to the voice at its point, each file's blocks, and the
// workspace's terms.
func seedOverviewParity(t *testing.T, srv *Server, e *echo.Echo, cs platstore.ContentStore, caller *decideCaller) string {
	t.Helper()
	ctx := t.Context()
	var pushed overviewParityPushed
	readGolden(t, "pushed.json", &pushed)

	p := &platstore.Project{
		Name: "audience-context", DefaultSourceLanguage: model.LocaleID(pushed.SourceLanguage),
		WorkspaceID: "ws", Properties: map[string]string{},
	}
	require.NoError(t, cs.CreateProject(ctx, p))

	voices := &editorFakeVoiceStore{profiles: map[string]*coreprofile.VoiceProfile{}}
	srv.VoiceStore = voices
	collectionIDs := map[string]string{}
	for _, c := range pushed.Collections {
		profile := *c.Voice
		profile.ID = "voice-" + c.Name
		voices.profiles[profile.ID] = (&profile).Carry(c.CarriedFrom, c.Carried)
		col := &platstore.Collection{
			ProjectID: p.ID, Name: c.Name, Kind: platstore.CollectionUploaded, ItemLabel: "file",
			Stream: "main", Owner: "recipe", Context: c.Coordinates,
			ConnectorConfig: map[string]string{coreprofile.PropertyProfileID: profile.ID},
		}
		require.NoError(t, cs.CreateCollection(ctx, col))
		collectionIDs[c.Name] = col.ID
	}
	for _, it := range pushed.Items {
		require.NoError(t, cs.StoreItem(ctx, p.ID, "main", &platstore.Item{
			Name: it.Name, Format: it.Format, ItemType: "file", CollectionID: collectionIDs[it.Collection],
		}))
		var blocks []*model.Block
		var order []string
		for _, b := range it.Blocks {
			block := &model.Block{ID: b.ID, Translatable: b.Translatable}
			block.SetSourceRuns(b.Runs)
			blocks = append(blocks, block)
			order = append(order, b.ID)
		}
		require.NoError(t, cs.StoreBlocksForItem(ctx, p.ID, "main", it.Name, blocks))
		// A push records the file's order beside its blocks.
		require.NoError(t, cs.SetBlockOrder(ctx, p.ID, "main", it.Name, order))
	}

	tb, err := srv.wsStores.getTerms(ctx, "ws")
	require.NoError(t, err)
	for _, c := range pushed.Concepts {
		require.NoError(t, tb.AddConcept(ctx, c))
	}

	// The ledger, pushed as the desktop shares it: a kept term rule the terms
	// store also holds, and a kept note. asgeir, who recorded them, pushes
	// them, so the Reader names him as the desktop does.
	segment, err := os.ReadFile(filepath.Join(overviewParityDir, "log.jsonl"))
	require.NoError(t, err)
	ops, err := workspace.DecodeSegment(segment, overviewParityKey)
	require.NoError(t, err)
	r := &routeRemote{h: e, base: "/api/v1/ws/" + p.ID + "/context/objects"}
	perms, user := caller.perms, caller.userID
	caller.perms |= contextObjectWritePermission
	caller.userID = "asgeir"
	require.NoError(t, r.Put(ctx, workspace.Object{Name: workspace.SegmentName("desktop", ops[0].ID), Data: segment}))
	caller.perms, caller.userID = perms, user
	// The checkout's governed keeps wait until another member approves them.
	approveWaiting(t, srv, p.ID)
	return p.ID
}

// overviewParityKey is the fixture project's key, as the desktop's test writes it
// into the sample's recipe.
const overviewParityKey workspace.ProjectKey = "prj_mapparityaaaaaaaaaaa"

// overviewReaderGet requests one route of the project and decodes its JSON into
// out, returning the status.
func overviewReaderGet(t *testing.T, e *echo.Echo, method, pid, route string, body, out any) int {
	t.Helper()
	return decideRoute(t, e, method, pid, route, body, out)
}

// TestOverviewReaderParity holds the server's Overview and Reader to the desktop's for
// the same project. The same blocks under the same voice and terms answer
// with the same JSON. Left out are the fields the server cannot know: paths
// on disk, the workspace key of a project no push has bound, and when the
// files were read and checked. The desktop's note about the profile a file
// sits under is left out too; the context answer writes it, and the server
// does not.
func TestOverviewReaderParity(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: platauth.PermViewContent}
	srv, e, cs := overviewReaderSQLiteServer(t, caller)
	pid := seedOverviewParity(t, srv, e, cs, caller)

	// Before a project-wide check, the Overview counts no findings. A tally left
	// by an item the stream no longer lists is not counted.
	require.NoError(t, cs.PutItemCheckTally(t.Context(), platstore.ItemCheckTally{ProjectID: pid, ItemID: "deleted-item", Findings: 9}))
	var before screentypes.OverviewSummaryDTO
	require.Equal(t, http.StatusOK, overviewReaderGet(t, e, http.MethodGet, pid, "/map/main", nil, &before))
	assert.Nil(t, before.Findings, "a project not checked yet counts no findings")
	assert.Empty(t, before.CheckedAt)

	res, err := jobs.ProjectCheck{
		Binding: srv.checkBinding("ws"), Tallies: cs, ProjectID: pid, Stream: "main",
	}.Run(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 4, res.Items)
	left, err := cs.ListItemCheckTallies(t.Context(), pid, "main")
	require.NoError(t, err)
	assert.Len(t, left, 4, "the check removes the tally of the item no longer listed")

	var got screentypes.OverviewSummaryDTO
	require.Equal(t, http.StatusOK, overviewReaderGet(t, e, http.MethodGet, pid, "/map/main", nil, &got))
	assert.NotEmpty(t, got.CheckedAt, "the Overview reports when the check ran")
	for _, row := range got.FileRows {
		assert.Equal(t, row.Relative, row.Path, "the server knows a file by its item name")
	}
	var wantMap screentypes.OverviewSummaryDTO
	readGolden(t, "overview-summary.json", &wantMap)
	gotMap := got
	gotMap.ProjectKey, gotMap.ReadAt, gotMap.CheckedAt = "", "", ""
	gotMap.FileRows = make([]screentypes.OverviewFileDTO, len(got.FileRows))
	for i, r := range got.FileRows {
		r.Path = ""
		gotMap.FileRows[i] = r
	}
	assertSameJSON(t, wantMap, gotMap, "the Overview")

	var reader screentypes.ReaderFileDTO
	require.Equal(t, http.StatusOK, overviewReaderGet(t, e, http.MethodGet, pid,
		"/reader/main?item="+url.QueryEscape("site/locales/en/child.json"), nil, &reader))
	var wantReader screentypes.ReaderFileDTO
	readGolden(t, "reader-file.json", &wantReader)
	assert.Empty(t, reader.Abs)
	assert.Empty(t, reader.Refused, "the Reader writes nothing")
	// The desktop holds the file and can write a fix. The server receives this
	// file from a checkout, so its answer knows of the fix and offers none.
	for _, b := range wantReader.Blocks {
		for i, f := range b.Findings {
			assert.Equal(t, f.Fixable, len(f.Fix) > 0, f.Label)
			b.Findings[i].Fix = nil
		}
	}
	assertSameJSON(t, wantReader, reader, "the Reader")

	// The Overview's tally for the file is the Reader's count.
	for _, row := range got.FileRows {
		if row.Relative == reader.Path {
			assert.Equal(t, reader.Findings, row.Findings)
		}
	}
}

// assertSameJSON compares two values as the JSON they encode to.
func assertSameJSON(t *testing.T, want, got any, what string) {
	t.Helper()
	w, err := json.MarshalIndent(want, "", "  ")
	require.NoError(t, err)
	g, err := json.MarshalIndent(got, "", "  ")
	require.NoError(t, err)
	assert.Equal(t, string(w), string(g), "%s differs from the desktop's", what)
}

// TestReader_RulesOfOneLanguage: a rule about a word of another language says
// nothing to somebody who reads the text.
func TestReader_RulesOfOneLanguage(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: platauth.PermViewContent}
	srv, e, cs := overviewReaderSQLiteServer(t, caller)
	pid := seedOverviewParity(t, srv, e, cs, caller)
	tb, err := srv.wsStores.getTerms(t.Context(), "ws")
	require.NoError(t, err)
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: "account", Terms: []termtypes.Term{
		{Text: "profil", Locale: "fr", Status: model.TermPreferred},
		{Text: "compte", Locale: "fr", Status: model.TermForbidden},
	}}))
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: "cloud", Terms: []termtypes.Term{
		{Text: "cloud platform", Locale: "en", Status: model.TermPreferred},
		{Text: "plateforme cloud", Locale: "fr-CA", Status: model.TermPreferred},
		{Text: "nuagique", Locale: "fr-CA", Status: model.TermForbidden},
	}}))
	rules := func(language string) string {
		t.Helper()
		var got screentypes.ReaderFileDTO
		require.Equal(t, http.StatusOK, overviewReaderGet(t, e, http.MethodGet, pid,
			"/reader/main?item="+url.QueryEscape("site/locales/en/child.json")+language, nil, &got))
		var said []string
		for _, r := range got.Rules {
			said = append(said, r.Rule)
		}
		assert.Len(t, got.Rules, got.RulesTotal)
		return strings.Join(said, "\n")
	}
	assert.Contains(t, rules(""), "cloud platform")
	assert.NotContains(t, rules(""), "nuagique")
	assert.Contains(t, rules("&language=fr_CA"), "plateforme cloud, not nuagique")
	assert.Contains(t, rules("&language=fr_CA"), "profil, not compte", "a term for the broader language")
	assert.NotContains(t, rules("&language=fr"), "nuagique", "a term for one region")
	assert.NotContains(t, rules("&language=fr_CA"), "cloud platform")
}

// TestReader_UnknownItemAndMissingItem: the Reader names one item, and an
// item the stream does not hold is not found.
func TestReader_UnknownItemAndMissingItem(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: platauth.PermViewContent}
	srv, e, cs := overviewReaderSQLiteServer(t, caller)
	pid := seedOverviewParity(t, srv, e, cs, caller)
	var errBody ErrorResponse
	assert.Equal(t, http.StatusBadRequest, overviewReaderGet(t, e, http.MethodGet, pid, "/reader/main", nil, &errBody))
	assert.Equal(t, http.StatusNotFound, overviewReaderGet(t, e, http.MethodGet, pid, "/reader/main?item=nothing.json", nil, &errBody))
	assert.Equal(t, http.StatusNotFound, overviewReaderGet(t, e, http.MethodGet, "no-such-project", "/map/main", nil, &errBody))

	// The Reader offers a fix where the stream takes an edit of the source, so
	// it waits until it can be read who owns the source.
	child := "/reader/main?item=" + url.QueryEscape("site/locales/en/child.json")
	srv.ConnectorConfigStore = closedConnectors(t)
	assert.Equal(t, http.StatusServiceUnavailable, overviewReaderGet(t, e, http.MethodGet, pid, child, nil, &errBody))
	assert.Equal(t, codeOwnerLookupFailed, errBody.Error)
	srv.ConnectorConfigStore = nil
	assert.Equal(t, http.StatusOK, overviewReaderGet(t, e, http.MethodGet, pid, child, nil, nil))

	caller.perms = 0
	assert.Equal(t, http.StatusForbidden, overviewReaderGet(t, e, http.MethodGet, pid, "/map/main", nil, &errBody))
	assert.Equal(t, http.StatusForbidden, overviewReaderGet(t, e, http.MethodGet, pid, "/reader/main?item=x", nil, &errBody))
}

// TestReader_ATextWithoutAVoiceIsHeldToTheTerms: the document view holds a text to
// the terms when no voice is bound, and says that nothing was checked only when
// there are no terms either.
func TestReader_ATextWithoutAVoiceIsHeldToTheTerms(t *testing.T) {
	ctx := t.Context()
	caller := &decideCaller{userID: "member-a", perms: platauth.PermViewContent}
	srv, e, cs := overviewReaderSQLiteServer(t, caller)
	p := &platstore.Project{Name: "Plain", DefaultSourceLanguage: "en", WorkspaceID: "ws", Properties: map[string]string{}}
	require.NoError(t, cs.CreateProject(ctx, p))
	require.NoError(t, cs.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: "a.md", Format: "markdown", ItemType: "file"}))
	require.NoError(t, cs.StoreBlocksForItem(ctx, p.ID, "main", "a.md", []*model.Block{model.NewBlock("a-1", "The cheap plan.")}))
	read := func() screentypes.ReaderFileDTO {
		t.Helper()
		var got screentypes.ReaderFileDTO
		require.Equal(t, http.StatusOK, overviewReaderGet(t, e, http.MethodGet, p.ID, "/reader/main?item=a.md", nil, &got))
		return got
	}
	assert.Equal(t, "did_not_run", read().Verdict)

	tb, err := srv.wsStores.getTerms(ctx, "ws")
	require.NoError(t, err)
	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{ID: "c-word", Terms: []termtypes.Term{
		{Text: "pricey", Locale: "en", Status: model.TermForbidden},
	}}))
	assert.Equal(t, "passed", read().Verdict)

	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{ID: "c-cheap", Terms: []termtypes.Term{
		{Text: "affordable", Locale: "en", Status: model.TermPreferred},
		{Text: "cheap", Locale: "en", Status: model.TermForbidden},
	}}))
	got := read()
	assert.Equal(t, "failed", got.Verdict)
	assert.Equal(t, 1, got.Findings)

	p.Properties[coreprofile.PropertyProfileID] = "gone"
	require.NoError(t, cs.UpdateProject(ctx, p))
	srv.VoiceStore = &editorFakeVoiceStore{profiles: map[string]*coreprofile.VoiceProfile{}}
	got = read()
	assert.Equal(t, "failed", got.Verdict)
	assert.Equal(t, 2, got.Findings, "the voice that cannot be used, and the term")
}

// TestCheckOfAnItem_SendsTheSameStatementsForAnyNumberOfTexts: what the document
// page and the editor's check of a document cost the database does not grow
// with the texts of the document. The terms are kept in PostgreSQL here as a
// server keeps them, because they are matched in each text. A term that changes
// holds from the next read.
func TestCheckOfAnItem_SendsTheSameStatementsForAnyNumberOfTexts(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	cs := s.ContentStore.(*bstore.PostgresStore)
	db := cs.DB()
	s.wsStores.pgDB = db
	tb, err := s.wsStores.getTerms(t.Context(), "rc")
	require.NoError(t, err)
	forbid := func(word string) {
		t.Helper()
		require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: "c-" + word, Terms: []termtypes.Term{
			{Text: word, Locale: "en", Status: model.TermForbidden},
		}}))
	}
	forbid("line")

	ask := func(t *testing.T, handle echo.HandlerFunc, projID, target, body string) *httptest.ResponseRecorder {
		t.Helper()
		method := http.MethodGet
		if body != "" {
			method = http.MethodPost
		}
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(r, rec)
		c.SetPathValues(echo.PathValues{{Name: "ws", Value: "rc"}, {Name: "id", Value: projID}, {Name: "ref", Value: "main"}})
		c.Set("workspace_id", wsID)
		c.Set("user_id", "member-a")
		setCallerPermissions(c, platauth.PermViewContent)
		require.NoError(t, handle(c))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return rec
	}
	project := func(t *testing.T, texts int) string {
		t.Helper()
		projID, _ := seedReadItem(t, cs, texts)
		_, err := db.ExecContext(t.Context(), `UPDATE projects SET workspace_id = $1 WHERE id = $2`, wsID, projID)
		require.NoError(t, err)
		return projID
	}
	checks := map[string]func(t *testing.T, projID string) (findings int){
		"the document page": func(t *testing.T, projID string) int {
			return decodeJSON[screentypes.ReaderFileDTO](t, ask(t, s.HandleReaderFile, projID, "/?item=greetings.txt", "")).Findings
		},
		"the editor": func(t *testing.T, projID string) (findings int) {
			for _, r := range decodeJSON[[]FileCheckResultResponse](t, ask(t, s.HandleCheckFile, projID, "/", `{"item":"greetings.txt","locale":"en"}`)) {
				findings += len(r.Issues)
			}
			return findings
		},
	}
	for name, check := range checks {
		t.Run(name, func(t *testing.T) {
			statements := func(texts int) int {
				projID := project(t, texts)
				var findings int
				sent := pgtest.Queries(t, db, func() { findings = check(t, projID) })
				assert.Equal(t, texts, findings, "the forbidden word is found in every text")
				return len(sent)
			}
			assert.Equal(t, statements(2), statements(60), "statements for 2 texts and for 60")
		})
	}

	projID := project(t, 10)
	for name, check := range checks {
		assert.Equal(t, 10, check(t, projID), name)
	}
	forbid("4")
	for name, check := range checks {
		assert.Equal(t, 11, check(t, projID), "%s: a word forbidden since the last read", name)
	}
}

// TestChecksAtSourceLocale: checking an item at the project's source
// language runs the source-side checks alone. The block has no translation
// in that language, and no check reports an empty one; the voice's finding
// on the source stands.
func TestChecksAtSourceLocale(t *testing.T) {
	ctx := t.Context()
	srv, cs, _ := newOriginTestServer(t)
	srv.wsStores.termsFactory = func() terms.Store { return &testTermStore{terms.NewInMemoryStore()} }
	proj := seedOriginProject(t, cs, "source-locale")
	seedCheckStream(t, cs, proj.ID, "main")
	srv.VoiceStore = &editorFakeVoiceStore{profiles: map[string]*coreprofile.VoiceProfile{
		"bp-strict": (&coreprofile.VoiceProfile{ID: "bp-strict", Name: "Strict"}).Carry("voice file",
			[]coreprofile.TermRule{{Term: "cheap", Replacement: "affordable"}}),
	}}
	seedCheckPoint(t, cs, proj.ID, "docs", "bp-strict", "docs.txt", "the cheap software is ready")

	checks, err := srv.checksAtPoint(ctx, proj.ID, "main", "docs.txt", originTestWS, "acme", proj.DefaultSourceLanguage)
	require.NoError(t, err)
	assert.True(t, checks.OfSource())
	stored, err := cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: proj.ID, Stream: "main", ItemName: "docs.txt"})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	sb := stored[0]
	issues, err := runChecksOnBlock(ctx, sb.Block, checks)
	require.NoError(t, err)
	require.Len(t, issues, 1, "the word rule's finding, and no empty translation")
	assert.Equal(t, "cheap", issues[0].OriginalText)

	// At a target language the standard checks run as before.
	fr, err := srv.checksAtPoint(ctx, proj.ID, "main", "docs.txt", originTestWS, "acme", "fr")
	require.NoError(t, err)
	assert.False(t, fr.OfSource())
	untranslated := model.NewBlock("untranslated", "Some text to translate.")
	standard, err := jobs.StandardFindings(ctx, untranslated, fr)
	require.NoError(t, err)
	require.Len(t, standard, 1, "a block with no French translation is reported at French")
	assert.Equal(t, "empty-target", standard[0].Category)
	none, err := jobs.StandardFindings(ctx, untranslated, checks)
	require.NoError(t, err)
	assert.Empty(t, none, "and not at the source language")
}

// TestCheckProject_WithoutJobSystem: a server with no job queue says so.
func TestCheckProject_WithoutJobSystem(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: platauth.PermViewContent | platauth.PermReview}
	srv, e, cs := overviewReaderSQLiteServer(t, caller)
	pid := seedOverviewParity(t, srv, e, cs, caller)
	var errBody ErrorResponse
	assert.Equal(t, http.StatusServiceUnavailable, overviewReaderGet(t, e, http.MethodPost, pid, "/map/main/check", nil, &errBody))
}

// overviewReaderPgServer is a server over the PostgreSQL stores with a job queue
// and source proposals, signed in as caller.
func overviewReaderPgServer(t *testing.T, caller *decideCaller) (*Server, *echo.Echo, *jobs.ChannelQueue) {
	t.Helper()
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	js, err := jobs.NewJobStore(db)
	require.NoError(t, err)
	q := jobs.NewChannelQueue(4)
	t.Cleanup(func() { _ = q.Close() })
	srv := &Server{
		ContentStore: cs, JobStore: js, JobQueue: q,
		SourceProposalStore: bstore.NewSourceProposalStore(db.DB),
		wsStores:            newWorkspaceStores(),
	}
	srv.wsStores.termsFactory = func() terms.Store { return &testTermStore{terms.NewInMemoryStore()} }
	e := echo.New()
	g := e.Group("/api/v1/:ws", func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			c.Set("user_id", caller.userID)
			c.Set("workspace_id", "ws")
			setCallerPermissions(c, caller.perms)
			return next(c)
		}
	})
	srv.registerOverviewReaderRoutes(g)
	return srv, e, q
}

// TestCheckProject_EnqueuesAJob: the Overview's check is a project-wide check
// job of the stream, requested by the member, and enqueued.
func TestCheckProject_EnqueuesAJob(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: platauth.PermViewContent | platauth.PermReview}
	srv, e, q := overviewReaderPgServer(t, caller)
	p := &platstore.Project{Name: "check", DefaultSourceLanguage: "en", WorkspaceID: "ws", Properties: map[string]string{}}
	require.NoError(t, srv.ContentStore.CreateProject(t.Context(), p))

	var started projectCheckStarted
	require.Equal(t, http.StatusAccepted, overviewReaderGet(t, e, http.MethodPost, p.ID, "/map/main/check", nil, &started))
	require.NotEmpty(t, started.JobID)
	job, err := srv.JobStore.GetJob(t.Context(), started.JobID)
	require.NoError(t, err)
	assert.True(t, job.IsProjectCheck())
	assert.Equal(t, "main", job.Stream)
	assert.Equal(t, p.ID, job.ProjectID)
	assert.Equal(t, "member-a", job.CreatedBy)
	queued, ack, _, err := q.Dequeue(t.Context())
	require.NoError(t, err)
	ack()
	assert.Equal(t, started.JobID, queued)

	// A second request while the check waits is answered with the same job,
	// and nothing more is enqueued.
	var again projectCheckStarted
	require.Equal(t, http.StatusAccepted, overviewReaderGet(t, e, http.MethodPost, p.ID, "/map/main/check", nil, &again))
	assert.Equal(t, started.JobID, again.JobID)
	jobsList, err := srv.JobStore.ListJobs(t.Context(), "ws", nil, 10)
	require.NoError(t, err)
	assert.Len(t, jobsList, 1)

	// Once it has finished, a request starts a new check.
	require.NoError(t, srv.JobStore.UpdateJobStatus(t.Context(), started.JobID, jobs.StatusCompleted, ""))
	var next projectCheckStarted
	require.Equal(t, http.StatusAccepted, overviewReaderGet(t, e, http.MethodPost, p.ID, "/map/main/check", nil, &next))
	assert.NotEqual(t, started.JobID, next.JobID)

	// Starting a check needs the review permission.
	caller.perms = platauth.PermViewContent
	var errBody ErrorResponse
	assert.Equal(t, http.StatusForbidden, overviewReaderGet(t, e, http.MethodPost, p.ID, "/map/main/check", nil, &errBody))
}
