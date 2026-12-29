package tools_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/edit"
	corememory "github.com/neokapi/neokapi/core/memory"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/tools"
)

// TestMemoryLeverageLeavesARejectedUnitForTheDrafter: a unit a reviewer
// rejected a draft of is not filled from content memory, which could only hand
// back wording the reviewer has already seen. A unit nobody rejected is filled
// as before.
func TestMemoryLeverageLeavesARejectedUnitForTheDrafter(t *testing.T) {
	t.Parallel()
	provider := &mockBlockMemoryProvider{
		match: corememory.Match{TargetRuns: iconTargetRuns(), Score: 100, Exact: true},
		found: true,
	}
	cfg := &tools.MemoryLeverageConfig{
		TargetLocale: model.LocaleFrench, SourceLocale: model.LocaleEnglish, FillTarget: true, Memory: provider,
		ReviewFeedback: tool.ReviewFeedback{"tu1": {Rejections: []tool.ReviewRejection{{Note: "Too formal."}}}},
	}
	result := processPart(t, tools.NewMemoryLeverageTool(cfg), &model.Part{Type: model.PartBlock, Resource: iconBlock("tu1")})
	_, ok := result.Resource.(*model.Block).Edition(model.Variant(model.LocaleFrench))
	assert.False(t, ok, "the rejected unit is left for the drafter")

	other := processPart(t, tools.NewMemoryLeverageTool(cfg), &model.Part{Type: model.PartBlock, Resource: iconBlock("tu2")})
	_, ok = other.Resource.(*model.Block).Edition(model.Variant(model.LocaleFrench))
	assert.True(t, ok, "a unit nobody rejected is filled as before")
}

// TestMemoryLeverageFillsTheTranslationOfTheFile: a unit whose file
// has an approved or an edited translation is filled with it, run for run, and the content
// memory is asked for every other unit. The unit goes on as before where the
// translation lacks a code of the source or breaks a term rule, where a reviewer
// rejected it or a person asked for another draft, and where recycling leaves a
// target alone.
func TestMemoryLeverageFillsTheTranslationOfTheFile(t *testing.T) {
	t.Parallel()
	fr := model.Variant(model.LocaleFrench)
	words := func(s string) model.Run { return model.Run{Text: &model.TextRun{Text: s}} }
	icon := iconTargetRuns()[0]
	approved := []model.Run{icon, words(" Mettre en place")}
	plural := []model.Run{{Plural: &model.PluralRun{Pivot: "count", Forms: map[model.PluralForm][]model.Run{
		model.PluralOne: {words("# bateau")}, model.PluralOther: {words("# bateaux")},
	}}}}
	pluralBlock := model.NewBlock("tu1", "")
	pluralBlock.SetSourceRuns([]model.Run{{Plural: &model.PluralRun{Pivot: "count", Forms: map[model.PluralForm][]model.Run{
		model.PluralOne: {words("# boat")}, model.PluralOther: {words("# boats")},
	}}}})
	held := iconBlock("tu1")
	held.SetEdition(fr, model.Edition{Runs: []model.Run{icon, words(" Tenu")}})

	for _, tc := range []struct {
		name  string
		block *model.Block
		runs  []model.Run
		cfg   func(*tools.MemoryLeverageConfig)
		want  []model.Run
	}{
		{name: "the file's own wording", block: iconBlock("tu1"), runs: approved, want: approved},
		{name: "every form of a plural", block: pluralBlock, runs: plural, want: plural},
		{name: "another unit", block: iconBlock("tu2"), runs: approved, want: iconTargetRuns()},
		{name: "a code of the source is missing", block: iconBlock("tu1"), runs: []model.Run{words("Mettre en place")}, want: iconTargetRuns()},
		{name: "a term rule is broken", block: iconBlock("tu1"), runs: approved, want: iconTargetRuns(), cfg: func(c *tools.MemoryLeverageConfig) {
			c.TermRules = []coreprofile.TermRule{{Term: "Install", Replacement: "Installer"}}
		}},
		{name: "a rejected unit", block: iconBlock("tu1"), runs: approved, cfg: func(c *tools.MemoryLeverageConfig) {
			c.ReviewFeedback = tool.ReviewFeedback{"tu1": {Rejections: []tool.ReviewRejection{{Note: "Too formal."}}}}
		}},
		{name: "a person asked for another draft", block: iconBlock("tu1"), runs: approved, cfg: func(c *tools.MemoryLeverageConfig) {
			c.Redraft = tool.ReviewFeedbackGrant{Redraft: "tu1"}
		}},
		{name: "a target is there already", block: held, runs: approved, want: []model.Run{icon, words(" Tenu")}, cfg: func(c *tools.MemoryLeverageConfig) {
			c.FillIfTargetIsEmpty = true
		}},
	} {
		of := map[string][]model.Run{"tu1": tc.runs}
		for kind, grant := range map[string]tool.ReviewFeedbackGrant{"approved": {Approved: of}, "edited": {Edited: of}} {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				cfg := &tools.MemoryLeverageConfig{
					TargetLocale: model.LocaleFrench, SourceLocale: model.LocaleEnglish, FillTarget: true,
					Memory:   &mockBlockMemoryProvider{match: corememory.Match{TargetRuns: iconTargetRuns(), Score: 100, Exact: true}, found: true},
					Approved: grant,
				}
				if tc.cfg != nil {
					tc.cfg(cfg)
				}
				result := processPart(t, tools.NewMemoryLeverageTool(cfg), &model.Part{Type: model.PartBlock, Resource: tc.block.CopyEditionSet()})
				assert.Equal(t, tc.want, result.Resource.(*model.Block).TargetRuns(model.LocaleFrench))
			})
		}
	}
}

// An edit that lost a placeholder written as text goes to the steps after the
// file's own wording, here the content memory.
func TestMemoryLeverage_AnEditThatLostAPlaceholderDoesNotFill(t *testing.T) {
	t.Parallel()
	words := func(text string) []model.Run { return []model.Run{{Text: &model.TextRun{Text: text}}} }
	remembered := words("Ouvert jusqu'à {until}")
	for text, want := range map[string][]model.Run{"Ouvert": remembered, "Encore ouvert jusqu'à {until}": words("Encore ouvert jusqu'à {until}")} {
		cfg := &tools.MemoryLeverageConfig{
			TargetLocale: model.LocaleFrench, SourceLocale: model.LocaleEnglish, FillTarget: true,
			Memory:   &mockBlockMemoryProvider{match: corememory.Match{TargetRuns: remembered, Score: 100, Exact: true}, found: true},
			Approved: tool.ReviewFeedbackGrant{Edited: map[string][]model.Run{"tu1": words(text)}},
		}
		result := processPart(t, tools.NewMemoryLeverageTool(cfg), &model.Part{Type: model.PartBlock, Resource: model.NewBlock("tu1", "Open until {until}")})
		assert.Equal(t, want, result.Resource.(*model.Block).TargetRuns(model.LocaleFrench))
	}
}

// A translation that somebody made outside kapi stays, whatever the content memory
// has for the same source. One that somebody approved for that source takes its
// place, when it is exact, unambiguous and can be filled.
func TestMemoryLeverage_ATranslationFoundInTheFile(t *testing.T) {
	t.Parallel()
	words := func(text string) []model.Run { return []model.Run{{Text: &model.TextRun{Text: text}}} }
	source, own, other := "Open until {until}", words("Ouvert jusqu'à {until}"), words("Accessible jusqu'à {until}")
	approved := func(translation []model.Run) map[string]bool {
		return map[string]bool{tool.FilePairKey(words(source), translation): true}
	}
	for name, tc := range map[string]struct {
		match   corememory.Match
		none    bool
		inFiles map[string]bool
		own     []model.Run
		redraft string
		want    []model.Run
	}{
		"the memory has nothing":                  {none: true, want: own},
		"nobody approved the one of the memory":   {match: corememory.Match{TargetRuns: other, Exact: true}, want: own},
		"somebody approved it for another block":  {match: corememory.Match{TargetRuns: other, Exact: true}, inFiles: approved(other), want: other},
		"somebody approved it for another source": {match: corememory.Match{TargetRuns: other, Exact: true}, inFiles: map[string]bool{tool.FilePairKey(words("Closed"), other): true}, want: own},
		"the memory has several":                  {match: corememory.Match{TargetRuns: other, Exact: true, Ambiguous: true}, inFiles: approved(other), want: own},
		"its placeholder is missing":              {match: corememory.Match{TargetRuns: words("Accessible"), Exact: true}, inFiles: approved(words("Accessible")), want: own},
		"it has a placeholder too many":           {match: corememory.Match{TargetRuns: words("Accessible {until} {day}"), Exact: true}, inFiles: approved(words("Accessible {until} {day}")), want: own},
		"the file's own lost the placeholder":     {match: corememory.Match{TargetRuns: other, Exact: true}, own: words("Ouvert"), want: other},
		"the file's own has one too many":         {match: corememory.Match{TargetRuns: other, Exact: true}, own: words("Ouvert {until} {day}"), want: other},
		"a person asked for another draft of it":  {match: corememory.Match{TargetRuns: other, Exact: true}, redraft: "tu1"},
		"the memory has it for a cosmetic change": {match: corememory.Match{TargetRuns: other, Edit: edit.Cosmetic}, inFiles: approved(other), want: own},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if tc.own == nil {
				tc.own = own
			}
			tc.match.Score = 100
			cfg := &tools.MemoryLeverageConfig{
				TargetLocale: model.LocaleFrench, SourceLocale: model.LocaleEnglish, FillTarget: true,
				Memory:   &mockBlockMemoryProvider{match: tc.match, found: !tc.none},
				Approved: tool.ReviewFeedbackGrant{Found: map[string][]model.Run{"tu1": tc.own}, InFiles: tc.inFiles},
				Redraft:  tool.ReviewFeedbackGrant{Redraft: tc.redraft},
			}
			result := processPart(t, tools.NewMemoryLeverageTool(cfg), &model.Part{Type: model.PartBlock, Resource: model.NewBlock("tu1", source)})
			assert.Equal(t, tc.want, result.Resource.(*model.Block).TargetRuns(model.LocaleFrench))
		})
	}
}
