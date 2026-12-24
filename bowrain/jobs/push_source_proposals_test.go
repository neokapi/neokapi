package jobs

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A source approval the venue does not accept from the pusher becomes a
// proposal for a reviewer. These tests push through the worker on PostgreSQL
// and read the proposals and the push reports afterwards.

// proposalStore is the store the worker files proposals in.
func proposalStore(t *testing.T, deps *WorkerDeps) *bstore.SourceProposalStore {
	t.Helper()
	pg, ok := deps.ContentStore.(*bstore.PostgresStore)
	require.True(t, ok)
	return bstore.NewSourceProposalStore(pg.SQLDB())
}

// openApprovals lists the open proposed approvals of a project's source.
func openApprovals(t *testing.T, deps *WorkerDeps, projectID string) []bstore.ProposedSourceChange {
	t.Helper()
	all, err := proposalStore(t, deps).ListOpen(t.Context(), projectID)
	require.NoError(t, err)
	var out []bstore.ProposedSourceChange
	for _, p := range all {
		if p.Kind == bstore.SourceProposalApprove {
			out = append(out, p)
		}
	}
	return out
}

func publishedOf(bus *recordingBus, typ platev.EventType) []platev.Event {
	var out []platev.Event
	for _, ev := range bus.published() {
		if ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

func TestPushedSourceApproval_FilesOneProposal(t *testing.T) {
	const item = "en.json"
	approved := func(pid, actor string) governedPush {
		return governedPush{projectID: pid, actor: actor, item: item,
			blocks: []*model.Block{sourceBlock("greeting", "Hello", true)}}
	}
	revision := venue.SourceRevision(sourceBlock("greeting", "Hello", false), sourceLang)

	t.Run("a person's refused approval files one, and a repeated push refreshes it", func(t *testing.T) {
		deps, pid := sourceProject(t, pushAuthority{review: map[string]bool{}})
		bus := &recordingBus{}
		deps.EventBus = bus
		require.NoError(t, approved(pid, "u-writer").run(t, deps, "job-first"))

		proposals := openApprovals(t, deps, pid)
		require.Len(t, proposals, 1)
		first := proposals[0]
		assert.Equal(t, item, first.ItemName)
		assert.Equal(t, "greeting", first.Unit)
		assert.Equal(t, revision, first.SourceRevision)
		assert.Equal(t, "u-writer", first.FinderUser)
		assert.Equal(t, "job-first", first.PushJobID)
		assert.Equal(t, "Hello", first.OriginalSource)
		assert.NotEmpty(t, first.BlockID, "the proposal names the row the unit landed in")

		events := publishedOf(bus, platev.EventSourceApprovalProposed)
		require.Len(t, events, 1)
		assert.Equal(t, "u-writer", events[0].Actor)
		assert.Equal(t, "true", events[0].Data["new"])
		assert.Equal(t, "job-first", events[0].Data["push_job_id"])
		db := deps.ContentStore.(*bstore.PostgresStore).SQLDB()
		var intents int
		require.NoError(t, db.QueryRowContext(t.Context(),
			`SELECT COUNT(*) FROM audit_outbox WHERE event_id = $1`, events[0].ID).Scan(&intents))
		assert.Equal(t, 1, intents, "the proposal's audit intent committed with the push, under the id the bus carried")

		// The push's own record names the correlation id its change log rows carry.
		completed := publishedOf(bus, platev.EventPushCompleted)
		require.Len(t, completed, 1)
		assert.Equal(t, "1", completed[0].Data["source_proposed"],
			"the push's feed entry counts the approval it sent for review")
		var logged int
		require.NoError(t, db.QueryRowContext(t.Context(),
			`SELECT COUNT(*) FROM change_log WHERE project_id = $1 AND correlation_id = $2`,
			pid, completed[0].Data["correlation_id"]).Scan(&logged))
		assert.Positive(t, logged)

		require.NoError(t, approved(pid, "u-writer").run(t, deps, "job-again"))
		proposals = openApprovals(t, deps, pid)
		require.Len(t, proposals, 1, "the same approval files no second proposal")
		assert.Equal(t, first.ID, proposals[0].ID)
		assert.Equal(t, "job-again", proposals[0].PushJobID, "the proposal names the push that carried it last")
		assert.Equal(t, []venue.ProposedApprovals{{Locale: sourceLang, Count: 1}},
			jobGovernance(t, deps, "push-job-again").Proposed)
		events = publishedOf(bus, platev.EventSourceApprovalProposed)
		require.Len(t, events, 2)
		assert.Equal(t, "false", events[1].Data["new"], "a refreshed proposal opens no second task")

		// The repeated push stored no block, so it starts no work on content,
		// and its feed record carries the approval it sent for review.
		assert.Len(t, publishedOf(bus, platev.EventPushCompleted), 1,
			"a push that stored nothing publishes no push.completed")
		sent := publishedOf(bus, platev.EventPushSentForReview)
		require.Len(t, sent, 1)
		assert.Equal(t, "1", sent[0].Data["source_proposed"])
		assert.Equal(t, "u-writer", sent[0].Actor)
		assert.Equal(t, "main", sent[0].Data["stream"])
		assert.NotEmpty(t, sent[0].Data["push_id"])
	})

	t.Run("a push that stores nothing and proposes nothing files no record", func(t *testing.T) {
		deps, pid := sourceProject(t, pushAuthority{review: map[string]bool{}})
		bus := &recordingBus{}
		deps.EventBus = bus
		plain := governedPush{projectID: pid, actor: "u-writer", item: item,
			blocks: []*model.Block{sourceBlock("greeting", "Hello", false)}}
		require.NoError(t, plain.run(t, deps, "job-store"))
		require.Len(t, publishedOf(bus, platev.EventPushCompleted), 1)

		require.NoError(t, plain.run(t, deps, "job-unchanged"))
		assert.Len(t, publishedOf(bus, platev.EventPushCompleted), 1)
		assert.Empty(t, publishedOf(bus, platev.EventPushSentForReview))
	})

	t.Run("an API token's push files none", func(t *testing.T) {
		deps, pid := sourceProject(t, pushAuthority{review: map[string]bool{sourceLang: true}})
		push := approved(pid, "u-member")
		push.reach = &PushReviewReach{Review: true, APIToken: true}
		require.NoError(t, push.run(t, deps, "job-token"))

		assert.Empty(t, openApprovals(t, deps, pid))
		report := jobGovernance(t, deps, "push-job-token")
		assert.Empty(t, report.Proposed)
		require.Len(t, report.Refusals, 1)
		assert.Equal(t, venue.RefusedTokenApproval, report.Refusals[0].Reason)
	})
}

// A reviewer declined a proposed approval. The next push of the same approval
// files no proposal and names the unit, so the checkout drops its record. An
// approval of other wording is a new approval.
func TestPushedSourceApproval_ADeclinedApprovalIsNamed(t *testing.T) {
	const item = "en.json"
	deps, pid := sourceProject(t, pushAuthority{review: map[string]bool{}})
	push := func(text string) governedPush {
		return governedPush{projectID: pid, actor: "u-writer", item: item,
			blocks: []*model.Block{sourceBlock("greeting", text, true)}}
	}
	require.NoError(t, push("Hello").run(t, deps, "job-propose"))
	proposals := openApprovals(t, deps, pid)
	require.Len(t, proposals, 1)
	resolved, err := proposalStore(t, deps).Resolve(t.Context(), proposals[0].ID, bstore.SourceProposalRejected, "u-reviewer", "")
	require.NoError(t, err)
	require.True(t, resolved)

	require.NoError(t, push("Hello").run(t, deps, "job-repush"))
	assert.Empty(t, openApprovals(t, deps, pid), "a declined approval is not proposed again")
	report := jobGovernance(t, deps, "push-job-repush")
	assert.Empty(t, report.Proposed)
	assert.Equal(t, []venue.DecisionRefusal{{
		Locale: sourceLang, Kind: venue.VerdictApproval, Reason: venue.RefusedSourceApprovalDeclined, Count: 1,
	}}, report.Refusals)
	assert.Equal(t, []venue.RefusedUnit{{
		ItemName: item, Unit: "greeting", Variant: sourceLang, Reason: venue.RefusedSourceApprovalDeclined,
	}}, report.Units, "the unit is named, so the checkout retires its approval record")
	assert.Equal(t, model.SourceStatusNew, storedSourceStatus(t, deps, pid))

	require.NoError(t, push("Hello there").run(t, deps, "job-reworded"))
	assert.Len(t, openApprovals(t, deps, pid), 1, "an approval of new wording is proposed")
}

// An approval blesses one revision of the source. A push that writes another
// revision lapses the open proposal, and the lapse is recorded.
func TestPushedSourceApproval_ANewSourceRevisionLapsesTheProposal(t *testing.T) {
	const item = "en.json"
	deps, pid := sourceProject(t, pushAuthority{review: map[string]bool{}})
	bus := &recordingBus{}
	deps.EventBus = bus
	require.NoError(t, governedPush{projectID: pid, actor: "u-writer", item: item,
		blocks: []*model.Block{sourceBlock("greeting", "Hello", true)}}.run(t, deps, "job-propose"))
	proposals := openApprovals(t, deps, pid)
	require.Len(t, proposals, 1)

	require.NoError(t, governedPush{projectID: pid, actor: "u-colleague", item: item,
		blocks: []*model.Block{sourceBlock("greeting", "Hello there", false)}}.run(t, deps, "job-reword"))

	assert.Empty(t, openApprovals(t, deps, pid))
	lapsed, err := proposalStore(t, deps).Get(t.Context(), proposals[0].ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.SourceProposalLapsed, lapsed.Status)
	events := publishedOf(bus, platev.EventSourceApprovalLapsed)
	require.Len(t, events, 1)
	assert.Equal(t, proposals[0].ID, events[0].Data["proposal_id"])
	assert.Equal(t, "u-colleague", events[0].Actor, "the lapse is the writer's")
}

// A push from a checkout that brings a proposed wording settles the proposal as
// the pusher's.
func TestPushedSource_SettlesTheProposalOfItsWording(t *testing.T) {
	const item = "en.json"
	deps, pid := sourceProject(t, pushAuthority{review: map[string]bool{}})
	bus := &recordingBus{}
	deps.EventBus = bus
	require.NoError(t, governedPush{projectID: pid, actor: "u-writer", item: item,
		blocks: []*model.Block{sourceBlock("greeting", "Hello", false)}}.run(t, deps, "job-first"))
	rows, err := deps.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: pid, Stream: "main", ItemName: item})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	p := &bstore.ProposedSourceChange{ProjectID: pid, ItemName: item, BlockID: rows[0].Block.ID,
		OriginalSource: "Hello", ProposedSource: "Hello there", FinderUser: "u-reviewer"}
	require.NoError(t, proposalStore(t, deps).Create(t.Context(), p))

	require.NoError(t, governedPush{projectID: pid, actor: "u-colleague", item: item,
		blocks: []*model.Block{sourceBlock("greeting", "Hello there", false)}}.run(t, deps, "job-reword"))

	settled, err := proposalStore(t, deps).Get(t.Context(), p.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.SourceProposalSettled, settled.Status)
	assert.Equal(t, "u-colleague", settled.DecidedBy)
	events := publishedOf(bus, platev.EventSourceProposalSettled)
	require.Len(t, events, 1)
	assert.Equal(t, "u-colleague", events[0].Actor)
	assert.Equal(t, p.ID, events[0].Data["proposal_id"])
}

// A push that sends many source approvals for review announces them in
// batches, and a push that lapses them does the same: one event per
// platev.SourceApprovalBatch proposals, together naming every proposal, with
// one audit intent per event rather than one per unit.
func TestPushedSourceApproval_ManyProposalsAnnounceInBatches(t *testing.T) {
	const item = "en.json"
	const units = 2*platev.SourceApprovalBatch + 50
	deps, pid := sourceProject(t, pushAuthority{review: map[string]bool{}})
	bus := &recordingBus{}
	deps.EventBus = bus
	blocks := func(text string, approved bool) []*model.Block {
		out := make([]*model.Block, 0, units)
		for i := range units {
			out = append(out, sourceBlock(fmt.Sprintf("unit-%04d", i), text+" "+strconv.Itoa(i), approved))
		}
		return out
	}
	require.NoError(t, governedPush{projectID: pid, actor: "u-writer", item: item,
		blocks: blocks("Hello", true)}.run(t, deps, "job-many"))

	proposals := openApprovals(t, deps, pid)
	require.Len(t, proposals, units)
	want := map[string]bstore.ProposedSourceChange{}
	for _, p := range proposals {
		want[p.ID] = p
	}

	db := deps.ContentStore.(*bstore.PostgresStore).SQLDB()
	named := func(events []platev.Event) map[string]platev.SourceApprovalRef {
		t.Helper()
		got := map[string]platev.SourceApprovalRef{}
		for _, ev := range events {
			refs := platev.SourceApprovals(ev)
			assert.LessOrEqual(t, len(refs), platev.SourceApprovalBatch)
			assert.Equal(t, strconv.Itoa(len(refs)), ev.Data["proposal_count"])
			for _, r := range refs {
				_, dup := got[r.ProposalID]
				assert.False(t, dup, "a proposal is named once")
				got[r.ProposalID] = r
			}
			var intents int
			require.NoError(t, db.QueryRowContext(t.Context(),
				`SELECT COUNT(*) FROM audit_outbox WHERE event_id = $1`, ev.ID).Scan(&intents))
			assert.Equal(t, 1, intents, "each batch is one audit intent")
		}
		return got
	}

	proposed := publishedOf(bus, platev.EventSourceApprovalProposed)
	assert.Len(t, proposed, 3, "one event per batch of proposals, not one per unit")
	for _, ev := range proposed {
		assert.Equal(t, "u-writer", ev.Actor)
		assert.Equal(t, "job-many", ev.Data["push_job_id"])
		assert.Equal(t, "main", ev.Data["stream"])
		assert.Equal(t, sourceLang, ev.Data["locale"])
	}
	got := named(proposed)
	require.Len(t, got, units, "the batches name every proposal the push filed")
	for id, p := range want {
		r := got[id]
		assert.Equal(t, p.BlockID, r.BlockID)
		assert.Equal(t, p.ItemName, r.Item)
		assert.Equal(t, p.Unit, r.Unit)
		assert.Equal(t, p.SourceRevision, r.Revision)
		assert.Equal(t, "u-writer", r.Proposer)
		assert.True(t, r.New)
	}

	require.NoError(t, governedPush{projectID: pid, actor: "u-colleague", item: item,
		blocks: blocks("Hello there", false)}.run(t, deps, "job-reword"))
	assert.Empty(t, openApprovals(t, deps, pid))
	lapsed := publishedOf(bus, platev.EventSourceApprovalLapsed)
	assert.Len(t, lapsed, 3, "one event per batch of lapses, not one per unit")
	for _, ev := range lapsed {
		assert.Equal(t, "u-colleague", ev.Actor)
		assert.Equal(t, pid, ev.ProjectID)
	}
	got = named(lapsed)
	require.Len(t, got, units, "the batches name every proposal the push lapsed")
	for id, p := range want {
		r := got[id]
		assert.Equal(t, p.Unit, r.Unit)
		assert.Equal(t, p.SourceRevision, r.Revision)
		assert.NotEmpty(t, r.Current)
		assert.NotEqual(t, r.Revision, r.Current)
		assert.Equal(t, "u-writer", r.Proposer)
	}
}
