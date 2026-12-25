package store_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/bowrain/testutil/sqlitetest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// equalTextStore is what the tests of equal texts read and write.
type equalTextStore interface {
	platstore.ContentStore
	platstore.DecisionStore
	platstore.VerdictReader
}

func equalTextStores(t *testing.T) map[string]equalTextStore {
	t.Helper()
	pg, err := bstore.NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	local, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "content.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = local.Close() })
	stores := map[string]equalTextStore{"postgres": pg, "sqlite": local}
	for _, s := range stores {
		require.NoError(t, s.CreateProject(t.Context(), &platstore.Project{ID: "p1", Name: "Equal", DefaultSourceLanguage: "en"}))
	}
	return stores
}

// verdict records what a person decided on the text at place of an item.
func verdict(t *testing.T, s equalTextStore, item string, place int, state string) {
	t.Helper()
	rows, err := s.ListBlockHashes(t.Context(), "p1", "main")
	require.NoError(t, err)
	for _, r := range rows {
		if r.ItemName == item && r.Position == place {
			_, err := s.UpsertUnitDecisions(t.Context(), "p1", "main", []venue.UnitDecision{{
				ItemName: item, Unit: r.Key(), Variant: "nb", ReviewState: state,
				DecidedBy: "reviewer@example.com", DecidedAt: "2026-12-01T10:00:00Z", Updated: "2026-12-01T10:00:00Z",
			}})
			require.NoError(t, err)
			return
		}
	}
	require.Fail(t, "no text", "%s at %d", item, place)
}

// verdicts lists what is decided on the texts of an item in document order, each
// by the first letter of its state and a dash for none.
func verdicts(t *testing.T, s equalTextStore, item string) string {
	t.Helper()
	list, err := s.ListVerdicts(t.Context(), "p1", "main")
	require.NoError(t, err)
	states := map[string]string{}
	for _, v := range list {
		if v.ItemName == item && v.Variant == "nb" {
			states[v.Unit] = v.ReviewState
		}
	}
	rows, err := s.ListBlockHashes(t.Context(), "p1", "main")
	require.NoError(t, err)
	var out strings.Builder
	for _, r := range rows {
		if r.ItemName != item {
			continue
		}
		if state := states[r.Key()]; state != "" {
			out.WriteString(state[:1])
		} else {
			out.WriteString("-")
		}
	}
	return out.String()
}

// A list of blocks reads in the order its document has them, whatever the ids of
// the rows are, and says which rows have a place.
func TestListBlockHashes_InDocumentOrder(t *testing.T) {
	for name, s := range equalTextStores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			const item = "guide.md"
			require.NoError(t, s.StoreItem(ctx, "p1", "main", &platstore.Item{Name: item, Format: "markdown", ItemType: "file"}))
			var blocks []*model.Block
			var keys []string
			for _, id := range []string{"d", "b", "a", "c"} {
				b := model.NewBlock(id, "Text "+id)
				blocks, keys = append(blocks, b), append(keys, id)
			}
			require.NoError(t, s.StoreBlocksForItem(ctx, "p1", "main", item, blocks))
			places := func() []string {
				rows, err := s.ListBlockHashes(ctx, "p1", "main")
				require.NoError(t, err)
				var out []string
				for _, r := range rows {
					out = append(out, r.Key()+strconv.Itoa(r.Position))
				}
				return out
			}
			assert.ElementsMatch(t, []string{"a0", "b0", "c0", "d0"}, places(), "nothing has a place before a push declares it")
			require.NoError(t, s.SetBlockOrder(ctx, "p1", "main", item, keys))
			assert.Equal(t, []string{"d1", "b2", "a3", "c4"}, places())
		})
	}
}

// The server reads a file again, from an upload or a repository, and a decision on
// one of several equal texts stays with it: a paragraph above them moves their
// names only, and one more of them that nothing tells from the others drops the
// decisions that differ. In a catalog the keys tell them apart.
func TestReplaceItem_DecisionsOnEqualTexts(t *testing.T) {
	const yes = "Wear a vest."
	paragraphs := func(texts ...string) []*model.Block {
		var out []*model.Block
		for i, text := range texts {
			b := model.NewBlock("", text)
			b.Name = "para" + strconv.Itoa(i+1)
			out = append(out, b)
		}
		return out
	}
	entries := func(keys ...string) []*model.Block {
		var out []*model.Block
		for _, key := range keys {
			b := model.NewBlock("", yes)
			b.Name = key
			out = append(out, b)
		}
		return out
	}
	s := equalTextStores(t)["postgres"]
	replace := func(item *platstore.Item, blocks []*model.Block) {
		t.Helper()
		_, err := platstore.ReplaceItem(t.Context(), s, "p1", "main", item, blocks, nil)
		require.NoError(t, err)
	}
	guide := &platstore.Item{Name: "guide.md", Format: "markdown", ItemType: "file"}
	replace(guide, paragraphs("Moor the boat.", yes, yes, "Sign the list."))
	verdict(t, s, guide.Name, 2, "rejected")
	verdict(t, s, guide.Name, 3, "approved")
	require.Equal(t, "-ra-", verdicts(t, s, guide.Name))

	replace(guide, paragraphs("Close the gate.", "Moor the boat.", yes, yes, "Sign the list."))
	assert.Equal(t, "--ra-", verdicts(t, s, guide.Name), "a paragraph above")
	replace(guide, paragraphs("Moor the boat.", yes, yes, "Sign the list."))
	assert.Equal(t, "-ra-", verdicts(t, s, guide.Name), "and removed again")
	replace(guide, paragraphs("Moor the boat.", yes, yes, yes, "Sign the list."))
	assert.Equal(t, "-----", verdicts(t, s, guide.Name), "one more of them")

	for keyed, want := range map[bool]string{true: "r-a", false: "---"} {
		catalog := &platstore.Item{Name: "strings-" + strconv.FormatBool(keyed), Format: "json", ItemType: "file", NamesBlocksByKey: keyed}
		replace(catalog, entries("ok", "accept"))
		verdict(t, s, catalog.Name, 1, "rejected")
		verdict(t, s, catalog.Name, 2, "approved")
		replace(catalog, entries("ok", "agree", "accept"))
		assert.Equal(t, want, verdicts(t, s, catalog.Name), "names are keys: %t", keyed)
	}
}
