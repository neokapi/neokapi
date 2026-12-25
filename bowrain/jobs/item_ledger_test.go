package jobs

import (
	"context"
	"errors"
	"maps"
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLoadItemLedger_IsTheItemsPartOfTheLedger holds the read a translation job
// makes against the read of the whole stream: the same records with the same
// draft marks and tallies, of one item in one language in every tone, in both
// stores the server runs on.
func TestLoadItemLedger_IsTheItemsPartOfTheLedger(t *testing.T) {
	estimateStores(t, func(t *testing.T, cs store.ContentStore) {
		ctx := t.Context()
		const projectID = "proj-item-ledger"
		require.NoError(t, cs.CreateProject(ctx, &store.Project{
			ID: projectID, Name: "Item ledger", DefaultSourceLanguage: "en",
			TargetLanguages: []model.LocaleID{"nb", "nb-NO", "fr"},
		}))
		items := []string{"ui.json", "docs/ui.json"}
		variants := []string{"nb", "nb;tone=formal", "nb-NO", "fr"}
		var decisions []venue.UnitDecision
		var drafts, repeats []store.DraftBasis
		for _, item := range items {
			require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, "main", item, []*model.Block{
				model.NewBlock("save", "Save"), model.NewBlock("open", "Open"),
			}))
			for _, unit := range []string{"save", "open"} {
				for _, variant := range variants {
					d := venue.UnitDecision{
						ItemName: item, Unit: unit, Variant: variant, ReviewState: venue.ReviewStateApproved,
						Basis: srcRevision("Save"), DecidedBy: "reviewer-1", Updated: "2026-12-01T10:00:00Z",
					}
					mark := store.DraftBasis{ItemName: item, Unit: unit, Variant: variant, Basis: srcRevision("Save")}
					if unit == "open" {
						d.ReviewState, d.Basis = venue.ReviewStateRejected, srcRevision("Open")
						mark.Basis = srcRevision("Open")
						repeats = append(repeats, mark)
					} else {
						drafts = append(drafts, mark)
					}
					decisions = append(decisions, d)
				}
			}
		}
		ds := cs.(store.DecisionStore)
		_, err := ds.UpsertUnitDecisions(ctx, projectID, "main", decisions)
		require.NoError(t, err)
		require.NoError(t, ds.RecordDraftBases(ctx, projectID, "main", drafts))
		require.NoError(t, cs.(store.RejectionLedger).RecordRepeatedDrafts(ctx, projectID, "main", repeats))

		whole := loadDecisionLedger(ctx, cs, projectID, "main")
		require.Len(t, whole, len(decisions))
		for _, item := range items {
			blocks, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: projectID, Stream: "main", ItemName: item})
			require.NoError(t, err)
			require.Len(t, blocks, 2)
			for locale, of := range map[model.LocaleID][]string{"nb": {"nb", "nb;tone=formal"}, "nb-NO": {"nb-NO"}, "fr": {"fr"}, "de": nil} {
				t.Run(item+" "+string(locale), func(t *testing.T) {
					want := maps.Clone(whole)
					maps.DeleteFunc(want, func(k decisionUnitKey, _ ledgerRecord) bool {
						for _, v := range of {
							if k.item == item && k.variant == v {
								return false
							}
						}
						return true
					})
					got := loadItemLedger(ctx, cs, projectID, "main", blocks, locale)
					assert.Len(t, got, 2*len(of))
					if len(of) > 0 {
						assert.Equal(t, want, got)
						k := decisionUnitKey{item: item, unit: "open", variant: of[0]}
						assert.Equal(t, 2, got[k].rejections.Count, "the rejection and the draft that repeated it")
						k.unit = "save"
						assert.Equal(t, srcRevision("Save"), got[k].draftBasis)
					}
				})
			}
		}
	})
}

// itemLedgerOnly is the server's store without the reads of a stream's whole
// ledger, which took a worker that ran sixteen jobs out of memory.
type itemLedgerOnly struct{ *bstore.PostgresStore }

func (itemLedgerOnly) ListUnitDecisions(context.Context, string, string) ([]venue.UnitDecision, error) {
	return nil, errors.New("a job read every decision of the stream")
}

func (itemLedgerOnly) ListDraftBases(context.Context, string, string) ([]store.DraftBasis, error) {
	return nil, errors.New("a job read every draft mark of the stream")
}

// TestWorker_ReadsTheDecisionsOfItsItemOnly runs a job over a decided unit
// whose source moved, on a store that refuses to read the whole ledger. The
// job drafts the unit and marks its row, so it did read the unit's decision.
func TestWorker_ReadsTheDecisionsOfItsItemOnly(t *testing.T) {
	f := newBasisFixture(t)
	ctx := t.Context()
	f.decideStaleUnit(t)

	js, err := NewJobStore(f.db)
	require.NoError(t, err)
	deps := &WorkerDeps{
		JobStore:      js,
		ContentStore:  itemLedgerOnly{f.cs},
		Platform:      &PlatformProviderConfig{Provider: "demo"},
		ProviderStore: &fakeProviderResolver{cfg: bstore.ProviderConfig{Type: "demo"}},
	}
	job := &TranslationJob{
		ID: "item-ledger", WorkspaceSlug: "acme", ProjectID: f.projectID, ItemName: f.item, TargetLocale: "fr",
		ProviderConfigID: "platform", Model: "demo", Status: StatusQueued,
	}
	require.NoError(t, js.CreateJob(ctx, job))
	claimed, epoch, err := js.ClaimJob(ctx, job.ID)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, executeTranslationWithDeps(ctx, deps, job, epoch))

	drafts, err := f.cs.ListDraftBases(ctx, f.projectID, "main")
	require.NoError(t, err)
	assert.Equal(t, []store.DraftBasis{{ItemName: f.item, Unit: "stale", Variant: "fr", Basis: srcRevision(basisStaleSource)}}, drafts)
}
