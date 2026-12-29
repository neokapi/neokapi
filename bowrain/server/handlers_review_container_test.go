package server

import (
	"maps"
	"net/http"
	"net/url"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/editor"
	"github.com/neokapi/neokapi/core/model"
)

// containerProject is a French project with a React component's strings
// beside another component's, and a markdown page with two sections.
func containerProject(t *testing.T, s *Server, wsID string) (string, map[string]string) {
	t.Helper()
	projID := newContainerProject(t, s, wsID)

	jsx := func(id, comp, element, src, tgt string) *model.Block {
		b := pendingFrBlock(id, src, tgt)
		b.Properties = map[string]string{
			"component": comp, "element": element, "jsxPath": element,
			"file": "src/components/" + comp + ".tsx", "hash": "h-" + id,
		}
		return b
	}
	items := map[string][]*model.Block{
		"OfflineLaunch.kbf.json": {
			jsx("a1", "Header", "h1", "Bowrain", "Bowrain"),
			jsx("o1", "OfflineLaunch", "h2", "Can't reach your server", "Impossible de joindre le serveur"),
			jsx("o2", "OfflineLaunch", "p", "Bowrain keeps trying.", "Bowrain réessaie."),
			jsx("o3", "OfflineLaunch", "Button", "Try again", "Réessayer"),
			jsx("z1", "Footer", "p", "Made in Oslo", "Fait à Oslo"),
		},
		"guide.md": {
			heading("h1", "1", "Guide", "Guide"),
			pendingFrBlock("p1", "Intro text.", "Texte d'intro."),
			heading("h2", "2", "Install", "Installer"),
			pendingFrBlock("p2", "Run the installer.", "Lancez l'installateur."),
			pendingFrBlock("p3", "Restart.", "Redémarrez."),
			heading("h3", "2", "Use", "Utiliser"),
			pendingFrBlock("p4", "Open the app.", "Ouvrez l'app."),
		},
	}
	ids := map[string]string{}
	for name, blocks := range items {
		maps.Copy(ids, storeContainerDoc(t, s, projID, name, blocks))
	}
	return projID, ids
}

// newContainerProject is an empty French project that drafts nothing itself.
func newContainerProject(t *testing.T, s *Server, wsID string) string {
	t.Helper()
	proj := &platstore.Project{
		Name: "Container", WorkspaceID: wsID, DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"fr"},
		Properties:      map[string]string{"translate_after": "none"},
	}
	require.NoError(t, s.ContentStore.CreateProject(t.Context(), proj))
	return proj.ID
}

// heading is an approved heading of a markdown page.
func heading(id, level, src, tgt string) *model.Block {
	b := establishedFrBlock(id, src, tgt)
	b.Type = "heading"
	b.Properties = map[string]string{"level": level}
	return b
}

// storeContainerDoc stores a document and answers its blocks' ids by their text.
func storeContainerDoc(t *testing.T, s *Server, projID, name string, blocks []*model.Block) map[string]string {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, s.ContentStore.StoreItem(ctx, projID, "main", &platstore.Item{Name: name, Format: "txt", ItemType: "file"}))
	require.NoError(t, s.ContentStore.StoreBlocksForItem(ctx, projID, "main", name, blocks))
	stored, err := s.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: projID, Stream: "main", ItemName: name})
	require.NoError(t, err)
	ids, byText := map[string]string{}, map[string]string{}
	for _, sb := range stored {
		key := sb.SourceID
		if key == "" {
			key = sb.Block.ID
		}
		byText[sb.Block.SourceText()] = key
		ids[sb.Block.SourceText()] = sb.Block.ID
	}
	// A push declares the reading order; the test does the same, keyed as
	// the store keys a row.
	keys := make([]string, 0, len(blocks))
	for _, b := range blocks {
		keys = append(keys, byText[b.SourceText()])
	}
	require.NoError(t, s.ContentStore.SetBlockOrder(ctx, projID, "main", name, keys))
	return ids
}

func readContainer(t *testing.T, s *Server, wsID, projID, bid string) reviewContainerResponse {
	t.Helper()
	rec := deckCall(t, s, s.HandleGetReviewContainer, wsID, projID, bid, "u-reviewer", testReviewer, nil, url.Values{"target_locale": {"fr"}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	return decodeJSON[reviewContainerResponse](t, rec)
}

func unitTexts(c reviewContainerResponse) []string {
	var out []string
	for _, u := range c.Units {
		out = append(out, model.RunsDisplayText(u.SourceRuns))
	}
	return out
}

func TestReviewContainer_AComponentsStrings(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, ids := containerProject(t, s, wsID)

	got := readContainer(t, s, wsID, projID, ids["Bowrain keeps trying."])
	assert.Equal(t, "component", got.Kind)
	assert.Equal(t, "OfflineLaunch", got.Title)
	assert.Equal(t, ids["Bowrain keeps trying."], got.Focus)
	assert.Equal(t, []string{"Can't reach your server", "Bowrain keeps trying.", "Try again"}, unitTexts(got),
		"only the component's strings, in order")
	assert.Equal(t, []string{"heading", "paragraph", "button"}, []string{got.Units[0].Role, got.Units[1].Role, got.Units[2].Role})
	assert.Equal(t, 2, got.Units[0].Level)
	assert.True(t, got.Units[1].Waiting)
	assert.NotEmpty(t, got.Units[1].TargetRevision)
	assert.NotEmpty(t, got.Units[1].SourceRevision)
	assert.Equal(t, "Bowrain réessaie.", model.RunsDisplayText(got.Units[1].TargetRuns))
}

func TestReviewContainer_ADocumentsSection(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, ids := containerProject(t, s, wsID)

	got := readContainer(t, s, wsID, projID, ids["Restart."])
	assert.Equal(t, "section", got.Kind)
	assert.Equal(t, "Install", got.Title)
	assert.Equal(t, []string{"Install", "Run the installer.", "Restart."}, unitTexts(got),
		"from its heading to the next heading of the same level")
	assert.Equal(t, "heading", got.Units[0].Role)
	assert.False(t, got.Units[0].Waiting, "an approved heading is not waiting")

	// A level-1 section runs over its level-2 sections.
	top := readContainer(t, s, wsID, projID, ids["Intro text."])
	assert.Equal(t, "Guide", top.Title)
	assert.Len(t, top.Units, 7)

	// A heading is the start of its own section.
	head := readContainer(t, s, wsID, projID, ids["Use"])
	assert.Equal(t, []string{"Use", "Open the app."}, unitTexts(head))
}

// A heading with nothing under it comes with the text after it, and the walk
// through the document goes on behind that text.
func TestReviewContainer_AHeadingAlone(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID := newContainerProject(t, s, wsID)
	ids := storeContainerDoc(t, s, projID, "about.md", []*model.Block{
		heading("t1", "1", "About us", "À propos"),
		heading("t2", "1", "Our mission", "Notre mission"),
		pendingFrBlock("t3", "We help people write.", "Nous aidons à écrire."),
	})

	got := readContainer(t, s, wsID, projID, ids["About us"])
	assert.Equal(t, "About us", got.Title)
	assert.Equal(t, []string{"About us", "Our mission"}, unitTexts(got))
	assert.Equal(t, ids["We help people write."], got.NextWaiting)
}

// The steps of a page come with their numbers.
func TestReviewContainer_NumberedSteps(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID := newContainerProject(t, s, wsID)
	step := func(id, marker, src, tgt string) *model.Block {
		b := pendingFrBlock(id, src, tgt)
		b.SetSemanticRole(model.RoleListItem, 0)
		b.SetListMarker(marker)
		return b
	}
	ids := storeContainerDoc(t, s, projID, "steps.md", []*model.Block{
		heading("t1", "1", "Moor a boat", "Amarrer un bateau"),
		step("s1", "1.", "Slow down.", "Ralentissez."),
		step("s2", "", "Look at the wind", "Regardez le vent"),
		step("s3", "2.", "Throw the rope.", "Lancez la corde."),
	})

	got := readContainer(t, s, wsID, projID, ids["Slow down."])
	var shown []string
	for _, u := range got.Units {
		shown = append(shown, u.Role+" "+u.Marker)
	}
	assert.Equal(t, []string{"heading ", "list_item 1.", "list_item ", "list_item 2."}, shown)
}

// A block the store holds in no item has nothing around it.
func TestReviewContainer_ABlockInNoItem(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, _ := containerProject(t, s, wsID)
	require.NoError(t, s.ContentStore.StoreBlocks(t.Context(), projID, "main", []*model.Block{pendingFrBlock("lone", "Alone", "Seul")}))
	stored, err := s.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: projID, Stream: "main"})
	require.NoError(t, err)
	for _, sb := range stored {
		if sb.Block.SourceText() != "Alone" {
			continue
		}
		got := readContainer(t, s, wsID, projID, sb.Block.ID)
		assert.Equal(t, "window", got.Kind)
		assert.Empty(t, got.Title)
		assert.Empty(t, got.ItemName)
		assert.Equal(t, []string{"Alone"}, unitTexts(got))
		assert.Equal(t, sb.Block.ID, got.Focus)
		return
	}
	t.Fatal("the block was not stored")
}

func TestReviewContainer_NeedsATargetLocale(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, ids := containerProject(t, s, wsID)
	rec := deckCall(t, s, s.HandleGetReviewContainer, wsID, projID, ids["Restart."], "u-reviewer", testReviewer, nil, url.Values{})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestReviewContainer_NamesTheLivePreviewOfAComponent(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, ids := containerProject(t, s, wsID)
	ctx := t.Context()
	col := &platstore.Collection{
		ProjectID: projID, Name: "app", Stream: "main",
		PreviewKind: "storybook", PreviewURL: "https://example.org/storybook/",
	}
	require.NoError(t, s.ContentStore.CreateCollection(ctx, col))
	require.NoError(t, s.ContentStore.StoreItem(ctx, projID, "main", &platstore.Item{
		Name: "OfflineLaunch.kbf.json", Format: "txt", ItemType: "file", CollectionID: col.ID,
	}))

	got := readContainer(t, s, wsID, projID, ids["Bowrain keeps trying."])
	assert.Equal(t, col.ID, got.CollectionID)
	require.NotNil(t, got.Preview)
	assert.Equal(t, containerPreview{
		Kind: "storybook", URL: "https://example.org/storybook/", SourceFile: "src/components/OfflineLaunch.tsx",
	}, *got.Preview)
	require.Len(t, got.Units, 3)
	assert.Equal(t, "h-o2", got.Units[1].MessageKey)
	assert.Equal(t, "Bowrain réessaie.", got.Units[1].MessageText)

	// A document's section has no component to run.
	doc := readContainer(t, s, wsID, projID, ids["Restart."])
	assert.Nil(t, doc.Preview)
	assert.Empty(t, doc.Units[1].MessageKey)
}

func TestReviewContainer_CarriesTheTermChecksSpans(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, ids := containerProject(t, s, wsID)
	ctx := t.Context()
	tb, err := s.wsStores.getTerms(ctx, "rc") // the slug deckCall reads under
	require.NoError(t, err)
	for _, c := range []termtypes.Concept{
		{ID: "c-server", Terms: []termtypes.Term{
			{Text: "server", Locale: "en", Status: model.TermPreferred},
			{Text: "serveur", Locale: "fr", Status: model.TermPreferred},
		}},
		{ID: "c-retry", Terms: []termtypes.Term{
			{Text: "try again", Locale: "en", Status: model.TermPreferred},
			{Text: "recommencer", Locale: "fr", Status: model.TermPreferred},
		}},
	} {
		require.NoError(t, tb.AddConcept(ctx, c))
	}

	got := readContainer(t, s, wsID, projID, ids["Bowrain keeps trying."])
	require.Len(t, got.Units, 3)

	// "Can't reach your server" / "Impossible de joindre le serveur"
	server := got.Units[0].Overlays
	require.Len(t, server, 2, "a span over the source and one over the translation")
	assert.Equal(t, string(model.OverlayTerm), server[0].Type)
	assert.Equal(t, "source", server[0].Side)
	require.Len(t, server[0].Spans, 1)
	assert.Equal(t, "server", server[0].Spans[0].Text)
	assert.Equal(t, "c-server", server[0].Spans[0].Props["concept_id"])
	assert.Equal(t, "true", server[0].Spans[0].Props["satisfied"])
	assert.Equal(t, "fr", server[1].Side)
	assert.Equal(t, []string{"serveur"}, spanTexts(server[1]))

	assert.Empty(t, got.Units[1].Overlays, "Bowrain keeps trying.")

	// "Try again" / "Réessayer": the source uses the term and the
	// translation holds no rendering, the term-check violation.
	retry := got.Units[2].Overlays
	require.Len(t, retry, 1)
	assert.Equal(t, "Try again", retry[0].Spans[0].Text)
	assert.Equal(t, "false", retry[0].Spans[0].Props["satisfied"])
}

func spanTexts(o editor.OverlayView) []string {
	var out []string
	for _, s := range o.Spans {
		out = append(out, s.Text)
	}
	return out
}
