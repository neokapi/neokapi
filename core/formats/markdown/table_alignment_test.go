package markdown_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
)

func TestTable_Alignment(t *testing.T) {
	const file = "| Item | Kind | Price | Note |\n|:---|:-:|---:|---|\n| Rope | **new** | 12 |  |\n| حبل | حبل | حبل | حبل |\n"
	want := map[string]model.Align{
		"Item": "", "Kind": model.AlignCenter, "Price": model.AlignEnd, "Note": "",
		"Rope": "", "new": model.AlignCenter, "12": model.AlignEnd,
	}
	seen := 0
	arabic := []model.Align{}
	for _, b := range readBlocks(t, file) {
		look := b.Appearance()
		if align, ok := want[b.SourceText()]; ok {
			assert.Equal(t, align, look.Align, b.SourceText())
			seen++
		} else {
			arabic = append(arabic, look.Align)
		}
		assert.Equal(t, model.AppearanceAnnotation{Align: look.Align}, look)
		assert.Empty(t, b.TextLooks())
	}
	assert.Equal(t, len(want), seen)
	// A text from right to left starts at the right.
	assert.Equal(t, []model.Align{model.AlignEnd, model.AlignCenter, "", ""}, arabic)
}
