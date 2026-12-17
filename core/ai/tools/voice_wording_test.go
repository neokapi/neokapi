package tools_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/blockstore/sqlitestore"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A release rewords the voice section of the translate prompt. The stored AI
// translations a voice profile governs keep their reuse key and their context
// fingerprint, so the next run serves them and drafts nothing, while a new
// block is drafted with the new wording.
func TestAITranslate_RewordingTheVoiceSectionDraftsNothingAgain(t *testing.T) {
	ctx := context.Background()
	store, err := sqlitestore.New(filepath.Join(t.TempDir(), "blocks.db"))
	require.NoError(t, err)
	defer store.Close()

	var guides []string
	mock := aiprovider.NewMockProvider()
	mock.TranslateFunc = func(_ context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
		guides = append(guides, req.VoiceGuide)
		return &aiprovider.TranslateResponse{Translation: "FR", Model: "m"}, nil
	}
	voice := &coreprofile.VoiceProfile{ID: "docs", Name: "Docs",
		Tone:  coreprofile.ToneProfile{Formality: "formal", Guidelines: "Plain and precise"},
		Style: coreprofile.StyleRules{ActiveVoice: true, PersonPOV: "second"}}
	cfg := tools.AITranslateConfig{
		SourceLocale: "en", TargetLocale: "fr",
		Provider: "anthropic", Model: "claude-x",
		BatchSize: 1, BatchConcurrency: 1, Profile: voice,
	}
	block := func(id, src string) *model.Block {
		b := model.NewBlock(id, src)
		b.Translatable = true
		return b
	}
	run := func(blocks ...*model.Block) {
		t.Helper()
		sess, err := store.Begin(ctx)
		require.NoError(t, err)
		in := make(chan *model.Part, len(blocks))
		out := make(chan *model.Part, len(blocks))
		for _, b := range blocks {
			in <- &model.Part{Type: model.PartBlock, Resource: b}
		}
		close(in)
		require.NoError(t, tools.NewAITranslateTool(mock, cfg).SessionProcess(ctx, sess, in, out))
		close(out)
		for range out {
		}
		require.NoError(t, sess.Commit())
	}
	stored := func(b *model.Block) blockstore.TargetOverlay {
		t.Helper()
		sess, err := store.Begin(ctx)
		require.NoError(t, err)
		defer func() { _ = sess.Rollback() }()
		o, err := sess.GetOverlay(blockstore.TargetOverlayKind("fr"), blockstore.OverlayKey(ctx, b.ID, b.SourceText()))
		require.NoError(t, err)
		var s blockstore.TargetOverlay
		require.NoError(t, json.Unmarshal(o.Payload, &s))
		return s
	}

	run(block("b1", "Hello"), block("b2", "Goodbye"))
	require.Len(t, guides, 2)
	before := stored(block("b1", "Hello"))
	require.NotEmpty(t, before.ContextFingerprint(), "a governed translation carries a context fingerprint")

	keyBefore, _ := tools.ExportConfigFingerprints(tools.NewAITranslateTool(mock, cfg))
	reworded := func(p *coreprofile.VoiceProfile) string {
		return "Write in this voice: " + coreprofile.RenderVoiceGuideCompact(p)
	}
	tools.RewordVoiceGuide(t, reworded)
	keyAfter, _ := tools.ExportConfigFingerprints(tools.NewAITranslateTool(mock, cfg))
	require.Equal(t, keyBefore, keyAfter, "the reuse key does not read the voice section's wording")

	run(block("b1", "Hello"), block("b2", "Goodbye"), block("b3", "Welcome"))
	require.Len(t, guides, 3, "only the new block is drafted")
	assert.Equal(t, reworded(voice), guides[2], "and it is drafted with the new wording")
	after := stored(block("b1", "Hello"))
	assert.Equal(t, before.Config, after.Config)
	assert.Equal(t, before.ContextFingerprint(), after.ContextFingerprint(),
		"the staleness gate recomputes the same context fingerprint")
}
