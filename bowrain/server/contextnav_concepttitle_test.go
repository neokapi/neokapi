package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// The page of a term has the title from the terms store, also when the content uses
// another spelling. A term that is limited to other projects has the spelling that
// the content uses, and nothing of what the store has for it.
func TestTheTitleOfATermIsFromTheTermsOfTheProject(t *testing.T) {
	h := newContextGraphHarness(t)
	ctx := t.Context()
	require.NoError(t, h.terms.AddConcept(ctx, termtypes.Concept{ID: "c-berth", Terms: []termtypes.Term{
		{Text: "Liegeplatz", Locale: "de", Status: model.TermPreferred},
		{Text: "anchorage", Locale: "en", Status: model.TermDeprecated},
		{Text: "berth", Locale: "en", Status: model.TermPreferred},
	}}))
	elsewhere := termtypes.Concept{ID: "c-ferry", Terms: []termtypes.Term{
		{Text: "ferry", Locale: "en", Status: model.TermDeprecated},
		{Text: "vessel", Locale: "en", Status: model.TermPreferred},
	}}
	termscope.Limit(&elsewhere, "another-project")
	require.NoError(t, h.terms.AddConcept(ctx, elsewhere))
	proj := h.seedProject(t, ctx, "harbour", "docs", "The ferry left its anchorage.")
	h.materialize(t, ctx, proj)

	answer := func(target string, handle func(*echo.Context) error, into any) {
		t.Helper()
		c, rec := h.req(t, target, "")
		c.SetPathValues(echo.PathValues{{Name: "ws", Value: cgWorkspace}, {Name: "id", Value: proj.ID}})
		require.NoError(t, handle(c))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), into))
	}
	titles := map[string]string{"c-berth": "berth", "c-ferry": "ferry"}

	pages := map[string]string{}
	for id := range titles {
		var n contextnav.NeighboursAnswer
		answer("/?node=concept:"+id, h.srv.HandleContextNeighbours, &n)
		assert.Equal(t, 1, n.Subject.Weight, "one block uses it")
		pages[id] = n.Subject.Ref.Label
	}
	assert.Equal(t, titles, pages)

	var lens contextnav.LensSummary
	answer("/?lens=terms", h.srv.HandleContextLens, &lens)
	tiles := map[string]string{}
	for _, tile := range lens.Tiles {
		tiles[tile.Ref.ID] = tile.Ref.Label
	}
	assert.Equal(t, titles, tiles)
}
