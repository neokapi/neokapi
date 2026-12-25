package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// These tests take the fix a passage's mark carries, as a page does, and send
// it to the route that writes it or to the one that proposes it.

const plansDoc = "docs/plans.md"

// plansProject holds one document whose text and French both use a word its
// terms avoid: "cheap", inside a bold span and again as "Cheap", and "bon
// marché". It returns the project and the key of the first text.
func plansProject(t *testing.T, s *Server, wsID string) (projID, key string) {
	t.Helper()
	ctx := t.Context()
	proj := &platstore.Project{
		Name: "Plans", WorkspaceID: wsID, DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"},
		Properties: map[string]string{"translate_after": "none"},
	}
	require.NoError(t, s.ContentStore.CreateProject(ctx, proj))
	tb, err := s.wsStores.getTerms(ctx, "rc")
	require.NoError(t, err)
	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{ID: "c-affordable", Terms: []termtypes.Term{
		{Text: "affordable", Locale: "en", Status: model.TermPreferred}, {Text: "cheap", Locale: "en", Status: model.TermForbidden},
		{Text: "abordable", Locale: "fr", Status: model.TermPreferred}, {Text: "bon marché", Locale: "fr", Status: model.TermForbidden},
	}}))
	first := &model.Block{ID: "p-1", Translatable: true}
	first.SetSourceRuns([]model.Run{
		model.TextR("The "),
		model.PcOpenR(model.PcOpenRun{ID: "1", Type: "fmt", Data: "<b>", Equiv: "<b>"}),
		model.TextR("cheap"),
		model.PcCloseR(model.PcCloseRun{ID: "1", Type: "fmt", Data: "</b>", Equiv: "</b>"}),
		model.TextR(" plan, see "),
		model.PhR(model.PlaceholderRun{ID: "2", Type: "var", Data: "{link}", Equiv: "{link}"}),
		model.TextR(". Cheap for all."),
	})
	first.SetTargetText("fr", "Le plan bon marché.")
	second := model.NewBlock("p-2", "Nothing here.")
	second.SetTargetText("fr", "Un plan bon marché, vraiment bon marché.")
	require.NoError(t, s.ContentStore.StoreItem(ctx, proj.ID, "main", &platstore.Item{Name: plansDoc, Format: "markdown", ItemType: "file"}))
	require.NoError(t, s.ContentStore.StoreBlocksForItem(ctx, proj.ID, "main", plansDoc, []*model.Block{first, second}))
	require.NoError(t, s.ContentStore.SetBlockOrder(ctx, proj.ID, "main", plansDoc, []string{"p-1", "p-2"}))
	return proj.ID, plansBlock(t, s, proj.ID, "p-1").SourceID
}

func plansBlock(t *testing.T, s *Server, projID, sourceID string) *venue.StoredBlock {
	t.Helper()
	rows, err := s.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: projID, Stream: "main", ItemName: plansDoc})
	require.NoError(t, err)
	for _, sb := range rows {
		if sb.SourceID == sourceID {
			return sb
		}
	}
	require.Fail(t, "no block "+sourceID)
	return nil
}

// fixesIn are the fixes of the marks on one edition of the document.
func fixesIn(t *testing.T, s *Server, wsID, projID, edition string) []change.Op {
	t.Helper()
	p := readPassage(t, s, wsID, projID, passage.Request{Ref: addressOf(plansDoc, "", edition), Extent: passage.ExtentDocument})
	var out []change.Op
	for _, m := range p.Marks {
		if m.Fix != nil && m.Ref.Edition == addressOf("", "", edition).Edition {
			assert.Equal(t, passage.MarkTerm, m.Kind)
			assert.NotEmpty(t, m.Suggestion)
			out = append(out, *m.Fix)
		}
	}
	return out
}

func proposeChanges(t *testing.T, s *Server, wsID, projID string, perms platauth.Permission, set change.Set) (int, ProposedChanges) {
	t.Helper()
	body, err := json.Marshal(set)
	require.NoError(t, err)
	c, rec := changesContext(t, projID, changeCaller{user: "reviewer", perms: perms, ws: wsID}, body)
	atAddress(c, "rc")
	if err := s.HandleProposeChanges(c); err != nil {
		require.ErrorIs(t, err, errAccessDenied)
		return rec.Code, ProposedChanges{}
	}
	var out ProposedChanges
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	return rec.Code, out
}

// A mark's fix is a change set's operation as it is: it writes the words the
// rule asks for in place of those marked, and each inline code stays. The
// translation is left behind, and the document is marked for drafting.
func TestPassageFix_IsWrittenAsItIs(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, key := plansProject(t, s, wsID)
	fixes := fixesIn(t, s, wsID, projID, "")
	require.Len(t, fixes, 2)

	editor := changeCaller{user: "editor", perms: platauth.PermViewContent | platauth.PermEditSource, ws: wsID}
	rec, res := sendChanges(t, s, projID, editor, change.Set{Ops: fixes[:1]})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, res.Ops[0].Invalidates, change.Invalidation{Edition: "fr", Reason: change.ReasonBasisMoved})
	assert.Equal(t, `The <x id="1"/>affordable<x id="/1"/> plan, see <x id="2/"/>. Cheap for all.`, model.RunsPlaceholderText(plansBlock(t, s, projID, key).Block.SourceRuns()))

	work, _, err := s.ConvergenceRunStore.ReadWork(t.Context(), projID, "main", 10)
	require.NoError(t, err)
	require.Len(t, work, 1)
	assert.Equal(t, plansDoc, work[0].Item)
	assert.Equal(t, bstore.WorkDraft, work[0].Kind)

	// The other fix was read from the text as it was.
	rec, res = sendChanges(t, s, projID, editor, change.Set{Ops: fixes[1:]})
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, change.CodeStale, res.Ops[0].Error.Code)
	again := fixesIn(t, s, wsID, projID, "")
	require.Len(t, again, 1)
	rec, _ = sendChanges(t, s, projID, editor, change.Set{Ops: again})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, `The <x id="1"/>affordable<x id="/1"/> plan, see <x id="2/"/>. Affordable for all.`, model.RunsPlaceholderText(plansBlock(t, s, projID, key).Block.SourceRuns()))
	assert.Empty(t, fixesIn(t, s, wsID, projID, ""))
}

// An editor who makes the fixes a reviewer proposed settles the proposal with
// the last of them: the text has its exact wording, inline codes with it.
func TestPassageFix_SettlesTheProposalOfTheSameFixes(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, _ := plansProject(t, s, wsID)
	fixes := fixesIn(t, s, wsID, projID, "")
	_, proposed := proposeChanges(t, s, wsID, projID, platauth.PermViewContent|platauth.PermReview, change.Set{Ops: fixes})
	require.Len(t, proposed.Proposals, 1)

	editor := changeCaller{user: "editor", perms: platauth.PermViewContent | platauth.PermEditSource, ws: wsID}
	for _, want := range []bstore.SourceProposalStatus{bstore.SourceProposalOpen, bstore.SourceProposalSettled} {
		rec, _ := sendChanges(t, s, projID, editor, change.Set{Ops: fixesIn(t, s, wsID, projID, "")[:1]})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		p, err := s.SourceProposalStore.Get(t.Context(), proposed.Proposals[0].ID)
		require.NoError(t, err)
		assert.Equal(t, want, p.Status)
	}

	p, err := s.SourceProposalStore.Get(t.Context(), proposed.Proposals[0].ID)
	require.NoError(t, err)
	assert.Equal(t, "editor", p.DecidedBy)
}

// Somebody who may review and not edit proposes the same change set. Nothing
// is written until a source owner approves, and then every code is where it was.
func TestPassageFix_IsProposedByWhoMayNotEdit(t *testing.T) {
	s, wsID, ownerID := newRecheckHarness(t)
	projID, key := plansProject(t, s, wsID)
	fixes := fixesIn(t, s, wsID, projID, "")
	require.Len(t, fixes, 2)
	reviewer := platauth.PermViewContent | platauth.PermReview

	code, _ := proposeChanges(t, s, wsID, projID, platauth.PermViewContent, change.Set{Ops: fixes})
	assert.Equal(t, http.StatusForbidden, code, "a proposal takes the review permission")
	code, _ = proposeChanges(t, s, wsID, projID, platauth.PermReview, change.Set{Ops: fixes})
	assert.Equal(t, http.StatusForbidden, code, "and the content must be the sender's to see")

	code, out := proposeChanges(t, s, wsID, projID, reviewer, change.Set{Note: "We say affordable", Ops: fixes})
	require.Equal(t, http.StatusOK, code)
	require.Len(t, out.Proposals, 1, "one for the block, with both of its changes")
	assert.Empty(t, out.Refused)
	assert.Equal(t, change.Ref{Doc: plansDoc, Block: key}, out.Proposals[0].At)
	assert.Equal(t, `The <x id="1"/>cheap<x id="/1"/> plan, see <x id="2/"/>. Cheap for all.`, model.RunsPlaceholderText(plansBlock(t, s, projID, key).Block.SourceRuns()))

	_, again := proposeChanges(t, s, wsID, projID, reviewer, change.Set{Ops: fixes})
	assert.Equal(t, out, again, "the same wording waits once")

	p, err := s.SourceProposalStore.Get(t.Context(), out.Proposals[0].ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.SourceProposalTextFix, p.Kind)
	assert.Equal(t, "reviewer", p.FinderUser)
	assert.Equal(t, "We say affordable", p.Rationale)
	assert.Equal(t, plansBlock(t, s, projID, key).Block.ID, p.BlockID, "a proposal names the stored block")

	c, rec := spCtx(wsID, projID, p.ID, platauth.PermEditSource, ownerID, `{"decision":"approve"}`)
	require.NoError(t, s.HandleDecideSourceProposal(c))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	runs := plansBlock(t, s, projID, key).Block.SourceRuns()
	assert.Equal(t, `The <x id="1"/>affordable<x id="/1"/> plan, see <x id="2/"/>. Affordable for all.`, model.RunsPlaceholderText(runs))
	assert.Equal(t, "<b>", runs[1].PcOpen.Data)

	// The text has changed since, and a proposal is one of the source.
	code, out = proposeChanges(t, s, wsID, projID, reviewer, change.Set{Ops: fixes[:1]})
	require.Equal(t, http.StatusOK, code)
	require.Len(t, out.Refused, 1)
	assert.Equal(t, change.CodeStale, out.Refused[0].Error.Code)
	code, out = proposeChanges(t, s, wsID, projID, reviewer, change.Set{Ops: fixesIn(t, s, wsID, projID, "fr")})
	require.Equal(t, http.StatusOK, code)
	require.Len(t, out.Refused, 1)
	assert.Equal(t, change.CodeUnsupported, out.Refused[0].Error.Code)
	assert.Empty(t, out.Proposals)
}

// A translator fixes the word in their language. Words that stand twice in a
// translation name no place, so that mark carries no fix.
func TestPassageFix_OfATranslation(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, _ := plansProject(t, s, wsID)
	fixes := fixesIn(t, s, wsID, projID, "fr")
	require.Len(t, fixes, 1)

	rec, _ := sendChanges(t, s, projID, changeCaller{user: "u", perms: platauth.PermViewContent, ws: wsID}, change.Set{Ops: fixes})
	assert.Equal(t, http.StatusForbidden, rec.Code)
	rec, _ = sendChanges(t, s, projID, changeCaller{user: "t", perms: platauth.PermViewContent | platauth.PermTranslate, ws: wsID}, change.Set{Ops: fixes})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "Le plan abordable.", plansBlock(t, s, projID, "p-1").Block.TargetText("fr"))
}

// The source a connector syncs is edited there, so its marks offer no fix, and
// a proposal nobody could approve is refused when it is sent.
func TestPassageFix_NoneWhereTheSourceIsSynced(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, _ := plansProject(t, s, wsID)
	fixes := fixesIn(t, s, wsID, projID, "")
	require.NotEmpty(t, fixes)
	require.Nil(t, readPassage(t, s, wsID, projID, passage.Request{Ref: addressOf(plansDoc, "", ""), Extent: passage.ExtentDocument}).Document.Owner)

	coll := &platstore.Collection{ProjectID: projID, Name: "site", Kind: platstore.CollectionConnected}
	require.NoError(t, s.ContentStore.CreateCollection(t.Context(), coll))
	item, err := s.ContentStore.GetItem(t.Context(), projID, "main", plansDoc)
	require.NoError(t, err)
	item.CollectionID = coll.ID
	require.NoError(t, s.ContentStore.StoreItem(t.Context(), projID, "main", item))

	assert.Empty(t, fixesIn(t, s, wsID, projID, ""))
	assert.Len(t, fixesIn(t, s, wsID, projID, "fr"), 1, "a translation is written here")
	p := readPassage(t, s, wsID, projID, passage.Request{Ref: addressOf(plansDoc, "", ""), Extent: passage.ExtentDocument})
	assert.Equal(t, &passage.Owner{Kind: passage.OwnerConnector}, p.Document.Owner)
	code, out := proposeChanges(t, s, wsID, projID, platauth.PermViewContent|platauth.PermReview, change.Set{Ops: fixes})
	require.Equal(t, http.StatusOK, code)
	require.Len(t, out.Refused, 1)
	assert.Equal(t, change.CodeNotPermitted, out.Refused[0].Error.Code)
}
