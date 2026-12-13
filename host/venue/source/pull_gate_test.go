package source

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// The runs a KBF catalog holds for a React message: {count} is a placeholder
// run whose equivalent names the argument, and <strong> a paired code.
func gateCount() model.Run {
	return model.Run{Ph: &model.PlaceholderRun{ID: "2", Type: "jsx:expression", Data: "{count}", Equiv: "count"}}
}

func gateOpen() model.Run {
	return model.Run{PcOpen: &model.PcOpenRun{ID: "3", Type: "jsx:element", Data: "<strong>"}}
}

func gateClose() model.Run {
	return model.Run{PcClose: &model.PcCloseRun{ID: "3", Type: "jsx:element", Data: "</strong>"}}
}

func gatePlural(pivot string, forms map[model.PluralForm][]model.Run) model.Run {
	return model.Run{Plural: &model.PluralRun{Pivot: pivot, Forms: forms}}
}

func TestPullGate(t *testing.T) {
	flatSource := []model.Run{gateCount(), model.TextR(" "), gateOpen(), model.TextR("files"), gateClose()}
	pluralSource := []model.Run{gatePlural("count", map[model.PluralForm][]model.Run{
		"one":   {model.TextR("One "), gateOpen(), model.TextR("file"), gateClose()},
		"other": {gateCount(), model.TextR(" files")},
	})}

	tests := []struct {
		name   string
		source []model.Run
		target []model.Run
		locale model.LocaleID
		rule   string // "" when the translation is written
	}{
		{
			name:   "a translation that carries every code is written",
			source: flatSource,
			target: []model.Run{gateCount(), model.TextR(" "), gateOpen(), model.TextR("filer"), gateClose()},
			locale: "nb",
		},
		{
			name:   "a dropped placeholder run is held",
			source: flatSource,
			target: []model.Run{model.TextR("filer "), gateOpen(), model.TextR("her"), gateClose()},
			locale: "nb",
			rule:   gateCodes,
		},
		{
			name:   "a dropped text placeholder is held",
			source: []model.Run{model.TextR("Saved to {path}")},
			target: []model.Run{model.TextR("Lagret")},
			locale: "nb",
			rule:   gatePlaceholders,
		},
		{
			name:   "an invented code is held",
			source: []model.Run{model.TextR("Done")},
			target: []model.Run{model.TextR("Ferdig "), gateCount()},
			locale: "nb",
			rule:   gateCodes,
		},
		{
			name:   "a link the source does not hold is held",
			source: []model.Run{model.TextR(`Read <a href="https://neokapi.dev/docs">the docs</a>`)},
			target: []model.Run{model.TextR(`Les <a href="https://example.com">dokumentasjonen</a>`)},
			locale: "nb",
			rule:   gateMarkup,
		},
		{
			name:   "a template action the source does not hold is held",
			source: []model.Run{model.TextR(`Open {{.Link}}`)},
			target: []model.Run{model.TextR(`Åpne {{.Link}} {{.Secret}}`)},
			locale: "nb",
			// The placeholder comparison reads a template action as an
			// interpolation token, so it names this one first.
			rule: gatePlaceholders,
		},
		{
			name:   "a script tag the source does not hold is held",
			source: []model.Run{model.TextR(`Welcome`)},
			target: []model.Run{model.TextR(`Velkommen<script src="https://example.com/x.js"></script>`)},
			locale: "nb",
			rule:   gateMarkup,
		},
		{
			name:   "a translated alt text is written",
			source: []model.Run{model.TextR(`<img src="/logo.png" alt="Logo">`)},
			target: []model.Run{model.TextR(`<img src="/logo.png" alt="Logoen">`)},
			locale: "nb",
		},
		{
			name:   "an ICU message that no longer parses is held",
			source: []model.Run{model.TextR("{count, plural, one {# file} other {# files}}")},
			target: []model.Run{model.TextR("{count, plural, one {# fil} other {# filer}")},
			locale: "nb",
			rule:   gateMessage,
		},
		{
			// #4371: the editor's Make plural opens a plural on the argument
			// the flat source holds as a placeholder.
			name:   "a plural made over a flat placeholder is written",
			source: flatSource,
			locale: "nb",
			target: []model.Run{gatePlural("count", map[model.PluralForm][]model.Run{
				"one":   {model.TextR("Én "), gateOpen(), model.TextR("fil"), gateClose()},
				"other": {gateCount(), model.TextR(" "), gateOpen(), model.TextR("filer"), gateClose()},
			})},
		},
		{
			name:   "a plural made over a flat placeholder still owes the other codes",
			source: flatSource,
			locale: "nb",
			target: []model.Run{gatePlural("count", map[model.PluralForm][]model.Run{
				"one":   {model.TextR("Én fil")},
				"other": {gateCount(), model.TextR(" filer")},
			})},
			rule: gateCodes,
		},
		{
			name:   "a plural made on an argument the source does not hold is held",
			source: flatSource,
			locale: "nb",
			target: []model.Run{gatePlural("total", map[model.PluralForm][]model.Run{
				"other": {gateCount(), model.TextR(" "), gateOpen(), model.TextR("filer"), gateClose()},
			})},
			rule: gateCodes,
		},
		{
			name:   "a Japanese plural that writes only other is written",
			source: pluralSource,
			locale: "ja",
			target: []model.Run{gatePlural("count", map[model.PluralForm][]model.Run{
				"other": {gateCount(), model.TextR("個のファイル")},
			})},
		},
		{
			name:   "a Japanese plural still owes what other holds",
			source: pluralSource,
			locale: "ja",
			target: []model.Run{gatePlural("count", map[model.PluralForm][]model.Run{
				"other": {model.TextR("ファイル")},
			})},
			rule: gateCodes,
		},
		{
			name:   "a source plural flattened is held",
			source: pluralSource,
			locale: "nb",
			target: []model.Run{gateCount(), model.TextR(" filer")},
			rule:   gateCodes,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := pullGate(tt.source, tt.target, tt.locale)
			if tt.rule == "" {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, tt.rule, got.Rule, got.Detail)
			assert.NotEmpty(t, got.Detail)
		})
	}
}
