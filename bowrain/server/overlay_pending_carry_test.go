package server

import (
	"context"
	"sync"
	"testing"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pushNewFileToMain stores locales/new.json on main as main's push after
// the merge brings it: the file's blocks, each with the French translation
// content memory recycles for it, or with none when recycled is false. tr
// overrides a block's translation by its source text.
func pushNewFileToMain(t *testing.T, e *prImpactEnv, recycled bool, tr map[string]string) {
	t.Helper()
	block := func(src, tgt string) *model.Block {
		b := model.NewBlock(src, src)
		if !recycled {
			return b
		}
		if o, ok := tr[src]; ok {
			tgt = o
		}
		b.SetTargetText("fr", tgt)
		b.StampTargetProvenance("fr", model.TargetStatusTranslated, model.Origin{Kind: model.OriginMemory})
		return b
	}
	_, err := platstore.ReplaceItem(t.Context(), e.cs, "proj1", "main", &platstore.Item{
		Name: "locales/new.json", Format: "json", ItemType: "file", Properties: map[string]string{},
	}, []*model.Block{
		block("Hello there", "Bonjour"),
		block("See you", "A bientot"),
		block("Brand new words", "Des mots tout neufs"),
		block("Later on", "Plus tard"),
		block("Nobody said", "Personne ne l'a dit"),
		block("Someone else", "Quelqu'un d'autre"),
		block("Wrong register", "Yo, salut"),
		block("Claimed by a push", "Revendiqué"),
	}, nil)
	require.NoError(t, err)
}

// pendingCarries lists the project's pending carries.
func pendingCarries(t *testing.T, e *prImpactEnv) []platstore.PendingCarry {
	t.Helper()
	got, err := e.cs.PendingCarries(t.Context(), "proj1", 100)
	require.NoError(t, err)
	return got
}

// mergeNewFile reviews pr/7 as reviewedOverlay does, on a file main does
// not hold, and merges the pull request.
func mergeNewFile(t *testing.T, e *prImpactEnv) {
	t.Helper()
	reviewedOverlay(t, e)
	require.NoError(t, e.cs.DeleteItem(t.Context(), "proj1", "main", "locales/new.json"))
	e.deliverClosed(t, true, "main", 42)
	_, err := e.cs.GetStream(t.Context(), "proj1", "pr/7")
	require.Error(t, err, "the merged pull request's overlay is gone")
}

// mainSummarized delivers the event of main's convergence going quiet.
func mainSummarized(e *prImpactEnv) error {
	return e.s.handlePendingCarryEvent(platev.Event{
		Type: platev.EventConvergenceActivitySummarized, ProjectID: "proj1",
		Data: map[string]string{"stream": "main"},
	})
}

// A file new in the pull request is on main only after the merge. The
// decisions a member who may review made on its recycled translations are
// held at the merge and carried once main's push brings the file and
// content memory recycles the same translations, attributed to the member.
//
// It runs on the bare store and behind the event-emitting decorator the
// server holds in production, whose forwarding of each capability the carry
// reads (decision provenance, target authors) is what lets it work there.
func TestPendingCarry_NewFileDecisionReachesMainAfterItsPush(t *testing.T) {
	for _, decorated := range []bool{false, true} {
		name := "bare store"
		if decorated {
			name = "behind the event decorator"
		}
		t.Run(name, func(t *testing.T) { newFileDecisionReachesMain(t, decorated) })
	}
}

func newFileDecisionReachesMain(t *testing.T, decorated bool) {
	e := newPRImpactEnv(t, "")
	if decorated {
		bus := event.NewChannelEventBus()
		t.Cleanup(bus.Close)
		e.s.ContentStore = event.NewEventEmittingStore(e.s.ContentStore, bus)
	}
	mergeNewFile(t, e)

	assert.Empty(t, decisionsOnMain(t, e, "locales/new.json"), "main holds nothing to decide yet")
	held := pendingCarries(t, e)
	require.Len(t, held, 4, "the recycled translations a review action decided wait for main")
	for _, p := range held {
		assert.Equal(t, "pr/7", p.Overlay)
		assert.NotEmpty(t, p.ReviewedBy)
		assert.False(t, p.ReviewedAt.IsZero())
		assert.NotEmpty(t, p.SourceRevision)
	}

	pushNewFileToMain(t, e, true, nil)
	require.NoError(t, mainSummarized(e))

	onMain := decisionsOnMain(t, e, "locales/new.json")
	require.Len(t, onMain, 2, "the reviewing member's approval and rejection reach main; the others are refused")
	byState := map[string]venue.UnitDecision{}
	for _, d := range onMain {
		byState[d.ReviewState] = d
		assert.Equal(t, "reviewer@example.com", d.DecidedBy, "attributed to the member who reviewed in the overlay")
	}
	assert.Equal(t, "Matches the product's greeting", byState[venue.ReviewStateApproved].Note)
	assert.Equal(t, "Too casual for the product", byState[venue.ReviewStateRejected].Note)
	assert.Empty(t, pendingCarries(t, e), "every record main took or refused is deleted")
}

// Two passes at once, as the event and the sweep, or two servers, run them,
// carry each record once between them.
func TestPendingCarry_ConcurrentPassesCarryEachRecordOnce(t *testing.T) {
	e := newPRImpactEnv(t, "")
	mergeNewFile(t, e)
	pushNewFileToMain(t, e, true, nil)

	const passes = 4
	carried := make([]int, passes)
	dropped := make([]int, passes)
	var wg sync.WaitGroup
	for i := range passes {
		wg.Go(func() { carried[i], dropped[i], _ = e.s.carryPending(t.Context(), "proj1") })
	}
	wg.Wait()

	sum := func(xs []int) int {
		n := 0
		for _, x := range xs {
			n += x
		}
		return n
	}
	assert.Equal(t, 2, sum(carried), "the approval and the rejection are carried once")
	assert.Equal(t, 2, sum(dropped), "the two refused records are dropped once")
	assert.Len(t, decisionsOnMain(t, e, "locales/new.json"), 2)
	assert.Empty(t, pendingCarries(t, e))
}

// A pull request merges while the separation-of-duties policy cannot be read.
// No decision can be judged, so the reviewers' decisions are held and main keeps
// its translations as they are. A later pass takes each decision once, and takes
// none whose translation main has changed since.
func TestPendingCarry_AMergeKeepsTheDecisionsUntilThePolicyIsRead(t *testing.T) {
	for _, tc := range []struct {
		name string
		// changed is main's translation of the approved greeting when the
		// policy can be read again.
		changed string
		want    []string
	}{
		{name: "main holds the text that was reviewed", want: []string{venue.ReviewStateApproved, venue.ReviewStateRejected}},
		{name: "main holds another text", changed: "Salut", want: []string{venue.ReviewStateRejected}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPRImpactEnv(t, "")
			reviewedOverlay(t, e)
			policy := &policyUnread{AuthStore: e.s.AuthStore, unread: true}
			e.s.AuthStore = policy

			e.deliverClosed(t, true, "main", 42)
			_, err := e.cs.GetStream(t.Context(), "proj1", "pr/7")
			require.Error(t, err, "the merged pull request's overlay is gone")
			assert.Empty(t, decisionsOnMain(t, e, "locales/new.json"))
			held := map[string]string{}
			for _, p := range pendingCarries(t, e) {
				held[p.Note] = p.ReviewedBy
			}
			assert.Equal(t, "u-reviewer", held["Matches the product's greeting"])
			assert.Equal(t, "u-reviewer", held["Too casual for the product"])
			greeting := func() (string, model.TargetStatus) {
				b := mainBlock(t, e, "Hello there").Block
				return b.TargetText("fr"), targetStatusOf(t, b, "fr")
			}
			_, status := greeting()
			assert.Equal(t, model.TargetStatusTranslated, status, "main still asks for a review")

			carried, _, waiting := e.s.carryPending(t.Context(), "proj1")
			assert.Zero(t, carried, "the policy still cannot be read")
			assert.Positive(t, waiting)

			if tc.changed != "" {
				writeTarget(t, e.s, "proj1", mainBlock(t, e, "Hello there").Block.ID, "u-somebody", tc.changed, model.Origin{Kind: model.OriginHuman})
			}
			policy.unread = false
			carried, _, waiting = e.s.carryPending(t.Context(), "proj1")
			assert.Equal(t, len(tc.want), carried)
			assert.Zero(t, waiting)
			var states []string
			for _, d := range decisionsOnMain(t, e, "locales/new.json") {
				states = append(states, d.ReviewState)
			}
			assert.ElementsMatch(t, tc.want, states)
			if tc.changed != "" {
				text, status := greeting()
				assert.Equal(t, tc.changed, text)
				assert.NotEqual(t, model.TargetStatusEstablished, status, "nobody reviewed the new text")
			}

			carried, dropped, waiting := e.s.carryPending(t.Context(), "proj1")
			assert.Zero(t, carried+dropped+waiting, "each decision is judged once")
			assert.Empty(t, pendingCarries(t, e))
		})
	}
}

// Until main holds the overlay's source with a translation, the records
// wait, whatever the summary says.
func TestPendingCarry_WaitsForMainsTranslation(t *testing.T) {
	e := newPRImpactEnv(t, "")
	mergeNewFile(t, e)

	require.NoError(t, mainSummarized(e))
	assert.Len(t, pendingCarries(t, e), 4, "main does not hold the file yet")

	pushNewFileToMain(t, e, false, nil)
	carried, dropped, waiting := e.s.carryPending(t.Context(), "proj1")
	assert.Equal(t, 0, carried)
	assert.Equal(t, 0, dropped)
	assert.Equal(t, 4, waiting, "main holds the file with no translation yet")
	assert.Empty(t, decisionsOnMain(t, e, "locales/new.json"))

	// An event for another stream judges nothing.
	pushNewFileToMain(t, e, true, nil)
	require.NoError(t, e.s.handlePendingCarryEvent(platev.Event{
		Type: platev.EventConvergenceActivitySummarized, ProjectID: "proj1",
		Data: map[string]string{"stream": "pr/8"},
	}))
	assert.Len(t, pendingCarries(t, e), 4)
}

// A pending carry passes main's gate as a carry at the merge does: main
// holding another translation, a verdict main recorded after the review,
// and separation of duties on main's target each refuse it, and the record
// is deleted.
func TestPendingCarry_MainsGateStillRefuses(t *testing.T) {
	greetUnit := func(t *testing.T, e *prImpactEnv) string {
		for _, p := range pendingCarries(t, e) {
			if p.Note == "Matches the product's greeting" {
				return p.Unit
			}
		}
		require.Fail(t, "no pending carry for the greeting")
		return ""
	}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, e *prImpactEnv)
	}{
		{"main holds another translation", func(t *testing.T, e *prImpactEnv) {
			pushNewFileToMain(t, e, true, map[string]string{"Hello there": "Salut"})
		}},
		{"main decided the unit after the review", func(t *testing.T, e *prImpactEnv) {
			unit := greetUnit(t, e)
			pushNewFileToMain(t, e, true, nil)
			sb := mainBlock(t, e, "Hello there")
			newer := unitDecisionFor(sb, "fr", model.TargetStatusDraft, false, "reviewer@example.com", "", nil)
			newer.Note = "Main changed the greeting"
			require.Equal(t, unit, newer.Unit)
			_, err := e.cs.UpsertUnitDecisions(t.Context(), "proj1", "main", []venue.UnitDecision{newer})
			require.NoError(t, err)
		}},
		{"separation of duties on main", func(t *testing.T, e *prImpactEnv) {
			pushNewFileToMain(t, e, true, nil)
			require.NoError(t, e.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
			_, err := e.cs.DB().ExecContext(t.Context(),
				`INSERT INTO block_history (project_id, block_id, locale, change_type, text, author, stream)
				 VALUES ('proj1', $1, 'fr', 'target_modified', 'Bonjour', 'u-reviewer', 'main')`,
				mainBlock(t, e, "Hello there").Block.ID)
			require.NoError(t, err)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPRImpactEnv(t, "")
			mergeNewFile(t, e)
			unit := greetUnit(t, e)
			tc.setup(t, e)

			e.s.carryPending(t.Context(), "proj1")

			for _, d := range decisionsOnMain(t, e, "locales/new.json") {
				if d.Unit == unit {
					assert.NotEqual(t, "Matches the product's greeting", d.Note, "main does not take the greeting")
				}
			}
			for _, p := range pendingCarries(t, e) {
				assert.NotEqual(t, unit, p.Unit, "a refused record is deleted")
			}
		})
	}
}

// A pending carry main has not taken after platstore.PendingCarryExpiry is
// dropped by the sweep, and nothing reaches main for it.
func TestPendingCarry_ExpiredRecordIsDropped(t *testing.T) {
	e := newPRImpactEnv(t, "")
	mergeNewFile(t, e)
	require.Len(t, pendingCarries(t, e), 4)

	ctx := t.Context()
	_, err := e.cs.DB().ExecContext(ctx,
		`UPDATE overlay_pending_carries SET held_at = now() - make_interval(secs => $1)
		 WHERE project_id = 'proj1' AND note = 'Matches the product''s greeting'`,
		(platstore.PendingCarryExpiry + time.Hour).Seconds())
	require.NoError(t, err)

	e.s.sweepPendingCarries(ctx)

	held := pendingCarries(t, e)
	assert.Len(t, held, 3, "only the expired record is dropped")
	for _, p := range held {
		assert.NotEqual(t, "Matches the product's greeting", p.Note)
	}

	pushNewFileToMain(t, e, true, nil)
	e.s.carryPending(ctx, "proj1")
	for _, d := range decisionsOnMain(t, e, "locales/new.json") {
		assert.NotEqual(t, "Matches the product's greeting", d.Note, "an expired record carries nothing")
	}
}

// beforeBlocks runs a step once, before a pass reads main's blocks.
type beforeBlocks struct {
	*bstore.PostgresStore
	once sync.Once
	step func()
}

func (b *beforeBlocks) ItemBlocks(ctx context.Context, projectID, stream, item string, units []string) ([]*venue.StoredBlock, error) {
	b.once.Do(b.step)
	return b.PostgresStore.ItemBlocks(ctx, projectID, stream, item, units)
}

// A pass has claimed an approval when a push moves another file to its path,
// with a later rejection of the same translation. The rename drops the
// approval, and the pass does not record it: main takes the rejection.
func TestPendingCarry_ADecisionDroppedByARenameIsNotCarried(t *testing.T) {
	e := newPRImpactEnv(t, "")
	ctx := t.Context()
	mergeNewFile(t, e)

	var approval platstore.PendingCarry
	for _, p := range pendingCarries(t, e) {
		if p.ReviewState == venue.ReviewStateApproved && p.ReviewedBy == "u-reviewer" {
			approval = p
		}
	}
	require.NotEmpty(t, approval.Unit)
	rejection := approval
	rejection.ItemName, rejection.ReviewState, rejection.Status = "locales/old.json", venue.ReviewStateRejected, string(model.TargetStatusDraft)
	rejection.ReviewedAt = approval.ReviewedAt.Add(time.Second)

	pushNewFileToMain(t, e, true, nil)
	item, err := e.cs.GetItem(ctx, "proj1", "main", "locales/new.json")
	require.NoError(t, err)
	rename := func(to string) {
		require.NoError(t, e.cs.ApplyPush(ctx, func(tx platstore.PushApplier) error {
			return tx.RenameItem(ctx, "proj1", "main", item.ID, to)
		}))
	}
	rename("locales/old.json")
	// The move took the waiting decisions along. Put them back where the
	// pull request left them, beside the rejection that waits at this path.
	moved := pendingCarries(t, e)
	require.NoError(t, e.cs.SettlePendingCarries(ctx, moved))
	require.NoError(t, e.cs.HoldPendingCarries(ctx, []platstore.PendingCarry{approval, rejection}))

	e.s.ContentStore = &beforeBlocks{PostgresStore: e.cs, step: func() { rename("locales/new.json") }}
	e.s.carryPending(ctx, "proj1")
	assert.Empty(t, decisionsOnMain(t, e, "locales/new.json"), "the dropped approval is not recorded")

	e.s.carryPending(ctx, "proj1")
	onMain := decisionsOnMain(t, e, "locales/new.json")
	require.Len(t, onMain, 1)
	assert.Equal(t, venue.ReviewStateRejected, onMain[0].ReviewState)
}
