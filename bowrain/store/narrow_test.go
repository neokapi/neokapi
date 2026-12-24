package store

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// The statement finds words where passage.Says does, which is how a checkout
// reads them: across inline codes, in both texts, and in each form of a plural
// or a select with the words around it.
func TestNarrowItem_SaysWhatTheTextSays(t *testing.T) {
	s, err := NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	ctx := t.Context()
	p := &platstore.Project{Name: "Words", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"}}
	require.NoError(t, s.CreateProject(ctx, p))
	text := func(s string) model.Run { return model.Run{Text: &model.TextRun{Text: s}} }
	bold := func(s string) []model.Run {
		return []model.Run{{PcOpen: &model.PcOpenRun{ID: "1", Type: "fmt:bold", Data: "<b>"}}, text(s), {PcClose: &model.PcCloseRun{ID: "1", Type: "fmt:bold", Data: "</b>"}}}
	}
	name := model.Run{Ph: &model.PlaceholderRun{ID: "2", Type: "jsx:var", Data: "{name}", Equiv: "name"}}
	of := func(parts ...any) []model.Run {
		var out []model.Run
		for _, part := range parts {
			switch part := part.(type) {
			case string:
				out = append(out, text(part))
			case model.Run:
				out = append(out, part)
			case []model.Run:
				out = append(out, part...)
			}
		}
		return out
	}
	ref := func(data string) model.Run {
		return model.Run{Ph: &model.PlaceholderRun{ID: "3", Type: "code:entity", Data: data}}
	}
	files := func(one, other string) model.Run {
		return model.Run{Plural: &model.PluralRun{Pivot: "count", Forms: map[model.PluralForm][]model.Run{"one": of(one), "other": of(other)}}}
	}
	who := model.Run{Select: &model.SelectRun{Pivot: "who", Cases: map[string][]model.Run{"other": of("They"), "female": of("She")}}}

	var blocks []*model.Block
	for _, b := range []struct {
		id             string
		source, target []model.Run
	}{
		{"plain", of("Send the web hook"), of("Send webhooken")},
		{"coded", of("Send the ", bold("web hook"), " again"), nil},
		{"placeholder", of("Dear ", name, ", send it"), of("Kjære ", name, ", send den")},
		{"plural", of("You have ", files("one hook", "many hooks"), " left"), of("Du har ", files("én krok", "mange kroker"), " igjen")},
		{"select", of(who, " sent the hook"), nil},
		{"quotes", of(`Say "100% <b>" & \n go_on`), of(`Si "ÆØÅ"`)},
		{"empty", nil, nil},
		{"reference", of("The caf", ref("&eacute;"), " is open\nfrom 8", ref("&nbsp;"), "AM"), of("Kaf", ref("&#233;"), "en  er\u202f\u00e5pen")},
		{"translated reference", of("Tea"), of("Th", ref("&eacute;"), " & caf\u00e9")},
		{"formed reference", of(files("one cup", "many cups"), " at the caf", ref("&#xE9;")), nil},
		{"spaces", of("Donau\u00adwellen,\u00a0\u00a0now\t\n  and\u3000then"), of(" ")},
		{"no reference", of("Q", ref("&nosuchname;"), "A"), nil},
	} {
		block := model.NewRunsBlock("", b.source)
		block.ID, block.Name, block.Translatable = b.id, b.id, true
		if b.target != nil {
			block.SetTargetRuns("nb", b.target)
		}
		blocks = append(blocks, block)
	}
	require.NoError(t, s.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: "a.json", Format: "json"}))
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "a.json", blocks))
	require.NoError(t, s.SetBlockOrder(ctx, p.ID, "main", "a.json", platstore.DocumentOrderKeys(blocks)))
	// Another file and another stream say the words too.
	other := model.NewBlock("other", "Send the web hook")
	other.Translatable = true
	require.NoError(t, s.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: "b.json", Format: "json"}))
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "b.json", []*model.Block{other}))
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "spring", Parent: "main"}))
	require.NoError(t, s.StoreItem(ctx, p.ID, "spring", &platstore.Item{Name: "a.json", Format: "json"}))
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "spring", "a.json", []*model.Block{other}))

	stored, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: "main", ItemName: "a.json", Order: platstore.BlockOrderDocument})
	require.NoError(t, err)
	require.Len(t, stored, len(blocks))
	for _, words := range []string{
		"web hook", "WEB HOOK", "the web hook again", "hook", "one hook left", "many hooks left", "have one", "left", "have  left", "youhave",
		"they sent", "she sent", "he", "sent", "name", "{name}", "dear , send", "<b>", `"100%`, "%", "_", `\n`, `\`, "'", "æøå", "ÆØÅ", "krok igjen", "mange kroker", "webhook", "nothing says this",
		"caf\u00e9", "CAF\u00c9 IS OPEN FROM", "caf is", "8 am", "8\u00a0am", "8am", "kaf\u00e9en er \u00e5pen", "th\u00e9 & CAF\u00c9", "th &", "eacute", "one cup at the caf\u00e9", "cups at the caf\u00e9",
		"donauwellen, now and then", "donau\u00adwellen", "now  and", "qa", "nosuchname",
	} {
		for _, locale := range []string{"", "nb"} {
			want := []string{}
			for _, sb := range stored {
				if passage.Says(sb.Block.SourceRuns(), words) || locale != "" && passage.Says(sb.Block.TargetRuns("nb"), words) {
					want = append(want, sb.ID)
				}
			}
			got, err := s.NarrowItem(ctx, platstore.ItemNarrowing{ProjectID: p.ID, Stream: "main", ItemName: "a.json", Locale: locale, Only: passage.Only{Text: words}, After: 100})
			require.NoError(t, err)
			assert.Equal(t, want, got.After, "%q in %q", words, locale)
			assert.Equal(t, len(want), got.Counts.All, "%q in %q", words, locale)
			assert.Empty(t, got.Before)
		}
	}
}

// A row whose runs cannot be read says nothing, and the others are found.
func TestNarrowItem_PastARowItCannotRead(t *testing.T) {
	s, err := NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	ctx := t.Context()
	p := &platstore.Project{Name: "Rows", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"}}
	require.NoError(t, s.CreateProject(ctx, p))
	require.NoError(t, s.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: "a.md", Format: "markdown"}))
	bad := []string{"{", "", "null", `{"text":"hook"}`, `["hook"]`, `[{"text":7}]`}
	blocks := []*model.Block{}
	for i := range len(bad) + 1 {
		b := model.NewBlock(fmt.Sprintf("b%d", i), "The hook")
		b.Name, b.Translatable = b.ID, true
		blocks = append(blocks, b)
	}
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "a.md", blocks))
	stored, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, ItemName: "a.md"})
	require.NoError(t, err)
	require.Len(t, stored, len(blocks))
	for i, runs := range bad {
		_, err := s.db.ExecContext(ctx, `UPDATE blocks SET source_json = $1 WHERE project_id = $2 AND id = $3`, runs, p.ID, stored[i].ID)
		require.NoError(t, err, runs)
	}
	got, err := s.NarrowItem(ctx, platstore.ItemNarrowing{ProjectID: p.ID, ItemName: "a.md", Locale: "nb", Only: passage.Only{Text: "hook"}, After: 9})
	require.NoError(t, err)
	assert.Equal(t, []string{stored[len(bad)].ID}, got.After)
	assert.Equal(t, passage.Counts{All: 1, Untranslated: 1}, got.Counts)
}

// The ids are the nearest on either side of a block, in the order the item
// reads, and the block itself is in neither list.
func TestNarrowItem_AroundABlock(t *testing.T) {
	s, err := NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	ctx := t.Context()
	p := &platstore.Project{Name: "Order", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"}}
	require.NoError(t, s.CreateProject(ctx, p))
	var blocks []*model.Block
	// The ids sort the other way round than the item reads.
	for _, id := range []string{"i", "h", "g", "f", "e", "d", "c", "b", "a"} {
		b := model.NewBlock(id, "Text "+id)
		b.Name, b.Translatable = id, id != "f"
		if id != "h" && id != "b" {
			b.SetTargetText("nb", "Tekst "+id)
		}
		blocks = append(blocks, b)
	}
	require.NoError(t, s.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: "a.md", Format: "markdown"}))
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "a.md", blocks))
	require.NoError(t, s.SetBlockOrder(ctx, p.ID, "main", "a.md", platstore.DocumentOrderKeys(blocks)))
	id := map[string]string{}
	stored, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, ItemName: "a.md"})
	require.NoError(t, err)
	for _, sb := range stored {
		id[sb.Block.Name] = sb.ID
	}
	idsOf := func(names ...string) []string {
		out := []string{}
		for _, n := range names {
			out = append(out, id[n])
		}
		return out
	}
	counts := passage.Counts{All: 9, Untranslated: 2, Waiting: 6}
	for _, tt := range []struct {
		name          string
		q             platstore.ItemNarrowing
		before, after []string
	}{
		{"around", platstore.ItemNarrowing{Block: "e", Before: 2, After: 2}, idsOf("g", "f"), idsOf("d", "c")},
		{"from the start", platstore.ItemNarrowing{Before: 2, After: 3}, idsOf(), idsOf("i", "h", "g")},
		{"what waits", platstore.ItemNarrowing{Block: "e", Before: 2, After: 9, Only: passage.Only{Standing: passage.StandingWaiting}}, idsOf("i", "g"), idsOf("d", "c", "a")},
		{"around a block that does not", platstore.ItemNarrowing{Block: "h", Before: 2, After: 1, Only: passage.Only{Standing: passage.StandingWaiting}}, idsOf("i"), idsOf("g")},
		{"what nobody translated", platstore.ItemNarrowing{After: 9, Only: passage.Only{Standing: passage.StandingUntranslated}}, idsOf(), idsOf("h", "b")},
		{"the numbers alone", platstore.ItemNarrowing{Block: "e"}, idsOf(), idsOf()},
	} {
		tt.q.ProjectID, tt.q.ItemName, tt.q.Locale, tt.q.Block = p.ID, "a.md", "nb", id[tt.q.Block]
		got, err := s.NarrowItem(ctx, tt.q)
		require.NoError(t, err, tt.name)
		assert.Equal(t, platstore.NarrowedItem{Counts: counts, Before: tt.before, After: tt.after}, got, tt.name)
	}

	own, err := s.NarrowItem(ctx, platstore.ItemNarrowing{ProjectID: p.ID, ItemName: "a.md"})
	require.NoError(t, err)
	assert.Equal(t, passage.Counts{All: 9}, own.Counts, "nobody translates an item into its own language")
	_, err = s.NarrowItem(ctx, platstore.ItemNarrowing{ProjectID: p.ID, ItemName: "a.md", Locale: "nb", Only: passage.Only{Standing: "lost"}})
	require.Error(t, err)
}
