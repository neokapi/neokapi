package terms_test

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func softwareConcepts() []termtypes.Concept {
	return []termtypes.Concept{
		{
			ID:         "c1",
			Domain:     "software",
			Definition: "To store data persistently",
			Terms: []termtypes.Term{
				{Text: "Save", Locale: model.LocaleEnglish, Status: model.TermPreferred},
				{Text: "Sauvegarder", Locale: model.LocaleFrench, Status: model.TermPreferred},
				{Text: "Speichern", Locale: model.LocaleGerman, Status: model.TermPreferred},
			},
		},
		{
			ID:         "c2",
			Domain:     "software",
			Definition: "To abort the current operation",
			Terms: []termtypes.Term{
				{Text: "Cancel", Locale: model.LocaleEnglish, Status: model.TermPreferred},
				{Text: "Annuler", Locale: model.LocaleFrench, Status: model.TermPreferred},
				{Text: "Abbrechen", Locale: model.LocaleGerman, Status: model.TermPreferred},
			},
		},
		{
			ID:         "c3",
			Domain:     "software",
			Definition: "A repository for source code",
			Terms: []termtypes.Term{
				{Text: "Repository", Locale: model.LocaleEnglish, Status: model.TermPreferred},
				{Text: "Repo", Locale: model.LocaleEnglish, Status: model.TermAdmitted},
				{Text: "Depot", Locale: model.LocaleFrench, Status: model.TermPreferred, Note: "Use depot, not repository"},
				{Text: "Repository", Locale: model.LocaleGerman, Status: model.TermPreferred},
			},
		},
	}
}

func populateTB(t *testing.T, tb terms.Terminology) {
	t.Helper()
	for _, c := range softwareConcepts() {
		require.NoError(t, tb.AddConcept(context.Background(), c))
	}
}

// --- In-memory tests ---

func TestInMemoryTerms_AddAndGet(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)

	assert.Equal(t, 3, mustCount(t, tb))

	c, ok := mustGetConcept(t, tb, "c1")
	assert.True(t, ok)
	assert.Equal(t, "software", c.Domain)
	assert.Equal(t, "To store data persistently", c.Definition)
	assert.Len(t, c.Terms, 3)
}

func TestInMemoryTerms_Delete(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)

	err := tb.DeleteConcept(context.Background(), "c2")
	require.NoError(t, err)
	assert.Equal(t, 2, mustCount(t, tb))

	_, ok := mustGetConcept(t, tb, "c2")
	assert.False(t, ok)

	err = tb.DeleteConcept(context.Background(), "nonexistent")
	require.Error(t, err)
}

func TestInMemoryTerms_Update(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)

	// Update concept c1.
	err := tb.AddConcept(context.Background(), termtypes.Concept{
		ID:         "c1",
		Domain:     "software-ui",
		Definition: "Updated definition",
		Terms: []termtypes.Term{
			{Text: "Save", Locale: model.LocaleEnglish, Status: model.TermPreferred},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, 3, mustCount(t, tb)) // count unchanged

	c, ok := mustGetConcept(t, tb, "c1")
	assert.True(t, ok)
	assert.Equal(t, "software-ui", c.Domain)
	assert.Equal(t, "Updated definition", c.Definition)
	assert.Len(t, c.Terms, 1)
}

func sampleValidity() *graph.Validity {
	return &graph.Validity{
		ValidFrom: new(time.Unix(10, 0).UTC()),
		ValidTo:   new(time.Unix(20, 0).UTC()),
		Tags:      map[string]string{"market": "eu"},
	}
}

func changeValidity(v *graph.Validity) {
	*v.ValidFrom = time.Time{}
	*v.ValidTo = time.Time{}
	v.Tags["market"] = "changed"
}

func TestInMemoryTerms_ConceptOwnership(t *testing.T) {
	tb := terms.NewInMemoryStore()
	concept := func() termtypes.Concept {
		return termtypes.Concept{
			ID: "alert", Properties: map[string]string{"source": "review"},
			Terms: []termtypes.Term{{Text: "alert", Locale: "en", Forms: []string{"alerts"}, Validity: sampleValidity()}},
		}
	}
	mutateTerm := func(term *termtypes.Term) {
		term.Forms[0] = "changed"
		changeValidity(term.Validity)
		term.Text = "changed"
	}
	mutate := func(c termtypes.Concept) {
		c.Properties["source"] = "changed"
		mutateTerm(&c.Terms[0])
	}
	check := func(t *testing.T) {
		t.Helper()
		stored, ok := mustGetConcept(t, tb, "alert")
		require.True(t, ok)
		assert.Equal(t, concept().Properties, stored.Properties)
		assert.Equal(t, concept().Terms, stored.Terms)
	}
	for _, definition := range []string{"original", "updated"} {
		input := concept()
		input.Definition = definition
		require.NoError(t, tb.AddConcept(t.Context(), input))
		mutate(input)
		check(t)
	}

	got, ok := mustGetConcept(t, tb, "alert")
	require.True(t, ok)
	mutate(got)
	check(t)
	all := mustConcepts(t, tb)
	require.Len(t, all, 1)
	mutate(all[0])
	check(t)
	page, _ := mustSearch(t, tb, "alert", "en", "", 0, 1)
	require.Len(t, page, 1)
	mutate(page[0])
	check(t)
	for name, lookup := range map[string]func(context.Context, string, terms.LookupOptions) ([]terms.TermMatch, error){
		"lookup": tb.Lookup, "lookupAll": tb.LookupAll,
	} {
		t.Run(name, func(t *testing.T) {
			matches, err := lookup(t.Context(), "alerts", terms.LookupOptions{SourceLocale: "en"})
			require.NoError(t, err)
			require.Len(t, matches, 1)
			mutate(matches[0].Concept)
			mutateTerm(&matches[0].Term)
			check(t)
		})
	}
}

func TestInMemoryTerms_RelationOwnership(t *testing.T) {
	tb := terms.NewInMemoryStore()
	seedRelationConcepts(t, tb)
	for _, target := range []string{"c2", "c3"} {
		rel := termtypes.ConceptRelation{ID: "r1", SourceID: "c1", TargetID: target, RelationType: graph.LabelRelated, Validity: sampleValidity()}
		require.NoError(t, tb.AddRelation(t.Context(), rel))
		changeValidity(rel.Validity)
		listed := mustListRelations(t, tb, nil)
		require.Len(t, listed, 1)
		assert.Equal(t, sampleValidity(), listed[0].Validity)
		changeValidity(listed[0].Validity)
		touching := mustRelationsOf(t, tb, target, nil)
		require.Len(t, touching, 1)
		assert.Equal(t, sampleValidity(), touching[0].Validity)
		changeValidity(touching[0].Validity)
		assert.Equal(t, sampleValidity(), mustListRelations(t, tb, nil)[0].Validity)
	}
}

func TestInMemoryTerms_EvictsOldestSurvivorAfterDeletion(t *testing.T) {
	tb := terms.NewInMemoryStore(terms.WithMaxConcepts(3))
	seedRelationConcepts(t, tb)
	require.NoError(t, tb.AddRelation(t.Context(), termtypes.ConceptRelation{
		ID: "r", SourceID: "c2", TargetID: "c3", RelationType: graph.LabelRelated,
	}))
	require.NoError(t, tb.DeleteConcept(t.Context(), "c1"))
	for _, id := range []string{"c4", "c5"} {
		require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: id}))
	}
	var ids []string
	for _, c := range mustConcepts(t, tb) {
		ids = append(ids, c.ID)
		got, ok := mustGetConcept(t, tb, c.ID)
		require.True(t, ok)
		require.Equal(t, c.ID, got.ID)
	}
	assert.Equal(t, []string{"c3", "c4", "c5"}, ids)
	assert.Empty(t, mustListRelations(t, tb, nil))
}

func TestInMemoryTerms_LookupExact(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)

	matches := mustLookup(t, tb, "Save", terms.LookupOptions{
		SourceLocale: model.LocaleEnglish,
		TargetLocale: model.LocaleFrench,
	})
	require.Len(t, matches, 1)
	assert.Equal(t, "Save", matches[0].Term.Text)
	assert.Equal(t, 1.0, matches[0].Score)
	assert.Equal(t, model.MatchStrategyExact, matches[0].MatchType)
	assert.Equal(t, "c1", matches[0].Concept.ID)
}

func TestInMemoryTerms_LookupCaseInsensitive(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)

	matches := mustLookup(t, tb, "save", terms.LookupOptions{
		SourceLocale:  model.LocaleEnglish,
		CaseSensitive: false,
	})
	require.NotEmpty(t, matches)
	assert.Equal(t, "Save", matches[0].Term.Text)
}

func TestInMemoryTerms_LookupCaseSensitive(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)

	// Should not match with wrong case.
	matches := mustLookup(t, tb, "save", terms.LookupOptions{
		SourceLocale:  model.LocaleEnglish,
		CaseSensitive: true,
		MatchModes:    []model.MatchStrategy{model.MatchStrategyExact},
	})
	assert.Empty(t, matches)

	// Should match with correct case.
	matches = mustLookup(t, tb, "Save", terms.LookupOptions{
		SourceLocale:  model.LocaleEnglish,
		CaseSensitive: true,
		MatchModes:    []model.MatchStrategy{model.MatchStrategyExact},
	})
	require.Len(t, matches, 1)
	assert.Equal(t, "Save", matches[0].Term.Text)
}

func TestInMemoryTerms_LookupFuzzy(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)

	matches := mustLookup(t, tb, "Repositor", terms.LookupOptions{
		SourceLocale: model.LocaleEnglish,
		MinScore:     0.7,
		MatchModes:   []model.MatchStrategy{model.MatchStrategyFuzzy},
	})
	require.NotEmpty(t, matches)
	assert.Equal(t, model.MatchStrategyFuzzy, matches[0].MatchType)
	assert.Greater(t, matches[0].Score, 0.7)
}

func TestInMemoryTerms_LookupAll(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)

	text := "Click Save to save changes or Cancel to abort"
	matches := mustLookupAll(t, tb, text, terms.LookupOptions{
		SourceLocale: model.LocaleEnglish,
	})

	// Should find "Save" (twice) and "Cancel".
	require.GreaterOrEqual(t, len(matches), 3)

	// Verify positions are sorted.
	for i := 1; i < len(matches); i++ {
		assert.GreaterOrEqual(t, matches[i].Position.Start, matches[i-1].Position.Start)
	}
}

func TestInMemoryTerms_LookupWithDomainFilter(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)
	require.NoError(t, tb.AddConcept(context.Background(), termtypes.Concept{
		ID:     "med-1",
		Domain: "medical",
		Terms: []termtypes.Term{
			{Text: "Save", Locale: model.LocaleEnglish, Status: model.TermPreferred},
		},
	}))

	// Without domain filter, find both.
	matches := mustLookup(t, tb, "Save", terms.LookupOptions{
		SourceLocale: model.LocaleEnglish,
	})
	assert.Len(t, matches, 2)

	// With domain filter, find only software.
	matches = mustLookup(t, tb, "Save", terms.LookupOptions{
		SourceLocale: model.LocaleEnglish,
		Domains:      []string{"software"},
	})
	assert.Len(t, matches, 1)
	assert.Equal(t, "c1", matches[0].Concept.ID)
}

func TestInMemoryTerms_LookupWithStatusFilter(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)

	// Should find both "Repository" (preferred) and "Repo" (admitted).
	matches := mustLookup(t, tb, "Repository", terms.LookupOptions{
		SourceLocale: model.LocaleEnglish,
	})
	assert.Len(t, matches, 1)

	// Filter to preferred only should still find "Repository".
	matches = mustLookup(t, tb, "Repository", terms.LookupOptions{
		SourceLocale: model.LocaleEnglish,
		StatusFilter: []model.TermStatus{model.TermPreferred},
	})
	assert.Len(t, matches, 1)

	// Filter to admitted only should not find "Repository".
	matches = mustLookup(t, tb, "Repository", terms.LookupOptions{
		SourceLocale: model.LocaleEnglish,
		StatusFilter: []model.TermStatus{model.TermAdmitted},
	})
	assert.Empty(t, matches)
}

func TestInMemoryTerms_Search(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)

	// Search by term text.
	results, total := mustSearch(t, tb, "save", "", "", 0, 100)
	assert.Equal(t, 1, total)
	assert.Len(t, results, 1)

	// Search by definition.
	results, total = mustSearch(t, tb, "abort", "", "", 0, 100)
	assert.Equal(t, 1, total)
	assert.Equal(t, "c2", results[0].ID)

	// Search by domain.
	_, total = mustSearch(t, tb, "software", "", "", 0, 100)
	assert.Equal(t, 3, total)

	// Filter by locale.
	_, total = mustSearch(t, tb, "", "de", "", 0, 100)
	assert.Equal(t, 3, total)

	// Pagination.
	results, total = mustSearch(t, tb, "", "", "", 0, 2)
	assert.Equal(t, 3, total)
	assert.Len(t, results, 2)
}

func TestInMemoryTerms_Concepts(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)

	concepts := mustConcepts(t, tb)
	assert.Len(t, concepts, 3)
}

func TestInMemoryTerms_ConceptHelpers(t *testing.T) {
	concept := softwareConcepts()[2] // Repository concept

	// SourceTerm
	en := concept.SourceTerm(model.LocaleEnglish)
	require.NotNil(t, en)
	assert.Equal(t, "Repository", en.Text)

	// TargetTerms
	enTerms := concept.TargetTerms(model.LocaleEnglish)
	assert.Len(t, enTerms, 2) // Repository + Repo

	// PreferredTerm
	pref := concept.PreferredTerm(model.LocaleFrench)
	require.NotNil(t, pref)
	assert.Equal(t, "Depot", pref.Text)

	// No preferred term for unknown locale.
	missing := concept.PreferredTerm("ja")
	assert.Nil(t, missing)
}

// TestConcept_HeadTerm holds the source side of a derived term rule to the
// term in use. The terms bundle orders a locale's terms by text, so a
// deprecated synonym can come first, and a rule keyed on it never matches
// source that uses the preferred term.
func TestConcept_HeadTerm(t *testing.T) {
	tests := []struct {
		name  string
		terms []termtypes.Term
		want  string
	}{
		{
			name: "preferred term after a deprecated synonym",
			terms: []termtypes.Term{
				{Text: "ship", Locale: "en-GB", Status: model.TermDeprecated},
				{Text: "vessel", Locale: "en-GB", Status: model.TermPreferred},
			},
			want: "vessel",
		},
		{
			name: "approved term when none is preferred",
			terms: []termtypes.Term{
				{Text: "mooring", Locale: "en-GB", Status: model.TermForbidden},
				{Text: "quay", Locale: "en-GB", Status: model.TermApproved},
			},
			want: "quay",
		},
		{
			name: "first term when every term is retired",
			terms: []termtypes.Term{
				{Text: "mooring", Locale: "en-GB", Status: model.TermDeprecated},
				{Text: "quay", Locale: "en-GB", Status: model.TermForbidden},
			},
			want: "mooring",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := termtypes.Concept{ID: "c", Terms: tt.terms}
			got := c.HeadTerm("en-GB")
			require.NotNil(t, got)
			assert.Equal(t, tt.want, got.Text)
		})
	}

	c := termtypes.Concept{ID: "c", Terms: []termtypes.Term{{Text: "vessel", Locale: "en-GB", Status: model.TermPreferred}}}
	assert.Nil(t, c.HeadTerm("nb"), "a locale the concept has no term in has no head term")
}

// --- Okapi parity tests ---

// termMatchStrings renders matches as "term@start-end", the shape a table can
// assert on without restating the whole TermMatch.
func termMatchStrings(matches []terms.TermMatch) []string {
	if len(matches) == 0 {
		return nil
	}
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		out = append(out, fmt.Sprintf("%s@%d-%d", m.Term.Text, m.Position.Start, m.Position.End))
	}
	return out
}

// TestInMemoryTerms_MatchRule pins the rule LookupAll matches by: whole words,
// and where two declared terms cover the same characters, the longer one. It is
// the rule Okapi's SimpleTB matches by, and the rule the voice-profile half of
// the same gate has always used — a term is a hit for the whole gate or for
// none of it.
func TestInMemoryTerms_MatchRule(t *testing.T) {
	tests := []struct {
		name     string
		declared []termtypes.Concept
		text     string
		want     []string
	}{
		{
			name: "a term is not found inside a longer word",
			declared: []termtypes.Concept{{
				ID:    "src",
				Terms: []termtypes.Term{{Text: "src", Locale: model.LocaleEnglish, Status: model.TermPreferred}},
			}},
			text: "WithinWordsrcWord has src at a word boundary",
			want: []string{"src@22-25"},
		},
		{
			name: "an underscore continues a word, so an identifier is one token",
			declared: []termtypes.Concept{
				{
					ID:    "berth",
					Terms: []termtypes.Term{{Text: "mooring", Locale: model.LocaleEnglish, Status: model.TermDeprecated}},
				},
				{
					ID:    "mooring-id",
					Terms: []termtypes.Term{{Text: "mooring_id", Locale: model.LocaleEnglish, Status: model.TermAdmitted}},
				},
			},
			text: "The mooring_id field names the mooring.",
			want: []string{"mooring_id@4-14", "mooring@31-38"},
		},
		{
			name: "a suffixed inflection is not the term",
			declared: []termtypes.Concept{{
				ID:    "berth",
				Terms: []termtypes.Term{{Text: "mooring", Locale: model.LocaleEnglish, Status: model.TermDeprecated}},
			}},
			text: "hides moorings whose draught is too great",
			want: nil,
		},
		{
			name: "the longer declared term wins where two cover the same words",
			declared: []termtypes.Concept{
				{
					ID:    "sc",
					Terms: []termtypes.Term{{Text: "source code", Locale: model.LocaleEnglish, Status: model.TermPreferred}},
				},
				{
					ID:    "c",
					Terms: []termtypes.Term{{Text: "code", Locale: model.LocaleEnglish, Status: model.TermPreferred}},
				},
			},
			text: "Review the source code carefully",
			want: []string{"source code@11-22"},
		},
		{
			name: "the shorter term still reports where it stands alone",
			declared: []termtypes.Concept{
				{
					ID:    "sc",
					Terms: []termtypes.Term{{Text: "source code", Locale: model.LocaleEnglish, Status: model.TermPreferred}},
				},
				{
					ID:    "c",
					Terms: []termtypes.Term{{Text: "code", Locale: model.LocaleEnglish, Status: model.TermPreferred}},
				},
			},
			text: "Review the source code, then the code",
			want: []string{"source code@11-22", "code@33-37"},
		},
		{
			name: "terms that merely overlap are both reported",
			declared: []termtypes.Concept{
				{
					ID:    "bp",
					Terms: []termtypes.Term{{Text: "berth plan", Locale: model.LocaleEnglish, Status: model.TermPreferred}},
				},
				{
					ID:    "pv",
					Terms: []termtypes.Term{{Text: "plan view", Locale: model.LocaleEnglish, Status: model.TermPreferred}},
				},
			},
			text: "the berth plan view",
			want: []string{"berth plan@4-14", "plan view@10-19"},
		},
		{
			name: "matches of one term never overlap",
			declared: []termtypes.Concept{{
				ID:    "ab",
				Terms: []termtypes.Term{{Text: "ab", Locale: model.LocaleEnglish, Status: model.TermPreferred}},
			}},
			text: "ab ab ab",
			want: []string{"ab@0-2", "ab@3-5", "ab@6-8"},
		},
		{
			name: "a multi-word term matches across any run of whitespace",
			declared: []termtypes.Concept{{
				ID:    "sc",
				Terms: []termtypes.Term{{Text: "source code", Locale: model.LocaleEnglish, Status: model.TermPreferred}},
			}},
			text: "the source\ncode there",
			want: []string{"source code@4-15"},
		},
		{
			name: "matching folds case",
			declared: []termtypes.Concept{{
				ID:    "sc",
				Terms: []termtypes.Term{{Text: "Src1 src2", Locale: model.LocaleEnglish, Status: model.TermPreferred}},
			}},
			text: "Here is src1 SRC2 in context",
			want: []string{"Src1 src2@8-17"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tb := terms.NewInMemoryStore()
			for _, c := range tt.declared {
				require.NoError(t, tb.AddConcept(context.Background(), c))
			}
			matches := mustLookupAll(t, tb, tt.text, terms.LookupOptions{
				SourceLocale: model.LocaleEnglish,
			})
			assert.Equal(t, tt.want, termMatchStrings(matches))
			for _, m := range matches {
				assert.Equal(t,
					strings.ToLower(m.Term.Text),
					strings.ToLower(collapseSpace(tt.text[m.Position.Start:m.Position.End])),
					"the reported range covers the matched term")
			}
		})
	}
}

// collapseSpace turns every run of whitespace into a single space, so a
// multi-word match found across a line break compares against its term.
func collapseSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

func TestInMemoryTerms_InterfaceCompliance(t *testing.T) {
	tb := terms.NewInMemoryStore()
	var _ terms.Terminology = tb
	require.NoError(t, tb.Close())
}

// --- CSV import/export tests ---

func TestCSVImportExport(t *testing.T) {
	csvContent := `Save,Sauvegarder,software,To store data,preferred
Cancel,Annuler,software,To abort,preferred
Repository,Depot,software,Code repository,approved
`

	tb := terms.NewInMemoryStore()
	count, err := terms.ImportCSV(context.Background(), tb, strings.NewReader(csvContent), terms.CSVImportOptions{
		SourceLocale: model.LocaleEnglish,
		TargetLocale: model.LocaleFrench,
	})
	require.NoError(t, err)
	assert.Equal(t, 3, count.Concepts)
	assert.Equal(t, 3, mustCount(t, tb))

	// Verify imported data.
	matches := mustLookup(t, tb, "Save", terms.LookupOptions{
		SourceLocale: model.LocaleEnglish,
	})
	require.Len(t, matches, 1)
	assert.Equal(t, "software", matches[0].Concept.Domain)

	// Export.
	var buf bytes.Buffer
	err = terms.ExportCSV(context.Background(), tb, &buf, model.LocaleEnglish, model.LocaleFrench, true)
	require.NoError(t, err)

	exported := buf.String()
	assert.Contains(t, exported, "Save")
	assert.Contains(t, exported, "Sauvegarder")
	assert.Contains(t, exported, "source,target")
}

func TestCSVImportWithHeader(t *testing.T) {
	csvContent := `source,target,domain
Save,Sauvegarder,software
Cancel,Annuler,software
`

	tb := terms.NewInMemoryStore()
	count, err := terms.ImportCSV(context.Background(), tb, strings.NewReader(csvContent), terms.CSVImportOptions{
		SourceLocale: model.LocaleEnglish,
		TargetLocale: model.LocaleFrench,
		HasHeader:    true,
	})
	require.NoError(t, err)
	assert.Equal(t, 2, count.Concepts)
}

func TestCSVImportMonolingual(t *testing.T) {
	// A concept/voice-vocabulary list with a term + definition and no target column.
	csvContent := `term,definition
Bowrain,The localization platform
on-brand,Consistent with the voice
`

	tb := terms.NewInMemoryStore()
	count, err := terms.ImportCSV(context.Background(), tb, strings.NewReader(csvContent), terms.CSVImportOptions{
		SourceLocale: model.LocaleEnglish,
		HasHeader:    true,
		Monolingual:  true,
	})
	require.NoError(t, err)
	assert.Equal(t, 2, count.Concepts)
	assert.Equal(t, 2, mustCount(t, tb))

	// Each concept holds exactly one term in the source locale (no translation pair).
	for _, c := range mustConcepts(t, tb) {
		require.Len(t, c.Terms, 1, "monolingual concept %s should have a single term", c.ID)
		assert.Equal(t, model.LocaleEnglish, c.Terms[0].Locale)
		assert.NotEmpty(t, c.Definition)
	}

	// The term is looked up by its source text and carries the definition.
	matches := mustLookup(t, tb, "Bowrain", terms.LookupOptions{
		SourceLocale: model.LocaleEnglish,
	})
	require.Len(t, matches, 1)
	assert.Equal(t, "The localization platform", matches[0].Concept.Definition)
	assert.Len(t, matches[0].Concept.Terms, 1)
}

func TestCSVImportMonolingualTermOnly(t *testing.T) {
	// The definition column is optional — a bare term list still imports.
	csvContent := "Bowrain\nkapi\n"

	tb := terms.NewInMemoryStore()
	count, err := terms.ImportCSV(context.Background(), tb, strings.NewReader(csvContent), terms.CSVImportOptions{
		SourceLocale: model.LocaleEnglish,
		Monolingual:  true,
	})
	require.NoError(t, err)
	assert.Equal(t, 2, count.Concepts)

	matches := mustLookup(t, tb, "kapi", terms.LookupOptions{
		SourceLocale: model.LocaleEnglish,
	})
	require.Len(t, matches, 1)
	assert.Empty(t, matches[0].Concept.Definition)
	require.Len(t, matches[0].Concept.Terms, 1)
	assert.Equal(t, "kapi", matches[0].Concept.Terms[0].Text)
}

// --- JSON import/export tests ---

func TestJSONImportExport(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)

	// Export.
	var buf bytes.Buffer
	err := terms.ExportJSON(context.Background(), tb, &buf, "test-terms")
	require.NoError(t, err)

	exported := buf.String()
	assert.Contains(t, exported, "test-terms")
	assert.Contains(t, exported, "Repository")

	// Re-import.
	tb2 := terms.NewInMemoryStore()
	count, err := terms.ImportJSON(context.Background(), tb2, strings.NewReader(exported))
	require.NoError(t, err)
	assert.Equal(t, 3, count.Concepts)

	c, ok := mustGetConcept(t, tb2, "c1")
	assert.True(t, ok)
	assert.Equal(t, "software", c.Domain)
}

// --- Pipeline tool tests ---

func processBlock(t *testing.T, tl interface {
	Process(ctx context.Context, in <-chan *model.Part, out chan<- *model.Part) error
}, block *model.Block) *model.Block {
	t.Helper()
	in := make(chan *model.Part, 1)
	out := make(chan *model.Part, 1)
	in <- &model.Part{Type: model.PartBlock, Resource: block}
	close(in)

	err := tl.Process(t.Context(), in, out)
	require.NoError(t, err)

	result := <-out
	return result.Resource.(*model.Block)
}

func TestTermLookupTool_Basic(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)

	tl := terms.NewTermLookupTool(tb, terms.TermLookupConfig{
		SourceLocale: model.LocaleEnglish,
		TargetLocale: model.LocaleFrench,
	})

	block := model.NewBlock("b1", "Click Save to save your work")
	result := processBlock(t, tl, block)

	// Should find "Save" and "save" (case-insensitive).
	count := result.Properties["term-count"]
	require.NotEmpty(t, count, "should have term annotations")

	// Verify at least one term annotation exists.
	var found bool
	if f := result.OverlayOf(model.OverlayTerm); f != nil {
		for _, span := range f.Spans {
			if strings.HasPrefix(span.ID, "term:") {
				ta, ok := span.Value.(*model.TermAnnotation)
				require.True(t, ok, "span value should be TermAnnotation")
				assert.Equal(t, "c1", ta.ConceptID)
				assert.Equal(t, model.MatchStrategyExact, ta.MatchType)
				assert.NotEmpty(t, ta.TargetTerms)
				assert.Equal(t, "Sauvegarder", ta.TargetTerms[0].Text)
				found = true
				break
			}
		}
	}
	assert.True(t, found, "should have at least one term annotation")
}

func TestTermLookupTool_MultipleTerms(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)

	tl := terms.NewTermLookupTool(tb, terms.TermLookupConfig{
		SourceLocale: model.LocaleEnglish,
		TargetLocale: model.LocaleGerman,
	})

	block := model.NewBlock("b1", "Click Save or Cancel")
	result := processBlock(t, tl, block)

	count := result.Properties["term-count"]
	assert.Equal(t, "2", count, "should find Save and Cancel")
}

func TestTermLookupTool_NonTranslatable(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)

	tl := terms.NewTermLookupTool(tb, terms.TermLookupConfig{
		SourceLocale: model.LocaleEnglish,
	})

	block := model.NewBlock("b1", "Click Save")
	block.Translatable = false
	result := processBlock(t, tl, block)

	// Should pass through without annotations.
	assert.Empty(t, result.AnnoMap())
}

func TestTermLookupTool_DomainFilter(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)
	require.NoError(t, tb.AddConcept(context.Background(), termtypes.Concept{
		ID:     "med-1",
		Domain: "medical",
		Terms: []termtypes.Term{
			{Text: "Save", Locale: model.LocaleEnglish, Status: model.TermPreferred},
		},
	}))

	// With domain filter, only software terms.
	tl := terms.NewTermLookupTool(tb, terms.TermLookupConfig{
		SourceLocale: model.LocaleEnglish,
		Domains:      []string{"software"},
	})

	block := model.NewBlock("b1", "Click Save")
	result := processBlock(t, tl, block)

	count := result.Properties["term-count"]
	assert.Equal(t, "1", count, "should find only software 'Save'")
}

func TestTermEnforceTool_Pass(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)

	te := terms.NewTermEnforceTool(tb, terms.TermEnforceConfig{
		SourceLocale: model.LocaleEnglish,
		TargetLocale: model.LocaleFrench,
	})

	block := model.NewBlock("b1", "Click Save")
	block.SetTargetText(model.LocaleFrench, "Cliquez sur Sauvegarder")
	result := processBlock(t, te, block)

	assert.Equal(t, "true", result.Properties["term-enforce-passed"])
	assert.Equal(t, "0", result.Properties["term-enforce-violations"])
}

func TestTermEnforceTool_Violation(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)

	te := terms.NewTermEnforceTool(tb, terms.TermEnforceConfig{
		SourceLocale: model.LocaleEnglish,
		TargetLocale: model.LocaleFrench,
	})

	block := model.NewBlock("b1", "Click Save")
	block.SetTargetText(model.LocaleFrench, "Cliquez sur Enregistrer") // wrong term
	result := processBlock(t, te, block)

	assert.Equal(t, "false", result.Properties["term-enforce-passed"])
	assert.Equal(t, "1", result.Properties["term-enforce-violations"])
	assert.Contains(t, result.Properties["term-enforce-errors"], "Save")
	assert.Contains(t, result.Properties["term-enforce-errors"], "Sauvegarder")

	// Should have violation annotation.
	var hasViolation bool
	if f := result.OverlayOf(model.OverlayTerm); f != nil {
		for _, span := range f.Spans {
			if strings.HasPrefix(span.ID, "term-violation:") {
				hasViolation = true
				break
			}
		}
	}
	assert.True(t, hasViolation, "should have term-violation annotation")
}

func TestTermEnforceTool_NoTarget(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)

	te := terms.NewTermEnforceTool(tb, terms.TermEnforceConfig{
		SourceLocale: model.LocaleEnglish,
		TargetLocale: model.LocaleFrench,
	})

	block := model.NewBlock("b1", "Click Save")
	// No target set — should pass through without enforcement.
	result := processBlock(t, te, block)

	assert.Empty(t, result.Properties["term-enforce-passed"])
}

func TestConcept_UsableTerms(t *testing.T) {
	c := termtypes.Concept{Terms: []termtypes.Term{
		{Text: "cryptage", Locale: "fr", Status: model.TermForbidden},
		{Text: "codage", Locale: "fr", Status: model.TermDeprecated},
		{Text: "chiffrement", Locale: "fr", Status: model.TermApproved},
		{Text: "chiffrage", Locale: "fr", Status: model.TermPreferred},
		{Text: "encryption", Locale: "en", Status: model.TermPreferred},
	}}
	texts := func(ts []termtypes.Term) []string {
		var out []string
		for _, tm := range ts {
			out = append(out, tm.Text)
		}
		return out
	}
	assert.Equal(t, []string{"chiffrage", "chiffrement"}, texts(c.UsableTerms("fr")))
	assert.Equal(t, []string{"chiffrage", "chiffrement"}, texts(c.UsableTerms("FR")), "the locale is compared in canonical form")
	assert.Empty(t, c.UsableTerms("de"))
}

// A concept whose target terms are all forbidden or deprecated holds no
// translation to expect, so the block is not reported.
func TestTermEnforceTool_NoAcceptableTargetTerm(t *testing.T) {
	tb := terms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(context.Background(), termtypes.Concept{
		ID: "c-enc",
		Terms: []termtypes.Term{
			{Text: "encryption", Locale: model.LocaleEnglish, Status: model.TermPreferred},
			{Text: "cryptage", Locale: model.LocaleFrench, Status: model.TermForbidden},
			{Text: "codage", Locale: model.LocaleFrench, Status: model.TermDeprecated},
		},
	}))

	te := terms.NewTermEnforceTool(tb, terms.TermEnforceConfig{
		SourceLocale: model.LocaleEnglish,
		TargetLocale: model.LocaleFrench,
	})

	block := model.NewBlock("b1", "Turn on encryption")
	block.SetTargetText(model.LocaleFrench, "Activez le chiffrement")
	result := processBlock(t, te, block)

	assert.Equal(t, "true", result.Properties["term-enforce-passed"])
	assert.Equal(t, "0", result.Properties["term-enforce-violations"])
	assert.Empty(t, result.Properties["term-enforce-errors"])
}

func TestTermEnforceTool_MultipleTerms(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)

	te := terms.NewTermEnforceTool(tb, terms.TermEnforceConfig{
		SourceLocale: model.LocaleEnglish,
		TargetLocale: model.LocaleFrench,
	})

	block := model.NewBlock("b1", "Click Save or Cancel")
	block.SetTargetText(model.LocaleFrench, "Cliquez sur Sauvegarder ou Annuler")
	result := processBlock(t, te, block)

	assert.Equal(t, "true", result.Properties["term-enforce-passed"])
	assert.Equal(t, "0", result.Properties["term-enforce-violations"])
}

func TestTermEnforceTool_PartialViolation(t *testing.T) {
	tb := terms.NewInMemoryStore()
	populateTB(t, tb)

	te := terms.NewTermEnforceTool(tb, terms.TermEnforceConfig{
		SourceLocale: model.LocaleEnglish,
		TargetLocale: model.LocaleFrench,
	})

	// "Save" correct, "Cancel" wrong.
	block := model.NewBlock("b1", "Click Save or Cancel")
	block.SetTargetText(model.LocaleFrench, "Cliquez sur Sauvegarder ou Supprimer")
	result := processBlock(t, te, block)

	assert.Equal(t, "false", result.Properties["term-enforce-passed"])
	assert.Equal(t, "1", result.Properties["term-enforce-violations"])
	assert.Contains(t, result.Properties["term-enforce-errors"], "Cancel")
}
