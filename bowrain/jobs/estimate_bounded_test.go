package jobs

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/bowrain/testutil/sqlitetest"
	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	fwmemory "github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// boundedReads is a content store that refuses a block read scoped to a whole
// stream: no item, no ids and no limit. That read holds every block of the
// stream at once, which is what took the production server out of memory.
type boundedReads struct {
	store.ContentStore
	mu    sync.Mutex
	reads int
}

func (b *boundedReads) GetBlocks(ctx context.Context, q store.BlockQuery) ([]*venue.StoredBlock, error) {
	if q.ItemName == "" && len(q.IDs) == 0 && q.Limit <= 0 {
		return nil, fmt.Errorf("unbounded block read of stream %q", q.Stream)
	}
	b.mu.Lock()
	b.reads++
	b.mu.Unlock()
	return b.ContentStore.GetBlocks(ctx, q)
}

// estimateStores runs fn against the same fixture in both stores the server
// runs on.
func estimateStores(t *testing.T, fn func(t *testing.T, cs store.ContentStore)) {
	t.Run("postgres", func(t *testing.T) {
		cs, err := bstore.NewPostgresStoreFromDB(pgtest.NewTestDB(t))
		require.NoError(t, err)
		fn(t, cs)
	})
	t.Run("sqlite", func(t *testing.T) {
		cs, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "store.db"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = cs.Close() })
		fn(t, cs)
	})
}

// seedLargeEstimateProject stores a project several walk batches long, with
// every case the estimate counts: blocks held by the gate, untranslatable
// blocks, French targets that are current, stale or missing, German targets
// missing throughout, and sources the content memory answers. It returns the
// memory, which holds French for a share of the sources.
func seedLargeEstimateProject(t *testing.T, cs store.ContentStore, projectID string, n int) fwmemory.Store {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, cs.CreateProject(ctx, &store.Project{
		ID:                    projectID,
		Name:                  "Large estimate",
		DefaultSourceLanguage: "en",
		TargetLanguages:       []model.LocaleID{"fr", "de", "ja"},
	}))
	tm := fwmemory.NewInMemoryStore()
	const perItem = 250
	for start := 0; start < n; start += perItem {
		var blocks []*model.Block
		for i := start; i < min(start+perItem, n); i++ {
			source := fmt.Sprintf("Sentence number %d about the export settings", i)
			if i%11 == 0 {
				source += " wizard" // a word the terms forbid (heldWord)
			}
			b := model.NewBlock(fmt.Sprintf("b%05d", i), source)
			b.SourceLocale = "en"
			// A run has settled the source, as it now reads.
			b.SetEditionStatus(b.Authoritative(model.AuthorityPolicy{}), model.Status(model.SourceStatusWritten))
			store.StampSettledRevision(b, srcRevision(source))
			b.Translatable = i%17 != 0
			b.SetSourceFailing(b.Translatable && i%11 == 0)
			switch i % 5 {
			case 0: // translated from the source the block holds now
				b.SetTargetText("fr", "Phrase "+source)
				b.SetDerivation(model.EditionKey{Locale: "fr"}, &model.Derivation{Rev: srcRevision(source)})
			case 1: // translated from wording the source no longer carries
				b.SetTargetText("fr", "Ancienne phrase")
				b.SetDerivation(model.EditionKey{Locale: "fr"}, &model.Derivation{Rev: srcRevision("an older wording")})
			}
			// Every third source has an approved French translation in the
			// content memory, whatever the block carries.
			if i%3 == 0 {
				require.NoError(t, tm.Add(ctx, fwmemory.Entry{
					ID: fmt.Sprintf("m%05d", i),
					Variants: map[model.LocaleID][]model.Run{
						"en": {{Text: &model.TextRun{Text: source}}},
						"fr": {{Text: &model.TextRun{Text: "Phrase " + source}}},
					},
					HintSrcLang: "en",
				}))
			}
			blocks = append(blocks, b)
		}
		item := fmt.Sprintf("strings-%02d.json", start/perItem)
		order := store.DocumentOrderKeys(blocks)
		slices.Reverse(order)
		require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, "main", item, blocks))
		require.NoError(t, cs.SetBlockOrder(ctx, projectID, "main", item, order))
	}
	return tm
}

// heldWord is where an estimate of the project reads its wording rules: terms
// that forbid the word its held sources use.
func heldWord(cs store.ContentStore) PointCheckBinding {
	return PointCheckBinding{Store: cs, Terms: func(ctx context.Context) (terms.Terminology, error) {
		tb := terms.NewInMemoryStore()
		err := tb.AddConcept(ctx, termtypes.Concept{ID: "c-wizard", Terms: []termtypes.Term{
			{Text: "wizard", Locale: "en", Status: model.TermForbidden},
		}})
		return tb, err
	}}
}

// wholeStreamEstimate is the estimate as it was computed from one read of the
// whole stream. The test holds it as the reference the walk must reproduce.
// admits reports whether the gate lets a source through. sourceOnly are the
// items of the source-only collections.
func wholeStreamEstimate(ctx context.Context, cs store.ContentStore, tm fwmemory.Store, proj *store.Project, stream string, admits func(sb *venue.StoredBlock) bool, sourceOnly ...string) (ConvergenceEstimate, error) {
	est := ConvergenceEstimate{Note: estimateNote}
	gate := store.TranslateAfterFor(proj)
	est.Source.Gate = gate
	blocks, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: proj.ID, Stream: stream, Order: store.BlockOrderDocument})
	if err != nil {
		return est, err
	}
	requests := newEstimateRequests(PointCheckBinding{}, cs, proj, stream, nil)
	if err := requests.readCollections(ctx); err != nil {
		return est, err
	}
	ledger := loadDecisionLedger(ctx, cs, proj.ID, stream)
	var ready []*venue.StoredBlock
	for _, sb := range blocks {
		if sb == nil || sb.Block == nil || !sb.Block.Translatable || slices.Contains(sourceOnly, sb.ItemName) {
			continue
		}
		est.Source.Total++
		if admits(sb) {
			est.Source.Ready++
			if sb.Block.AsksForTranslation() {
				ready = append(ready, sb)
			}
		} else {
			est.Source.Held++
		}
	}
	source := proj.DefaultSourceLanguage
	for _, target := range proj.TargetLanguages {
		work := EstimateLocaleWork{Locale: string(target)}
		var pending []*venue.StoredBlock
		for _, sb := range ready {
			if ledger.needsDraft(sb, target) {
				pending = append(pending, sb)
			}
		}
		work.Pending = len(pending)
		if work.Pending == 0 {
			continue
		}
		remainder := pending
		if tm != nil && memoryHoldsPair(ctx, tm, source, target) {
			rules, rerr := RecycleTermRules(ctx, nil, proj, source, target)
			if rerr != nil {
				return ConvergenceEstimate{}, rerr
			}
			res, rerr := recycleBlocks(ctx, tm, pending, source, target, ledger, rules)
			if rerr == nil {
				work.ViaMemory = res.memoryCount
				remainder = filterStoredByRemainder(pending, res.remainder)
			}
		}
		work.ViaAI = len(remainder)
		counts := map[*store.Collection]*tools.RequestTokens{}
		for _, sb := range ready {
			col := requests.collections[sb.ItemName]
			if counts[col] == nil {
				if counts[col], err = requests.binding.CountRequests(ctx, col, target); err != nil {
					return est, err
				}
			}
			if slices.Contains(remainder, sb) {
				counts[col].Add(sb.ItemName, sb.Block)
			} else {
				counts[col].Pass(sb.ItemName, sb.Block, true)
			}
		}
		for _, count := range counts {
			count.Together = filesTogether(len(proj.TargetLanguages))
			work.TokenEstimate += count.Total()
		}
		est.Locales = append(est.Locales, work)
		est.Totals.Pending += work.Pending
		est.Totals.ViaMemory += work.ViaMemory
		est.Totals.ViaAI += work.ViaAI
		est.Totals.TokenEstimate += work.TokenEstimate
	}
	return est, nil
}

// The estimate walks the stream a batch at a time, never reading it whole,
// and answers with exactly the numbers the whole-stream read gave, on a
// project several batches long and in both stores.
func TestEstimateConvergence_WalksTheStreamAndKeepsTheEstimate(t *testing.T) {
	const n = 4*store.DefaultBlockBatch + 137
	estimateStores(t, func(t *testing.T, cs store.ContentStore) {
		ctx := t.Context()
		tm := seedLargeEstimateProject(t, cs, "proj-large", n)
		proj, err := cs.GetProject(ctx, "proj-large")
		require.NoError(t, err)

		want, err := wholeStreamEstimate(ctx, cs, tm, proj, "main", func(sb *venue.StoredBlock) bool {
			return store.TranslateAfterFor(proj).AdmitsBlock(sb.Block)
		})
		require.NoError(t, err)

		bounded := &boundedReads{ContentStore: cs}
		got, err := EstimateConvergence(ctx, bounded, tm, nil, heldWord(bounded), proj, "")
		require.NoError(t, err)
		assert.Equal(t, want, got)
		assert.GreaterOrEqual(t, bounded.reads, 4, "the texts with open work are read a batch at a time")

		// The fixture reaches every branch the estimate counts.
		assert.Equal(t, n-(n+16)/17, got.Source.Total, "untranslatable blocks are not counted")
		assert.Positive(t, got.Source.Held)
		require.Len(t, got.Locales, 3)
		fr := got.Locales[0]
		assert.Equal(t, "fr", fr.Locale)
		assert.Positive(t, fr.ViaMemory)
		assert.Positive(t, fr.ViaAI)
		assert.Less(t, fr.Pending, got.Source.Ready, "current French targets are owed nothing")
		assert.Equal(t, got.Source.Ready, got.Locales[1].Pending, "no block carries German")
		assert.Zero(t, got.Locales[1].ViaMemory, "the memory holds no German")
	})
}

// The model sweep picks its fixtures from the stream a batch at a time and
// picks the set the whole-stream selection picks.
func TestSweepFixturesFromStore_WalksTheStreamAndKeepsTheSelection(t *testing.T) {
	const n = 2*store.DefaultBlockBatch + 61
	estimateStores(t, func(t *testing.T, cs store.ContentStore) {
		ctx := t.Context()
		require.NoError(t, cs.CreateProject(ctx, &store.Project{
			ID: "proj-sweep", Name: "Sweep", DefaultSourceLanguage: "en",
		}))
		var blocks []*model.Block
		for i := range n {
			text := fmt.Sprintf("Plain sentence %d", i)
			switch i % 7 {
			case 0:
				text = fmt.Sprintf("Please save the draft %d", i)
			case 3:
				text = fmt.Sprintf("We utilize the draft %d", i)
			case 5:
				text = fmt.Sprintf("Kapiflow keeps draft %d", i)
			}
			b := model.NewBlock(fmt.Sprintf("s%05d", i), text)
			b.SourceLocale = "en"
			b.Translatable = i%13 != 0
			blocks = append(blocks, b)
		}
		require.NoError(t, cs.StoreBlocksForItem(ctx, "proj-sweep", "main", "ui.json", blocks))
		stored, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: "proj-sweep", Stream: "main", ItemName: "ui.json"})
		require.NoError(t, err)

		for name, sc := range map[string]*SweepContext{
			// Every quota fills early: the walk ends with the budget.
			"quotas fill": sweepTestContext(),
			// Only one trap kind: the refill takes the turned-away traps.
			"refill": {TermRules: sweepTestContext().TermRules},
		} {
			t.Run(name, func(t *testing.T) {
				want := twoPassSweepFixtures(stored, sc)
				assert.Equal(t, want, DeriveSweepFixtures(stored, sc))
				require.NotEmpty(t, want)
				got, err := sweepFixturesFromStore(ctx, &boundedReads{ContentStore: cs}, "proj-sweep", "main", sc)
				require.NoError(t, err)
				assert.Equal(t, want, got)
			})
		}
	})
}

// twoPassSweepFixtures is the fixture selection as it was made from the whole
// stream in two passes. The test holds it as the reference the walk must
// reproduce.
func twoPassSweepFixtures(blocks []*venue.StoredBlock, sc *SweepContext) []SweepFixture {
	if sc == nil {
		return nil
	}
	// Deterministic visit order.
	sorted := make([]*venue.StoredBlock, 0, len(blocks))
	for _, sb := range blocks {
		if sb == nil || sb.Block == nil || !sb.Block.Translatable {
			continue
		}
		sorted = append(sorted, sb)
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Block.ID < sorted[j].Block.ID })

	ruledTerms := make([]string, 0, len(sc.TermRules))
	for _, r := range sc.TermRules {
		ruledTerms = append(ruledTerms, r.Term)
	}
	sort.Strings(ruledTerms)

	// A block's terms are looked for as `kapi check` looks for them: in its
	// search text, where a character reference stands for its character.
	classify := func(b *model.Block) string {
		text, runs := b.SourceText(), b.SourceRuns()
		search := coreprofile.NewSearchText(text, runs).Text
		switch {
		case containsAnyTerm(search, ruledTerms):
			return "terms"
		case isVoiceTrap(text, runs, sc.Profile):
			return "voice"
		case containsAnyTerm(search, sc.DNT):
			return "dnt"
		}
		return ""
	}

	// Pass 1, balanced quotas per trap kind.
	quota := map[string]int{"terms": sweepTermsQuota, "voice": sweepVoiceQuota, "dnt": sweepDNTQuota}
	counts := map[string]int{}
	selected := map[string]bool{}
	var fixtures []SweepFixture
	for _, sb := range sorted {
		text := sb.Block.SourceText()
		if strings.TrimSpace(text) == "" || len(text) > sweepMaxSourceLen {
			continue
		}
		trap := classify(sb.Block)
		if trap == "" || counts[trap] >= quota[trap] {
			continue
		}
		counts[trap]++
		selected[sb.Block.ID] = true
		fixtures = append(fixtures, SweepFixture{BlockID: sb.Block.ID, SourceText: text, Trap: trap})
		if len(fixtures) >= maxSweepFixtures {
			return fixtures
		}
	}

	// Pass 2, refill spare capacity from the leftover traps (still in block-ID
	// order), so a project rich in one trap kind fills the whole budget.
	for _, sb := range sorted {
		if len(fixtures) >= maxSweepFixtures {
			break
		}
		if selected[sb.Block.ID] {
			continue
		}
		text := sb.Block.SourceText()
		if strings.TrimSpace(text) == "" || len(text) > sweepMaxSourceLen {
			continue
		}
		trap := classify(sb.Block)
		if trap == "" {
			continue
		}
		selected[sb.Block.ID] = true
		fixtures = append(fixtures, SweepFixture{BlockID: sb.Block.ID, SourceText: text, Trap: trap})
	}
	return fixtures
}
