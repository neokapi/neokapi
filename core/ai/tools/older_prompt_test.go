package tools_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/ai/tools/toolstest"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/blockstore/sqlitestore"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A store holds AI translations made under prompt contract 1, and a release
// raises the contract to 2. Each one is reported as made with an older
// prompt. Kept, it serves and is stamped with the new key, so the question
// does not come up again. Under OlderPromptRedraft it is translated again.
func TestAITranslate_TranslationsMadeWithAnOlderPrompt(t *testing.T) {
	ctx := context.Background()
	store, err := sqlitestore.New(filepath.Join(t.TempDir(), "blocks.db"))
	require.NoError(t, err)
	defer store.Close()

	calls := 0
	mock := aiprovider.NewMockProvider()
	mock.TranslateFunc = func(context.Context, aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
		calls++
		return &aiprovider.TranslateResponse{Translation: "FR", Model: "m"}, nil
	}
	cfg := tools.AITranslateConfig{
		SourceLocale: "en", TargetLocale: "fr",
		Provider: "anthropic", Model: "claude-x",
		BatchSize: 1, BatchConcurrency: 1,
	}
	block := func(id, src string) *model.Block {
		b := model.NewBlock(id, src)
		b.Translatable = true
		return b
	}
	run := func(cfg tools.AITranslateConfig, sources ...string) {
		t.Helper()
		tl := tools.NewAITranslateTool(mock, cfg)
		sess, err := store.Begin(ctx)
		require.NoError(t, err)
		in := make(chan *model.Part, len(sources))
		out := make(chan *model.Part, len(sources))
		for i, src := range sources {
			in <- &model.Part{Type: model.PartBlock, Resource: block("b"+string(rune('1'+i)), src)}
		}
		close(in)
		require.NoError(t, tl.SessionProcess(ctx, sess, in, out))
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

	run(cfg, "Hello", "Goodbye")
	require.Equal(t, 2, calls)
	contractOne, _ := tools.ExportConfigFingerprints(tools.NewAITranslateTool(mock, cfg))

	toolstest.RaisePromptContract(t, 2)
	contractTwo, _ := tools.ExportConfigFingerprints(tools.NewAITranslateTool(mock, cfg))
	require.NotEqual(t, contractOne, contractTwo)

	// Both the plan's questions are answered from the store, read-only.
	hello := block("b1", "Hello")
	keep := tools.NewAITranslateTool(mock, cfg)
	contract, older := keep.OlderPromptContract(ctx, hello, stored(hello))
	assert.True(t, older, "a translation made under contract 1 is older than contract 2")
	assert.Equal(t, 1, contract)
	assert.True(t, keep.ReusesStoredTarget(ctx, hello, stored(hello)), "kept, it serves")

	redraftCfg := cfg
	redraftCfg.OlderPrompt = tool.OlderPromptRedraft
	redraft := tools.NewAITranslateTool(mock, redraftCfg)
	assert.False(t, redraft.ReusesStoredTarget(ctx, hello, stored(hello)), "translated again, it does not")
	_, older = redraft.OlderPromptContract(ctx, hello, stored(hello))
	assert.True(t, older, "and it is reported as made with an older prompt all the same")

	// Translating again replaces the first block's translation, and leaves
	// the block the run did not reach under contract 1.
	run(redraftCfg, "Hello")
	assert.Equal(t, 3, calls, "the block is translated again")
	assert.True(t, strings.HasPrefix(stored(hello).Config, contractTwo))
	goodbye := block("b2", "Goodbye")
	assert.True(t, strings.HasPrefix(stored(goodbye).Config, contractOne), "a translation the run never reached is not stamped")

	// Keeping serves the rest and stamps them with contract 2.
	run(cfg, "Hello", "Goodbye")
	assert.Equal(t, 3, calls, "a kept translation is not translated again")
	assert.True(t, strings.HasPrefix(stored(goodbye).Config, contractTwo), "a kept translation is stamped with the current contract")
	_, older = keep.OlderPromptContract(ctx, goodbye, stored(goodbye))
	assert.False(t, older, "so it is not reported again")

	// A translation made under the current contract is never older.
	_, older = redraft.OlderPromptContract(ctx, hello, stored(hello))
	assert.False(t, older)
}

// A translation made before the prompt contract existed carries the
// rendered-prompt key: it was made under contract 1, and is older than 2.
func TestAITranslate_RenderedKeyCountsAsContractOne(t *testing.T) {
	ctx := context.Background()
	store, err := sqlitestore.New(filepath.Join(t.TempDir(), "blocks.db"))
	require.NoError(t, err)
	defer store.Close()
	mock := aiprovider.NewMockProvider()
	mock.TranslateFunc = func(context.Context, aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
		return &aiprovider.TranslateResponse{Translation: "FR", Model: "m"}, nil
	}
	cfg := tools.AITranslateConfig{SourceLocale: "en", TargetLocale: "fr", Provider: "anthropic", Model: "claude-x", BatchSize: 1, BatchConcurrency: 1}
	b := model.NewBlock("b1", "Hello")
	b.Translatable = true

	sess, err := store.Begin(ctx)
	require.NoError(t, err)
	in := make(chan *model.Part, 1)
	out := make(chan *model.Part, 1)
	in <- &model.Part{Type: model.PartBlock, Resource: b}
	close(in)
	require.NoError(t, tools.NewAITranslateTool(mock, cfg).SessionProcess(ctx, sess, in, out))
	require.NoError(t, sess.Commit())
	contractOne, rendered := tools.ExportConfigFingerprints(tools.NewAITranslateTool(mock, cfg))
	rekey(t, store, contractOne, rendered)

	toolstest.RaisePromptContract(t, 2)
	sess, err = store.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = sess.Rollback() }()
	o, err := sess.GetOverlay(blockstore.TargetOverlayKind("fr"), blockstore.OverlayKey(ctx, b.ID, b.SourceText()))
	require.NoError(t, err)
	var stored blockstore.TargetOverlay
	require.NoError(t, json.Unmarshal(o.Payload, &stored))
	require.True(t, strings.HasPrefix(stored.Config, rendered))
	contract, older := tools.NewAITranslateTool(mock, cfg).OlderPromptContract(ctx, b, stored)
	assert.True(t, older)
	assert.Equal(t, 1, contract)
}

// Each AI translation records the prompt contract it was made under, so a
// venue that holds it without the tool's configuration can still tell.
func TestAITranslate_RecordsThePromptContract(t *testing.T) {
	ctx := context.Background()
	mock := aiprovider.NewMockProvider()
	mock.TranslateFunc = func(context.Context, aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
		return &aiprovider.TranslateResponse{Translation: "FR", Model: "m"}, nil
	}
	cfg := tools.AITranslateConfig{SourceLocale: "en", TargetLocale: "fr", Provider: "anthropic", Model: "claude-x", BatchSize: 1, BatchConcurrency: 1}
	toolstest.RaisePromptContract(t, 3)
	b := model.NewBlock("b1", "Hello")
	b.Translatable = true
	in := make(chan *model.Part, 1)
	out := make(chan *model.Part, 1)
	in <- &model.Part{Type: model.PartBlock, Resource: b}
	close(in)
	require.NoError(t, tools.NewAITranslateTool(mock, cfg).Process(ctx, in, out))
	close(out)
	got := (<-out).Resource.(*model.Block)
	e, ok := got.TargetEdition("fr")
	require.True(t, ok)
	assert.Equal(t, model.OriginAI, e.Origin.Kind)
	assert.Equal(t, 3, e.Origin.PromptContract)
}
