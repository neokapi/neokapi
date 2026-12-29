package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// writerKinds are the origins a translation can record, and whether a run drafts
// it again when only its original has changed.
var writerKinds = []struct {
	kind   string
	redone bool
}{
	{model.OriginHuman, false},
	{model.OriginAgent, false},
	{model.OriginAI, true},
	{model.OriginMT, true},
	{model.OriginMemory, true},
	{"", true},
}

const (
	writtenWas = "Colour picker"
	writtenNow = "Color picker"
)

// writtenProject is a project with one French translation for each kind of
// writer. Each was made from writtenWas, and its original is writtenNow.
func writtenProject(t *testing.T) (*storage.PgDB, *bstore.PostgresStore, basisFixture) {
	t.Helper()
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	f := basisFixture{db: db, cs: cs, projectID: "proj-written", item: "ui.json"}
	require.NoError(t, cs.CreateProject(t.Context(), &store.Project{
		ID: f.projectID, Name: "Written", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"fr"}, Properties: map[string]string{"translate_after": "none"},
	}))
	var blocks []*model.Block
	for _, w := range writerKinds {
		blocks = append(blocks, writtenBlock(w.kind, writtenNow))
	}
	require.NoError(t, cs.StoreBlocksForItem(t.Context(), f.projectID, "main", f.item, blocks))
	return db, cs, f
}

// writtenBlock is a text whose French was made from writtenWas by a writer of
// kind.
func writtenBlock(kind, source string) *model.Block {
	b := derivedBlock("by-"+kind, source, "Sélecteur "+kind, srcRevision(writtenWas))
	fr := model.EditionKey{Locale: "fr"}
	e, _ := b.Edition(fr)
	e.Origin = model.Origin{Kind: kind}
	b.SetEdition(fr, e)
	return b
}

// owedOf is the units a job owes a draft, by unit.
func (f basisFixture) owedOf(t *testing.T) (map[string]bool, decisionLedger, map[string]*venue.StoredBlock) {
	t.Helper()
	rows, err := f.cs.GetBlocks(t.Context(), store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: f.item})
	require.NoError(t, err)
	ledger := loadDecisionLedger(t.Context(), f.cs, f.projectID, "main")
	owed, units := map[string]bool{}, map[string]*venue.StoredBlock{}
	for _, sb := range rows {
		owed[sb.SourceID] = ledger.needsDraft(sb, "fr")
		units[sb.SourceID] = sb
	}
	return owed, ledger, units
}

// frTally is the store's count of the French translations.
func (f basisFixture) frTally(t *testing.T) store.DecisionBasisTally {
	t.Helper()
	tallies, err := f.cs.TallyDecisionBasis(t.Context(), f.projectID, "main")
	require.NoError(t, err)
	var out store.DecisionBasisTally
	for _, tl := range tallies {
		if tl.Variant == "fr" {
			out.Stale, out.Owed, out.RejectedOwed = out.Stale+tl.Stale, out.Owed+tl.Owed, out.RejectedOwed+tl.RejectedOwed
		}
	}
	return out
}

// When only its original has changed, a translation that a person or an agent
// wrote is stale and waits for a review. No job drafts it again, whether or not it
// is approved. The job and the store's count agree on every translation.
func TestDecisionLedger_NeedsDraft_LeavesAPersonsWords(t *testing.T) {
	tests := []struct {
		name string
		// review is the review state of each translation, empty for none.
		review string
		// handRedone is whether a translation written by hand is drafted again.
		handRedone bool
	}{
		{name: "never reviewed"},
		{name: "approved", review: "approved"},
		{name: "rejected", review: venue.ReviewStateRejected, handRedone: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, cs, f := writtenProject(t)
			if tc.review != "" {
				var ds []venue.UnitDecision
				for _, w := range writerKinds {
					ds = append(ds, venue.UnitDecision{
						ItemName: f.item, Unit: "by-" + w.kind, Variant: "fr", Status: string(model.TargetStatusTranslated),
						Revision: frRevision("Sélecteur " + w.kind), Basis: srcRevision(writtenWas),
						ReviewState: tc.review, DecidedBy: "reviewer-1", Updated: "2026-02-01T00:00:00Z",
					})
				}
				_, err := cs.UpsertUnitDecisions(t.Context(), f.projectID, "main", ds)
				require.NoError(t, err)
			}

			owed, ledger, units := f.owedOf(t)
			count := 0
			for _, w := range writerKinds {
				unit := "by-" + w.kind
				require.Contains(t, owed, unit)
				assert.Equal(t, w.redone || tc.handRedone, owed[unit], "%s: drafted again", unit)
				assert.False(t, ledger.stands(units[unit], "fr"), "%s is no translation of the present original", unit)
				if owed[unit] {
					count++
				}
			}
			tally := f.frTally(t)
			assert.Equal(t, len(writerKinds), tally.Stale, "each is stale")
			assert.Equal(t, count, tally.Owed, "the count and the job name the same translations")
			assert.Zero(t, tally.RejectedOwed)
		})
	}
}

// A run leaves a person's words and drafts a model's again. The person's
// translation waits for review.
func TestWorker_LeavesAPersonsWordsWhenTheOriginalChanged(t *testing.T) {
	db, cs, f := writtenProject(t)
	js, err := NewJobStore(db)
	require.NoError(t, err)
	deps := &WorkerDeps{
		JobStore: js, ContentStore: cs, Platform: &PlatformProviderConfig{Provider: "demo"},
		ProviderStore: &fakeProviderResolver{cfg: bstore.ProviderConfig{Type: "demo"}},
	}
	run := func(id, redraft string) {
		t.Helper()
		job := &TranslationJob{ID: id, WorkspaceSlug: "acme", ProjectID: f.projectID, ItemName: f.item, TargetLocale: "fr",
			ProviderConfigID: "platform", Model: "demo", Status: StatusQueued, RedraftBlock: redraft}
		require.NoError(t, js.CreateJob(t.Context(), job))
		claimed, epoch, err := js.ClaimJob(t.Context(), job.ID)
		require.NoError(t, err)
		require.True(t, claimed)
		require.NoError(t, executeTranslationWithDeps(t.Context(), deps, job, epoch))
		_, err = js.CompleteJob(t.Context(), job.ID, epoch)
		require.NoError(t, err)
	}

	run("job-1", "")
	_, _, units := f.owedOf(t)
	for _, w := range writerKinds {
		text := units["by-"+w.kind].Block.TargetText("fr")
		assert.Equal(t, w.redone, text != "Sélecteur "+w.kind, "%q: %s", w.kind, text)
	}
	assert.Equal(t, store.DecisionBasisTally{Stale: 2}, f.frTally(t), "both wait for a review, and nothing is owed")

	// A person asks for a new draft of their own translation.
	run("job-2", units["by-human"].ID)
	_, _, units = f.owedOf(t)
	assert.NotEqual(t, "Sélecteur human", units["by-human"].Block.TargetText("fr"))
	assert.Equal(t, "Sélecteur agent", units["by-agent"].Block.TargetText("fr"))
}
