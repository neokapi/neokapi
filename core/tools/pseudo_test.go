package tools_test

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// processPart is a helper that sends a single Part through a tool and returns the result.
func processPart(t *testing.T, tl interface {
	Process(ctx context.Context, in <-chan *model.Part, out chan<- *model.Part) error
}, part *model.Part) *model.Part {
	t.Helper()
	in := make(chan *model.Part, 1)
	out := make(chan *model.Part, 1)
	in <- part
	close(in)

	err := tl.Process(t.Context(), in, out)
	close(out)
	require.NoError(t, err)

	result := <-out
	require.NotNil(t, result)
	return result
}

func TestPseudoTranslateTool(t *testing.T) {
	t.Parallel()
	cfg := &tools.PseudoConfig{
		ExpansionPercent: 0,
		Prefix:           "[",
		Suffix:           "]",
		TargetLocale:     "qps",
	}
	tl := tools.NewPseudoTranslateTool(cfg)

	assert.Equal(t, "pseudo-translate", tl.Name())
	assert.Contains(t, tl.Description(), "pseudo")

	block := model.NewBlock("tu1", "Hello")
	part := &model.Part{Type: model.PartBlock, Resource: block}
	result := processPart(t, tl, part)

	resultBlock := result.Resource.(*model.Block)
	targetText := resultBlock.TargetText("qps")

	// Should be wrapped in brackets.
	assert.NotEmpty(t, targetText)
	assert.Equal(t, '[', rune(targetText[0]))
	assert.Equal(t, ']', rune(targetText[len(targetText)-1]))

	// Should contain accented characters, not the original ASCII.
	assert.NotContains(t, targetText, "Hello")
	// The 'e' in "Hello" should have been replaced with 'é'.
	assert.Contains(t, targetText, "\u00e9")
	// The 'o' in "Hello" should have been replaced with 'ö'.
	assert.Contains(t, targetText, "\u00f6")

	// Pseudo output is a placeholder: it must be stamped `draft`, never
	// `translated`, so ship-gate coverage never counts it as real translation.
	tgt, ok := resultBlock.Edition(model.Variant("qps"))
	if assert.True(t, ok) {
		assert.Equal(t, model.Status(model.TargetStatusDraft), tgt.Status)
		assert.Equal(t, "pseudo-translate", tgt.Origin.Tool)
	}
}

func TestPseudoTranslateToolPreservesPlaceholders(t *testing.T) {
	t.Parallel()
	// `{count}` is a runtime-substituted placeholder — the braces +
	// identifier are a lookup key, not translator-facing copy.
	// Accenting its characters breaks runtime replacement.
	cfg := &tools.PseudoConfig{
		Prefix:       "\u2592 ",
		Suffix:       " \u2592",
		TargetLocale: "qps",
	}
	tl := tools.NewPseudoTranslateTool(cfg)

	block := model.NewBlock("tu1", "{count} step(s)")
	part := &model.Part{Type: model.PartBlock, Resource: block}
	result := processPart(t, tl, part)

	target := result.Resource.(*model.Block).TargetText("qps")
	assert.Contains(t, target, "{count}", "placeholder name must stay literal: %q", target)
	assert.Contains(t, target, "šţéþ", "static text around the placeholder should still accent")
}

// A catalog read as plain text carries an ICU plural or select as text. The
// text of each form is transformed, so a form left untranslated stands out in
// the pseudo locale, while the argument name, the keyword, the selectors, `#`
// and every placeholder stay as the runtime reads them.
func TestPseudoTranslateToolTransformsICUForms(t *testing.T) {
	t.Parallel()
	cfg := &tools.PseudoConfig{Prefix: "▒ ", Suffix: " ▒", TargetLocale: "qps"}
	tl := tools.NewPseudoTranslateTool(cfg)

	tests := []struct {
		name   string
		source string
		want   string
	}{
		{
			name:   "plural with an exact selector and a nested placeholder",
			source: "{count, plural, =0 {Your cart is empty} one {# item for {name}} other {# items}}",
			want:   "▒ {count, plural, =0 {Ýöüŕ çàŕţ îš éḿþţý} one {# îţéḿ ƒöŕ {name}} other {# îţéḿš}} ▒",
		},
		{
			name:   "select",
			source: "{gender, select, female {She replied} other {They replied}}",
			want:   "▒ {gender, select, female {Šĥé ŕéþļîéđ} other {Ţĥéý ŕéþļîéđ}} ▒",
		},
		{
			name:   "selectordinal with an offset, text around it",
			source: "You came {place, selectordinal, offset:1 one {#st} other {#th}} today",
			want:   "▒ Ýöü çàḿé {place, selectordinal, offset:1 one {#šţ} other {#ţĥ}} ţöđàý ▒",
		},
		{
			name:   "plural nested in a select form",
			source: "{who, select, me {{n, plural, one {# file} other {# files}}} other {Files}}",
			want:   "▒ {who, select, me {{n, plural, one {# ƒîļé} other {# ƒîļéš}}} other {Ƒîļéš}} ▒",
		},
		{
			name:   "number argument and double braces stay whole",
			source: "{n, number, integer} of {{total}}",
			want:   "▒ {n, number, integer} öƒ {{total}} ▒",
		},
		{
			name:   "unbalanced brace is copied from there on",
			source: "Open { a brace",
			want:   "▒ Öþéñ { a brace ▒",
		},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			block := model.NewBlock("tu"+strconv.Itoa(i), tt.source)
			result := processPart(t, tl, &model.Part{Type: model.PartBlock, Resource: block})
			assert.Equal(t, tt.want, result.Resource.(*model.Block).TargetText("qps"))
		})
	}
}

func TestPseudoTranslateToolPreservesPrintfVerbs(t *testing.T) {
	t.Parallel()
	// A catalog read as plain JSON carries printf conversions as text rather
	// than as placeholder runs. The runtime formats them, so an accented verb
	// prints as `%!đ(int=3)` in Go.
	cfg := &tools.PseudoConfig{
		Prefix:       "▒ ",
		Suffix:       " ▒",
		TargetLocale: "qps",
	}
	tl := tools.NewPseudoTranslateTool(cfg)

	tests := []struct {
		source string
		want   []string
	}{
		{"Total: %d tool(s)", []string{"%d", "Ţöţàļ"}},
		{"%[1]s of %[2]d", []string{"%[1]s", "%[2]d", "öƒ"}},
		{"%1$@ and %lld items", []string{"%1$@", "%lld", "îţéḿš"}},
		{"%-10s|%.2f|%%", []string{"%-10s", "%.2f", "%%"}},
		{"%(name)s signed in", []string{"%(name)s", "šîĝñéđ"}},
		// A space is not a flag: the percent sign in prose is left as it is
		// and the word after it still accents.
		{"50% of the text", []string{"50% öƒ"}},
	}
	for i, tt := range tests {
		block := model.NewBlock("tu"+strconv.Itoa(i), tt.source)
		result := processPart(t, tl, &model.Part{Type: model.PartBlock, Resource: block})
		target := result.Resource.(*model.Block).TargetText("qps")
		for _, want := range tt.want {
			assert.Contains(t, target, want, "source %q", tt.source)
		}
	}
}

// A block of whitespace or inline codes alone has no text to translate, so it
// gets no target and no markers that would put text where the file has none.
func TestPseudoTranslateToolSkipsBlocksWithoutText(t *testing.T) {
	t.Parallel()
	tl := tools.NewPseudoTranslateTool(&tools.PseudoConfig{Prefix: "▒ ", Suffix: " ▒", TargetLocale: "qps"})

	blank := model.NewBlock("tu1", "\n  \n")
	result := processPart(t, tl, &model.Part{Type: model.PartBlock, Resource: blank})
	assert.Empty(t, result.Resource.(*model.Block).TargetText("qps"), "whitespace-only block")

	codeOnly := model.NewBlock("tu2", "")
	codeOnly.SetSourceRuns([]model.Run{
		{Ph: &model.PlaceholderRun{ID: "1", Type: "fmt:image"}},
		{Text: &model.TextRun{Text: " "}},
	})
	result = processPart(t, tl, &model.Part{Type: model.PartBlock, Resource: codeOnly})
	assert.Empty(t, result.Resource.(*model.Block).TargetText("qps"), "code-only block")

	text := model.NewBlock("tu3", "Hello")
	result = processPart(t, tl, &model.Part{Type: model.PartBlock, Resource: text})
	assert.Equal(t, "▒ Ĥéļļö ▒", result.Resource.(*model.Block).TargetText("qps"))
}

func TestPseudoTranslateToolPreservesMarkupTags(t *testing.T) {
	t.Parallel()
	// A YAML or JSON string carries HTML as text rather than as code runs.
	// The consumer parses the tags, so `<ƃ>` would no longer be bold.
	cfg := &tools.PseudoConfig{
		Prefix:       "▒ ",
		Suffix:       " ▒",
		TargetLocale: "qps",
	}
	tl := tools.NewPseudoTranslateTool(cfg)

	tests := []struct {
		source string
		want   []string
	}{
		{"<b>Bold</b> text", []string{"<b>Ƃöļđ</b>", "ţéẋţ"}},
		{`Visit <a href="https://example.com/x">site</a>`, []string{`<a href="https://example.com/x">`, "</a>", "šîţé"}},
		{"Line<br/>break<br />end", []string{"<br/>", "<br />", "ƃŕéàķ"}},
		// Prose with a bare angle bracket is text and accents.
		{"a < b and c > d", []string{"à < ƃ"}},
		{"love <3 you", []string{"<3 ýöü"}},
	}
	for i, tt := range tests {
		block := model.NewBlock("tu"+strconv.Itoa(i), tt.source)
		result := processPart(t, tl, &model.Part{Type: model.PartBlock, Resource: block})
		target := result.Resource.(*model.Block).TargetText("qps")
		for _, want := range tt.want {
			assert.Contains(t, target, want, "source %q", tt.source)
		}
	}
}

func TestPseudoTranslateToolWithExpansion(t *testing.T) {
	t.Parallel()
	cfg := &tools.PseudoConfig{
		ExpansionPercent: 50,
		Prefix:           "[",
		Suffix:           "]",
		TargetLocale:     "qps",
	}
	tl := tools.NewPseudoTranslateTool(cfg)

	block := model.NewBlock("tu1", "Hello")
	part := &model.Part{Type: model.PartBlock, Resource: block}
	result := processPart(t, tl, part)

	resultBlock := result.Resource.(*model.Block)
	targetText := resultBlock.TargetText("qps")

	// With 50% expansion on 5 chars, should add padding of 2 tildes + space.
	// Total should be longer than just accented + brackets.
	assert.Contains(t, targetText, "~~")
	assert.Greater(t, len([]rune(targetText)), len([]rune("[Ĥéļļö]")))
}

func TestPseudoTranslateToolSkipsNonTranslatable(t *testing.T) {
	t.Parallel()
	cfg := &tools.PseudoConfig{
		TargetLocale: "qps",
		Prefix:       "[",
		Suffix:       "]",
	}
	tl := tools.NewPseudoTranslateTool(cfg)

	block := model.NewBlock("tu1", "Hello")
	block.Translatable = false
	part := &model.Part{Type: model.PartBlock, Resource: block}
	result := processPart(t, tl, part)

	resultBlock := result.Resource.(*model.Block)
	assert.False(t, resultBlock.HasTarget("qps"))
}

func TestPseudoTranslateToolCustomPrefixSuffix(t *testing.T) {
	t.Parallel()
	cfg := &tools.PseudoConfig{
		Prefix:       "<<",
		Suffix:       ">>",
		TargetLocale: "qps",
	}
	tl := tools.NewPseudoTranslateTool(cfg)

	block := model.NewBlock("tu1", "Test")
	part := &model.Part{Type: model.PartBlock, Resource: block}
	result := processPart(t, tl, part)

	resultBlock := result.Resource.(*model.Block)
	targetText := resultBlock.TargetText("qps")

	assert.GreaterOrEqual(t, len(targetText), 4)
	assert.Equal(t, "<<", targetText[:2])
	assert.Equal(t, ">>", targetText[len(targetText)-2:])
}

// linkRuns builds the Run sequence for "Click <a>here</a>".
func linkRuns() []model.Run {
	return []model.Run{
		{Text: &model.TextRun{Text: "Click "}},
		{PcOpen: &model.PcOpenRun{ID: "1", Type: "link", Data: "<a>"}},
		{Text: &model.TextRun{Text: "here"}},
		{PcClose: &model.PcCloseRun{ID: "1", Type: "link", Data: "</a>"}},
	}
}

// placeholderRuns builds the Run sequence for "{count} items found"
// with count as an inline placeholder — mirrors what neokapi-i18n's
// extractor emits for `<span>{count} items found</span>`.
func placeholderRuns() []model.Run {
	return []model.Run{
		{Ph: &model.PlaceholderRun{ID: "1", Type: "jsx:var", Data: "{count}", Equiv: "count"}},
		{Text: &model.TextRun{Text: " items found"}},
	}
}

func TestPseudoTranslateToolWrapsPlaceholderRunsOnce(t *testing.T) {
	t.Parallel()
	// Regression: pseudoTranslateRuns used to wrap EACH text run
	// with prefix/suffix, so a block like "{count} items" rendered
	// as "{count}▒ items ▒" — looking like a splice bug. The wrap
	// must happen once, around the whole sequence.
	cfg := &tools.PseudoConfig{
		Prefix:       "\u2592 ",
		Suffix:       " \u2592",
		TargetLocale: "qps",
	}
	tl := tools.NewPseudoTranslateTool(cfg)

	block := model.NewRunsBlock("tu1", placeholderRuns())
	part := &model.Part{Type: model.PartBlock, Resource: block}
	result := processPart(t, tl, part)

	runs := result.Resource.(*model.Block).TargetRuns("qps")

	// Placeholder survives verbatim.
	var phs int
	for _, r := range runs {
		if r.Ph != nil {
			phs++
			assert.Equal(t, "count", r.Ph.Equiv)
		}
	}
	assert.Equal(t, 1, phs)

	// Exactly ONE shade marker opens the sequence and ONE closes it —
	// no per-text-run wrapping.
	plain := model.RunsPlainText(runs)
	assert.Equal(t, 2, strings.Count(plain, "\u2592"), "expected exactly two shade markers in %q", plain)
	assert.True(t, strings.HasPrefix(plain, "\u2592 "), "plain should start with shade+space: %q", plain)
	assert.True(t, strings.HasSuffix(plain, " \u2592"), "plain should end with space+shade: %q", plain)
}

func TestPseudoTranslateToolPreservesSpans(t *testing.T) {
	t.Parallel()
	cfg := &tools.PseudoConfig{
		Prefix:       "[",
		Suffix:       "]",
		TargetLocale: "qps",
	}
	tl := tools.NewPseudoTranslateTool(cfg)

	block := model.NewRunsBlock("tu1", linkRuns())
	part := &model.Part{Type: model.PartBlock, Resource: block}
	result := processPart(t, tl, part)

	resultBlock := result.Resource.(*model.Block)

	require.True(t, resultBlock.HasTarget("qps"))
	runs := resultBlock.TargetRuns("qps")
	require.NotNil(t, runs)

	// Inline-code runs should be preserved (PcOpen + PcClose).
	var pcOpens, pcCloses int
	for _, r := range runs {
		switch {
		case r.PcOpen != nil:
			pcOpens++
			assert.Equal(t, "link", r.PcOpen.Type)
			assert.Equal(t, "1", r.PcOpen.ID)
		case r.PcClose != nil:
			pcCloses++
			assert.Equal(t, "1", r.PcClose.ID)
		}
	}
	assert.Equal(t, 1, pcOpens)
	assert.Equal(t, 1, pcCloses)

	// The TextRuns combined should be bracket-wrapped and accented.
	plain := model.RunsPlainText(runs)
	assert.Equal(t, '[', rune(plain[0]))
	assert.Equal(t, ']', rune(plain[len(plain)-1]))
	assert.NotContains(t, plain, "Click")
	assert.NotContains(t, plain, "here")
}

func TestPseudoTranslateToolSpansWithExpansion(t *testing.T) {
	t.Parallel()
	cfg := &tools.PseudoConfig{
		ExpansionPercent: 50,
		Prefix:           "[",
		Suffix:           "]",
		TargetLocale:     "qps",
	}
	tl := tools.NewPseudoTranslateTool(cfg)

	block := model.NewRunsBlock("tu1", linkRuns())
	part := &model.Part{Type: model.PartBlock, Resource: block}
	result := processPart(t, tl, part)

	resultBlock := result.Resource.(*model.Block)
	runs := resultBlock.TargetRuns("qps")

	// Expansion padding should appear in the text projection.
	assert.Contains(t, model.RunsPlainText(runs), "~~")

	// Inline-code runs preserved.
	var pcOpens, pcCloses int
	for _, r := range runs {
		switch {
		case r.PcOpen != nil:
			pcOpens++
		case r.PcClose != nil:
			pcCloses++
		}
	}
	assert.Equal(t, 1, pcOpens)
	assert.Equal(t, 1, pcCloses)
}

func TestPseudoConfigValidation(t *testing.T) {
	t.Parallel()
	cfg := &tools.PseudoConfig{ExpansionPercent: -1, TargetLocale: "qps"}
	err := cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ExpansionPercent")

	cfg.ExpansionPercent = 0
	cfg.TargetLocale = ""
	err = cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "TargetLocale")

	cfg.TargetLocale = "qps"
	err = cfg.Validate()
	require.NoError(t, err)
}
