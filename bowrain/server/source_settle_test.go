package server

import (
	"context"
	"testing"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/bowrain/testutil/sqlitetest"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sourceFirstHarness wires a Server with a real SQLite ContentStore, a
// ConvergenceRunStore, and a TaskStore — enough to exercise the source-first
// settle phase, the gate, and the hold-on-source outcome without Postgres or a
// live job worker. Job infra is a non-nil no-op fake so the produce path's
// nil-guard passes; the gate holds before any job is created in the hold cases.
func sourceFirstHarness(t *testing.T) (*Server, *sqlitestore.SQLiteStore, *bstore.ConvergenceRunStore) {
	t.Helper()
	cs, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "sf.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })

	runStore := bstore.NewConvergenceRunStore(cs.DB())
	taskStore := bstore.NewTaskStore(cs.DB())
	s := &Server{
		ContentStore:        cs,
		ConvergenceRunStore: runStore,
		TaskStore:           taskStore,
		JobStore:            noopJobStore{},
		JobQueue:            noopQueue{},
	}
	s.convergence = newConvergenceOrchestrator(s)
	// A run counts its stream in the background. The count ends before the database closes.
	t.Cleanup(func() { s.convergence.Close(context.Background()) })
	return s, cs, runStore
}

// srcBlk describes one source block to seed.
type srcBlk struct {
	id, text string
	status   model.SourceStatus
}

// storeSourceItem writes all of an item's blocks in one call (an item store
// replaces the item's block set, so blocks that must coexist go together) and
// registers the item metadata so it counts in coverage/derivation.
func storeSourceItem(t *testing.T, cs *sqlitestore.SQLiteStore, projectID, item string, blks ...srcBlk) {
	t.Helper()
	require.NoError(t, cs.StoreItem(t.Context(), projectID, "main", &platstore.Item{
		ProjectID: projectID, Name: item, Format: "json",
	}))
	var blocks []*model.Block
	for _, sb := range blks {
		b := model.NewBlock(sb.id, sb.text)
		setSourceStatus(b, sb.status)
		blocks = append(blocks, b)
	}
	require.NoError(t, cs.StoreBlocksForItem(t.Context(), projectID, "main", item, blocks))
}

// setSourceStatus stamps the status of b's authoritative edition.
func setSourceStatus(b *model.Block, status model.SourceStatus) {
	b.SetEditionStatus(b.Authoritative(model.AuthorityPolicy{}), model.Status(status))
}

// storeSourceBlock upserts one translatable source block as its own item.
func storeSourceBlock(t *testing.T, cs *sqlitestore.SQLiteStore, projectID, item, id, text string, status model.SourceStatus) {
	t.Helper()
	storeSourceItem(t, cs, projectID, item, srcBlk{id, text, status})
}

func mkProject(t *testing.T, cs *sqlitestore.SQLiteStore, id string, props map[string]string) {
	t.Helper()
	require.NoError(t, cs.CreateProject(t.Context(), &platstore.Project{
		ID: id, Name: id, DefaultSourceLanguage: model.LocaleEnglish,
		TargetLanguages: []model.LocaleID{model.LocaleFrench},
		Properties:      props,
	}))
}

// TestSourceStatus_RoundTripsThroughStore proves the ContentStore persists a
// block's source status (folded into properties), the prerequisite for the gate.
func TestSourceStatus_RoundTripsThroughStore(t *testing.T) {
	_, cs, _ := sourceFirstHarness(t)
	mkProject(t, cs, "p", nil)
	storeSourceBlock(t, cs, "p", "a.json", "b1", "Hello", model.SourceStatusWritten)

	got, err := cs.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: "p", Stream: "main"})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, model.SourceStatusWritten, sourceStatusOf(got[0].Block))
	// The reserved key must not leak back as an ordinary property.
	_, leaked := got[0].Block.Properties[platstore.PropSourceStatus]
	assert.False(t, leaked, "the folded status key must be stripped on read")
}

// TestSettleSource_StampsAndCounts: clean source is stamped `written` and
// clears the default gate; empty/whitespace source stays unstamped and is
// held. The blocked-on-source count reflects only the held block.
func TestSettleSource_StampsAndCounts(t *testing.T) {
	s, cs, _ := sourceFirstHarness(t)
	mkProject(t, cs, "p", nil) // no translate_after → default `written`
	storeSourceItem(t, cs, "p", "a.json",
		srcBlk{"clean", "A well-formed sentence.", model.SourceStatusNew},
		srcBlk{"empty", "   ", model.SourceStatusNew})

	res, err := s.convergence.settleSource(t.Context(), "p", "main")
	require.NoError(t, err)
	assert.Equal(t, model.TranslateAfterWritten, res.Level)
	assert.Equal(t, 2, res.Total)
	assert.Equal(t, 1, res.BlockedOnSource, "only the empty block is held")

	byID := settledStatusByID(t, cs, "p")
	assert.Equal(t, model.SourceStatusWritten, byID["clean"], "clean source is stamped written")
	// Empty source cannot be promoted; it stays at the New baseline, below the
	// gate — held either way.
	assert.False(t, model.TranslateAfterWritten.Admits(byID["empty"], false), "empty source stays below the gate")
}

// TestSettleSource_TranslateAfterNone_NoOp: the opt-out never settles or holds.
func TestSettleSource_TranslateAfterNone_NoOp(t *testing.T) {
	s, cs, _ := sourceFirstHarness(t)
	mkProject(t, cs, "p", map[string]string{"translate_after": "none"})
	storeSourceBlock(t, cs, "p", "a.json", "empty", "   ", model.SourceStatusNew)

	res, err := s.convergence.settleSource(t.Context(), "p", "main")
	require.NoError(t, err)
	assert.Equal(t, model.TranslateAfterNone, res.Level)
	assert.Equal(t, 0, res.BlockedOnSource)
	assert.Equal(t, 0, res.Total, "gate none skips settlement entirely")
}

// TestGateItemsBySource covers the fan-out decision at each gate level.
func TestGateItemsBySource(t *testing.T) {
	s, cs, _ := sourceFirstHarness(t)
	mkProject(t, cs, "p", nil) // default written
	// A run settled item "ready", and item "held" arrived after it.
	storeSourceBlock(t, cs, "p", "ready.json", "r1", "ok", model.SourceStatusNew)
	_, err := s.convergence.settleSource(t.Context(), "p", "main")
	require.NoError(t, err)
	storeSourceBlock(t, cs, "p", "held.json", "h1", "nope", model.SourceStatusNew)

	prod, blocked, err := s.convergence.gateItemsBySource(t.Context(), "p", "main", []string{"ready.json", "held.json"})
	require.NoError(t, err)
	assert.Equal(t, []string{"ready.json"}, prod, "only the ready item is producible")
	assert.Equal(t, []string{"held.json"}, blocked, "the held item is named")
}

// TestGateItemsBySource_None: opt-out makes every item producible.
func TestGateItemsBySource_None(t *testing.T) {
	s, cs, _ := sourceFirstHarness(t)
	mkProject(t, cs, "p", map[string]string{"translate_after": "none"})
	storeSourceBlock(t, cs, "p", "held.json", "h1", "nope", model.SourceStatusWritten)

	prod, blocked, err := s.convergence.gateItemsBySource(t.Context(), "p", "main", []string{"held.json"})
	require.NoError(t, err)
	assert.Equal(t, []string{"held.json"}, prod)
	assert.Empty(t, blocked)
}

// A pass that works every item of the stream holds those that wait for their
// source. A source-only item waits for nothing.
func TestProduce_HoldsNoSourceOnlyItem(t *testing.T) {
	s, cs, runStore := sourceFirstHarness(t)
	mkProject(t, cs, "p", nil)
	require.NoError(t, cs.CreateCollection(t.Context(), &platstore.Collection{ID: "notes", ProjectID: "p", Name: "notes", Kind: platstore.CollectionUploaded,
		ConnectorConfig: map[string]string{platstore.CollectionConfigSourceOnly: "true"}}))
	storeSourceBlock(t, cs, "p", "app.json", "a1", " ", model.SourceStatusNew)
	storeSourceBlock(t, cs, "p", "notes.json", "n1", " ", model.SourceStatusNew)
	require.NoError(t, cs.StoreItem(t.Context(), "p", "main", &platstore.Item{ProjectID: "p", Name: "notes.json", Format: "json", CollectionID: "notes"}))

	_, err := s.convergence.produceFunc("p", "main", "")(t.Context(), "fr", 1, convergence.NewEmitter(nil))
	require.ErrorIs(t, err, errStallSourceNotReady)
	held, err := runStore.HeldWork(t.Context(), "p", "main")
	require.NoError(t, err)
	assert.Equal(t, map[string][][2]string{convergence.StallSourceNotReady: {{"app.json", "fr"}}}, held)
}

// TestReGateOnSourceChange: a settled, approved block whose source content
// changes is reset below the gate on the next settle — re-gating ONLY that
// block, not its unchanged sibling (epic 019 acceptance #6).
func TestReGateOnSourceChange(t *testing.T) {
	s, cs, _ := sourceFirstHarness(t)
	mkProject(t, cs, "p", nil)
	storeSourceItem(t, cs, "p", "a.json",
		srcBlk{"keep", "Stable, well-formed source.", model.SourceStatusNew},
		srcBlk{"edit", "Original text.", model.SourceStatusNew})

	// First settle: both clean → written, both admitted.
	res1, err := s.convergence.settleSource(t.Context(), "p", "main")
	require.NoError(t, err)
	assert.Equal(t, 0, res1.BlockedOnSource)

	// Approve both (a person's approval) so we can prove the reset drops it.
	approveBlocks(t, cs, "p")

	// Edit ONE block's source in place — keeping its stored properties (the
	// settled-hash stamp) — so the content-hash change is what re-gates it, not a
	// wiped status. The sibling is untouched.
	editStoredBlockSource(t, cs, "p", "edit", "Rewritten, different text.")

	// Second settle: the edited block resets (its approval is stale) and is
	// re-settled to `written`; the untouched block keeps its approval.
	res2, err := s.convergence.settleSource(t.Context(), "p", "main")
	require.NoError(t, err)

	byID := settledStatusByID(t, cs, "p")
	assert.Equal(t, model.SourceStatusEstablished, byID["keep"], "the untouched block keeps its approval")
	assert.Equal(t, model.SourceStatusWritten, byID["edit"], "the changed block re-gates to written (approval dropped)")
	_ = res2
}

// The estimate holds the source texts the run it describes will hold. Before a
// run has read them, new texts and an approved text that somebody changed since
// are judged as that run judges them, so an uploaded file shows as work to
// draft and not as source to settle. Estimating writes nothing.
func TestEstimateHoldsTheSourceARunWillHold(t *testing.T) {
	for level, want := range map[model.TranslateAfterLevel]struct{ ready, held int }{
		model.TranslateAfterWritten:     {ready: 4, held: 1},
		model.TranslateAfterEstablished: {ready: 1, held: 4},
	} {
		t.Run(string(level), func(t *testing.T) {
			s, cs, _ := sourceFirstHarness(t)
			mkProject(t, cs, "p", map[string]string{platstore.TranslateAfterProperty: string(level)})
			storeSourceItem(t, cs, "p", "approved.json",
				srcBlk{"keep", "Stable, well-formed source.", model.SourceStatusNew},
				srcBlk{"edit", "Original text.", model.SourceStatusNew})
			_, err := s.convergence.settleSource(t.Context(), "p", "main")
			require.NoError(t, err)
			approveBlocks(t, cs, "p")
			editStoredBlockSource(t, cs, "p", "edit", "Rewritten, different text.")
			storeSourceItem(t, cs, "p", "uploaded.json",
				srcBlk{"one", "A new sentence.", model.SourceStatusNew},
				srcBlk{"two", "Another new sentence.", model.SourceStatusNew},
				srcBlk{"empty", "   ", model.SourceStatusNew})

			before := settledStatusByID(t, cs, "p")
			proj, err := cs.GetProject(t.Context(), "p")
			require.NoError(t, err)
			est, err := jobs.EstimateConvergence(t.Context(), cs, nil, nil, s.sourceRules(proj), proj, "main")
			require.NoError(t, err)
			assert.Equal(t, jobs.SourceReadiness{Gate: level, Total: 5, Ready: want.ready, Held: want.held}, est.Source)
			assert.Equal(t, want.ready, est.Totals.Pending, "every text that is ready owes its one language a draft")
			assert.Equal(t, before, settledStatusByID(t, cs, "p"), "the estimate writes nothing")

			res, err := s.convergence.settleSource(t.Context(), "p", "main")
			require.NoError(t, err)
			assert.Equal(t, res.Total, est.Source.Total)
			assert.Equal(t, res.BlockedOnSource, est.Source.Held, "the run holds what the estimate said")
		})
	}
}

// settledStatusByID reads back the project's blocks and maps SourceID → the
// settled SourceStatus. Item stores remap the caller's block ID to an internal
// id, so tests address a block by the SourceID they seeded it with.
func settledStatusByID(t *testing.T, cs *sqlitestore.SQLiteStore, projectID string) map[string]model.SourceStatus {
	t.Helper()
	got, err := cs.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: projectID, Stream: "main"})
	require.NoError(t, err)
	out := map[string]model.SourceStatus{}
	for _, sb := range got {
		key := sb.SourceID
		if key == "" {
			key = sb.Block.ID
		}
		out[key] = sourceStatusOf(sb.Block)
	}
	return out
}

// approveBlocks stamps every stored block established and persists it
// (preserving its stored properties, incl. the settled-hash) — a stand-in for a
// person approving the source.
func approveBlocks(t *testing.T, cs *sqlitestore.SQLiteStore, projectID string) {
	t.Helper()
	got, err := cs.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: projectID, Stream: "main"})
	require.NoError(t, err)
	var blocks []*model.Block
	for _, sb := range got {
		setSourceStatus(sb.Block, model.SourceStatusEstablished)
		blocks = append(blocks, sb.Block)
	}
	require.NoError(t, cs.StoreBlocks(t.Context(), projectID, "main", blocks))
}

// editStoredBlockSource rewrites the source text of the block seeded with the
// given SourceID, keeping its other stored fields (properties, status) so the
// change is a content-hash change — the input to the re-gate check.
func editStoredBlockSource(t *testing.T, cs *sqlitestore.SQLiteStore, projectID, sourceID, newText string) {
	t.Helper()
	got, err := cs.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: projectID, Stream: "main"})
	require.NoError(t, err)
	for _, sb := range got {
		if sb.SourceID == sourceID || sb.Block.ID == sourceID {
			sb.Block.SetSourceText(newText)
			require.NoError(t, cs.StoreBlocks(t.Context(), projectID, "main", []*model.Block{sb.Block}))
			return
		}
	}
	t.Fatalf("block %q not found", sourceID)
}

// TestDrive_HoldsOnSource: a run over an entirely un-ready source HOLDS with
// stall_reason=source_not_ready, creates a source-review task, and creates NO
// translation jobs (the produce path returns the source-not-ready sentinel
// before any job is spawned). Exercises the real settle + gate + produce path.
func TestDrive_HoldsOnSource(t *testing.T) {
	s, cs, runStore := sourceFirstHarness(t)
	// Gate at `established` (a person's approval); review fan-out is on by
	// default, so the reused create_source_review automation fires. A clean,
	// non-empty source settles to `written`, which is below `established`, so
	// the whole locale is held on source.
	mkProject(t, cs, "p", map[string]string{"translate_after": "established"})
	storeSourceBlock(t, cs, "p", "a.json", "b1", "A well-formed sentence.", model.SourceStatusNew)
	translated := model.NewBlock("b2", "Another sentence.")
	translated.SetTargetText(model.LocaleFrench, "Une autre phrase.")
	require.NoError(t, cs.StoreBlocksForItem(t.Context(), "p", "main", "b.json", []*model.Block{translated}))
	// The source review tasks follow work.held, which the stream's activity
	// summary publishes.
	bus := event.NewChannelEventBus()
	t.Cleanup(bus.Close)
	s.EventBus = bus
	s.subscribeConvergenceConsumers()

	run := &bstore.ConvergenceRun{ProjectID: "p", Trigger: "push", State: bstore.ConvergenceRunRunning}
	require.NoError(t, runStore.CreateRun(t.Context(), run))

	s.convergence.driveWith(t.Context(), run, convergence.LoopFuncs{
		Derive:  s.convergence.deriveFunc("p", "main", nil),
		Produce: s.convergence.produceFunc("p", "main", run.ID),
	})

	got, err := runStore.GetRun(t.Context(), run.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.ConvergenceRunParked, got.State)
	assert.Equal(t, convergence.StallSourceNotReady, got.StallReason)
	assert.Equal(t, 2, got.BlockedOnSource)
	assert.Equal(t, []convergence.LocaleStanding{
		{Locale: "fr", State: convergence.LocaleParked, Units: 2, Produced: 1, ViaDraft: 1},
	}, got.Standing, "the run says what French has already")

	// Once the stream is quiet, a source-review task is created for the held
	// source. Count directly (the TaskStore.List readback scans timestamps in
	// a driver-specific way); the row's existence is what matters.
	summarizeNow(s)
	require.Eventually(t, func() bool {
		var sourceReview int
		require.NoError(t, cs.DB().QueryRowContext(t.Context(),
			`SELECT COUNT(*) FROM tasks WHERE project_id=$1 AND type=$2`,
			"p", string(bstore.TaskSourceReview)).Scan(&sourceReview))
		return sourceReview >= 1
	}, 10*time.Second, 20*time.Millisecond, "a source-review task must be created on hold")
}

// TestParkedStallReason_NeverSourceNotReady locks the finding-#1 fix: an
// ordinary park (pending remainder after a partial run) is labeled no_progress
// or checks_failing — NEVER source_not_ready. Only a PURE hold routes through
// the typed errStallSourceNotReady, so a partial run that translated ready items
// still reaches the translation review queue.
func TestParkedStallReason_NeverSourceNotReady(t *testing.T) {
	assert.Equal(t, convergence.StallNoProgress,
		parkedStallReason(convergence.PassState{Pending: []string{"fr"}}))
	assert.Equal(t, convergence.StallChecksFailing,
		parkedStallReason(convergence.PassState{Pending: []string{"fr"}, FailingChecks: 1}))
}

// noopJobStore satisfies jobs.JobStore for tests that never reach the job path
// (translate_after holds first). Only the embedded nil interface is present;
// calling any method would panic, which is the point — the hold path must not.
type noopJobStore struct{ jobs.JobStore }

// CountActivePushApplies reports no push in flight, which is what a run over a
// project nothing is pushing to reads.
func (noopJobStore) CountActivePushApplies(context.Context, string, string) (int, error) {
	return 0, nil
}

// noopQueue satisfies jobs.Queue with the same never-called contract.
type noopQueue struct{ jobs.Queue }

// Ensure the fakes are used (compile-time), and silence unused in some builds.
var _ = context.Background
