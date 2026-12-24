package tools_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/mt/tools"
	mtprovider "github.com/neokapi/neokapi/providers/mt"
)

// A text whose link was corrected is served the stored translation with the
// link it has now, and one whose link was taken out is translated again.
func TestMTTranslate_AStoredTranslationTakesTheLinkOfItsText(t *testing.T) {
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
	mock := newMock("test-mt")
	mock.translateFn = func(_ context.Context, req mtprovider.TranslateRequest) (*mtprovider.TranslateResponse, error) {
		return &mtprovider.TranslateResponse{Translation: strings.Replace(req.Source, "Read", "Lisez", 1)}, nil
	}
	tl := tools.NewMTTranslateTool(mock, tools.MTTranslateConfig{SourceLocale: model.LocaleEnglish, TargetLocale: model.LocaleFrench})
	run := func(b *model.Block) string {
		in, out := make(chan *model.Part, 1), make(chan *model.Part, 1)
		in <- &model.Part{Type: model.PartBlock, Resource: b}
		close(in)
		require.NoError(t, tl.SessionProcess(ctx, sess, in, out))
		return model.RenderRunsWithData(b.TargetRuns(model.LocaleFrench))
	}

	first := run(linked("https://a.example/one"))
	require.Contains(t, first, `<a href="https://a.example/one">`)
	second := run(linked("https://b.example/two"))
	assert.Contains(t, second, `<a href="https://b.example/two">`)
	assert.Equal(t, 1, mock.calls, "the words are not translated again")
	assert.Equal(t, 1, tl.ReusedTargets())

	unlinked := linked("")
	unlinked.SetSourceRuns([]model.Run{model.TextR("Read the guide")})
	assert.NotContains(t, run(unlinked), "<a")
	assert.Equal(t, 2, mock.calls)
}
