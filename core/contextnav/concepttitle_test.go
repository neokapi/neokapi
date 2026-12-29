package contextnav

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextgraph"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// usesOfTerms has the term uses of a project.
type usesOfTerms []*graph.Edge

func (u usesOfTerms) EdgesOf(_ context.Context, node string, dir graph.Direction, labels ...string) ([]*graph.Edge, error) {
	var out []*graph.Edge
	for _, e := range u {
		if (dir == graph.Outgoing && e.Source == node) || (dir == graph.Incoming && e.Target == node) {
			out = append(out, e)
		}
	}
	return out, nil
}

// The title of a term is its preferred spelling in the source language, on its own
// page and beside another term, whatever spelling and language the blocks use.
func TestTheTitleOfATermIsInTheSourceLanguage(t *testing.T) {
	store := terms.NewInMemoryStore()
	for _, c := range []termtypes.Concept{
		{ID: "c-berth", Terms: []termtypes.Term{
			{Text: "Liegeplatz", Locale: "de", Status: model.TermPreferred},
			{Text: "anchorage", Locale: "en", Status: model.TermDeprecated},
			{Text: "berth", Locale: "en", Status: model.TermPreferred},
		}},
		{ID: "c-ship", Terms: []termtypes.Term{
			{Text: "Schiff", Locale: "de", Status: model.TermPreferred},
			{Text: "vessel", Locale: "en", Status: model.TermPreferred},
		}},
		{ID: "c-hafen", Terms: []termtypes.Term{{Text: "Hafen", Locale: "de", Status: model.TermPreferred}}},
	} {
		require.NoError(t, store.AddConcept(t.Context(), c))
	}
	scope := contextgraph.Scope{Project: "p"}
	var uses usesOfTerms
	for concept, term := range map[string]string{"c-berth": "Liegeplatz", "c-ship": "Schiff", "c-hafen": "Hafen", "c-gone": "Kai"} {
		e := contextgraph.UsesTermEdge(scope, contextgraph.UsesTerm{
			ContentKey: "b1", ConceptID: concept, Term: term, TermLocale: "de", Status: string(model.TermPreferred), Locale: "de", Count: 1,
		})
		uses = append(uses, &e)
	}
	src := Sources{Scope: scope, Graph: uses, SourceLocale: "en"}

	title := func(concept string) string {
		ans, err := Neighbours(t.Context(), src, NeighboursRequest{Node: Ref{Kind: KindConcept, ID: concept}, Relation: "used_with"})
		require.NoError(t, err)
		return ans.Subject.Ref.Label
	}
	assert.Equal(t, "Liegeplatz", title("c-berth"), "without a terms store, the spelling that a block uses")

	src.Concepts = store
	assert.Equal(t, "berth", title("c-berth"))
	assert.Equal(t, "Hafen", title("c-hafen"), "a term without a spelling in the source language")
	assert.Equal(t, "Kai", title("c-gone"), "a term that the store does not have")

	ans, err := Neighbours(t.Context(), src, NeighboursRequest{Node: Ref{Kind: KindConcept, ID: "c-berth"}, Relation: "used_with"})
	require.NoError(t, err)
	require.Len(t, ans.Shelves, 1)
	var beside []string
	for _, it := range ans.Shelves[0].Items {
		beside = append(beside, it.Ref.Label)
	}
	assert.ElementsMatch(t, []string{"vessel", "Hafen", "Kai"}, beside)
}
