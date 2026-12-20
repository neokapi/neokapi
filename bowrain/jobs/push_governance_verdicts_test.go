package jobs

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
)

// staleAt is a record time later than every verdict the venue holds: a
// checkout that recorded its approval again keeps its own clock, so the
// record's time says nothing about which verdict is later.
const staleAt = "2026-12-03T10:00:00Z"

// heldRecord is the venue's record of "hello" at item.
func (p *movedProject) heldRecord(t *testing.T, item string) venue.UnitDecision {
	t.Helper()
	held, err := p.deps.ContentStore.(store.DecisionStore).ListUnitDecisions(t.Context(), movedPID, "main")
	require.NoError(t, err)
	for _, d := range held {
		if d.ItemName == item && d.Unit == "hello" && d.Variant == "fr" {
			return d
		}
	}
	t.Fatalf("no record of hello at %s", item)
	return venue.UnitDecision{}
}

// rejectHello records a reviewer's rejection of "Bonjour" at item, as the
// editor does.
func (p *movedProject) rejectHello(t *testing.T, item string) venue.UnitDecision {
	t.Helper()
	ctx := store.WithReviewer(t.Context(), "u-second")
	_, err := p.deps.ContentStore.(store.DecisionStore).UpsertUnitDecisions(ctx, movedPID, "main", []venue.UnitDecision{{
		ItemName: item, Unit: "hello", Variant: "fr", Status: string(model.TargetStatusTranslated),
		ReviewState: venue.ReviewStateRejected, Revision: frRevision("Bonjour"), Basis: srcRevision("Hello"),
		DecidedBy: "u-second", Updated: laterAt,
	}})
	require.NoError(t, err)
	rejected := p.heldRecord(t, item)
	require.Equal(t, venue.ReviewStateRejected, rejected.ReviewState)
	require.NotEmpty(t, rejected.VerdictAt)
	return rejected
}

// requireKeptRejection asserts that a push was refused for the venue's newer
// rejection, which it sent back, and that the rejection stands.
func (p *movedProject) requireKeptRejection(t *testing.T, report venue.PushGovernance, item string, rejected venue.UnitDecision) {
	t.Helper()
	requireOneRefusal(t, report, venue.VerdictApproval)
	assert.Equal(t, venue.RefusedNewerVerdict, report.Refusals[0].Reason)
	assert.Equal(t, 1, report.Refusals[0].Count)
	require.Len(t, report.Units, 1)
	assert.Equal(t, "hello", report.Units[0].Unit)
	require.NotNil(t, report.Units[0].Held)
	assert.Equal(t, venue.ReviewStateRejected, report.Units[0].Held.ReviewState)
	held := p.heldRecord(t, item)
	assert.Equal(t, venue.ReviewStateRejected, held.ReviewState)
	assert.Equal(t, rejected.VerdictAt, held.VerdictAt)
	assert.NotEqual(t, model.TargetStatusEstablished, p.status(t, item, "hello"))
}

// A checkout that pulled the approval of "Bonjour" pushes it again after a
// reviewer rejected that translation on the platform. The rejection is later,
// and stands, whatever time the checkout gives its own record and whether or
// not the pusher may review.
func TestAStaleCheckoutCannotReplaceANewerRejection(t *testing.T) {
	cases := map[string]struct {
		base   func(approved venue.UnitDecision) string // the verdict time the record names
		record bool
		basis  bool // the record and the block state the translation at translated, with no verdict
	}{
		"record from a producer that names no time": {base: func(venue.UnitDecision) string { return "" }, record: true},
		"record naming the approval it read":        {base: func(a venue.UnitDecision) string { return a.VerdictAt }, record: true},
		"block without a record":                    {},
		"record retired to its basis by a producer that names no time": {
			base: func(venue.UnitDecision) string { return "" }, record: true, basis: true,
		},
	}
	for name, tc := range cases {
		for _, mayReview := range []bool{true, false} {
			t.Run(name+", may review "+strconv.FormatBool(mayReview), func(t *testing.T) {
				p := newMovedProject(t)
				approved := p.heldRecord(t, beforeMov)
				require.NotEmpty(t, approved.VerdictAt)
				rejected := p.rejectHello(t, beforeMov)

				status := model.TargetStatusEstablished
				if tc.basis {
					status = model.TargetStatusTranslated
				}
				tp := treePush{actor: "u-stale", mayReview: mayReview, send: []string{beforeMov},
					files: map[string][]*model.Block{beforeMov: {hello("Bonjour", status), bye()}}}
				if tc.record {
					stale := helloRecord(beforeMov, "Bonjour", status, staleAt)
					stale.VerdictAt = tc.base(approved)
					tp.decisions = []venue.UnitDecision{stale}
				}
				report := p.push(t, tp)
				if tc.basis {
					requireOneRefusal(t, report, venue.VerdictDemotion)
					assert.Equal(t, venue.RefusedNewerVerdict, report.Refusals[0].Reason)
					assert.Equal(t, venue.ReviewStateRejected, p.heldRecord(t, beforeMov).ReviewState)
					assert.Equal(t, rejected.VerdictAt, p.heldRecord(t, beforeMov).VerdictAt)
					return
				}
				p.requireKeptRejection(t, report, beforeMov, rejected)
			})
		}
	}
}

// A record that names the venue's current verdict time is a decision made
// after the producer read the rejection, and replaces it.
func TestARecordNamingTheCurrentVerdictReplacesIt(t *testing.T) {
	p := newMovedProject(t)
	rejected := p.rejectHello(t, beforeMov)

	approval := helloRecord(beforeMov, "Bonjour", model.TargetStatusEstablished, staleAt)
	approval.VerdictAt = rejected.VerdictAt
	report := p.push(t, treePush{actor: "u-reviewer", mayReview: true, send: []string{beforeMov},
		files:     map[string][]*model.Block{beforeMov: {hello("Bonjour", model.TargetStatusEstablished), bye()}},
		decisions: []venue.UnitDecision{approval}})

	assert.Empty(t, report.Refusals)
	held := p.heldRecord(t, beforeMov)
	assert.Equal(t, venue.ReviewStateApproved, held.ReviewState)
	assert.Greater(t, held.VerdictAt, rejected.VerdictAt)
	assert.Equal(t, []venue.VerdictTime{{ItemName: beforeMov, Unit: "hello", Variant: "fr", VerdictAt: held.VerdictAt}},
		report.Verdicts, "the report says the time the producer names next")
	assert.Equal(t, model.TargetStatusEstablished, p.status(t, beforeMov, "hello"))
}

// A reviewer rejects a translation, a stale checkout pushes the old approval
// again, and then moves the file. The rejection moves with the file and
// stands at the new path.
func TestARejectionStandsWhenTheFileMovesAfterAStalePush(t *testing.T) {
	p := newMovedProject(t)
	rejected := p.rejectHello(t, beforeMov)

	stale := helloRecord(beforeMov, "Bonjour", model.TargetStatusEstablished, staleAt)
	p.requireKeptRejection(t, p.push(t, treePush{actor: "u-reviewer", mayReview: true, send: []string{beforeMov},
		files:     map[string][]*model.Block{beforeMov: {hello("Bonjour", model.TargetStatusEstablished), bye()}},
		decisions: []venue.UnitDecision{stale}}), beforeMov, rejected)

	moved := helloRecord(afterMov, "Bonjour", model.TargetStatusEstablished, staleAt)
	p.requireKeptRejection(t, p.push(t, treePush{actor: "u-reviewer", mayReview: true, send: []string{afterMov},
		files:     map[string][]*model.Block{afterMov: {hello("Bonjour", model.TargetStatusEstablished), bye()}},
		decisions: []venue.UnitDecision{moved}}), afterMov, rejected)
}

// A write that leaves the verdict as it is keeps the verdict's time: a note on
// a rejection does not make it a later verdict than an approval given after it.
func TestANoteKeepsTheVerdictTime(t *testing.T) {
	p := newMovedProject(t)
	rejected := p.rejectHello(t, beforeMov)

	noted := rejected
	noted.Note, noted.Updated = "see the style guide", staleAt
	_, err := p.deps.ContentStore.(store.DecisionStore).UpsertUnitDecisions(t.Context(), movedPID, "main", []venue.UnitDecision{noted})
	require.NoError(t, err)

	held := p.heldRecord(t, beforeMov)
	assert.Equal(t, "see the style guide", held.Note)
	assert.Equal(t, rejected.VerdictAt, held.VerdictAt)
}

// A file moved onto a path that holds only decisions takes the path's
// rejection of the same translation when the rejection was given after the
// mover's approval, even where a later note was written on the approval.
func TestAMoveTakesTheLaterVerdictNotTheLaterWrite(t *testing.T) {
	deps := newTestWorkerDeps(t)
	ctx := t.Context()
	projectID := "fold-verdicts"
	require.NoError(t, deps.ContentStore.CreateProject(ctx, &store.Project{ID: projectID, Name: "Fold"}))

	there := []*pb.SyncBlock{{Id: "t1", ItemName: "screens/Rule.json", SourceText: "Earlier wording", Translatable: true}}
	here := []*pb.SyncBlock{{Id: "h1", ItemName: "components/Rule.json", SourceText: "Digest rule", Translatable: true}}
	first := uploadPush(t, deps, "job-fv-1", projectID, append(append([]*pb.SyncBlock{}, there...), here...),
		declaring([]string{"**"}, treeOf(map[string][]*pb.SyncBlock{"screens/Rule.json": there, "components/Rule.json": here})))
	require.NoError(t, ProcessSyncPushJobForTest(ctx, deps, first.ID))

	ds := deps.ContentStore.(store.DecisionStore)
	decide := func(item, state, note string) {
		t.Helper()
		_, err := ds.UpsertUnitDecisions(ctx, projectID, "main", []venue.UnitDecision{{
			ItemName: item, Unit: "h1", Variant: "fr", Status: "reviewed", ReviewState: state, Revision: "r1", Note: note}})
		require.NoError(t, err)
	}
	decide("components/Rule.json", venue.ReviewStateApproved, "")
	decide("screens/Rule.json", venue.ReviewStateRejected, "")
	decide("components/Rule.json", venue.ReviewStateApproved, "checked against the style guide")

	second := uploadPush(t, deps, "job-fv-2", projectID, nil,
		declaring([]string{"**"}, treeOf(map[string][]*pb.SyncBlock{"components/Rule.json": here})))
	require.NoError(t, ProcessSyncPushJobForTest(ctx, deps, second.ID))
	moved := []*pb.SyncBlock{{Id: "h1", ItemName: "screens/Rule.json", SourceText: "Digest rule", Translatable: true}}
	third := uploadPush(t, deps, "job-fv-3", projectID, nil,
		declaring([]string{"**"}, treeOf(map[string][]*pb.SyncBlock{"screens/Rule.json": moved})))
	require.NoError(t, ProcessSyncPushJobForTest(ctx, deps, third.ID))

	all, err := ds.ListUnitDecisions(ctx, projectID, "main")
	require.NoError(t, err)
	got := map[string]string{}
	for _, d := range all {
		got[d.ItemName+"/"+d.Unit] = d.ReviewState
	}
	assert.Equal(t, venue.ReviewStateRejected, got["screens/Rule.json/h1"])
}

// A record as a pull returns it carries its verdict time in one form, UTC to
// the microsecond, and comes back through the wire unchanged. Pushed back with
// a new verdict, it is taken; so is the same instant written in another form.
func TestAPulledVerdictTimeRoundTrips(t *testing.T) {
	for name, rewrite := range map[string]func(string) string{
		"as pulled": func(at string) string { return at },
		"in another zone and with fewer digits": func(at string) string {
			parsed, err := time.Parse(time.RFC3339Nano, at)
			require.NoError(t, err)
			return parsed.In(time.FixedZone("", 2*3600)).Format(time.RFC3339Nano)
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newMovedProject(t)
			p.rejectHello(t, beforeMov)

			pulled, _, err := p.deps.ContentStore.(store.DecisionChangesReader).ListUnitDecisionsSince(t.Context(), movedPID, "main", 0)
			require.NoError(t, err)
			var held venue.UnitDecision
			for _, d := range pulled {
				if d.ItemName == beforeMov && d.Unit == "hello" {
					held = d
				}
			}
			require.Regexp(t, `^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{6}Z$`, held.VerdictAt)
			wire, err := json.Marshal(held)
			require.NoError(t, err)
			var back venue.UnitDecision
			require.NoError(t, json.Unmarshal(wire, &back))
			require.Equal(t, held.VerdictAt, back.VerdictAt)

			approval := helloRecord(beforeMov, "Bonjour", model.TargetStatusEstablished, staleAt)
			approval.VerdictAt = rewrite(back.VerdictAt)
			report := p.push(t, treePush{actor: "u-reviewer", mayReview: true, send: []string{beforeMov},
				files:     map[string][]*model.Block{beforeMov: {hello("Bonjour", model.TargetStatusEstablished), bye()}},
				decisions: []venue.UnitDecision{approval}})
			assert.Empty(t, report.Refusals)
			assert.Equal(t, venue.ReviewStateApproved, p.heldRecord(t, beforeMov).ReviewState)
		})
	}
}
