package host

import (
	"fmt"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/memory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Texts of the record can have the same words and other links. An entry holds
// one source, so each translation in it has the links of that source, except
// one a person changed for the language. Otherwise a new text with the source's
// link would take the link of another text as a person's choice.
func TestAbsorbCommittedRecord_PairsATextWithItsOwnLinks(t *testing.T) {
	const a, b, local = "https://a.example/one", "https://a.example/two", "https://a.example/nb/one"
	page := func(paragraphs ...string) string { return strings.Join(paragraphs, "\n\n") + "\n" }
	read := func(link string) string { return fmt.Sprintf("Read [the guide](%s) first.", link) }
	les := func(link string) string { return fmt.Sprintf("Les [guiden](%s) først.", link) }
	se := func(link string) string { return fmt.Sprintf("Se [guiden](%s) først.", link) }
	lesen := func(link string) string { return fmt.Sprintf("Lesen Sie zuerst [die Anleitung](%s).", link) }

	for _, tc := range []struct {
		name       string
		source     string
		nb, de     string
		wantNb     string
		wantDe     string
		waits      bool // a new text with link a waits for review in nb
		wantSecond string
	}{
		{
			name:   "one translation of both",
			source: page(read(a), read(b)), nb: page(les(a), les(b)),
			wantNb: a, wantSecond: b,
		},
		{
			name:   "the translation in force is that of the second text",
			source: page(read(a), read(b)), nb: page(se(a), les(b)),
			wantNb: a, waits: true, wantSecond: b,
		},
		{
			// German is read first, so the entry holds the second text, and
			// Norwegian joins it with that text's link.
			name:   "a language only the second text is translated to",
			source: page(read(a), read(b)), nb: page(les(a), les(b)), de: page(read(a), lesen(b)),
			wantNb: a, waits: true, wantDe: a, wantSecond: b,
		},
		{
			name:   "a link for the language",
			source: page(read(a), read(b)), nb: page(les(local), les(b)),
			wantNb: local, wantSecond: b,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, root, recipe := newRecordProject(t, ".md")
			proj, err := project.Load(recipe)
			require.NoError(t, err)
			proj.Defaults.TargetLanguages = []model.LocaleID{"nb", "de"}
			require.NoError(t, project.Save(recipe, proj))
			writeDoc(t, root, "src/en.md", tc.source)
			writeDoc(t, root, "src/nb.md", tc.nb)
			if tc.de != "" {
				writeDoc(t, root, "src/de.md", tc.de)
			}
			absorb := func() {
				t.Helper()
				_, err := app.seedContext(t.Context(), recipe)
				require.NoError(t, err)
			}
			absorb()

			db, err := app.ProjectDB(t.Context(), root)
			require.NoError(t, err)
			// recycled is where the link of a new text with the given link leads.
			recycled := func(link string, locale model.LocaleID) (string, bool) {
				t.Helper()
				block := model.NewBlock("new", "")
				block.SetSourceRuns([]model.Run{
					model.TextR("Read "),
					{PcOpen: &model.PcOpenRun{ID: "1", Type: "link:hyperlink", Data: "[", Attrs: map[string]string{model.AttrHref: link}}},
					model.TextR("the guide"),
					{PcClose: &model.PcCloseRun{ID: "1", Type: "link:hyperlink", Data: "](" + link + ")"}},
					model.TextR(" first."),
				})
				matches, err := db.Memory().Lookup(t.Context(), block, "en", locale, memory.ReuseOptions(""))
				require.NoError(t, err)
				r, ok := memory.ReuseFor(matches, block.SourceRuns(), "en", locale)
				require.True(t, ok)
				i := 0
				for r.Target[i].PcOpen == nil {
					i++
				}
				return r.Target[i].PcOpen.Attrs[model.AttrHref], r.Recoded
			}
			check := func() {
				t.Helper()
				got, waits := recycled(a, "nb")
				assert.Equal(t, tc.wantNb, got)
				assert.Equal(t, tc.waits, waits)
				got, _ = recycled(b, "nb")
				assert.Equal(t, tc.wantSecond, got)
				if tc.wantDe != "" {
					got, waits = recycled(a, "de")
					assert.Equal(t, tc.wantDe, got)
					assert.True(t, waits, "nobody approved German for this text")
				}
			}
			check()

			// An entry an earlier version wrote pairs the first text with the
			// link of the second. The next read of the page puts it right.
			entries, err := db.Memory().Entries(t.Context())
			require.NoError(t, err)
			require.Len(t, entries, 1)
			wrong := entries[0]
			for locale, runs := range wrong.Variants {
				if locale != "en" {
					wrong.Variants[locale] = model.MapRuns(runs, func(r model.Run) model.Run {
						if r.PcOpen != nil {
							r.PcOpen.Attrs = map[string]string{model.AttrHref: "https://a.example/three"}
						}
						if r.PcClose != nil {
							r.PcClose.Data = "](https://a.example/three)"
						}
						return r
					})
				}
			}
			require.NoError(t, db.Memory().Add(t.Context(), wrong))
			writeDoc(t, root, "src/en.md", tc.source+"\nMore.\n")
			writeDoc(t, root, "src/nb.md", tc.nb+"\nMer.\n")
			if tc.de != "" {
				writeDoc(t, root, "src/de.md", tc.de+"\nMehr.\n")
			}
			absorb()
			check()
		})
	}
}
