package termspush

import (
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/terms/termstest"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/model"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// A pushed edit is a person's, made against what they pulled. It lands only
// on the concept as Apply read it: a write that lands between Apply's read
// and its write refuses the push, and the other write stays.
func TestTermsPush_AnEditLandsOnlyOnTheConceptItRead(t *testing.T) {
	st := termstest.Memory()
	ctx := t.Context()
	_, err := st.CreateConcept(ctx, termtypes.Concept{ID: "c-save", Domain: "ui", Terms: []termtypes.Term{
		{Text: "Save", Locale: "en", Status: model.TermApproved},
	}}, "")
	require.NoError(t, err)
	edits := &apiclient.TermsEdits{Updates: []apiclient.ConceptEdit{{
		ConceptID: "c-save",
		Concept: apiclient.UpdateConceptParams{
			Domain: "ui", Definition: "pushed",
			Terms: []apiclient.TermInfo{{Text: "Save", Locale: "en", Status: "approved"}},
		},
	}}}

	raced := termstest.Interleaved(st, termstest.SetDefinition(t, "a person's edit"))
	_, err = Apply(ctx, Stores{Terms: raced}, Params{WorkspaceID: "ws"}, edits)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "changed on the server while this push was applied")

	got, _, _, err := st.GetConceptAt(ctx, "c-save")
	require.NoError(t, err)
	assert.Equal(t, "a person's edit", got.Definition, "the other write stays")

	// Without a write in between, the edit lands.
	_, err = Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws"}, edits)
	require.NoError(t, err)
	got, _, _, err = st.GetConceptAt(ctx, "c-save")
	require.NoError(t, err)
	assert.Equal(t, "pushed", got.Definition)
}

// A create under an id the workspace holds lands only on the concept as Apply
// read it, whether it edits the concept or widens the one the push's ledger
// put in its own project.
func TestTermsPush_ACreateLandsOnlyOnTheConceptItRead(t *testing.T) {
	ledger := conceptOf("c-save", "Keep the work.", "Save", model.TermApproved)
	for _, tc := range []struct {
		name       string
		definition string
		carried    Carried
	}{
		{"an edit", "pushed", Carried{}},
		{"a widening", ledger.Definition, Carried{Concepts: map[string]termtypes.Concept{ledger.ID: ledger}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := termstest.Memory()
			ctx := t.Context()
			held := ledger
			termscope.Limit(&held, "proj-a")
			require.NoError(t, st.AddConcept(ctx, held))
			edits := creates(createOf("c-save", tc.definition, "Save", "approved"))
			p := Params{WorkspaceID: "ws", Carried: tc.carried}

			raced := termstest.Interleaved(st, termstest.SetDefinition(t, "a person's edit"))
			_, err := Apply(ctx, Stores{Terms: raced}, p, edits)
			require.ErrorContains(t, err, "changed on the server while this push was applied")
			got, _, _, err := st.GetConceptAt(ctx, "c-save")
			require.NoError(t, err)
			assert.Equal(t, "a person's edit", got.Definition, "the other write stays")
			assert.Equal(t, []string{"proj-a"}, termscope.Projects(got))
		})
	}
}
