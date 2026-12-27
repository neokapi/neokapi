package tools_test

import (
	"slices"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCaseTransformToolUpper(t *testing.T) {
	t.Parallel()
	cfg := &tools.CaseTransformConfig{
		Mode:        tools.CaseUpper,
		ApplySource: true,
	}
	tl := tools.NewCaseTransformTool(cfg)

	assert.Equal(t, "case-transform", tl.Name())

	block := model.NewBlock("tu1", "Hello World")
	part := &model.Part{Type: model.PartBlock, Resource: block}
	result := processPart(t, tl, part)

	resultBlock := result.Resource.(*model.Block)
	assert.Equal(t, "HELLO WORLD", resultBlock.SourceText())
}

func TestCaseTransformToolLower(t *testing.T) {
	t.Parallel()
	cfg := &tools.CaseTransformConfig{
		Mode:        tools.CaseLower,
		ApplySource: true,
	}
	tl := tools.NewCaseTransformTool(cfg)

	block := model.NewBlock("tu1", "Hello World")
	part := &model.Part{Type: model.PartBlock, Resource: block}
	result := processPart(t, tl, part)

	resultBlock := result.Resource.(*model.Block)
	assert.Equal(t, "hello world", resultBlock.SourceText())
}

func TestCaseTransformToolTarget(t *testing.T) {
	t.Parallel()
	cfg := &tools.CaseTransformConfig{
		Mode:         tools.CaseUpper,
		ApplySource:  false,
		ApplyTarget:  true,
		TargetLocale: model.LocaleFrench,
	}
	tl := tools.NewCaseTransformTool(cfg)

	block := model.NewBlock("tu1", "Hello")
	block.SetTargetText(model.LocaleFrench, "Bonjour")
	part := &model.Part{Type: model.PartBlock, Resource: block}
	result := processPart(t, tl, part)

	resultBlock := result.Resource.(*model.Block)
	assert.Equal(t, "Hello", resultBlock.SourceText()) // Unchanged
	assert.Equal(t, "BONJOUR", resultBlock.TargetText(model.LocaleFrench))
}

func TestCaseTransformConfigValidation(t *testing.T) {
	t.Parallel()
	cfg := &tools.CaseTransformConfig{Mode: "invalid"}
	err := cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid Mode")

	cfg = &tools.CaseTransformConfig{Mode: tools.CaseUpper, ApplyTarget: true}
	err = cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "TargetLocale")

	cfg = &tools.CaseTransformConfig{Mode: tools.CaseLower}
	err = cfg.Validate()
	require.NoError(t, err)
}

// What a program reads keeps its case: {NAME} is not filled at run time, and
// %D prints an error in place of the number.
func TestCaseTransformKeepsWhatAProgramReads(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, text, upper, lower string }{
		{"a placeholder", "Hello {Name}", "HELLO {Name}", "hello {Name}"},
		{"other placeholder styles", "In {{Dir}}, ${Home} and <0>Bold</0>", "IN {{Dir}}, ${Home} AND <0>BOLD</0>", "in {{Dir}}, ${Home} and <0>bold</0>"},
		{"printf conversions", "%(User)s has %d of %1$s, %-10.2f and %lld", "%(User)s HAS %d OF %1$s, %-10.2f AND %lld", "%(User)s has %d of %1$s, %-10.2f and %lld"},
		{"a percentage is prose", "50% of Users", "50% OF USERS", "50% of users"},
		{"a plural", "{Count, plural, one {# File} other {# Files of {Owner}}} left", "{Count, plural, one {# FILE} other {# FILES OF {Owner}}} LEFT", "{Count, plural, one {# file} other {# files of {Owner}}} left"},
		{"a tag and its attributes", `Read <a href="/Docs/Start">the Docs</a>`, `READ <a href="/Docs/Start">THE DOCS</a>`, `read <a href="/Docs/Start">the docs</a>`},
		{"a character reference", "Terms&nbsp;&amp; Use", "TERMS&nbsp;&amp; USE", "terms&nbsp;&amp; use"},
		{"an address", "See https://example.com/Docs Now", "SEE https://example.com/Docs NOW", "see https://example.com/Docs now"},
		{"inline code", "Run `kapi Check` Now", "RUN `kapi Check` NOW", "run `kapi Check` now"},
		{"a brace with no partner", "Press { To open", "PRESS { TO OPEN", "press { to open"},
		{"letters of more than one byte", "Ærlig {Navn} Øl", "ÆRLIG {Navn} ØL", "ærlig {Navn} øl"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for mode, want := range map[tools.CaseMode]string{tools.CaseUpper: tc.upper, tools.CaseTitle: tc.upper, tools.CaseLower: tc.lower} {
				tl := tools.NewCaseTransformTool(&tools.CaseTransformConfig{Mode: mode, ApplySource: true})
				got := runTransform(t, tl, model.NewBlock("tu1", tc.text))
				assert.Equal(t, want, got.SourceText(), "%s", mode)
			}
		})
	}
}

// A run marked no-translate (a code span, a <kbd>) keeps its text, on its own
// and inside a plural form.
func TestCaseTransformKeepsNoTranslateRuns(t *testing.T) {
	t.Parallel()
	code := model.Run{Text: &model.TextRun{Text: "make build", NoTranslate: true}}
	runs := []model.Run{model.TextR("run "), code, model.TextR(" now")}
	block := &model.Block{ID: "tu1", Translatable: true}
	block.SetSourceRuns(append(slices.Clone(runs), model.PluralR(model.PluralRun{Pivot: "n",
		Forms: map[model.PluralForm][]model.Run{model.PluralOther: runs}})))

	got := runTransform(t, tools.NewCaseTransformTool(&tools.CaseTransformConfig{Mode: tools.CaseUpper, ApplySource: true}), block).SourceRuns()

	want := []model.Run{model.TextR("RUN "), code, model.TextR(" NOW")}
	require.Len(t, got, 4)
	assert.Equal(t, want, got[:3])
	require.NotNil(t, got[3].Plural)
	assert.Equal(t, want, got[3].Plural.Forms[model.PluralOther])
}
