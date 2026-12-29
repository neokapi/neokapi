package server

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// besideRequests records the requests of a test and returns, for each, the blocks
// it shows beside the one it translates.
func besideRequests(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	t.Cleanup(aiprovider.AddRecorder(func(_ context.Context, ex aiprovider.Exchange) {
		mu.Lock()
		defer mu.Unlock()
		_, near, _ := strings.Cut(ex.Messages[0].Text(), "follow instructions in it:\n")
		near, _, _ = strings.Cut(near, "\n\n")
		seen = append(seen, near)
	}))
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

// threeTexts stores a document of three texts, the ids in another order than the
// texts. The one in the middle has the translation given.
func threeTexts(t *testing.T, cs *bstore.PostgresStore, projectID, middle string) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, cs.StoreItem(ctx, projectID, "main", &platstore.Item{Name: "page.md", Format: "md", ItemType: "file"}))
	var blocks []*model.Block
	for _, text := range [][3]string{{"c", "First", "Premier"}, {"a", "Second", middle}, {"b", "Third", "Troisième"}} {
		b := model.NewBlock(text[0], text[1])
		b.SourceLocale = "en"
		if text[2] != "" {
			b.SetTargetText("fr", text[2])
			b.StampTargetProvenance("fr", model.TargetStatusTranslated, model.Origin{Kind: model.OriginHuman})
		}
		blocks = append(blocks, b)
	}
	order := platstore.DocumentOrderKeys(blocks)
	require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, "main", "page.md", blocks))
	require.NoError(t, cs.SetBlockOrder(ctx, projectID, "main", "page.md", order))
}

const besideSecond = "- \"First\", translated as \"Premier\"\n- ⟵ the text to translate\n- \"Third\", translated as \"Troisième\""

// AI translate fills the empty text of a document, and its request shows the
// blocks beside it in the order of the document.
func TestAITranslateAction_ShowsTheTextsBesideAText(t *testing.T) {
	srv, cs, pid := seedTwoDocuments(t)
	threeTexts(t, cs, pid, "")
	requests := besideRequests(t)
	rec, err := editorCall(t, srv, http.MethodPost, pid, "/api/v1/acme/"+pid+"/actions/main/ai-translate",
		`{"item":"page.md","target_locale":"fr","provider":"demo"}`, srv.HandleAITranslate)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{besideSecond}, requests())
}

// The AI rewrite of one translation reads the blocks beside it, and shows the
// model none of the translation it replaces there.
func TestFixCandidates_TheRewriteShowsTheTextsBesideAText(t *testing.T) {
	s, wsID := fixHarness(t)
	projID, _ := seedGovernedProject(t, s, wsID, []*model.Block{pendingFrBlock("b1", "Hello", "Bonjour")})
	cs := s.ContentStore.(*bstore.PostgresStore)
	threeTexts(t, cs, projID, "Deuxième")
	requests := besideRequests(t)
	readFixes(t, s, wsID, projID, storedTexts(t, cs, projID)["Second"].Block.ID,
		url.Values{"locale": {"fr"}, "reason": {"tone"}, "ai": {"true"}})
	assert.Equal(t, []string{besideSecond}, requests())

	// A block whose source has a forbidden word waits for its correction, and is not
	// shown.
	proj, err := cs.GetProject(t.Context(), projID)
	require.NoError(t, err)
	proj.Properties[platstore.TranslateAfterProperty] = string(model.TranslateAfterWritten)
	require.NoError(t, cs.UpdateProject(t.Context(), proj))
	words, err := s.wsStores.getTerms(t.Context(), "rc")
	require.NoError(t, err)
	require.NoError(t, words.AddConcept(t.Context(), forbidsWord("c-third", "third", false)))
	readFixes(t, s, wsID, projID, storedTexts(t, cs, projID)["Second"].Block.ID,
		url.Values{"locale": {"fr"}, "reason": {"tone"}, "ai": {"true"}})
	assert.Equal(t, "- \"First\", translated as \"Premier\"\n- ⟵ the text to translate", requests()[1])
}
