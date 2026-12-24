package terms

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// The size a store gives is close to what it takes of the heap, whatever its
// concepts are like. A server keeps terms by it.
func TestInMemoryStore_SizeIsWhatItTakes(t *testing.T) {
	heap := func() int {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int(m.HeapAlloc)
	}
	word := func(kind string, i int) string { return strings.Clone(fmt.Sprintf("%s number %d", kind, i)) }
	for name, tc := range map[string]struct {
		concepts, languages, forms int
		more                       func(i int, c *termtypes.Concept)
	}{
		"a word in two languages": {concepts: 4000, languages: 2},
		"with forms":              {concepts: 3000, languages: 4, forms: 2},
		"in many languages":       {concepts: 1000, languages: 20, forms: 1},
		"described at length": {concepts: 2000, languages: 2, more: func(i int, c *termtypes.Concept) {
			c.Definition = strings.Repeat(word("what it means", i), 20)
			c.Terms[0].Note = word("how to use", i)
		}},
		"with properties and validity": {concepts: 2000, languages: 2, more: func(i int, c *termtypes.Concept) {
			c.Properties = map[string]string{word("scope", i): word("heading", i)}
			from := time.Now()
			c.Terms[1].Validity = &graph.Validity{ValidFrom: &from, Tags: map[string]string{"market": word("market", i)}}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			before := heap()
			tb := NewInMemoryStore()
			for i := range tc.concepts {
				c := termtypes.Concept{ID: word("concept", i), Domain: word("domain", i), Source: termtypes.TermSourceTerminology}
				for l := range tc.languages {
					term := termtypes.Term{Text: word("term", i), Locale: model.LocaleID(fmt.Sprintf("l%c", 'a'+l)), Status: model.TermStatus(strings.Clone("preferred"))}
					for f := range tc.forms {
						term.Forms = append(term.Forms, word(fmt.Sprintf("form %d", f), i))
					}
					c.Terms = append(c.Terms, term)
				}
				if tc.more != nil {
					tc.more(i, &c)
				}
				require.NoError(t, tb.AddConcept(t.Context(), c))
			}
			for l := range tc.languages {
				_, err := tb.LookupAll(t.Context(), "nothing here", LookupOptions{SourceLocale: model.LocaleID(fmt.Sprintf("l%c", 'a'+l))})
				require.NoError(t, err)
			}
			took := heap() - before
			assert.InEpsilon(t, took, tb.Size(), 0.15, "%d bytes of the heap", took)
			t.Logf("%d bytes a concept, %d by Size", took/tc.concepts, tb.Size()/tc.concepts)
			runtime.KeepAlive(tb)
		})
	}
}

// Shared hands out the concepts themselves, without the shadows a store keeps
// for itself.
func TestInMemoryStore_SharedIsNoCopy(t *testing.T) {
	tb := NewInMemoryStore()
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: "c-1", Terms: []termtypes.Term{{Text: "sign in", Locale: "en", Status: model.TermPreferred}}}))
	require.Len(t, tb.Shared(), 1)
	assert.Same(t, &tb.concepts[0], &tb.Shared()[0])

	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: ShadowIDPrefix + "c-1"}))
	held := tb.Shared()
	require.Len(t, held, 1)
	assert.Equal(t, "c-1", held[0].ID)
	assert.Len(t, tb.concepts, 2)
}
