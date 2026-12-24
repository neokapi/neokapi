package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// These tests ask the passage route the way the router calls it, against the
// real PostgreSQL stores.

// postPassage sends body to the passage route of the project's main stream.
func postPassage(t *testing.T, s *Server, wsID, projID string, perms platauth.Permission, body string) *httptest.ResponseRecorder {
	t.Helper()
	return postPassageAs(t, s, wsID, projID, "u-reader", perms, nil, body)
}

// postPassageAs is postPassage for a member and the languages they work in,
// which are all of them when none is named.
func postPassageAs(t *testing.T, s *Server, wsID, projID, user string, perms platauth.Permission, languages []string, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(r, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "rc"}, {Name: "id", Value: projID}, {Name: "stream", Value: "main"}})
	c.Set("workspace_id", wsID)
	c.Set("user_id", user)
	setCallerPermissions(c, perms)
	if languages != nil {
		setCallerLanguages(c, languages)
	}
	if err := s.HandleReadPassage(c); err != nil {
		require.ErrorIs(t, err, errAccessDenied)
	}
	return rec
}

// readPassage reads q as somebody who may view content and nothing more.
func readPassage(t *testing.T, s *Server, wsID, projID string, q passage.Request) passage.Passage {
	t.Helper()
	body, err := json.Marshal(q)
	require.NoError(t, err)
	rec := postPassage(t, s, wsID, projID, platauth.PermViewContent, string(body))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	return decodeJSON[passage.Passage](t, rec)
}

// TestReadPassage_NamesNoEmailAddress: a ledger records who decided by email
// address, and a note stores the address of an account that has no name. An
// answer names the person and never the address, and the notes route and the
// review context name the writer of a note as the marks do.
func TestReadPassage_NamesNoEmailAddress(t *testing.T) {
	s, wsID, ownerID := newRecheckHarness(t)
	projID, sb := markedProject(t, s, wsID)
	nameless := &platauth.User{ID: "nameless-rc", Email: "nameless@rc.test"}
	require.NoError(t, s.AuthStore.CreateUser(t.Context(), nameless))
	require.NoError(t, s.AuthStore.AddMember(t.Context(), wsID, nameless.ID, platauth.RoleOwner))
	note := func(text, id, name string) *model.Block {
		props := map[string]string{notePropAuthor: name, notePropCreated: "2026-12-24T01:00:00Z"}
		if id != "" {
			props[notePropAuthorID] = id
		}
		sb.Block.AddOverlaySpan(noteAnnotation, model.Span{ID: "n-" + text, Props: props, Value: &model.Notes{Items: []*model.NoteAnnotation{{Text: text}}}})
		return sb.Block
	}
	note("no name", nameless.ID, nameless.Email)
	note("no account", "gone-rc", "gone@elsewhere.test")
	note("an address alone", "", "somebody@elsewhere.test")
	note("a member", ownerID, "owner@rc.test")
	require.NoError(t, s.ContentStore.StoreBlocksForItem(t.Context(), projID, "main", "guide.md", []*model.Block{note("a file", "", "The design team")}))

	raw, err := json.Marshal(passage.Request{Ref: addressOf("guide.md", sb.SourceID, "fr")})
	require.NoError(t, err)
	rec := postPassage(t, s, wsID, projID, platauth.PermViewContent, string(raw))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), "@rc.test")
	assert.NotContains(t, rec.Body.String(), "@elsewhere.test")

	by := map[string]string{}
	for _, m := range marksOf(decodeJSON[passage.Passage](t, rec), passage.MarkNote) {
		by[m.Title] = m.By
	}
	want := map[string]string{
		"no name": platauth.ShownName(nameless, ""), "no account": "", "an address alone": "", "a member": "Owner", "a file": "The design team",
	}
	assert.Equal(t, want, by)

	for name, notesOf := range map[string]func(c *echo.Context, rec *httptest.ResponseRecorder) []BlockNoteResponse{
		"notes route": func(c *echo.Context, rec *httptest.ResponseRecorder) []BlockNoteResponse {
			require.NoError(t, s.HandleListBlockNotes(c))
			return decodeJSON[[]BlockNoteResponse](t, rec)
		},
		"review context": func(c *echo.Context, rec *httptest.ResponseRecorder) []BlockNoteResponse {
			require.NoError(t, s.HandleGetReviewContext(c))
			return decodeJSON[reviewContextResponse](t, rec).Notes
		},
	} {
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/?target_locale=fr", nil), rec)
		c.SetPathValues(echo.PathValues{{Name: "ws", Value: "rc"}, {Name: "id", Value: projID}, {Name: "ref", Value: "main"}, {Name: "bid", Value: sb.Block.ID}})
		c.Set("workspace_id", wsID)
		setCallerPermissions(c, platauth.PermViewContent)
		by := map[string]string{}
		for _, n := range notesOf(c, rec) {
			by[n.Text] = n.Author
		}
		assert.Equal(t, want, by, name)
		assert.NotContains(t, rec.Body.String(), "@", name)
	}
}

// TestReadPassage_SendsOneStatementForAllTheUnits: what a page costs the
// database does not grow with the blocks on it. The terms are the part that
// could, being matched in each text, so they are kept in PostgreSQL here as a
// server keeps them.
func TestReadPassage_SendsOneStatementForAllTheUnits(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	db := s.ContentStore.(*bstore.PostgresStore).DB()
	s.wsStores.pgDB = db
	tb, err := s.wsStores.getTerms(t.Context(), "rc")
	require.NoError(t, err)
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: "c-line", Terms: []termtypes.Term{
		{Text: "line", Locale: "en", Status: model.TermPreferred}, {Text: "ligne", Locale: "fr", Status: model.TermPreferred},
	}}))
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: "c-row", Terms: []termtypes.Term{
		{Text: "sentence", Locale: "en", Status: model.TermPreferred}, {Text: "phrase", Locale: "fr", Status: model.TermPreferred},
		{Text: "row", Locale: "en", Status: model.TermForbidden},
	}}))

	read := func(edition string, blocks int) (statements, terms int) {
		projID, _ := seedReadItem(t, s.ContentStore.(*bstore.PostgresStore), blocks)
		_, err := db.ExecContext(t.Context(), `UPDATE projects SET workspace_id = $1 WHERE id = $2`, wsID, projID)
		require.NoError(t, err)
		var got passage.Passage
		sent := pgtest.Queries(t, db, func() {
			got = readPassage(t, s, wsID, projID, passage.Request{
				Ref: addressOf("greetings.txt", "", edition), Extent: passage.ExtentDocument, Limit: blocks,
			})
		})
		require.Len(t, got.Units, blocks)
		for _, u := range got.Unread {
			require.Equal(t, passage.UnreadNotKept, u.Why, "%s marks", u.Kind)
		}
		return len(sent), len(marksOf(got, passage.MarkTerm))
	}
	for _, edition := range []string{"", "fr"} {
		few, _ := read(edition, 2)
		many, marked := read(edition, 60)
		assert.Equal(t, few, many, "edition %q: statements for 2 units and for 60", edition)
		if edition == "" {
			assert.Equal(t, 60, marked, "the term is marked in every unit")
		}
	}
}

func addressOf(doc, block, edition string) passage.Address {
	return passage.Address{Ref: at(doc, block, edition)}
}

func passageTexts(p passage.Passage) []string {
	var out []string
	for _, u := range p.Units {
		out = append(out, model.RunsDisplayText(u.Source.Runs))
	}
	return out
}

func marksOf(p passage.Passage, kind passage.MarkKind) []passage.Mark {
	var out []passage.Mark
	for _, m := range p.Marks {
		if m.Kind == kind {
			out = append(out, m)
		}
	}
	return out
}

func refusalOf(t *testing.T, rec *httptest.ResponseRecorder) *change.Error {
	t.Helper()
	var body changeReadRefusal
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	require.NotNil(t, body.Refusal, rec.Body.String())
	return body.Refusal
}

func TestReadPassage_ASectionInATranslation(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	s.Config.AppPublicURL = "https://bowrain.example"
	projID, ids := containerProject(t, s, wsID)

	got := readPassage(t, s, wsID, projID, passage.Request{Ref: addressOf("guide.md", ids["Restart."], "fr")})
	assert.Equal(t, passage.Schema, got.Schema)
	assert.Equal(t, passage.ContainerSection, got.Container.Kind)
	assert.Equal(t, "Install", got.Container.Title)
	assert.Equal(t, []string{"Install", "Run the installer.", "Restart."}, passageTexts(got))
	assert.Equal(t, passage.RoleHeading, got.Units[0].Role)
	require.NotNil(t, got.Units[2].Edition)
	assert.Equal(t, "Redémarrez.", model.RunsDisplayText(got.Units[2].Edition.Runs))
	assert.True(t, got.Units[2].Edition.Waiting)
	assert.False(t, got.Units[0].Edition.Waiting)
	assert.Equal(t, ids["Restart."], got.Units[2].ID)
	assert.Equal(t, passage.RungLaidOut, got.Rung)
	assert.Equal(t, got.Units[2].Ref.Block, got.Ref.Block, "the answer names the block by its key, whatever key was sent")

	site, address, err := passage.ParseLink(got.Link)
	require.NoError(t, err)
	assert.Equal(t, passage.Site{Server: "https://bowrain.example", Workspace: "rc", Project: projID, Stream: "main"}, site)
	assert.Equal(t, got.Ref, address)
}

// The revisions are the ones the change service answers with, so a client can
// send an operation on a unit without reading the block again.
func TestReadPassage_RevisionsAreTheChangeServices(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, ids := containerProject(t, s, wsID)
	got := readPassage(t, s, wsID, projID, passage.Request{Ref: addressOf("guide.md", ids["Restart."], "fr")})

	proj, err := s.ContentStore.GetProject(t.Context(), projID)
	require.NoError(t, err)
	page, err := s.streamReadService(proj, "main").Read(t.Context(), change.ReadRequest{Doc: "guide.md"})
	require.NoError(t, err)
	byKey := map[string]change.BlockRead{}
	for _, b := range page.Blocks {
		byKey[b.Ref.Block] = b
	}
	for _, u := range got.Units {
		b, ok := byKey[u.Ref.Block]
		require.True(t, ok, u.Ref.Block)
		assert.Equal(t, b.Rev, u.Source.Rev)
		assert.Equal(t, b.Editions["fr"].Rev, u.Edition.Rev)
	}
}

// A generated item answers to the file its content was lifted out of, which is
// the path a checkout has. The passage names it as the stream does.
func TestReadPassage_AGeneratedItemByItsSourceFile(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	proj := &platstore.Project{Name: "App", WorkspaceID: wsID, DefaultSourceLanguage: "en"}
	require.NoError(t, s.ContentStore.CreateProject(t.Context(), proj))
	require.NoError(t, s.ContentStore.StoreItem(t.Context(), proj.ID, "main", &platstore.Item{
		Name: "src/App.kbf.json", Format: "kbf", ItemType: "file", Properties: map[string]string{platstore.ItemPropSourcePath: "src/App.tsx"},
	}))
	require.NoError(t, s.ContentStore.StoreBlocksForItem(t.Context(), proj.ID, "main", "src/App.kbf.json", []*model.Block{model.NewBlock("save", "Save changes")}))
	for _, doc := range []string{"src/App.kbf.json", "src/App.tsx"} {
		p := readPassage(t, s, wsID, proj.ID, passage.Request{Ref: addressOf(doc, "", ""), Extent: passage.ExtentDocument})
		assert.Equal(t, "src/App.kbf.json", p.Ref.Doc)
		require.Len(t, p.Units, 1)
	}
}

func TestReadPassage_AComponentNamesWhereItRuns(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, ids := containerProject(t, s, wsID)
	ctx := t.Context()
	col := &platstore.Collection{ProjectID: projID, Name: "app", Stream: "main",
		PreviewKind: "storybook", PreviewURL: "https://example.org/storybook/"}
	require.NoError(t, s.ContentStore.CreateCollection(ctx, col))
	require.NoError(t, s.ContentStore.StoreItem(ctx, projID, "main", &platstore.Item{
		Name: "OfflineLaunch.kbf.json", Format: "txt", ItemType: "file", CollectionID: col.ID}))

	got := readPassage(t, s, wsID, projID, passage.Request{Ref: addressOf("OfflineLaunch.kbf.json", ids["Try again"], "fr")})
	assert.Equal(t, passage.ContainerComponent, got.Container.Kind)
	assert.Equal(t, []string{"Can't reach your server", "Bowrain keeps trying.", "Try again"}, passageTexts(got))
	assert.Equal(t, passage.RoleButton, got.Units[2].Role)
	assert.Equal(t, passage.RungLive, got.Rung)
	assert.Equal(t, passage.Step{Rung: passage.RungLive, Reached: true, Host: "storybook",
		URL: "https://example.org/storybook/", File: "src/components/OfflineLaunch.tsx"}, got.Ladder[0])
	assert.Equal(t, &passage.Live{Key: "h-o3", Text: "Réessayer"}, got.Units[2].Live)
	assert.Equal(t, "app", got.Document.Collection)
}

func TestReadPassage_TheFormatsRenderingIsARung(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, ids := containerProject(t, s, wsID)
	formats.RegisterAll(s.FormatRegistry)
	store := func(format, preview string) {
		require.NoError(t, s.ContentStore.StoreItem(t.Context(), projID, "main", &platstore.Item{
			Name: "guide.md", Format: format, ItemType: "file", PreviewHTML: preview}))
	}
	ask := passage.Request{Ref: addressOf("guide.md", ids["Restart."], "fr"), Marks: []passage.MarkKind{}}

	store("markdown", "<p>Restart.</p>")
	got := readPassage(t, s, wsID, projID, ask)
	assert.Equal(t, passage.RungRendered, got.Rung)
	assert.Equal(t, "/api/v1/rc/"+projID+"/preview/main?item=guide.md&locale=fr", got.Ladder[1].URL)

	// A listing of the blocks is no rendering.
	const listing = `<div data-kat-preview="generic">Restart.</div>`
	for _, tt := range []struct {
		format, preview string
		why             passage.Why
	}{
		{"markdown", listing, passage.WhyNoCopy},
		{"markdown", "", passage.WhyNoCopy},
		{"json", listing, passage.WhyNoRendering},
		{"no-such-format", "", passage.WhyNoRendering},
	} {
		store(tt.format, tt.preview)
		got = readPassage(t, s, wsID, projID, ask)
		assert.Equal(t, passage.RungLaidOut, got.Rung, tt.format)
		assert.Equal(t, passage.Step{Rung: passage.RungRendered, Why: tt.why}, got.Ladder[1], tt.format)
	}
}

// The strings of a catalog are texts under their keys. The container the phone
// reads keeps its answer.
func TestReadPassage_ACatalogsStringsAreTexts(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID := newContainerProject(t, s, wsID)
	formats.RegisterAll(s.FormatRegistry)
	ids := storeContainerDoc(t, s, projID, "en.json", []*model.Block{
		pendingFrBlock("nav.home", "Home", "Accueil"), pendingFrBlock("bye", "Goodbye", "Au revoir"),
	})
	require.NoError(t, s.ContentStore.StoreItem(t.Context(), projID, "main", &platstore.Item{Name: "en.json", Format: "json", ItemType: "file"}))

	got := readPassage(t, s, wsID, projID, passage.Request{Ref: addressOf("en.json", ids["Home"], "fr"), Marks: []passage.MarkKind{}})
	require.Len(t, got.Units, 2)
	for _, u := range got.Units {
		assert.Equal(t, passage.RoleText, u.Role)
	}
	assert.Equal(t, passage.ContainerWindow, got.Container.Kind)
	assert.Equal(t, passage.RungNeighbours, got.Rung, "a list of strings is no layout")

	for _, u := range readContainer(t, s, wsID, projID, ids["Home"]).Units {
		assert.Equal(t, "paragraph", u.Role)
	}
}

// A stored rendering that draws a table as a list of its cells shows less than
// the units, so the answer names the units as the best view.
func TestReadPassage_ARenderingWithoutItsTableIsNotTheBestView(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	cell := pendingFrBlock("c1", "Small", "Petit")
	cell.SetStructure(&model.StructureAnnotation{Role: model.RoleTableCell, Cell: &model.CellPosition{Table: "c1", Row: 1, Column: 1}})
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{cell, pendingFrBlock("p1", "Restart.", "Redémarrez.")})
	sb, err := s.ContentStore.GetBlock(t.Context(), projID, "main", ids["Small"])
	require.NoError(t, err)
	key := change.BlockKey(sb.Block)
	for _, tt := range []struct {
		preview string
		rung    passage.Rung
		why     passage.Why
	}{
		{`<p><kat-block id="` + key + `">Small</kat-block></p>`, passage.RungLaidOut, passage.WhyNoTable},
		{`<table><tr><td><kat-block id="` + key + `">Small</kat-block></td></tr></table>`, passage.RungRendered, ""},
	} {
		require.NoError(t, s.ContentStore.StoreItem(t.Context(), projID, "main", &platstore.Item{
			Name: sb.ItemName, Format: "markdown", ItemType: "file", PreviewHTML: tt.preview}))
		got := readPassage(t, s, wsID, projID, passage.Request{Ref: addressOf(sb.ItemName, key, "fr"), Marks: []passage.MarkKind{}})
		assert.Equal(t, tt.rung, got.Rung)
		assert.Equal(t, tt.why, got.Ladder[1].Why)
	}
}

// Runs reach the client as the store holds them, plural forms and placeholders
// included.
func TestReadPassage_KeepsPluralsAndPlaceholders(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	source := []model.Run{
		model.TextR("Hello "), model.PhR(model.PlaceholderRun{ID: "1", Type: "var", Data: "{name}", Equiv: "name"}), model.TextR(", you have "),
		{Plural: &model.PluralRun{Pivot: "count", Forms: map[model.PluralForm][]model.Run{
			model.PluralOne:   {model.TextR("one file")},
			model.PluralOther: {model.PhR(model.PlaceholderRun{ID: "2", Type: "var", Data: "#", Equiv: "count"}), model.TextR(" files")},
		}}},
	}
	b := &model.Block{ID: "greeting", Name: "greeting", Translatable: true}
	b.SetSourceRuns(source)
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{b})
	var bid string
	for _, id := range ids {
		bid = id
	}
	sb, err := s.ContentStore.GetBlock(t.Context(), projID, "main", bid)
	require.NoError(t, err)

	got := readPassage(t, s, wsID, projID, passage.Request{Ref: addressOf(sb.ItemName, "greeting", "fr")})
	require.Len(t, got.Units, 1)
	assert.Equal(t, sb.Block.SourceRuns(), got.Units[0].Source.Runs)
	assert.Equal(t, "greeting", got.Units[0].Name)
	assert.Empty(t, got.Units[0].Edition.Runs)
	assert.Equal(t, model.AbsentRevision, got.Units[0].Edition.Rev)
}

func TestReadPassage_PagesADocument(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	const total = passage.MaxLimit + 5
	projID, _ := seedReadItem(t, s.ContentStore.(*bstore.PostgresStore), total)
	doc := addressOf("greetings.txt", "", "fr")
	none := []passage.MarkKind{}

	first := readPassage(t, s, wsID, projID, passage.Request{Ref: doc, Extent: passage.ExtentDocument, Marks: none})
	assert.Len(t, first.Units, passage.DefaultLimit)
	assert.Empty(t, first.Before)
	assert.True(t, first.Container.MoreAfter)

	most := readPassage(t, s, wsID, projID, passage.Request{Ref: doc, Extent: passage.ExtentDocument, Limit: total * 2, Marks: none})
	assert.Len(t, most.Units, passage.MaxLimit, "a page is bounded whatever the caller asks for")

	seen := passageTexts(most)
	rest := readPassage(t, s, wsID, projID, passage.Request{Ref: doc, Extent: passage.ExtentDocument, Cursor: most.After, Marks: none})
	assert.Len(t, rest.Units, 5)
	assert.Empty(t, rest.After)
	seen = append(seen, passageTexts(rest)...)
	unique := map[string]bool{}
	for _, text := range seen {
		unique[text] = true
	}
	assert.Len(t, unique, total, "the pages hold every block once")

	back := readPassage(t, s, wsID, projID, passage.Request{Ref: doc, Extent: passage.ExtentDocument, Cursor: rest.Before, Limit: 3, Marks: none})
	assert.Equal(t, seen[passage.MaxLimit-3:passage.MaxLimit], passageTexts(back))
}

func TestReadPassage_Refusals(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, ids := containerProject(t, s, wsID)
	otherID, _ := seedReadItem(t, s.ContentStore.(*bstore.PostgresStore), 3)
	view := platauth.PermViewContent
	body := func(q passage.Request) string {
		raw, err := json.Marshal(q)
		require.NoError(t, err)
		return string(raw)
	}
	block := ids["Restart."]

	for _, tc := range []struct {
		name, project, body string
		status              int
		code                change.Code
		field               string
	}{
		{"a document that is not there", projID, body(passage.Request{Ref: addressOf("gone.md", block, "")}), http.StatusNotFound, change.CodeNotFound, "doc"},
		{"a block that has gone", projID, body(passage.Request{Ref: addressOf("guide.md", "gone", "")}), http.StatusNotFound, change.CodeNotFound, "block"},
		{"a block of another document", projID, body(passage.Request{Ref: addressOf("guide.md", ids["Try again"], "")}), http.StatusNotFound, change.CodeNotFound, "block"},
		{"a document of another project", otherID, body(passage.Request{Ref: addressOf("guide.md", block, "")}), http.StatusNotFound, change.CodeNotFound, "doc"},
		{"a block of another project", otherID, body(passage.Request{Ref: addressOf("greetings.txt", block, "")}), http.StatusNotFound, change.CodeNotFound, "block"},
		{"a language nobody writes", projID, body(passage.Request{Ref: addressOf("guide.md", block, "de")}), http.StatusNotFound, change.CodeNotFound, "edition"},
		{"a project that is not there", "no-such-project", body(passage.Request{Ref: addressOf("guide.md", block, "")}), http.StatusNotFound, change.CodeNotFound, ""},
		{"no document", projID, `{"ref":{"block":"x"}}`, http.StatusBadRequest, change.CodeInvalid, "doc"},
		{"a container around no block", projID, `{"ref":{"doc":"guide.md"}}`, http.StatusBadRequest, change.CodeInvalid, "ref/block"},
		{"a kind of mark that does not exist", projID, `{"ref":{"doc":"guide.md","block":"x"},"marks":["smell"]}`, http.StatusBadRequest, change.CodeInvalid, "marks"},
		{"a field nobody knows", projID, `{"ref":{"doc":"guide.md"},"depth":3}`, http.StatusBadRequest, change.CodeInvalid, ""},
		{"no JSON", projID, `guide.md`, http.StatusBadRequest, change.CodeInvalid, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := postPassage(t, s, wsID, tc.project, view, tc.body)
			assert.Equal(t, tc.status, rec.Code, rec.Body.String())
			e := refusalOf(t, rec)
			assert.Equal(t, tc.code, e.Code)
			assert.Equal(t, tc.field, e.Field)
			assert.NotContains(t, rec.Body.String(), "Redémarrez")
		})
	}

	t.Run("an edition is refused with the ones there are", func(t *testing.T) {
		rec := postPassage(t, s, wsID, projID, view, body(passage.Request{Ref: addressOf("guide.md", block, "de")}))
		assert.Equal(t, []change.Candidate{{Key: "fr"}}, refusalOf(t, rec).Candidates)
	})
	t.Run("too large a body", func(t *testing.T) {
		q := passage.Request{Ref: addressOf("guide.md", block, "")}
		q.Ref.Words = strings.Repeat("w", maxPassageRequestBytes)
		rec := postPassage(t, s, wsID, projID, view, body(q))
		assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
		assert.Equal(t, change.CodeBudgetExceeded, refusalOf(t, rec).Code)
	})
	t.Run("a cursor whose block has gone", func(t *testing.T) {
		cs := s.ContentStore.(*bstore.PostgresStore)
		ask := passage.Request{Ref: addressOf("greetings.txt", "", ""), Extent: passage.ExtentDocument, Limit: 1, Marks: []passage.MarkKind{}}
		ask.Cursor = readPassage(t, s, wsID, otherID, ask).After
		require.NotEmpty(t, ask.Cursor)
		stored, err := cs.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: otherID, Stream: "main", ItemName: "greetings.txt", Order: platstore.BlockOrderDocument, Limit: 1})
		require.NoError(t, err)
		require.NoError(t, cs.DeleteBlock(t.Context(), otherID, "main", stored[0].Block.ID))
		rec := postPassage(t, s, wsID, otherID, view, body(ask))
		assert.Equal(t, http.StatusConflict, rec.Code)
		assert.Equal(t, change.CodeStale, refusalOf(t, rec).Code)
	})
}

// A caller who may not view the project's content learns nothing from the
// route, whatever else they may do.
func TestReadPassage_NeedsToViewContent(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, ids := containerProject(t, s, wsID)
	for _, doc := range []string{"guide.md", "gone.md"} {
		raw, err := json.Marshal(passage.Request{Ref: addressOf(doc, ids["Restart."], "fr")})
		require.NoError(t, err)
		rec := postPassage(t, s, wsID, projID, platauth.PermAll&^platauth.PermViewContent, string(raw))
		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.NotContains(t, rec.Body.String(), "Restart")
		assert.NotContains(t, rec.Body.String(), "gone.md")
	}
}

// markedProject is containerProject with something of every kind recorded on
// the paragraph "Run the installer." of its guide.
func markedProject(t *testing.T, s *Server, wsID string) (string, *venue.StoredBlock) {
	t.Helper()
	ctx := t.Context()
	projID, ids := containerProject(t, s, wsID)
	cs := s.ContentStore.(*bstore.PostgresStore)
	bid := ids["Run the installer."]

	tb, err := s.wsStores.getTerms(ctx, "rc")
	require.NoError(t, err)
	for _, c := range []termtypes.Concept{
		{ID: "c-installer", Terms: []termtypes.Term{
			{Text: "installer", Locale: "en", Status: model.TermPreferred},
			{Text: "programme d'installation", Locale: "fr", Status: model.TermPreferred},
		}},
		{ID: "c-run", Terms: []termtypes.Term{
			{Text: "start", Locale: "en", Status: model.TermPreferred},
			{Text: "Run", Locale: "en", Status: model.TermForbidden},
		}},
	} {
		require.NoError(t, tb.AddConcept(ctx, c))
	}

	// The voice avoids the words the translation is given below. A score on
	// record of its earlier words shows nowhere.
	voiceProfile := &coreprofile.VoiceProfile{Scope: wsID, Name: "House", MinScore: 100}
	for _, word := range []string{"Lancez", "Exécutez"} {
		voiceProfile.Style.ProhibitedPatterns = append(voiceProfile.Style.ProhibitedPatterns,
			coreprofile.Pattern{Regex: word, Description: "Say it without " + word})
	}
	require.NoError(t, s.VoiceStore.CreateProfile(ctx, voiceProfile))
	bindVoiceProfile(t, s, projID, voiceProfile.ID)
	recordVoiceScore(t, s, projID, bid, voiceProfile.ID, 60)

	changeTargetText(t, cs, projID, bid, "fr", "Lancez l'installateur {maintenant}.")
	sb, err := cs.GetBlock(ctx, projID, "main", bid)
	require.NoError(t, err)
	heading, err := cs.GetBlock(ctx, projID, "main", ids["Install"])
	require.NoError(t, err)
	_, err = cs.UpsertUnitDecisions(ctx, projID, "main", []venue.UnitDecision{{
		ItemName: "guide.md", Unit: sb.SourceID, Variant: "fr", Status: string(model.TargetStatusDraft),
		ReviewState: venue.ReviewStateRejected, Note: "Too literal.", Reasons: []string{"tone"}, DecidedBy: "owner@rc.test", DecidedAt: "2026-12-24T01:00:00Z",
		Revision: platstore.TargetRevision(sb, "fr"),
	}, {
		ItemName: "guide.md", Unit: heading.SourceID, Variant: "fr", Status: string(model.TargetStatusEstablished),
		ReviewState: venue.ReviewStateApproved, DecidedBy: "somebody@elsewhere.test", DecidedAt: "2026-12-24T01:00:00Z",
		Revision: platstore.TargetRevision(heading, "fr"),
	}})
	require.NoError(t, err)
	require.NoError(t, s.SourceProposalStore.Create(ctx, &bstore.ProposedSourceChange{
		WorkspaceID: wsID, ProjectID: projID, Stream: "main", ItemName: "guide.md", BlockID: bid, Kind: bstore.SourceProposalTextFix,
		OriginalSource: "Run the installer.", ProposedSource: `Start <x id="1"/>the installer<x id="/1"/>.`, Rationale: "We say start.", FinderUser: "ai/reader",
	}))
	return projID, sb
}

func TestReadPassage_MarksWhatIsRecorded(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, sb := markedProject(t, s, wsID)
	key := sb.SourceID
	require.NotEmpty(t, key)
	source, french := addressOf("guide.md", key, ""), addressOf("guide.md", key, "fr")

	got := readPassage(t, s, wsID, projID, passage.Request{Ref: french})
	for _, m := range got.Marks {
		assert.NotEmpty(t, m.ID, "%+v", m)
		assert.Equal(t, "guide.md", m.Ref.Doc)
	}

	t.Run("terms", func(t *testing.T) {
		words := func(a passage.Address, w string) passage.Address { a.Words = w; return a }
		var missed, avoid *passage.Mark
		for _, m := range marksOf(got, passage.MarkTerm) {
			switch {
			case m.State == string(passage.TermMissed) && m.ID == "c-installer":
				missed = &m
			case m.State == string(passage.TermAvoid):
				avoid = &m
			}
		}
		require.NotNil(t, missed, "%+v", got.Marks)
		assert.Equal(t, words(source, "installer"), missed.Ref)
		require.NotNil(t, avoid, "%+v", got.Marks)
		assert.Equal(t, words(source, "Run"), avoid.Ref)
		assert.Equal(t, "c-run", avoid.ID)
		assert.True(t, avoid.Fails)
	})
	t.Run("findings", func(t *testing.T) {
		m := marksOf(got, passage.MarkFinding)
		require.NotEmpty(t, m)
		assert.Equal(t, french, m[0].Ref, "a placeholder the source does not hold is about the translation")
		assert.Contains(t, m[0].Title, "{maintenant}")
	})
	t.Run("voice", func(t *testing.T) {
		m := marksOf(got, passage.MarkVoice)
		var titles []string
		for _, v := range m {
			titles = append(titles, v.Title)
			assert.Equal(t, french.Ref, v.Ref.Ref)
		}
		assert.Equal(t, []string{"The voice score is 99, and the voice asks for 100", "Prohibited pattern: Say it without Lancez"}, titles,
			"the score and the finding are of the present words")
	})
	t.Run("the decision", func(t *testing.T) {
		m := marksOf(got, passage.MarkDecision)
		require.Len(t, m, 2)
		assert.Equal(t, "Approved", m[0].Title)
		assert.Empty(t, m[0].By, "an address that is no member's is left out")
		assert.Equal(t, french, m[1].Ref)
		assert.Equal(t, venue.ReviewStateRejected, m[1].State)
		assert.Equal(t, "Rejected: Too literal.", m[1].Title)
		assert.Equal(t, []string{"tone"}, m[1].Reasons)
		assert.Equal(t, "Owner", m[1].By)
		assert.Equal(t, french.String(), m[1].ID)
	})
	t.Run("the proposal", func(t *testing.T) {
		m := marksOf(got, passage.MarkProposal)
		require.Len(t, m, 1)
		assert.Equal(t, source, m[0].Ref)
		assert.Equal(t, "Start the installer.", m[0].Suggestion, "the words, without the codes between them")
		assert.Equal(t, "Change this wording: We say start.", m[0].Title)
		assert.Equal(t, "ai/reader", m[0].By)
	})
	t.Run("the latest change", func(t *testing.T) {
		var mine []passage.Mark
		for _, m := range marksOf(got, passage.MarkChange) {
			if m.Ref == french {
				mine = append(mine, m)
			}
		}
		require.Len(t, mine, 1, "one mark, however often it was changed")
		assert.Contains(t, mine[0].Title, "Rewritten")
		assert.Equal(t, "modified", mine[0].State)
		assert.NotEmpty(t, mine[0].At)
	})
	assert.Empty(t, got.Unread)

	t.Run("only the kinds asked for", func(t *testing.T) {
		some := readPassage(t, s, wsID, projID, passage.Request{Ref: french, Marks: []passage.MarkKind{passage.MarkDecision}})
		assert.Len(t, some.Marks, 2)
	})
	t.Run("the document's own edition", func(t *testing.T) {
		own := readPassage(t, s, wsID, projID, passage.Request{Ref: source})
		assert.Equal(t, []passage.Unread{{Kind: passage.MarkChange, Why: passage.UnreadNotKept}}, own.Unread)
		var states []string
		for _, m := range marksOf(own, passage.MarkTerm) {
			if m.Ref.Block == key {
				states = append(states, m.State+" "+m.Ref.Words)
			}
			assert.True(t, m.Ref.Edition.IsZero())
		}
		assert.Equal(t, []string{"avoid Run", "used installer"}, states)
		assert.Empty(t, marksOf(own, passage.MarkVoice), "the score is of the translation")
	})
}

// A voice bound to the project and gone from the workspace leaves the voice
// unread. An answer with no voice marks would read as a clean page.
func TestReadPassage_AVoiceThatCannotBeReadIsReported(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, ids := containerProject(t, s, wsID)
	bindVoiceProfile(t, s, projID, "0b9c4f1e-2a7d-4f61-9a55-3c1d2e8f7a10")
	got := readPassage(t, s, wsID, projID, passage.Request{Ref: addressOf("guide.md", ids["Restart."], "fr")})
	assert.Contains(t, got.Unread, passage.Unread{Kind: passage.MarkVoice, Why: passage.UnreadFailed})
	assert.Len(t, got.Units, 3)
}

// The route is in the workspace's group: a person who is not a member of it is
// refused before the handler, and a member reaches the project through it.
func TestReadPassage_ThroughTheRouter(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	b := &model.Block{ID: "b1", Translatable: true}
	b.SetSourceText("Hello")
	require.NoError(t, srv.ContentStore.StoreItem(t.Context(), pid, "main", &platstore.Item{Name: "docs/a b.txt", Format: "plaintext", ItemType: "file"}))
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(t.Context(), pid, "main", "docs/a b.txt", []*model.Block{b}))

	call := func(ws, bearer string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/%s/projects/%s/streams/main/passages/read", ws, pid),
			bytes.NewReader([]byte(`{"ref":{"doc":"docs/a b.txt"},"extent":"document"}`)))
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		return rec
	}
	ok := call("test", token)
	require.Equal(t, http.StatusOK, ok.Code, ok.Body.String())
	assert.Contains(t, ok.Body.String(), "Hello")

	for _, refused := range []*httptest.ResponseRecorder{call("test", ""), call("another", token)} {
		assert.GreaterOrEqual(t, refused.Code, http.StatusUnauthorized)
		assert.NotContains(t, refused.Body.String(), "Hello")
	}
}

// A text that somebody holds back says so, with whether the reader may change
// it all the same, in each language it is shown in. An open one says nothing.
func TestReadPassage_SaysWhoMayChangeAText(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, _ := plansProject(t, s, wsID)
	pg := s.ContentStore.(*bstore.PostgresStore)
	held, out := plansBlock(t, s, projID, "p-2"), plansBlock(t, s, projID, "p-1")
	read := func(user string, perms platauth.Permission, languages ...string) map[string]passage.Unit {
		t.Helper()
		body, err := json.Marshal(passage.Request{Ref: addressOf(plansDoc, held.SourceID, "fr"), Extent: passage.ExtentDocument})
		require.NoError(t, err)
		rec := postPassageAs(t, s, wsID, projID, user, perms, languages, string(body))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		units := map[string]passage.Unit{}
		for _, u := range decodeJSON[passage.Passage](t, rec).Units {
			units[u.Ref.Block] = u
		}
		return units
	}
	translate := platauth.PermViewContent | platauth.PermTranslate
	for _, u := range read("u-reader", translate) {
		assert.Nil(t, u.Edition.Access)
		assert.Nil(t, u.Source.Access)
	}
	require.NoError(t, pg.SetBlockAccess(t.Context(), projID, "main", held.ID, bstore.BlockAccessRestricted, "u-owner"))
	require.NoError(t, pg.SetBlockAccess(t.Context(), projID, "main", out.ID, bstore.BlockAccessPublished, "u-owner"))
	for name, tc := range map[string]struct {
		user                         string
		perms                        platauth.Permission
		languages                    []string
		restricted, original, public bool // whether each is the reader's to change
	}{
		"a translator":         {user: "u-reader", perms: translate},
		"its owner":            {user: "u-owner", perms: translate, restricted: true, original: true},
		"a reviewer":           {user: "u-reader", perms: translate | platauth.PermReview, restricted: true, original: true},
		"a reviewer of German": {user: "u-reader", perms: translate | platauth.PermReview, languages: []string{"de"}},
		"a reviewer of French": {user: "u-reader", perms: translate | platauth.PermReview, languages: []string{"fr"}, restricted: true},
		"a project manager":    {user: "u-reader", perms: platauth.PermAll, restricted: true, original: true, public: true},
	} {
		t.Run(name, func(t *testing.T) {
			units := read(tc.user, tc.perms, tc.languages...)
			restricted, published := units[held.SourceID], units[out.SourceID]
			assert.Equal(t, &passage.Access{State: passage.AccessRestricted, Yours: tc.restricted}, restricted.Edition.Access)
			assert.Equal(t, &passage.Access{State: passage.AccessRestricted, Yours: tc.original}, restricted.Source.Access)
			assert.Equal(t, &passage.Access{State: passage.AccessPublished, Yours: tc.public}, published.Edition.Access)
			assert.Equal(t, &passage.Access{State: passage.AccessPublished, Yours: tc.public}, published.Source.Access)
		})
	}
}
