package server

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/platformconfig"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/storekey"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
)

// bulkRoute is one of the three actions that fill a document.
type bulkRoute struct {
	verb string
	// extra is what the body carries beside the document and the language.
	extra   string
	handler func(*Server) echo.HandlerFunc
}

var bulkRoutes = []bulkRoute{
	{"pseudo-translate", "", func(s *Server) echo.HandlerFunc { return s.HandlePseudoTranslate }},
	{"tm-translate", "", func(s *Server) echo.HandlerFunc { return s.HandleMemoryTranslate }},
	{"ai-translate", `,"provider":"demo"`, func(s *Server) echo.HandlerFunc { return s.HandleAITranslate }},
}

// seedTwoDocuments creates a project with two documents, each with texts that
// have a translation, approved and not, and one that has none. The content
// memory has another wording for every text.
func seedTwoDocuments(t *testing.T) (*Server, *bstore.PostgresStore, string) {
	t.Helper()
	srv, cs := newEditorBulkServer(t)
	srv.PlatformConfig = platformconfig.NewInMemoryService(platformconfig.Defaults{}, nil)
	ctx := t.Context()
	proj := &platstore.Project{
		ID: "p-two", Name: "Two", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"fr"}, WorkspaceID: "ws-1",
	}
	require.NoError(t, cs.CreateProject(ctx, proj))

	mk := func(id, source, target string, status model.TargetStatus) *model.Block {
		b := model.NewBlock(id, source)
		b.Translatable = true
		if target != "" {
			b.SetTargetText("fr", target)
			b.StampTargetProvenance("fr", status, model.Origin{Kind: model.OriginHuman})
		}
		return b
	}
	placeholder := mk("a5", "{name}", "", model.TargetStatusNew)
	placeholder.SetTargetRuns("fr", []model.Run{{Ph: &model.PlaceholderRun{ID: "1", Data: "{name}"}}})
	placeholder.StampTargetProvenance("fr", model.TargetStatusTranslated, model.Origin{Kind: model.OriginHuman})
	documents := map[string][]*model.Block{
		"docs/account.md": {
			mk("a1", "Your account", "Mon compte à moi", model.TargetStatusTranslated),
			mk("a2", "Profile", "Mon profil", model.TargetStatusDraft),
			mk("a3", "Sign in", "Connexion approuvée", model.TargetStatusEstablished),
			mk("a4", "Settings", "", model.TargetStatusNew),
			placeholder,
		},
		"docs/billing.md": {
			mk("b1", "Invoices", "Vos factures", model.TargetStatusTranslated),
			mk("b2", "Plans", "Vos forfaits", model.TargetStatusDraft),
			mk("b3", "Seats", "", model.TargetStatusNew),
		},
	}
	tm := memory.NewInMemoryStore()
	for name, blocks := range documents {
		require.NoError(t, cs.StoreItem(ctx, proj.ID, "main", &platstore.Item{Name: name, Format: "md", ItemType: "file"}))
		require.NoError(t, cs.StoreBlocksForItem(ctx, proj.ID, "main", name, blocks))
		for _, b := range blocks {
			require.NoError(t, tm.Add(ctx, memory.Entry{
				ID: "e-" + b.ID,
				Variants: map[model.LocaleID][]model.Run{
					"en": {{Text: &model.TextRun{Text: b.SourceText()}}},
					"fr": {{Text: &model.TextRun{Text: "Mémoire " + b.SourceText()}}},
				},
				HintSrcLang: "en",
			}))
		}
	}
	srv.wsStores.memoryFactory = func(storekey.Key) memory.Store { return tm }
	return srv, cs, proj.ID
}

// storedTexts reads the blocks of a project as the store holds them, keyed by
// source text.
func storedTexts(t *testing.T, cs *bstore.PostgresStore, pid string) map[string]*venue.StoredBlock {
	t.Helper()
	all, err := cs.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: pid, Stream: "main"})
	require.NoError(t, err)
	out := make(map[string]*venue.StoredBlock, len(all))
	for _, sb := range all {
		out[sb.Block.SourceText()] = sb
	}
	return out
}

// requireUnchanged fails unless the stored text is the one read before: every
// field of the row, and the revision of its French.
func requireUnchanged(t *testing.T, before, after map[string]*venue.StoredBlock, source string) {
	t.Helper()
	require.NotNil(t, before[source], source)
	require.Equal(t, before[source], after[source], "%q is stored as before", source)
	require.Equal(t,
		model.EditionRevision(before[source].Block, model.Variant("fr")),
		model.EditionRevision(after[source].Block, model.Variant("fr")), "the revision of %q", source)
}

// A bulk action fills the texts of the document it is run on that have no
// translation. Everything else in the project stays as it is: the translations
// of that document, approved or not, and all of the other document.
func TestBulkActions_FillTheEmptyTextsOfOneDocument(t *testing.T) {
	for _, route := range bulkRoutes {
		for _, place := range []string{"body", "address"} {
			t.Run(route.verb+"/"+place, func(t *testing.T) {
				srv, cs, pid := seedTwoDocuments(t)
				before := storedTexts(t, cs, pid)

				path := "/api/v1/acme/" + pid + "/actions/main/" + route.verb
				body := `{"item":"docs/account.md","target_locale":"fr"` + route.extra + `}`
				if place == "address" {
					path += "?item=" + url.QueryEscape("docs/account.md")
					body = `{"target_locale":"fr"` + route.extra + `}`
				}
				rec, err := editorCall(t, srv, http.MethodPost, pid, path, body, route.handler(srv))
				require.NoError(t, err)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				stats := decodeJSON[TranslationStatsResponse](t, rec)
				assert.Equal(t, 5, stats.TotalBlocks, "the texts of the document")
				assert.Equal(t, 1, stats.FilledBlocks)
				assert.Equal(t, 4, stats.KeptBlocks, "left because they have a translation")
				assert.Equal(t, 5, stats.TranslatedBlocks)

				after := storedTexts(t, cs, pid)
				filled := after["Settings"].Block
				assert.NotEmpty(t, filled.TargetText("fr"))
				assert.Equal(t, model.TargetStatusDraft, targetStatusOf(t, filled, "fr"))
				for source := range before {
					if source != "Settings" {
						requireUnchanged(t, before, after, source)
					}
				}
			})
		}
	}
}

// A request that holds no document is refused, and writes nothing. A block
// query with no item reads the whole project.
func TestBulkActions_RefuseARequestWithoutADocument(t *testing.T) {
	for _, route := range bulkRoutes {
		t.Run(route.verb, func(t *testing.T) {
			srv, cs, pid := seedTwoDocuments(t)
			before := storedTexts(t, cs, pid)

			rec, err := editorCall(t, srv, http.MethodPost, pid,
				"/api/v1/acme/"+pid+"/actions/main/"+route.verb,
				`{"target_locale":"fr"`+route.extra+`}`, route.handler(srv))
			require.NoError(t, err)
			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Equal(t, "Choose a document. This action fills one document at a time.",
				decodeJSON[ErrorResponse](t, rec).Error)
			assert.Equal(t, before, storedTexts(t, cs, pid))
		})
	}
}

// A document whose texts all have a translation is left alone, and AI translate
// calls no provider: the request below holds one the server does not have.
func TestBulkActions_ADocumentWithEveryTranslationIsLeftAlone(t *testing.T) {
	srv, cs, pid := seedTwoDocuments(t)
	writeTargetText(t, cs, pid, storedTexts(t, cs, pid)["Settings"].Block.ID, "fr", "Mes réglages")
	before := storedTexts(t, cs, pid)

	rec, err := editorCall(t, srv, http.MethodPost, pid,
		"/api/v1/acme/"+pid+"/actions/main/ai-translate",
		`{"item":"docs/account.md","target_locale":"fr","provider":"no-such-provider"}`, srv.HandleAITranslate)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	stats := decodeJSON[TranslationStatsResponse](t, rec)
	assert.Equal(t, 0, stats.FilledBlocks)
	assert.Equal(t, 5, stats.KeptBlocks)
	assert.Equal(t, before, storedTexts(t, cs, pid))
}

// A target with no wording is not a translation, so a bulk action may fill it.
func TestHasWording(t *testing.T) {
	b := model.NewBlock("t1", "Hello")
	assert.False(t, hasWording(b, "fr"), "no target")
	b.SetTargetText("fr", "")
	assert.False(t, hasWording(b, "fr"), "an empty target")
	b.SetTargetText("fr", "Bonjour")
	assert.True(t, hasWording(b, "fr"))
	assert.False(t, hasWording(b, "de"), "another language")
	b.SetTargetRuns("fr", []model.Run{{Ph: &model.PlaceholderRun{ID: "1", Data: "{name}"}}})
	assert.True(t, hasWording(b, "fr"), "a placeholder alone")
}
