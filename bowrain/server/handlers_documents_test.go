package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// documentsProject is a project in six languages and a test language, with a
// guide in a collection, a letter in the default collection and notes nobody
// translates. In the guide German waits, and the test language does too.
func documentsProject(t *testing.T, s *Server, wsID string) string {
	t.Helper()
	ctx := t.Context()
	projID, _ := seedGovernedProject(t, s, wsID, nil)
	setTargets(t, s, projID, "qps", "fr", "de", "nb", "sv", "da", "fi")
	for _, name := range []string{"guide", "notes"} {
		c := &platstore.Collection{ID: name, ProjectID: projID, Name: name, Kind: platstore.CollectionUploaded}
		if name == "notes" {
			c.ConnectorConfig = map[string]string{platstore.CollectionConfigSourceOnly: "true"}
		}
		require.NoError(t, s.ContentStore.CreateCollection(ctx, c))
	}
	require.NoError(t, s.ContentStore.CreateCollection(ctx, &platstore.Collection{ID: "rest", ProjectID: projID, Name: "default", Kind: platstore.CollectionUploaded, IsDefault: true}))
	for name, collection := range map[string]string{"docs/guide.md": "guide", "docs/letter.md": "rest", "docs/notes.md": "notes"} {
		require.NoError(t, s.ContentStore.StoreItem(ctx, projID, "main", &platstore.Item{Name: name, Format: "markdown", CollectionID: collection}))
		b := model.NewBlock("b1", "Three short words")
		b.Translatable = true
		if name == "docs/guide.md" {
			for _, l := range []model.LocaleID{"de", "qps"} {
				b.SetTargetText(l, "Drei kurze Worte")
			}
		}
		require.NoError(t, s.ContentStore.StoreBlocksForItem(ctx, projID, "main", name, []*model.Block{b}))
	}
	return projID
}

func TestReadDocuments(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID := documentsProject(t, s, wsID)
	call := func(user string, langs []string, body string) *httptest.ResponseRecorder {
		return languagesCall(t, s, s.HandleReadDocuments, http.MethodPost, wsID, projID, user, platauth.PermViewContent, langs, body)
	}
	read := func(user string, langs []string, body string) documentsResponse {
		t.Helper()
		rec := call(user, langs, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return decodeJSON[documentsResponse](t, rec)
	}
	names := func(r documentsResponse) []string {
		out := []string{}
		for _, d := range r.Documents {
			out = append(out, d.Name)
		}
		return out
	}

	all := read("u-ada", nil, `{}`)
	assert.Equal(t, []string{"docs/guide.md", "docs/letter.md", "docs/notes.md", "greetings.txt"}, names(all))
	assert.Equal(t, 4, all.Total)
	assert.Equal(t, []documentLanguage{{"de", 1}, {"fr", 0}, {"nb", 0}, {"sv", 0}, {"da", 0}, {"fi", 0}, {"qps", 1}}, all.Languages,
		"what waits comes first, and a test language last although it waits")
	assert.Equal(t, []string{"de", "fr", "nb", "sv", "da"}, all.Columns)
	assert.Nil(t, all.Counts)

	of := func(r documentsResponse, name string) documentRow {
		for _, d := range r.Documents {
			if d.Name == name {
				return d
			}
		}
		t.Fatalf("%s is not listed", name)
		return documentRow{}
	}
	guide := of(all, "docs/guide.md")
	assert.Equal(t, 1, guide.Texts)
	assert.Equal(t, 3, guide.Words)
	assert.Equal(t, documentStanding{Waiting: 1}, guide.Languages["de"])
	assert.Equal(t, documentStanding{Untranslated: 1}, guide.Languages["fr"])
	assert.Len(t, guide.Languages, documentColumns)
	assert.Empty(t, of(all, "docs/notes.md").Languages, "nobody translates the notes")

	assert.Equal(t, []string{"docs/guide.md"}, names(read("u-ada", nil, `{"collection":"guide"}`)))
	assert.Equal(t, []string{"docs/letter.md", "greetings.txt"}, names(read("u-ada", nil, `{"collection":""}`)), "the default collection is no collection")
	assert.Equal(t, []string{"docs/notes.md"}, names(read("u-ada", nil, `{"text":"notes docs"}`)))
	assert.Len(t, read("u-ada", nil, `{"limit":1}`).Documents, 1)

	german := read("u-ada", nil, `{"locale":"DE","standing":"waiting"}`)
	assert.Equal(t, []string{"docs/guide.md"}, names(german))
	assert.Equal(t, 1, german.Total)
	assert.Equal(t, &passage.Counts{All: 2, Untranslated: 1, Waiting: 1}, german.Counts, "the letter and the guide, and no notes")
	assert.Equal(t, "fi", read("u-ada", nil, `{"locale":"fi"}`).Languages[0].Locale, "the picked language is first")

	// The reader's own languages come before the others, waiting or not.
	assert.Equal(t, []string{"nb", "de", "fr", "sv", "da"}, read("u-kai", []string{"nb"}, `{}`).Columns)
	rec := languagesCall(t, s, s.HandlePutReviewLanguages, http.MethodPut, wsID, projID, "u-ada", testReviewer, nil, `{"followed":["sv","qps"]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"qps", "sv", "de", "fr", "nb"}, read("u-ada", nil, `{}`).Columns, "a test language the reader follows is theirs")

	for body, status := range map[string]int{
		`{"locale":"ja"}`:                   http.StatusNotFound,
		`{"standing":"waiting"}`:            http.StatusBadRequest,
		`{"locale":"de","standing":"lost"}`: http.StatusBadRequest,
		`{"text":"a b c d e f g h i j k"}`:  http.StatusBadRequest,
		"{\"text\":\"\\u0000\"}":            http.StatusBadRequest,
		`{"text":["guide"]}`:                http.StatusBadRequest,
	} {
		assert.Equal(t, status, call("u-ada", nil, body).Code, body)
	}
	blind := languagesCall(t, s, s.HandleReadDocuments, http.MethodPost, wsID, projID, "u-eve", 0, nil, `{}`)
	assert.NotEqual(t, http.StatusOK, blind.Code)
	assert.NotContains(t, blind.Body.String(), "guide")
}

// The documents and the texts of "fails a check" are the ones the language's
// number of failing translations counts, by the verdicts that hold now.
func TestReadDocuments_ListsTheTextsThatFailACheck(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, _ := seedGovernedProject(t, s, wsID, []*model.Block{
		pendingFrBlock("one", "Hello one", "Bonjour un"), pendingFrBlock("two", "Hello two", "Hello two"), pendingFrBlock("three", "Hello three", "Hello three"),
	})
	setTargets(t, s, projID, "fr", "de")
	cs := s.ContentStore.(*bstore.PostgresStore)
	require.NoError(t, cs.CreateCollection(t.Context(), &platstore.Collection{ID: "notes", ProjectID: projID, Name: "notes", Kind: platstore.CollectionUploaded,
		ConnectorConfig: map[string]string{platstore.CollectionConfigSourceOnly: "true"}}))
	require.NoError(t, cs.StoreItem(t.Context(), projID, "main", &platstore.Item{Name: "notes.txt", Format: "txt", CollectionID: "notes"}))
	note := model.NewBlock("note", "A note")
	note.SetTargetText("de", "Eine Notiz")
	require.NoError(t, cs.StoreBlocksForItem(t.Context(), projID, "main", "notes.txt", []*model.Block{note}))
	proj, err := cs.GetProject(t.Context(), projID)
	require.NoError(t, err)
	failing := func() (counted int) {
		t.Helper()
		stats, err := s.shipStats(t.Context(), proj, "main", wsID)
		require.NoError(t, err)
		rated, err := cs.RatedLanguages(t.Context(), projID, "main", []string{"fr", "de"}, []string{"notes"})
		require.NoError(t, err)
		assert.Equal(t, ratedLocales(stats), rated, "the gate names the languages the verdicts were judged for")
		return localeByCode(t, stats.LocaleStats, "fr").FailingChecks
	}
	listed := func() (documents int, texts []string) {
		t.Helper()
		rec := languagesCall(t, s, s.HandleReadDocuments, http.MethodPost, wsID, projID, "u-ada", platauth.PermViewContent, nil, `{"locale":"fr","standing":"failing"}`)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		page := decodeJSON[documentsResponse](t, rec)
		p := readPassage(t, s, wsID, projID, passage.Request{Ref: addressOf("greetings.txt", "", "fr"), Extent: passage.ExtentDocument,
			Marks: []passage.MarkKind{}, Only: &passage.Only{Standing: passage.StandingFailing}})
		assert.Equal(t, page.Counts, p.Counts)
		texts = passageTexts(p)
		assert.Len(t, texts, page.Counts.Failing)
		return page.Total, texts
	}

	require.Equal(t, 2, failing())
	documents, texts := listed()
	assert.Equal(t, 1, documents)
	assert.ElementsMatch(t, []string{"Hello two", "Hello three"}, texts)

	rows, err := cs.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: projID, Stream: "main", ItemName: "greetings.txt"})
	require.NoError(t, err)
	for _, sb := range rows {
		if sb.Block.SourceText() == "Hello two" {
			changeTargetText(t, cs, projID, sb.Block.ID, "fr", "Bonjour deux")
		}
	}
	_, texts = listed()
	assert.Equal(t, []string{"Hello three"}, texts, "a verdict on an earlier wording says nothing")
	assert.Equal(t, 1, failing())

	// A language more and a changed term each leave every verdict out of date. The
	// list judges them again, whoever asks first.
	for _, sb := range rows {
		changeTargetText(t, cs, projID, sb.Block.ID, "de", "Hallo "+sb.Block.ID)
	}
	documents, texts = listed()
	assert.Equal(t, 1, documents)
	assert.Equal(t, []string{"Hello three"}, texts)
	tb, err := s.wsStores.getTerms(t.Context(), "rc")
	require.NoError(t, err)
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: "c-hello", Source: termtypes.TermSourceTerminology, Terms: []termtypes.Term{
		{Text: "Hello", Locale: "en", Status: model.TermPreferred},
		{Text: "Bonjour", Locale: "fr", Status: model.TermForbidden}, {Text: "Salut", Locale: "fr", Status: model.TermPreferred},
	}}))
	_, texts = listed()
	assert.ElementsMatch(t, []string{"Hello one", "Hello two", "Hello three"}, texts)
	assert.Equal(t, 3, failing())
}

func TestReadDocuments_ThroughTheRouter(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	require.NoError(t, srv.ContentStore.StoreItem(t.Context(), pid, "main", &platstore.Item{Name: "docs/plan.txt", Format: "plaintext"}))
	call := func(ws, bearer string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/%s/projects/%s/streams/main/documents/read", ws, pid), bytes.NewReader([]byte(`{}`)))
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
	var got documentsResponse
	require.NoError(t, json.Unmarshal(ok.Body.Bytes(), &got))
	assert.Equal(t, 1, got.Total)
	for _, refused := range []*httptest.ResponseRecorder{call("test", ""), call("another", token)} {
		assert.GreaterOrEqual(t, refused.Code, http.StatusUnauthorized)
		assert.NotContains(t, refused.Body.String(), "plan")
	}
}
