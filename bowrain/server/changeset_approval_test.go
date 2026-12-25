package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// proposedEdit is an edit as a client adds it to a change-set.
type proposedEdit struct {
	Op      knowledge.OpType `json:"op"`
	Payload any              `json:"payload"`
}

// drafted has the owner propose the edits in a change-set, which stays a draft.
func (p *proposedOn) drafted(t *testing.T, edits ...proposedEdit) string {
	t.Helper()
	var cs knowledge.ChangeSet
	p.ask(t, pOwner, p.f, http.MethodPost, "/changesets", map[string]any{"name": "terms"}, &cs)
	for _, edit := range edits {
		p.ask(t, pOwner, p.f, http.MethodPost, "/changesets/"+cs.ID+"/ops", edit, nil)
	}
	return cs.ID
}

// sentForReview has the owner propose the edits in a change-set and send it for
// review.
func (p *proposedOn) sentForReview(t *testing.T, edits ...proposedEdit) string {
	t.Helper()
	id := p.drafted(t, edits...)
	p.ask(t, pOwner, p.f, http.MethodPost, "/changesets/"+id+"/submit", nil, nil)
	return id
}

// forbidden has the owner send a change for review that forbids another word
// for the term alert, which is governed.
func (p *proposedOn) forbidden(t *testing.T, word string) string {
	t.Helper()
	return p.sentForReview(t, forbids(p.cid, word))
}

func forbids(concept, word string) proposedEdit {
	return proposedEdit{knowledge.OpTermAdd, knowledge.TermAddPayload{
		ConceptID: concept, Term: termtypes.Term{Text: word, Locale: "en", Status: model.TermForbidden},
	}}
}

// holds reports whether the term alert has the word in force.
func (p *proposedOn) holds(t *testing.T, word string) bool {
	t.Helper()
	cp, _, _, err := p.tb.GetConceptAt(t.Context(), p.cid)
	require.NoError(t, err)
	return slices.ContainsFunc(cp.Terms, func(term termtypes.Term) bool { return term.Text == word })
}

func (p *proposedOn) change(t *testing.T, who principalKind, id string) (out ChangeSetDetailResponse) {
	t.Helper()
	p.ask(t, who, p.f, http.MethodGet, "/changesets/"+id, nil, &out)
	return out
}

// queuedChange is the change-set in who's queue, nil when it is not there.
func (p *proposedOn) queuedChange(t *testing.T, who principalKind, id string) *queueEntry {
	t.Helper()
	var q queueResponse
	p.ask(t, who, p.f, http.MethodGet, "/review/queue", nil, &q)
	if i := slices.IndexFunc(q.Entries, func(e queueEntry) bool { return e.Kind == queueChange && e.ID == id }); i >= 0 {
		return &q.Entries[i]
	}
	return nil
}

// verdictAnswer is the answer to a verdict or a merge.
type verdictAnswer struct {
	ErrorResponse
	status int
}

func (p *proposedOn) act(t *testing.T, who principalKind, id, act string) (out verdictAnswer) {
	t.Helper()
	var body ReviewRequest
	if act == "approve" {
		body = p.shown(t, id)
	}
	status, raw := p.send(t, who, p.f, http.MethodPost, "/api/v1/test/changesets/"+id+"/"+act, body)
	if status >= 300 {
		require.NoError(t, json.Unmarshal(raw, &out.ErrorResponse), string(raw))
	}
	out.status = status
	return out
}

func (p *proposedOn) approve(t *testing.T, who principalKind, id string) verdictAnswer {
	t.Helper()
	return p.act(t, who, id, "approve")
}

func (p *proposedOn) nameOf(t *testing.T, projectID string) string {
	t.Helper()
	project, err := p.s.ContentStore.GetProject(t.Context(), projectID)
	require.NoError(t, err)
	return project.Name
}

// The change to a term that waits for review is approved, and merged, by a
// member who may make it: in every project the term applies in, and in its
// region.
func TestApproval_AsksWhereTheTermApplies(t *testing.T) {
	for name, tc := range map[string]struct {
		point platauth.CoordinateFilter
		// here and there are the region the admin manages in project A, whose
		// log holds the change, and in project B, where the term applies too.
		here, there platauth.CoordinateFilter
		both        bool
		approves    bool
	}{
		"no limit":                               {point: globexRegion, approves: true},
		"in the region":                          {point: acmeRegion, here: acmeRegion, approves: true},
		"in another":                             {point: globexRegion, here: acmeRegion},
		"in both projects, limited in the other": {point: globexRegion, there: acmeRegion, both: true},
	} {
		for _, way := range []string{"approved", "approved in the change-set", "merged"} {
			if way == "merged" && tc.both {
				continue // whoever sends a term of both projects is the only one to merge it here
			}
			t.Run(name+"/"+way, func(t *testing.T) {
				env, f := writerEnv(t)
				held := banned("c-mx-approve", "mx waitword")
				held.ScopeToPoint("", tc.point)
				if tc.both {
					plain := termtypes.Concept{ID: held.ID, Terms: []termtypes.Term{{Text: "mx waitword", Locale: "en", Status: model.TermApproved}}}
					plain.ScopeToPoint("", tc.point)
					accepted, raw := env.pushOps(t, pOwner, f, f.B, "mxowner", newOp(t)(projector.TermsWrite(f.KeyB, time.Now(), projector.Origin{By: "apply"}, projector.TermsChange{PutConcepts: []termtypes.Concept{plain}})))
					require.True(t, accepted, raw)
				}
				sender := pOwner
				if way == "merged" {
					sender = pManager
				}
				op, waits := pushWaiting(t, env, f, sender, held)
				if way == "merged" {
					env.ask(t, pOwner, f, http.MethodPost, "/changesets/"+waits.ChangesetID+"/approve", env.shown(t, waits.ChangesetID), nil)
				}
				env.manages(t, matrixAdmin, f.A, tc.here)
				env.manages(t, matrixAdmin, f.B, tc.there)

				var status int
				var refused ErrorResponse
				code := map[string]string{
					"approved": keepRefusedNoPermission, "approved in the change-set": codeApprovesOther, "merged": codeMergeSuggests,
				}[way]
				if way == "approved" {
					status, refused = keepShown(t, env, f, pAdmin, op, shownOf(t, waitingSuggestion(t, env, f, pAdmin, op)))
				} else {
					act := map[string]string{"approved in the change-set": "/approve", "merged": "/merge"}[way]
					var raw []byte
					status, raw = env.send(t, pAdmin, f, http.MethodPost, "/api/v1/test/changesets/"+waits.ChangesetID+act, env.shown(t, waits.ChangesetID))
					if status != http.StatusOK {
						require.NoError(t, json.Unmarshal(raw, &refused))
					}
				}
				if tc.approves {
					assert.Less(t, status, 300, refused.Error)
					if way == "approved in the change-set" {
						return
					}
					assert.EqualValues(t, model.TermForbidden, env.termStatus(t, held.ID))
					return
				}
				assert.Equal(t, http.StatusForbidden, status)
				assert.Equal(t, code, refused.Code)
				assert.NotEqual(t, string(model.TermForbidden), env.termStatus(t, held.ID))
				stillWaits(t, env, f, op)
				cs, err := env.s.KnowledgeStore.GetChangeSet(t.Context(), "test-ws", waits.ChangesetID)
				require.NoError(t, err)
				want := knowledge.ChangeSetInReview
				if way == "merged" {
					want = knowledge.ChangeSetApproved
				}
				assert.Equal(t, want, cs.Status)
			})
		}
	}
}

// Whoever approves a change-set may make each of its edits themselves.
func TestApproval_OfAChangeSetAsksForEachTerm(t *testing.T) {
	definition := "a sentence that warns early"
	at := func(id string, region platauth.CoordinateFilter) termtypes.Concept {
		c := termtypes.Concept{ID: id, Definition: definition}
		c.ScopeToPoint("", region)
		return c
	}
	joins := func(a, b string) termtypes.ConceptRelation {
		return termtypes.ConceptRelation{ID: "r-mx-region", SourceID: a, TargetID: b, RelationType: graph.LabelRelated}
	}
	rival := termtypes.Term{Text: "warner", Locale: "en", Status: model.TermApproved, CompetitorTerm: true,
		Validity: &graph.Validity{Tags: map[string]string{"market": "dach"}}}
	adds := func(a, _ string) any { return knowledge.TermAddPayload{ConceptID: a, Term: rival} }
	updates := func(a, _ string) any {
		return knowledge.TermUpdatePayload{ConceptID: a, Locale: "en", Text: "alert", Term: rival}
	}
	removes := func(a, _ string) any {
		return knowledge.TermRemovePayload{ConceptID: a, Locale: "en", Text: "alert", From: model.TermApproved}
	}
	replaces := func(a, s string) termtypes.ConceptRelation {
		return termtypes.ConceptRelation{ID: "r-mx-region", SourceID: s, TargetID: a, RelationType: graph.LabelReplacedBy}
	}
	unreplaces := func(a, s string) any {
		rel := replaces(a, s)
		return knowledge.RelationRemovePayload{RelationID: rel.ID, Relation: &rel}
	}
	unlinks := func(string, string) any { return knowledge.RelationRemovePayload{RelationID: "r-mx-region"} }
	for name, tc := range map[string]struct {
		// alert is where the term alert is. The term siren is in the region.
		alert platauth.CoordinateFilter
		op    knowledge.OpType
		// edit is the edit of alert, and linked the link between it and siren
		// that is there before.
		edit   func(alert, siren string) any
		linked bool
		// replaced makes siren replaced by alert before.
		replaced bool
		approves bool
		// gone is an edit of something the workspace no longer holds.
		gone bool
	}{
		"an edit in the region": {alert: acmeRegion, op: knowledge.OpConceptUpdate, edit: func(a, _ string) any { return knowledge.ConceptUpdatePayload{ConceptID: a, Definition: &definition} }, approves: true},
		"an edit in another":    {alert: globexRegion, op: knowledge.OpConceptUpdate, edit: func(a, _ string) any { return knowledge.ConceptUpdatePayload{ConceptID: a, Definition: &definition} }},
		"an edit out of the region": {alert: acmeRegion, op: knowledge.OpConceptUpdate, edit: func(a, _ string) any {
			return knowledge.ConceptUpdatePayload{ConceptID: a, Properties: at(a, globexRegion).Properties}
		}},
		"a new term in the region":         {alert: acmeRegion, op: knowledge.OpConceptCreate, edit: func(string, string) any { return knowledge.ConceptCreatePayload{Concept: at("c-mx-made", acmeRegion)} }, approves: true},
		"a new term, of the workspace":     {alert: acmeRegion, op: knowledge.OpConceptCreate, edit: func(string, string) any { return knowledge.ConceptCreatePayload{Concept: at("c-mx-made", nil)} }},
		"a link in the region":             {alert: acmeRegion, op: knowledge.OpRelationAdd, edit: func(a, s string) any { return knowledge.RelationAddPayload{Relation: joins(a, s)} }, approves: true},
		"a link into another":              {alert: globexRegion, op: knowledge.OpRelationAdd, edit: func(a, s string) any { return knowledge.RelationAddPayload{Relation: joins(s, a)} }},
		"a rival's word in the region":     {alert: acmeRegion, op: knowledge.OpTermAdd, edit: adds, approves: true},
		"a rival's word in another":        {alert: globexRegion, op: knowledge.OpTermAdd, edit: adds},
		"a changed word in the region":     {alert: acmeRegion, op: knowledge.OpTermUpdate, edit: updates, approves: true},
		"a changed word in another":        {alert: globexRegion, op: knowledge.OpTermUpdate, edit: updates},
		"a removed word in the region":     {alert: acmeRegion, op: knowledge.OpTermRemove, edit: removes, approves: true},
		"a removed word in another":        {alert: globexRegion, op: knowledge.OpTermRemove, edit: removes},
		"a removed link in the region":     {alert: acmeRegion, op: knowledge.OpRelationRemove, linked: true, edit: unlinks, approves: true},
		"a removed link into another":      {alert: globexRegion, op: knowledge.OpRelationRemove, linked: true, edit: unlinks},
		"a replacement ends in the region": {alert: acmeRegion, op: knowledge.OpRelationRemove, replaced: true, edit: unreplaces, approves: true},
		"a replacement by another ends":    {alert: globexRegion, op: knowledge.OpRelationRemove, replaced: true, edit: unreplaces},
		"a removed link, gone since": {alert: acmeRegion, op: knowledge.OpRelationRemove, gone: true, edit: func(string, string) any {
			return knowledge.RelationRemovePayload{RelationID: "r-mx-none"}
		}},
		"a deleted term, gone since": {alert: acmeRegion, op: knowledge.OpTermRemove, gone: true, edit: func(string, string) any {
			return knowledge.TermRemovePayload{ConceptID: "c-mx-none", Locale: "en", Text: "none"}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
			p.scopeTo(t, tc.alert)
			siren := addTerm(t, p.matrixEnv, p.f, pOwner, "", "mx siren", "a loud alert")
			(&proposedOn{matrixEnv: p.matrixEnv, f: p.f, tb: p.tb, cid: siren}).scopeTo(t, acmeRegion)
			if tc.linked {
				require.NoError(t, p.tb.AddRelation(p.asOwner(t), joins(p.cid, siren)))
			}
			if tc.replaced {
				require.NoError(t, p.tb.AddRelation(p.asOwner(t), replaces(p.cid, siren)))
			}
			id := p.sentForReview(t, proposedEdit{tc.op, tc.edit(p.cid, siren)})
			p.limitedTo(t, acmeRegion)

			// The page and the queue say the same as the answer.
			assert.Equal(t, tc.approves, p.change(t, pAdmin, id).Approval.May)
			assert.Equal(t, tc.approves, p.queuedChange(t, pAdmin, id) != nil)
			assert.Equal(t, !tc.approves, p.change(t, pOwner, id).SoloReview, "the owner approves alone what nobody else may")

			// Whoever may not is told who does, and then the owner may.
			who, owner := p.approve(t, pAdmin, id), p.approve(t, pOwner, id)
			if tc.approves {
				assert.Equal(t, http.StatusOK, who.status, who.Error)
				merged := p.act(t, pAdmin, id, "merge")
				assert.Equal(t, http.StatusOK, merged.status, merged.Error)
				return
			}
			assert.Equal(t, http.StatusForbidden, who.status)
			assert.Equal(t, codeApprovesOther, who.Code)
			assert.Contains(t, who.Error, "a member who manages these terms in "+p.nameOf(t, p.f.A)+", "+p.nameOf(t, p.f.B))
			assert.Equal(t, http.StatusOK, owner.status, owner.Error)
			reviews := p.change(t, pOwner, id).Reviews
			require.Len(t, reviews, 1)
			assert.Equal(t, knowledge.BasisSoloOwner, reviews[0].Basis)
			if !tc.gone {
				merged := p.act(t, pAdmin, id, "merge")
				assert.Equal(t, http.StatusForbidden, merged.status)
				assert.Equal(t, codeMergeSuggests, merged.Code)
			}
		})
	}
}

// An edit whose type is unknown here, or that cannot be read, is approved by
// nobody and rejected by nobody. Its author withdraws it.
func TestApproval_OfAnEditThatCannotBeRead(t *testing.T) {
	for name, op := range map[string]knowledge.ChangeSetOp{
		"an unknown type": {Op: "term.move", Payload: json.RawMessage(`{"concept_id":"c-mx-any"}`)},
		"another shape":   {Op: knowledge.OpTermUpdate, Payload: json.RawMessage(`{"concept_id":7}`)},
	} {
		t.Run(name, func(t *testing.T) {
			p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
			id := p.drafted(t)
			op.WorkspaceID, op.ChangesetID, op.CreatedBy = "test-ws", id, matrixOwner
			require.NoError(t, p.s.KnowledgeStore.AppendOp(t.Context(), &op))
			p.ask(t, pOwner, p.f, http.MethodPost, "/changesets/"+id+"/submit", nil, nil)

			assert.False(t, p.change(t, pAdmin, id).Approval.May)
			assert.Nil(t, p.queuedChange(t, pAdmin, id))
			for _, who := range []principalKind{pAdmin, pOwner} {
				for _, act := range []string{"approve", "reject"} {
					refused := p.act(t, who, id, act)
					assert.Equal(t, http.StatusConflict, refused.status, "%v %s", who, act)
					assert.Equal(t, codeChangeSetUnread, refused.Code, "%v %s", who, act)
				}
			}
			assert.GreaterOrEqual(t, p.act(t, pOwner, id, "merge").status, 400)
			assert.Equal(t, http.StatusForbidden, p.act(t, pAdmin, id, "abandon").status)
			assert.Equal(t, knowledge.ChangeSetInReview, p.change(t, pOwner, id).Status)
			assert.Equal(t, http.StatusOK, p.act(t, pOwner, id, "abandon").status)
		})
	}
}

// anotherTerm is a term of the workspace beside the term alert, in a region.
func (p *proposedOn) anotherTerm(t *testing.T, text string, region platauth.CoordinateFilter) string {
	t.Helper()
	id := addTerm(t, p.matrixEnv, p.f, pOwner, "", text, "a loud alert")
	(&proposedOn{matrixEnv: p.matrixEnv, f: p.f, tb: p.tb, cid: id}).scopeTo(t, region)
	return id
}

// The owner approves alone what no other reviewer may approve, edit by edit.
// With an edit that another may approve beside one that nobody else may, the
// owner is asked to split the change, in words that name the term.
func TestApproval_OfTheOwnerAloneAsksForEachEdit(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	p.scopeTo(t, acmeRegion)
	siren := p.anotherTerm(t, "mx siren", globexRegion)
	inside, outside := forbids(p.cid, "mx klaxon"), forbids(siren, "mx hooter")
	id := p.sentForReview(t, inside, outside)
	p.limitedTo(t, acmeRegion)

	// The reviewer of one brand does not approve it, and the owner not alone.
	assert.Nil(t, p.queuedChange(t, pAdmin, id))
	assert.Equal(t, codeApprovesOther, p.approve(t, pAdmin, id).Code)
	entry := p.queuedChange(t, pOwner, id)
	require.NotNil(t, entry)
	assert.True(t, entry.Own)
	cs := p.change(t, pOwner, id)
	assert.False(t, cs.SoloReview)
	require.NotNil(t, cs.Split)
	assert.Equal(t, changeSplit{Terms: []string{"alert"}}, *cs.Split)
	assert.Nil(t, p.change(t, pAdmin, id).Split, "its author splits it")
	refused := p.approve(t, pOwner, id)
	assert.Equal(t, http.StatusForbidden, refused.status)
	assert.Equal(t, codeSplitChange, refused.Code)
	assert.Equal(t, "another member can approve the edits of “alert”, but not the whole change; send those edits separately", refused.Error)
	assert.Equal(t, http.StatusConflict, p.act(t, pOwner, id, "merge").status, "nobody approved it")

	// Withdrawn, it is sent in two: each part has one member who approves it.
	require.Equal(t, http.StatusOK, p.act(t, pOwner, id, "abandon").status)
	id = p.drafted(t, inside, outside)
	assert.NotNil(t, p.change(t, pOwner, id).Split, "the draft says it before it is sent")
	p.ask(t, pOwner, p.f, http.MethodDelete, "/changesets/"+id+"/ops/1", nil, nil)
	assert.Nil(t, p.change(t, pOwner, id).Split)
	p.ask(t, pOwner, p.f, http.MethodPost, "/changesets/"+id+"/submit", nil, nil)
	assert.Equal(t, knowledge.ChangeSetMerged, p.change(t, pOwner, id).Status, "nobody else may approve this part")
	part := p.sentForReview(t, inside)
	assert.Equal(t, http.StatusForbidden, p.approve(t, pOwner, part).status)
	assert.Equal(t, http.StatusOK, p.approve(t, pAdmin, part).status)
}

// Whoever may approve a change-set may reject or abandon it, and so may the
// member who wrote all of it, by withdrawing it. Nobody else takes it from the
// member who decides it.
func TestApproval_ARejectionAsksTheSame(t *testing.T) {
	for name, tc := range map[string]struct {
		regions []platauth.CoordinateFilter
		decides bool
	}{
		"in the region":  {[]platauth.CoordinateFilter{acmeRegion}, true},
		"in another":     {[]platauth.CoordinateFilter{globexRegion}, false},
		"in one of each": {[]platauth.CoordinateFilter{acmeRegion, globexRegion}, false},
	} {
		for act, ended := range map[string]knowledge.ChangeSetStatus{"reject": knowledge.ChangeSetDraft, "abandon": knowledge.ChangeSetAbandoned} {
			for _, approved := range []bool{false, true} {
				if approved && act == "reject" {
					continue // it is in review no more
				}
				t.Run(fmt.Sprintf("%s, %s, approved %t", name, act, approved), func(t *testing.T) {
					p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
					var edits []proposedEdit
					for _, region := range tc.regions {
						edits = append(edits, forbids(p.anotherTerm(t, "mx "+region["brand"], region), "mx klaxon"))
					}
					id, waits := p.sentForReview(t, edits...), knowledge.ChangeSetInReview
					if approved {
						require.Equal(t, http.StatusOK, p.approve(t, pAdmin, id).status)
						waits = knowledge.ChangeSetApproved
					}
					p.limitedTo(t, acmeRegion)

					assert.Equal(t, tc.decides, p.change(t, pAdmin, id).MayWithdraw)
					assert.True(t, p.change(t, pOwner, id).MayWithdraw, "its author withdraws it")
					answer := p.act(t, pAdmin, id, act)
					if tc.decides {
						require.Equal(t, http.StatusOK, answer.status, answer.Error)
						assert.Equal(t, ended, p.change(t, pOwner, id).Status)
						return
					}
					assert.Equal(t, http.StatusForbidden, answer.status)
					if act == "reject" {
						assert.Equal(t, codeApprovesOther, answer.Code)
						assert.Contains(t, answer.Error, "a member who manages these terms in "+p.nameOf(t, p.f.A)+", "+p.nameOf(t, p.f.B))
					} else {
						assert.Equal(t, admission.ErrMayNotWithdraw.Error(), answer.Error)
					}
					cs := p.change(t, pOwner, id)
					assert.Equal(t, waits, cs.Status)
					assert.Len(t, cs.Reviews, map[bool]int{false: 0, true: 1}[approved], "a refused verdict is not recorded")
					assert.Equal(t, http.StatusOK, p.act(t, pOwner, id, "abandon").status)
				})
			}
		}
	}
}

// Who manages every term of a change and does not review neither rejects nor
// withdraws what another sent, and withdraws what they sent themselves.
func TestApproval_AMemberWhoDoesNotReviewEndsOnlyTheirOwn(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	id := p.forbidden(t, "mx klaxon")
	var own knowledge.ChangeSet
	p.ask(t, pAdmin, p.f, http.MethodPost, "/changesets", map[string]any{"name": "terms"}, &own)
	p.ask(t, pAdmin, p.f, http.MethodPost, "/changesets/"+own.ID+"/ops", forbids(p.cid, "mx hooter"), nil)
	p.ask(t, pAdmin, p.f, http.MethodPost, "/changesets/"+own.ID+"/submit", nil, nil)
	perms := platauth.DefaultPermissionsForRole(platauth.RoleAdmin).Permissions
	require.NoError(t, p.s.AuthStore.SetWorkspaceRoleOverride(t.Context(), "test-ws", platauth.RoleAdmin, perms&^platauth.PermManageVoice))

	assert.False(t, p.change(t, pAdmin, id).MayWithdraw)
	for _, act := range []string{"reject", "abandon"} {
		assert.Equal(t, http.StatusForbidden, p.act(t, pAdmin, id, act).status, act)
	}
	assert.Equal(t, knowledge.ChangeSetInReview, p.change(t, pOwner, id).Status)
	assert.True(t, p.change(t, pAdmin, own.ID).MayWithdraw)
	assert.Equal(t, http.StatusOK, p.act(t, pAdmin, own.ID, "abandon").status)
}

// A change-set that two members wrote is withdrawn by one who may approve all
// of it, although neither approves what they wrote. A draft is open to
// everybody who manages terms.
func TestApproval_AChangeOfTwoAuthorsIsWithdrawn(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	p.scopeTo(t, acmeRegion)
	siren := p.anotherTerm(t, "mx siren", globexRegion)
	both := func() string {
		t.Helper()
		id := p.drafted(t, forbids(p.cid, "mx klaxon"))
		p.ask(t, pAdmin, p.f, http.MethodPost, "/changesets/"+id+"/ops", forbids(siren, "mx hooter"), nil)
		return id
	}
	draft, sent := both(), both()
	p.ask(t, pOwner, p.f, http.MethodPost, "/changesets/"+sent+"/submit", nil, nil)
	p.limitedTo(t, acmeRegion)

	for _, who := range []principalKind{pOwner, pAdmin} {
		assert.Equal(t, http.StatusForbidden, p.approve(t, who, sent).status)
		assert.Equal(t, http.StatusForbidden, p.act(t, who, sent, "reject").status)
	}
	assert.False(t, p.change(t, pAdmin, sent).MayWithdraw)
	assert.Equal(t, http.StatusForbidden, p.act(t, pAdmin, sent, "abandon").status)
	assert.True(t, p.change(t, pOwner, sent).MayWithdraw)
	assert.Equal(t, http.StatusOK, p.act(t, pOwner, sent, "abandon").status)
	assert.False(t, p.change(t, pOwner, sent).MayWithdraw, "it is closed")

	assert.True(t, p.change(t, pAdmin, draft).MayWithdraw)
	assert.Equal(t, http.StatusOK, p.act(t, pAdmin, draft, "abandon").status)
}

// A change-set is a member's own when they, or a tool for them, wrote every
// part of it and sent every change that it releases.
func TestApproval_WhoWroteAllOfAChange(t *testing.T) {
	env, f := writerEnv(t)
	_, waits := pushWaiting(t, env, f, pOwner, banned("c-mx-own", "mx ownword"))
	stored, err := env.s.KnowledgeStore.GetChangeSet(t.Context(), "test-ws", waits.ChangesetID)
	require.NoError(t, err)
	opPtrs, err := env.s.KnowledgeStore.ListOps(t.Context(), "test-ws", waits.ChangesetID)
	require.NoError(t, err)
	release := changeSetOpValues(opPtrs)
	byTool := knowledge.ChangeSet{CreatedBy: "tool/scan"}
	byTool.ProposeFromPush(f.A, matrixOwner)
	edit := func(by string) knowledge.ChangeSetOp {
		return knowledge.ChangeSetOp{Op: knowledge.OpTermAdd, CreatedBy: by}
	}
	for name, tc := range map[string]struct {
		cs   knowledge.ChangeSet
		ops  []knowledge.ChangeSetOp
		user string
		all  bool
	}{
		"what they pushed":             {*stored, release, matrixOwner, true},
		"what another pushed":          {*stored, release, matrixAdmin, false},
		"what a tool pushed for them":  {byTool, []knowledge.ChangeSetOp{edit("tool/scan")}, matrixOwner, true},
		"what a tool pushed for other": {byTool, []knowledge.ChangeSetOp{edit("tool/scan")}, matrixAdmin, false},
		"an edit of another":           {knowledge.ChangeSet{CreatedBy: matrixAdmin}, []knowledge.ChangeSetOp{edit(matrixAdmin), edit(matrixOwner)}, matrixAdmin, false},
		"a change sent by another":     {knowledge.ChangeSet{CreatedBy: matrixAdmin}, release[:1:1], matrixAdmin, false},
		"nobody":                       {knowledge.ChangeSet{}, nil, "", false},
	} {
		ops := slices.Clone(tc.ops)
		if name == "a change sent by another" {
			ops[0].CreatedBy = matrixAdmin
		}
		all, err := env.s.wroteAll(t.Context(), tc.cs, ops, tc.user)
		require.NoError(t, err)
		assert.Equal(t, tc.all, all, name)
	}
}

// A verdict on what a push sent for review follows the region too, on the
// change's page and wherever its rule or its term is decided. A member who may
// not decide it leaves it with its reviewer.
func TestApproval_ARejectionOfAPushAsksTheSame(t *testing.T) {
	for brand, decides := range map[string]bool{"acme": true, "globex": false} {
		open := func(t *testing.T, env *matrixEnv) string {
			t.Helper()
			sets, err := env.s.KnowledgeStore.ListOpenChanges(t.Context(), "test-ws")
			require.NoError(t, err)
			require.Len(t, sets, 1)
			return sets[0].ID
		}
		settled := func(t *testing.T, env *matrixEnv, f *matrixFixture, id string) {
			t.Helper()
			_, _, waiting, err := env.s.projectWaiting(t.Context(), f.A)
			require.NoError(t, err)
			assert.Equal(t, decides, len(waiting) == 0)
			if !decides {
				assert.Equal(t, knowledge.ChangeSetInReview, (&proposedOn{matrixEnv: env, f: f}).change(t, pOwner, id).Status)
			}
		}
		for _, act := range []string{"reject", "abandon"} {
			t.Run(brand+", "+act, func(t *testing.T) {
				env, f := writerEnv(t)
				p := &proposedOn{matrixEnv: env, f: f}
				env.waitingRule(t, f, pManager, brand)
				p.limitedTo(t, acmeRegion)
				id := open(t, env)
				assert.Equal(t, decides, p.change(t, pAdmin, id).MayWithdraw)
				assert.Equal(t, map[bool]int{true: http.StatusOK, false: http.StatusForbidden}[decides], p.act(t, pAdmin, id, act).status)
				settled(t, env, f, id)
			})
		}
		for how, answer := range answersOnARule {
			if how == "kept on Decide" {
				continue
			}
			t.Run(brand+", "+how, func(t *testing.T) {
				env, f := writerEnv(t)
				rule := env.waitingRule(t, f, pManager, brand)
				(&proposedOn{matrixEnv: env, f: f}).limitedTo(t, acmeRegion)
				id := open(t, env)
				got := answer(t, env, f, pAdmin, rule)
				require.Equal(t, http.StatusOK, got.status, got.body)
				assert.Equal(t, decides, len(got.proposedBy) == 0, "the answer names whose change still waits")
				settled(t, env, f, id)
			})
		}
		t.Run(brand+", a dropped term", func(t *testing.T) {
			env, f := writerEnv(t)
			p := &proposedOn{matrixEnv: env, f: f}
			held := banned("c-mx-drop", "mx dropword")
			held.ScopeToPoint("", platauth.CoordinateFilter{"brand": brand})
			op, _ := pushWaiting(t, env, f, pManager, held)
			p.limitedTo(t, acmeRegion)
			id := open(t, env)
			status, _ := p.answerByRoute(t, pAdmin, op, "drop")
			assert.Equal(t, map[bool]int{true: http.StatusNoContent, false: http.StatusAccepted}[decides], status)
			settled(t, env, f, id)
		})
	}
}

// An answer to a rule decides the terms that wait to carry it out as well, in
// every project they apply in.
func TestApproval_AnAnswerToARuleDecidesItsTermsEverywhere(t *testing.T) {
	for how, answer := range answersOnARule {
		if how == "kept on Decide" {
			continue
		}
		for name, tc := range map[string]struct {
			there   platauth.CoordinateFilter
			decides bool
		}{"no limit in the other project": {nil, true}, "another brand in the other project": {globexRegion, false}} {
			t.Run(how+", "+name, func(t *testing.T) {
				p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
				p.scopeTo(t, acmeRegion)
				env, f := p.matrixEnv, p.f
				d, rule := recordRule(t, f.KeyA, payloadActor(pOwner), "mx-rule-terms")
				accepted, raw := env.pushOps(t, pOwner, f, f.A, pushedWriter(pOwner), desktopOps(t, d, f.KeyA)...)
				require.True(t, accepted, raw)
				carries, _, _, err := p.tb.GetConceptAt(t.Context(), p.cid)
				require.NoError(t, err)
				carries.Terms = append(carries.Terms, termtypes.Term{Text: "mx-rule-terms", Locale: "en", Status: model.TermForbidden})
				op := newOp(t)(projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: projector.OriginKeep, Cause: rule.ID},
					projector.TermsChange{PutConcepts: []termtypes.Concept{carries}}))
				accepted, raw = env.pushOps(t, pOwner, f, f.A, pushedWriter(pOwner), op)
				require.True(t, accepted, raw)
				stillWaits(t, env, f, op.ID)
				env.manages(t, matrixAdmin, f.A, nil)
				env.manages(t, matrixAdmin, f.B, tc.there)

				got := answer(t, env, f, pAdmin, rule.ID)
				require.Equal(t, http.StatusOK, got.status, got.body)
				_, _, waiting, err := env.s.projectWaiting(t.Context(), f.A)
				require.NoError(t, err)
				assert.Equal(t, tc.decides, len(waiting) == 0)
				assert.Equal(t, tc.decides, len(got.proposedBy) == 0)
			})
		}
	}
}

// Whoever waits for the lock of the workspace's terms holds a connection, so a
// verdict and a merge read what they need from the pool before they take it.
func TestApproval_NeedsNoSecondConnectionUnderTheLock(t *testing.T) {
	env, f := writerEnv(t)
	p := &proposedOn{matrixEnv: env, f: f}
	p.limitedTo(t, nil)
	pushed := func(who principalKind, word string) string {
		t.Helper()
		_, waits := pushWaiting(t, env, f, who, banned("c-"+word, "mx "+word))
		return waits.ChangesetID
	}
	within := func(what string, want int, act ...func() verdictAnswer) {
		t.Helper()
		answers := make(chan verdictAnswer, len(act))
		for _, act := range act {
			go func() { answers <- act() }()
		}
		for range act {
			select {
			case answer := <-answers:
				assert.Equal(t, want, answer.status, "%s: %s", what, answer.Error)
			case <-time.After(30 * time.Second):
				require.FailNow(t, what+" waits for a connection")
			}
		}
	}
	moved := pushed(pManager, "siren")
	require.Equal(t, http.StatusOK, p.approve(t, pAdmin, moved).status)
	env.decidedMeanwhile(t, f, profile.TermRule{Replacement: "mx siren"})
	first, second := pushed(pManager, "klaxon"), pushed(pOwner, "hooter")
	taken := func() {
		t.Helper()
		conn, err := env.cs.DB().Conn(t.Context())
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
	}
	for range env.cs.DB().Stats().MaxOpenConnections - 2 {
		taken()
	}
	within("two approvals at once", http.StatusOK,
		func() verdictAnswer { return p.approve(t, pAdmin, first) },
		func() verdictAnswer { return p.approve(t, pAdmin, second) })

	// Somebody who waits for the lock holds the other connection throughout.
	taken()
	within("a merge", http.StatusOK, func() verdictAnswer { return p.act(t, pAdmin, first, "merge") })
	third := pushed(pOwner, "whistle")
	within("a merge that is sent back", http.StatusConflict, func() verdictAnswer { return p.act(t, pAdmin, moved, "merge") })
	within("an approval", http.StatusOK, func() verdictAnswer { return p.approve(t, pAdmin, third) })
	within("a withdrawal", http.StatusOK, func() verdictAnswer { return p.act(t, pOwner, third, "abandon") })
	fourth := pushed(pManager, "buzzer")
	within("a rejection", http.StatusOK, func() verdictAnswer { return p.act(t, pAdmin, fourth, "reject") })
}

// A field of another operation, which the merge does not read, has no part in
// who approves an edit.
func TestApproval_AFieldTheMergeIgnoresHasNoPart(t *testing.T) {
	var elsewhere termtypes.Concept
	elsewhere.ScopeToPoint("", globexRegion)
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	p.scopeTo(t, acmeRegion)
	p.limitedTo(t, acmeRegion)
	id := p.sentForReview(t, proposedEdit{knowledge.OpTermAdd, map[string]any{
		"concept_id": p.cid, "term": map[string]any{"text": "mx klaxon", "locale": "en", "status": model.TermForbidden},
		"concept": map[string]any{"id": "c-mx-none"}, "properties": elsewhere.Properties, "relation_id": "r-mx-none",
	}})
	assert.False(t, p.change(t, pOwner, id).SoloReview)
	assert.Equal(t, http.StatusForbidden, p.approve(t, pOwner, id).status)
	who := p.approve(t, pAdmin, id)
	assert.Equal(t, http.StatusOK, who.status, who.Error)
}

// What another reviewer may approve of a push is told apart operation by
// operation, and once they have decided it the owner approves the rest.
func TestApproval_OfAPushThatHoldsBoth(t *testing.T) {
	env, f := writerEnv(t)
	p := &proposedOn{matrixEnv: env, f: f}
	inside, _ := env.waitingRule(t, f, pOwner, "acme"), env.waitingRule(t, f, pOwner, "globex")
	p.decidersIn(t, acmeRegion)
	open := func() string {
		t.Helper()
		sets, err := env.s.KnowledgeStore.ListOpenChanges(t.Context(), "test-ws")
		require.NoError(t, err)
		require.Len(t, sets, 1)
		return sets[0].ID
	}
	id := open()
	cs := p.change(t, pOwner, id)
	assert.False(t, cs.SoloReview)
	require.NotNil(t, cs.Split)
	assert.Equal(t, changeSplit{Terms: []string{"mx-region-wait-acme"}}, *cs.Split)
	assert.Equal(t, codeSplitChange, p.approve(t, pOwner, id).Code)

	card := deckCardWhere(t, deckAs(t, env, f, pAdmin), func(c contextDeckCard) bool { return c.Item.ID == inside })
	status, body := keepAs(t, env, f, pAdmin, card)
	require.Equal(t, http.StatusOK, status, body)
	rest := p.approve(t, pOwner, open())
	assert.Equal(t, http.StatusOK, rest.status, rest.Error)
}

// waitingRule has who push a keep of a term rule at a brand, which waits for
// review, and returns the rule's id.
func (env *matrixEnv) waitingRule(t *testing.T, f *matrixFixture, who principalKind, brand string) string {
	t.Helper()
	d, actor := newDesktop(t, f.KeyA), optypes.Actor{Kind: optypes.ActorPerson, Name: payloadActor(who)}
	ledger := contextop.NewLedger(d.ws, nil)
	rule, err := ledger.Append(t.Context(), contextop.Record{
		Project: f.KeyA, Actor: actor, Kind: contextop.KindObserve,
		Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &profile.TermRule{Term: "mx-region-wait-" + brand, Replacement: "use"}},
		Scope:   contextop.Scope{Coordinates: map[string]string{"brand": brand}},
	})
	require.NoError(t, err)
	_, err = ledger.Append(t.Context(), contextop.Record{Project: f.KeyA, Actor: actor, Kind: contextop.KindKeep, Target: rule.ID, Scope: rule.Scope})
	require.NoError(t, err)
	accepted, raw := env.pushOps(t, who, f, f.A, pushedWriter(who), desktopOps(t, d, f.KeyA)...)
	require.True(t, accepted, raw)
	return rule.ID
}

// The deck offers the approval of a decision that waits to a member who may
// make it.
func TestApproval_TheDeckAsksForTheRegion(t *testing.T) {
	for brand, offered := range map[string]bool{"acme": true, "globex": false} {
		t.Run(brand, func(t *testing.T) {
			env, f := writerEnv(t)
			rule := env.waitingRule(t, f, pManager, brand)
			env.manages(t, matrixAdmin, f.A, acmeRegion)

			card := deckCardWhere(t, deckAs(t, env, f, pAdmin), func(c contextDeckCard) bool { return c.Item.ID == rule })
			require.NotNil(t, card.Approval)
			assert.Equal(t, offered, slices.Contains(card.Actions, deckActionKeep))
			if !offered {
				assert.Equal(t, keepRefusedNoPermission, card.KeepRefused)
			}
		})
	}
}

// An approval rests on what its approver decides. When a term of the change
// moves out of their region, the merge puts nothing in force and the change
// waits for an approval again.
func TestApproval_EndsWhenATermMovesOutOfTheRegion(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	p.scopeTo(t, acmeRegion)
	id := p.forbidden(t, "mx klaxon")
	p.limitedTo(t, acmeRegion)
	require.Equal(t, http.StatusForbidden, p.approve(t, pOwner, id).status, "the member who decides the term approves what the owner wrote")
	require.Equal(t, http.StatusOK, p.approve(t, pAdmin, id).status)

	p.scopeTo(t, globexRegion)
	merged := p.act(t, pOwner, id, "merge")
	assert.Equal(t, http.StatusConflict, merged.status)
	assert.Equal(t, codeApprovalLapsed, merged.Code)
	assert.Equal(t, errApprovalLapsed.Error(), merged.Error)
	assert.False(t, p.holds(t, "mx klaxon"))
	cs := p.change(t, pOwner, id)
	assert.Equal(t, knowledge.ChangeSetInReview, cs.Status)
	assert.True(t, cs.SoloReview)

	// Nobody else decides the term now, so the owner approves it alone.
	entry := p.queuedChange(t, pOwner, id)
	require.NotNil(t, entry)
	assert.False(t, entry.Own)
	require.Equal(t, http.StatusOK, p.approve(t, pOwner, id).status)
	require.Equal(t, http.StatusOK, p.act(t, pOwner, id, "merge").status)
	assert.True(t, p.holds(t, "mx klaxon"))
}

// An approval holds while its approver may still review. When they may not, or
// left the workspace, the merge puts nothing in force and the change waits for
// an approval again.
func TestApproval_EndsWithTheRightToReview(t *testing.T) {
	for name, ends := range map[string]func(t *testing.T, p *proposedOn){
		"the approver reviews no longer": func(t *testing.T, p *proposedOn) {
			perms := platauth.DefaultPermissionsForRole(platauth.RoleAdmin).Permissions
			require.True(t, perms.Has(platauth.PermManageTerms|platauth.PermManageVoice))
			require.NoError(t, p.s.AuthStore.SetWorkspaceRoleOverride(t.Context(), "test-ws", platauth.RoleAdmin, perms&^platauth.PermManageVoice))
		},
		"the approver left": func(t *testing.T, p *proposedOn) {
			require.NoError(t, p.s.AuthStore.RemoveMember(t.Context(), "test-ws", matrixAdmin, platauth.WorkspaceRoles))
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
			id := p.forbidden(t, "mx klaxon")
			// The approver keeps the terms of both projects throughout.
			p.limitedTo(t, nil)
			require.Equal(t, http.StatusOK, p.approve(t, pAdmin, id).status)

			ends(t, p)
			merged := p.act(t, pOwner, id, "merge")
			assert.Equal(t, http.StatusConflict, merged.status)
			assert.Equal(t, codeApprovalLapsed, merged.Code)
			assert.False(t, p.holds(t, "mx klaxon"))
			assert.Equal(t, knowledge.ChangeSetInReview, p.change(t, pOwner, id).Status)
		})
	}
}

// Within the region of its approver a term moves without ending the approval.
func TestApproval_HoldsWhileItsApproverDecides(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	p.scopeTo(t, acmeRegion)
	id := p.forbidden(t, "mx klaxon")
	require.Equal(t, http.StatusOK, p.approve(t, pAdmin, id).status)
	p.scopeTo(t, globexRegion)
	assert.Equal(t, http.StatusOK, p.act(t, pOwner, id, "merge").status)
	assert.True(t, p.holds(t, "mx klaxon"))
}

// The owner approves their own change alone only while no other member could:
// one who decides every term of it is enough to ask them.
func TestApproval_AnotherMemberWhoCouldIsAsked(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	p.scopeTo(t, globexRegion)
	id := p.forbidden(t, "mx klaxon")
	entry := p.queuedChange(t, pOwner, id)
	require.NotNil(t, entry)
	assert.True(t, entry.Own)
	assert.False(t, p.change(t, pOwner, id).SoloReview)
	refused := p.approve(t, pOwner, id)
	assert.Equal(t, http.StatusForbidden, refused.status)
	assert.Equal(t, "you wrote this change, so another member reviews it", refused.Error)
	assert.Equal(t, http.StatusOK, p.approve(t, pAdmin, id).status)
}

// What a reviewer approved is what merges: a change-set takes no edit while it
// is in review or approved. One that is sent back and edited needs another
// approval, and a verdict given on what it held before is refused.
func TestApproval_AnEditAfterwardsNeedsAnother(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	id := p.forbidden(t, "mx klaxon")
	seen, err := p.s.KnowledgeStore.ListOps(t.Context(), "test-ws", id)
	require.NoError(t, err)
	another := forbids(p.cid, "mx hooter")
	closed := func(status knowledge.ChangeSetStatus) {
		t.Helper()
		require.Equal(t, status, p.change(t, pOwner, id).Status)
		code, _ := p.send(t, pOwner, p.f, http.MethodPost, "/api/v1/test/changesets/"+id+"/ops", another)
		assert.Equal(t, http.StatusConflict, code)
		code, _ = p.send(t, pOwner, p.f, http.MethodDelete, "/api/v1/test/changesets/"+id+"/ops/1", nil)
		assert.Equal(t, http.StatusConflict, code)
		// So does the store, for an edit that read the change-set as a draft.
		require.Error(t, p.s.KnowledgeStore.AppendOp(t.Context(), &knowledge.ChangeSetOp{WorkspaceID: "test-ws", ChangesetID: id, Op: knowledge.OpTermAdd, Payload: seen[0].Payload}))
		require.Error(t, p.s.KnowledgeStore.RemoveOp(t.Context(), "test-ws", id, 1))
		assert.Len(t, p.change(t, pOwner, id).Ops, 1)
	}
	closed(knowledge.ChangeSetInReview)
	require.Equal(t, http.StatusOK, p.act(t, pAdmin, id, "reject").status)
	p.ask(t, pOwner, p.f, http.MethodPost, "/changesets/"+id+"/ops", another, nil)
	p.ask(t, pOwner, p.f, http.MethodPost, "/changesets/"+id+"/submit", nil, nil)

	admin := p.s.memberDecider(t.Context(), "test-ws", matrixAdmin)
	review := &knowledge.ChangeSetReview{WorkspaceID: "test-ws", ChangesetID: id, Reviewer: matrixAdmin, Verdict: knowledge.VerdictApprove}
	require.ErrorIs(t, p.s.reviewChangeSet(t.Context(), "test", admin, seen, review), errChangeSetEdited)
	require.ErrorIs(t, p.s.approvalStands(t.Context(), nil, p.tb, p.s.KnowledgeStore, "test-ws", &mergeApproval{by: admin, ops: seen}, knowledge.ChangeSet{ID: id}), errChangeSetEdited)
	assert.Equal(t, http.StatusConflict, p.act(t, pOwner, id, "merge").status, "nobody approved it")

	require.Equal(t, http.StatusOK, p.approve(t, pAdmin, id).status)
	p.ask(t, pOwner, p.f, http.MethodPost, "/changesets/"+id+"/merge", nil, nil)
	assert.True(t, p.holds(t, "mx hooter"))
}

// A summons goes to the reviewers who may approve the change.
func TestApproval_TheSummonsAsksWhoMayApprove(t *testing.T) {
	for brand, told := range map[string][]string{"acme": {matrixAdmin}, "globex": nil} {
		t.Run(brand, func(t *testing.T) {
			p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
			p.scopeTo(t, platauth.CoordinateFilter{"brand": brand})
			p.limitedTo(t, acmeRegion)
			ops, err := p.s.KnowledgeStore.ListOps(t.Context(), "test-ws", p.forbidden(t, "mx klaxon"))
			require.NoError(t, err)
			assert.ElementsMatch(t, told, p.s.whoApproves(t.Context(), "test-ws", changeSetOpValues(ops), []string{matrixAdmin, matrixManager}))
		})
	}
}

// The owner approves alone from a card what they pushed while another member
// could approve it, once none can: the card says so first, the audit log and the
// feed after.
func TestApproval_TheOwnerAloneFromACard(t *testing.T) {
	for brand, alone := range map[string]bool{"acme": false, "globex": true} {
		t.Run(brand, func(t *testing.T) {
			env, f := writerEnv(t)
			consumeContextEvents(t, env.s)
			events, stop := collectEvents(t, env.s)
			defer stop()
			rule := env.waitingRule(t, f, pOwner, brand)
			(&proposedOn{matrixEnv: env, f: f}).decidersIn(t, acmeRegion)

			open, err := env.s.KnowledgeStore.ListOpenChanges(t.Context(), "test-ws")
			require.NoError(t, err)
			require.Len(t, open, 1)
			entry := (&proposedOn{matrixEnv: env, f: f}).queuedChange(t, pOwner, open[0].ID)
			require.NotNil(t, entry)
			assert.Equal(t, !alone, entry.Own)
			deck := deckAs(t, env, f, pOwner)
			if !alone {
				for _, c := range deck.Cards {
					assert.False(t, c.Item.ID == rule && slices.Contains(c.Actions, deckActionKeep), "another member approves it")
				}
				return
			}
			card := deckCardWhere(t, deck, func(c contextDeckCard) bool { return c.Item.ID == rule })
			status, body := keepAs(t, env, f, pOwner, card)
			assert.Equal(t, contextop.BasisSoloOwner, card.Basis)
			assert.Contains(t, card.Actions, deckActionKeep)
			require.Equal(t, http.StatusOK, status, body)
			require.Eventually(t, func() bool { return len(selfReviews(events)) == 1 }, 2*time.Second, 20*time.Millisecond)
			assert.Equal(t, string(contextop.BasisSoloOwner), selfReviews(events)[0].Data["basis"])
			entries := contextFeed(t, env, f, pOwner)
			require.Len(t, entries, 2)
			assert.True(t, entries[0].ApprovedAlone)
			assert.False(t, entries[1].ApprovedAlone)
		})
	}
}

// The list of a project's suggestions asks the same as the deck: the owner
// approves a decision they sent when no other member may.
func TestApproval_TheOwnerAloneFromTheSuggestions(t *testing.T) {
	for brand, status := range map[string]int{"acme": http.StatusForbidden, "globex": http.StatusNoContent} {
		t.Run(brand, func(t *testing.T) {
			env, f := writerEnv(t)
			held := banned("c-mx-list", "mx listword")
			held.ScopeToPoint("", platauth.CoordinateFilter{"brand": brand})
			op, _ := pushWaiting(t, env, f, pOwner, held)
			(&proposedOn{matrixEnv: env, f: f}).decidersIn(t, acmeRegion)

			answered, refusal := keepShown(t, env, f, pOwner, op, shownOf(t, waitingSuggestion(t, env, f, pOwner, op)))
			assert.Equal(t, status, answered, "%s: %s", refusal.Error, refusal.Message)
		})
	}
}

// Who approves is said with the names of the projects the reader may view, and
// the count of the rest.
func TestApproval_NamesOnlyProjectsTheReaderViews(t *testing.T) {
	env, f := writerEnv(t)
	a, err := env.s.ContentStore.GetProject(t.Context(), f.A)
	require.NoError(t, err)

	who, err := env.s.approvalOf(t.Context(), "test-ws", admission.Approval{Projects: []string{f.A, f.B}},
		func(projectID string) bool { return projectID == f.A })
	require.NoError(t, err)
	assert.Equal(t, []string{a.Name}, who.Projects)
	assert.Equal(t, 1, who.MoreProjects)
	assert.Equal(t, "a member who manages these terms in "+a.Name+" and 1 other project decides this change", who.sentence())
}
