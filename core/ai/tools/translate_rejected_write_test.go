package tools_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/blockstore/sqlitestore"
	"github.com/neokapi/neokapi/core/model"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// codeOf is a block with one code that has no native form.
func codeOf(id, typ string) *model.Block {
	b := model.NewRunsBlock(id, []model.Run{model.TextR("Rows of "), model.PhR(model.PlaceholderRun{ID: "1", Type: typ})})
	b.SourceLocale = model.LocaleEnglish
	return b
}

func plainBlock(id, text string) *model.Block {
	b := model.NewBlock(id, text)
	b.SourceLocale = model.LocaleEnglish
	return b
}

// echoing answers each block of a request with its own text. Meanwhile the
// source of moving gets another code, so moving can't take its translation.
func echoing(t *testing.T, moving *model.Block) *aiprovider.MockProvider {
	move := func() { moving.SetSourceRuns(codeOf("", "jsx:element").SourceRuns()) }
	mock := aiprovider.NewMockProvider()
	mock.TranslateFunc = func(_ context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
		if strings.Contains(req.Source, "Rows of") {
			move()
		}
		return &aiprovider.TranslateResponse{Translation: "translated-" + req.Source, Model: "m"}, nil
	}
	mock.ChatStructuredFunc = func(_ context.Context, msgs []aiprovider.Message, _ aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
		move()
		return &aiprovider.ChatResponse{Content: echoBatch(t, msgs), Model: "m"}, nil
	}
	return mock
}

// A block that can't take its translation is reported, and the blocks around it
// get theirs, in one request or in one for each block.
func TestAITranslate_ARejectedWriteLeavesTheOtherBlocks(t *testing.T) {
	for name, size := range map[string]int{"one request": 10, "a request for each": 1} {
		t.Run(name, func(t *testing.T) {
			cfg := nbConfig()
			cfg.BatchSize, cfg.BatchConcurrency = size, 1
			blocks := []*model.Block{plainBlock("a", "Berths"), codeOf("b", "jsx:var"), plainBlock("c", "Boats")}
			tl := tools.NewAITranslateTool(echoing(t, blocks[1]), cfg)
			in, out := make(chan *model.Part, 3), make(chan *model.Part, 3)
			for _, b := range blocks {
				in <- &model.Part{Type: model.PartBlock, Resource: b}
			}
			close(in)
			require.NoError(t, tl.Process(t.Context(), in, out))
			close(out)
			require.Len(t, out, 3, "every part goes on")

			assert.Equal(t, "translated-Berths", blocks[0].TargetText("nb"))
			assert.False(t, blocks[1].HasTarget("nb"))
			assert.Empty(t, blocks[1].Annotations, "the block has no trace of the translation it did not take")
			assert.Equal(t, "translated-Boats", blocks[2].TargetText("nb"))
			failed := tl.FailedDrafts()
			require.Len(t, failed, 1)
			assert.Equal(t, "b", failed[0].BlockID)
			assert.Contains(t, failed[0].Reason, "the block can't take the translation: ")
		})
	}
}

// A block without a usable draft keeps its earlier translation, and the store
// does not get that one as the translation of the present source.
func TestAITranslate_AnEarlierTranslationIsNotStoredAsTheDraft(t *testing.T) {
	for name, size := range map[string]int{"several to a request": 10, "one by one": 1} {
		t.Run(name, func(t *testing.T) {
			store, err := sqlitestore.New(filepath.Join(t.TempDir(), "blocks.db"))
			require.NoError(t, err)
			defer store.Close()
			calls := 0
			mock := aiprovider.NewMockProvider()
			mock.TranslateFunc = func(context.Context, aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
				calls++
				return &aiprovider.TranslateResponse{Translation: "", Model: "m"}, nil
			}
			cfg := nbConfig()
			cfg.BatchSize, cfg.BatchConcurrency = size, 1
			run := func() {
				sess, err := store.Begin(t.Context())
				require.NoError(t, err)
				b := plainBlock("a", "Save all changes")
				b.SetTargetText("nb", "Lagre endringen")
				in, out := make(chan *model.Part, 1), make(chan *model.Part, 1)
				in <- &model.Part{Type: model.PartBlock, Resource: b}
				close(in)
				tl := tools.NewAITranslateTool(mock, cfg)
				require.NoError(t, tl.SessionProcess(t.Context(), sess, in, out))
				require.Len(t, tl.FailedDrafts(), 1)
				assert.Equal(t, "Lagre endringen", b.TargetText("nb"))
				require.NoError(t, sess.Commit())
			}
			run()
			first := calls
			run()
			assert.Equal(t, 2*first, calls, "the block still needs a translation")
		})
	}
}
