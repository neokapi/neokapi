package terms

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// The store, which asks its index first, reports match for match what a scan for
// every term reports. The texts are the lines of this package, and the terms are words and
// phrases of the same lines, with others as their forms.
func TestLookupAll_IndexedTermsMatchLikeAllOfThem(t *testing.T) {
	ctx := t.Context()
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	var texts []string
	for _, f := range files {
		body, err := os.ReadFile(f)
		require.NoError(t, err)
		for line := range strings.Lines(string(body)) {
			if len(strings.Fields(line)) > 3 {
				texts = append(texts, line)
			}
		}
	}
	require.NotEmpty(t, texts)

	rnd := rand.New(rand.NewPCG(1, 2))
	phrase := func() string {
		words := strings.Fields(texts[rnd.IntN(len(texts))])
		at := rnd.IntN(len(words))
		return strings.Trim(strings.Join(words[at:min(len(words), at+1+rnd.IntN(2))], " "), "/.,()[]{}\"`:")
	}
	tb := NewInMemoryStore()
	statuses := []model.TermStatus{model.TermPreferred, model.TermApproved, model.TermForbidden}
	for i := range 800 {
		c := termtypes.Concept{ID: fmt.Sprintf("c%04d", rnd.IntN(10_000)), ProjectID: []string{"", "p", "q"}[i%3], Domain: []string{"", "legal"}[i%2]}
		for range 1 + rnd.IntN(3) {
			term := termtypes.Term{Text: phrase(), Locale: []model.LocaleID{"en", "nb"}[rnd.IntN(4)/3], Status: statuses[rnd.IntN(3)]}
			for range rnd.IntN(3) {
				term.Forms = append(term.Forms, phrase())
			}
			if term.Text != "" {
				c.Terms = append(c.Terms, term)
			}
		}
		require.NoError(t, tb.AddConcept(ctx, c))
	}

	found := 0
	for _, opts := range []LookupOptions{
		{SourceLocale: "en"},
		{SourceLocale: "en", CaseSensitive: true},
		{SourceLocale: "en", ProjectID: "p"},
		{SourceLocale: "en", ProjectID: "p", ProjectScope: ProjectScopeOnly, StatusFilter: []model.TermStatus{model.TermForbidden}},
		{SourceLocale: "en", Domains: []string{"Legal"}},
		{SourceLocale: "en", ConceptIDs: map[string]bool{tb.concepts[3].ID: true, tb.concepts[4].ID: true}},
		{SourceLocale: "nb"},
	} {
		opts = ApplyLookupDefaults(opts)
		var list []LocaleTerm
		for c, term := range tb.lookupTerms(opts) {
			list = append(list, LocaleTerm{Concept: c, Term: term})
		}
		for i := 0; i < len(texts); i += 7 {
			want := LookupAllTiered(texts[i], opts, list)
			found += len(want)
			got, err := tb.LookupAll(ctx, texts[i], opts)
			require.NoError(t, err)
			require.Equal(t, cloneMatches(want), got, "%q under %+v", texts[i], opts)
		}
	}
	assert.Greater(t, found, 10_000, "the lines hold the terms")
}

// A restriction to some concepts is applied to the list the store holds, which
// serves every restriction.
func TestLookupAll_ConceptsChangeBetweenLookups(t *testing.T) {
	tb := NewInMemoryStore()
	for _, id := range []string{"a", "b"} {
		require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: id, Terms: []termtypes.Term{{Text: "word " + id, Locale: "en", Status: model.TermPreferred}}}))
	}
	for _, id := range []string{"a", "b", "a"} {
		got, err := tb.LookupAll(t.Context(), "word a and word b", LookupOptions{SourceLocale: "en", ConceptIDs: map[string]bool{id: true}})
		require.NoError(t, err)
		assert.Equal(t, []string{id}, MatchedConceptIDs(got))
	}
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: "c", Terms: []termtypes.Term{{Text: "and", Locale: "en", Status: model.TermPreferred}}}))
	got, err := tb.LookupAll(t.Context(), "word a and word b", LookupOptions{SourceLocale: "en"})
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "c", "b"}, MatchedConceptIDs(got))
}
