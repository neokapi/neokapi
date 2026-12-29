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

// Without skip_matched, a translation that a person approved or somebody made
// stays all the same. No stored draft takes its place, and nothing is sent.
func TestAITranslate_LeavesATranslationThatStays(t *testing.T) {
	words := map[string][]model.Run{"fleet": {model.TextR("La flotte")}}
	for name, c := range map[string]struct {
		grant tool.ReviewFeedbackGrant
		want  string
	}{
		"nothing on record":   {want: "Flotte"},
		"approved":            {grant: tool.ReviewFeedbackGrant{Approved: words}, want: "La flotte"},
		"edited":              {grant: tool.ReviewFeedbackGrant{Edited: words}, want: "La flotte"},
		"made outside kapi":   {grant: tool.ReviewFeedbackGrant{Found: words}, want: "La flotte"},
		"a new one asked for": {grant: tool.ReviewFeedbackGrant{Approved: words, Redraft: "fleet"}, want: "Flotte"},
	} {
		for size, perRequest := range map[string]int{"one block to a request": 1, "several blocks to a request": 8} {
			t.Run(name+", "+size, func(t *testing.T) {
				ctx := context.Background()
				sess, err := blockstore.NewMemoryStore().Begin(ctx)
				require.NoError(t, err)
				mock := aiprovider.NewMockProvider()
				mock.TranslateFunc = func(context.Context, aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
					return &aiprovider.TranslateResponse{Translation: "Flotte", Model: "m"}, nil
				}
				run := func(translation string, grant tool.ReviewFeedbackGrant) string {
					t.Helper()
					b := model.NewBlock("fleet", "Our fleet")
					b.Translatable = true
					if translation != "" {
						b.SetTargetText("fr", translation)
					}
					tl := tools.NewAITranslateTool(mock, tools.AITranslateConfig{
						SourceLocale: "en", TargetLocale: "fr", Provider: "anthropic", Model: "claude-x",
						BatchSize: perRequest, BatchConcurrency: 1, ReviewFeedback: grant,
					})
					in, out := make(chan *model.Part, 1), make(chan *model.Part, 1)
					in <- &model.Part{Type: model.PartBlock, Resource: b}
					close(in)
					require.NoError(t, tl.SessionProcess(ctx, sess, in, out))
					return b.TargetText("fr")
				}
				require.Equal(t, "Flotte", run("", tool.ReviewFeedbackGrant{}), "a draft is stored")
				assert.Equal(t, c.want, run("La flotte", c.grant))
			})
		}
	}
}
