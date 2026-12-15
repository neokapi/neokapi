package tools_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/blockstore/sqlitestore"
	"github.com/neokapi/neokapi/core/model"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// storedConfigs reads the configuration every stored French target carries.
func storedConfigs(t *testing.T, store blockstore.Store) map[string]string {
	t.Helper()
	sess, err := store.Begin(context.Background())
	require.NoError(t, err)
	defer func() { _ = sess.Rollback() }()
	out := map[string]string{}
	for o, err := range sess.ListOverlays(blockstore.TargetOverlayKind("fr")) {
		require.NoError(t, err)
		var stored blockstore.TargetOverlay
		require.NoError(t, json.Unmarshal(o.Payload, &stored))
		out[o.BlockHash] = stored.Config
	}
	return out
}

// rekey rewrites the stored French targets whose configuration starts with
// from so that it starts with to, the way a store written before the prompt
// contract holds them.
func rekey(t *testing.T, store blockstore.Store, from, to string) {
	t.Helper()
	sess, err := store.Begin(context.Background())
	require.NoError(t, err)
	var rewritten []blockstore.Overlay
	for o, err := range sess.ListOverlays(blockstore.TargetOverlayKind("fr")) {
		require.NoError(t, err)
		var stored blockstore.TargetOverlay
		require.NoError(t, json.Unmarshal(o.Payload, &stored))
		rest, ok := strings.CutPrefix(stored.Config, from)
		if !ok {
			continue
		}
		stored.Config = to + rest
		payload, err := json.Marshal(stored)
		require.NoError(t, err)
		rewritten = append(rewritten, blockstore.Overlay{Kind: o.Kind, BlockHash: o.BlockHash, Payload: payload})
	}
	for _, o := range rewritten {
		require.NoError(t, sess.PutOverlay(o))
	}
	require.NoError(t, sess.Commit())
}

// A store holds AI translations keyed by the rendered prompt, as every store
// written before the prompt contract does. The first run under the contract
// serves them without calling the model, and stamps each with the contract
// key, the ones the run never reaches included. A second run stamps nothing.
func TestAITranslate_StoredTranslationsMadeUnderTheRenderedKeyAreContractOne(t *testing.T) {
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
	run := func(sources ...string) {
		t.Helper()
		tl := tools.NewAITranslateTool(mock, cfg)
		sess, err := store.Begin(ctx)
		require.NoError(t, err)
		in := make(chan *model.Part, len(sources))
		out := make(chan *model.Part, len(sources))
		for i, src := range sources {
			b := model.NewBlock("b"+string(rune('1'+i)), src)
			b.Translatable = true
			in <- &model.Part{Type: model.PartBlock, Resource: b}
		}
		close(in)
		require.NoError(t, tl.SessionProcess(ctx, sess, in, out))
		close(out)
		for range out {
		}
		require.NoError(t, sess.Commit())
	}

	contractFP, renderedFP := tools.ExportConfigFingerprints(tools.NewAITranslateTool(mock, cfg))
	require.NotEqual(t, contractFP, renderedFP)

	run("Hello", "Goodbye")
	require.Equal(t, 2, calls)
	rekey(t, store, contractFP, renderedFP)
	for key, config := range storedConfigs(t, store) {
		require.True(t, strings.HasPrefix(config, renderedFP), "%s holds the rendered key before the run", key)
	}

	// The plan asks the same question and writes nothing: a translation keyed
	// by the rendered prompt answers it.
	b := model.NewBlock("b1", "Hello")
	b.Translatable = true
	tl := tools.NewAITranslateTool(mock, cfg)
	sess, err := store.Begin(ctx)
	require.NoError(t, err)
	o, err := sess.GetOverlay(blockstore.TargetOverlayKind("fr"), blockstore.OverlayKey(ctx, b.ID, b.SourceText()))
	require.NoError(t, err)
	var stored blockstore.TargetOverlay
	require.NoError(t, json.Unmarshal(o.Payload, &stored))
	assert.True(t, tl.ReusesStoredTarget(ctx, b, stored), "a translation made under prompt contract 1 serves")
	require.NoError(t, sess.Rollback())

	// The run reaches only the first block, and translates nothing.
	run("Hello")
	assert.Equal(t, 2, calls, "nothing is translated again")
	after := storedConfigs(t, store)
	require.Len(t, after, 2)
	for key, config := range after {
		assert.True(t, strings.HasPrefix(config, contractFP), "%s carries the contract key: %s", key, config)
	}

	// Stamping is idempotent.
	run("Hello", "Goodbye")
	assert.Equal(t, 2, calls)
	assert.Equal(t, after, storedConfigs(t, store), "a second run stamps nothing")

	// A translation keyed for another configuration is left as it is, and a
	// run under that configuration translates again.
	other := cfg
	other.Model = "claude-y"
	otherFP, otherRendered := tools.ExportConfigFingerprints(tools.NewAITranslateTool(mock, other))
	rekey(t, store, contractFP, otherRendered)
	run("Hello")
	assert.Equal(t, 3, calls, "a translation made with another model is not served")
	for _, config := range storedConfigs(t, store) {
		assert.False(t, strings.HasPrefix(config, otherFP), "the first model's tool does not stamp another model's key")
	}
}
