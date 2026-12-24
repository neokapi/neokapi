package server

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bevent "github.com/neokapi/neokapi/bowrain/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A reviewer decides a source approval a push sent for review. These tests run
// the decide route on PostgreSQL with the real auth store.

// approvalHarness is a project holding one source block, "Hello", in ui.json.
type approvalHarness struct {
	s       *Server
	wsID    string
	ownerID string
	projID  string
	blockID string
	events  *eventLog
	// finder is a member who may read the project and proposes changes to it.
	finder string
}

func newApprovalHarness(t *testing.T) *approvalHarness {
	t.Helper()
	s, wsID, ownerID := newRecheckHarness(t)
	b := &model.Block{ID: "b1", Translatable: true}
	b.SetSourceText("Hello")
	projID, ids := seedMultiLocaleProject(t, s, wsID, []*model.Block{b})
	h := &approvalHarness{s: s, wsID: wsID, ownerID: ownerID, projID: projID, blockID: ids["Hello"], events: &eventLog{}, finder: "reviewer-1"}
	require.NoError(t, s.AuthStore.CreateUser(t.Context(), &platauth.User{ID: h.finder, Email: h.finder + "@example.com", Name: "Rita"}))
	require.NoError(t, s.AuthStore.AddMember(t.Context(), wsID, h.finder, platauth.RoleMember))
	for _, typ := range []platev.EventType{
		platev.EventSourceApprovalAccepted, platev.EventSourceApprovalDeclined,
		platev.EventSourceApprovalLapsed, platev.EventSourceProposalSettled, platev.EventReviewDecided,
	} {
		s.EventBus.Subscribe(typ, h.events.add)
	}
	return h
}

// stored is the block as the venue holds it.
func (h *approvalHarness) stored(t *testing.T) *venue.StoredBlock {
	t.Helper()
	sb, err := h.s.ContentStore.GetBlock(t.Context(), h.projID, "main", h.blockID)
	require.NoError(t, err)
	return sb
}

// propose files a proposed approval of the source at revision, by proposer, as
// a push files one.
func (h *approvalHarness) propose(t *testing.T, proposer, revision string, wrote bool) *bstore.ProposedSourceChange {
	t.Helper()
	sb := h.stored(t)
	p := &bstore.ProposedSourceChange{
		WorkspaceID: h.wsID, ProjectID: h.projID, Stream: "main", ItemName: "ui.json",
		BlockID: h.blockID, Kind: bstore.SourceProposalApprove, OriginalSource: sb.Block.SourceText(),
		FinderUser: proposer, Unit: sb.SourceID, SourceRevision: revision,
		PushJobID: "job-1", WroteSource: wrote,
	}
	require.NoError(t, h.s.SourceProposalStore.Create(t.Context(), p))
	return p
}

func (h *approvalHarness) revision(t *testing.T) string {
	return venue.SourceRevision(h.stored(t).Block, "en")
}

func (h *approvalHarness) decide(t *testing.T, p *bstore.ProposedSourceChange, userID, body string) int {
	t.Helper()
	c, rec := spCtx(h.wsID, h.projID, p.ID, platauth.PermReview|platauth.PermViewContent, userID, body)
	require.NoError(t, h.s.HandleDecideSourceProposal(c))
	return rec.Code
}

func (h *approvalHarness) status(t *testing.T, p *bstore.ProposedSourceChange) bstore.SourceProposalStatus {
	t.Helper()
	got, err := h.s.SourceProposalStore.Get(t.Context(), p.ID)
	require.NoError(t, err)
	return got.Status
}

// eventLog records the events a test subscribes it to.
type eventLog struct {
	mu   sync.Mutex
	list []platev.Event
}

func (l *eventLog) add(ev platev.Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.list = append(l.list, ev)
}

func (l *eventLog) of(typ platev.EventType) []platev.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []platev.Event
	for _, ev := range l.list {
		if ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

// wait returns the events of typ once there are n of them.
func (l *eventLog) wait(t *testing.T, typ platev.EventType, n int) []platev.Event {
	t.Helper()
	require.Eventually(t, func() bool { return len(l.of(typ)) >= n }, 5*time.Second, 10*time.Millisecond,
		"waiting for %d %s event(s)", n, typ)
	return l.of(typ)
}

func TestSourceApprovalProposal_AcceptedByAReviewer(t *testing.T) {
	h := newApprovalHarness(t)
	ctx := t.Context()
	revision := h.revision(t)
	p := h.propose(t, "writer-1", revision, true)

	require.Equal(t, http.StatusOK, h.decide(t, p, h.ownerID, `{"decision":"approve","source_revision":"`+revision+`"}`))

	sb := h.stored(t)
	assert.Equal(t, model.SourceStatusEstablished, sourceStatusOf(sb.Block), "the source is approved")
	assert.Equal(t, revision, venue.SourceRevision(sb.Block, "en"), "at the revision the proposal approved")
	assert.Equal(t, bstore.SourceProposalApproved, h.status(t, p))

	ds := h.s.ContentStore.(platstore.DecisionStore)
	decisions, err := ds.ListUnitDecisions(ctx, h.projID, "main")
	require.NoError(t, err)
	var recorded *venue.UnitDecision
	for i, d := range decisions {
		if d.Unit == sb.SourceID && d.Variant == "en" {
			recorded = &decisions[i]
		}
	}
	require.NotNil(t, recorded, "the decision record under the source language is written")
	assert.Equal(t, venue.ReviewStateApproved, recorded.ReviewState)
	assert.Equal(t, string(model.SourceStatusEstablished), recorded.Status)
	assert.Equal(t, revision, recorded.Basis)
	assert.Equal(t, "owner@rc.test", recorded.DecidedBy, "the decider is the accepting reviewer")

	accepted := h.events.wait(t, platev.EventSourceApprovalAccepted, 1)
	assert.Equal(t, h.ownerID, accepted[0].Actor)
	assert.Equal(t, "writer-1", accepted[0].Data["proposer"])
	decided := h.events.wait(t, platev.EventReviewDecided, 1)
	assert.Equal(t, "proposal", decided[0].Data["via"])
	assert.Equal(t, "en", decided[0].Data["locale"])
	assert.Equal(t, string(model.SourceStatusEstablished), decided[0].After["status"])

	assert.Equal(t, http.StatusConflict, h.decide(t, p, h.ownerID, `{"decision":"approve"}`),
		"a decided proposal is decided once")
}

// Separation of duties judges the accept against the proposer, whether or not
// their push wrote the wording: an unknown author is not guessed. Under a
// blocking policy the proposer cannot accept their own proposal, and a second
// reviewer can.
func TestSourceApprovalProposal_TheProposerCannotAcceptUnderABlockingPolicy(t *testing.T) {
	for _, wrote := range []bool{true, false} {
		name := "the push wrote the wording"
		if !wrote {
			name = "the push did not write the wording"
		}
		t.Run(name, func(t *testing.T) {
			h := newApprovalHarness(t)
			ctx := t.Context()
			require.NoError(t, h.s.AuthStore.SetSoDMode(ctx, h.wsID, platauth.SoDBlock))
			p := h.propose(t, h.ownerID, h.revision(t), wrote)

			assert.Equal(t, http.StatusForbidden, h.decide(t, p, h.ownerID, `{"decision":"approve"}`))
			assert.Equal(t, model.SourceStatusNew, sourceStatusOf(h.stored(t).Block))
			assert.Equal(t, bstore.SourceProposalOpen, h.status(t, p), "the proposal waits for a second reviewer")

			assert.Equal(t, http.StatusOK, h.decide(t, p, "reviewer-2", `{"decision":"approve"}`))
			assert.Equal(t, model.SourceStatusEstablished, sourceStatusOf(h.stored(t).Block))
		})
	}
}

// A decision on a proposal is bound to the revision it approves. A source that
// holds another revision lapses the proposal and answers with the block.
func TestSourceApprovalProposal_AcceptAtAStaleRevisionLapses(t *testing.T) {
	h := newApprovalHarness(t)
	other := &model.Block{ID: "b1"}
	other.SetSourceText("Hi")
	p := h.propose(t, "writer-1", venue.SourceRevision(other, "en"), false)

	assert.Equal(t, http.StatusConflict, h.decide(t, p, h.ownerID, `{"decision":"approve"}`))
	assert.Equal(t, bstore.SourceProposalLapsed, h.status(t, p))
	assert.Equal(t, model.SourceStatusNew, sourceStatusOf(h.stored(t).Block), "nothing is approved")
	lapsed := h.events.wait(t, platev.EventSourceApprovalLapsed, 1)
	assert.Equal(t, p.ID, lapsed[0].Data["proposal_id"])

	q := h.propose(t, "writer-1", h.revision(t), false)
	assert.Equal(t, http.StatusConflict, h.decide(t, q, h.ownerID, `{"decision":"approve","source_revision":"r:not-what-was-read"}`),
		"a reviewer who read another revision decides nothing")
	assert.Equal(t, bstore.SourceProposalOpen, h.status(t, q))
}

// A decline is recorded with the reviewer's reason, and changes nothing on the
// block. The next push reads it (bowrain/jobs, TestPushedSourceApproval_ADeclinedApprovalIsNamed).
func TestSourceApprovalProposal_Declined(t *testing.T) {
	h := newApprovalHarness(t)
	p := h.propose(t, "writer-1", h.revision(t), false)

	require.Equal(t, http.StatusOK, h.decide(t, p, h.ownerID, `{"decision":"reject","reason":"not final"}`))
	assert.Equal(t, bstore.SourceProposalRejected, h.status(t, p))
	assert.Equal(t, model.SourceStatusNew, sourceStatusOf(h.stored(t).Block))
	declined := h.events.wait(t, platev.EventSourceApprovalDeclined, 1)
	assert.Equal(t, "not final", declined[0].Data["reason"])
}

// Deciding a proposed approval takes the review permission for the source
// language, not the source-editing permission.
func TestSourceApprovalProposal_TakesReviewPermissionForTheSourceLanguage(t *testing.T) {
	h := newApprovalHarness(t)
	p := h.propose(t, "writer-1", h.revision(t), false)

	c, rec := spCtx(h.wsID, h.projID, p.ID, platauth.PermReview|platauth.PermViewContent, h.ownerID, `{"decision":"approve"}`)
	setCallerLanguages(c, []string{"fr"})
	require.NoError(t, h.s.HandleDecideSourceProposal(c))
	assert.Equal(t, http.StatusForbidden, rec.Code, "review permission for French does not reach English")

	c, rec = spCtx(h.wsID, h.projID, p.ID, platauth.PermEditSource|platauth.PermViewContent, h.ownerID, `{"decision":"approve"}`)
	require.NoError(t, h.s.HandleDecideSourceProposal(c))
	assert.Equal(t, http.StatusForbidden, rec.Code, "editing the source is not reviewing it")
	assert.Equal(t, bstore.SourceProposalOpen, h.status(t, p))
}

// A new source revision written in the editor lapses an open proposal, as a
// push of one does, and the lapse is recorded.
func TestSourceApprovalProposal_AnEditorWriteLapsesIt(t *testing.T) {
	h := newApprovalHarness(t)
	approval := h.propose(t, "writer-1", h.revision(t), false)

	fix := &bstore.ProposedSourceChange{
		WorkspaceID: h.wsID, ProjectID: h.projID, Stream: "main", ItemName: "ui.json", BlockID: h.blockID,
		Kind: bstore.SourceProposalTextFix, OriginalSource: "Hello", ProposedSource: "Hello there", FinderUser: "reviewer-1",
	}
	require.NoError(t, h.s.SourceProposalStore.Create(t.Context(), fix))
	c, rec := spCtx(h.wsID, h.projID, fix.ID, platauth.PermEditSource|platauth.PermViewContent, h.ownerID, `{"decision":"approve"}`)
	require.NoError(t, h.s.HandleDecideSourceProposal(c))
	require.Equal(t, http.StatusOK, rec.Code)

	assert.Equal(t, bstore.SourceProposalLapsed, h.status(t, approval))
	lapsed := h.events.wait(t, platev.EventSourceApprovalLapsed, 1)
	assert.Equal(t, approval.ID, lapsed[0].Data["proposal_id"])
	assert.Equal(t, h.ownerID, lapsed[0].Actor)
}

// A new proposal opens one source-review task and notifies the source owners.
// A refreshed one opens none.
func TestSummonForSourceApproval_NotifiesTheSourceOwners(t *testing.T) {
	h := newSrcSummonsHarness(t)
	ctx := t.Context()
	require.NoError(t, h.cs.CreateProject(ctx, &platstore.Project{
		ID: srcProject, WorkspaceID: srcWSID, Name: "Source", DefaultSourceLanguage: model.LocaleEnglish,
	}))
	ev := platev.Event{Type: platev.EventSourceApprovalProposed, ProjectID: srcProject, Actor: "translator",
		Data: map[string]string{"proposal_id": "prop-a", "block_id": "b1", "locale": "en", "stream": "main", "new": "true"}}

	h.srv.summonForSourceApproval(ctx, ev)
	h.srv.summonForSourceApproval(ctx, ev) // redelivered

	res, err := h.srv.TaskStore.List(ctx, bstore.TaskQuery{
		WorkspaceID: srcWSID, ProjectID: srcProject, Type: string(bstore.TaskSourceReview),
	})
	require.NoError(t, err)
	require.Len(t, res.Tasks, 1, "one task, however often the event arrives")
	assert.Equal(t, "prop-a", res.Tasks[0].Data["proposal_id"])
	assert.Equal(t, string(bstore.SourceProposalApprove), res.Tasks[0].Data["kind"])
	assert.ElementsMatch(t, []string{"owner", "admin", "editor", "guest"}, h.notes.Recipients())

	refreshed := ev
	refreshed.Data = map[string]string{"proposal_id": "prop-b", "stream": "main", "new": "false"}
	h.srv.summonForSourceApproval(ctx, refreshed)
	res, err = h.srv.TaskStore.List(ctx, bstore.TaskQuery{
		WorkspaceID: srcWSID, ProjectID: srcProject, Type: string(bstore.TaskSourceReview),
	})
	require.NoError(t, err)
	assert.Len(t, res.Tasks, 1, "a refreshed proposal has its task already")
}

// A push that sends many approvals for review names them in one event. The
// summons opens a task for each new proposal it names and notifies the source
// owners of each, as it did when every proposal had an event of its own.
func TestSummonForSourceApproval_ABatchOpensATaskPerProposal(t *testing.T) {
	h := newSrcSummonsHarness(t)
	ctx := t.Context()
	require.NoError(t, h.cs.CreateProject(ctx, &platstore.Project{
		ID: srcProject, WorkspaceID: srcWSID, Name: "Source", DefaultSourceLanguage: model.LocaleEnglish,
	}))
	refs := []platev.SourceApprovalRef{
		{ProposalID: "prop-a", BlockID: "b1", New: true},
		{ProposalID: "prop-b", BlockID: "b2", New: true},
		{ProposalID: "prop-c", BlockID: "b3", New: false},
		{ProposalID: "prop-d", BlockID: "b4", New: true},
	}
	evs := platev.SourceApprovalEvents(platev.Event{Type: platev.EventSourceApprovalProposed,
		ProjectID: srcProject, Actor: "translator", Data: map[string]string{"locale": "en", "stream": "main"}}, refs)
	require.Len(t, evs, 1)

	h.srv.summonForSourceApproval(ctx, evs[0])
	h.srv.summonForSourceApproval(ctx, evs[0]) // redelivered

	res, err := h.srv.TaskStore.List(ctx, bstore.TaskQuery{
		WorkspaceID: srcWSID, ProjectID: srcProject, Type: string(bstore.TaskSourceReview),
	})
	require.NoError(t, err)
	blockOf := map[string]string{}
	for _, task := range res.Tasks {
		assert.Equal(t, "en", task.Data["locale"])
		blockOf[task.Data["proposal_id"]] = task.Data["block_id"]
	}
	assert.Equal(t, map[string]string{"prop-a": "b1", "prop-b": "b2", "prop-d": "b4"}, blockOf,
		"one task per new proposal, however often the event arrives")
	assert.Len(t, h.notes.Recipients(), 3*4, "each new proposal notifies the four source owners")
}

// A write that lapses many proposals names them in one event, and the task of
// every proposal it names closes.
func TestSourceApprovalProposal_ABatchedLapseClosesEveryTask(t *testing.T) {
	h := newApprovalHarness(t)
	h.s.recordSourceApprovalLapses()
	var refs []platev.SourceApprovalRef
	var open []func() bool
	for i := range 3 {
		p := h.propose(t, "writer-1", "rev-"+strconv.Itoa(i), false)
		open = append(open, h.openTask(t, p))
		refs = append(refs, platev.SourceApprovalRef{ProposalID: p.ID, BlockID: p.BlockID, Unit: p.Unit})
	}
	evs := platev.SourceApprovalEvents(platev.Event{Type: platev.EventSourceApprovalLapsed,
		ProjectID: h.projID, Actor: "editor-1", Data: map[string]string{"stream": "main"}}, refs)
	require.Len(t, evs, 1)

	h.s.EventBus.Publish(evs[0])
	for i, isOpen := range open {
		require.Eventually(t, func() bool { return !isOpen() }, 5*time.Second, 20*time.Millisecond,
			"the task of proposal %d closes", i)
	}
}

// With no source owner, every member who may review the source language is
// notified.
func TestSummonForSourceApproval_FallsBackToTheSourceLanguageReviewers(t *testing.T) {
	h := newSrcSummonsHarness(t)
	ctx := t.Context()
	h.authSt.members = []*platauth.Membership{
		{UserID: "reviewer", WorkspaceID: srcWSID, Role: platauth.RoleMember},
		{UserID: "translator", WorkspaceID: srcWSID, Role: platauth.RoleMember},
	}
	h.authSt.projectMembers = nil
	h.authSt.projectPerms = map[string]platauth.Permission{
		"reviewer":   platauth.PermViewContent | platauth.PermReview,
		"translator": platauth.PermViewContent | platauth.PermTranslate,
	}
	require.NoError(t, h.cs.CreateProject(ctx, &platstore.Project{
		ID: srcProject, WorkspaceID: srcWSID, Name: "Source", DefaultSourceLanguage: model.LocaleEnglish,
	}))
	require.Empty(t, h.srv.sourceOwners(ctx, h.project()), "the fixture has no source owner")

	h.srv.summonForSourceApproval(ctx, platev.Event{Type: platev.EventSourceApprovalProposed, ProjectID: srcProject,
		Data: map[string]string{"proposal_id": "prop-c", "stream": "main", "new": "true"}})

	assert.Equal(t, []string{"reviewer"}, h.notes.Recipients())
}

// The review authority's questions, for the fallback reach.

func (a *srcAuthStore) GetMembership(_ context.Context, _, userID string) (*platauth.Membership, error) {
	for _, m := range a.members {
		if m.UserID == userID {
			return m, nil
		}
	}
	return nil, sql.ErrNoRows
}

func (a *srcAuthStore) ResolveDenies(_ context.Context, _, projectID, userID string, _ platauth.Role) (platauth.Permission, error) {
	if a.deniesErr != nil {
		return 0, a.deniesErr
	}
	if projectID == "" {
		return 0, nil
	}
	return a.denies[userID], nil
}

// The review inbox counts the open proposed approvals of a project's source
// for a person who may review the source language, and for nobody else.
func TestReviewInbox_CountsProposedSourceApprovals(t *testing.T) {
	h := newApprovalHarness(t)
	h.propose(t, "writer-1", h.revision(t), false)
	declined := h.propose(t, "writer-1", "r:another", false)
	_, err := h.s.SourceProposalStore.Resolve(t.Context(), declined.ID, bstore.SourceProposalRejected, h.ownerID, "")
	require.NoError(t, err)

	inbox := readInbox(t, h.s, h.ownerID)
	require.Len(t, inbox.Sources, 1)
	assert.Equal(t, h.projID, inbox.Sources[0].Project)
	assert.Equal(t, "en", inbox.Sources[0].Locale)
	assert.Equal(t, 1, inbox.Sources[0].Proposals, "a decided proposal is not waiting")

	addInboxUser(t, h.s, h.wsID, "fr-reviewer", platauth.RoleMember)
	grantProjectRole(t, h.s, h.wsID, h.projID, "fr-reviewer", "reviewer", []string{"fr"})
	assert.Empty(t, readInbox(t, h.s, "fr-reviewer").Sources, "a reviewer of French does not decide the English source")
}

// openTask opens the source-review task a push's proposal opens, and returns
// a function that reports whether it is still open.
func (h *approvalHarness) openTask(t *testing.T, p *bstore.ProposedSourceChange) func() bool {
	t.Helper()
	h.s.summonForSourceApproval(t.Context(), platev.Event{Type: platev.EventSourceApprovalProposed, ProjectID: h.projID,
		Data: map[string]string{"proposal_id": p.ID, "block_id": p.BlockID, "stream": "main", "new": "true"}})
	proj, err := h.s.ContentStore.GetProject(t.Context(), h.projID)
	require.NoError(t, err)
	isOpen := func() bool { return h.s.sourceProposalTaskOpen(context.Background(), proj, p.ID) }
	require.True(t, isOpen(), "the proposal has its task")
	return isOpen
}

// A block write with no collector of its own (the editor's UpdateBlock)
// lapses an open proposal. The lapse is recorded with the writer the change
// context names, and the proposal's task closes.
func TestSourceApprovalProposal_AWriteWithNoCollectorRecordsItsLapse(t *testing.T) {
	h := newApprovalHarness(t)
	h.s.recordSourceApprovalLapses()
	p := h.propose(t, "writer-1", h.revision(t), false)
	taskOpen := h.openTask(t, p)

	ctx := bstore.WithChangeContext(t.Context(), bstore.ChangeContext{Actor: "editor-1"})
	_, err := h.s.ContentStore.UpdateBlock(ctx, h.projID, "main", h.blockID, func(sb *venue.StoredBlock) error {
		sb.Block.SetSourceText("Hello there")
		return nil
	})
	require.NoError(t, err)

	assert.Equal(t, bstore.SourceProposalLapsed, h.status(t, p))
	lapsed := h.events.wait(t, platev.EventSourceApprovalLapsed, 1)
	assert.Equal(t, "editor-1", lapsed[0].Actor, "the lapse names who wrote the source")
	require.Eventually(t, func() bool { return !taskOpen() }, 5*time.Second, 20*time.Millisecond,
		"the lapsed proposal's task closes")
}

// A proposal decided or lapsed elsewhere answers a decision with 409 and
// closes the task still waiting on it.
func TestSourceApprovalProposal_ADecidedProposalClosesItsTask(t *testing.T) {
	h := newApprovalHarness(t)
	p := h.propose(t, "writer-1", h.revision(t), false)
	taskOpen := h.openTask(t, p)
	_, err := h.s.SourceProposalStore.Resolve(t.Context(), p.ID, bstore.SourceProposalLapsed, "system", "")
	require.NoError(t, err)

	assert.Equal(t, http.StatusConflict, h.decide(t, p, h.ownerID, `{"decision":"approve"}`))
	assert.False(t, taskOpen())
}

// An accept and a decline race. Exactly one wins. When the decline wins, the
// block is not approved and no accept is recorded.
func TestSourceApprovalProposal_AcceptAndDeclineRaceToOneOutcome(t *testing.T) {
	for i := range 3 {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			h := newApprovalHarness(t)
			p := h.propose(t, "writer-1", h.revision(t), false)
			var wg sync.WaitGroup
			codes := make([]int, 3)
			bodies := []string{`{"decision":"approve"}`, `{"decision":"reject"}`, `{"decision":"approve"}`}
			users := []string{h.ownerID, "reviewer-2", "reviewer-3"}
			for j := range bodies {
				wg.Go(func() {
					c, rec := spCtx(h.wsID, h.projID, p.ID, platauth.PermReview|platauth.PermViewContent, users[j], bodies[j])
					_ = h.s.HandleDecideSourceProposal(c)
					codes[j] = rec.Code
				})
			}
			wg.Wait()

			wins := 0
			for _, code := range codes {
				if code == http.StatusOK {
					wins++
				}
			}
			require.Equal(t, 1, wins, "codes %v", codes)
			established := sourceStatusOf(h.stored(t).Block) == model.SourceStatusEstablished
			if codes[1] == http.StatusOK {
				assert.Equal(t, bstore.SourceProposalRejected, h.status(t, p))
				assert.False(t, established, "a declined approval approves nothing")
				assert.Empty(t, h.events.of(platev.EventSourceApprovalAccepted))
			} else {
				assert.Equal(t, bstore.SourceProposalApproved, h.status(t, p))
				assert.True(t, established)
				assert.Len(t, h.events.wait(t, platev.EventSourceApprovalAccepted, 1), 1)
			}
		})
	}
}

// The feed's review roll-up counts the answers to proposed source approvals
// under the source language: a decline as source_declined, and an accept as
// source_accepted, once, though the accept files a review decision as well.
func TestSourceApprovalProposal_TheFeedCountsTheAnswers(t *testing.T) {
	h := newApprovalHarness(t)
	activities := bstore.NewActivityStore(h.s.ContentStore.(*bstore.PostgresStore).SQLDB())
	recorder := bevent.NewActivityRecorder(activities, h.s.EventBus)

	revision := h.revision(t)
	declined := h.propose(t, "writer-1", revision, false)
	require.Equal(t, http.StatusOK, h.decide(t, declined, h.ownerID, `{"decision":"reject"}`))
	accepted := h.propose(t, "writer-1", revision, false)
	require.Equal(t, http.StatusOK, h.decide(t, accepted, h.ownerID, `{"decision":"approve"}`))
	// Close returns once the recorder has filed every event already delivered.
	recorder.Close()

	result, err := activities.List(t.Context(), bstore.ActivityQuery{
		WorkspaceID: h.wsID, ProjectID: h.projID, Kinds: []bstore.FeedKind{bstore.FeedKindReviewSummary},
	})
	require.NoError(t, err)
	require.Len(t, result.Activities, 1, "one reviewer, one language, one hour: one row")
	row := result.Activities[0]
	assert.Equal(t, []string{"en"}, row.Locales)
	assert.Equal(t, map[string]int{"source_accepted": 1, "source_declined": 1}, row.Counts)
}
