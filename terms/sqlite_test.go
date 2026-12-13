package terms_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sqliteSoftwareConcepts() []termtypes.Concept {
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
			Definition: "A storage location for code",
			Terms: []termtypes.Term{
				{Text: "Repository", Locale: model.LocaleEnglish, Status: model.TermApproved},
				{Text: "Depot", Locale: model.LocaleFrench, Status: model.TermApproved},
			},
		},
	}
}

func sqlitePopulateTB(t *testing.T, tb terms.Terminology) {
	t.Helper()
	for _, c := range sqliteSoftwareConcepts() {
		require.NoError(t, tb.AddConcept(context.Background(), c))
	}
}

func TestSQLiteTerms_AddAndGet(t *testing.T) {
	tb, err := terms.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	defer tb.Close()

	sqlitePopulateTB(t, tb)
	assert.Equal(t, 3, mustCount(t, tb))

	c, ok := mustGetConcept(t, tb, "c1")
	assert.True(t, ok)
	assert.Equal(t, "software", c.Domain)
	assert.Len(t, c.Terms, 3)
}

func TestSQLiteTerms_Delete(t *testing.T) {
	tb, err := terms.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	defer tb.Close()

	sqlitePopulateTB(t, tb)

	err = tb.DeleteConcept(context.Background(), "c2")
	require.NoError(t, err)
	assert.Equal(t, 2, mustCount(t, tb))

	_, ok := mustGetConcept(t, tb, "c2")
	assert.False(t, ok)
}

func TestSQLiteTerms_Update(t *testing.T) {
	tb, err := terms.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	defer tb.Close()

	sqlitePopulateTB(t, tb)

	err = tb.AddConcept(context.Background(), termtypes.Concept{
		ID:         "c1",
		Domain:     "software-ui",
		Definition: "Updated",
		Terms: []termtypes.Term{
			{Text: "Save", Locale: model.LocaleEnglish, Status: model.TermPreferred},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, 3, mustCount(t, tb))

	c, ok := mustGetConcept(t, tb, "c1")
	assert.True(t, ok)
	assert.Equal(t, "software-ui", c.Domain)
	assert.Len(t, c.Terms, 1)
}

func TestSQLiteTerms_Lookup(t *testing.T) {
	tb, err := terms.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	defer tb.Close()

	sqlitePopulateTB(t, tb)

	matches := mustLookup(t, tb, "Save", terms.LookupOptions{
		SourceLocale: model.LocaleEnglish,
	})
	require.Len(t, matches, 1)
	assert.Equal(t, "Save", matches[0].Term.Text)
	assert.Equal(t, 1.0, matches[0].Score)
}

func TestSQLiteTerms_LookupAll(t *testing.T) {
	tb, err := terms.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	defer tb.Close()

	sqlitePopulateTB(t, tb)

	text := "Click Save or Cancel"
	matches := mustLookupAll(t, tb, text, terms.LookupOptions{
		SourceLocale: model.LocaleEnglish,
	})
	require.GreaterOrEqual(t, len(matches), 2)
}

func TestSQLiteTerms_Search(t *testing.T) {
	tb, err := terms.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	defer tb.Close()

	sqlitePopulateTB(t, tb)

	results, total := mustSearch(t, tb, "save", "", "", 0, 100)
	assert.Equal(t, 1, total)
	assert.Len(t, results, 1)
}

// TestSQLiteTerms_NoDeadSearchTable guards against reintroducing the contentless
// tb_search FTS5 table (audit finding #39). The portable FTS path is the trigram
// index, which must exist and back Search; the never-populated/never-queried
// tb_search table must not.
func TestSQLiteTerms_NoDeadSearchTable(t *testing.T) {
	tb, err := terms.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	defer tb.Close()

	tableExists := func(name string) bool {
		var n int
		err := tb.DB().QueryRow(
			"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", name,
		).Scan(&n)
		require.NoError(t, err)
		return n > 0
	}

	assert.False(t, tableExists("tb_search"),
		"dead tb_search FTS5 table must not be created")
	assert.True(t, tableExists("tb_terms_trigram"),
		"trigram FTS5 index backing Search must exist")

	// The trigram path must still serve ranked search after the removal.
	sqlitePopulateTB(t, tb)
	results, total := mustSearch(t, tb, "repo", "", "", 0, 100)
	assert.Equal(t, 1, total)
	require.Len(t, results, 1)
	assert.Equal(t, "c3", results[0].ID)
}

func TestSQLiteTerms_InterfaceCompliance(t *testing.T) {
	tb, err := terms.NewSQLiteStore(":memory:")
	require.NoError(t, err)

	var _ terms.Terminology = tb
	var _ terms.Store = tb
	require.NoError(t, tb.Close())
}

func TestSQLiteTerms_AddConceptWithStream(t *testing.T) {
	tb, err := terms.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	defer tb.Close()

	mainConcept := termtypes.Concept{
		ID:     "c-main",
		Domain: "software",
		Terms: []termtypes.Term{
			{Text: "File", Locale: "en-US", Status: model.TermApproved},
			{Text: "Datei", Locale: "de-DE", Status: model.TermApproved},
		},
	}
	require.NoError(t, tb.AddConceptWithStream(context.Background(), mainConcept, "main"))

	featureConcept := termtypes.Concept{
		ID:     "c-feat",
		Domain: "software",
		Terms: []termtypes.Term{
			{Text: "Document", Locale: "en-US", Status: model.TermApproved},
			{Text: "Dokument", Locale: "de-DE", Status: model.TermApproved},
		},
	}
	require.NoError(t, tb.AddConceptWithStream(context.Background(), featureConcept, "feature/rebrand"))

	wsConcept := termtypes.Concept{
		ID:     "c-ws",
		Domain: "software",
		Terms: []termtypes.Term{
			{Text: "Save", Locale: "en-US", Status: model.TermApproved},
			{Text: "Speichern", Locale: "de-DE", Status: model.TermApproved},
		},
	}
	require.NoError(t, tb.AddConcept(context.Background(), wsConcept))

	concepts, total := mustSearchForStream(t, tb, "", "", "",
		"feature/rebrand", []string{"main", ""}, 0, 100)
	assert.Equal(t, 3, total)
	assert.Len(t, concepts, 3)
	assert.Equal(t, "c-feat", concepts[0].ID)

	concepts, total = mustSearchForStream(t, tb, "", "", "", "", nil, 0, 100)
	assert.Equal(t, 1, total)
	assert.Len(t, concepts, 1)
	assert.Equal(t, "c-ws", concepts[0].ID)

	concepts, total = mustSearchForStream(t, tb, "save", "", "",
		"feature/rebrand", []string{"main", ""}, 0, 100)
	assert.Equal(t, 1, total)
	assert.Len(t, concepts, 1)
	assert.Equal(t, "c-ws", concepts[0].ID)
}

func TestSQLiteTerms_FuzzyLookup(t *testing.T) {
	tb, err := terms.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	defer tb.Close()

	require.NoError(t, tb.AddConcept(context.Background(), termtypes.Concept{ID: "c1", Domain: "IT",
		Terms: []termtypes.Term{{Text: "computer", Locale: "en-US", Status: "approved"}}}))
	require.NoError(t, tb.AddConcept(context.Background(), termtypes.Concept{ID: "c2", Domain: "IT",
		Terms: []termtypes.Term{{Text: "computing", Locale: "en-US", Status: "approved"}}}))
	require.NoError(t, tb.AddConcept(context.Background(), termtypes.Concept{ID: "c3", Domain: "IT",
		Terms: []termtypes.Term{{Text: "unrelated", Locale: "en-US", Status: "approved"}}}))

	matches := mustLookup(t, tb, "computers", terms.LookupOptions{
		SourceLocale: "en-US",
		MinScore:     0.7,
	})
	assert.GreaterOrEqual(t, len(matches), 1)
	for _, m := range matches {
		assert.GreaterOrEqual(t, m.Score, 0.7)
		assert.NotEqual(t, "c3", m.Concept.ID)
	}
}

func TestSQLiteTerms_ScaleTest(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping scale test in short mode")
	}

	tb, err := terms.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	defer tb.Close()

	for i := range 500 {
		require.NoError(t, tb.AddConcept(context.Background(), termtypes.Concept{
			ID:     fmt.Sprintf("c%d", i),
			Domain: "domain",
			Terms: []termtypes.Term{
				{Text: fmt.Sprintf("terminology entry number %d", i), Locale: "en-US", Status: "approved"},
				{Text: fmt.Sprintf("entrée terminologique numéro %d", i), Locale: "fr-FR", Status: "approved"},
			},
		}))
	}

	assert.Equal(t, 500, mustCount(t, tb))

	matches := mustLookup(t, tb, "terminology entry number 42", terms.LookupOptions{
		SourceLocale: "en-US",
		MinScore:     0.7,
	})
	assert.GreaterOrEqual(t, len(matches), 1)

	concepts, total := mustSearch(t, tb, "terminology", "", "", 0, 10)
	assert.GreaterOrEqual(t, total, 1)
	assert.GreaterOrEqual(t, len(concepts), 1)
}

func TestSQLiteTerms_TermSourceField(t *testing.T) {
	tb, err := terms.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	defer tb.Close()

	// Add a terminology concept (default source).
	require.NoError(t, tb.AddConcept(context.Background(), termtypes.Concept{
		ID:     "term-1",
		Domain: "software",
		Terms: []termtypes.Term{
			{Text: "Save", Locale: model.LocaleEnglish, Status: model.TermPreferred},
		},
	}))

	// Add a voice vocabulary concept.
	require.NoError(t, tb.AddConcept(context.Background(), termtypes.Concept{
		ID:     "brand-1",
		Domain: "brand",
		Source: termtypes.TermSourceBrandVocabulary,
		Terms: []termtypes.Term{
			{Text: "Acme Cloud", Locale: model.LocaleEnglish, Status: model.TermPreferred},
		},
	}))

	// Verify source is persisted.
	c, ok := mustGetConcept(t, tb, "term-1")
	assert.True(t, ok)
	assert.Equal(t, termtypes.TermSourceTerminology, c.Source)

	c, ok = mustGetConcept(t, tb, "brand-1")
	assert.True(t, ok)
	assert.Equal(t, termtypes.TermSourceBrandVocabulary, c.Source)
}

func TestSQLiteTerms_SourceFilterLookup(t *testing.T) {
	tb, err := terms.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	defer tb.Close()

	require.NoError(t, tb.AddConcept(context.Background(), termtypes.Concept{
		ID:     "term-1",
		Domain: "software",
		Terms: []termtypes.Term{
			{Text: "Deploy", Locale: model.LocaleEnglish, Status: model.TermPreferred},
		},
	}))

	require.NoError(t, tb.AddConcept(context.Background(), termtypes.Concept{
		ID:     "brand-1",
		Domain: "brand",
		Source: termtypes.TermSourceBrandVocabulary,
		Terms: []termtypes.Term{
			{Text: "Deploy", Locale: model.LocaleEnglish, Status: model.TermPreferred},
		},
	}))

	// No filter: both match.
	matches := mustLookup(t, tb, "Deploy", terms.LookupOptions{
		SourceLocale: model.LocaleEnglish,
	})
	assert.Len(t, matches, 2)

	// Filter brand_vocabulary only.
	matches = mustLookup(t, tb, "Deploy", terms.LookupOptions{
		SourceLocale: model.LocaleEnglish,
		SourceFilter: []termtypes.TermSource{termtypes.TermSourceBrandVocabulary},
	})
	require.Len(t, matches, 1)
	assert.Equal(t, "brand-1", matches[0].Concept.ID)

	// Filter terminology only.
	matches = mustLookup(t, tb, "Deploy", terms.LookupOptions{
		SourceLocale: model.LocaleEnglish,
		SourceFilter: []termtypes.TermSource{termtypes.TermSourceTerminology},
	})
	require.Len(t, matches, 1)
	assert.Equal(t, "term-1", matches[0].Concept.ID)
}

func TestSQLiteTerms_SourceFilterLookupAll(t *testing.T) {
	tb, err := terms.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	defer tb.Close()

	require.NoError(t, tb.AddConcept(context.Background(), termtypes.Concept{
		ID:     "term-1",
		Domain: "software",
		Terms: []termtypes.Term{
			{Text: "Save", Locale: model.LocaleEnglish, Status: model.TermPreferred},
		},
	}))
	require.NoError(t, tb.AddConcept(context.Background(), termtypes.Concept{
		ID:     "brand-1",
		Domain: "brand",
		Source: termtypes.TermSourceBrandVocabulary,
		Terms: []termtypes.Term{
			{Text: "Save", Locale: model.LocaleEnglish, Status: model.TermPreferred},
		},
	}))

	matches := mustLookupAll(t, tb, "Click Save", terms.LookupOptions{
		SourceLocale: model.LocaleEnglish,
		SourceFilter: []termtypes.TermSource{termtypes.TermSourceBrandVocabulary},
	})
	require.Len(t, matches, 1)
	assert.Equal(t, "brand-1", matches[0].Concept.ID)
}

func TestSQLiteTerms_CompetitorTermField(t *testing.T) {
	tb, err := terms.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	defer tb.Close()

	require.NoError(t, tb.AddConcept(context.Background(), termtypes.Concept{
		ID:     "brand-1",
		Domain: "brand",
		Source: termtypes.TermSourceBrandVocabulary,
		Terms: []termtypes.Term{
			{Text: "Acme Cloud", Locale: model.LocaleEnglish, Status: model.TermPreferred, CompetitorTerm: false},
			{Text: "CompetitorX Cloud", Locale: model.LocaleEnglish, Status: model.TermForbidden, CompetitorTerm: true},
		},
	}))

	c, ok := mustGetConcept(t, tb, "brand-1")
	assert.True(t, ok)
	require.Len(t, c.Terms, 2)
	assert.False(t, c.Terms[0].CompetitorTerm)
	assert.True(t, c.Terms[1].CompetitorTerm)
}

func TestConceptRelation_JSON(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	rel := termtypes.ConceptRelation{
		ID:           "rel-1",
		SourceID:     "concept-1",
		TargetID:     "concept-2",
		RelationType: graph.LabelReplacedBy,
		Note:         "renamed at launch",
		Validity: &graph.Validity{
			ValidFrom: &now,
			Tags:      map[string]string{"market": "dach"},
		},
		CreatedAt: now,
	}
	data, err := json.Marshal(rel)
	require.NoError(t, err)

	var decoded termtypes.ConceptRelation
	require.NoError(t, json.Unmarshal(data, &decoded))
	assert.Equal(t, rel.ID, decoded.ID)
	assert.Equal(t, rel.SourceID, decoded.SourceID)
	assert.Equal(t, rel.TargetID, decoded.TargetID)
	assert.Equal(t, rel.RelationType, decoded.RelationType)
	assert.Equal(t, rel.Note, decoded.Note)
	require.NotNil(t, decoded.Validity)
	assert.True(t, decoded.Validity.ValidFrom.Equal(now))
	assert.Equal(t, rel.Validity.Tags, decoded.Validity.Tags)
	assert.True(t, decoded.CreatedAt.Equal(now))
}

func TestTermDesignation_WithValidity(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	later := now.Add(24 * time.Hour)

	td := terms.TermDesignation{
		Term: termtypes.Term{
			Text:   "Acme Cloud",
			Locale: model.LocaleEnglish,
			Status: model.TermPreferred,
		},
		Validity: &graph.Validity{
			ValidFrom: &now,
			ValidTo:   &later,
			Tags:      map[string]string{"region": "US"},
		},
	}

	data, err := json.Marshal(td)
	require.NoError(t, err)

	var decoded terms.TermDesignation
	require.NoError(t, json.Unmarshal(data, &decoded))
	assert.Equal(t, td.Term.Text, decoded.Term.Text)
	assert.NotNil(t, decoded.Validity)
	assert.True(t, decoded.Validity.ValidFrom.Equal(now))
	assert.True(t, decoded.Validity.ValidTo.Equal(later))
	assert.Equal(t, "US", decoded.Validity.Tags["region"])
}

// TestSQLiteTerms_LookupAllTargetTerms checks that a match carries its whole
// concept: the terms in every locale and the concept's properties.
func TestSQLiteTerms_LookupAllTargetTerms(t *testing.T) {
	tb, err := terms.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	defer tb.Close()

	enc := termtypes.Concept{
		ID: "c-enc", Domain: "security",
		Terms: []termtypes.Term{
			{Text: "encryption", Locale: "en", Status: model.TermApproved},
			{Text: "chiffrement", Locale: "fr", Status: model.TermApproved},
			{Text: "Verschlüsselung", Locale: "de", Status: model.TermApproved},
		},
		Properties: map[string]string{"team": "platform"},
	}
	require.NoError(t, tb.AddConcept(context.Background(), enc))

	matches := mustLookupAll(t, tb, "Turn on encryption", terms.LookupOptions{SourceLocale: "en", TargetLocale: "fr"})
	require.Len(t, matches, 1)
	got := matches[0].Concept
	assert.Equal(t, "platform", got.Properties["team"])
	byLocale := map[model.LocaleID][]string{}
	for _, tm := range got.Terms {
		byLocale[tm.Locale] = append(byLocale[tm.Locale], tm.Text)
	}
	assert.Equal(t, map[model.LocaleID][]string{
		"en": {"encryption"},
		"fr": {"chiffrement"},
		"de": {"Verschlüsselung"},
	}, byLocale)
}
