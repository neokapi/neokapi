package server

import (
	"context"
	"testing"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// linkTestServer wires a server whose workspace terms is a fresh in-memory
// store, so promoteRuleToTerms runs with no PostgreSQL. ContentStore is left nil,
// so the source locale defaults to English (the resolution-from-project path is
// covered by TestFirstWorkspaceSourceLocale).
func linkTestServer(t *testing.T) *Server {
	t.Helper()
	srv := shutdownOnCleanup(t, NewServer(DefaultConfig()))
	srv.wsStores.termsFactory = func() terms.Store {
		return &testTermStore{terms.NewInMemoryStore()}
	}
	return srv
}

func eventTypes(events []knowledge.MergeEvent) []knowledge.EventType {
	out := make([]knowledge.EventType, len(events))
	for i, e := range events {
		out[i] = e.Type
	}
	return out
}

// A promoted term joins the concept of its replacement as a forbidden term, so
// the rule the terms store states names what to write instead.
func TestPromoteRuleToTerms_JoinsTheReplacementsConcept(t *testing.T) {
	srv := linkTestServer(t)
	ctx := context.Background()
	const wsSlug, wsID = "acme", "ws-acme"

	changed, conceptID, events, err := srv.promoteRuleToTerms(ctx, wsSlug, wsID,
		coreprofile.SuggestedRule{Term: "utilize", Replacement: "use", CorrectionCount: 4})
	require.NoError(t, err)
	require.True(t, changed)
	require.NotEmpty(t, conceptID)
	assert.Equal(t, []knowledge.EventType{knowledge.EventConceptCreated}, eventTypes(events))

	tb, err := srv.wsStores.getTerms(t.Context(), wsSlug)
	require.NoError(t, err)
	c, ok, err := tb.GetConcept(ctx, conceptID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "4", c.Properties[terms.PropPromotedFrom])

	rules := workspaceWordRulesFor(t, srv, wsSlug)
	require.Len(t, rules, 1)
	assert.Equal(t, "utilize", rules[0].Term)
	assert.Equal(t, "use", rules[0].Replacement)
	assert.Equal(t, conceptID, rules[0].ConceptID)

	// Promoting it again changes nothing and announces nothing.
	changed, _, events, err = srv.promoteRuleToTerms(ctx, wsSlug, wsID,
		coreprofile.SuggestedRule{Term: "utilize", Replacement: "use", CorrectionCount: 4})
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Empty(t, events)

	// A second term with the same replacement joins the same concept.
	changed, second, events, err := srv.promoteRuleToTerms(ctx, wsSlug, wsID,
		coreprofile.SuggestedRule{Term: "leverage", Replacement: "use"})
	require.NoError(t, err)
	require.True(t, changed)
	assert.Equal(t, conceptID, second)
	assert.Equal(t, []knowledge.EventType{knowledge.EventConceptUpdated}, eventTypes(events))

	// Demoting removes the term again.
	demoted, err := srv.demoteRuleFromTerms(ctx, wsSlug, wsID, "utilize")
	require.NoError(t, err)
	assert.True(t, demoted)
	rules = workspaceWordRulesFor(t, srv, wsSlug)
	require.Len(t, rules, 1)
	assert.Equal(t, "leverage", rules[0].Term)
}

func TestPromoteRuleToTerms_EmptyTermIsNoop(t *testing.T) {
	srv := linkTestServer(t)
	changed, id, events, err := srv.promoteRuleToTerms(context.Background(), "acme", "ws-acme",
		coreprofile.SuggestedRule{Term: "  "})
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Empty(t, id)
	assert.Empty(t, events)
}

func TestPromoteRuleToTerms_UsesProjectSourceLocale(t *testing.T) {
	srv := linkTestServer(t)
	srv.ContentStore = &fakeProjectContentStore{projects: []*platstore.Project{
		{ID: "p1", WorkspaceID: "ws-acme", DefaultSourceLanguage: "de"},
	}}
	ctx := context.Background()

	_, conceptID, _, err := srv.promoteRuleToTerms(ctx, "acme", "ws-acme", coreprofile.SuggestedRule{Term: "nutzen"})
	require.NoError(t, err)

	tb, err := srv.wsStores.getTerms(t.Context(), "acme")
	require.NoError(t, err)
	c, ok, err := tb.GetConcept(ctx, conceptID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, c.Terms, 1)
	assert.Equal(t, model.LocaleID("de"), c.Terms[0].Locale, "the term takes the project's source locale")
	assert.Equal(t, model.TermForbidden, c.Terms[0].Status)
}

// A starter pack's terms land in the terms store: a rule naming a term as a
// forbidden term (a competitor's name, or advisory, when the rule says so), a
// rule naming only a replacement as a preferred term, a name to keep as a
// preferred term with the do-not-translate marking. Each term lands with its
// forms, those of a replacement on the preferred term.
func TestLandWordRules_WritesThePacksTerms(t *testing.T) {
	srv := linkTestServer(t)
	ctx := context.Background()

	n, err := srv.landWordRules(ctx, "acme", "ws-acme", []coreprofile.TermRule{
		{Term: "utilize", Forms: []string{"utilizes"}, Replacement: "use", ReplacementForms: []string{"uses"}},
		{Term: "Globex", Competitor: true},
		{Term: "simply", Advisory: true},
		{Replacement: "workspace", ReplacementForms: []string{"workspaces"}},
		{Term: "Acme Cloud", DoNotTranslate: true},
		{Term: "kapi", DoNotTranslate: true, Exact: true},
		{Term: "client", Replacement: "guest", Exact: true},
	})
	require.NoError(t, err)
	assert.Equal(t, 7, n)

	byTerm := map[string]coreprofile.TermRule{}
	for _, r := range workspaceWordRulesFor(t, srv, "acme") {
		byTerm[r.Term] = r
	}
	assert.Equal(t, "use", byTerm["utilize"].Replacement)
	assert.Equal(t, []string{"utilizes"}, byTerm["utilize"].Forms)
	assert.Equal(t, []string{"uses"}, byTerm["utilize"].ReplacementForms)
	assert.True(t, byTerm["Globex"].Competitor)
	assert.True(t, byTerm["simply"].Advisory)

	tb, err := srv.wsStores.getTerms(t.Context(), "acme")
	require.NoError(t, err)
	concepts, err := tb.Concepts(ctx)
	require.NoError(t, err)
	ci := terms.IndexOfTerm(concepts, "workspace", "en")
	require.GreaterOrEqual(t, ci, 0, "a preferred form lands as a preferred term")
	workspace := concepts[ci].Terms[terms.TermIndex(&concepts[ci], "workspace", "en")]
	assert.Equal(t, model.TermPreferred, workspace.Status)
	assert.Equal(t, []string{"workspaces"}, workspace.Forms)

	assert.NotContains(t, byTerm, "Acme Cloud", "a name to keep is no word to avoid")
	ci = terms.IndexOfTerm(concepts, "Acme Cloud", "en")
	require.GreaterOrEqual(t, ci, 0)
	assert.True(t, concepts[ci].DoNotTranslate)
	assert.Equal(t, model.TermPreferred, concepts[ci].Terms[0].Status)

	assert.True(t, byTerm["client"].Exact)
	assert.False(t, byTerm["utilize"].Exact)
	ci = terms.IndexOfTerm(concepts, "kapi", "en")
	require.GreaterOrEqual(t, ci, 0)
	assert.True(t, concepts[ci].DoNotTranslate)
	assert.Equal(t, model.TermPreferred, concepts[ci].Terms[0].Status)
	assert.True(t, concepts[ci].Terms[0].Exact)
	for _, u := range terms.UnlistedEnglishForms(concepts) {
		assert.NotContains(t, []string{"kapi", "client"}, u.Term, "no other form is proposed")
	}

	// Landing the same rules again changes nothing.
	n, err = srv.landWordRules(ctx, "acme", "ws-acme", []coreprofile.TermRule{{Term: "utilize", Replacement: "use"}})
	require.NoError(t, err)
	assert.Zero(t, n)
}

// Each word rule lands with its own marking and scope: two rules naming one
// replacement keep their own advisory marking, and a rule scoped to prose
// keeps the scope on its concept. Landing them again changes nothing.
func TestLandWordRules_KeepsEachRulesMarkingAndScope(t *testing.T) {
	srv := linkTestServer(t)
	ctx := context.Background()
	rules := []coreprofile.TermRule{
		{Term: "utilize", Replacement: "use"},
		{Term: "leverage", Replacement: "use", Advisory: true},
		{Term: "synergy", Replacement: "cooperation", Scope: coreprofile.ScopeProse},
	}
	_, err := srv.landWordRules(ctx, "acme", "ws-acme", rules)
	require.NoError(t, err)

	byTerm := map[string]coreprofile.TermRule{}
	for _, r := range workspaceWordRulesFor(t, srv, "acme") {
		byTerm[r.Term] = r
	}
	assert.False(t, byTerm["utilize"].Advisory)
	assert.True(t, byTerm["leverage"].Advisory)
	assert.Equal(t, "use", byTerm["leverage"].Replacement)
	assert.Equal(t, coreprofile.ScopeProse, byTerm["synergy"].Scope)

	n, err := srv.landWordRules(ctx, "acme", "ws-acme", rules)
	require.NoError(t, err)
	assert.Zero(t, n)
}

func TestFirstWorkspaceSourceLocale(t *testing.T) {
	ctx := context.Background()
	ps := &fakeProjectContentStore{projects: []*platstore.Project{
		{ID: "other", WorkspaceID: "ws-other", DefaultSourceLanguage: "fr"},
		{ID: "blank", WorkspaceID: "ws-acme", DefaultSourceLanguage: ""},
		{ID: "match", WorkspaceID: "ws-acme", DefaultSourceLanguage: "de"},
	}}

	assert.Equal(t, model.LocaleID("de"), firstWorkspaceSourceLocale(ctx, ps, "ws-acme"),
		"first matching project with a declared source language wins")
	assert.Equal(t, model.LocaleID(""), firstWorkspaceSourceLocale(ctx, ps, "ws-none"),
		"no matching project yields the empty locale (caller falls back)")
	assert.Equal(t, model.LocaleID(""), firstWorkspaceSourceLocale(ctx, ps, ""),
		"an empty workspace reads no other workspace's projects")
}

// fakeProjectContentStore is a minimal store.ContentStore that serves a fixed
// project list; every other method is an unused no-op. It lets the locale
// resolver run without a real PostgreSQL content store.
type fakeProjectContentStore struct {
	platstore.ContentStore
	projects []*platstore.Project
}

func (f *fakeProjectContentStore) ListWorkspaceProjects(_ context.Context, workspaceID string) ([]*platstore.Project, error) {
	var out []*platstore.Project
	for _, p := range f.projects {
		if p.WorkspaceID == workspaceID {
			out = append(out, p)
		}
	}
	return out, nil
}

// Close overrides the nil embedded interface so Server.Shutdown (registered
// by shutdownOnCleanup) does not panic when this fake is installed.
func (f *fakeProjectContentStore) Close() error { return nil }
