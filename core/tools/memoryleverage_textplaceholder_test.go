package tools_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	corememory "github.com/neokapi/neokapi/core/memory"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tools"
)

// A variable a reader kept as text ({{name}}, %s) carries no inline code, so
// the code check sees nothing to lose. Recycle compares the placeholders in the
// text too: a target that drops, adds or renames one is never filled, on the
// block path or the text path. A target that keeps them fills as before.
func TestMemoryLeverageRefusesATargetThatLosesATextPlaceholder(t *testing.T) {
	t.Parallel()
	const source = "Project: {{name}} has %d files"
	tests := []struct {
		name   string
		target string
		fills  bool
	}{
		{"keeps the placeholders", "Prosjekt: {{name}} har %d filer", true},
		{"spacing inside the braces", "Prosjekt: {{ name }} har %d filer", true},
		{"drops the variable", "Prosjektnavn har %d filer", false},
		{"renames the variable", "Prosjekt: {{title}} har %d filer", false},
		{"drops the verb", "Prosjekt: {{name}} har filer", false},
	}
	for _, tc := range tests {
		for _, path := range []string{"block", "text"} {
			t.Run(tc.name+"/"+path, func(t *testing.T) {
				t.Parallel()
				provider := &mockBlockMemoryProvider{}
				provider.exact = map[string]string{source: tc.target}
				if path == "block" {
					provider.match = corememory.Match{TargetRuns: []model.Run{{Text: &model.TextRun{Text: tc.target}}}, Score: 100, Exact: true}
					provider.found = true
				}
				cfg := &tools.MemoryLeverageConfig{TargetLocale: model.LocaleFrench, SourceLocale: model.LocaleEnglish, FuzzyThreshold: 70, Memory: provider}
				tl := tools.NewMemoryLeverageTool(cfg)
				rb := processPart(t, tl, &model.Part{Type: model.PartBlock, Resource: plainBlock("tu1", source)}).Resource.(*model.Block)
				tgt, ok := rb.Edition(model.Variant(model.LocaleFrench))
				if !tc.fills {
					assert.False(t, ok, "filled %q", model.RunsText(tgt.Runs))
					return
				}
				require.True(t, ok)
				assert.Equal(t, tc.target, model.RunsText(tgt.Runs))
			})
		}
	}
}
