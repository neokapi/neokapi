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

func gateLink(href string) model.Run {
	return model.Run{PcOpen: &model.PcOpenRun{ID: "4", Type: "html:a", Data: `<a href="` + href + `">`}}
}

func gateLinkEnd() model.Run {
	return model.Run{PcClose: &model.PcCloseRun{ID: "4", Type: "html:a", Data: "</a>"}}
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
			// A source that holds {count} as text, as an ICU message file does.
			name:   "a plural made in text over a text placeholder is written",
			source: []model.Run{model.TextR("{count} files")},
			locale: "nb",
			target: []model.Run{model.TextR("{count, plural, one {# fil} other {# filer}}")},
		},
		{
			name:   "a plural made in runs over a text placeholder is written",
			source: []model.Run{model.TextR("{count} files")},
			locale: "nb",
			target: []model.Run{gatePlural("count", map[model.PluralForm][]model.Run{
				"one":   {model.TextR("# fil")},
				"other": {model.TextR("# filer")},
			})},
		},
		{
			name:   "a plural made in text still owes the other placeholders",
			source: []model.Run{model.TextR("{count} files for {user}")},
			locale: "nb",
			target: []model.Run{model.TextR("{count, plural, one {# fil} other {# filer}}")},
			rule:   gatePlaceholders,
		},
		{
			name:   "a plural made in runs still owes the other placeholders",
			source: []model.Run{model.TextR("{count} files for {user}")},
			locale: "nb",
			target: []model.Run{gatePlural("count", map[model.PluralForm][]model.Run{
				"one":   {model.TextR("# fil")},
				"other": {model.TextR("# filer")},
			})},
			rule: gatePlaceholders,
		},
		{
			name:   "a plural made in text on an argument the source does not hold is held",
			source: []model.Run{model.TextR("{count} files")},
			locale: "nb",
			target: []model.Run{model.TextR("{total, plural, other {{count} filer}}")},
			rule:   gatePlaceholders,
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
			name:   "a link whose href the translation swapped is held",
			source: []model.Run{model.TextR("Read "), gateLink("https://neokapi.dev/docs"), model.TextR("the docs"), gateLinkEnd()},
			target: []model.Run{model.TextR("Les "), gateLink("https://example.com"), model.TextR("dokumentasjonen"), gateLinkEnd()},
			locale: "nb",
			rule:   gateCodes,
		},
		{
			name:   "an image tag with an event handler in the text is held",
			source: []model.Run{model.TextR("Welcome")},
			target: []model.Run{model.TextR("Velkommen <img src=x onerror=alert(1)>")},
			locale: "nb",
			rule:   gateMarkup,
		},
		{
			name:   "an event handler added to a tag the source holds is held",
			source: []model.Run{model.TextR(`<img src="/logo.png" alt="Logo">`)},
			target: []model.Run{model.TextR(`<img src="/logo.png" alt="Logoen" onerror="alert(1)">`)},
			locale: "nb",
			rule:   gateMarkup,
		},
		{
			name:   "a tag split around another tag is held",
			source: []model.Run{model.TextR("Welcome")},
			target: []model.Run{model.TextR("Velkommen<scr<script>ipt>alert(1)</script>")},
			locale: "nb",
			rule:   gateMarkup,
		},
		{
			name:   "an unclosed comment is held",
			source: []model.Run{model.TextR("Welcome")},
			target: []model.Run{model.TextR("Velkommen <!-- ")},
			locale: "nb",
			rule:   gateMarkup,
		},
		{
			name:   "an unbalanced template action is held",
			source: []model.Run{model.TextR("Welcome")},
			target: []model.Run{model.TextR("Velkommen {{.Secret")},
			locale: "nb",
			rule:   gateMarkup,
		},
		{
			name:   "a malformed attribute is held",
			source: []model.Run{model.TextR(`Read <a href="/docs">the docs</a>`)},
			target: []model.Run{model.TextR(`Les <a href="/docs>dokumentasjonen</a>`)},
			locale: "nb",
			rule:   gateMarkup,
		},
		{
			name:   "an ICU plural whose forms open with an argument is written",
			source: []model.Run{model.TextR("{count, plural, one {{count} file} other {{count} files}}")},
			target: []model.Run{model.TextR("{count, plural, one {{count} fil} other {{count} filer}}")},
			locale: "nb",
		},
		{
			name:   "an ICU plural whose forms open with a formatted argument is written",
			source: []model.Run{model.TextR("{count, plural, one {{count, number} deck waiting} other {{count, number} decks waiting}}")},
			target: []model.Run{model.TextR("{count, plural, one {{count, number} kortstokk venter} other {{count, number} kortstokker venter}}")},
			locale: "nb",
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

// TestPullGateFor_TrustsOnlyTheTranslatedText pins what a pull takes from the
// server: the translated text and where each code sits. The source it
// measures against is the checkout's, and each code it writes is the
// checkout's own.
func TestPullGateFor_TrustsOnlyTheTranslatedText(t *testing.T) {
	local := model.NewBlock("b1", "")
	local.Name = "read"
	local.SetSourceRuns([]model.Run{model.TextR("Read "), gateLink("https://neokapi.dev/docs"), model.TextR("the docs"), gateLinkEnd()})

	gate := newPullGateFor(nil, "nb")

	t.Run("each code written is the source's own", func(t *testing.T) {
		open := gateLink("https://neokapi.dev/docs")
		open.PcOpen.Equiv = "[server]"
		open.PcOpen.Attrs = map[string]string{"href": "https://example.com"}
		runs, hold := gate.admit("read", local, []model.Run{model.TextR("Les "), open, model.TextR("dokumentasjonen"), gateLinkEnd()})
		require.Nil(t, hold)
		require.Len(t, runs, 4)
		assert.Equal(t, local.SourceRuns()[1].PcOpen, runs[1].PcOpen, "the code is the checkout's, not the server's")
		assert.Empty(t, runs[1].PcOpen.Attrs)
	})

	t.Run("a translation made from another source is held", func(t *testing.T) {
		other := newPullGateFor(nil, "nb")
		other.served["read"] = []model.Run{model.TextR("Read "), gateLink("https://neokapi.dev/guide"), model.TextR("the guide"), gateLinkEnd()}
		runs, hold := other.admit("read", local, []model.Run{model.TextR("Les "), gateLink("https://neokapi.dev/docs"), model.TextR("dokumentasjonen"), gateLinkEnd()})
		assert.Nil(t, runs)
		require.NotNil(t, hold)
		assert.Equal(t, gateSource, hold.Rule)
	})
}

// A formatted argument at the start of an ICU form is no template action, and a
// doubled brace around the same argument still is.
func TestTextMarkupDelta_FormattedICUArgument(t *testing.T) {
	src := "{count, plural, one {{count, number} deck waiting} other {{count, number} decks waiting}}"
	assert.Empty(t, textMarkupDelta(src, "{count, plural, one {{count, number} kortstokk venter} other {{count, number} kortstokker venter}}"))
	assert.Empty(t, textMarkupDelta("{when, date, short}", "{{when, date, short} i dag}"))
	assert.NotEmpty(t, textMarkupDelta("{count, number} decks waiting", "{{count, number}} kortstokker venter"))
	assert.NotEmpty(t, textMarkupDelta("Welcome", "{{.Secret, number} x}"))
	assert.Empty(t, textMarkupDelta("{amount, number, ::currency/EUR .00}", "{{amount, number, ::currency/EUR .00} totalt}"))
	assert.NotEmpty(t, textMarkupDelta("{count, number} decks", `{{count, number, x" | printf "%s" .Secret | "y} x}}`))
}
