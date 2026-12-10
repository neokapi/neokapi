package profile

import (
	"encoding/json"
	"testing"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func keepSpan(id string, sel SpanSelector, scope ConstraintScope) Constraint {
	return Constraint{
		ID: id, Version: 1, Source: "legal.md#" + id, Kind: ConstraintKeepSpan,
		Statement: "Keep it as written.", Span: &sel, Scope: scope,
	}
}

// spanBlock reads "Read <q lang=la>caveat emptor</q> and <b>Harbor Pro</b>."
// with a Latin quotation and a product name, translated into loc.
func spanBlock(loc model.LocaleID, target string) *model.Block {
	b := model.NewRunsBlock("b1", []model.Run{
		{Text: &model.TextRun{Text: "Read "}},
		{PcOpen: &model.PcOpenRun{ID: "1", Data: `<q lang="la">`}},
		{Text: &model.TextRun{Text: "caveat emptor"}},
		{PcClose: &model.PcCloseRun{ID: "1", Data: `</q>`}},
		{Text: &model.TextRun{Text: " and "}},
		{PcOpen: &model.PcOpenRun{ID: "2", Data: `<b>`}},
		{Text: &model.TextRun{Text: "Harbor Pro"}},
		{PcClose: &model.PcCloseRun{ID: "2", Data: `</b>`}},
		{Text: &model.TextRun{Text: "."}},
	})
	quote := model.SpanAnchor(model.RunPos{Run: 2}, model.RunPos{Run: 3})
	b.MarkSpanLanguage(quote, "la")
	b.MarkSpanRole(quote, model.SpanRoleQuotation)
	b.MarkSpanRole(model.SpanAnchor(model.RunPos{Run: 6}, model.RunPos{Run: 7}), model.SpanRoleProductName)
	b.SetTargetText(loc, target)
	return b
}

func spanTexts(fs []check.Finding) []string {
	out := []string{}
	for _, f := range fs {
		out = append(out, f.OriginalText)
	}
	return out
}

func TestSpanRuleFindings(t *testing.T) {
	const en, nb = model.LocaleID("en"), model.LocaleID("nb")
	p := &VoiceProfile{Name: "Harbor", Constraints: []Constraint{
		keepSpan("product", SpanSelector{Role: model.SpanRoleProductName}, ConstraintScope{}),
		keepSpan("foreign", SpanSelector{Language: SpanLanguageOther}, ConstraintScope{}),
	}}
	at := ResolveProfile(p, en, "", "").AtLocale(nb)

	kept := SpanRuleFindings(at, spanBlock(nb, "Les caveat emptor og Harbor Pro."), en, nb)
	assert.Empty(t, kept, "a translation that keeps both spans owes nothing")

	changed := SpanRuleFindings(at, spanBlock(nb, "Les kjøperen passe seg og Havn Pro."), en, nb)
	require.Len(t, changed, 2)
	assert.Equal(t, []string{"caveat emptor", "Harbor Pro"}, spanTexts(changed),
		"the quotation is reported once, though a language and a role both cover it")
	for _, f := range changed {
		assert.True(t, f.Fails)
		assert.Equal(t, CategorySpanChanged, f.Category)
	}
	assert.Equal(t, "foreign", changed[0].Metadata["constraint_id"])

	assert.Empty(t, SpanRuleFindings(at, spanBlock("de", "x"), en, nb), "no translation in nb, nothing owed")
	assert.Empty(t, SpanRuleFindings(ResolveProfile(&VoiceProfile{Name: "none"}, en, "", "").AtLocale(nb),
		spanBlock(nb, "x"), en, nb), "no keep_span rule, nothing owed")
}

// A rule scoped to one target language binds a translation into that language
// and no other.
func TestSpanRuleScopedToTargetLanguage(t *testing.T) {
	const en = model.LocaleID("en")
	p := &VoiceProfile{Name: "Harbor", Constraints: []Constraint{
		keepSpan("latin-in-de", SpanSelector{Language: "la"}, ConstraintScope{Locale: "de"}),
	}}
	base := ResolveProfile(p, en, "", "")
	assert.Len(t, SpanRuleFindings(base.AtLocale("de"), spanBlock("de", "Lies dies."), en, "de"), 1)
	assert.Empty(t, SpanRuleFindings(base.AtLocale("nb"), spanBlock("nb", "Les dette."), en, "nb"))
}

func TestSpanSelectorPicks(t *testing.T) {
	fr := model.SpanFact{Language: "fr-CA"}
	assert.True(t, (&SpanSelector{Language: "fr"}).Picks(fr, "en"))
	assert.False(t, (&SpanSelector{Language: "fr-FR"}).Picks(fr, "en"))
	assert.True(t, (&SpanSelector{Language: SpanLanguageOther}).Picks(fr, "en-US"))
	assert.False(t, (&SpanSelector{Language: SpanLanguageOther}).Picks(fr, "fr"), "a span in the source's language is not other")
	assert.False(t, (&SpanSelector{Role: model.SpanRoleLegal}).Picks(fr, "en"))
	assert.True(t, (&SpanSelector{Role: model.SpanRoleLegal}).Picks(model.SpanFact{Role: model.SpanRoleLegal}, "en"))
}

func TestKeepSpanValidation(t *testing.T) {
	for _, tt := range []struct {
		name string
		c    Constraint
		want string
	}{
		{"no span", Constraint{ID: "a", Version: 1, Source: "s", Statement: "x", Kind: ConstraintKeepSpan}, "requires a span"},
		{"both", keepSpan("a", SpanSelector{Role: model.SpanRoleLegal, Language: "fr"}, ConstraintScope{}), "not both"},
		{"unknown role", keepSpan("a", SpanSelector{Role: "slogan"}, ConstraintScope{}), "is not one of"},
		{"bad language", keepSpan("a", SpanSelector{Language: "not a tag!"}, ConstraintScope{}), "span.language"},
		{"span on guidance", Constraint{ID: "a", Version: 1, Source: "s", Statement: "x", Kind: ConstraintGuidance,
			Span: &SpanSelector{Role: model.SpanRoleLegal}}, "cannot declare a span"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			problems := validateConstraints(&VoiceProfile{Constraints: []Constraint{tt.c}})
			require.NotEmpty(t, problems)
			assert.Contains(t, problems[0].Message, tt.want)
		})
	}
	assert.Empty(t, validateConstraints(&VoiceProfile{Constraints: []Constraint{
		keepSpan("legal", SpanSelector{Role: model.SpanRoleLegal}, ConstraintScope{}),
		keepSpan("other", SpanSelector{Language: SpanLanguageOther}, ConstraintScope{}),
	}}))
}

// The rule reaches a writer through the guide, and survives a round trip
// through the stored form.
func TestKeepSpanGuideAndDecoding(t *testing.T) {
	p := &VoiceProfile{Name: "Harbor", Constraints: []Constraint{
		keepSpan("legal", SpanSelector{Role: model.SpanRoleLegal}, ConstraintScope{}),
	}}
	assert.Contains(t, constraintGuide(p), "keep legal spans as the source writes them")

	data, err := json.Marshal(p.Constraints[0])
	require.NoError(t, err)
	var back Constraint
	require.NoError(t, json.Unmarshal(data, &back))
	assert.Equal(t, p.Constraints[0], back)
	require.Error(t, json.Unmarshal([]byte(`{"id":"a","version":1,"source":"s","statement":"x","kind":"keep_span","span":{"role":"legal","colour":"red"}}`), &back),
		"a selector's keys are as strict as the constraint's")

	clone := cloneConstraints(p.Constraints)
	clone[0].Span.Role = model.SpanRoleCode
	assert.Equal(t, model.SpanRoleLegal, p.Constraints[0].Span.Role, "a clone owns its selector")
}

func TestSpanRuleCanaryIsReported(t *testing.T) {
	for _, sel := range []SpanSelector{{Role: model.SpanRoleLegal}, {Language: "fr"}, {Language: SpanLanguageOther}} {
		p := ResolveProfile(&VoiceProfile{Name: "c", Constraints: []Constraint{keepSpan("c", sel, ConstraintScope{})}}, "en", "", "").AtLocale("nb")
		canary := SpanRuleCanary(p, "en", "nb")
		require.NotNil(t, canary)
		assert.Len(t, SpanRuleFindings(p, canary, "en", "nb"), 1, sel.String())
	}
	assert.Nil(t, SpanRuleCanary(nil, "en", "nb"))
}

// A span inside a paired code is held to what the translation's code of the
// same id holds: the words kept elsewhere in the sentence do not count.
func TestSpanRuleReadsTheAlignedSpan(t *testing.T) {
	const en, nb = model.LocaleID("en"), model.LocaleID("nb")
	p := ResolveProfile(&VoiceProfile{Name: "Harbor", Constraints: []Constraint{
		keepSpan("foreign", SpanSelector{Language: SpanLanguageOther}, ConstraintScope{}),
	}}, en, "", "").AtLocale(nb)
	b := spanBlock(nb, "")
	b.SetTargetRuns(nb, []model.Run{
		{Text: &model.TextRun{Text: "Les "}},
		{PcOpen: &model.PcOpenRun{ID: "1", Data: `<q lang="la">`}},
		{Text: &model.TextRun{Text: "kjøperen passe seg"}},
		{PcClose: &model.PcCloseRun{ID: "1", Data: `</q>`}},
		{Text: &model.TextRun{Text: " (caveat emptor) og Harbor Pro."}},
	})
	fs := SpanRuleFindings(p, b, en, nb)
	require.Len(t, fs, 1)
	assert.Equal(t, "caveat emptor", fs[0].OriginalText)
}

func TestInOtherLanguage(t *testing.T) {
	runs := []model.Run{{Text: &model.TextRun{Text: "We utilize the motto carpe diem utilize daily."}}}
	b := model.NewRunsBlock("b", runs)
	b.MarkSpanLanguage(model.RangeAnchor(runs, 21, 31), "la")  // carpe diem
	b.MarkSpanLanguage(model.RangeAnchor(runs, 0, 2), "en-GB") // We: the source's language
	inLatin := model.RangeAnchor(runs, 27, 31)                 // diem
	outside := model.RangeAnchor(runs, 3, 10)                  // utilize
	straddling := model.RangeAnchor(runs, 27, 39)              // diem utilize

	lang, ok := InOtherLanguage(b, inLatin, "en")
	assert.True(t, ok)
	assert.Equal(t, "la", lang)
	_, ok = InOtherLanguage(b, outside, "en")
	assert.False(t, ok)
	_, ok = InOtherLanguage(b, straddling, "en")
	assert.False(t, ok, "a finding that reaches past the span is the source language's")
	_, ok = InOtherLanguage(b, model.RangeAnchor(runs, 0, 2), "en-US")
	assert.False(t, ok, "a regional form of the source is the source's language")
	_, ok = InOtherLanguage(b, model.Anchor{}, "en")
	assert.False(t, ok, "a whole-block finding")
	_, ok = InOtherLanguage(b, inLatin, "la")
	assert.False(t, ok, "Latin is the source language here")
}
