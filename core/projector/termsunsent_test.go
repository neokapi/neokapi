package projector_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// unsent reads the changes no remote holds, with the operations named in sent
// counted as held by one.
func unsent(t *testing.T, ws *workspace.Workspace, sent map[string]bool) *projector.UnsentTerms {
	t.Helper()
	pulled, err := ws.PulledOps(t.Context(), key)
	require.NoError(t, err)
	got, err := projector.TermsUnsent(t.Context(), ws, key, pulled, sent)
	require.NoError(t, err)
	return got
}

func termsOps(t *testing.T, ws *workspace.Workspace) map[string]bool {
	t.Helper()
	ops, err := ws.Select(t.Context(), workspace.OpQuery{Project: key, KindPrefix: projector.KindTerms})
	require.NoError(t, err)
	out := map[string]bool{}
	for _, op := range ops {
		out[op.ID] = true
	}
	return out
}

func TestTermsUnsent_Concept(t *testing.T) {
	berth := terms.NormalizedConcept(concept("c-berth", "berth", model.TermPreferred))
	edited := func(edit func(c *termtypes.Concept)) termtypes.Concept {
		c := berth
		edit(&c)
		return c
	}
	put := func(t *testing.T, p *projector.Projector, c termtypes.Concept) {
		t.Helper()
		require.NoError(t, p.Terms().AddConcept(t.Context(), c))
	}
	remove := func(t *testing.T, p *projector.Projector) {
		t.Helper()
		require.NoError(t, p.Terms().DeleteConcept(t.Context(), berth.ID))
	}
	tests := []struct {
		name string
		// write is what the checkout does after a push of the concept.
		write  func(t *testing.T, p *projector.Projector)
		theirs termtypes.Concept
		want   termtypes.Concept
		// removed and both are the marks of the merged concept.
		removed, both bool
	}{
		{
			name:   "no write",
			write:  func(*testing.T, *projector.Projector) {},
			theirs: edited(func(c *termtypes.Concept) { c.Domain = "sea" }),
			want:   edited(func(c *termtypes.Concept) { c.Domain = "sea" }),
		},
		{
			name: "two writes, each of another field",
			write: func(t *testing.T, p *projector.Projector) {
				put(t, p, edited(func(c *termtypes.Concept) { c.Domain = "port" }))
				put(t, p, edited(func(c *termtypes.Concept) { c.Domain, c.Definition = "port", "Where a ship lies." }))
			},
			theirs: edited(func(c *termtypes.Concept) { c.DoNotTranslate = true }),
			want: edited(func(c *termtypes.Concept) {
				c.Domain, c.Definition, c.DoNotTranslate = "port", "Where a ship lies.", true
			}),
		},
		{
			name: "written back to what it was",
			write: func(t *testing.T, p *projector.Projector) {
				put(t, p, edited(func(c *termtypes.Concept) { c.Domain = "port" }))
				put(t, p, berth)
			},
			theirs: berth,
			want:   berth,
		},
		{
			name: "both changed the field, and the log holds no write of theirs",
			write: func(t *testing.T, p *projector.Projector) {
				put(t, p, edited(func(c *termtypes.Concept) { c.Domain, c.Advisory = "port", true }))
			},
			theirs: edited(func(c *termtypes.Concept) { c.Domain = "sea" }),
			want:   edited(func(c *termtypes.Concept) { c.Domain, c.Advisory = "sea", true }),
			both:   true,
		},
		{
			name:   "removed",
			write:  remove,
			theirs: berth, removed: true,
		},
		{
			name:   "removed, and somebody changed it",
			write:  remove,
			theirs: edited(func(c *termtypes.Concept) { c.Domain = "sea" }),
			want:   edited(func(c *termtypes.Concept) { c.Domain = "sea" }),
			both:   true,
		},
		{
			name: "removed and written again",
			write: func(t *testing.T, p *projector.Projector) {
				remove(t, p)
				put(t, p, edited(func(c *termtypes.Concept) { c.Definition = "A place at a quay." }))
			},
			theirs: berth,
			want:   edited(func(c *termtypes.Concept) { c.Definition = "A place at a quay." }),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, ws, _ := open(t)
			put(t, p, berth)
			sent := termsOps(t, ws)
			tt.write(t, p)

			got, err := unsent(t, ws, sent).Merge(tt.theirs)
			require.NoError(t, err)
			assert.Equal(t, []bool{tt.removed, tt.both}, []bool{got.Removed, got.BothChanged})
			if !tt.removed {
				// Each write stamps its own times.
				got.Concept.CreatedAt, got.Concept.UpdatedAt = tt.want.CreatedAt, tt.want.UpdatedAt
				assert.Equal(t, tt.want, terms.NormalizedConcept(got.Concept))
			}

			after, err := unsent(t, ws, termsOps(t, ws)).Merge(tt.theirs)
			require.NoError(t, err)
			assert.Equal(t, projector.MergedConcept{Concept: tt.theirs}, after, "a remote holds every write")
		})
	}
}

// A copy a pull made is the venue's, and no change of the checkout.
func TestTermsUnsent_LeavesOutWhatAPullCopied(t *testing.T) {
	p, ws, _ := open(t)
	require.NoError(t, p.With(projector.Origin{By: projector.OriginPull}).Terms().
		AddConcept(t.Context(), concept("c-berth", "berth", model.TermPreferred)))

	theirs := concept("c-berth", "mooring", model.TermPreferred)
	got, err := unsent(t, ws, nil).Merge(theirs)
	require.NoError(t, err)
	assert.Equal(t, projector.MergedConcept{Concept: theirs}, got)
}

func TestTermsUnsent_Relation(t *testing.T) {
	p, ws, _ := open(t)
	ctx := t.Context()
	same := func(a, b termtypes.ConceptRelation) bool {
		return a.SourceID == b.SourceID && a.TargetID == b.TargetID && a.RelationType == b.RelationType
	}
	rel := termtypes.ConceptRelation{ID: "r-1", SourceID: "c-berth", TargetID: "c-quay", RelationType: graph.LabelRelated}
	require.NoError(t, p.Terms().AddConcept(ctx, concept("c-berth", "berth", model.TermPreferred)))
	require.NoError(t, p.Terms().AddConcept(ctx, concept("c-quay", "quay", model.TermPreferred)))
	require.NoError(t, p.Terms().AddRelation(ctx, rel))
	sent := termsOps(t, ws)
	assert.False(t, unsent(t, ws, sent).KeepsRelation(rel, same), "nothing changed here")

	require.NoError(t, p.Terms().DeleteRelation(ctx, rel.ID))
	assert.True(t, unsent(t, ws, sent).KeepsRelation(rel, same), "removed here")
	other := rel
	other.TargetID = "c-pier"
	assert.False(t, unsent(t, ws, sent).KeepsRelation(other, same), "changed on the venue meanwhile")
	assert.False(t, unsent(t, ws, termsOps(t, ws)).KeepsRelation(rel, same), "a remote holds the removal")
}
