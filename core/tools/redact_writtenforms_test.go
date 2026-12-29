package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/edit"
	corememory "github.com/neokapi/neokapi/core/memory"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/redaction/redactiontest"
	"github.com/neokapi/neokapi/core/tools"
)

// Redact replaces a value in every form a text can write it, as plain text and
// in a text that is JSON, and unredact puts back what stood there.
func TestRedact_ReplacesAValueInEveryWrittenForm(t *testing.T) {
	for _, f := range redactiontest.Forms {
		payload, err := json.Marshal(map[string]string{"text": f.Sentence()})
		require.NoError(t, err)
		for name, text := range map[string]string{f.Name: f.Sentence(), f.Name + ", in JSON": string(payload)} {
			t.Run(name, func(t *testing.T) {
				redact, err := tools.NewRedactTool(&tools.RedactConfig{Detectors: []string{tools.DetectRules}, Rules: redactiontest.Rules(), SourceLocale: "en", WholeBlock: true})
				require.NoError(t, err)
				unredact, err := tools.NewUnredactTool(&tools.UnredactConfig{})
				require.NoError(t, err)

				b := model.NewBlock("b1", text)
				b.SourceLocale = "en"
				b.SetTargetText("fr", "Voir "+text)
				b = processPart(t, redact, &model.Part{Type: model.PartBlock, Resource: b}).Resource.(*model.Block)
				for _, runs := range [][]model.Run{b.SourceRuns(), b.TargetRuns("fr")} {
					shown, tokens := redaction.VisibleText(runs)
					assert.False(t, redactiontest.Shows(shown), "%q", shown)
					assert.Len(t, tokens, 1, "one token stands for all of the value")
				}
				b = processPart(t, unredact, &model.Part{Type: model.PartBlock, Resource: b}).Resource.(*model.Block)
				assert.Equal(t, text, b.SourceText())
				assert.Equal(t, "Voir "+text, model.RunsText(b.TargetRuns("fr")))
			})
		}
	}
}

// Redact leaves a longer word that begins or ends as a name found only as words
// of its own.
func TestRedact_LeavesALongerWord(t *testing.T) {
	for _, f := range redactiontest.Longer {
		t.Run(f.Name, func(t *testing.T) {
			redact, err := tools.NewRedactTool(&tools.RedactConfig{Detectors: []string{tools.DetectRules}, Rules: redactiontest.Rules(), SourceLocale: "en"})
			require.NoError(t, err)
			b := processPart(t, redact, &model.Part{Type: model.PartBlock, Resource: model.NewBlock("b1", f.Sentence())}).Resource.(*model.Block)
			assert.Equal(t, []model.Run{model.TextR(f.Sentence())}, b.SourceRuns())
		})
	}
}

// redactEntities redacts runs, in which an extractor named each of names at a
// place that is not where the text writes it.
func redactEntities(t *testing.T, runs []model.Run, names ...string) *model.Block {
	t.Helper()
	redact, err := tools.NewRedactTool(&tools.RedactConfig{Detectors: []string{tools.DetectEntities}, SourceLocale: "en"})
	require.NoError(t, err)
	b := model.NewBlock("b1", "")
	b.SetSourceRuns(runs)
	for _, name := range names {
		b.AddOverlaySpan(model.OverlayEntity, model.Span{
			ID: "e:" + name, Range: model.RangeAnchorForBytes(runs, 0, 1),
			Value: &model.EntityAnnotation{Text: name, Type: model.EntityPerson},
		})
	}
	return processPart(t, redact, &model.Part{Type: model.PartBlock, Resource: b}).Resource.(*model.Block)
}

// requestFor returns texts as a request that carries b sends them.
func requestFor(t *testing.T, b *model.Block, texts ...string) ([]string, error) {
	t.Helper()
	entry := redaction.EntryOf(b)
	require.NotNil(t, entry)
	return redaction.EgressFrom(entry.BindContext(t.Context())).Redact(t.Context(), texts)
}

// putBack undoes the redaction of b and returns its source.
func putBack(t *testing.T, b *model.Block) []model.Run {
	t.Helper()
	unredact, err := tools.NewUnredactTool(&tools.UnredactConfig{})
	require.NoError(t, err)
	return processPart(t, unredact, &model.Part{Type: model.PartBlock, Resource: b}).Resource.(*model.Block).SourceRuns()
}

// An extractor writes a name its own way and counts badly. The name is withheld
// in every form the text writes it, in the text and in the rest of a request.
func TestRedact_WithholdsAnEntityInEveryWrittenForm(t *testing.T) {
	for _, f := range redactiontest.Forms {
		t.Run(f.Name, func(t *testing.T) {
			runs := []model.Run{model.TextR(f.Sentence())}
			var names []string
			for _, rule := range redactiontest.Rules() {
				if _, _, ok := redaction.Locate(runs, rule.Term); ok {
					names = append(names, rule.Term)
				}
			}
			require.NotEmpty(t, names)
			b := redactEntities(t, runs, names...)
			shown, _ := redaction.VisibleText(b.SourceRuns())
			assert.False(t, redactiontest.Shows(shown), "%q", shown)
			sent, err := requestFor(t, b, shown, names[0], f.Sentence())
			require.NoError(t, err)
			assert.False(t, redactiontest.Shows(strings.Join(sent, "\n")), "%q", sent)
			assert.Equal(t, runs, putBack(t, b))
		})
	}
}

// An extractor reads a text without its inline codes, so it can name a value with
// no space where a code breaks the line, or with one.
func TestRedact_WithholdsAnEntityAcrossACode(t *testing.T) {
	br := model.Run{Ph: &model.PlaceholderRun{ID: "1", Type: "code:html", Data: "<br>"}}
	for _, name := range []string{"JaneQuimby", "Jane Quimby"} {
		t.Run(name, func(t *testing.T) {
			runs := []model.Run{model.TextR("See Jane"), br, model.TextR("Quimby today")}
			b := redactEntities(t, slices.Clone(runs), name)
			shown, tokens := redaction.VisibleText(b.SourceRuns())
			assert.False(t, redactiontest.Shows(shown), "%q", shown)
			assert.Len(t, tokens, 2, "a piece on each side of the code")
			sent, err := requestFor(t, b, "Jane Quimby", "JaneQuimby", "Jane<br>Quimby", "Jane\nQuimby")
			require.NoError(t, err)
			assert.False(t, redactiontest.Shows(strings.Join(sent, " | ")), "%q", sent)
			assert.True(t, redaction.SameText(runs, putBack(t, b)))
		})
	}
}

// A name is withheld wherever its text writes it, not only where the extractor
// found it, and in a plural form as well.
func TestRedact_WithholdsAnEntityEachTimeItStands(t *testing.T) {
	b := redactEntities(t, []model.Run{model.TextR("Jane Quimby and jane, or Jane\nQuimby")}, "Jane Quimby")
	shown, _ := redaction.VisibleText(b.SourceRuns())
	assert.Equal(t, "[REDACTED:Person]#1 and jane, or [REDACTED:Person]#2", shown)

	plural := []model.Run{{Plural: &model.PluralRun{Pivot: "n", Forms: map[model.PluralForm][]model.Run{
		model.PluralOne: {model.TextR("One page")}, model.PluralOther: {model.TextR("The pages of Jane\u00a0Quimby")},
	}}}}
	b = redactEntities(t, plural, "Jane Quimby")
	assert.Empty(t, redaction.EntryOf(b).Hold)
	assert.False(t, redactiontest.Shows(model.RunsText(b.SourceRuns())), "%q", model.RunsText(b.SourceRuns()))
	assert.True(t, redaction.SameText(plural, putBack(t, b)))
}

// A text whose extractor named a value it does not write is withheld whole, and
// no request carries it.
func TestRedact_WithholdsTheTextOfAnEntityItCannotPlace(t *testing.T) {
	runs := []model.Run{model.TextR("Ask J. Quimby or "), {Ph: &model.PlaceholderRun{ID: "1", Data: "{x}"}}, model.TextR(" about it")}
	b := redactEntities(t, slices.Clone(runs), "Jane Quimby")
	shown, _ := redaction.VisibleText(b.SourceRuns())
	assert.NotContains(t, shown, "Quimby")
	assert.NotContains(t, shown, "about")

	_, err := requestFor(t, b, shown)
	held, ok := errors.AsType[*redaction.HeldError](err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, redaction.HoldUnplaced, held.Hold)
	assert.Equal(t, "block 1: entity-extract named a value kapi cannot find in the text, so kapi did not send it", err.Error())
	require.ErrorAs(t, redaction.EgressFrom(redaction.EntryOf(b).BindContext(t.Context())).Check(t.Context(), shown), &held)
	assert.True(t, redaction.SameText(runs, putBack(t, b)))
}

// A name an earlier redact step withheld is not in the text any more, which is no
// reason to withhold the rest.
func TestRedact_AnEntityAnEarlierStepWithheldIsPlaced(t *testing.T) {
	b := redactEntities(t, []model.Run{model.TextR("Ask Jane Quimby about it")}, "Jane Quimby")
	b.AddOverlaySpan(model.OverlayEntity, model.Span{
		ID: "again", Range: model.RangeAnchorForBytes(b.SourceRuns(), 0, 3),
		Value: &model.EntityAnnotation{Text: "Jane\u00a0Quimby", Type: model.EntityPerson},
	})
	again, err := tools.NewRedactTool(&tools.RedactConfig{Detectors: []string{tools.DetectEntities}, SourceLocale: "en"})
	require.NoError(t, err)
	b = processPart(t, again, &model.Part{Type: model.PartBlock, Resource: b}).Resource.(*model.Block)
	shown, _ := redaction.VisibleText(b.SourceRuns())
	assert.Equal(t, "Ask [REDACTED:Person] about it", shown)
	assert.Empty(t, redaction.EntryOf(b).Hold)
}

// A short name has no word ends to go by in a script whose words take a particle
// or a letter in front, or stand without spaces. It is withheld wherever it is.
func TestRedact_WithholdsAShortNameInAnyScript(t *testing.T) {
	for script, tc := range map[string]struct{ name, text string }{
		"Hangul":   {"지수", "지수 씨, 지수가 지수를 봅니다."},
		"Han":      {"太郎", "太郎さんは山田太郎です。"},
		"Thai":     {"มานี", "มานีและคุณมานีมา"},
		"Arabic":   {"علي", "علي وعلي ولعلي"},
		"Hebrew":   {"דן", "דן ולדן"},
		"Gurmukhi": {"ਅਨੂ", "ਅਨੂ ਅਨੂਦਾ"},
	} {
		t.Run(script, func(t *testing.T) {
			runs := []model.Run{model.TextR(tc.text)}
			b := redactEntities(t, slices.Clone(runs), tc.name)
			shown, _ := redaction.VisibleText(b.SourceRuns())
			assert.NotContains(t, shown, tc.name)
			sent, err := requestFor(t, b, shown, tc.text)
			require.NoError(t, err)
			assert.NotContains(t, strings.Join(sent, " "), tc.name)
			assert.Equal(t, runs, putBack(t, b))
		})
	}
}

// What a config says about entity detection and what the tool built from it does
// are one answer, which a request reads from the policy.
func TestRedact_DetectsEntitiesAsItsConfigSays(t *testing.T) {
	for _, tc := range []struct {
		config map[string]any
		want   bool
	}{
		{map[string]any{"rules": beanRules()}, false},
		{map[string]any{"detectors": []string{"rules"}, "rules": beanRules()}, false},
		{map[string]any{"detectors": []string{"rules", "entities"}}, true},
		{map[string]any{"entity_types": []string{"person"}}, true},
		{map[string]any{"detectors": []string{"rules"}, "entity_types": []string{"person"}}, true},
	} {
		step, err := tools.NewRedactFromConfig(tc.config, "")
		require.NoError(t, err)
		assert.Equal(t, tc.want, step.Config().(*tools.RedactConfig).DetectsEntities(), "%v", tc.config)
		assert.Equal(t, tc.want, step.(*tools.RedactTool).Policy().Entities, "%v", tc.config)
	}
}

// Two rules can each find a part of one stretch. One token covers both parts, of
// the kind that starts first, and the way back is exact.
func TestRedact_WithholdsAllOfWhatOverlaps(t *testing.T) {
	bold := func(open bool) model.Run {
		if open {
			return model.Run{PcOpen: &model.PcOpenRun{ID: "1", Type: "fmt:bold", Data: "<b>"}}
		}
		return model.Run{PcClose: &model.PcCloseRun{ID: "1", Type: "fmt:bold", Data: "</b>"}}
	}
	rules := []redaction.Rule{
		{Term: "Dr Jane", Category: "title"}, {Term: "Jane Quimby", Category: "person"},
		{Pattern: `Quimby [0-9]+`, Category: "number"},
	}
	for name, tc := range map[string]struct {
		runs   []model.Run
		entity string
		want   string
	}{
		"two rules":         {[]model.Run{model.TextR("Ask Dr Jane Quimby now")}, "", "Ask [REDACTED:Title] now"},
		"three in a row":    {[]model.Run{model.TextR("Ask Dr\u00a0Jane\nQuimby 42 now")}, "", "Ask [REDACTED:Title] now"},
		"escaped":           {[]model.Run{model.TextR(`{"to":"Dr\u00a0Jane\nQuimby"}`)}, "", `{"to":"[REDACTED:Title]"}`},
		"across a code":     {[]model.Run{model.TextR("Ask Dr "), bold(true), model.TextR("Jane"), bold(false), model.TextR(" Quimby now")}, "", "Ask [REDACTED:Title]#1[REDACTED:Title]#2[REDACTED:Title]#3 now"},
		"a rule and a name": {[]model.Run{model.TextR("Ask Dr Jane Smith now")}, "Jane Smith", "Ask [REDACTED:Title] now"},
	} {
		t.Run(name, func(t *testing.T) {
			redact, err := tools.NewRedactTool(&tools.RedactConfig{Detectors: []string{tools.DetectRules, tools.DetectEntities}, Rules: rules, SourceLocale: "en"})
			require.NoError(t, err)
			b := model.NewBlock("b1", "")
			b.SetSourceRuns(slices.Clone(tc.runs))
			if tc.entity != "" {
				b.AddOverlaySpan(model.OverlayEntity, model.Span{ID: "entity:0", Range: model.RangeAnchorForBytes(tc.runs, 0, 1),
					Value: &model.EntityAnnotation{Text: tc.entity, Type: model.EntityPerson}})
			}
			b = processPart(t, redact, &model.Part{Type: model.PartBlock, Resource: b}).Resource.(*model.Block)
			shown, _ := redaction.VisibleText(b.SourceRuns())
			assert.Equal(t, tc.want, shown)
			if len(tc.runs) == 1 {
				sent, err := requestFor(t, b, shown, tc.runs[0].Text.Text)
				require.NoError(t, err)
				assert.Equal(t, tc.want, sent[0])
				assert.NotRegexp(t, "Dr|Jane|Quimby|42", sent[1])
			}
			assert.True(t, redaction.SameText(tc.runs, putBack(t, b)))
		})
	}
}

// anotherPerson is a content memory that answers every question with a
// translation that names somebody else, whole or as a token of its own.
type anotherPerson struct {
	corememory.NullProvider
	target []model.Run
}

func (m anotherPerson) Lookup(context.Context, corememory.Request) (corememory.Match, bool) {
	return corememory.Match{TargetRuns: m.target, Score: 100, Exact: true, Edit: edit.None}, true
}

// Recycle fills no text that is only a withheld value, or a value and a sign,
// from another text's translation: the other name would stand in its place.
func TestRecycle_PutsNoOtherNameBesideAWithheldOne(t *testing.T) {
	sentences := func(runs []model.Run) []model.Span {
		return []model.Span{
			{ID: "s1", Range: model.SpanAnchor(model.RunPos{Run: 0}, model.RunPos{Run: 1})},
			{ID: "s2", Range: model.SpanAnchor(model.RunPos{Run: 1}, model.RunPos{Run: len(runs)})},
		}
	}
	for name, runs := range map[string][]model.Run{
		"only the name":     {model.TextR("Jane Quimby")},
		"the name and stop": {model.TextR("Jane Quimby.")},
		"two sentences":     {model.TextR("Jane Quimby. "), model.TextR("Go on.")},
		"two names":         {model.TextR("Jane Quimby, "), model.TextR("Jane Quimby.")},
	} {
		for what, target := range map[string][]model.Run{
			"a name":  {model.TextR("Bob Smith.")},
			"a token": {{Ph: &model.PlaceholderRun{ID: "rdx9", Type: redaction.PlaceholderType(redaction.CategoryPerson), Disp: "[REDACTED:Person]#9"}}, model.TextR(".")},
		} {
			t.Run(name+"/"+what, func(t *testing.T) {
				redact, err := tools.NewRedactTool(&tools.RedactConfig{
					Detectors: []string{tools.DetectRules}, SourceLocale: "en",
					Rules: []redaction.Rule{{Term: "Jane Quimby", Category: redaction.CategoryPerson}},
				})
				require.NoError(t, err)
				b := model.NewRunsBlock("b1", slices.Clone(runs))
				if len(runs) > 1 {
					b.SetSegmentation(model.EditionKey{}, sentences(runs))
				}
				b = processPart(t, redact, &model.Part{Type: model.PartBlock, Resource: b}).Resource.(*model.Block)
				recycle := tools.NewMemoryLeverageTool(&tools.MemoryLeverageConfig{
					SourceLocale: "en", TargetLocale: "fr", FillTarget: true, Memory: anotherPerson{target: target},
				})
				b = processPart(t, recycle, &model.Part{Type: model.PartBlock, Resource: b}).Resource.(*model.Block)
				assert.Empty(t, b.TargetRuns("fr"))
			})
		}
	}
}
