package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

func TestNeverHadWordings(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p, other := createTestProject(t, s), createTestProject(t, s)
	text := func(key, words, french string) *model.Block {
		b := model.NewBlock(key, words)
		b.Name, b.Translatable = key, true
		if french != "" {
			b.SetTargetText("fr", french)
		}
		return b
	}
	write := func(project, stream, item string, blocks ...*model.Block) {
		t.Helper()
		require.NoError(t, s.StoreBlocksForItem(ctx, project, stream, item, blocks))
	}
	write(p.ID, "main", "a.json", text("save", "Store", "Stocker"), text("open", "Open", ""), text("old", "Old", "Ancien"))
	write(p.ID, "main", "a.json", text("save", "Save", "Enregistrer"), text("open", "Open", ""), text("old", "Old", "Ancien"))
	write(p.ID, "main", "b.json", text("moved", "Moved", "D\u00e9plac\u00e9"))
	caf := text("cafe", "Coffee", "")
	caf.SetTargetRuns("fr", []model.Run{model.TextR("Un caf"), {Ph: &model.PlaceholderRun{ID: "1", Type: "entity", Data: "&eacute;", Equiv: "\u00e9"}}})
	write(p.ID, "main", "c.html", caf)
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "feature", Parent: "main"}))
	write(p.ID, "feature", "a.json", text("save", "Save", "Sauver"))
	write(other.ID, "main", "a.json", text("save", "Save", "Garder"))

	for name, tc := range map[string]struct {
		item, unit, wording string
		never               bool
	}{
		"the translation it has":                 {"a.json", "save", "Enregistrer", false},
		"one it had before":                      {"a.json", "save", "Stocker", false},
		"one it has on another stream":           {"a.json", "save", "Sauver", false},
		"one with other spaces":                  {"a.json", "save", "\n Enregistrer\u00a0 ", false},
		"its source":                             {"a.json", "open", "Open", false},
		"an earlier source of it":                {"a.json", "save", "Store", false},
		"one of another text":                    {"a.json", "open", "D\u00e9plac\u00e9", false},
		"one of another text, other spaces":      {"a.json", "open", "\tD\u00e9plac\u00e9\r\n", false},
		"one of a text it doesn't have":          {"gone.json", "save", "Stocker", false},
		"one with a character reference":         {"c.html", "cafe", "Un caf\u00e9", false},
		"a new one":                              {"a.json", "save", "Conserver", true},
		"a new one of a text it has none of":     {"a.json", "open", "Ouvrir", true},
		"a new one of a text it doesn't have":    {"gone.json", "save", "Conserver", true},
		"one that only another project has":      {"a.json", "save", "Garder", true},
		"one that differs in a letter's case":    {"a.json", "save", "enregistrer", true},
		"one that differs in a punctuation mark": {"a.json", "save", "Enregistrer.", true},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := s.NeverHadWordings(ctx, p.ID, "fr", []venue.AskedWording{{Item: tc.item, Unit: tc.unit, Hash: venue.WordingHash(tc.wording)}})
			require.NoError(t, err)
			assert.Equal(t, []bool{tc.never}, got)
		})
	}

	ask := func(language string, wordings ...string) []bool {
		t.Helper()
		var asked []venue.AskedWording
		for _, w := range wordings {
			asked = append(asked, venue.AskedWording{Item: "a.json", Unit: "old", Hash: venue.WordingHash(w)})
		}
		got, err := s.NeverHadWordings(ctx, p.ID, language, asked)
		require.NoError(t, err)
		return got
	}
	assert.Equal(t, []bool{true, false, true}, ask("fr", "Neuf", "Ancien", "Nouveau"), "each in its place")
	assert.Equal(t, []bool{true}, ask("de", "Ancien"), "another language's says nothing")
	assert.Empty(t, ask("fr"))

	_, err := s.db.ExecContext(ctx, `DELETE FROM block_history WHERE project_id = $1 AND text = 'Ancien'`, p.ID)
	require.NoError(t, err)
	assert.Equal(t, []bool{false}, ask("fr", "Neuf"), "the store can't say for a translation from before its history")
}
