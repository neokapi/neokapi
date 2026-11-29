package format_test

import (
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenderWithSourceCodes(t *testing.T) {
	source := []model.Run{
		model.TextR("The "),
		model.PcOpenR(model.PcOpenRun{ID: "1", Data: "<b>"}),
		model.TextR("finest"),
		model.PcCloseR(model.PcCloseRun{ID: "1", Data: "</b>"}),
		{Plural: &model.PluralRun{Forms: map[model.PluralForm][]model.Run{
			model.PluralOther: {model.PhR(model.PlaceholderRun{ID: "2", Data: "{n}"}), model.TextR(" loaves")},
		}}},
	}
	upper := func(b *strings.Builder, s string) { b.WriteString(strings.ToUpper(s)) }

	t.Run("source renders as read", func(t *testing.T) {
		out, err := format.RenderWithSourceCodes(source, source, nil)
		require.NoError(t, err)
		assert.Equal(t, "The <b>finest</b>{n} loaves", out)
	})

	t.Run("code bytes come from the source", func(t *testing.T) {
		target := []model.Run{
			model.PcOpenR(model.PcOpenRun{ID: "1", Data: `<b onclick="x()">`}),
			model.TextR("le meilleur"),
			model.PcCloseR(model.PcCloseRun{ID: "1", Data: "</b><script>"}),
			{Plural: &model.PluralRun{Forms: map[model.PluralForm][]model.Run{
				model.PluralOther: {model.PhR(model.PlaceholderRun{ID: "2", Data: "<img>"}), model.TextR(" pains")},
			}}},
		}
		out, err := format.RenderWithSourceCodes(target, source, upper)
		require.NoError(t, err)
		assert.Equal(t, "<b>LE MEILLEUR</b>{n} PAINS", out)
	})

	t.Run("a code the source does not hold is an error", func(t *testing.T) {
		for _, target := range [][]model.Run{
			{model.PhR(model.PlaceholderRun{ID: "9", Data: "<script>"})},
			{model.PcCloseR(model.PcCloseRun{ID: "2", Data: "</b>"})},
			{{Select: &model.SelectRun{Cases: map[string][]model.Run{
				"other": {model.PcOpenR(model.PcOpenRun{ID: "7", Data: "<i>"})},
			}}}},
		} {
			_, err := format.RenderWithSourceCodes(target, source, nil)
			assert.ErrorContains(t, err, "is not in the source")
		}
	})
}
