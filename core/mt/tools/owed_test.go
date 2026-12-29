package tools_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/mt/tools"
	"github.com/neokapi/neokapi/core/tool"
	mtprovider "github.com/neokapi/neokapi/providers/mt"
)

// A stored translation with the wording of the one a text needs a new
// translation for is served only when the engine made it for the text the run
// has.
func TestMTTranslate_ACopyOfAnOwedTranslationIsNotServed(t *testing.T) {
	ctx := context.Background()
	sess, err := blockstore.NewMemoryStore().Begin(ctx)
	require.NoError(t, err)
	mock := newMock("test-mt")
	mock.translateFn = func(context.Context, mtprovider.TranslateRequest) (*mtprovider.TranslateResponse, error) {
		return &mtprovider.TranslateResponse{Translation: "La flotte"}, nil
	}
	run := func(grant tool.ReviewFeedbackGrant) string {
		t.Helper()
		b := model.NewBlock("fleet", "Our fleet")
		b.Translatable = true
		tl := tools.NewMTTranslateTool(mock, tools.MTTranslateConfig{
			SourceLocale: model.LocaleEnglish, TargetLocale: model.LocaleFrench, ReviewFeedback: grant})
		in, out := make(chan *model.Part, 1), make(chan *model.Part, 1)
		in <- &model.Part{Type: model.PartBlock, Resource: b}
		close(in)
		require.NoError(t, tl.SessionProcess(ctx, sess, in, out))
		return b.TargetText(model.LocaleFrench)
	}

	run(tool.ReviewFeedbackGrant{})
	run(tool.ReviewFeedbackGrant{})
	require.Equal(t, 1, mock.calls)

	owed := tool.ReviewFeedbackGrant{Owed: map[string]model.Edition{"fleet": {Runs: []model.Run{model.TextR("La flotte")}}}}
	for range 2 {
		assert.Equal(t, "La flotte", run(owed))
		assert.Equal(t, 2, mock.calls)
	}
}
