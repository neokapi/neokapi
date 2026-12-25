package jobs

import (
	"slices"
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bmemory "github.com/neokapi/neokapi/bowrain/memory"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	fw "github.com/neokapi/neokapi/memory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// linkedPages is a project of two texts with the same words. The link of the
// second leads elsewhere, and its translation leads to a page for the
// language.
type linkedPages struct {
	cs store.ContentStore
	tm *bmemory.PostgresStore
}

const (
	pageProject  = "proj-linked"
	localAddress = "https://a.example/fr/new"
)

func newLinkedPages(t *testing.T) linkedPages {
	t.Helper()
	deps := newTestWorkerDeps(t)
	tm, err := bmemory.NewPostgresStoreFromDB(pgtest.NewTestDB(t), storekeytest.Key(t, "ws-linked"))
	require.NoError(t, err)
	require.NoError(t, deps.ContentStore.CreateProject(t.Context(), &store.Project{
		ID: pageProject, Name: "Linked", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"},
	}))
	page := func(id, address, french string) *model.Block {
		b := model.NewBlock(id, "")
		b.SourceLocale = "en"
		b.SetSourceRuns(linkRuns("Read ", "the guide", address))
		b.SetTargetRuns("fr", linkRuns("Lire ", "le guide", french))
		return b
	}
	require.NoError(t, deps.ContentStore.StoreBlocksForItem(t.Context(), pageProject, "main", "page.md",
		[]*model.Block{page("p1", oldAddress, oldAddress), page("p2", newAddress, localAddress)}))
	return linkedPages{cs: deps.ContentStore, tm: tm}
}

// decide records a verdict on the translation of a text, and returns how many
// entries it added to and removed from the memory.
func (p linkedPages) decide(t *testing.T, unit, verdict string) (promoted, evicted int) {
	t.Helper()
	rows, err := p.cs.GetBlocks(t.Context(), store.BlockQuery{ProjectID: pageProject, Stream: "main", ItemName: "page.md"})
	require.NoError(t, err)
	i := slices.IndexFunc(rows, func(sb *venue.StoredBlock) bool { return sb.SourceID == unit })
	require.GreaterOrEqual(t, i, 0)
	return PromoteDecisionsToMemory(t.Context(), p.cs, p.tm, pageProject, "main", "en", []venue.UnitDecision{{
		ItemName: "page.md", Unit: unit, Variant: "fr", ReviewState: verdict,
		Status:   string(model.TargetStatusEstablished),
		Revision: store.TargetRevision(rows[i], "fr"), Basis: rows[i].SourceRevision, DecidedBy: "reviewer@example.com",
	}})
}

// links maps where the source of each entry leads to where its translation
// does and the texts its approvals name.
func (p linkedPages) links(t *testing.T) map[string][]string {
	t.Helper()
	entries, err := p.tm.Entries(t.Context())
	require.NoError(t, err)
	out := map[string][]string{}
	for _, e := range entries {
		at := []string{e.Variant("fr")[1].PcOpen.Attrs[model.AttrHref]}
		for _, o := range e.Origins {
			at = append(at, o.Unit)
		}
		slices.Sort(at[1:])
		out[e.Variant("en")[1].PcOpen.Attrs[model.AttrHref]] = at
	}
	require.Len(t, out, len(entries), "each entry leads somewhere else")
	return out
}

// recycled is what a new text with the given link takes from the memory.
func (p linkedPages) recycled(t *testing.T, address string) fw.Reuse {
	t.Helper()
	b := model.NewBlock("new", "")
	b.SetSourceRuns(linkRuns("Read ", "the guide", address))
	matches, err := p.tm.Lookup(t.Context(), b, "en", "fr", fw.ReuseOptions(""))
	require.NoError(t, err)
	r, ok := fw.ReuseFor(matches, b.SourceRuns(), "en", "fr")
	require.True(t, ok)
	return r
}

// Two texts with the same words and other links are two pairs. Each keeps the
// address it was approved with, and a third text takes the words with its own.
func TestPromotionKeepsTheLinkOfEachText(t *testing.T) {
	p := newLinkedPages(t)
	for _, unit := range []string{"p1", "p2", "p1", "p2"} {
		promoted, _ := p.decide(t, unit, venue.ReviewStateApproved)
		assert.Equal(t, 1, promoted)
	}
	assert.Equal(t, map[string][]string{oldAddress: {oldAddress, "p1"}, newAddress: {localAddress, "p2"}}, p.links(t))

	first, second, third := p.recycled(t, oldAddress), p.recycled(t, newAddress), p.recycled(t, "https://a.example/third")
	assert.Equal(t, linkRuns("Lire ", "le guide", oldAddress), first.Target)
	assert.False(t, first.Recoded)
	assert.Equal(t, linkRuns("Lire ", "le guide", localAddress), second.Target)
	assert.False(t, second.Recoded, "approved for this very text")
	assert.Equal(t, linkRuns("Lire ", "le guide", "https://a.example/third"), third.Target)
	assert.True(t, third.Recoded)

	_, evicted := p.decide(t, "p2", venue.ReviewStateRejected)
	assert.Equal(t, 1, evicted)
	assert.Equal(t, map[string][]string{oldAddress: {oldAddress, "p1"}}, p.links(t))
}

// An entry written before links took part in the ID holds the approvals of
// both texts and the links of the first. It stays, and stands for the first
// text. The second gets an entry with its next approval, and a rejection of
// the second withdraws its approval from both.
func TestPromotionKeepsAnEntryWrittenBeforeLinksCounted(t *testing.T) {
	earlier := func(t *testing.T, p linkedPages) string {
		t.Helper()
		source, target := linkRuns("Read ", "the guide", oldAddress), linkRuns("Lire ", "le guide", oldAddress)
		entry := fw.Entry{
			ID: memoryEntryID("en", "fr", source, target), HintSrcLang: "en", ProjectID: pageProject, Unit: "p1",
			Variants: map[model.LocaleID][]model.Run{"en": source, "fr": target},
		}
		for _, unit := range []string{"p1", "p2"} {
			entry.Origins = append(entry.Origins, fw.Origin{Source: promotionOrigin, Key: approvalOriginKeys(unit, model.Variant("fr"))[0],
				Locale: "fr", ProjectID: pageProject, Unit: unit, AddedBy: "reviewer@example.com"})
		}
		require.NoError(t, p.tm.Add(t.Context(), entry))
		return entry.ID
	}

	t.Run("approved again", func(t *testing.T) {
		p := newLinkedPages(t)
		id := earlier(t, p)
		p.decide(t, "p1", venue.ReviewStateApproved)
		p.decide(t, "p2", venue.ReviewStateApproved)
		assert.Equal(t, map[string][]string{oldAddress: {oldAddress, "p1", "p2"}, newAddress: {localAddress, "p2"}}, p.links(t))
		_, held, err := p.tm.GetEntry(t.Context(), id)
		require.NoError(t, err)
		assert.True(t, held, "the entry keeps its ID")

		_, evicted := p.decide(t, "p2", venue.ReviewStateRejected)
		assert.Equal(t, 1, evicted)
		assert.Equal(t, map[string][]string{oldAddress: {oldAddress, "p1"}}, p.links(t))
	})

	t.Run("evicted and approved again", func(t *testing.T) {
		p := newLinkedPages(t)
		id := earlier(t, p)
		p.decide(t, "p1", venue.ReviewStateApproved)
		p.decide(t, "p2", venue.ReviewStateRejected)
		_, evicted := p.decide(t, "p1", venue.ReviewStateRejected)
		assert.Equal(t, 1, evicted)
		p.decide(t, "p1", venue.ReviewStateApproved)
		entry, held, err := p.tm.GetEntry(t.Context(), id)
		require.NoError(t, err)
		require.True(t, held, "the pair comes back under the ID its history is kept under")
		assert.Len(t, entry.Decisions, 3)
	})

	t.Run("rejected before it is approved again", func(t *testing.T) {
		p := newLinkedPages(t)
		earlier(t, p)
		_, evicted := p.decide(t, "p2", venue.ReviewStateRejected)
		assert.Zero(t, evicted, "the entry stays for the first text")
		assert.Equal(t, map[string][]string{oldAddress: {oldAddress, "p1"}}, p.links(t))
	})
}
