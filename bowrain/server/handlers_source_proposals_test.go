package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/notified"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// spCtx builds an authenticated echo context for the source-proposal handlers,
// setting the workspace/project params, the caller's project permissions, and the
// acting user. pid, when non-empty, wires the :pid path param (the decide route).
func spCtx(wsID, projID, pid string, perms platauth.Permission, userID, body string) (*echo.Context, *httptest.ResponseRecorder) {
	e := echo.New()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/rc/"+projID+"/source-proposals", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := e.NewContext(r, rec)
	if pid != "" {
		c.SetPathValues(echo.PathValues{{Name: "ws", Value: "rc"}, {Name: "id", Value: projID}, {Name: "pid", Value: pid}})
	} else {
		c.SetPathValues(echo.PathValues{{Name: "ws", Value: "rc"}, {Name: "id", Value: projID}})
	}
	setCallerPermissions(c, perms)
	c.Set("workspace_id", wsID)
	c.Set("user_id", userID)
	return c, rec
}

// seedMultiLocaleProject seeds a governed project with fr + de target locales and
// the given blocks — the setup the source→all-locales fan-out proof needs. It
// returns the project id and the source-text → stored-block-id map (the store
// reassigns content-keyed block ids, so callers reference blocks by source text).
func seedMultiLocaleProject(t *testing.T, s *Server, wsID string, blocks []*model.Block) (string, map[string]string) {
	t.Helper()
	ctx := context.Background()
	proj := &platstore.Project{
		Name:                  "SP Proj",
		WorkspaceID:           wsID,
		DefaultSourceLanguage: "en",
		TargetLanguages:       []model.LocaleID{"fr", "de"},
		Properties:            map[string]string{"translate_after": "none"},
	}
	require.NoError(t, s.ContentStore.CreateProject(ctx, proj))
	require.NoError(t, s.ContentStore.StoreItem(ctx, proj.ID, "main", &platstore.Item{
		Name: "ui.json", Format: "json", ItemType: "file",
	}))
	require.NoError(t, s.ContentStore.StoreBlocksForItem(ctx, proj.ID, "main", "ui.json", blocks))
	stored, err := s.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: proj.ID, Stream: "main", ItemName: "ui.json"})
	require.NoError(t, err)
	ids := map[string]string{}
	for _, sb := range stored {
		ids[sb.Block.SourceText()] = sb.Block.ID
	}
	return proj.ID, ids
}

// TestSourceProposal_ProposeApproveDemotesEveryLocale (RV-F) is the required
// end-to-end proof for the back-to-source lane: a reviewer working on fr proposes
// a source-text fix; a reviewer WITHOUT PermEditSource cannot approve it; a source
// owner (PermEditSource) approves it, which applies the change to the block's
// source and DEMOTES every target locale (fr AND de), the fan-out from one
// reviewer's find to all locales. Each translation stays where it is, carrying a
// basis that now names wording the block no longer holds, which is what the
// recycle pass re-drafts on. A convergence run is started (the re-draft nudge)
// and the proposal is closed.
func TestSourceProposal_ProposeApproveDemotesEveryLocale(t *testing.T) {
	s, wsID, ownerID := newRecheckHarness(t)
	ctx := context.Background()

	// A block whose source has a British spelling and whose fr + de targets are
	// both already APPROVED (reviewed) — translations of the pre-fix source.
	b1 := &model.Block{ID: "b1", Translatable: true}
	b1.SetSourceText("Colour picker")
	b1.SetTargetText("fr", "Sélecteur de couleur")
	b1.SetEditionStatus(model.Variant("fr"), model.Status(model.TargetStatusEstablished))
	b1.SetTargetText("de", "Farbwähler")
	b1.SetEditionStatus(model.Variant("de"), model.Status(model.TargetStatusEstablished))
	projID, ids := seedMultiLocaleProject(t, s, wsID, []*model.Block{b1})
	blockID := ids["Colour picker"]
	require.NotEmpty(t, blockID)

	// The ledger holds the fr approval, recorded against the source as it reads
	// now. The source change is about to make that basis stale.
	ds, isLedger := s.ContentStore.(platstore.DecisionStore)
	require.True(t, isLedger)
	_, uerr := ds.UpsertUnitDecisions(ctx, projID, "main", []venue.UnitDecision{{
		ItemName:    "ui.json",
		Unit:        "b1",
		Variant:     "fr",
		Status:      string(model.TargetStatusEstablished),
		Revision:    textRevision("fr", "Sélecteur de couleur"),
		Basis:       enSourceRevision("Colour picker"),
		ReviewState: "approved",
		DecidedBy:   "reviewer-1",
		Updated:     "2026-01-01T00:00:00Z",
	}})
	require.NoError(t, uerr)

	// A reviewer on fr proposes fixing the source spelling. PermReview is enough to
	// PROPOSE — no PermEditSource needed yet.
	createBody := `{"block_id":"` + blockID + `","item_name":"ui.json","proposed_source":"Color picker","found_in_locale":"fr","rationale":"US spelling"}`
	cCreate, recCreate := spCtx(wsID, projID, "", platauth.PermReview|platauth.PermViewContent, "reviewer-1", createBody)
	require.NoError(t, s.HandleCreateSourceProposal(cCreate))
	require.Equal(t, http.StatusCreated, recCreate.Code)

	var created bstore.ProposedSourceChange
	require.NoError(t, json.Unmarshal(recCreate.Body.Bytes(), &created))
	require.NotEmpty(t, created.ID)
	assert.Equal(t, bstore.SourceProposalOpen, created.Status)
	assert.Equal(t, "Colour picker", created.OriginalSource, "the proposal snapshots the original source")
	assert.Equal(t, "fr", created.FoundInLocale, "attribution: the locale the finder was reviewing")

	// The open proposal is visible on the source-owner review surface.
	openBefore, err := s.SourceProposalStore.ListOpen(ctx, projID)
	require.NoError(t, err)
	require.Len(t, openBefore, 1, "the open proposal surfaces for owners")

	// A reviewer WITHOUT PermEditSource cannot approve — the source-authoring gate.
	cDenied, recDenied := spCtx(wsID, projID, created.ID, platauth.PermReview|platauth.PermViewContent, "reviewer-1", `{"decision":"approve"}`)
	_ = s.HandleDecideSourceProposal(cDenied)
	assert.Equal(t, http.StatusForbidden, recDenied.Code, "approving a source change requires PermEditSource")

	// The source owner approves → applies + re-drafts every locale.
	cDecide, recDecide := spCtx(wsID, projID, created.ID, platauth.PermEditSource|platauth.PermViewContent, ownerID, `{"decision":"approve"}`)
	require.NoError(t, s.HandleDecideSourceProposal(cDecide))
	require.Equal(t, http.StatusOK, recDecide.Code)
	var decideResp map[string]any
	require.NoError(t, json.Unmarshal(recDecide.Body.Bytes(), &decideResp))
	assert.Equal(t, true, decideResp["applied"])
	assert.Equal(t, true, decideResp["run_started"], "approval starts a convergence run to re-draft")

	// The source is updated and EVERY target locale is demoted (the fan-out). The
	// translations stay: they are what the content memory recycles from and what a
	// reviewer compares the new draft against.
	sb, err := s.ContentStore.GetBlock(ctx, projID, "main", blockID)
	require.NoError(t, err)
	assert.Equal(t, "Color picker", sb.Block.SourceText(), "the approved source change is applied")
	require.True(t, holdsTarget(sb.Block, "fr"), "the fr translation is kept")
	assert.Equal(t, "Sélecteur de couleur", sb.Block.TargetText("fr"))
	assert.Equal(t, model.TargetStatusTranslated, targetStatusOf(t, sb.Block, "fr"),
		"the fr approval blessed wording the source no longer carries → back to the presence baseline")
	require.True(t, holdsTarget(sb.Block, "de"), "the de translation is kept too, so the fan-out reaches ALL locales")
	assert.Equal(t, "Farbwähler", sb.Block.TargetText("de"))
	assert.Equal(t, model.TargetStatusTranslated, targetStatusOf(t, sb.Block, "de"))
	assert.Equal(t, model.SourceStatusNew, sourceStatusOf(sb.Block), "the changed source re-settles on the next pass")

	// The ledger grades the kept translation against the source the project holds
	// now: the fr approval's basis names wording that is gone.
	tallies, terr := ds.TallyDecisionBasis(ctx, projID, "main")
	require.NoError(t, terr)
	stale := 0
	for _, tl := range tallies {
		if tl.Variant == "fr" {
			stale += tl.Stale
		}
	}
	assert.Equal(t, 1, stale, "the fr decision reads stale against the rewritten source")

	// A convergence run was started to drive the re-draft.
	runs, err := s.ConvergenceRunStore.ListRuns(ctx, projID, 20)
	require.NoError(t, err)
	assert.NotEmpty(t, runs, "approving a source change starts a convergence run (the re-draft nudge)")

	// The proposal is now approved and no longer open.
	got, err := s.SourceProposalStore.Get(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.SourceProposalApproved, got.Status)
	assert.Equal(t, ownerID, got.DecidedBy)

	open, err := s.SourceProposalStore.ListOpen(ctx, projID)
	require.NoError(t, err)
	assert.Empty(t, open, "the approved proposal is no longer open")
}

// TestSourceProposal_Reject leaves the source and every target untouched.
// The reviewer of a proposal gets the numbers and dates that its wording changes.
// The codes of the block are no values.
func TestSourceProposal_ShowsTheChangedValues(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	timed := &model.Block{ID: "b1", Translatable: true}
	timed.SetSourceRuns([]model.Run{
		model.TextR("Ready in 40 "),
		{PcOpen: &model.PcOpenRun{ID: "7", Type: "fmt:bold", Data: "<b>"}},
		model.TextR("seconds"),
		{PcClose: &model.PcCloseRun{ID: "7", Type: "fmt:bold", Data: "</b>"}},
	})
	plain := &model.Block{ID: "b2", Translatable: true}
	plain.SetSourceText("Three rooms")
	projID, ids := seedMultiLocaleProject(t, s, wsID, []*model.Block{timed, plain})
	for block, proposed := range map[string]string{
		"Ready in 40 seconds": `Done in 30 <x id="7"/>seconds<x id="/7"/>`,
		"Three rooms":         "3 rooms",
	} {
		body, err := json.Marshal(CreateSourceProposalRequest{BlockID: ids[block], ItemName: "ui.json", ProposedSource: proposed})
		require.NoError(t, err)
		c, rec := spCtx(wsID, projID, "", platauth.PermReview, "reviewer-1", string(body))
		require.NoError(t, s.HandleCreateSourceProposal(c))
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	}

	c, rec := spCtx(wsID, projID, "", platauth.PermViewContent, "reviewer-1", "")
	require.NoError(t, s.HandleListSourceProposals(c))
	var open struct {
		Proposals []OpenSourceProposal `json:"proposals"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &open))
	changed := map[string][]check.ValueChange{}
	for _, p := range open.Proposals {
		changed[p.OriginalSource] = p.ChangedValues
	}
	assert.Equal(t, map[string][]check.ValueChange{
		"Ready in 40 seconds": {{Kind: check.FactNumber, Was: "40 seconds", Now: "30 seconds"}},
		"Three rooms":         {},
	}, changed)
}

func TestSourceProposal_Reject(t *testing.T) {
	s, wsID, ownerID := newRecheckHarness(t)
	ctx := context.Background()

	b1 := &model.Block{ID: "b1", Translatable: true}
	b1.SetSourceText("Colour picker")
	b1.SetTargetText("fr", "Sélecteur de couleur")
	b1.SetEditionStatus(model.Variant("fr"), model.Status(model.TargetStatusEstablished))
	projID, ids := seedMultiLocaleProject(t, s, wsID, []*model.Block{b1})
	blockID := ids["Colour picker"]

	cCreate, recCreate := spCtx(wsID, projID, "", platauth.PermReview, "reviewer-1",
		`{"block_id":"`+blockID+`","item_name":"ui.json","proposed_source":"Color picker","found_in_locale":"fr"}`)
	require.NoError(t, s.HandleCreateSourceProposal(cCreate))
	var created bstore.ProposedSourceChange
	require.NoError(t, json.Unmarshal(recCreate.Body.Bytes(), &created))

	cDecide, recDecide := spCtx(wsID, projID, created.ID, platauth.PermEditSource, ownerID,
		`{"decision":"reject","reason":"British spelling is intentional"}`)
	require.NoError(t, s.HandleDecideSourceProposal(cDecide))
	require.Equal(t, http.StatusOK, recDecide.Code)

	sb, err := s.ContentStore.GetBlock(ctx, projID, "main", blockID)
	require.NoError(t, err)
	assert.Equal(t, "Colour picker", sb.Block.SourceText(), "reject leaves the source untouched")
	require.True(t, holdsTarget(sb.Block, "fr"))
	assert.Equal(t, model.TargetStatusEstablished, targetStatusOf(t, sb.Block, "fr"), "reject leaves the target approved")

	got, err := s.SourceProposalStore.Get(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.SourceProposalRejected, got.Status)

	runs, err := s.ConvergenceRunStore.ListRuns(ctx, projID, 20)
	require.NoError(t, err)
	assert.Empty(t, runs, "reject starts no convergence run")
}

// Approving a proposal is the approver's edit of the source through the
// stream's change service: it is recorded as their change set, and a source
// that moved after the proposal was made is answered with the block as it
// stands, with nothing applied.
func TestSourceProposal_ApprovalIsTheApproversChangeSet(t *testing.T) {
	s, wsID, ownerID := newRecheckHarness(t)
	b1 := &model.Block{ID: "b1", Translatable: true}
	b1.SetSourceText("Colour picker")
	b2 := &model.Block{ID: "b2", Translatable: true}
	b2.SetSourceText("Colour wheel")
	projID, ids := seedMultiLocaleProject(t, s, wsID, []*model.Block{b1, b2})

	propose := func(bid, text string) string {
		c, rec := spCtx(wsID, projID, "", platauth.PermReview|platauth.PermViewContent, "reviewer-1",
			`{"block_id":"`+bid+`","item_name":"ui.json","proposed_source":"`+text+`","found_in_locale":"fr"}`)
		require.NoError(t, s.HandleCreateSourceProposal(c))
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		var created bstore.ProposedSourceChange
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
		return created.ID
	}
	approve := func(id string) *httptest.ResponseRecorder {
		c, rec := spCtx(wsID, projID, id, platauth.PermEditSource|platauth.PermViewContent, ownerID, `{"decision":"approve"}`)
		_ = s.HandleDecideSourceProposal(c)
		return rec
	}

	snapshot, stop := collectEvents(t, s)
	defer stop()
	first := propose(ids["Colour picker"], "Color picker")
	require.Equal(t, http.StatusOK, approve(first).Code)
	require.Eventually(t, func() bool {
		for _, ev := range snapshot() {
			if ev.Type == platev.EventContentChanged && ev.Data["note"] == "source-proposal:"+first {
				return ev.Data["actor_name"] == ownerID && ev.Data["actor_kind"] == "person"
			}
		}
		return false
	}, 2*time.Second, 20*time.Millisecond, "the approval lands as the approver's change set")

	second := propose(ids["Colour wheel"], "Color wheel")
	editAsPerson(t, s, projID, ids["Colour wheel"], "", textContent("Colour wheel, rewritten"))
	rec := approve(second)
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	sb, err := s.ContentStore.GetBlock(t.Context(), projID, "main", ids["Colour wheel"])
	require.NoError(t, err)
	assert.Equal(t, "Colour wheel, rewritten", sb.Block.SourceText(), "nothing lands over the newer wording")
	refused, err := s.SourceProposalStore.Get(t.Context(), second)
	require.NoError(t, err)
	assert.Equal(t, bstore.SourceProposalOpen, refused.Status, "a refused approval leaves the proposal to decide")
	assert.Empty(t, refused.DecidedBy)
}

// reword files a proposal of a new wording for the harness's block.
func (h *approvalHarness) reword(t *testing.T, kind bstore.SourceProposalKind, text string) *bstore.ProposedSourceChange {
	t.Helper()
	p := &bstore.ProposedSourceChange{
		WorkspaceID: h.wsID, ProjectID: h.projID, Stream: "main", ItemName: "ui.json", BlockID: h.blockID,
		Kind: kind, OriginalSource: h.stored(t).Block.SourceText(), ProposedSource: text, FinderUser: h.finder,
	}
	require.NoError(t, h.s.SourceProposalStore.Create(t.Context(), p))
	return p
}

// A write that gives the text the wording somebody proposed settles that
// proposal as the writer's, closes its task and tells who proposed it.
// Proposals that ask for anything else stay open.
func TestSourceProposal_SettledByAWriteOfItsWording(t *testing.T) {
	h := newApprovalHarness(t)
	h.s.recordSourceApprovalLapses()
	same := h.reword(t, bstore.SourceProposalTextFix, "Hello there")
	other := h.reword(t, bstore.SourceProposalTextFix, "Hi there")
	dnt := h.reword(t, bstore.SourceProposalMarkDNT, "Hello there")
	elsewhere := []*bstore.ProposedSourceChange{
		{Stream: "spring", BlockID: h.blockID}, {Stream: "main", BlockID: "another-block"},
	}
	for _, p := range elsewhere {
		p.WorkspaceID, p.ProjectID, p.ItemName, p.ProposedSource, p.FinderUser = h.wsID, h.projID, "ui.json", "Hello there", h.finder
		require.NoError(t, h.s.SourceProposalStore.Create(t.Context(), p))
	}
	taskOpen, otherOpen := h.openTask(t, same), h.openTask(t, other)
	notes := h.notifies(t)

	owner := changeCaller{user: h.ownerID, perms: platauth.PermViewContent | platauth.PermEditSource, ws: h.wsID}
	text := "Hello there"
	rec, _ := sendChanges(t, h.s, h.projID, owner, change.Set{Ops: []change.Op{{
		Kind: change.KindSetContent, At: at("ui.json", h.blockID, ""), IfMatch: h.revision(t), Body: &change.SetContent{Text: &text},
	}}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	got, err := h.s.SourceProposalStore.Get(t.Context(), same.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.SourceProposalSettled, got.Status)
	assert.Equal(t, h.ownerID, got.DecidedBy, "the proposal names who wrote the wording")
	assert.NotNil(t, got.DecidedAt)
	assert.Equal(t, bstore.SourceProposalOpen, h.status(t, other), "another wording is still to decide")
	assert.Equal(t, bstore.SourceProposalOpen, h.status(t, dnt), "the wording alone does not keep the text from translation")

	for _, p := range elsewhere {
		assert.Equal(t, bstore.SourceProposalOpen, h.status(t, p), "the wording was written in another place")
	}

	settled := h.events.wait(t, platev.EventSourceProposalSettled, 1)
	require.Len(t, settled, 1)
	assert.Equal(t, h.ownerID, settled[0].Actor)
	assert.Equal(t, same.ID, settled[0].Data["proposal_id"])
	assert.Equal(t, h.finder, settled[0].Data["proposer"])
	assert.Empty(t, h.events.of(platev.EventSourceApprovalLapsed))
	require.Eventually(t, func() bool { return !taskOpen() }, 5*time.Second, 20*time.Millisecond, "the settled proposal's task closes")
	assert.True(t, otherOpen())

	name, ok := h.s.memberName(t.Context(), h.ownerID, map[string]string{})
	require.True(t, ok)
	require.Eventually(t, func() bool { return len(notes.Recipients()) > 0 }, 5*time.Second, 20*time.Millisecond, "the proposer is told")
	assert.Equal(t, []string{h.finder}, notes.Recipients())
	assert.Equal(t, name+" wrote the wording you suggested", notes.All()[0].Title)
	assert.Equal(t, "It is in ui.json now.", notes.All()[0].Body)
	assert.Contains(t, notes.All()[0].LinkURL, "/p/"+h.projID+"/s/main/at/ui.json?block="+h.blockID)
	h.s.tellProposers(h.ownerID, settled[0].ID, got)
	assert.Len(t, notes.Recipients(), 1, "an event delivered again tells nobody twice")

	// Somebody who still has it on their screen reads who wrote it.
	c, answer := spCtx(h.wsID, h.projID, same.ID, platauth.PermEditSource|platauth.PermViewContent, h.ownerID, `{"decision":"approve"}`)
	require.NoError(t, h.s.HandleDecideSourceProposal(c))
	assert.Equal(t, http.StatusConflict, answer.Code)
	assert.Contains(t, answer.Body.String(), name+" has already written this wording")
}

// notifies gives the harness a notification store, and reads who was told.
func (h *approvalHarness) notifies(t *testing.T) *notified.Reader {
	t.Helper()
	pg, ok := h.s.ContentStore.(*bstore.PostgresStore)
	require.True(t, ok)
	h.s.NotificationDispatcher = event.NewNotificationDispatcher(h.s.EventBus, bstore.NewNotificationStore(pg.SQLDB()), nil, h.s.resolveNotificationTargets)
	t.Cleanup(h.s.NotificationDispatcher.Close)
	return notified.In(t, pg.SQLDB())
}

// Another wording leaves a proposal to a person, who reads the text as it is
// now. The proposal is settled once the text has its wording, whatever the text
// said in between.
func TestSourceProposal_WaitsWhileTheTextSaysSomethingElse(t *testing.T) {
	h := newApprovalHarness(t)
	p := h.reword(t, bstore.SourceProposalTextFix, "Hello there")
	editAsPerson(t, h.s, h.projID, h.blockID, "", textContent("Hi"))
	assert.Equal(t, bstore.SourceProposalOpen, h.status(t, p))
	editAsPerson(t, h.s, h.projID, h.blockID, "", textContent("Hello there"))
	assert.Equal(t, bstore.SourceProposalSettled, h.status(t, p))
}

// Approving a suggestion whose wording the text already has, written before a
// write settled anything, settles it: the approver reads that the text has it,
// its task closes, and who proposed it is told. A wording the text does not
// have is still refused over a changed text.
func TestSourceProposal_ApprovingAWordingTheTextHasSettlesIt(t *testing.T) {
	h := newApprovalHarness(t)
	h.s.recordSourceApprovalLapses()
	editAsPerson(t, h.s, h.projID, h.blockID, "", textContent("Hello there"))
	decide := func(p *bstore.ProposedSourceChange) *httptest.ResponseRecorder {
		c, rec := spCtx(h.wsID, h.projID, p.ID, platauth.PermEditSource|platauth.PermViewContent, h.ownerID, `{"decision":"approve"}`)
		require.NoError(t, h.s.HandleDecideSourceProposal(c))
		return rec
	}
	old := func(kind bstore.SourceProposalKind, text string) *bstore.ProposedSourceChange {
		p := &bstore.ProposedSourceChange{
			WorkspaceID: h.wsID, ProjectID: h.projID, Stream: "main", ItemName: "ui.json", BlockID: h.blockID,
			Kind: kind, OriginalSource: "Hello", ProposedSource: text, FinderUser: h.finder,
		}
		require.NoError(t, h.s.SourceProposalStore.Create(t.Context(), p))
		return p
	}
	written, other := old(bstore.SourceProposalTextFix, "Hello there"), old(bstore.SourceProposalTextFix, "Hi there")
	dnt := old(bstore.SourceProposalMarkDNT, "Hello there")
	taskOpen := h.openTask(t, written)
	notes := h.notifies(t)
	revision := h.revision(t)

	for range 2 { // the second is somebody who still has it on their screen
		rec := decide(written)
		assert.Equal(t, http.StatusConflict, rec.Code)
		assert.JSONEq(t, `{"error":"the text already has this wording"}`, rec.Body.String())
	}
	got, err := h.s.SourceProposalStore.Get(t.Context(), written.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.SourceProposalSettled, got.Status)
	assert.Equal(t, "system", got.DecidedBy, "the approver did not write the wording")
	assert.Equal(t, revision, h.revision(t), "the text stays as it is")

	settled := h.events.wait(t, platev.EventSourceProposalSettled, 1)
	require.Len(t, settled, 1)
	assert.Equal(t, written.ID, settled[0].Data["proposal_id"])
	assert.Equal(t, revision, settled[0].Data["current"])
	require.Eventually(t, func() bool { return !taskOpen() }, 5*time.Second, 20*time.Millisecond, "the settled proposal's task closes")
	require.Eventually(t, func() bool { return len(notes.Recipients()) > 0 }, 5*time.Second, 20*time.Millisecond, "the proposer is told")
	assert.Equal(t, []string{h.finder}, notes.Recipients())
	assert.Equal(t, "Somebody wrote the wording you suggested", notes.All()[0].Title)

	for _, p := range []*bstore.ProposedSourceChange{other, dnt} {
		assert.Equal(t, http.StatusConflict, decide(p).Code)
		assert.Equal(t, bstore.SourceProposalOpen, h.status(t, p), "what it asks for is still to decide")
	}
}

// Both lists tell which proposals can't be approved any more, and why. A
// proposal whose wording the text already has is closed: its proposer is told
// that the text has it, and no text changes.
func TestSourceProposal_OutdatedInTheLists(t *testing.T) {
	h := newApprovalHarness(t)
	h.s.recordSourceApprovalLapses()
	editAsPerson(t, h.s, h.projID, h.blockID, "", textContent("Hi there"))
	filed := func(kind bstore.SourceProposalKind, block, was, text string) *bstore.ProposedSourceChange {
		p := &bstore.ProposedSourceChange{
			WorkspaceID: h.wsID, ProjectID: h.projID, Stream: "main", ItemName: "ui.json", BlockID: block,
			Kind: kind, OriginalSource: was, ProposedSource: text, FinderUser: h.finder,
		}
		require.NoError(t, h.s.SourceProposalStore.Create(t.Context(), p))
		return p
	}
	fix, dnt := bstore.SourceProposalTextFix, bstore.SourceProposalMarkDNT
	written := filed(fix, h.blockID, "Hello", "Hi there")
	want := map[string]string{
		filed(fix, h.blockID, "Hi there", "Hi you").ID: "",
		filed(dnt, h.blockID, "Hi there", "").ID:       "",
		filed(fix, h.blockID, "Hello", "Hey").ID:       proposalTextChanged,
		filed(dnt, h.blockID, "Hello", "").ID:          proposalTextChanged,
		written.ID:                                     proposalTextWritten,
		filed(fix, "removed", "Hello", "Hey").ID:       proposalTextGone,
		// A proposed approval lapses when its text changes.
		filed(bstore.SourceProposalApprove, "removed", "Hello", "").ID: "",
	}

	perms := platauth.PermEditSource | platauth.PermViewContent
	c, rec := spCtx(h.wsID, h.projID, "", perms, h.ownerID, "")
	require.NoError(t, h.s.HandleListSourceProposals(c))
	var list struct {
		Proposals []OpenSourceProposal `json:"proposals"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	got := map[string]string{}
	for _, p := range list.Proposals {
		assert.NotEmpty(t, p.Kind, "the fields of the proposal stay beside it")
		got[p.ID] = p.Outdated
	}
	assert.Equal(t, want, got)

	kinds := []bstore.SourceProposalKind{fix, dnt, bstore.SourceProposalApprove}
	proj, err := h.s.ContentStore.GetProject(t.Context(), h.projID)
	require.NoError(t, err)
	rows, err := h.s.sourceSection(&queueProject{Project: proj, stream: "main"}, kinds, h.ownerID).read(t.Context(), nil, 100)
	require.NoError(t, err)
	got = map[string]string{}
	for _, row := range rows {
		got[row.entry.ID] = row.entry.Outdated
	}
	assert.Equal(t, want, got)

	notes, revision := h.notifies(t), h.revision(t)
	decide := func(id, decision string) *httptest.ResponseRecorder {
		c, rec := spCtx(h.wsID, h.projID, id, perms, h.ownerID, `{"decision":"`+decision+`"}`)
		require.NoError(t, h.s.HandleDecideSourceProposal(c))
		return rec
	}
	for id, why := range want {
		if why != proposalTextWritten {
			assert.Contains(t, []int{http.StatusConflict, http.StatusBadRequest}, decide(id, "close").Code)
			assert.Equal(t, bstore.SourceProposalOpen, h.status(t, &bstore.ProposedSourceChange{ID: id}))
		}
	}
	assert.Empty(t, notes.Recipients())
	closed := decide(written.ID, "close")
	assert.Equal(t, http.StatusOK, closed.Code, closed.Body.String())
	assert.Equal(t, bstore.SourceProposalSettled, h.status(t, written))
	assert.Equal(t, revision, h.revision(t), "the text stays as it is")
	require.Eventually(t, func() bool { return len(notes.Recipients()) > 0 }, 5*time.Second, 20*time.Millisecond, "the proposer is told")
	assert.Equal(t, "Somebody wrote the wording you suggested", notes.All()[0].Title)
	assert.Equal(t, http.StatusConflict, decide(written.ID, "close").Code, "it is closed once")
}

// The member who proposed a change is told of an approval and of a rejection,
// with the reason somebody gave. Nobody is told of their own answer, and a tool
// or a member who may no longer open the text is not told either.
func TestSourceProposal_TheProposerIsToldTheAnswer(t *testing.T) {
	h := newApprovalHarness(t)
	notes := h.notifies(t)
	name, ok := h.s.memberName(t.Context(), h.ownerID, map[string]string{})
	require.True(t, ok)
	decide := func(p *bstore.ProposedSourceChange, body string) {
		c, rec := spCtx(h.wsID, h.projID, p.ID, platauth.PermEditSource|platauth.PermViewContent, h.ownerID, body)
		require.NoError(t, h.s.HandleDecideSourceProposal(c))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	decide(h.reword(t, bstore.SourceProposalTextFix, "Hey"), `{"decision":"reject","reason":"We say hello."}`)
	decide(h.reword(t, bstore.SourceProposalTextFix, "Hello there"), `{"decision":"approve"}`)
	for _, nobody := range []string{h.ownerID, "tool/claude-code", "somebody-who-left"} {
		p := h.reword(t, bstore.SourceProposalTextFix, "Hello you")
		p.FinderUser, p.Status = nobody, bstore.SourceProposalApproved
		h.s.tellProposers(h.ownerID, "", p)
	}

	require.Equal(t, []string{h.finder, h.finder}, notes.Recipients())
	assert.Equal(t, "Your suggested change was rejected", notes.All()[0].Title)
	assert.Equal(t, name+" rejected your change to ui.json. We say hello.", notes.All()[0].Body)
	assert.Equal(t, "Your suggested change was approved", notes.All()[1].Title)
	assert.Equal(t, h.ownerID, notes.All()[1].ActorID)
}

// Approving a proposal settles the others that ask for the same wording. The
// one approved keeps the decision and its reason, and no write settles it.
func TestSourceProposal_ApprovalSettlesTheSameWording(t *testing.T) {
	h := newApprovalHarness(t)
	first := h.reword(t, bstore.SourceProposalTextFix, "Hello there")
	second := h.reword(t, bstore.SourceProposalTextFix, "Hello there")

	c, rec := spCtx(h.wsID, h.projID, first.ID, platauth.PermEditSource|platauth.PermViewContent, h.ownerID, `{"decision":"approve","reason":"Friendlier"}`)
	require.NoError(t, h.s.HandleDecideSourceProposal(c))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	got, err := h.s.SourceProposalStore.Get(t.Context(), first.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.SourceProposalApproved, got.Status)
	assert.Equal(t, "Friendlier", got.DecisionReason)
	assert.Equal(t, bstore.SourceProposalSettled, h.status(t, second))
	settled := h.events.wait(t, platev.EventSourceProposalSettled, 1)
	require.Len(t, settled, 1)
	assert.Equal(t, second.ID, settled[0].Data["proposal_id"])
}

// An approval and what it asks for are written together. When the write fails
// after both were changed, the text, the approval of the source and the
// do-not-translate list stay as they were, the proposal is still open, nobody
// is told, and the same approval succeeds later.
func TestSourceProposal_AnApprovalThatIsNotWrittenLeavesItOpen(t *testing.T) {
	for _, kind := range []bstore.SourceProposalKind{bstore.SourceProposalTextFix, bstore.SourceProposalMarkDNT, bstore.SourceProposalApprove} {
		t.Run(string(kind), func(t *testing.T) {
			h := newApprovalHarness(t)
			db := h.s.ContentStore.(*bstore.PostgresStore).SQLDB()
			lists := bstore.NewReviewQueueStore(db)
			p := h.propose(t, h.finder, h.revision(t), false)
			wording := "Hello"
			if kind != bstore.SourceProposalApprove {
				wording = "Hello there"
				p = h.reword(t, kind, wording)
			}
			approve := func() (*httptest.ResponseRecorder, error) {
				c, rec := spCtx(h.wsID, h.projID, p.ID, platauth.PermEditSource|platauth.PermReview|platauth.PermViewContent, h.ownerID,
					`{"decision":"approve","reason":"Clearer"}`)
				return rec, h.s.HandleDecideSourceProposal(c)
			}
			kept := func() []string {
				entries, err := lists.ListDNTEntries(t.Context(), h.projID)
				require.NoError(t, err)
				var out []string
				for _, e := range entries {
					out = append(out, e.Text)
				}
				return out
			}
			notes := h.notifies(t)

			// The first trigger is deferred, so the write fails as it commits,
			// after the block and the proposal were changed. The second takes
			// back no approval, as a server that stopped takes none back.
			_, err := db.ExecContext(t.Context(), `
				CREATE FUNCTION server_stopped() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN RAISE EXCEPTION 'the server stopped here'; END $$;
				CREATE CONSTRAINT TRIGGER server_stopped AFTER UPDATE ON blocks
				DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION server_stopped();
				CREATE TRIGGER server_stopped BEFORE UPDATE ON proposed_source_changes
				FOR EACH ROW WHEN (OLD.status = 'approved') EXECUTE FUNCTION server_stopped()`)
			require.NoError(t, err)

			// An error the handler returns is answered as a server error.
			if rec, err := approve(); err == nil {
				assert.GreaterOrEqual(t, rec.Code, http.StatusInternalServerError, rec.Body.String())
			}
			got, err := h.s.SourceProposalStore.Get(t.Context(), p.ID)
			require.NoError(t, err)
			assert.Equal(t, bstore.SourceProposalOpen, got.Status)
			assert.Empty(t, got.DecidedBy)
			assert.Equal(t, "Hello", h.stored(t).Block.SourceText())
			assert.NotEqual(t, model.SourceStatusEstablished, sourceStatusOf(h.stored(t).Block))
			assert.Empty(t, kept())
			assert.Empty(t, notes.Recipients())

			_, err = db.ExecContext(t.Context(), `DROP TRIGGER server_stopped ON blocks`)
			require.NoError(t, err)
			rec, err := approve()
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			got, err = h.s.SourceProposalStore.Get(t.Context(), p.ID)
			require.NoError(t, err)
			assert.Equal(t, bstore.SourceProposalApproved, got.Status)
			assert.Equal(t, h.ownerID, got.DecidedBy)
			assert.Equal(t, "Clearer", got.DecisionReason)
			assert.NotNil(t, got.DecidedAt)
			assert.Equal(t, wording, h.stored(t).Block.SourceText())
			if kind == bstore.SourceProposalMarkDNT {
				assert.Equal(t, []string{wording}, kept())
			}
		})
	}
}

// A proposal that marks the text as it reads writes no new wording, and its
// approval is recorded all the same.
func TestSourceProposal_AMarkOfTheTextAsItReadsIsApproved(t *testing.T) {
	h := newApprovalHarness(t)
	p := h.reword(t, bstore.SourceProposalMarkDNT, "Hello")
	c, rec := spCtx(h.wsID, h.projID, p.ID, platauth.PermEditSource|platauth.PermViewContent, h.ownerID, `{"decision":"approve"}`)
	require.NoError(t, h.s.HandleDecideSourceProposal(c))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, bstore.SourceProposalApproved, h.status(t, p))
	entries, err := bstore.NewReviewQueueStore(h.s.ContentStore.(*bstore.PostgresStore).SQLDB()).ListDNTEntries(t.Context(), h.projID)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "Hello", entries[0].Text)
}

// A proposal carries the codes of the text it rewords. One that lost a code is
// refused when it is made, for its approval would take the code out of the
// document.
func TestSourceProposal_KeepsTheCodesOfTheText(t *testing.T) {
	s, wsID, ownerID := newRecheckHarness(t)
	bold := func(text string) []model.Run {
		return []model.Run{
			{Text: &model.TextRun{Text: "Pick a "}},
			{PcOpen: &model.PcOpenRun{ID: "1", Type: "fmt:bold", Data: "<b>"}},
			{Text: &model.TextRun{Text: text}},
			{PcClose: &model.PcCloseRun{ID: "1", Type: "fmt:bold", Data: "</b>"}},
		}
	}
	text := &model.Block{ID: "b1", Translatable: true}
	text.SetSourceRuns(bold("colour"))
	accent := &model.Block{ID: "b2", Translatable: true}
	accent.SetSourceRuns([]model.Run{
		{Text: &model.TextRun{Text: "Caf"}},
		{Ph: &model.PlaceholderRun{ID: "1", Type: "code:entity", Data: "&eacute;", Equiv: "é"}},
	})
	counted := &model.Block{ID: "b3", Translatable: true}
	counted.SetSourceRuns([]model.Run{{Plural: &model.PluralRun{Pivot: "n", Forms: map[model.PluralForm][]model.Run{
		model.PluralOther: {{Text: &model.TextRun{Text: "colours"}}},
	}}}})
	projID, ids := seedMultiLocaleProject(t, s, wsID, []*model.Block{text, accent, counted})

	propose := func(t *testing.T, block, kind, proposed string) (*httptest.ResponseRecorder, bstore.ProposedSourceChange) {
		body, err := json.Marshal(CreateSourceProposalRequest{BlockID: ids[block], ItemName: "ui.json", ProposedSource: proposed, Kind: kind})
		require.NoError(t, err)
		c, rec := spCtx(wsID, projID, "", platauth.PermReview|platauth.PermViewContent, "reviewer-1", string(body))
		require.NoError(t, s.HandleCreateSourceProposal(c))
		var p bstore.ProposedSourceChange
		if rec.Code == http.StatusCreated {
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &p))
		}
		return rec, p
	}

	for name, tc := range map[string]struct{ block, proposed, want string }{
		"the plain words":          {"Pick a colour", "Pick a color", "formatting or a variable of this block would be lost"},
		"one half of a pair":       {"Pick a colour", `Pick a <x id="1"/>color`, "formatting or a variable of this block would be lost"},
		"the text as it reads":     {"Pick a colour", `Pick a <x id="1"/>colour<x id="/1"/>`, "identical"},
		"the same words, no codes": {"Pick a colour", "Pick a colour", "identical"},
		"a text with forms":        {"colours", "colors", "a form for each number or case"},
	} {
		t.Run(name, func(t *testing.T) {
			rec, _ := propose(t, tc.block, "text-fix", tc.proposed)
			assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
			assert.Contains(t, rec.Body.String(), tc.want)
		})
	}

	t.Run("a form of a text with forms", func(t *testing.T) {
		word := "colors"
		code, out := proposeChanges(t, s, wsID, projID, platauth.PermReview|platauth.PermViewContent, change.Set{Ops: []change.Op{{
			Kind: change.KindSetContent, At: at("ui.json", ids["colours"], ""), IfMatch: change.AnyRevision,
			Body: &change.SetContent{Path: model.RunPath{{Kind: model.StepIndex}, {Kind: model.StepPlural, PluralForm: model.PluralOther}}, Text: &word},
		}}})
		require.Equal(t, http.StatusOK, code)
		assert.Empty(t, out.Proposals)
		require.Len(t, out.Refused, 1)
		assert.Contains(t, out.Refused[0].Error.Message, "a form for each number or case")
	})

	t.Run("a character may go", func(t *testing.T) {
		rec, _ := propose(t, accent.SourceText(), "text-fix", "Coffee")
		assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	})

	t.Run("a mark of the text as it reads keeps the codes and lists the words", func(t *testing.T) {
		rec, p := propose(t, "Pick a colour", "mark-dnt", "Pick a colour")
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		c, decided := spCtx(wsID, projID, p.ID, platauth.PermEditSource|platauth.PermViewContent, ownerID, `{"decision":"approve"}`)
		require.NoError(t, s.HandleDecideSourceProposal(c))
		require.Equal(t, http.StatusOK, decided.Code, decided.Body.String())
		sb, err := s.ContentStore.GetBlock(t.Context(), projID, "main", ids["Pick a colour"])
		require.NoError(t, err)
		assert.Equal(t, `Pick a <x id="1"/>colour<x id="/1"/>`, model.RunsEditText(sb.Block.SourceRuns()))
		entries, err := bstore.NewReviewQueueStore(s.ContentStore.(*bstore.PostgresStore).SQLDB()).ListDNTEntries(t.Context(), projID)
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, "Pick a colour", entries[0].Text)
	})

	t.Run("an approved wording keeps the codes", func(t *testing.T) {
		rec, p := propose(t, "Pick a colour", "text-fix", `Pick a <x id="1"/>color<x id="/1"/>`)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		c, decided := spCtx(wsID, projID, p.ID, platauth.PermEditSource|platauth.PermViewContent, ownerID, `{"decision":"approve"}`)
		require.NoError(t, s.HandleDecideSourceProposal(c))
		require.Equal(t, http.StatusOK, decided.Code, decided.Body.String())
		sb, err := s.ContentStore.GetBlock(t.Context(), projID, "main", ids["Pick a colour"])
		require.NoError(t, err)
		assert.Equal(t, bold("color"), sb.Block.SourceRuns())
	})
}

// An approval and a rejection race. Exactly one wins, and a rejected wording
// is never written.
func TestSourceProposal_ApproveAndRejectRaceToOneOutcome(t *testing.T) {
	h := newApprovalHarness(t)
	p := h.reword(t, bstore.SourceProposalTextFix, "Hello there")
	codes := make([]int, 2)
	var wg sync.WaitGroup
	for i, body := range []string{`{"decision":"approve"}`, `{"decision":"reject"}`} {
		wg.Go(func() {
			c, rec := spCtx(h.wsID, h.projID, p.ID, platauth.PermEditSource|platauth.PermViewContent, h.ownerID, body)
			_ = h.s.HandleDecideSourceProposal(c)
			codes[i] = rec.Code
		})
	}
	wg.Wait()
	if codes[0] == http.StatusOK {
		assert.Equal(t, http.StatusConflict, codes[1])
		assert.Equal(t, bstore.SourceProposalApproved, h.status(t, p))
		assert.Equal(t, "Hello there", h.stored(t).Block.SourceText())
		return
	}
	assert.Equal(t, []int{http.StatusConflict, http.StatusOK}, codes)
	assert.Equal(t, bstore.SourceProposalRejected, h.status(t, p))
	assert.Equal(t, "Hello", h.stored(t).Block.SourceText())
}
