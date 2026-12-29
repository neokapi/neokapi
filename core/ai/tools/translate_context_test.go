package tools

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/ai/prompt"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/model"
)

// A request shows the key of a block and the blocks beside it unless the recipe
// asks for less. A bare "Save" is a coin flip between a verb and a noun, and the
// key and the blocks beside it settle it.
func TestContextDefaultsToNeighbours(t *testing.T) {
	tool := NewAITranslateTool(nil, AITranslateConfig{Provider: "anthropic"})
	assert.Equal(t, ContextNeighbours, tool.contextPolicy)
	assert.Equal(t, DefaultContextWindow, tool.contextWindow)

	beside := prompt.Context{Before: []prompt.Nearby{{Text: "Unsaved changes"}}, After: []prompt.Nearby{{Text: "Discard"}}}
	got := tool.contextFor(withNearby(t.Context(), beside), "app.settings.save", "", "", "", constraint.Limit{})
	assert.Equal(t, prompt.Context{Key: "app.settings.save", Before: beside.Before, After: beside.After}, got)
}

func TestContextNoneSendsNothing(t *testing.T) {
	tool := NewAITranslateTool(nil, AITranslateConfig{Provider: "anthropic", Context: ContextNone})

	assert.True(t, tool.contextFor(t.Context(), "app.settings.save", "Verb.", "", "", constraint.Limit{}).Empty(),
		"context: none must send nothing about the block but the block")
}

// A stored translation answers whatever texts are beside its block now, so an
// edit of one block drafts that text alone.
func TestCacheFingerprintLeavesOutTheTextsBesideTheBlock(t *testing.T) {
	tool := NewAITranslateTool(nil, AITranslateConfig{Provider: "anthropic"})
	b := model.NewBlock("tu2", "Save")
	beside := prompt.Context{Before: []prompt.Nearby{{Text: "Unsaved changes"}}}
	assert.Equal(t, tool.configFP, tool.cacheFingerprint(withNearby(t.Context(), beside), b))
}

// `key` and `neighbours` have one key, so a project that changes between them,
// or gets the new default, keeps its translations. `none` has its own.
func TestContextPolicyAndTheConfigFingerprint(t *testing.T) {
	cfg := func(policy string) AITranslateConfig {
		return AITranslateConfig{Provider: "anthropic", Model: "m", Context: policy}
	}
	none := NewAITranslateTool(nil, cfg(ContextNone)).configFP
	key := NewAITranslateTool(nil, cfg(ContextKey)).configFP

	assert.NotEqual(t, none, key, "a translation made without the key is not served to a run that sends it")
	assert.Equal(t, key, NewAITranslateTool(nil, cfg(ContextNeighbours)).configFP)
	assert.Equal(t, key, NewAITranslateTool(nil, cfg("")).configFP)
}

// The key of a recipe that sets no context, as kapi 1.5.1 wrote it. A change of
// it drafts every stored text again.
func TestConfigFingerprintKeepsItsValue(t *testing.T) {
	cfg := AITranslateConfig{Provider: "anthropic", Model: "m", SourceLocale: "en", TargetLocale: "nb"}
	assert.Equal(t, "91491142337a1e5b", NewAITranslateTool(nil, cfg).configFP)
}

// One block to a request goes through the grouped path when it is sent with the
// blocks beside it, because it waits for the blocks after it.
func TestOneTextToARequestWithNeighbours(t *testing.T) {
	single := func(policy string) *AITranslateTool {
		return NewAITranslateTool(nil, AITranslateConfig{Provider: "anthropic", Batching: BatchingSingle, Context: policy})
	}
	assert.Equal(t, 1, single("").batchSize)
	assert.False(t, single("").oneByOne())
	assert.True(t, single(ContextKey).oneByOne())
}

// The blocks kept for the requests of a document are those around the requests
// that are open, however long the document is.
func TestNearTextsAreFewInALongDocument(t *testing.T) {
	for name, every := range map[string]int{"every text is drafted": 1, "one text in 500 is drafted": 500} {
		t.Run(name, func(t *testing.T) {
			tool := NewAITranslateTool(nil, AITranslateConfig{Provider: "anthropic", TargetLocale: "nb", SkipMatched: true, BatchSize: 10})
			g := &textGroups{t: tool, near: &nearTexts{window: 2}}
			most, sent := 0, 0
			for i := range 10_000 {
				b := model.NewBlock(strconv.Itoa(i), "Save")
				if i%every != 0 {
					b.SetTargetText("nb", "Lagre")
				}
				require.NoError(t, g.add(t.Context(), &model.Part{Type: model.PartBlock, Resource: b}))
				g.release()
				if len(g.held) >= maxHeldParts {
					g.sendFirst()
				}
				most = max(most, len(g.near.texts))
				sent += len(g.ready)
				for _, r := range g.ready {
					for _, p := range r.parts {
						p.finished = true
					}
				}
				g.ready = nil
				for len(g.held) > 0 && g.held[0].finished {
					g.held = g.held[1:]
				}
			}
			assert.Positive(t, sent)
			assert.LessOrEqual(t, most, maxHeldParts+2*2+1)
		})
	}
}

// A selector can place a block by a signal its reader records. The block's
// signal decides which limit it is held to, and the limit is part of the
// block's cache key, so a block whose signal changes is translated again
// rather than served a target drafted under the other limit. The selector's
// own signals are in the point's fingerprint.
func TestCacheFingerprintMovesWithTheBlocksSignal(t *testing.T) {
	newTool := func(signal string) *AITranslateTool {
		return NewAITranslateTool(nil, AITranslateConfig{
			Provider:     "anthropic",
			TargetLocale: "nb",
			Constraints: constraint.Constraint{MaxChars: 80, Blocks: []constraint.BlockRule{
				{Signals: map[string]string{"restype": signal}, Constraints: constraint.Slot{MaxChars: 8}},
			}},
		})
	}
	block := func(restype string) *model.Block {
		b := model.NewBlock("tu1", "Home")
		b.Name = "nav.home"
		b.Properties["restype"] = restype
		return b
	}

	tab := newTool("x-tab")
	assert.Equal(t, 8, tab.limitOf(block("x-tab")).MaxChars, "the selector places the tab")
	assert.Equal(t, 80, tab.limitOf(block("button")).MaxChars, "a button sits at the item's limit")
	assert.NotEqual(t,
		tab.cacheFingerprint(t.Context(), block("x-tab")),
		tab.cacheFingerprint(t.Context(), block("button")),
		"a block whose signal moves it to another limit must re-translate")

	assert.NotEqual(t, tab.contextFP, newTool("button").contextFP,
		"what a selector matches by is in the point's fingerprint")
}
