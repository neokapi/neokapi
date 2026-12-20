package tools_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tools"
)

// The placeholder-integrity checks fail a target that rewrote a code span's
// command, wherever the translation moved it, and pass one that keeps it.
func TestRuleCheckFailsATargetThatChangedProtectedText(t *testing.T) {
	t.Parallel()
	source := []model.Run{
		model.TextR("Run "),
		{PcOpen: &model.PcOpenRun{ID: "1", Type: model.TypeInlineCode}},
		{Text: &model.TextRun{Text: "kapi version", NoTranslate: true}},
		{PcClose: &model.PcCloseRun{ID: "1", Type: model.TypeInlineCode}},
		model.TextR(" now"),
	}
	target := func(code string) []model.Run {
		return []model.Run{
			model.TextR("Exécutez maintenant "),
			{PcOpen: &model.PcOpenRun{ID: "1", Type: model.TypeInlineCode}},
			model.TextR(code),
			{PcClose: &model.PcCloseRun{ID: "1", Type: model.TypeInlineCode}},
		}
	}
	run := func(code string, placeholders bool) (bool, string) {
		cfg := tools.NewRuleCheckConfig(model.LocaleFrench)
		cfg.CheckPlaceholders = placeholders
		b := model.NewRunsBlock("b", source)
		b.Translatable = true
		b.SetTargetRuns(model.LocaleFrench, target(code))
		processPart(t, tools.NewRuleCheckTool(cfg), &model.Part{Type: model.PartBlock, Resource: b})
		f, ok := findFinding(checkFindings(b), tools.ProtectedTextCategory)
		if ok {
			assert.True(t, f.Fails)
		}
		return ok, f.OriginalText
	}

	found, text := run("kapi vérsion", true)
	require.True(t, found, "a rewritten command fails")
	assert.Equal(t, "kapi version", text)
	found, _ = run("kapi version", true)
	assert.False(t, found, "a moved but unchanged command passes")
	found, _ = run("kapi vérsion", false)
	assert.False(t, found, "the check runs with the placeholder-integrity checks")
}

// kapi check runs placeholder-check on a bilingual pair, so it fails the same
// rewritten command.
func TestPlaceholderCheckFailsATargetThatChangedProtectedText(t *testing.T) {
	t.Parallel()
	b := model.NewRunsBlock("b", []model.Run{
		model.TextR("Run "),
		{PcOpen: &model.PcOpenRun{ID: "1", Type: model.TypeInlineCode}},
		{Text: &model.TextRun{Text: "kapi version", NoTranslate: true}},
		{PcClose: &model.PcCloseRun{ID: "1", Type: model.TypeInlineCode}},
	})
	b.Translatable = true
	b.SetTargetRuns(model.LocaleFrench, []model.Run{
		model.TextR("Exécutez "),
		{PcOpen: &model.PcOpenRun{ID: "1", Type: model.TypeInlineCode}},
		model.TextR("kapi vérsion"),
		{PcClose: &model.PcCloseRun{ID: "1", Type: model.TypeInlineCode}},
	})
	tl := tools.NewPlaceholderCheckTool(tools.NewPlaceholderCheckConfig(model.LocaleFrench))
	processPart(t, tl, &model.Part{Type: model.PartBlock, Resource: b})
	f, ok := findFinding(checkFindings(b), tools.ProtectedTextCategory)
	require.True(t, ok)
	assert.True(t, f.Fails)
	assert.Equal(t, "kapi version", f.OriginalText)
}
