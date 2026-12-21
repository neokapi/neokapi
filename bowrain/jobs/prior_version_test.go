package jobs

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bmemory "github.com/neokapi/neokapi/bowrain/memory"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	coreproject "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
)

// These tests drive the promotion and the worker over real PostgreSQL stores
// with the demo provider: a block whose source changes after a person approved
// its translation is drafted with that approved pair in the prompt.

const (
	priorItem       = "ui.json"
	priorUnit       = "save"
	priorOldSource  = "Save the file"
	priorOldTarget  = "Enregistrer le fichier"
	priorNewSource  = "Save the document"
	priorWorkspace  = "ws-prior"
	priorVoiceID    = "bp-prior"
	priorCollection = "app"
)

// scoringVoiceStore is the fake voice store, also taking the voice scores a
// completed job writes for its drafts.
type scoringVoiceStore struct{ fakeVoiceStore }

func (*scoringVoiceStore) StoreScore(context.Context, *coreprofile.StoredScore) error { return nil }

type priorFixture struct {
	cs        *bstore.PostgresStore
	tm        *bmemory.PostgresStore
	deps      *WorkerDeps
	projectID string
}

// newPriorFixture stores a project whose item sits in a collection at a
// declared point, governed by a workspace voice, with one block carrying a
// French translation a person is about to approve.
func newPriorFixture(t *testing.T) priorFixture {
	t.Helper()
	ctx := t.Context()
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	tm, err := bmemory.NewPostgresStoreFromDB(db, priorWorkspace)
	require.NoError(t, err)
	js, err := NewJobStore(db)
	require.NoError(t, err)

	const projectID = "proj-prior"
	require.NoError(t, cs.CreateProject(ctx, &store.Project{
		ID:                    projectID,
		Name:                  "Prior",
		WorkspaceID:           priorWorkspace,
		DefaultSourceLanguage: "en",
		TargetLanguages:       []model.LocaleID{"fr"},
		Properties:            map[string]string{"translate_after": "none"},
	}))
	col := &store.Collection{
		ProjectID: projectID, Name: priorCollection, Kind: store.CollectionUploaded, ItemLabel: "file", Stream: "main",
		Context: map[string]string{coreproject.ProductAxis: "acme", coreproject.ChannelAxis: "web"},
	}
	require.NoError(t, cs.CreateCollection(ctx, col))
	require.NoError(t, cs.StoreItem(ctx, projectID, "main", &store.Item{
		Name: priorItem, Format: "json", ItemType: "file", CollectionID: col.ID,
	}))

	b := derivedBlock(priorUnit, priorOldSource, priorOldTarget, srcRevision(priorOldSource))
	require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, "main", priorItem, []*model.Block{b}))

	deps := &WorkerDeps{
		JobStore:       js,
		ContentStore:   cs,
		Platform:       &PlatformProviderConfig{Provider: "demo"},
		ProviderStore:  &fakeProviderResolver{cfg: bstore.ProviderConfig{Type: "demo"}},
		MemoryResolver: MemoryResolverFunc(func(string) (memory.Store, error) { return tm, nil }),
		VoiceStore: &scoringVoiceStore{fakeVoiceStore{profiles: map[string]*coreprofile.VoiceProfile{
			priorVoiceID: {ID: priorVoiceID, Name: "Acme Voice", Version: 1, Tone: coreprofile.ToneProfile{Formality: "neutral"}},
		}}},
		WorkspaceDefault: fakeWorkspaceDefault{id: priorVoiceID},
	}
	return priorFixture{cs: cs, tm: tm, deps: deps, projectID: projectID}
}

func (f priorFixture) job(id string) *TranslationJob {
	return &TranslationJob{
		ID: id, WorkspaceID: priorWorkspace, WorkspaceSlug: "acme", ProjectID: f.projectID, ItemName: priorItem,
		TargetLocale: "fr", ProviderConfigID: "platform", Model: "demo", Status: StatusQueued,
	}
}

// fingerprint is the governing context a translation job for the item runs
// under, which is what an approval made there records.
func (f priorFixture) fingerprint(t *testing.T) string {
	t.Helper()
	proj, err := f.cs.GetProject(t.Context(), f.projectID)
	require.NoError(t, err)
	fp := jobTranslateBinding(f.deps, f.job("fp"), proj).GoverningFingerprint(t.Context())
	require.NotEmpty(t, fp, "the item is governed, so an approval records a context")
	return fp
}

// approve promotes a person's approval of the stored translation, recorded
// under the governing fingerprint given.
func (f priorFixture) approve(t *testing.T, fingerprint string) {
	t.Helper()
	promoted, _ := PromoteDecisionsToMemory(t.Context(), f.cs, f.tm, f.projectID, "main", "en", []venue.UnitDecision{{
		ItemName: priorItem, Unit: priorUnit, Variant: "fr",
		ReviewState: venue.ReviewStateApproved, Status: "established",
		Revision:             frRevision(priorOldTarget),
		Basis:                srcRevision(priorOldSource),
		DecidedBy:            "reviewer@example.com",
		GoverningFingerprint: fingerprint,
	}})
	require.Equal(t, 1, promoted)
}

// editSource rewrites the block's source, as a push of the edited file does:
// the translation it carries was made from the old source, so it is stale.
func (f priorFixture) editSource(t *testing.T) {
	t.Helper()
	b := derivedBlock(priorUnit, priorNewSource, priorOldTarget, srcRevision(priorOldSource))
	require.NoError(t, f.cs.StoreBlocksForItem(t.Context(), f.projectID, "main", priorItem, []*model.Block{b}))
}

func (f priorFixture) translate(t *testing.T, id string) *TranslationJob {
	t.Helper()
	ctx := t.Context()
	job := f.job(id)
	require.NoError(t, f.deps.JobStore.CreateJob(ctx, job))
	claimed, epoch, err := f.deps.JobStore.ClaimJob(ctx, job.ID)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, executeTranslationWithDeps(ctx, f.deps, job, epoch))
	done, err := f.deps.JobStore.GetJob(ctx, job.ID)
	require.NoError(t, err)
	return done
}

// The promotion files the approved pair under the block's chain and the place
// its content sits: the two keys the translate step reads a prior version by.
func TestPromotionFilesTheAnswerUnderTheBlocksChainAndPoint(t *testing.T) {
	f := newPriorFixture(t)
	f.approve(t, f.fingerprint(t))

	entries, err := f.tm.Entries(t.Context())
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, priorUnit, entries[0].Unit, "the unit is the block's chain key")
	assert.Equal(t, memory.NewPoint("acme", "web", priorCollection), entries[0].Point,
		"the point is the one the translate step asks from")

	stored, err := f.cs.GetBlocks(t.Context(), store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: priorItem})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.Equal(t, stored[0].Block.ChainKey(), entries[0].Unit,
		"one key on both sides: the stored block's chain key is the entry's unit")
}

// After the source changes, the run's translate request carries the pair a
// person approved for the block, so the model sees the edit rather than
// translating afresh.
func TestWorker_AnEditedSourceIsDraftedWithItsApprovedPair(t *testing.T) {
	f := newPriorFixture(t)
	f.approve(t, f.fingerprint(t))
	f.editSource(t)
	exchanges := recordExchanges(t)

	done := f.translate(t, "job-prior-1")
	require.Equal(t, 1, done.TotalBlocks, "the edited block is owed a translation")

	sent := exchanges()
	assert.Contains(t, sent, priorNewSource, "the edited source is translated")
	assert.Contains(t, sent, priorOldTarget, "the approved translation reaches the model")
	assert.Contains(t, sent, priorOldSource, "with the source it was approved for")
}

// A prior approved under a governing context that has since moved is never
// offered: it would pull the model toward wording the rules in force reject.
func TestWorker_APriorFromAnotherContextIsNotOffered(t *testing.T) {
	f := newPriorFixture(t)
	other := f.fingerprint(t) + "-superseded"
	f.approve(t, other)
	f.editSource(t)
	exchanges := recordExchanges(t)

	done := f.translate(t, "job-prior-2")
	require.Equal(t, 1, done.TotalBlocks)

	sent := exchanges()
	assert.Contains(t, sent, priorNewSource)
	assert.NotContains(t, sent, priorOldTarget, "an answer approved under other rules stays out of the prompt")
}

// The promotion records how the approved target was made and the file its
// block sat in, so the corpus keeps both after the block is gone.
func TestPromotionRecordsHowTheTargetWasMadeAndItsFile(t *testing.T) {
	f := newPriorFixture(t)
	b := derivedBlock(priorUnit, priorOldSource, priorOldTarget, srcRevision(priorOldSource))
	e, ok := b.TargetEdition("fr")
	require.True(t, ok)
	e.Origin = model.Origin{Kind: model.OriginAI, Engine: "demo"}
	b.SetTargetEdition(model.EditionKey{Locale: "fr"}, e)
	require.NoError(t, f.cs.StoreBlocksForItem(t.Context(), f.projectID, "main", priorItem, []*model.Block{b}))

	f.approve(t, f.fingerprint(t))

	entries, err := f.tm.Entries(t.Context())
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Len(t, entries[0].Origins, 1)
	assert.Equal(t, model.OriginAI, entries[0].Origins[0].TargetKind, "how the approved target was made")
	assert.Equal(t, priorItem, entries[0].Origins[0].ItemPath, "the file the block sat in")
}
