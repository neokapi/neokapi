package tools_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// The store has the translation of an earlier original for a text, copied from
// the file. A run that owes the text a new translation asks the model. The model
// can give the same wording again, and the next run serves that answer.
func TestAITranslate_ACopyOfAnOwedTranslationIsNotServed(t *testing.T) {
	for name, perRequest := range map[string]int{"one text to a request": 1, "several texts to a request": 8} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			sess, err := blockstore.NewMemoryStore().Begin(ctx)
			require.NoError(t, err)
			calls := 0
			mock := aiprovider.NewMockProvider()
			mock.TranslateFunc = func(context.Context, aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
				calls++
				return &aiprovider.TranslateResponse{Translation: "La flotte", Model: "m"}, nil
			}
			text := func(translation string) *model.Block {
				b := model.NewBlock("fleet", "Our fleet")
				b.Translatable = true
				if translation != "" {
					b.SetTargetText("fr", translation)
				}
				return b
			}
			run := func(b *model.Block, grant tool.ReviewFeedbackGrant) string {
				t.Helper()
				tl := tools.NewAITranslateTool(mock, tools.AITranslateConfig{
					SourceLocale: "en", TargetLocale: "fr", Provider: "anthropic", Model: "claude-x",
					BatchSize: perRequest, BatchConcurrency: 1, SkipMatched: true, ReviewFeedback: grant,
				})
				in, out := make(chan *model.Part, 1), make(chan *model.Part, 1)
				in <- &model.Part{Type: model.PartBlock, Resource: b}
				close(in)
				require.NoError(t, tl.SessionProcess(ctx, sess, in, out))
				return b.TargetText("fr")
			}

			run(text("La flotte"), tool.ReviewFeedbackGrant{})
			require.Zero(t, calls, "the file has a translation")
			require.Equal(t, "La flotte", run(text(""), tool.ReviewFeedbackGrant{}))
			require.Zero(t, calls, "its copy is served")

			old, _ := text("La flotte").Edition(model.Variant("fr"))
			owed := tool.ReviewFeedbackGrant{Owed: map[string]model.Edition{"fleet": old}}
			for range 2 {
				assert.Equal(t, "La flotte", run(text(""), owed))
				assert.Equal(t, 1, calls)
			}
		})
	}
}
