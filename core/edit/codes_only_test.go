package edit

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// The codes of an original without its words say as much to WithCodesOf as the
// original does, the ones inside a plural included.
func TestCodesOnly(t *testing.T) {
	text := func(one, other, address string) []model.Run {
		count := model.PhR(model.PlaceholderRun{ID: "n", Type: "code:variable", Data: "{n}", Equiv: "n"})
		return []model.Run{
			model.PcOpenR(model.PcOpenRun{ID: "1", Type: "link:hyperlink", Data: "[", Attrs: map[string]string{model.AttrHref: address}}),
			{Plural: &model.PluralRun{Pivot: "n", Forms: map[model.PluralForm][]model.Run{
				model.PluralOne: {count, model.TextR(one)}, model.PluralOther: {count, model.TextR(other)},
			}}},
			model.PcCloseR(model.PcCloseRun{ID: "1", Type: "link:hyperlink", Data: "](" + address + ")"}),
		}
	}
	original := text(" file", " files", "/v1")

	codes := CodesOnly(original)
	assert.Equal(t, text("", "", "/v1"), withEmptyText(codes), "the codes and the forms they stand in, and no words")
	assert.Nil(t, CodesOnly([]model.Run{model.TextR("Save")}))

	source, answer := text(" file", " files", "/v2"), text(" fil", " filer", "/v1")
	want, _, ok := WithCodesOf(source, original, answer, "nb")
	require.True(t, ok)
	got, recoded, ok := WithCodesOf(source, codes, answer, "nb")
	require.True(t, ok)
	assert.True(t, recoded)
	assert.Equal(t, want, got)
	assert.Equal(t, text(" fil", " filer", "/v2"), got)
}

// withEmptyText puts an empty text after the code of each plural form.
func withEmptyText(runs []model.Run) []model.Run {
	runs = model.CloneRuns(runs)
	for _, r := range runs {
		if r.Plural != nil {
			for f, form := range r.Plural.Forms {
				r.Plural.Forms[f] = append(form, model.TextR(""))
			}
		}
	}
	return runs
}
