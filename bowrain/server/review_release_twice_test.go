package server

import (
	"encoding/json"
	"net/http"
	"path"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// checkout is where a kapi push comes from: a project, and the member who
// pushes.
type checkout struct {
	project string
	key     workspace.ProjectKey
	who     principalKind
}

// sentEdit is one governed edit of a term as kapi sends it: the write in the
// project's context log, and the same edit as an operation of the change the
// push proposes.
type sentEdit struct {
	log projector.TermsChange
	op  knowledge.OpType
	say any
}

// create is the edit that adds a concept.
func create(c termtypes.Concept) sentEdit {
	return sentEdit{projector.TermsChange{PutConcepts: []termtypes.Concept{c}}, knowledge.OpConceptCreate, knowledge.ConceptCreatePayload{Concept: c}}
}

// pushTwice pushes edits from a checkout as kapi does, and returns the
// change-set that waits for review.
func (env *matrixEnv) pushTwice(t *testing.T, f *matrixFixture, at checkout, edits ...sentEdit) *knowledge.ChangeSet {
	t.Helper()
	return env.pushTwiceAfter(t, f, at, nil, "", edits...)
}

// pushTwiceAfter is pushTwice where the checkout's log holds ops before the
// edits, which carry out cause.
func (env *matrixEnv) pushTwiceAfter(t *testing.T, f *matrixFixture, at checkout, ops []workspace.Op, cause string, edits ...sentEdit) *knowledge.ChangeSet {
	t.Helper()
	proposal := &apiclient.TermsProposal{Name: "kapi push", Origin: knowledge.LegacyPushOrigin}
	for _, e := range edits {
		ops = append(ops, newOp(t)(projector.TermsWrite(at.key, time.Now(), projector.Origin{By: "apply", Cause: cause}, e.log)))
		payload, err := json.Marshal(e.say)
		require.NoError(t, err)
		proposal.Ops = append(proposal.Ops, apiclient.ChangeSetOpInput{Op: string(e.op), Payload: payload})
	}
	data, err := workspace.EncodeSegment(ops)
	require.NoError(t, err)
	name := workspace.SegmentName(pushedWriter(at.who), ops[0].ID)
	f.pushed = append(f.pushed, name)
	require.Less(t, env.commit(t, at.who, f, at.project, map[string]any{
		"context_objects": []apiclient.ContextObjectWire{{Name: name, Data: data}},
		"terms":           apiclient.TermsEdits{Proposal: proposal},
	}), 300)
	return env.waitingChange(t, at)
}

// waitingChange is the change-set that a push from a checkout left in review,
// the member's one open change of the project.
func (env *matrixEnv) waitingChange(t *testing.T, at checkout) *knowledge.ChangeSet {
	t.Helper()
	cs := env.openChange(t, at)
	require.NotNil(t, cs, "the push left no change in review")
	return cs
}

// openChange is the member's change-set of the project that is in review, nil
// when there is none.
func (env *matrixEnv) openChange(t *testing.T, at checkout) *knowledge.ChangeSet {
	t.Helper()
	open, err := env.s.KnowledgeStore.ListChangeSets(t.Context(), "test-ws", knowledge.ChangeSetInReview)
	require.NoError(t, err)
	for _, cs := range open {
		in, author, _, ok := knowledge.PushOriginOf(cs.Origin)
		if ok && in == at.project && author == map[principalKind]string{pTranslator: matrixTranslator, pManager: matrixManager, pAdmin: matrixAdmin}[at.who] {
			return cs
		}
	}
	return nil
}

// approveAndMerge approves cs as reviewer and merges it, and returns the
// merge's answer.
func (env *matrixEnv) approveAndMerge(t *testing.T, reviewer principalKind, f *matrixFixture, cs *knowledge.ChangeSet) (int, knowledge.MergeResult) {
	t.Helper()
	path := "/changesets/" + cs.ID
	env.ask(t, reviewer, f, http.MethodPost, path+"/approve", env.shown(t, cs.ID), nil)
	status, raw := env.send(t, reviewer, f, http.MethodPost, "/api/v1/test"+path+"/merge", nil)
	var res knowledge.MergeResult
	require.NoError(t, json.Unmarshal(raw, &res), string(raw))
	return status, res
}

// shown is an approval by somebody who reads a change-set now. changeSet is its
// id, or its address.
func (env *matrixEnv) shown(t *testing.T, changeSet string) ReviewRequest {
	t.Helper()
	ops, err := env.s.KnowledgeStore.ListOps(t.Context(), "test-ws", path.Base(changeSet))
	require.NoError(t, err)
	releases, err := knowledge.LogReleases(changeSetOpValues(ops))
	require.NoError(t, err)
	var req ReviewRequest
	for _, r := range releases {
		req.Shown = append(req.Shown, r.Digest)
	}
	return req
}

// termsWrites counts the writes of terms in project A's context log.
func (env *matrixEnv) termsWrites(t *testing.T, f *matrixFixture) int {
	t.Helper()
	n := 0
	env.logPuts(t, f.A, f.KeyA, func(op workspace.Op) bool {
		if op.Kind == projector.KindTerms {
			n++
		}
		return false
	})
	return n
}

// inForce puts concepts in force in the project of a checkout, pushed and
// merged.
func (env *matrixEnv) inForce(t *testing.T, f *matrixFixture, at checkout, concepts ...termtypes.Concept) {
	t.Helper()
	var edits []sentEdit
	for _, c := range concepts {
		edits = append(edits, create(c))
	}
	status, res := env.approveAndMerge(t, pOwner, f, env.pushTwice(t, f, at, edits...))
	require.Equal(t, http.StatusOK, status, res.Conflicts)
}

// A push names a new term in its log and in the change it proposes. The merge
// puts it in force once, from the log, in the project it was pushed from.
func TestMergeRelease_ANewTerm(t *testing.T) {
	env, f := writerEnv(t)
	at := checkout{f.A, f.KeyA, pManager}
	from := time.Date(2026, 1, 1, 9, 0, 0, 1234, time.FixedZone("", 3600))
	word := termtypes.Concept{ID: "c-tw-new", Definition: "to begin a session", Advisory: true, Terms: []termtypes.Term{
		{Text: "sign in", Locale: "en", Status: model.TermPreferred, Validity: &graph.Validity{ValidFrom: &from}},
		{Text: "log in", Locale: "en", Status: model.TermForbidden, Note: "use: sign in"},
	}}

	cs := env.pushTwice(t, f, at, create(word))
	assert.Empty(t, env.termStatus(t, word.ID), "nothing is in force before the merge")
	before := env.termsWrites(t, f)
	status, res := env.approveAndMerge(t, pAdmin, f, cs)
	require.Equal(t, http.StatusOK, status, res.Conflicts)

	held, _, ok := env.conceptRow(t, word.ID)
	require.True(t, ok)
	assert.Equal(t, []string{f.A}, platstore.ConceptProjects(held))
	assert.True(t, held.Advisory)
	assert.Equal(t, word.Definition, held.Definition)
	assert.True(t, sayTheSame(word, held), "%+v", held)
	assert.Equal(t, before, env.termsWrites(t, f), "the merge writes the term no second time")
	assert.Len(t, res.AppliedOps, 2)
	assert.Equal(t, 1, res.RevisionsCreated)
}

// A checkout that keeps a suggested rule writes its term, so the push brings the
// keep, the term and the proposed change. The merge puts the rule in force with
// the term the checkout wrote, and the server writes it no second time, then or
// when it carries out earlier answers.
func TestMergeRelease_AKeptRuleWithItsTerm(t *testing.T) {
	env, f := writerEnv(t)
	at := checkout{f.A, f.KeyA, pManager}
	d, rule := recordRule(t, f.KeyA, payloadActor(pManager), "utilise")
	_, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), contextop.Record{
		Project: f.KeyA, Actor: optypes.Actor{Kind: optypes.ActorPerson, Name: payloadActor(pManager)}, Kind: contextop.KindKeep, Target: rule.ID,
	})
	require.NoError(t, err)
	change := projector.WithRule(nil, rule, "en", false)
	require.Len(t, change.PutConcepts, 1)
	cs := env.pushTwiceAfter(t, f, at, desktopOps(t, d, f.KeyA), rule.ID, create(change.PutConcepts[0]))
	_, held := env.judges(t, f.A, "utilise")
	require.False(t, held, "the keep waits")
	before := env.termsWrites(t, f)

	status, res := env.approveAndMerge(t, pAdmin, f, cs)
	require.Equal(t, http.StatusOK, status, res.Conflicts)
	assert.Equal(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rule.ID))
	use, held := env.judges(t, f.A, "utilise")
	assert.True(t, held)
	assert.Equal(t, "use", use)
	assert.Equal(t, before, env.termsWrites(t, f))

	env.setUncarried(t, f.A)
	require.True(t, env.s.carryOutPastRules(t.Context(), env.cs))
	assert.Empty(t, env.uncarried(t))
	assert.Equal(t, before, env.termsWrites(t, f))
	assert.False(t, env.asksAbout(t, f, pOwner, "utilise"))
}

// The release can be approved on its own before the change is merged. The term
// is in force from then on, and the change closes with nothing left to merge. A
// change that is still open then merges, as when the server stopped between the
// approval and the closing.
func TestMergeRelease_ATermApprovedOnItsOwn(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		t.Run(map[bool]string{false: "closed", true: "still open"}[stopped], func(t *testing.T) {
			env, f := writerEnv(t)
			cs := env.pushTwice(t, f, checkout{f.A, f.KeyA, pManager}, create(banned("c-tw-own", "ownword")))
			ops, err := env.s.KnowledgeStore.ListOps(t.Context(), "test-ws", cs.ID)
			require.NoError(t, err)
			releases, err := knowledge.LogReleases(changeSetOpValues(ops))
			require.NoError(t, err)
			op := releases[0].Ops[0]
			shown := shownOf(t, waitingSuggestion(t, env, f, pAdmin, op))
			know := env.s.KnowledgeStore
			if stopped {
				env.s.KnowledgeStore = nil
			}
			status, refusal := keepShown(t, env, f, pAdmin, op, shown)
			env.s.KnowledgeStore = know
			require.Equal(t, http.StatusNoContent, status, refusal.Error)
			require.Equal(t, string(model.TermForbidden), env.termStatus(t, "c-tw-own"))

			held, err := know.GetChangeSet(t.Context(), "test-ws", cs.ID)
			require.NoError(t, err)
			if !stopped {
				assert.Equal(t, knowledge.ChangeSetAbandoned, held.Status)
				return
			}
			require.Equal(t, knowledge.ChangeSetInReview, held.Status)
			status, res := env.approveAndMerge(t, pAdmin, f, cs)
			require.Equal(t, http.StatusOK, status, res.Conflicts)
			assert.Equal(t, string(model.TermForbidden), env.termStatus(t, "c-tw-own"))
		})
	}
}

// An edit of a term in force merges the same way: a new status, a term added
// to the concept, one taken out, and a mark of the concept.
func TestMergeRelease_AnEditOfATerm(t *testing.T) {
	concept := func(id string) termtypes.Concept {
		return termtypes.Concept{ID: id, Definition: "to begin a session", Terms: []termtypes.Term{
			{Text: "sign in", Locale: "en", Status: model.TermPreferred},
			{Text: "log in", Locale: "en", Status: model.TermForbidden},
		}}
	}
	keep := true
	cases := []struct {
		name string
		id   string
		to   func(*termtypes.Concept)
		op   knowledge.OpType
		say  func(id string) any
	}{
		{
			"status", "c-tw-status", func(c *termtypes.Concept) { c.Terms[1].Status = model.TermDeprecated },
			knowledge.OpTermStatus, func(id string) any {
				return knowledge.TermStatusPayload{ConceptID: id, Locale: "en", Text: "log in", From: model.TermForbidden, To: model.TermDeprecated}
			},
		},
		{
			"term added", "c-tw-add", func(c *termtypes.Concept) {
				c.Terms = append(c.Terms, termtypes.Term{Text: "log on", Locale: "en", Status: model.TermForbidden})
			},
			knowledge.OpTermAdd, func(id string) any {
				return knowledge.TermAddPayload{ConceptID: id, Term: termtypes.Term{Text: "log on", Locale: "en", Status: model.TermForbidden}}
			},
		},
		{
			"term removed", "c-tw-remove", func(c *termtypes.Concept) { c.Terms = c.Terms[:1] },
			knowledge.OpTermRemove, func(id string) any {
				return knowledge.TermRemovePayload{ConceptID: id, Locale: "en", Text: "log in", From: model.TermForbidden}
			},
		},
		{
			"do not translate", "c-tw-dnt", func(c *termtypes.Concept) { c.DoNotTranslate = true },
			knowledge.OpConceptUpdate, func(id string) any { return knowledge.ConceptUpdatePayload{ConceptID: id, DoNotTranslate: &keep} },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, f := writerEnv(t)
			at := checkout{f.A, f.KeyA, pManager}
			env.inForce(t, f, at, concept(tc.id))
			to := concept(tc.id)
			tc.to(&to)
			log := env.over(t, f, projector.TermsChange{PutConcepts: []termtypes.Concept{to}})
			cs := env.pushTwice(t, f, at, sentEdit{log, tc.op, tc.say(tc.id)})
			held, _, _ := env.conceptRow(t, tc.id)
			require.True(t, sayTheSame(concept(tc.id), held), "the edit waits")

			before := env.termsWrites(t, f)
			status, res := env.approveAndMerge(t, pAdmin, f, cs)
			require.Equal(t, http.StatusOK, status, res.Conflicts)
			held, _, _ = env.conceptRow(t, tc.id)
			assert.True(t, sayTheSame(to, held), "%+v", held)
			assert.Equal(t, to.DoNotTranslate, held.DoNotTranslate)
			assert.Equal(t, to.Definition, held.Definition)
			assert.Equal(t, before, env.termsWrites(t, f))
		})
	}
}

// sayTheSame reports whether two concepts hold the same words with the same
// status.
func sayTheSame(a, b termtypes.Concept) bool {
	said := func(c termtypes.Concept) map[string]model.TermStatus {
		out := map[string]model.TermStatus{}
		for _, t := range c.Terms {
			out[string(t.Locale)+" "+t.Text] = t.Status
		}
		return out
	}
	x, y := said(a), said(b)
	if len(x) != len(y) {
		return false
	}
	for k, v := range x {
		if y[k] != v {
			return false
		}
	}
	return a.DoNotTranslate == b.DoNotTranslate
}

// The removal of a concept takes it out of the project it was pushed from.
// Another project that holds the same concept keeps it.
func TestMergeRelease_ARemovedConcept(t *testing.T) {
	env, f := writerEnv(t)
	a, b := checkout{f.A, f.KeyA, pAdmin}, checkout{f.B, f.KeyB, pAdmin}
	remove := func(id string) sentEdit {
		return sentEdit{projector.TermsChange{DeleteConcepts: []string{id}}, knowledge.OpConceptDelete, knowledge.ConceptDeletePayload{ConceptID: id}}
	}
	env.inForce(t, f, a, banned("c-tw-gone", "goneword"), banned("c-tw-both", "bothword"))
	env.inForce(t, f, b, banned("c-tw-both", "bothword"))
	held, _, _ := env.conceptRow(t, "c-tw-both")
	require.Equal(t, []string{f.A, f.B}, platstore.ConceptProjects(held))

	status, res := env.approveAndMerge(t, pOwner, f, env.pushTwice(t, f, a, remove("c-tw-gone"), remove("c-tw-both")))
	require.Equal(t, http.StatusOK, status, res.Conflicts)
	assert.Empty(t, env.termStatus(t, "c-tw-gone"))
	held, _, ok := env.conceptRow(t, "c-tw-both")
	require.True(t, ok, "the other project keeps it")
	assert.Equal(t, []string{f.B}, platstore.ConceptProjects(held))

	told := map[string]knowledge.EventType{}
	for _, ev := range res.Events {
		if ev.ConceptID != "" {
			told[ev.ConceptID] = ev.Type
		}
	}
	assert.Equal(t, map[string]knowledge.EventType{"c-tw-gone": knowledge.EventConceptDeleted, "c-tw-both": knowledge.EventConceptUpdated}, told)
	revs, err := env.s.KnowledgeStore.ListRevisions(t.Context(), "test-ws", "c-tw-gone")
	require.NoError(t, err)
	require.NotEmpty(t, revs)
	projects, known := revs[0].Scope()
	assert.True(t, known, "the revision of a removal records where the concept applied")
	assert.Equal(t, []string{f.A}, projects)
}

// A relation that names a concept's successor merges the same way.
func TestMergeRelease_ASuccessor(t *testing.T) {
	env, f := writerEnv(t)
	at := checkout{f.A, f.KeyA, pManager}
	env.inForce(t, f, at, banned("c-tw-old", "oldword"), banned("c-tw-next", "nextword"))
	rel := termtypes.ConceptRelation{ID: "r-tw", SourceID: "c-tw-old", TargetID: "c-tw-next", RelationType: graph.LabelReplacedBy}

	cs := env.pushTwice(t, f, at, sentEdit{
		projector.TermsChange{PutRelations: []termtypes.ConceptRelation{rel}}, knowledge.OpRelationAdd, knowledge.RelationAddPayload{Relation: rel},
	})
	before := env.termsWrites(t, f)
	status, res := env.approveAndMerge(t, pAdmin, f, cs)
	require.Equal(t, http.StatusOK, status, res.Conflicts)
	assert.True(t, env.relationHeld(t, "c-tw-old", "r-tw"))
	assert.Equal(t, before, env.termsWrites(t, f))

	cs = env.pushTwice(t, f, at, sentEdit{
		projector.TermsChange{DeleteRelations: []string{"r-tw"}}, knowledge.OpRelationRemove, knowledge.RelationRemovePayload{RelationID: "r-tw", Relation: &rel},
	})
	status, res = env.approveAndMerge(t, pAdmin, f, cs)
	require.Equal(t, http.StatusOK, status, res.Conflicts)
	assert.False(t, env.relationHeld(t, "c-tw-old", "r-tw"))
}

// Two projects can hold one rule. The second one's change puts it in force
// there too, and leaves the first as it is.
func TestMergeRelease_TheSameRuleInTwoProjects(t *testing.T) {
	env, f := writerEnv(t)
	word := banned("c-tw-two", "twoword")
	env.inForce(t, f, checkout{f.A, f.KeyA, pManager}, word)
	env.inForce(t, f, checkout{f.B, f.KeyB, pAdmin}, word)
	held, _, _ := env.conceptRow(t, word.ID)
	assert.Equal(t, []string{f.A, f.B}, platstore.ConceptProjects(held))
}

// Two checkouts of one project can carry the same rule. A member's own two
// pushes end in one change.
func TestMergeRelease_TheSameRuleFromTwoCheckouts(t *testing.T) {
	env, f := writerEnv(t)
	at := checkout{f.A, f.KeyA, pManager}
	word := banned("c-tw-again", "againword")
	first := env.pushTwice(t, f, at, create(word))
	second := env.pushTwice(t, f, at, create(word))
	require.NotEqual(t, first.ID, second.ID)
	status, res := env.approveAndMerge(t, pAdmin, f, second)
	require.Equal(t, http.StatusOK, status, res.Conflicts)
	assert.Equal(t, string(model.TermForbidden), env.termStatus(t, word.ID))
}

// Two members can push the same edit, each in a change of their own. Merging
// the first closes the second, which has nothing left to put in force, and the
// second member's next push opens no change for it.
func TestMergeRelease_TheSameEditFromTwoMembers(t *testing.T) {
	const id = "c-tw-us"
	word := banned(id, "usword")
	for name, push := range map[string]func(*testing.T, *matrixEnv, *matrixFixture, checkout) *knowledge.ChangeSet{
		"a rule": func(t *testing.T, env *matrixEnv, f *matrixFixture, at checkout) *knowledge.ChangeSet {
			return env.pushTwice(t, f, at, create(word))
		},
		"a rule that kapi apply records": func(t *testing.T, env *matrixEnv, f *matrixFixture, at checkout) *knowledge.ChangeSet {
			d := newDesktop(t, at.key)
			_, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), contextop.Record{
				Project: at.key, Actor: optypes.Actor{Kind: optypes.ActorPerson, Name: payloadActor(at.who)}, Kind: contextop.KindEdit,
				Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &coreprofile.TermRule{Term: "usword"}},
			})
			require.NoError(t, err)
			return env.pushTwiceAfter(t, f, at, desktopOps(t, d, at.key), "", create(word))
		},
	} {
		t.Run(name, func(t *testing.T) {
			env, f := writerEnv(t)
			ann, ben := checkout{f.A, f.KeyA, pManager}, checkout{f.A, f.KeyA, pAdmin}
			first, second := push(t, env, f, ann), push(t, env, f, ben)
			require.NotEqual(t, first.ID, second.ID)
			status, res := env.approveAndMerge(t, pOwner, f, first)
			require.Equal(t, http.StatusOK, status, res.Conflicts)
			assert.Equal(t, knowledge.ChangeSetAbandoned, env.changeStatus(t, second.ID), "nothing is left of it to approve")
			assert.Equal(t, string(model.TermForbidden), env.termStatus(t, id))

			// The project's limit on pushes leaves room for one more.
			if name == "a rule" {
				plain := termtypes.Concept{ID: "c-tw-plain", Terms: []termtypes.Term{{Text: "plainword", Locale: "en", Status: model.TermApproved}}}
				require.Less(t, env.commitOps(t, ben.who, f, ben.project, pushedWriter(ben.who), newOp(t)(projector.TermsWrite(
					ben.key, time.Now(), projector.Origin{By: "apply"}, projector.TermsChange{PutConcepts: []termtypes.Concept{plain}},
				))), 300)
				assert.Nil(t, env.openChange(t, ben), "a push opens no change that holds nothing")
				return
			}
			later := env.pushTwice(t, f, ben, create(banned("c-tw-own", "ownword")))
			ops, err := env.s.KnowledgeStore.ListOps(t.Context(), "test-ws", later.ID)
			require.NoError(t, err)
			releases, err := knowledge.LogReleases(changeSetOpValues(ops))
			require.NoError(t, err)
			require.Len(t, releases, 1)
			for _, c := range releases[0].Changes {
				assert.NotContains(t, c.Text, "usword", "a later change leaves out the rule that is in force")
			}
			status, res = env.approveAndMerge(t, pOwner, f, later)
			require.Equal(t, http.StatusOK, status, res.Conflicts)
			assert.Equal(t, string(model.TermForbidden), env.termStatus(t, "c-tw-own"))
		})
	}
	t.Run("a removal", func(t *testing.T) {
		env, f := writerEnv(t)
		ann, ben := checkout{f.A, f.KeyA, pManager}, checkout{f.A, f.KeyA, pAdmin}
		env.inForce(t, f, ann, word)
		first, second := env.pushTwice(t, f, ann, env.remove(t, f, id)), env.pushTwice(t, f, ben, env.remove(t, f, id))
		status, res := env.approveAndMerge(t, pOwner, f, first)
		require.Equal(t, http.StatusOK, status, res.Conflicts)
		assert.Equal(t, knowledge.ChangeSetAbandoned, env.changeStatus(t, second.ID))
		assert.Empty(t, env.termStatus(t, id))
	})
}

// changeStatus is the status of a change-set.
func (env *matrixEnv) changeStatus(t *testing.T, id string) knowledge.ChangeSetStatus {
	t.Helper()
	cs, err := env.s.KnowledgeStore.GetChangeSet(t.Context(), "test-ws", id)
	require.NoError(t, err)
	return cs.Status
}

// A merge closes no change that still puts something in force: another
// member's change with a second rule in it stays with its reviewer.
func TestMergeRelease_AChangeThatStillHoldsARuleStaysOpen(t *testing.T) {
	env, f := writerEnv(t)
	ann, ben := checkout{f.A, f.KeyA, pManager}, checkout{f.A, f.KeyA, pAdmin}
	first := env.pushTwice(t, f, ann, create(banned("c-tw-shared", "sharedword")))
	second := env.pushTwice(t, f, ben, create(banned("c-tw-shared", "sharedword")), create(banned("c-tw-own", "ownword")))
	status, res := env.approveAndMerge(t, pOwner, f, first)
	require.Equal(t, http.StatusOK, status, res.Conflicts)
	open := env.openChange(t, ben)
	require.NotNil(t, open)
	assert.Equal(t, second.ID, open.ID)
	assert.Empty(t, env.termStatus(t, "c-tw-own"))
}

// A concept that somebody else put in force under the same id with other
// content stays theirs, and the merge says so.
func TestMergeRelease_AConceptSomebodyElseWrote(t *testing.T) {
	other := map[string]func(*termtypes.Concept){
		"words":    func(c *termtypes.Concept) { c.Terms[0].Text = "otherword" },
		"status":   func(c *termtypes.Concept) { c.Terms[0].Status = model.TermPreferred },
		"advisory": func(c *termtypes.Concept) { c.Advisory = true },
		"validity": func(c *termtypes.Concept) {
			from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			c.Terms[0].Validity = &graph.Validity{ValidFrom: &from}
		},
	}
	refused := func(t *testing.T, name string, differs func(*termtypes.Concept), from func(*matrixFixture) checkout) {
		t.Run(name, func(t *testing.T) {
			env, f := writerEnv(t)
			word := banned("c-tw-held", "heldword")
			theirs := banned(word.ID, "heldword")
			differs(&theirs)
			mine := env.pushTwice(t, f, from(f), create(word))
			env.inForce(t, f, checkout{f.A, f.KeyA, pManager}, theirs)
			held, rev, _ := env.conceptRow(t, word.ID)

			status, res := env.approveAndMerge(t, pOwner, f, mine)
			assert.Equal(t, http.StatusConflict, status)
			assert.Empty(t, res.AppliedOps)
			now, nowRev, _ := env.conceptRow(t, word.ID)
			assert.Equal(t, rev, nowRev, "the refused merge changes nothing")
			assert.Equal(t, platstore.ConceptProjects(held), platstore.ConceptProjects(now))
		})
	}
	for name, differs := range other {
		refused(t, name+", in another project", differs, func(f *matrixFixture) checkout { return checkout{f.B, f.KeyB, pAdmin} })
		refused(t, name+", in the same project", differs, func(f *matrixFixture) checkout { return checkout{f.A, f.KeyA, pAdmin} })
	}
}

// What a change proposes and what its release puts in force have to say the
// same. When they do not, nothing is merged.
func TestMergeRelease_AProposalThatSaysSomethingElse(t *testing.T) {
	env, f := writerEnv(t)
	said, sent := banned("c-tw-else", "saidword"), banned("c-tw-else", "sentword")
	e := create(said)
	e.log.PutConcepts = []termtypes.Concept{sent}
	status, res := env.approveAndMerge(t, pAdmin, f, env.pushTwice(t, f, checkout{f.A, f.KeyA, pManager}, e))
	assert.Equal(t, http.StatusConflict, status)
	require.Len(t, res.Conflicts, 1)
	assert.Equal(t, said.ID, res.Conflicts[0].ConceptID)
	assert.Empty(t, env.termStatus(t, said.ID), "nothing is in force")
}
