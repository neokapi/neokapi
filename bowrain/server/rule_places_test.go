package server

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/host/screens/screentypes"
)

// ownPlaceRecipe is the parity project's kapi.yaml with one file of docs at a
// place of its own.
const ownPlaceRecipe = `version: v1
id: prj_decideparityaaaaaaaa
name: decide-parity
defaults:
  source_language: en
  coordinates:
    brand: acme
collections:
  - name: docs
    source_only: true
    coordinates:
      surface: docs
    content:
      - path: "docs/b.md"
        coordinates:
          surface: reference
      - path: "docs/*.md"
  - name: help
    source_only: true
    coordinates:
      surface: help
    content:
      - path: "help/*.md"
`

// A file can have a place of its own inside its collection. A rule for that
// place applies to the file, and a rule for the collection's place does not:
// the questions, the kept rules and the review cards say both, and the counts
// read the file at its own place.
func TestRulePlaces_AFileWithAPlaceOfItsOwn(t *testing.T) {
	ctx := t.Context()
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs, _, _ := deckPostgresServer(t, caller)
	pid := seedDecideParity(t, e, cs)

	recipe := filepath.Join(t.TempDir(), project.RecipeFileName)
	require.NoError(t, os.WriteFile(recipe, []byte(ownPlaceRecipe), 0o644))
	settings, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
	require.NoError(t, err)
	doc, digest, err := project.EncodeGovernance(settings)
	require.NoError(t, err)
	require.NoError(t, cs.ApplyPush(ctx, func(tx platstore.PushApplier) error {
		return tx.(platstore.GovernanceWriter).PutProjectGovernance(ctx, &platstore.ProjectGovernance{
			ProjectID: pid, Stream: "main", Digest: digest, Document: doc,
		})
	}))
	// An upload sits at the project's own place, in no collection of the settings.
	uploads := &platstore.Collection{
		ProjectID: pid, Name: "default", Kind: platstore.CollectionUploaded, ItemLabel: "file",
		Stream: "main", IsDefault: true, Owner: "workspace",
	}
	require.NoError(t, cs.CreateCollection(ctx, uploads))
	require.NoError(t, cs.StoreItem(ctx, pid, "main", &platstore.Item{
		Name: "notes.md", Format: "markdown", ItemType: "file", CollectionID: uploads.ID,
	}))
	widget := model.NewBlock("notes.md#0", "One widget.")
	require.NoError(t, cs.StoreBlocksForItem(ctx, pid, "main", "notes.md", []*model.Block{widget}))

	d := newDesktop(t, "prj_decideparityaaaaaaaa")
	d.observeAt(t, "gadget", "widget", map[string]string{"brand": "acme", "surface": "reference"})
	d.observeAt(t, "product", "menu", map[string]string{"brand": "acme", "surface": "print"})
	d.observeAt(t, "page", "Help", map[string]string{"brand": "acme", "surface": "docs"})
	d.observeAt(t, "carry on", "continue", map[string]string{"brand": "acme"})
	r := &routeRemote{h: e, base: "/api/v1/ws/" + pid + "/context/objects"}
	require.NoError(t, r.Put(ctx, d.push(t)...))

	asked := map[string]screentypes.RuleDecisionDTO{}
	for _, q := range readDecideView(t, e, pid).Decisions {
		asked[q.Sentence] = q
	}
	says := func(sentence string) (string, string) {
		require.Contains(t, asked, sentence)
		return asked[sentence].Applies, asked[sentence].Consequence
	}
	applies, consequence := says("Write gadget, not widget.")
	assert.Equal(t, "b.md in docs", applies)
	assert.Equal(t, `If you keep it: "widget" becomes a finding in 1 block. Applies to b.md in docs.`, consequence)
	applies, _ = says("Write product, not menu.")
	assert.Equal(t, "no file of this project", applies)
	applies, consequence = says("Write page, not Help.")
	assert.Equal(t, "a.md in docs", applies)
	assert.Equal(t, `If you keep it: no block uses "Help". Applies to a.md in docs.`, consequence, "the block that writes it is in the file at its own place")
	applies, _ = says("Write carry on, not continue.")
	assert.Equal(t, "the whole project", applies)

	// The suggestions wait for somebody other than the member who sent them.
	caller.userID = "member-b"
	deck := readContextDeck(t, e, pid, "")
	for _, tt := range []struct {
		replacement, term string
		want              *rulesview.Where
	}{
		{"gadget", "widget", &rulesview.Where{Kind: rulesview.WherePart, Groups: []rulesview.WhereGroup{{Name: "docs", Files: []string{"b.md"}}}}},
		{"product", "menu", &rulesview.Where{Kind: rulesview.WhereNowhere}},
		{"carry on", "continue", &rulesview.Where{Kind: rulesview.WhereProject}},
	} {
		assert.Equal(t, tt.want, deckCardWhere(t, deck, termCard(tt.term, tt.replacement)).Where.In, tt.replacement)
	}
	for _, card := range deck.Cards {
		if card.Kind == deckKindVoiceRule || len(card.Where.Coordinates) == 0 {
			assert.Nil(t, card.Where.In, card.Kind)
		}
	}

	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/main/decide",
		ruleDecideRequest{ID: asked["Write gadget, not widget."].ID, Answer: "keep"}, nil))
	var kept []screentypes.KeptRuleDTO
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodGet, pid, "/rules/main/kept", nil, &kept))
	where := map[string]string{}
	for _, k := range kept {
		where[k.Rule] = k.Applies
	}
	assert.Equal(t, "b.md in docs", where["Write gadget, not widget."])
}
