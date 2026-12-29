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

// An engine leaves the translation that a block has where a person approved it or
// somebody made it, and each one under skip_matched. It stores none of them as a
// draft of its own.
func TestMTTranslate_LeavesATranslationThatStays(t *testing.T) {
	words := map[string][]model.Run{"fleet": {model.TextR("La flotte")}}
	for name, c := range map[string]struct {
		grant tool.ReviewFeedbackGrant
		skip  bool
		want  string
	}{
		"nothing on record":   {want: "Flotte"},
		"approved":            {grant: tool.ReviewFeedbackGrant{Approved: words}, want: "La flotte"},
		"edited":              {grant: tool.ReviewFeedbackGrant{Edited: words}, want: "La flotte"},
		"made outside kapi":   {grant: tool.ReviewFeedbackGrant{Found: words}, want: "La flotte"},
		"skip_matched":        {skip: true, want: "La flotte"},
		"a new one asked for": {grant: tool.ReviewFeedbackGrant{Approved: words, Redraft: "fleet"}, skip: true, want: "Flotte"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			store := blockstore.NewMemoryStore()
			sess, err := store.Begin(ctx)
			require.NoError(t, err)
			mock := newMock("test-mt")
			mock.translateFn = func(context.Context, mtprovider.TranslateRequest) (*mtprovider.TranslateResponse, error) {
				return &mtprovider.TranslateResponse{Translation: "Flotte"}, nil
			}
			b := model.NewBlock("fleet", "Our fleet")
			b.Translatable = true
			b.SetTargetText(model.LocaleFrench, "La flotte")
			tl := tools.NewMTTranslateTool(mock, tools.MTTranslateConfig{SourceLocale: model.LocaleEnglish,
				TargetLocale: model.LocaleFrench, ReviewFeedback: c.grant, SkipMatched: c.skip})
			in, out := make(chan *model.Part, 1), make(chan *model.Part, 1)
			in <- &model.Part{Type: model.PartBlock, Resource: b}
			close(in)
			require.NoError(t, tl.SessionProcess(ctx, sess, in, out))
			assert.Equal(t, c.want, b.TargetText(model.LocaleFrench))
			stored := 0
			for _, err := range sess.ListOverlays(blockstore.TargetOverlayKind(model.LocaleFrench)) {
				require.NoError(t, err)
				stored++
			}
			assert.Equal(t, mock.calls, stored)
		})
	}
}
