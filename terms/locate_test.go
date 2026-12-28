package terms_test

import (
	"context"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Neither a caller's rules nor the bound store see a placeholder's name as an
// occurrence, and an occurrence beside one indexes the caller's text.
func TestLocate_PlaceholderNamesAreNotOccurrences(t *testing.T) {
	ctx := context.Background()
	store := terms.NewInMemoryStore()
	require.NoError(t, store.AddConcept(ctx, termtypes.Concept{
		ID: "vessel",
		Terms: []termtypes.Term{
			{Text: "vessel", Locale: model.LocaleEnglish, Status: model.TermPreferred},
			{Text: "fartøy", Locale: "nb", Status: model.TermPreferred},
		},
	}))
	rules := []profile.TermRuleSet{{Rules: []profile.TermRule{{Term: "vessel", Replacement: "fartøy"}}}}

	locate := func(text string) []terms.Occurrence {
		t.Helper()
		got, err := terms.Locate(ctx, terms.LocateRequest{
			Text:     text,
			RuleSets: rules,
			Store:    store,
			Locale:   model.LocaleEnglish,
		})
		require.NoError(t, err)
		return got
	}

	assert.Empty(t, locate("{vessel} is alongside until {until}."))

	text := "The {vessel} name and the vessel itself"
	got := locate(text)
	require.Len(t, got, 2, "one occurrence from the rule, one from the store")
	for _, o := range got {
		assert.Equal(t, "vessel", o.Text, "%s occurrence", o.Source)
		assert.Equal(t, strings.LastIndex(text, "vessel"), o.Start, "%s occurrence", o.Source)
	}
}

// A store term whose note only names its replacement reads once in the
// finding: the replacement is the suggestion, and the note adds nothing.
func TestLocate_ReplacementNoteReadsOnce(t *testing.T) {
	ctx := context.Background()
	store := terms.NewInMemoryStore()
	require.NoError(t, store.AddConcept(ctx, termtypes.Concept{
		ID: "utilise",
		Terms: []termtypes.Term{{
			Text: "utilise", Locale: model.LocaleEnglish, Status: model.TermForbidden,
			Note: terms.ReplacementNote("use"),
		}},
	}))
	got, err := terms.Locate(ctx, terms.LocateRequest{
		Text: "Utilise the import.", Store: store, Locale: model.LocaleEnglish,
	})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "use", got[0].Replacement)
	assert.Empty(t, got[0].Note)

	findings := profile.HitsToFindings([]profile.VocabHit{got[0].Hit()}, "Utilise the import.", nil)
	require.Len(t, findings, 1)
	assert.Equal(t, `Forbidden term "utilise" found`, findings[0].Message)
	assert.Equal(t, `Use "use" instead`, findings[0].Suggestion)

	assert.Equal(t, "say what the reader does", terms.UsageNote("say what the reader does"))
}

// A term written against a character reference is an occurrence for the rules
// and for the store alike, and each indexes the block's text, where the
// reference has no width, and anchors in the text run that holds the word.
// A line break and a tab do as well.
func TestLocate_CharacterReferencesEndAWord(t *testing.T) {
	ctx := context.Background()
	store := terms.NewInMemoryStore()
	require.NoError(t, store.AddConcept(ctx, termtypes.Concept{
		ID:    "vessel",
		Terms: []termtypes.Term{{Text: "vessel", Locale: model.LocaleEnglish, Status: model.TermPreferred}},
	}))
	rules := []profile.TermRuleSet{{Rules: []profile.TermRule{{Term: "vessel", Replacement: "ship"}}}}
	ref := func(id, data string) model.Run {
		return model.PhR(model.PlaceholderRun{ID: id, Type: "code:entity", Data: data})
	}
	cases := []struct {
		name string
		runs []model.Run
		at   int
	}{
		{"before", []model.Run{model.TextR("the vessel"), ref("1", "&amp;"), model.TextR("crew")}, 4},
		{"after", []model.Run{model.TextR("the"), ref("1", "&nbsp;"), model.TextR("vessel sails")}, 3},
		{"between", []model.Run{model.TextR("a"), ref("1", "&mdash;"), model.TextR("vessel"), ref("2", "&#160;"), model.TextR("b")}, 1},
		{"after a line break", []model.Run{model.TextR("the"), model.PhR(model.PlaceholderRun{ID: "1", Type: "struct:break", Data: "<br>"}), model.TextR("vessel sails")}, 3},
		{"before a tab", []model.Run{model.TextR("the vessel"), model.PhR(model.PlaceholderRun{ID: "1", Type: "struct:tab"}), model.TextR("sails")}, 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text := model.RunsText(tc.runs)
			got, err := terms.Locate(ctx, terms.LocateRequest{Text: text, Runs: tc.runs, RuleSets: rules, Store: store, Locale: model.LocaleEnglish})
			require.NoError(t, err)
			require.Len(t, got, 2, "one occurrence from the rule, one from the store")
			for _, o := range got {
				assert.Equal(t, "vessel", o.Text, "%s occurrence", o.Source)
				assert.Equal(t, tc.at, o.Start, "%s occurrence", o.Source)
				assert.Equal(t, model.RangeAnchorForBytes(tc.runs, tc.at, tc.at+len("vessel")), o.Anchor, "%s occurrence", o.Source)
			}
		})
	}
}

// An occurrence whose last letter a character reference spells is quoted as
// the page shows it and carries no anchor, from the rules and from the store.
func TestLocate_AReferenceAtAnEdgeIsSpelledWithNoAnchor(t *testing.T) {
	ctx := context.Background()
	store := terms.NewInMemoryStore()
	require.NoError(t, store.AddConcept(ctx, termtypes.Concept{
		ID:    "cafe",
		Terms: []termtypes.Term{{Text: "café", Locale: model.LocaleEnglish, Status: model.TermPreferred}},
	}))
	rules := []profile.TermRuleSet{{Rules: []profile.TermRule{{Term: "café", Replacement: "coffee shop"}}}}
	runs := []model.Run{model.TextR("the caf"), model.PhR(model.PlaceholderRun{ID: "1", Type: "code:entity", Data: "&eacute;"}), model.TextR(" menu")}
	got, err := terms.Locate(ctx, terms.LocateRequest{Text: model.RunsText(runs), Runs: runs, RuleSets: rules, Store: store, Locale: model.LocaleEnglish})
	require.NoError(t, err)
	require.Len(t, got, 2, "one occurrence from the rule, one from the store")
	for _, o := range got {
		assert.True(t, o.Spelled, "%s occurrence", o.Source)
		assert.Equal(t, "café", o.Text, "%s occurrence", o.Source)
		assert.Equal(t, model.Anchor{}, o.Anchor, "%s occurrence", o.Source)
		assert.Equal(t, "café", o.Hit().Spelled, "%s occurrence", o.Source)
	}
}

// A use of a declared form is to be written as the form of the preferred term
// with the same ending, as far as the store lists one. The rules read off the
// store (SourceWordRules) give the same.
func TestLocate_AFormTakesTheMatchingFormOfThePreferredTerm(t *testing.T) {
	ctx := context.Background()
	concepts := []termtypes.Concept{
		{ID: "guest", Terms: []termtypes.Term{
			{Text: "guest", Locale: model.LocaleEnglish, Status: model.TermPreferred, Forms: []string{"guests"}},
			{Text: "client", Locale: model.LocaleEnglish, Status: model.TermForbidden, Forms: []string{"clients"}},
		}},
		{ID: "supplier", Terms: []termtypes.Term{
			{Text: "supplier", Locale: model.LocaleEnglish, Status: model.TermPreferred},
			{Text: "vendor", Locale: model.LocaleEnglish, Status: model.TermForbidden, Forms: []string{"vendors"}},
		}},
	}
	store := terms.NewInMemoryStore()
	for _, c := range concepts {
		require.NoError(t, store.AddConcept(ctx, c))
	}
	const text = "Clients and each client pay vendors, and one vendor."
	want := map[string]string{"Clients": "guests", "client": "guest", "vendors": "", "vendor": "supplier"}

	got, err := terms.Locate(ctx, terms.LocateRequest{Text: text, Store: store, Locale: model.LocaleEnglish})
	require.NoError(t, err)
	require.Len(t, got, len(want))
	for _, o := range got {
		assert.Equal(t, want[o.Text], o.Hit().Write, o.Text)
		assert.NotEmpty(t, o.Replacement, o.Text)
	}

	hits := profile.MatchTermRulesInText([]profile.TermRuleSet{{Rules: terms.SourceWordRules(concepts, model.LocaleEnglish)}}, text)
	require.Len(t, hits, len(want))
	for _, h := range hits {
		words := text[h.Start:h.End]
		assert.Equal(t, want[words], h.Write, words)
	}
}

// A decision writes the forms of its replacement on the replacement's term, and
// leaves forms the term has already.
// Words in capitals are marked when the preferred term is written in its own
// letters: the term is an acronym, or the store has the preferred term as a
// name to keep, in the same concept or in another.
func TestLocate_MarksAPreferredTermToWriteAsItIs(t *testing.T) {
	ctx := context.Background()
	store := terms.NewInMemoryStore()
	add := func(id, avoid, prefer string, keep bool) {
		c := termtypes.Concept{ID: id, DoNotTranslate: keep}
		if avoid != "" {
			c.Terms = append(c.Terms, termtypes.Term{Text: avoid, Locale: model.LocaleEnglish, Status: model.TermForbidden, Note: terms.ReplacementNote(prefer)})
		} else {
			c.Terms = append(c.Terms, termtypes.Term{Text: prefer, Locale: model.LocaleEnglish, Status: model.TermPreferred})
		}
		require.NoError(t, store.AddConcept(ctx, c))
	}
	add("use", "utilize", "use", false)
	add("memory", "TM", "content memory", false)
	require.NoError(t, store.AddConcept(ctx, termtypes.Concept{ID: "stored", Terms: []termtypes.Term{
		{Text: "translation store", Locale: model.LocaleEnglish, Status: model.TermForbidden, Forms: []string{"TS"}},
		{Text: "content store", Locale: model.LocaleEnglish, Status: model.TermPreferred},
	}}))
	add("cli", "kappi", "kapi", false)
	add("kapi", "", "kapi", true)
	add("bridge", "okapi bridge", "okapi-bridge", true)

	for text, asWritten := range map[string]bool{
		"UTILIZE": false, "TM": true, "KAPPI": true, "OKAPI BRIDGE": true, "TRANSLATION STORE": false, "Kappi": false, "tm": false,
	} {
		got, err := terms.Locate(ctx, terms.LocateRequest{Text: text, Store: store, Locale: "en-GB"})
		require.NoError(t, err)
		require.Len(t, got, 1, text)
		assert.Equal(t, asWritten, got[0].AsWritten, text)
		assert.Equal(t, asWritten, got[0].Hit().AsWritten, text)
	}
}

func TestUpsertDecision_ReplacementForms(t *testing.T) {
	d := terms.Decision{
		Text: "client", Locale: model.LocaleEnglish, Status: model.TermForbidden, Forms: []string{"clients"},
		Replacement: "guest", ReplacementForms: []string{"guests"},
	}
	formsOf := func(concepts []termtypes.Concept, text string) []string {
		i := terms.IndexOfTerm(concepts, text, model.LocaleEnglish)
		require.GreaterOrEqual(t, i, 0)
		return concepts[i].Terms[terms.TermIndex(&concepts[i], text, model.LocaleEnglish)].Forms
	}

	concepts, _, _, changed := terms.UpsertDecision(nil, d)
	assert.True(t, changed)
	assert.Equal(t, []string{"guests"}, formsOf(concepts, "guest"))
	assert.Equal(t, []string{"clients"}, formsOf(concepts, "client"))
	concepts, _, _, changed = terms.UpsertDecision(concepts, d)
	assert.False(t, changed, "a decision already recorded changes nothing")

	d.ReplacementForms = []string{"guestes"}
	concepts, _, _, _ = terms.UpsertDecision(concepts, d)
	assert.Equal(t, []string{"guests"}, formsOf(concepts, "guest"))
}
