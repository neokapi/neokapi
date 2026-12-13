package contextop_test

import (
	"testing"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolve_CandidatesAnswerInTheirOwnProject(t *testing.T) {
	here := contextop.Record{
		ID: "1", Seq: 1, Project: "prj_docs", Kind: contextop.KindObserve,
		Subject: termRule("utilise", "use", false), Status: optypes.StatusSuggested,
		Scope: contextop.Scope{Level: contextop.LevelProject},
	}
	elsewhere := contextop.Record{
		ID: "2", Seq: 2, Project: "prj_web", Kind: contextop.KindObserve,
		Subject: termRule("leverage", "use", false), Status: optypes.StatusSuggested,
		Scope: contextop.Scope{Level: contextop.LevelProject},
	}
	widened := contextop.Record{
		ID: "3", Seq: 3, Project: "prj_web", Kind: contextop.KindObserve,
		Subject: termRule("synergy", "fit", false), Status: optypes.StatusSuggested,
		Scope: contextop.Scope{Level: contextop.LevelWorkspace},
	}

	got := contextop.Resolve([]contextop.Record{here, elsewhere, widened}, nil,
		contextop.ResolveRequest{Project: "prj_docs"})
	assert.Equal(t, []string{"synergy", "utilise"}, termsOf(got.Advisory),
		"this project's candidates and the widened ones, and nobody else's")
	assert.Empty(t, got.Binding)
}

func TestResolve_OnlyCandidatesAdvise(t *testing.T) {
	tests := []struct {
		status   optypes.Status
		advisory bool
	}{
		{optypes.StatusSuggested, true},
		{optypes.StatusEstablished, false},
		{optypes.StatusDropped, false},
		{optypes.StatusReset, false},
	}
	for _, tt := range tests {
		t.Run(string(tt.status), func(t *testing.T) {
			r := contextop.Record{
				ID: "1", Seq: 1, Project: "prj_docs", Kind: contextop.KindObserve,
				Subject: termRule("utilise", "use", false), Status: tt.status,
			}
			got := contextop.Resolve([]contextop.Record{r}, nil, contextop.ResolveRequest{Project: "prj_docs"})
			assert.Equal(t, tt.advisory, len(got.Advisory) == 1,
				"a confirmed rule lives in the project's own store, and a discarded or reverted one answers nowhere")
		})
	}
}

func TestResolve_ScopeCoordinatesNarrowWhereARuleAnswers(t *testing.T) {
	scoped := contextop.Record{
		ID: "1", Seq: 1, Project: "prj_docs", Kind: contextop.KindObserve,
		Subject: termRule("utilise", "use", false), Status: optypes.StatusSuggested,
		Scope: contextop.Scope{
			Level:       contextop.LevelProject,
			Coordinates: map[string]string{"brand": "northsea", "mode": "reference"},
		},
	}
	tests := []struct {
		name  string
		point map[string]string
		want  int
	}{
		{"the same point", map[string]string{"brand": "northsea", "mode": "reference"}, 1},
		{"a finer point under it", map[string]string{"brand": "northsea", "mode": "reference", "channel": "docs"}, 1},
		{"another mode", map[string]string{"brand": "northsea", "mode": "tutorial"}, 0},
		{"another brand", map[string]string{"brand": "acme", "mode": "reference"}, 0},
		{"a point that names neither axis", nil, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := contextop.Resolve([]contextop.Record{scoped}, nil,
				contextop.ResolveRequest{Project: "prj_docs", Coordinates: tt.point})
			assert.Len(t, got.Advisory, tt.want)
		})
	}
}

func TestResolve_TheProjectsOwnTermsHideAWidenedRule(t *testing.T) {
	widened := []contextop.WidenedRule{
		{Operation: "1", Subject: termRule("utilise", "use", false)},
		{Operation: "2", Subject: termRule("leverage", "use", false)},
	}

	all := contextop.Resolve(nil, widened, contextop.ResolveRequest{Project: "prj_docs"})
	assert.Equal(t, []string{"leverage", "utilise"}, termsOf(all.Binding))

	narrowed := contextop.Resolve(nil, widened, contextop.ResolveRequest{
		Project: "prj_docs", Held: []string{"Utilise"},
	})
	assert.Equal(t, []string{"leverage"}, termsOf(narrowed.Binding),
		"the project has its own decision about that word, and the most specific answer wins")
}

func TestResolve_TheLatestStatementAboutATermAnswers(t *testing.T) {
	older := contextop.Record{
		ID: "1", Seq: 1, Project: "prj_docs", Kind: contextop.KindObserve,
		Subject: termRule("utilise", "use", false), Status: optypes.StatusSuggested,
	}
	newer := contextop.Record{
		ID: "2", Seq: 2, Project: "prj_docs", Kind: contextop.KindObserve,
		Subject: termRule("utilise", "employ", false), Status: optypes.StatusSuggested,
	}
	got := contextop.Resolve([]contextop.Record{older, newer}, nil, contextop.ResolveRequest{Project: "prj_docs"})
	require.Len(t, got.Advisory, 1, "one rule per term")
	assert.Equal(t, "employ", got.Advisory[0].Replacement)
}

func TestResolution_RuleSetsMarkCandidatesAdvisory(t *testing.T) {
	resolution := contextop.Resolution{
		Binding:  []profile.TermRule{{Term: "leverage", Replacement: "use"}},
		Advisory: []profile.TermRule{{Term: "utilise", Replacement: "use"}},
	}
	sets := resolution.RuleSets()
	require.Len(t, sets, 2)
	assert.False(t, sets[0].Suggested, "a widened rule binds")
	assert.True(t, sets[1].Suggested, "a candidate is reported")

	hits := profile.MatchTermRulesInText(sets, "we leverage and utilise it")
	require.Len(t, hits, 2)
	byTerm := map[string]profile.VocabHit{}
	for _, h := range hits {
		byTerm[h.Term] = h
	}
	assert.True(t, byTerm["leverage"].Fails, "a binding rule fails")
	assert.False(t, byTerm["utilise"].Fails, "a candidate reports and never fails")
	assert.True(t, byTerm["utilise"].Suggested)

	findings := profile.HitsToFindings(hits, "we leverage and utilise it", nil)
	require.Len(t, findings, 2)
	for _, f := range findings {
		if f.Suggested {
			assert.Contains(t, f.Message, "Suggested rule")
			assert.False(t, f.Fails)
		}
	}

	assert.True(t, contextop.Resolution{}.Empty())
	assert.False(t, resolution.Empty())
}

func TestWidenAndNarrow(t *testing.T) {
	ctx := t.Context()
	ws := openWorkspace(t)

	r := contextop.Record{
		ID: "7", Seq: 7, Project: "prj_docs", Kind: contextop.KindObserve,
		Subject: termRule("utilise", "use", false), Status: optypes.StatusEstablished,
		Scope: contextop.Scope{Level: contextop.LevelWorkspace},
	}
	require.NoError(t, contextop.Widen(ctx, ws, r))

	held, err := contextop.WidenedRules(ctx, ws)
	require.NoError(t, err)
	require.Len(t, held, 1)
	assert.Equal(t, "7", held[0].Operation)
	assert.Equal(t, "prj_docs", string(held[0].Project), "provenance survives widening")
	rule, ok := held[0].Subject.Rule()
	require.True(t, ok)
	assert.Equal(t, "utilise", rule.Term)

	// Another project's operation 7 is a different rule.
	other := r
	other.Project = "prj_web"
	other.Subject = termRule("leverage", "use", false)
	require.NoError(t, contextop.Widen(ctx, ws, other))
	held, err = contextop.WidenedRules(ctx, ws)
	require.NoError(t, err)
	assert.Len(t, held, 2, "the project goes in the key, so two projects' operation 7 are two rules")

	require.NoError(t, contextop.Narrow(ctx, ws, "prj_docs", "7"))
	held, err = contextop.WidenedRules(ctx, ws)
	require.NoError(t, err)
	require.Len(t, held, 1)
	assert.Equal(t, "prj_web", string(held[0].Project))

	assert.Error(t, contextop.Widen(ctx, ws, contextop.Record{
		ID: "8", Subject: optypes.Subject{Kind: optypes.SubjectNote, Text: "a fact"},
	}), "a note states no rule to widen")
}

func termsOf(rules []profile.TermRule) []string {
	out := make([]string, 0, len(rules))
	for _, r := range rules {
		out = append(out, r.Term)
	}
	return out
}

// A kept rule lands in the terms store, which folds case, so its forms that
// differ from the form to use only in case are enforced from the log: kept, it
// avoids what it avoided as a suggestion.
func TestResolve_KeptRuleEnforcesTheFormsTheStoreCannotHold(t *testing.T) {
	rule := contextop.ObservedRule("Quickcast", []string{"Quick cast"})
	kept := contextop.Record{
		ID: "1", Seq: 1, Project: "prj_docs", Kind: contextop.KindObserve,
		Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &rule},
		Status:  optypes.StatusEstablished, Established: true,
		Scope: contextop.Scope{Level: contextop.LevelProject},
	}
	got := contextop.Resolve([]contextop.Record{kept}, nil, contextop.ResolveRequest{Project: "prj_docs"})
	require.Len(t, got.Binding, 1)
	assert.Equal(t, "QuickCast", got.Binding[0].Term)
	assert.Empty(t, got.Binding[0].Forms)
	assert.True(t, got.Binding[0].MatchesCase(), "the form to use itself never matches")
	assert.Empty(t, got.Advisory)

	plain := contextop.ObservedRule("use", []string{"utilise"})
	kept.Subject = optypes.Subject{Kind: optypes.SubjectTerm, Term: &plain}
	got = contextop.Resolve([]contextop.Record{kept}, nil, contextop.ResolveRequest{Project: "prj_docs"})
	assert.Empty(t, got.Binding, "the store holds every form of this rule")
}
