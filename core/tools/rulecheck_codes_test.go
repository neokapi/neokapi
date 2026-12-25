package tools

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
)

// A translation of a plural or a select carries its source's codes in the
// forms its own language writes.
func TestRuleCheckComparesTheCodesOfEachForm(t *testing.T) {
	t.Parallel()
	count := func() model.Run { return model.PhR(model.PlaceholderRun{ID: "1", Type: "variable", Equiv: "{count}"}) }
	name := func() model.Run { return model.PhR(model.PlaceholderRun{ID: "2", Type: "link", Equiv: "{name}"}) }
	text := model.TextR
	plural := func(forms map[model.PluralForm][]model.Run) []model.Run {
		return []model.Run{{Plural: &model.PluralRun{Pivot: "count", Forms: forms}}}
	}
	choice := func(cases map[string][]model.Run) []model.Run {
		return []model.Run{{Select: &model.SelectRun{Pivot: "who", Cases: cases}}}
	}
	both := plural(map[model.PluralForm][]model.Run{
		model.PluralOne:   {count(), text(" file")},
		model.PluralOther: {count(), text(" files")},
	})
	named := plural(map[model.PluralForm][]model.Run{
		model.PluralOne:   {text("One file")},
		model.PluralOther: {count(), text(" files")},
	})
	who := choice(map[string][]model.Run{
		"team":  {name(), text(" shared "), count()},
		"other": {name(), text(" shared it")},
	})

	tests := []struct {
		name   string
		source []model.Run
		locale model.LocaleID
		target []model.Run
		strict bool
		want   []string
	}{
		{"a language with other alone", both, "ja",
			plural(map[model.PluralForm][]model.Run{model.PluralOther: {count(), text(" 個のファイル")}}), false, nil},
		{"a language with more forms", both, "ru", plural(map[model.PluralForm][]model.Run{
			model.PluralOne:   {count(), text(" файл")},
			model.PluralFew:   {count(), text(" файла")},
			model.PluralMany:  {count(), text(" файлов")},
			model.PluralOther: {count(), text(" файла")},
		}), false, nil},
		{"the count is named for one", named, "de", plural(map[model.PluralForm][]model.Run{
			model.PluralOne:   {count(), text(" Datei")},
			model.PluralOther: {count(), text(" Dateien")},
		}), false, nil},
		{"one form drops the code", both, "fr", plural(map[model.PluralForm][]model.Run{
			model.PluralOne:   {text("Un fichier")},
			model.PluralOther: {count(), text(" fichiers")},
		}), false, []string{"missing-code"}},
		{"other drops the code", named, "ja",
			plural(map[model.PluralForm][]model.Run{model.PluralOther: {text("ファイル")}}), false, []string{"missing-code"}},
		{"a form of its own drops the code", both, "ru", plural(map[model.PluralForm][]model.Run{
			model.PluralOne:   {count(), text(" файл")},
			model.PluralFew:   {text("файла")},
			model.PluralMany:  {count(), text(" файлов")},
			model.PluralOther: {count(), text(" файла")},
		}), false, []string{"missing-code"}},
		{"one form holds a code twice", both, "fr", plural(map[model.PluralForm][]model.Run{
			model.PluralOne:   {count(), count(), text(" fichier")},
			model.PluralOther: {count(), text(" fichiers")},
		}), false, []string{"extra-code"}},
		{"what one form drops another holds twice", both, "fr", plural(map[model.PluralForm][]model.Run{
			model.PluralOne:   {count(), count(), text(" fichier")},
			model.PluralOther: {text("fichiers")},
		}), false, []string{"missing-code", "extra-code"}},
		{"the cases of a select", who, "fr", choice(map[string][]model.Run{
			"team":  {name(), text(" a partagé "), count()},
			"other": {name(), text(" l’a partagé")},
		}), false, nil},
		{"one case drops the code", who, "fr", choice(map[string][]model.Run{
			"team":  {name(), text(" a partagé")},
			"other": {name(), text(" l’a partagé")},
		}), false, []string{"missing-code"}},
		{"one text for every form", both, "ja", []model.Run{count(), text(" 個")}, false, nil},
		{"without forms", []model.Run{name(), count()}, "fr", []model.Run{count()}, false, []string{"missing-code"}},
		{"another order", []model.Run{name(), count()}, "fr", []model.Run{count(), name()}, false, nil},
		{"another order where the order counts", []model.Run{name(), count()}, "fr", []model.Run{count(), name()}, true, []string{"code-order"}},
		{"another order in one form", plural(map[model.PluralForm][]model.Run{
			model.PluralOne:   {name(), count()},
			model.PluralOther: {name(), count()},
		}), "fr", plural(map[model.PluralForm][]model.Run{
			model.PluralOne:   {count(), name()},
			model.PluralOther: {name(), count()},
		}), true, []string{"code-order"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := model.NewRunsBlock("b", tc.source)
			b.SetTargetRuns(tc.locale, tc.target)
			cfg := NewRuleCheckConfig(tc.locale)
			cfg.StrictCodeOrder = tc.strict
			_, err := NewRuleCheckTool(cfg).ApplyContext(t.Context(), &model.Part{Type: model.PartBlock, Resource: b})
			require.NoError(t, err)
			var got []string
			for _, f := range check.Findings(tool.NewBlockViewWithContext(t.Context(), b)) {
				switch f.Category {
				case "missing-code", "extra-code", "code-order":
					got = append(got, f.Category)
				}
			}
			assert.Equal(t, tc.want, got)
		})
	}
}
