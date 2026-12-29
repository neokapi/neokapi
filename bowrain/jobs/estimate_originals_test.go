package jobs

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/venue"
	fwmemory "github.com/neokapi/neokapi/memory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mixedOriginals are the sources a mixed project repeats in every item, each
// with every state of mixedStates.
var mixedOriginals = map[string]func(b *model.Block){
	"plain":        func(*model.Block) {},
	"another":      func(*model.Block) {},
	"in-memory":    func(*model.Block) {},
	"held wizard":  func(*model.Block) {},
	"doubled word": func(b *model.Block) { b.SetSourceText("Open the the export settings") },
	"empty":        func(b *model.Block) { b.SetSourceText(" \u00a0") },
	"code": func(b *model.Block) {
		b.SetSourceRuns([]model.Run{model.TextR("Hello "), {Ph: &model.PlaceholderRun{ID: "1", Type: "jsx:var", Data: "{name}", Equiv: "name"}}})
	},
	"failing finding": func(b *model.Block) {
		b.SetAnno(check.AnnotationKey, &check.FindingsAnnotation{Source: "import", Findings: []check.Finding{{Category: "style", Fails: true, Message: "Write it out"}}})
	},
	"established": func(b *model.Block) {
		b.SetEditionStatus(b.Authoritative(model.AuthorityPolicy{}), model.Status(model.SourceStatusEstablished))
	},
	"not translatable": func(b *model.Block) { b.Translatable = false },
}

// mixedState is what a unit has in one language: a translation, a decision and
// a draft mark.
type mixedState struct {
	name    string
	write   func(b *model.Block, l model.LocaleID)
	variant string // appended to the language of the decision
	verdict string
	basis   func(current string) string
	drafted bool
	repeats int
}

var mixedStates = func() []mixedState {
	const older = "r:0000000000000001"
	now, before := func(c string) string { return c }, func(string) string { return older }
	runs := func(r ...model.Run) func(*model.Block, model.LocaleID) {
		return func(b *model.Block, l model.LocaleID) { b.SetTargetRuns(l, r) }
	}
	from := func(rev func(string) string) func(*model.Block, model.LocaleID) {
		return func(b *model.Block, l model.LocaleID) {
			b.SetTargetText(l, "Text in "+string(l))
			b.SetDerivation(model.Variant(l), &model.Derivation{Rev: rev(venue.SourceRevision(b, "en"))})
		}
	}
	formal := func(b *model.Block, l model.LocaleID, rev string) {
		key := model.EditionKey{Locale: l, Tone: "formal"}
		b.SetTargetEdition(key, model.Edition{Runs: []model.Run{model.TextR("Formal text")}})
		b.SetDerivation(key, &model.Derivation{Rev: rev})
	}
	return []mixedState{
		{name: "none"},
		{name: "current", write: from(now)},
		{name: "stale", write: from(before)},
		{name: "without a revision", write: runs(model.TextR("Text"))},
		{name: "blank", write: runs(model.TextR(" \t\u00a0\u2003"))},
		{name: "placeholder alone", write: runs(model.Run{Ph: &model.PlaceholderRun{ID: "1", Type: "jsx:var", Data: "{name}", Equiv: "name"}})},
		{name: "one tone, current", write: func(b *model.Block, l model.LocaleID) { formal(b, l, venue.SourceRevision(b, "en")) }},
		{name: "current, and a stale tone", write: func(b *model.Block, l model.LocaleID) { from(now)(b, l); formal(b, l, older) }},
		{name: "approved", write: from(now), verdict: venue.ReviewStateApproved, basis: now},
		{name: "approved for an older source", write: from(now), verdict: venue.ReviewStateApproved, basis: before},
		{name: "approved and drafted since", write: from(now), verdict: venue.ReviewStateApproved, basis: before, drafted: true},
		{name: "approved, made from an older source", write: from(before), verdict: venue.ReviewStateApproved, basis: now},
		{name: "rejected", write: from(now), verdict: venue.ReviewStateRejected, basis: now},
		{name: "rejected and drafted since", write: from(now), verdict: venue.ReviewStateRejected, basis: now, drafted: true},
		{name: "rejected to the stop", write: from(now), verdict: venue.ReviewStateRejected, basis: now, repeats: tool.MaxRejections - 1},
		{name: "a rejected tone", write: func(b *model.Block, l model.LocaleID) { from(now)(b, l); formal(b, l, venue.SourceRevision(b, "en")) },
			variant: ";tone=formal", verdict: venue.ReviewStateRejected, basis: now},
	}
}()

// seedMixedProject stores every original in every state, in items of a plain
// collection, a source-only one and none, and on a second stream that changes a
// few of them. The content memory has Norwegian for one of the originals.
func seedMixedProject(t *testing.T, cs store.ContentStore, languages ...model.LocaleID) (*store.Project, fwmemory.Store) {
	t.Helper()
	ctx := t.Context()
	proj := &store.Project{ID: "proj-mixed", Name: "Mixed", DefaultSourceLanguage: "en", TargetLanguages: languages}
	require.NoError(t, cs.CreateProject(ctx, proj))
	items := map[string]string{"loose.json": ""}
	for name, config := range map[string]map[string]string{"app": nil, "notes": {store.CollectionConfigSourceOnly: "true"}} {
		c := &store.Collection{ProjectID: proj.ID, Name: name, Kind: store.CollectionConnected, Owner: venue.ContextOwnerRecipe, ConnectorConfig: config}
		require.NoError(t, cs.CreateCollection(ctx, c))
		items[name+".json"] = c.ID
	}

	tm := fwmemory.NewInMemoryStore()
	ds := cs.(store.DecisionStore)
	seed := func(stream, item string, shift int) {
		var blocks []*model.Block
		var decisions []venue.UnitDecision
		var drafts, repeats []store.DraftBasis
		for _, original := range slices.Sorted(maps.Keys(mixedOriginals)) {
			for i := range mixedStates {
				unit := fmt.Sprintf("%s %s %02d", item, original, i)
				b := model.NewBlock(unit, fmt.Sprintf("Export the report, %s %d", original, i))
				b.Name, b.SourceLocale = unit, "en"
				mixedOriginals[original](b)
				if original == "in-memory" && item == "app.json" {
					require.NoError(t, tm.Add(ctx, fwmemory.Entry{ID: unit, HintSrcLang: "en", Variants: map[model.LocaleID][]model.Run{
						"en": {model.TextR(b.SourceText())}, "nb": {model.TextR("Eksporter rapporten")},
					}}))
				}
				// Each language takes another state, so a text can be current
				// in one and open in the other.
				for n, l := range languages {
					if l != model.NormalizeLocale(l) {
						continue
					}
					state := mixedStates[(i*(1+2*n)+shift*n)%len(mixedStates)]
					if state.write != nil {
						state.write(b, l)
					}
					if state.verdict == "" {
						continue
					}
					current := venue.SourceRevision(b, "en")
					variant := string(l) + state.variant
					decisions = append(decisions, venue.UnitDecision{ItemName: item, Unit: unit, Variant: variant, ReviewState: state.verdict,
						Basis: state.basis(current), Revision: "r:0000000000000002", DecidedBy: "reviewer-1", Updated: "2026-12-01T10:00:00Z"})
					mark := store.DraftBasis{ItemName: item, Unit: unit, Variant: variant, Basis: current}
					if state.drafted {
						drafts = append(drafts, mark)
					}
					for range state.repeats {
						repeats = append(repeats, mark)
					}
				}
				blocks = append(blocks, b)
			}
		}
		require.NoError(t, cs.StoreItem(ctx, proj.ID, stream, &store.Item{Name: item, Format: "json", CollectionID: items[item]}))
		order := store.DocumentOrderKeys(blocks)
		require.NoError(t, cs.StoreBlocksForItem(ctx, proj.ID, stream, item, blocks))
		if item == "app.json" { // the other files are stored without an order
			require.NoError(t, cs.SetBlockOrder(ctx, proj.ID, stream, item, order))
		}
		_, err := ds.UpsertUnitDecisions(ctx, proj.ID, stream, decisions)
		require.NoError(t, err)
		require.NoError(t, ds.RecordDraftBases(ctx, proj.ID, stream, drafts))
		for _, mark := range repeats {
			require.NoError(t, cs.(store.RejectionLedger).RecordRepeatedDrafts(ctx, proj.ID, stream, []store.DraftBasis{mark}))
		}
	}
	for n, item := range slices.Sorted(maps.Keys(items)) {
		seed("main", item, n)
	}
	// The SQLite store has no branches. There the stream has only its own texts.
	if branches, ok := cs.(store.StreamBranchStore); ok {
		require.NoError(t, branches.CreateStream(ctx, &store.Stream{ProjectID: proj.ID, Name: "spring", Parent: "main"}))
	}
	seed("spring", "app.json", 5)
	return proj, tm
}

// TestEstimateConvergence_IsTheEstimateFromEveryTextReadInFull compares the
// estimate with the one computed from every block read with its translations
// and settled one by one, over every original in every state.
func TestEstimateConvergence_IsTheEstimateFromEveryTextReadInFull(t *testing.T) {
	estimateStores(t, func(t *testing.T, cs store.ContentStore) {
		ctx := t.Context()
		proj, tm := seedMixedProject(t, cs, "nb", "de", "pt_BR")
		binding := heldWord(cs)
		_, branches := cs.(store.StreamBranchStore)
		for _, languages := range [][]model.LocaleID{{"nb", "de"}, {"de"}, {"nb", "de", "pt_BR"}, {"nb", "nb"}, nil} {
			for _, gate := range []model.TranslateAfterLevel{model.TranslateAfterNone, model.TranslateAfterWritten, model.TranslateAfterEstablished} {
				for _, stream := range []string{"main", "spring"} {
					t.Run(fmt.Sprint(languages, gate, stream), func(t *testing.T) {
						proj.TargetLanguages = languages
						proj.Properties = map[string]string{store.TranslateAfterProperty: string(gate)}
						rules, err := NewStreamChecks(ctx, binding, proj, stream)
						require.NoError(t, err)
						want, err := wholeStreamEstimate(ctx, cs, tm, proj, stream, func(sb *venue.StoredBlock) bool {
							if gate != model.TranslateAfterNone {
								rules.SettleSource(ctx, sb)
							}
							return store.SourceReady(gate, sb)
						}, "notes.json")
						require.NoError(t, err)

						got, err := EstimateConvergence(ctx, cs, tm, nil, binding, proj, stream)
						require.NoError(t, err)

						// Without a record of the stream its rules cannot be
						// read, so the gate holds every text.
						noRules := gate != model.TranslateAfterNone && stream != "main" && !branches
						if noRules {
							require.ErrorIs(t, got.Unread, sql.ErrNoRows)
							want.Unread = got.Unread
						}
						assert.Equal(t, want, got)
						if noRules {
							assert.Zero(t, got.Source.Ready)
							return
						}
						assert.Positive(t, got.Source.Ready)
						if gate != model.TranslateAfterNone {
							assert.Positive(t, got.Source.Held)
						}
						for _, l := range got.Locales {
							assert.Positive(t, l.ViaAI, l.Locale)
							if l.Locale == "nb" && gate != model.TranslateAfterEstablished {
								assert.Positive(t, l.ViaMemory)
							}
						}
					})
				}
			}
		}
	})
}

// TestEachOriginal reads the originals of a stream as GetBlocks does, without
// the translations, and marks every block with a draft due as open.
func TestEachOriginal(t *testing.T) {
	estimateStores(t, func(t *testing.T, cs store.ContentStore) {
		ctx := t.Context()
		languages := []model.LocaleID{"nb", "de"}
		proj, _ := seedMixedProject(t, cs, languages...)
		for _, stream := range []string{"main", "spring"} {
			t.Run(stream, func(t *testing.T) {
				open, position := map[string]bool{}, map[string]int{}
				var got []*venue.StoredBlock
				require.NoError(t, cs.EachOriginal(ctx, store.OriginalsQuery{ProjectID: proj.ID, Stream: stream, Languages: languages}, func(sb *venue.StoredBlock, at store.OriginalState) error {
					got, open[sb.Block.ID] = append(got, sb), at.Open
					position[sb.Block.ID] = at.Position
					return nil
				}))
				blocks, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: proj.ID, Stream: stream})
				require.NoError(t, err)
				ledger := loadDecisionLedger(ctx, cs, proj.ID, stream)

				var want []*venue.StoredBlock
				settled := 0
				for _, sb := range blocks {
					if !sb.Block.Translatable {
						continue
					}
					due := slices.ContainsFunc(languages, func(l model.LocaleID) bool { return ledger.needsDraft(sb, l) })
					if due {
						assert.True(t, open[sb.Block.ID], sb.Block.Name)
					} else if !open[sb.Block.ID] {
						settled++
					}
					for _, key := range sb.Block.EditionKeys() {
						if !sb.Block.IsSourceEdition(key) {
							sb.Block.RemoveEdition(key)
						}
					}
					want = append(want, sb)
				}
				assert.Positive(t, settled, "some texts need no second read")
				byID := func(a, b *venue.StoredBlock) int { return cmp.Compare(a.Block.ID, b.Block.ID) }
				slices.SortFunc(want, byID)
				slices.SortFunc(got, byID)
				require.Len(t, got, len(want))
				for i := range want {
					require.Equal(t, want[i], got[i])
				}

				translatable := true
				ordered, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: proj.ID, Stream: stream, Translatable: &translatable, Order: store.BlockOrderDocument})
				require.NoError(t, err)
				assert.True(t, slices.IsSortedFunc(ordered, func(a, b *venue.StoredBlock) int {
					return cmp.Or(cmp.Compare(a.ItemName, b.ItemName), cmp.Compare(position[a.Block.ID], position[b.Block.ID]), cmp.Compare(a.Block.ID, b.Block.ID))
				}), "the order of the file, by position and id")

				alone := 0
				require.NoError(t, cs.EachOriginal(ctx, store.OriginalsQuery{ProjectID: proj.ID, Stream: stream}, func(sb *venue.StoredBlock, at store.OriginalState) error {
					alone++
					assert.False(t, at.Open, "no language is asked for, so none has a draft due: %s", sb.Block.Name)
					return nil
				}))
				assert.Equal(t, len(want), alone)

				require.Greater(t, len(want), 1)
				for _, items := range [][]string{{want[0].ItemName}, {want[0].ItemName, want[len(want)-1].ItemName, "no such item"}, {}} {
					var some, wantSome []string
					require.NoError(t, cs.EachOriginal(ctx, store.OriginalsQuery{ProjectID: proj.ID, Stream: stream, Items: items, Languages: languages}, func(sb *venue.StoredBlock, at store.OriginalState) error {
						some = append(some, sb.Block.ID)
						assert.Equal(t, open[sb.Block.ID], at.Open, "open as in the read of every item: %s", sb.Block.Name)
						return nil
					}))
					for _, sb := range want {
						if slices.Contains(items, sb.ItemName) {
							wantSome = append(wantSome, sb.Block.ID)
						}
					}
					assert.ElementsMatch(t, wantSome, some, items)
				}
			})
		}

		stop := errors.New("enough")
		calls := 0
		err := cs.EachOriginal(ctx, store.OriginalsQuery{ProjectID: proj.ID}, func(*venue.StoredBlock, store.OriginalState) error { calls++; return stop })
		require.ErrorIs(t, err, stop)
		assert.Equal(t, 1, calls)
	})
}

// TestEstimateConvergence_SendsTheSameStatementsForAnyNumberOfTexts: what an
// estimate costs the database does not grow with the texts of the project.
func TestEstimateConvergence_SendsTheSameStatementsForAnyNumberOfTexts(t *testing.T) {
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	statements := func(texts int, translated bool) int {
		ctx := t.Context()
		proj := &store.Project{ID: fmt.Sprintf("proj-%d-%t", texts, translated), Name: "Statements", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb", "de"}}
		require.NoError(t, cs.CreateProject(ctx, proj))
		blocks := make([]*model.Block, texts)
		for i := range blocks {
			b := model.NewBlock(fmt.Sprintf("b%d", i), fmt.Sprintf("Export report %d", i))
			if translated {
				b.SetTargetText("nb", "Eksporter")
				b.SetTargetText("de", "Exportieren")
			}
			blocks[i] = b
		}
		require.NoError(t, cs.StoreItem(ctx, proj.ID, "main", &store.Item{Name: "ui.json", Format: "json"}))
		require.NoError(t, cs.StoreBlocksForItem(ctx, proj.ID, "main", "ui.json", blocks))
		var est ConvergenceEstimate
		sent := pgtest.Queries(t, db, func() {
			est, err = EstimateConvergence(ctx, cs, nil, nil, heldWord(cs), proj, "")
		})
		require.NoError(t, err)
		assert.Equal(t, texts, est.Source.Ready)
		if translated {
			assert.Zero(t, est.Totals.Pending)
		} else {
			assert.Equal(t, 2*texts, est.Totals.Pending)
		}
		return len(sent)
	}
	assert.Equal(t, statements(2, false), statements(60, false), "texts without a translation")
	assert.Equal(t, statements(2, true), statements(2*store.DefaultBlockBatch, true), "texts with every translation")
}
