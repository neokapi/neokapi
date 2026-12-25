package jobs

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bmemory "github.com/neokapi/neokapi/bowrain/memory"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
	fwmemory "github.com/neokapi/neokapi/memory"
)

// A push's approval enters the content memory's history recorded by the
// pushing user. The review gate attributes an accepted verdict to that user,
// whatever decider the payload names.
func TestAPushRecordsThePusherOnTheDecisionHistory(t *testing.T) {
	deps := newTestWorkerDeps(t)
	deps.ReviewAuthority = pushAuthority{review: map[string]bool{"fr": true}}
	ctx := t.Context()
	tm, err := bmemory.NewPostgresStoreFromDB(pgtest.NewTestDB(t), storekeytest.Key(t, "ws-recorder"))
	require.NoError(t, err)
	deps.MemoryResolver = MemoryResolverFunc(func(string) (fwmemory.Store, error) { return tm, nil })

	projectID := "recorder-project"
	require.NoError(t, deps.ContentStore.CreateProject(ctx, &store.Project{
		ID: projectID, Name: "Recorder", DefaultSourceLanguage: "en",
	}))
	block := basisBlock("u1", "Hello", "Bonjour")
	require.NoError(t, deps.ContentStore.StoreBlocksForItem(ctx, projectID, "main", "en.json", []*model.Block{block}))

	approval, err := json.Marshal([]map[string]any{{
		"item": "en.json", "unit": "u1", "variant": "fr",
		"status": "established", "revision": frRevision("Bonjour"),
		"reviewState": "approved", "by": "ana", "at": "2026-12-20T10:00:00Z",
	}})
	require.NoError(t, err)
	declared := []*pb.SyncBlock{{Id: "u1", ItemName: "en.json", SourceText: "Hello", Translatable: true}}
	job := uploadPush(t, deps, "job-recorder", projectID, nil, with(
		declaring([]string{"**"}, treeOf(map[string][]*pb.SyncBlock{"en.json": declared})),
		map[string]any{
			"actor_id": "u-pusher", "actor_review": PushReviewReach{Review: true},
			"decisions": json.RawMessage(approval),
		}))
	require.NoError(t, ProcessSyncPushJobForTest(ctx, deps, job.ID))

	entries, err := tm.Entries(ctx)
	require.NoError(t, err)
	require.Len(t, entries, 1, "the approval promoted the pair")
	require.Len(t, entries[0].Decisions, 1)
	d := entries[0].Decisions[0]
	assert.Equal(t, "u-pusher", d.DecidedBy, "the gate names the authenticated pusher, not the payload's decider")
	assert.Equal(t, "u-pusher", d.RecordedBy, "the user whose push recorded it")
	assert.False(t, d.Imported)
}

// recorderFixture is a project holding one French translation, with a
// workspace content memory, for pushes of verdicts on it.
type recorderFixture struct {
	deps      *WorkerDeps
	tm        *bmemory.PostgresStore
	projectID string
	pushes    int
}

func newRecorderFixture(t *testing.T) *recorderFixture {
	t.Helper()
	deps := newTestWorkerDeps(t)
	deps.ReviewAuthority = pushAuthority{review: map[string]bool{"fr": true}}
	tm, err := bmemory.NewPostgresStoreFromDB(pgtest.NewTestDB(t), storekeytest.Key(t, "ws-recorder"))
	require.NoError(t, err)
	deps.MemoryResolver = MemoryResolverFunc(func(string) (fwmemory.Store, error) { return tm, nil })
	f := &recorderFixture{deps: deps, tm: tm, projectID: "recorder-project"}
	require.NoError(t, deps.ContentStore.CreateProject(t.Context(), &store.Project{
		ID: f.projectID, Name: "Recorder", DefaultSourceLanguage: "en",
	}))
	require.NoError(t, deps.ContentStore.StoreBlocksForItem(t.Context(), f.projectID, "main", "en.json",
		[]*model.Block{basisBlock("u1", "Hello", "Bonjour")}))
	return f
}

// push sends one approval of the French translation as pusher, with the
// decider, time, note and agent host the payload claims.
func (f *recorderFixture) push(t *testing.T, pusher, by, at, note, reason, host string) {
	t.Helper()
	f.send(t, sentVerdict{state: "approved", status: "established", pusher: pusher,
		by: by, at: at, note: note, reason: reason, host: host})
}

// sentVerdict is one verdict of the French translation as a push carries it,
// and the pusher who sends it.
type sentVerdict struct {
	state, status, pusher      string
	by, at, note, reason, host string
	fingerprint, assignee      string
	parked                     bool
	// noReview pushes without review permission.
	noReview bool
	// basis is the source revision the record names, if any.
	basis string
	// token pushes with an API token.
	token bool
}

func (f *recorderFixture) send(t *testing.T, v sentVerdict) {
	t.Helper()
	record := map[string]any{
		"item": "en.json", "unit": "u1", "variant": "fr",
		"status": v.status, "revision": frRevision("Bonjour"),
		"by": v.by, "at": v.at, "agent_host": v.host,
		"governingFingerprint": v.fingerprint, "parked": v.parked, "assignee": v.assignee,
	}
	if v.state != "" {
		record["reviewState"] = v.state
	}
	if v.note != "" {
		record["note"] = v.note
	}
	if v.reason != "" {
		record["reasons"] = []string{v.reason}
	}
	if v.basis != "" {
		record["basis"] = v.basis
	}
	approval, err := json.Marshal([]map[string]any{record})
	require.NoError(t, err)
	f.pushes++
	declared := []*pb.SyncBlock{{Id: "u1", ItemName: "en.json", SourceText: "Hello", Translatable: true}}
	job := uploadPush(t, f.deps, "job-recorder-"+string(rune('a'+f.pushes)), f.projectID, nil, with(
		declaring([]string{"**"}, treeOf(map[string][]*pb.SyncBlock{"en.json": declared})),
		map[string]any{
			"actor_id": v.pusher, "actor_review": PushReviewReach{Review: !v.noReview && !v.token, APIToken: v.token},
			"decisions": json.RawMessage(approval),
		}))
	require.NoError(t, ProcessSyncPushJobForTest(t.Context(), f.deps, job.ID))
}

func (f *recorderFixture) ledger(t *testing.T) venue.UnitDecision {
	t.Helper()
	all, err := f.deps.ContentStore.(*bstore.PostgresStore).ListUnitDecisions(t.Context(), f.projectID, "main")
	require.NoError(t, err)
	require.Len(t, all, 1)
	return all[0]
}

func (f *recorderFixture) history(t *testing.T) []fwmemory.Decision {
	t.Helper()
	entries, err := f.tm.Entries(t.Context())
	require.NoError(t, err)
	require.Len(t, entries, 1, "the approval promoted the pair")
	return entries[0].Decisions
}

// The history takes a decision's time from the venue, which stamped the
// verdict when the ledger recorded it, never from the time the payload
// claims.
func TestAPushRecordsTheVenuesTimeOnTheDecisionHistory(t *testing.T) {
	f := newRecorderFixture(t)
	f.push(t, "u-pusher", "ana", "2001-01-01T00:00:00Z", "looks right", "tone", "")

	held := f.ledger(t)
	require.NotEmpty(t, held.VerdictAt, "the venue stamped the verdict")
	stamped, err := time.Parse(time.RFC3339Nano, held.VerdictAt)
	require.NoError(t, err)
	got := f.history(t)
	require.Len(t, got, 1)
	assert.True(t, got[0].DecidedAt.Equal(fwmemory.DecisionTime(stamped)),
		"the history's time is the venue's stamp %s, not the payload's; got %s", held.VerdictAt, got[0].DecidedAt)
	entries, err := f.tm.Entries(t.Context())
	require.NoError(t, err)
	require.Len(t, entries[0].Origins, 1)
	ref, err := time.Parse(time.RFC3339Nano, entries[0].Origins[0].Reference)
	require.NoError(t, err, "the origin's reference is a time")
	assert.True(t, ref.Equal(stamped), "the origin's reference is the venue's stamp %s, not the payload's; got %s", held.VerdictAt, entries[0].Origins[0].Reference)
}

// A verdict the ledger already holds, pushed again by someone else with
// another decider, time, note, reasons, agent host and governing context, is
// not a second decision: the ledger keeps every field of its record, and the
// history keeps the one row the first push gave it. The parking and the
// assignee stay the ledger's against a pusher who may not review the language,
// and follow one who may.
func TestARepushedVerdictKeepsTheLedgersAttribution(t *testing.T) {
	f := newRecorderFixture(t)
	first := checkRepushKeepsTheLedger(t, f, "approved", "established")

	got := f.history(t)
	require.Len(t, got, 1, "a re-sent verdict adds no history")
	assert.Equal(t, "u-pusher", got[0].DecidedBy)
	assert.Equal(t, "u-pusher", got[0].RecordedBy)
	assert.Equal(t, first.Note, got[0].Note)
	assert.Equal(t, []string{"tone"}, got[0].Reasons)
}

// A rejection the ledger already holds, pushed again, keeps the ledger's
// record the same way.
func TestARepushedRejectionKeepsTheLedgersAttribution(t *testing.T) {
	f := newRecorderFixture(t)
	first := checkRepushKeepsTheLedger(t, f, "rejected", "translated")
	require.Equal(t, venue.ReviewStateRejected, first.ReviewState)
}

// checkRepushKeepsTheLedger records a verdict, sends it again three ways and
// checks what the ledger keeps each time. It returns the first record.
func checkRepushKeepsTheLedger(t *testing.T, f *recorderFixture, state, status string) venue.UnitDecision {
	t.Helper()
	f.send(t, sentVerdict{state: state, status: status, pusher: "u-pusher",
		by: "ana", at: "2026-12-20T10:00:00Z", note: "looks right", reason: "tone", host: "claude-code",
		fingerprint: "fp-first", assignee: "ana"})
	first := f.ledger(t)
	require.Equal(t, "fp-first", first.GoverningFingerprint)
	require.Equal(t, "ana", first.Assignee)
	require.False(t, first.Parked)

	kept := func(again venue.UnitDecision) {
		t.Helper()
		assert.Equal(t, first.DecidedBy, again.DecidedBy)
		assert.Equal(t, first.DecidedAt, again.DecidedAt)
		assert.Equal(t, first.Note, again.Note, "the note stays the one the decider wrote")
		assert.Equal(t, first.Reasons, again.Reasons)
		assert.Equal(t, first.AgentHost, again.AgentHost)
		assert.Equal(t, first.GoverningFingerprint, again.GoverningFingerprint, "the context it was judged under stays")
		assert.Equal(t, first.VerdictAt, again.VerdictAt)
	}
	changed := sentVerdict{state: state, status: status,
		by: "mallory", at: "2030-01-01T00:00:00Z", note: "rewritten note", reason: "meaning", host: "other-host",
		fingerprint: "fp-other", assignee: "mallory", parked: true}

	// Someone who may not review French.
	changed.pusher, changed.noReview = "u-other", true
	f.send(t, changed)
	again := f.ledger(t)
	kept(again)
	assert.False(t, again.Parked, "the parking is a reviewer's to change")
	assert.Equal(t, "ana", again.Assignee, "the assignee is a reviewer's to change")

	// A reviewer of French.
	changed.pusher, changed.noReview = "u-reviewer", false
	f.send(t, changed)
	again = f.ledger(t)
	kept(again)
	assert.True(t, again.Parked, "a reviewer parks it")
	assert.Equal(t, "mallory", again.Assignee, "a reviewer assigns it")
	return first
}

// A re-sent verdict on a ledger record the venue holds no verdict time for
// records no history either: with no stamp to name the decision by, a row for
// it would be a new decision at the time of the re-push.
func TestARepushedVerdictWithoutAVerdictTimeAddsNoHistory(t *testing.T) {
	f := newRecorderFixture(t)
	f.push(t, "u-pusher", "ana", "2026-12-20T10:00:00Z", "looks right", "tone", "")
	_, err := f.deps.ContentStore.(*bstore.PostgresStore).DB().ExecContext(t.Context(),
		`UPDATE unit_decisions SET verdict_at = NULL WHERE project_id = $1`, f.projectID)
	require.NoError(t, err)
	require.Empty(t, f.ledger(t).VerdictAt)

	f.push(t, "u-other", "ana", "2026-12-20T10:00:00Z", "looks right", "tone", "")

	assert.Len(t, f.history(t), 1, "a re-sent verdict adds no history")
}
