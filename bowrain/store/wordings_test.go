package store

import (
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

func TestHadWordings(t *testing.T) {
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
		had                 bool
	}{
		"the translation it has":                 {"a.json", "save", "Enregistrer", true},
		"one it had before":                      {"a.json", "save", "Stocker", true},
		"one it has on another stream":           {"a.json", "save", "Sauver", true},
		"one with other spaces":                  {"a.json", "save", "\n Enregistrer\u00a0 ", true},
		"its source":                             {"a.json", "open", "Open", true},
		"an earlier source of it":                {"a.json", "save", "Store", true},
		"one with a character reference":         {"c.html", "cafe", "Un caf\u00e9", true},
		"one of another text":                    {"a.json", "open", "D\u00e9plac\u00e9", false},
		"one of a text it doesn't have":          {"gone.json", "save", "Stocker", false},
		"a new one":                              {"a.json", "save", "Conserver", false},
		"a new one of a text it has none of":     {"a.json", "open", "Ouvrir", false},
		"one that only another project has":      {"a.json", "save", "Garder", false},
		"one that differs in a letter's case":    {"a.json", "save", "enregistrer", false},
		"one that differs in a punctuation mark": {"a.json", "save", "Enregistrer.", false},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := s.HadWordings(ctx, p.ID, "", "fr", []venue.AskedWording{{Item: tc.item, Unit: tc.unit, Hash: venue.WordingHash(tc.wording)}})
			require.NoError(t, err)
			assert.Equal(t, []bool{tc.had}, got)
		})
	}

	ask := func(language string, wordings ...string) []bool {
		t.Helper()
		var asked []venue.AskedWording
		for _, w := range wordings {
			asked = append(asked, venue.AskedWording{Item: "a.json", Unit: "old", Hash: venue.WordingHash(w)})
		}
		got, err := s.HadWordings(ctx, p.ID, "", language, asked)
		require.NoError(t, err)
		return got
	}
	assert.Equal(t, []bool{false, true, false}, ask("fr", "Neuf", "Ancien", "Nouveau"), "each in its place")
	assert.Equal(t, []bool{false}, ask("de", "Ancien"), "another language's says nothing")
	assert.Empty(t, ask("fr"))

	on := func(stream string, wordings ...string) []bool {
		t.Helper()
		var asked []venue.AskedWording
		for _, w := range wordings {
			asked = append(asked, venue.AskedWording{Item: "a.json", Unit: "save", Hash: venue.WordingHash(w)})
		}
		got, err := s.HadWordings(ctx, p.ID, stream, "fr", asked)
		require.NoError(t, err)
		return got
	}
	assert.Equal(t, []bool{true, false}, on("main", "Enregistrer", "Sauver"), "another stream has the second")
	assert.Equal(t, []bool{true, true}, on("feature", "Enregistrer", "Sauver"), "it took over the first")

	all := func(project, language string) []string {
		t.Helper()
		seen := map[string]bool{}
		require.NoError(t, s.EachWording(ctx, project, language, func(text string) error { seen[text] = true; return nil }))
		return slices.Sorted(maps.Keys(seen))
	}
	assert.Equal(t, []string{"Ancien", "D\u00e9plac\u00e9", "Enregistrer", "Sauver", "Stocker", "Un caf"}, all(p.ID, "fr"))
	assert.Equal(t, []string{"Garder"}, all(other.ID, "fr"))
	assert.Empty(t, all(p.ID, "de"))
	stop := errors.New("stop")
	require.ErrorIs(t, s.EachWording(ctx, p.ID, "fr", func(string) error { return stop }), stop)

	_, err := s.db.ExecContext(ctx, `DELETE FROM block_history WHERE project_id = $1 AND text = 'Ancien'`, p.ID)
	require.NoError(t, err)
	assert.Equal(t, []bool{true}, ask("fr", "Neuf"), "the store can't say for a translation from before its history")
}

// A push asks about up to venue.MaxAskedWordings wordings, and another about one.
// A stored plan serves only one of them well, so none is stored.
func TestHadWordings_IsPlannedForItsSize(t *testing.T) {
	s, err := NewPostgresStoreFromDB(pgtest.NewTestDBWithMaxConns(t, 1))
	require.NoError(t, err)
	p := createTestProject(t, s)
	_, err = s.HadWordings(t.Context(), p.ID, "main", "fr", []venue.AskedWording{{Item: "a.json", Unit: "save", Hash: venue.WordingHash("Enregistrer")}})
	require.NoError(t, err)
	var stored int
	require.NoError(t, s.db.QueryRowContext(t.Context(), `SELECT count(*) FROM pg_prepared_statements WHERE statement LIKE 'WITH texts AS%'`).Scan(&stored))
	assert.Zero(t, stored)
}
