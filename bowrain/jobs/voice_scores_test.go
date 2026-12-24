package jobs

import (
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	voicepg "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPersistDraftVoiceScores covers the worker's zero-AI draft scoring: only
// translatable blocks with a target are scored, a hit on a forbidden term of
// the workspace terms store drops the score below the default compliance bar,
// and nil profile / nil voice store are safe no-ops.
func TestPersistDraftVoiceScores(t *testing.T) {
	db := pgtest.NewTestDB(t)
	bs, err := voicepg.NewPostgresVoiceStore(db)
	require.NoError(t, err)
	ctx := t.Context()

	profile := &coreprofile.VoiceProfile{
		Scope: "ws-1",
		Name:  "Voice",
	}
	require.NoError(t, bs.CreateProfile(ctx, profile))

	tb := terms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{ID: "teamwork", Terms: []termtypes.Term{
		{Text: "travail d'équipe", Locale: "fr", Status: model.TermPreferred},
		{Text: "synergy", Locale: "fr", Status: model.TermForbidden},
	}}))
	deps := &WorkerDeps{
		VoiceStore:    bs,
		TermsResolver: TermsResolverFunc(func(string) (terms.Terminology, error) { return tb, nil }),
	}
	job := &TranslationJob{ID: "job-vs", ProjectID: "proj-vs", TargetLocale: "fr"}

	clean := model.NewBlock("b-clean", "Hello")
	clean.SetTargetText("fr", "Bonjour")
	offBrand := model.NewBlock("b-off", "Teamwork wins")
	offBrand.SetTargetText("fr", "La synergy des équipes gagne")
	untranslated := model.NewBlock("b-untranslated", "No target yet")
	nonTranslatable := model.NewBlock("b-data", "raw")
	nonTranslatable.Translatable = false
	nonTranslatable.SetTargetText("fr", "raw")

	persistDraftVoiceScores(ctx, deps, job, profile,
		[]*model.Block{clean, offBrand, untranslated, nonTranslatable, nil}, "fr")

	scores, err := bs.GetScores(ctx, "proj-vs", "fr")
	require.NoError(t, err)
	byBlock := map[string]*coreprofile.StoredScore{}
	for _, sc := range scores {
		byBlock[sc.BlockID] = sc
	}
	require.Len(t, byBlock, 2, "only translatable blocks with a target are scored")

	require.NotNil(t, byBlock["b-clean"])
	assert.Equal(t, 100, byBlock["b-clean"].Score, "no word-rule hits → full score")
	assert.Equal(t, profile.ID, byBlock["b-clean"].ProfileID)

	off := byBlock["b-off"]
	require.NotNil(t, off)
	assert.Less(t, off.Score, coreprofile.DefaultMinScore,
		"a forbidden term drops the draft below the default compliance bar")
	assert.NotEmpty(t, off.Findings, "the persisted score carries the findings behind it")

	// Empty locale reads project-wide (all locales) — the shape the score
	// endpoints and voice rollup consume.
	all, err := bs.GetScores(ctx, "proj-vs", "")
	require.NoError(t, err)
	assert.Len(t, all, 2)

	// Safe no-ops: nil profile, brand-store-less deps, nil deps.
	persistDraftVoiceScores(ctx, deps, job, nil, []*model.Block{clean}, "fr")
	persistDraftVoiceScores(ctx, &WorkerDeps{}, job, profile, []*model.Block{clean}, "fr")
	persistDraftVoiceScores(ctx, nil, job, profile, []*model.Block{clean}, "fr")
	scores, err = bs.GetScores(ctx, "proj-vs", "fr")
	require.NoError(t, err)
	assert.Len(t, scores, 2, "no-op paths persist nothing")
}

// A draft on a stream of its own is scored there. A copied stream keeps the
// block ids of main, so a score filed under main would stand for main's
// translation of the same block.
func TestPersistDraftVoiceScores_OnTheJobsStream(t *testing.T) {
	bs, err := voicepg.NewPostgresVoiceStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	ctx := t.Context()
	profile := &coreprofile.VoiceProfile{Scope: "ws-1", Name: "Voice"}
	require.NoError(t, bs.CreateProfile(ctx, profile))
	deps := &WorkerDeps{VoiceStore: bs}

	block := model.NewBlock("b1", "Hello")
	block.SetTargetText("fr", "Bonjour")
	job := &TranslationJob{ID: "job-pr", ProjectID: "proj-vs", Stream: "pr-7", TargetLocale: "fr"}
	persistDraftVoiceScores(ctx, deps, job, profile, []*model.Block{block}, "fr")

	onStream, err := bs.GetScoresByStream(ctx, "proj-vs", "pr-7")
	require.NoError(t, err)
	assert.Len(t, onStream, 1, "the job's stream holds the score")
	onMain, err := bs.GetScoresByStream(ctx, "proj-vs", "main")
	require.NoError(t, err)
	assert.Empty(t, onMain, "main holds no score of another stream's draft")
}
