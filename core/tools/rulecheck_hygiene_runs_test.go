package tools_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tools"
)

// The bilingual `qa.*` family shares the source-side hygiene family's defect
// class: its whitespace, adjacency and emptiness predicates read
// SourceText()/TargetText(), which drop inline-code runs and so change the shape
// of the content being judged. These tests hold the shape rules to run-aware
// boundaries on both sides of the pair.
//
// The rules that are genuinely about *characters* (charset encodability,
// forbidden/required characters, corruption, length ratios) deliberately keep
// reading the plain text. A sentinel is not a character the content contains, so
// feeding it to them would invent violations (U+FFFC is not ISO-8859-1
// encodable, for one).

func checkTx(s string) model.Run { return model.Run{Text: &model.TextRun{Text: s}} }

func checkPh(id, equiv string) model.Run {
	return model.Run{Ph: &model.PlaceholderRun{ID: id, Type: "jsx:var", Data: "{" + equiv + "}", Equiv: equiv}}
}

// checkRunCategories runs the qa tool over a source/target run pair and returns the
// finding categories.
func checkRunCategories(t *testing.T, sourceRuns, targetRuns []model.Run) []string {
	t.Helper()
	b := model.NewRunsBlock("u1", sourceRuns)
	b.SetTargetRuns(model.LocaleFrench, targetRuns)

	tl := tools.NewRuleCheckTool(tools.NewRuleCheckConfig(model.LocaleFrench))

	out := processPart(t, tl, &model.Part{Type: model.PartBlock, Resource: b})
	blk, ok := out.Resource.(*model.Block)
	require.True(t, ok)

	cats := make([]string, 0, 4)
	for _, f := range checkFindings(blk) {
		cats = append(cats, f.Category)
	}
	return cats
}

func TestRuleCheck_RunAwareShapeRules(t *testing.T) {
	tests := []struct {
		name    string
		source  []model.Run
		target  []model.Run
		want    []string
		wantNot []string
	}{
		{
			name:    "matching leading placeholders are not a whitespace mismatch",
			source:  []model.Run{checkPh("1", "price"), checkTx(" each")},
			target:  []model.Run{checkPh("1", "price"), checkTx(" chacun")},
			wantNot: []string{"leading-whitespace", "trailing-whitespace", "empty-target"},
		},
		{
			name:    "matching trailing placeholders are not a whitespace mismatch",
			source:  []model.Run{checkTx("Total: "), checkPh("1", "total")},
			target:  []model.Run{checkTx("Total : "), checkPh("1", "total")},
			wantNot: []string{"trailing-whitespace", "leading-whitespace"},
		},
		{
			name:    "a placeholder-only target is not empty",
			source:  []model.Run{checkPh("1", "price")},
			target:  []model.Run{checkPh("1", "price")},
			wantNot: []string{"empty-target", "empty-source"},
		},
		{
			name:    "space, placeholder, space in the target is not a double space",
			source:  []model.Run{checkTx("Hello "), checkPh("1", "name"), checkTx(" world")},
			target:  []model.Run{checkTx("Bonjour "), checkPh("1", "name"), checkTx(" monde")},
			wantNot: []string{"double-spaces"},
		},
		{
			name:    "the same word either side of a target placeholder is not a doubled word",
			source:  []model.Run{checkTx("the "), checkPh("1", "x"), checkTx(" the end")},
			target:  []model.Run{checkTx("le "), checkPh("1", "x"), checkTx(" le fin")},
			wantNot: []string{"doubled-word"},
		},
		{
			// "{relation} {concept}": nothing in the block is text to
			// translate, so a target that keeps it as it is the right one.
			name:    "a source of placeholders and spaces only is not same-as-source",
			source:  []model.Run{checkPh("1", "relation"), checkTx(" "), checkPh("2", "concept")},
			target:  []model.Run{checkPh("1", "relation"), checkTx(" "), checkPh("2", "concept")},
			wantNot: []string{"target-same-as-source"},
		},
		{
			// The same message in a format that keeps ICU arguments as text.
			name:    "a text source of interpolation tokens only is not same-as-source",
			source:  []model.Run{checkTx("{value} {label}")},
			target:  []model.Run{checkTx("{value} {label}")},
			wantNot: []string{"target-same-as-source"},
		},
		{
			// A YAML reference example whose value is one code span.
			name:    "a text source of one code span is not same-as-source",
			source:  []model.Run{checkTx("`translated`")},
			target:  []model.Run{checkTx("`translated`")},
			wantNot: []string{"target-same-as-source"},
		},
		{
			name:    "a text source of code spans and tokens only is not same-as-source",
			source:  []model.Run{checkTx("`--dnt` {value}")},
			target:  []model.Run{checkTx("`--dnt` {value}")},
			wantNot: []string{"target-same-as-source"},
		},
		{
			// `server.url` alone in a table cell, as a reader holds it.
			name:    "a source of one code span is not same-as-source",
			source:  codeSpan("1", "server.url"),
			target:  codeSpan("1", "server.url"),
			wantNot: []string{"target-same-as-source"},
		},
		{
			name:    "a source of code spans, codes and punctuation only is not same-as-source",
			source:  slices.Concat(codeSpan("1", "server.url"), []model.Run{checkTx(" / "), checkPh("2", "count"), checkTx(", ")}, codeSpan("3", "server.port")),
			target:  slices.Concat(codeSpan("1", "server.url"), []model.Run{checkTx(" / "), checkPh("2", "count"), checkTx(", ")}, codeSpan("3", "server.port")),
			wantNot: []string{"target-same-as-source"},
		},
		{
			name:    "a text source of printf tokens only is not same-as-source",
			source:  []model.Run{checkTx("%s: %d")},
			target:  []model.Run{checkTx("%s: %d")},
			wantNot: []string{"target-same-as-source"},
		},
		{
			name:    "a number, a web address or an e-mail address is not same-as-source",
			source:  []model.Run{checkTx("3.10 https://example.com/{lang}/start help@example.com www.example.com")},
			target:  []model.Run{checkTx("3.10 https://example.com/{lang}/start help@example.com www.example.com")},
			wantNot: []string{"target-same-as-source"},
		},
		{
			name:   "an identical text target with a unit beside its number still reads as same-as-source",
			source: []model.Run{checkTx("10 minutes")},
			target: []model.Run{checkTx("10 minutes")},
			want:   []string{"target-same-as-source"},
		},
		{
			name:   "an identical text target with words beside an address still reads as same-as-source",
			source: []model.Run{checkTx("Read https://example.com")},
			target: []model.Run{checkTx("Read https://example.com")},
			want:   []string{"target-same-as-source"},
		},
		{
			name:   "a sentence written on after an address without a space still reads as same-as-source",
			source: []model.Run{checkTx("https://example.com/a。请打开")},
			target: []model.Run{checkTx("https://example.com/a。请打开")},
			want:   []string{"target-same-as-source"},
		},
		{
			name:   "an address with letters outside ASCII still reads as same-as-source",
			source: []model.Run{checkTx("https://example.com/путь")},
			target: []model.Run{checkTx("https://example.com/путь")},
			want:   []string{"target-same-as-source"},
		},
		{
			name:    "an address with punctuation after it is not same-as-source",
			source:  []model.Run{checkTx("(https://example.com/a?b=1&c=[2]).。")},
			target:  []model.Run{checkTx("(https://example.com/a?b=1&c=[2]).。")},
			wantNot: []string{"target-same-as-source"},
		},
		{
			// Under the old flattening both sides read "Bonjour", so the target
			// looked identical to a source it does not resemble.
			name:    "text equal but placeholders moved is not same-as-source",
			source:  []model.Run{checkPh("1", "x"), checkTx("Bonjour")},
			target:  []model.Run{checkTx("Bonjour"), checkPh("1", "x")},
			wantNot: []string{"target-same-as-source"},
		},

		// Genuine positives.
		{
			name:   "a real leading-whitespace mismatch still fires",
			source: []model.Run{checkPh("1", "price"), checkTx(" each")},
			target: []model.Run{checkTx(" "), checkPh("1", "price"), checkTx(" chacun")},
			want:   []string{"leading-whitespace"},
		},
		{
			name:   "a real trailing-whitespace mismatch still fires",
			source: []model.Run{checkTx("Total: "), checkPh("1", "total")},
			target: []model.Run{checkTx("Total : "), checkPh("1", "total"), checkTx(" ")},
			want:   []string{"trailing-whitespace"},
		},
		{
			name:   "a real double space in the target still fires",
			source: []model.Run{checkTx("Hello "), checkPh("1", "name")},
			target: []model.Run{checkTx("Bonjour  "), checkPh("1", "name")},
			want:   []string{"double-spaces"},
		},
		{
			name:   "a real doubled word in the target still fires",
			source: []model.Run{checkPh("1", "x"), checkTx(" the end")},
			target: []model.Run{checkPh("1", "x"), checkTx(" le le fin")},
			want:   []string{"doubled-word"},
		},
		{
			// Two adjacent text runs have nothing between them: the join is
			// real text, so a defect spanning it is real. Both rules read the
			// same shared scanners as the source-side family (check.HygieneOverlay
			// / check.DoubledWord), so the two venues cannot diverge.
			name:   "a double space spanning two adjacent target text runs fires",
			source: []model.Run{checkTx("Hello world")},
			target: []model.Run{checkTx("Bonjour "), checkTx(" monde")},
			want:   []string{"double-spaces"},
		},
		{
			name:   "a doubled word spanning two adjacent target text runs fires",
			source: []model.Run{checkTx("the end")},
			target: []model.Run{checkTx("le "), checkTx("le fin")},
			want:   []string{"doubled-word"},
		},
		{
			name:   "a placeholder glued to the first of two identical target words does not hide the double",
			source: []model.Run{checkPh("1", "x"), checkTx("the end")},
			target: []model.Run{checkPh("1", "x"), checkTx("le le fin")},
			want:   []string{"doubled-word"},
		},
		{
			name:   "an identical text target with words beside its tokens still reads as same-as-source",
			source: []model.Run{checkTx("{count} items")},
			target: []model.Run{checkTx("{count} items")},
			want:   []string{"target-same-as-source"},
		},
		{
			name:   "an identical text target with words inside a braced run of prose still reads as same-as-source",
			source: []model.Run{checkTx("{draught, number}")},
			target: []model.Run{checkTx("{draught, number}")},
			want:   []string{"target-same-as-source"},
		},
		{
			name:   "an identical text target with words beside a code span still reads as same-as-source",
			source: []model.Run{checkTx("Run `kapi check` first")},
			target: []model.Run{checkTx("Run `kapi check` first")},
			want:   []string{"target-same-as-source"},
		},
		{
			name:   "an identical target with a word between its code spans still reads as same-as-source",
			source: slices.Concat(codeSpan("1", "server.url"), []model.Run{checkTx(" or ")}, codeSpan("2", "server.port")),
			target: slices.Concat(codeSpan("1", "server.url"), []model.Run{checkTx(" or ")}, codeSpan("2", "server.port")),
			want:   []string{"target-same-as-source"},
		},
		{
			name:   "an identical target inside another pair still reads as same-as-source",
			source: []model.Run{{PcOpen: &model.PcOpenRun{ID: "1", Type: "fmt:bold"}}, checkTx("Settings"), {PcClose: &model.PcCloseRun{ID: "1", Type: "fmt:bold"}}},
			target: []model.Run{{PcOpen: &model.PcOpenRun{ID: "1", Type: "fmt:bold"}}, checkTx("Settings"), {PcClose: &model.PcCloseRun{ID: "1", Type: "fmt:bold"}}},
			want:   []string{"target-same-as-source"},
		},
		{
			name:   "an identical target still reads as same-as-source",
			source: []model.Run{checkPh("1", "x"), checkTx(" Hello")},
			target: []model.Run{checkPh("1", "x"), checkTx(" Hello")},
			want:   []string{"target-same-as-source"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := checkRunCategories(t, tt.source, tt.target)
			for _, w := range tt.want {
				assert.Contains(t, got, w, "missing expected finding")
			}
			for _, w := range tt.wantNot {
				assert.NotContains(t, got, w, "false positive")
			}
		})
	}
}

// TestRuleCheck_TargetSameAsSourceWithCodes pins Okapi's targetSameAsSourceWithCodes:
// CODE_DATA_ONLY when set (text AND codes must match), IGNORE_CODE when clear
// (text and code positions only). See GeneralChecker.java and its
// testTARGET_SAME_AS_SOURCE_WithDiffCodes / _WithDiffCodesTurnedOff pair.
func TestRuleCheck_TargetSameAsSourceWithCodes(t *testing.T) {
	// Same words, different placeholder: the shapes are equal (one code, same
	// position) but the codes are not.
	source := []model.Run{checkTx("src text "), checkPh("1", "code")}
	target := []model.Run{checkTx("src text "), checkPh("1", "etc")}

	t.Run("set (the default): a different code means not identical", func(t *testing.T) {
		cfg := tools.NewRuleCheckConfig(model.LocaleFrench)
		require.True(t, cfg.TargetSameAsSourceWithCodes, "Reset must default the knob on")
		assert.NotContains(t, checkCategoriesWith(t, cfg, source, target), "target-same-as-source",
			"swapping {code} for {etc} is a change; reporting it as untranslated points a reviewer at the wrong defect")
	})

	t.Run("clear: codes ignored, so the text alone makes it identical", func(t *testing.T) {
		cfg := tools.NewRuleCheckConfig(model.LocaleFrench)
		cfg.TargetSameAsSourceWithCodes = false
		assert.Contains(t, checkCategoriesWith(t, cfg, source, target), "target-same-as-source")
	})

	t.Run("set: matching codes still report identical", func(t *testing.T) {
		cfg := tools.NewRuleCheckConfig(model.LocaleFrench)
		same := []model.Run{checkTx("src text "), checkPh("1", "code")}
		assert.Contains(t, checkCategoriesWith(t, cfg, source, same), "target-same-as-source")
	})
}

// checkCategoriesWith is checkRunCategories with a caller-supplied config.
func checkCategoriesWith(t *testing.T, cfg *tools.RuleCheckConfig, sourceRuns, targetRuns []model.Run) []string {
	t.Helper()
	b := model.NewRunsBlock("u1", sourceRuns)
	b.SetTargetRuns(cfg.TargetLocale, targetRuns)

	out := processPart(t, tools.NewRuleCheckTool(cfg), &model.Part{Type: model.PartBlock, Resource: b})
	blk, ok := out.Resource.(*model.Block)
	require.True(t, ok)

	cats := make([]string, 0, 4)
	for _, f := range checkFindings(blk) {
		cats = append(cats, f.Category)
	}
	return cats
}

// TestRuleCheck_SentinelNeverReachesCharacterRules is the guard for the boundary
// this fix deliberately draws: a sentinel is a stand-in for a run, not a
// character in the content, so the character-level rules must never see it.
// U+FFFC is not ISO-8859-1 encodable, so a leak here would report a
// charset-violation on every block that contains a placeholder.
func TestRuleCheck_SentinelNeverReachesCharacterRules(t *testing.T) {
	b := model.NewRunsBlock("u1", []model.Run{checkPh("1", "x"), checkTx(" cafe")})
	b.SetTargetRuns(model.LocaleFrench, []model.Run{checkPh("1", "x"), checkTx(" cafe")})

	cfg := tools.NewRuleCheckConfig(model.LocaleFrench)
	cfg.CheckCharset = true
	cfg.Charset = "ISO-8859-1"
	tl := tools.NewRuleCheckTool(cfg)

	out := processPart(t, tl, &model.Part{Type: model.PartBlock, Resource: b})
	blk, ok := out.Resource.(*model.Block)
	require.True(t, ok)

	for _, f := range checkFindings(blk) {
		assert.NotEqual(t, "charset-violation", f.Category,
			"the shape sentinel must not reach the charset rule: %s", f.Message)
	}
}

// codeSpan is a code span as a reader holds it: a pair around its text.
func codeSpan(id, text string) []model.Run {
	return []model.Run{checkCodeOpen(id), checkTx(text), checkCodeClose(id)}
}
