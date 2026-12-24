package tools_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/model"
)

// A text whose link was corrected is served the stored draft with the link it
// has now, and the model is not asked for the same words again.
func TestAITranslate_AStoredDraftTakesTheLinkOfItsText(t *testing.T) {
	linked := func(address string) *model.Block {
		b := model.NewBlock("tu1", "")
		b.SourceLocale, b.Translatable = model.LocaleEnglish, true
		b.SetSourceRuns([]model.Run{
			model.TextR("Read "),
			{PcOpen: &model.PcOpenRun{ID: "1", Type: "link:hyperlink", Data: `<a href="` + address + `">`, Attrs: map[string]string{model.AttrHref: address}}},
			model.TextR("the guide"),
			{PcClose: &model.PcCloseRun{ID: "1", Type: "link:hyperlink", Data: "</a>"}},
		})
		return b
	}
	ctx := context.Background()
	sess, err := blockstore.NewMemoryStore().Begin(ctx)
	require.NoError(t, err)
	mock, calls := newTranslateMock(t)
	tl := tools.NewAITranslateTool(mock, singleBlockConfig())

	b := runSession(t, ctx, tl, sess, linked("https://a.example/one"))
	require.Contains(t, model.RenderRunsWithData(b.TargetRuns(model.LocaleFrench)), `<a href="https://a.example/one">`)
	b = runSession(t, ctx, tl, sess, linked("https://b.example/two"))
	assert.Contains(t, model.RenderRunsWithData(b.TargetRuns(model.LocaleFrench)), `<a href="https://b.example/two">`)
	assert.Equal(t, 1, *calls)
}
