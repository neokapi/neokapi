package jobs

import (
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/store"
	corememory "github.com/neokapi/neokapi/core/memory"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/terms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// governingBinding is a binding over a project whose workspace binds a voice
// profile and mandates one rendering.
func governingBinding(t *testing.T) TranslateBinding {
	t.Helper()
	tb := terms.NewInMemoryStore()
	seedConcept(t, tb, "c1", "", "software", "logiciel", model.TermPreferred)
	profile := &coreprofile.VoiceProfile{
		ID:      "bp-1",
		Name:    "Acme Voice",
		Version: 3,
		Tone:    coreprofile.ToneProfile{Formality: "casual", Guidelines: "Address the reader as a peer"},
	}
	return TranslateBinding{
		Voice:            &fakeVoiceStore{profiles: map[string]*coreprofile.VoiceProfile{"bp-1": profile}},
		WorkspaceDefault: fakeWorkspaceDefault{id: "bp-1"},
		Terms:            tb,
		Project:          &store.Project{ID: "p1", WorkspaceID: "ws-1", DefaultSourceLanguage: "en"},
		WorkspaceID:      "ws-1",
		ProjectID:        "p1",
		TargetLocale:     "fr",
	}
}

// governs is the context the binding resolves to.
func governs(t *testing.T, b TranslateBinding) GoverningContext {
	t.Helper()
	g, err := b.Resolve(t.Context())
	require.NoError(t, err)
	return g
}

// TestGoverningFingerprintFoldsTheSameContextATranslationCarries proves the
// fingerprint a decision records is the one a translation of the same unit
// under the same binding is stamped with: one definition of the context in
// force, whichever surface asks.
func TestGoverningFingerprintFoldsTheSameContextATranslationCarries(t *testing.T) {
	b := governingBinding(t)

	g := governs(t, b)
	cfg := BuildTranslateConfig(t.Context(), b, g)
	require.NotNil(t, cfg.Profile)
	require.NotEmpty(t, cfg.TermRules)
	_, _, want := coreprofile.GovernanceContext(cfg.Profile, cfg.TermRules, cfg.Constraints.For(string(cfg.TargetLocale)))

	assert.Equal(t, want, g.Fingerprint())
	assert.NotEmpty(t, g.Fingerprint())
}

// TestGoverningFingerprintMovesWithTheContext proves the fingerprint answers
// the question it exists for: it moves when the voice moves and when the
// terminology moves, and an ungoverned point folds to nothing.
func TestGoverningFingerprintMovesWithTheContext(t *testing.T) {
	base := governs(t, governingBinding(t)).Fingerprint()
	require.NotEmpty(t, base)

	moved := governingBinding(t)
	moved.Voice = &fakeVoiceStore{profiles: map[string]*coreprofile.VoiceProfile{
		"bp-1": {ID: "bp-1", Name: "Acme Voice", Version: 4, Tone: coreprofile.ToneProfile{Formality: "formal"}},
	}}
	assert.NotEqual(t, base, governs(t, moved).Fingerprint(), "moved voice, moved context")

	retermed := governingBinding(t)
	tb := terms.NewInMemoryStore()
	seedConcept(t, tb, "c1", "", "software", "programme", model.TermPreferred)
	retermed.Terms = tb
	assert.NotEqual(t, base, governs(t, retermed).Fingerprint(), "moved terminology, moved context")

	var ungoverned TranslateBinding
	assert.Empty(t, governs(t, ungoverned).Fingerprint(), "no voice and no terms is no context")
}

// A draft is told what its text said before in its own project. Another
// project of the workspace can hold the same file, so its key too.
func TestTranslateBinding_EarlierVersionIsOfItsProject(t *testing.T) {
	b := governingBinding(t)
	tm := memory.NewInMemoryStore()
	b.Memory = tm
	for project, target := range map[string]string{"p1": "Nos projets", "p2": "Nos projets secrets"} {
		require.NoError(t, tm.Add(t.Context(), memory.Entry{
			ID: project, ProjectID: project, Unit: "u-1", HintSrcLang: "en",
			Variants: map[model.LocaleID][]model.Run{"en": {model.TextR("Our plans")}, "fr": {model.TextR(target)}},
			Origins:  []memory.Origin{{Source: "approval", ContextFingerprint: "fp"}},
		}))
	}
	for project, want := range map[string]string{"p1": "Nos projets", "p2": "Nos projets secrets", "p3": ""} {
		b.ProjectID = project
		got, _ := b.memoryProvider().PriorVersion(t.Context(), corememory.VersionRequest{Unit: "u-1", Source: "en", Target: "fr", GovernedBy: "fp"})
		assert.Equal(t, want, got.Target, project)
	}
}
