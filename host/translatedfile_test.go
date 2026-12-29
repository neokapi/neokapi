package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/memory"
)

// keyedFormat writes a JSON catalog of "key=text" entries, and unkeyed a
// document of their texts.
var keyedFormat = followFormat{"json", func(entries []string) string {
	out := make([]string, len(entries))
	for i, e := range entries {
		key, text, _ := strings.Cut(e, "=")
		out[i] = `  "` + key + `": "` + text + `"`
	}
	return "{\n" + strings.Join(out, ",\n") + "\n}\n"
}}

func unkeyed(f followFormat) followFormat {
	return followFormat{f.ext, func(entries []string) string {
		out := make([]string, len(entries))
		for i, e := range entries {
			_, out[i], _ = strings.Cut(e, "=")
		}
		return f.write(out)
	}}
}

// The source of a translated file loses a text, has two of them in another
// order, or renames a key. Every translation left is approved, and the file is
// still not that of the document. The next run writes it as the document is now,
// with the approved words.
func TestAFileInTheShapeOfAnEarlierSourceIsWrittenAgain(t *testing.T) {
	parallelProjects(t)
	const (
		boat, boatFR   = "boat=Moor the boat.", "boat=Amarrez le bateau."
		crate, crateFR = "crate=Unload the crates.", "crate=Déchargez les caisses."
		list, listFR   = "list=Sign the list.", "list=Signez la liste."
	)
	type step struct {
		name         string
		source, want []string
		keyed        bool // only where a format has keys
	}
	steps := []step{
		{"the first text removed", []string{crate, list}, []string{crateFR, listFR}, false},
		{"the last text removed", []string{boat, crate}, []string{boatFR, crateFR}, false},
		{"a key renamed", []string{boat, "box=Unload the crates.", list}, []string{boatFR, "box=Déchargez les caisses.", listFR}, true},
		{"a key renamed and another removed", []string{"box=Unload the crates.", list}, []string{"box=Déchargez les caisses.", listFR}, true},
	}
	moved := step{"two texts in another order", []string{list, boat, crate}, []string{listFR, boatFR, crateFR}, false}
	for _, f := range []followFormat{unkeyed(followFormats[0]), unkeyed(followFormats[1]), keyedFormat} {
		cases := steps
		if f.ext != keyedFormat.ext {
			// The order of the keys of a catalog says nothing.
			cases = append([]step{moved}, steps...)
		}
		for _, tc := range cases {
			if tc.keyed && f.ext != keyedFormat.ext {
				continue
			}
			t.Run(f.ext+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				p := newTranslatedProject(t, f, []string{boat, crate, list}, []string{"Amarrez le bateau.", "Déchargez les caisses.", "Signez la liste."})
				for _, x := range p.texts() {
					p.decide(x.key, ReviewDecisionApproved)
				}
				require.Zero(t, p.standing().OutdatedFiles)

				p.writeSource(tc.source...)
				got := p.standing()
				assert.Equal(t, len(tc.want), got.AtLeast[string(model.TargetStatusEstablished)], "each approval is with its text")
				assert.Equal(t, 1, got.OutdatedFiles)
				assert.False(t, got.Shippable)
				assert.Equal(t, []model.LocaleID{"fr"}, localesNeedingPass([]LocaleCoverage{got}, []model.LocaleID{"fr"}))

				p.run()
				got = p.standing()
				assert.Equal(t, len(tc.want), got.AtLeast[string(model.TargetStatusEstablished)])
				assert.Zero(t, got.OutdatedFiles)
				assert.True(t, got.Shippable)
				written, err := os.ReadFile(filepath.Join(filepath.Dir(p.recipe), filepath.FromSlash(p.target())))
				require.NoError(t, err)
				assert.Equal(t, f.write(tc.want), string(written))
			})
		}
	}
}

// A file with more or fewer texts than its source, and no record of what each
// was made from, is shown as its names pair it. The content memory learns
// none of these pairs, because each can be the translation of a neighbor. A key
// that a format names a text by is no guess.
func TestAGuessedPairIsNotLearned(t *testing.T) {
	tests := []struct {
		name, ext      string
		source, target string
		guessed        int
		learned        map[string]string
	}{
		{
			"a paragraph added", "md",
			"Wear a vest.\n\nMoor the boat.\n\nSign the list.\n", "Amarrez le bateau.\n\nSignez la liste.\n",
			2, map[string]string{"Wear a vest.": "", "Moor the boat.": "", "Sign the list.": ""},
		},
		{
			"a section added", "md",
			"# Safety\n\nWear a vest.\n\n# Boats\n\nMoor the boat.\n", "# Bateaux\n\nAmarrez le bateau.\n",
			2, map[string]string{"Wear a vest.": "", "Moor the boat.": "", "Safety": "", "Boats": ""},
		},
		{
			"as many texts in both", "md",
			"# Boats\n\nMoor the boat.\n", "# Bateaux\n\nAmarrez le bateau.\n",
			0, map[string]string{"Moor the boat.": "Amarrez le bateau.", "Boats": "Bateaux"},
		},
		{
			"a key added", "json",
			`{"vest": "Wear a vest.", "boat": "Moor the boat."}`, `{"boat": "Amarrez le bateau."}`,
			0, map[string]string{"Wear a vest.": "", "Moor the boat.": "Amarrez le bateau."},
		},
		{
			"keys below the language", "yaml",
			"en:\n  vest: Wear a vest.\n  boat: Moor the boat.\n", "fr:\n  boat: Amarrez le bateau.\n",
			0, map[string]string{"Wear a vest.": "", "Moor the boat.": "Amarrez le bateau."},
		},
		{
			"another key in the same place", "json",
			`{"vest": "Wear a vest."}`, `{"boat": "Amarrez le bateau."}`,
			0, map[string]string{"Wear a vest.": ""},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a, recipe := changeProject(t, project.ContentItem{Path: "docs/*." + tc.ext, Target: "i18n/{lang}/*." + tc.ext},
				map[string]string{"docs/harbor." + tc.ext: tc.source, "i18n/fr/harbor." + tc.ext: tc.target},
				func(p *project.KapiProject) { p.Defaults.TargetLanguages = []model.LocaleID{"fr"} })
			t.Cleanup(a.Shutdown)
			plan, err := a.UpPlan(t.Context(), recipe, "en")
			require.NoError(t, err)
			assert.Equal(t, tc.guessed, plan.Totals.Unanswered, "the run drafts them, and its plan says so")

			res, err := a.AbsorbProjectRecord(t.Context(), recipe)
			require.NoError(t, err)
			assert.Equal(t, tc.guessed, res.Guessed)

			db, err := a.ProjectDB(t.Context(), filepath.Dir(recipe))
			require.NoError(t, err)
			learned := map[string]string{}
			for source := range tc.learned {
				found, err := db.Memory().LookupText(t.Context(), source, "en", "fr", memory.LookupOptions{MinScore: 1, MaxResults: 1})
				require.NoError(t, err)
				learned[source] = ""
				for _, m := range found {
					learned[source] = m.Entry.VariantText("fr")
				}
			}
			assert.Equal(t, tc.learned, learned)
		})
	}
}
