package jobs

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeVoiceStore resolves profiles by ID from a fixed set. Embedding the
// interface means only GetProfile is implemented, the resolution path uses
// nothing else.
type fakeVoiceStore struct {
	coreprofile.Store
	profiles map[string]*coreprofile.VoiceProfile
}

func (f *fakeVoiceStore) GetProfile(_ context.Context, id string) (*coreprofile.VoiceProfile, error) {
	if p, ok := f.profiles[id]; ok {
		return p, nil
	}
	return nil, fmt.Errorf("%w: %s", coreprofile.ErrProfileNotFound, id)
}

// fakeWorkspaceDefault returns a fixed workspace-level default profile ID.
type fakeWorkspaceDefault struct{ id string }

func (f fakeWorkspaceDefault) WorkspaceVoiceProfileID(context.Context, string) (string, error) {
	return f.id, nil
}

// seedConcept adds a concept with a source term and a preferred target term to
// the in-memory terms store. projectID "" is workspace-scoped.
func seedConcept(t *testing.T, tb terms.Terminology, id, projectID, source, target string, targetStatus model.TermStatus) {
	t.Helper()
	ts := []termtypes.Term{
		{Text: source, Locale: "en", Status: model.TermPreferred},
	}
	if target != "" {
		ts = append(ts, termtypes.Term{Text: target, Locale: "fr", Status: targetStatus})
	}
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{
		ID:        id,
		ProjectID: projectID,
		Terms:     ts,
	}))
}

// jobTermRules is the term-rule half of the shared assembly, resolved the way a
// job resolves it: the worker's terms resolver, this job's project, and the
// locale pair under test.
func jobTermRules(ctx context.Context, deps *WorkerDeps, job *TranslationJob, source, target model.LocaleID) ([]coreprofile.TermRule, error) {
	b, err := jobTranslateBinding(ctx, deps, job, nil)
	if err != nil {
		return nil, err
	}
	b.TargetLocale = target
	return b.termRules(ctx, source)
}

// jobConfig is the config a job's drafts are made with.
func jobConfig(t *testing.T, deps *WorkerDeps, job *TranslationJob, proj *store.Project) tools.AITranslateConfig {
	t.Helper()
	b, g, err := jobGoverningContext(t.Context(), deps, job, proj)
	require.NoError(t, err)
	return jobTranslateConfig(t.Context(), job, b, g, nil)
}

// TestResolveJobTermRules_BuildsFromConcepts proves the rule derivation.
// Workspace-scoped concepts and this project's concepts contribute
// source→preferred-target pairs, and other projects' concepts are excluded. A
// concept with no target-locale rendering contributes nothing. A
// project-scoped rendering beats a workspace-scoped one for the same source
// term.
func TestResolveJobTermRules_BuildsFromConcepts(t *testing.T) {
	tb := terms.NewInMemoryStore()
	seedConcept(t, tb, "c1", "", "dashboard", "tableau de bord", model.TermPreferred)
	seedConcept(t, tb, "c2", "proj-1", "berth", "poste d'amarrage", model.TermPreferred)
	seedConcept(t, tb, "c3", "proj-OTHER", "vessel", "navire", model.TermPreferred)
	seedConcept(t, tb, "c4", "", "no-rendering", "", model.TermPreferred)
	// Same source term at both scopes: the project-scoped rendering must win
	// regardless of concept iteration order.
	seedConcept(t, tb, "c5", "", "alert", "alerte", model.TermPreferred)
	seedConcept(t, tb, "c6", "proj-1", "alert", "avis de vigilance", model.TermPreferred)

	deps := &WorkerDeps{
		TermsResolver: TermsResolverFunc(func(workspaceID string) (terms.Terminology, error) {
			assert.Equal(t, "ws-1", workspaceID)
			return tb, nil
		}),
	}
	job := &TranslationJob{ID: "j1", WorkspaceSlug: "acme", WorkspaceID: "ws-1", ProjectID: "proj-1", TargetLocale: "fr"}

	got, err := jobTermRules(t.Context(), deps, job, "en", "fr")
	require.NoError(t, err)
	// Ordered by term, so one terms store yields one prompt every run.
	assert.Equal(t, []coreprofile.TermRule{
		{Term: "alert", Replacement: "avis de vigilance", ConceptID: "c6"},
		{Term: "berth", Replacement: "poste d'amarrage", ConceptID: "c2"},
		{Term: "dashboard", Replacement: "tableau de bord", ConceptID: "c1"},
	}, got)
}

// TestResolveJobTermRules_PrefersApprovedTargetTerm confirms the target
// rendering follows PreferredTerm semantics: a preferred term wins over other
// candidates and forbidden/deprecated renderings are never mandated.
func TestResolveJobTermRules_PrefersApprovedTargetTerm(t *testing.T) {
	tb := terms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{
		ID: "c1",
		Terms: []termtypes.Term{
			{Text: "sync", Locale: "en", Status: model.TermPreferred},
			{Text: "synchronisation interdite", Locale: "fr", Status: model.TermForbidden},
			{Text: "rapprochement des données", Locale: "fr", Status: model.TermPreferred},
		},
	}))
	deps := &WorkerDeps{TermsResolver: TermsResolverFunc(func(string) (terms.Terminology, error) { return tb, nil })}
	job := &TranslationJob{ID: "j1", WorkspaceSlug: "acme", WorkspaceID: "ws-1", ProjectID: "p", TargetLocale: "fr"}

	got, err := jobTermRules(t.Context(), deps, job, "en", "fr")
	require.NoError(t, err)
	assert.Equal(t, []coreprofile.TermRule{{Term: "sync", Replacement: "rapprochement des données", ConceptID: "c1"}}, got)
}

// TestResolveJobTermRules_KeysOnPreferredSourceTerm confirms the source side
// of a rule is the term in use: a deprecated synonym listed first in the
// concept must not become the term the rule looks for.
func TestResolveJobTermRules_KeysOnPreferredSourceTerm(t *testing.T) {
	tb := terms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{
		ID: "c1",
		Terms: []termtypes.Term{
			{Text: "ship", Locale: "en", Status: model.TermDeprecated},
			{Text: "vessel", Locale: "en", Status: model.TermPreferred},
			{Text: "navire", Locale: "fr", Status: model.TermPreferred},
		},
	}))
	deps := &WorkerDeps{TermsResolver: TermsResolverFunc(func(string) (terms.Terminology, error) { return tb, nil })}
	job := &TranslationJob{ID: "j1", WorkspaceSlug: "acme", WorkspaceID: "ws-1", ProjectID: "p", TargetLocale: "fr"}

	got, err := jobTermRules(t.Context(), deps, job, "en", "fr")
	require.NoError(t, err)
	assert.Equal(t, []coreprofile.TermRule{{Term: "vessel", Replacement: "navire", ConceptID: "c1"}}, got)
}

// TestResolveJobTermRules_CarriesFormsAndAcceptedRenderings confirms a job
// holds a translation to the renderings the CLI gate accepts: the shared
// derivation carries the source term's forms, the preferred rendering's forms,
// and an admitted term with its own forms.
func TestResolveJobTermRules_CarriesFormsAndAcceptedRenderings(t *testing.T) {
	tb := terms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{
		ID: "c-alert",
		Terms: []termtypes.Term{
			{Text: "alert", Locale: "en", Status: model.TermPreferred, Forms: []string{"alerts"}},
			{Text: "varsel", Locale: "nb", Status: model.TermPreferred, Forms: []string{"varsler"}},
			{Text: "alarm", Locale: "nb", Status: model.TermAdmitted, Forms: []string{"alarmer"}},
		},
	}))
	deps := &WorkerDeps{TermsResolver: TermsResolverFunc(func(string) (terms.Terminology, error) { return tb, nil })}
	job := &TranslationJob{ID: "j1", WorkspaceSlug: "acme", WorkspaceID: "ws-1", ProjectID: "p", TargetLocale: "nb"}

	got, err := jobTermRules(t.Context(), deps, job, "en", "nb")
	require.NoError(t, err)
	assert.Equal(t, []coreprofile.TermRule{{
		Term:             "alert",
		Forms:            []string{"alerts"},
		ConceptID:        "c-alert",
		Replacement:      "varsel",
		ReplacementForms: []string{"varsler"},
		Accepted:         []coreprofile.Rendering{{Text: "alarm", Forms: []string{"alarmer"}}},
	}}, got)
}

// A job without terms has no rules. Terms that could not be read are an error,
// since a draft made without them would name a context that never applied.
func TestResolveJobTermRules_NoneIsNotAFailedRead(t *testing.T) {
	job := &TranslationJob{ID: "j1", WorkspaceSlug: "acme", WorkspaceID: "ws-1", ProjectID: "p", TargetLocale: "fr"}
	empty := &WorkerDeps{TermsResolver: TermsResolverFunc(func(string) (terms.Terminology, error) {
		return terms.NewInMemoryStore(), nil
	})}
	for name, tc := range map[string]struct {
		deps   *WorkerDeps
		source model.LocaleID
	}{
		"no resolver":          {&WorkerDeps{}, "en"},
		"no terms of the pair": {empty, "en"},
		"no source language":   {empty, ""},
	} {
		rules, err := jobTermRules(t.Context(), tc.deps, job, tc.source, "fr")
		require.NoError(t, err, name)
		assert.Nil(t, rules, name)
	}

	failing := &WorkerDeps{TermsResolver: TermsResolverFunc(func(string) (terms.Terminology, error) {
		return nil, errors.New("db down")
	})}
	_, err := jobTermRules(t.Context(), failing, job, "en", "fr")
	unread := ContextUnread(err)
	require.NotNil(t, unread)
	assert.Equal(t, "the terms", unread.Part)
	assert.NotContains(t, err.Error(), "db down", "what the store answered goes to the log")
}

// jobVoice is the voice a job's drafts are asked for.
func jobVoice(t *testing.T, deps *WorkerDeps, job *TranslationJob) *coreprofile.VoiceProfile {
	t.Helper()
	_, g, err := jobGoverningContext(t.Context(), deps, job, nil)
	require.NoError(t, err)
	return g.Profile
}

// TestJobVoice_WorkspaceDefault resolves the base rung of the
// ladder: no project/stream binding, but the workspace carries a default
// profile, the job gets it, with the target locale's override applied.
func TestJobVoice_WorkspaceDefault(t *testing.T) {
	profile := &coreprofile.VoiceProfile{
		ID:   "bp-1",
		Name: "Acme Voice",
		Tone: coreprofile.ToneProfile{Formality: "neutral"},
		Locales: map[model.LocaleID]coreprofile.LocaleOverride{
			"fr": {Formality: "formal"},
		},
	}
	deps := &WorkerDeps{
		VoiceStore:       &fakeVoiceStore{profiles: map[string]*coreprofile.VoiceProfile{"bp-1": profile}},
		WorkspaceDefault: fakeWorkspaceDefault{id: "bp-1"},
	}
	job := &TranslationJob{ID: "j1", WorkspaceID: "ws-1", ProjectID: "p", TargetLocale: "fr"}

	got := jobVoice(t, deps, job)
	require.NotNil(t, got)
	assert.Equal(t, "Acme Voice", got.Name)
	assert.Equal(t, "formal", got.Tone.Formality, "the target locale's override must be applied")
}

// A job has no voice when the server keeps none, or when nothing is bound at any
// rung.
func TestJobVoice_NoneBound(t *testing.T) {
	job := &TranslationJob{ID: "j1", WorkspaceID: "ws-1", ProjectID: "p", TargetLocale: "fr"}

	assert.Nil(t, jobVoice(t, &WorkerDeps{}, job), "no VoiceStore → bare")

	unbound := &WorkerDeps{
		VoiceStore:       &fakeVoiceStore{profiles: map[string]*coreprofile.VoiceProfile{}},
		WorkspaceDefault: fakeWorkspaceDefault{id: ""},
	}
	assert.Nil(t, jobVoice(t, unbound, job), "nothing bound anywhere → bare")
}

// TestJobTranslateConfig_BareWithoutVoiceDeps proves a deployment without the
// brand context deps (or a project with none bound) constructs exactly the
// pre-existing bare config: no profile, no term rules, DNT and locales intact.
func TestJobTranslateConfig_BareWithoutVoiceDeps(t *testing.T) {
	proj := &store.Project{
		ID:                    "p",
		DefaultSourceLanguage: "en",
		Properties:            map[string]string{"dnt_terms": "Kapi, Bowrain"},
	}
	job := &TranslationJob{ID: "j1", ProjectID: "p", TargetLocale: "fr"}

	cfg := jobConfig(t, &WorkerDeps{}, job, proj)
	assert.Nil(t, cfg.Profile)
	assert.Nil(t, cfg.TermRules)
	assert.Equal(t, model.LocaleID("en"), cfg.SourceLocale)
	assert.Equal(t, model.LocaleID("fr"), cfg.TargetLocale)
	assert.Equal(t, []string{"Kapi", "Bowrain"}, cfg.DNT)
	assert.Zero(t, cfg.BatchSize)
	assert.Equal(t, translationRequestBlocks, cfg.MaxBlocks)
	assert.Equal(t, 5, cfg.BatchConcurrency)
}

// TestJobTranslateConfig_CarriesVoiceContext proves the constructed translate
// config carries the resolved voice profile (rendering to the expected guide
// text) and the terms store-derived rules, the exact fields the AI translate
// tool injects into every prompt.
func TestJobTranslateConfig_CarriesVoiceContext(t *testing.T) {
	profile := &coreprofile.VoiceProfile{
		ID:   "bp-1",
		Name: "Acme Voice",
		Tone: coreprofile.ToneProfile{Formality: "casual", Guidelines: "Address the reader as a peer"},
	}
	tb := terms.NewInMemoryStore()
	seedConcept(t, tb, "c1", "", "dashboard", "tableau de bord", model.TermPreferred)

	deps := &WorkerDeps{
		VoiceStore:       &fakeVoiceStore{profiles: map[string]*coreprofile.VoiceProfile{"bp-1": profile}},
		WorkspaceDefault: fakeWorkspaceDefault{id: "bp-1"},
		TermsResolver:    TermsResolverFunc(func(string) (terms.Terminology, error) { return tb, nil }),
	}
	proj := &store.Project{ID: "p", DefaultSourceLanguage: "en"}
	job := &TranslationJob{ID: "j1", WorkspaceID: "ws-1", WorkspaceSlug: "acme", ProjectID: "p", TargetLocale: "fr"}

	cfg := jobConfig(t, deps, job, proj)

	require.NotNil(t, cfg.Profile)
	guide := coreprofile.RenderVoiceGuideCompact(cfg.Profile)
	assert.Contains(t, guide, "formality: casual")
	assert.Contains(t, guide, "Address the reader as a peer")
	assert.Equal(t, []coreprofile.TermRule{{Term: "dashboard", Replacement: "tableau de bord", ConceptID: "c1"}}, cfg.TermRules)
}
