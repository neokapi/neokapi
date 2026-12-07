package tools_test

import (
	"context"
	"testing"

	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/model"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A model reply can name a placeholder the source never had. Such a reply is
// asked for once more with the reason, and a second such reply leaves the unit
// without a draft, recorded with the reason. One malformed
// reply does not fail the translate stage and the run with it.
func TestAITranslate_AnInventedPlaceholderIsNotKept(t *testing.T) {
	mock := aiprovider.NewMockProvider()
	mock.TranslateFunc = func(_ context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
		return &aiprovider.TranslateResponse{Translation: `Cliquez <x id="1"/>ici<x id="/1"/> <x id="2/"/>`, Model: "test-model"}, nil
	}
	tl := tools.NewAITranslateTool(mock, singleBlockConfig())

	block := model.NewRunsBlock("tu1", []model.Run{
		model.TextR("Click "),
		model.PcOpenR(model.PcOpenRun{ID: "1", Type: "link:hyperlink", Data: `<a href="/x">`}),
		model.TextR("here"),
		model.PcCloseR(model.PcCloseRun{ID: "1", Type: "link:hyperlink", Data: "</a>"}),
	})
	block.SourceLocale = model.LocaleEnglish
	in := make(chan *model.Part, 1)
	out := make(chan *model.Part, 1)
	in <- &model.Part{Type: model.PartBlock, Resource: block}
	close(in)
	require.NoError(t, tl.Process(t.Context(), in, out))
	close(out)

	got := (<-out).Resource.(*model.Block)
	assert.False(t, got.HasTarget(model.LocaleFrench), "a reply with an invented placeholder is not a translation")
	assert.Len(t, mock.TranslateCalls, 2, "the reply is asked for once more, with the reason")
	failed := tl.FailedDrafts()
	require.Len(t, failed, 1)
	assert.Equal(t, "tu1", failed[0].BlockID)
	assert.Contains(t, failed[0].Reason, "inline codes differ from the source")
}
