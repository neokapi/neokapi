package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// remove is the edit that deletes a concept, as kapi writes it in a checkout
// of project A.
func (env *matrixEnv) remove(t *testing.T, f *matrixFixture, id string) sentEdit {
	t.Helper()
	log := env.over(t, f, projector.TermsChange{DeleteConcepts: []string{id}})
	return sentEdit{log, knowledge.OpConceptDelete, knowledge.ConceptDeletePayload{ConceptID: id}}
}

// inBoth puts a word to avoid in force in projects A and B.
func (env *matrixEnv) inBoth(t *testing.T, f *matrixFixture, id, word string) {
	t.Helper()
	env.inForce(t, f, checkout{f.A, f.KeyA, pAdmin}, banned(id, word))
	env.inForce(t, f, checkout{f.B, f.KeyB, pAdmin}, banned(id, word))
	held, _, _ := env.conceptRow(t, id)
	require.Equal(t, []string{f.A, f.B}, platstore.ConceptProjects(held))
}

// writesIn lists the operations on terms in a project's context log.
func (env *matrixEnv) writesIn(t *testing.T, projectID string, key workspace.ProjectKey) (ids []string) {
	t.Helper()
	env.logPuts(t, projectID, key, func(op workspace.Op) bool {
		if op.Kind == projector.KindTerms {
			ids = append(ids, op.ID)
		}
		return false
	})
	return ids
}

// A term pushed out of one project stays in the other projects that hold it,
// whether its author manages the terms of those too or not. The last project
// that gives it up takes it out of the workspace.
func TestPushedRemoval_LeavesTheOtherProjects(t *testing.T) {
	for who, author := range map[string]principalKind{"manages one project": pManager, "manages both": pAdmin} {
		t.Run(who, func(t *testing.T) {
			env, f := writerEnv(t)
			env.inBoth(t, f, "c-pr-word", "prword")
			before := env.writesIn(t, f.B, f.KeyB)

			cs := env.pushTwice(t, f, checkout{f.A, f.KeyA, author}, env.remove(t, f, "c-pr-word"))
			status, res := env.approveAndMerge(t, pOwner, f, cs)
			require.Equal(t, http.StatusOK, status, res.Conflicts)
			held, _, ok := env.conceptRow(t, "c-pr-word")
			require.True(t, ok, "the other project keeps it")
			assert.Equal(t, []string{f.B}, platstore.ConceptProjects(held))
			assert.True(t, sayTheSame(banned("c-pr-word", "prword"), held))
			assert.Equal(t, before, env.writesIn(t, f.B, f.KeyB), "nothing is written in the other project's log")
			for _, ev := range res.Events {
				assert.NotEqual(t, knowledge.EventConceptDeleted, ev.Type)
			}

			last := sentEdit{projector.TermsChange{DeleteConcepts: []string{"c-pr-word"}}, knowledge.OpConceptDelete, knowledge.ConceptDeletePayload{ConceptID: "c-pr-word"}}
			status, res = env.approveAndMerge(t, pOwner, f, env.pushTwice(t, f, checkout{f.B, f.KeyB, pAdmin}, last))
			require.Equal(t, http.StatusOK, status, res.Conflicts)
			_, _, ok = env.conceptRow(t, "c-pr-word")
			assert.False(t, ok, "no project holds it any more")
		})
	}
}

// A removal is proposed for the term as it stood. When somebody changed the
// term meanwhile, the merge is refused with the term as it stands, and it stays
// in both projects.
func TestPushedRemoval_OfATermChangedMeanwhile(t *testing.T) {
	env, f := writerEnv(t)
	env.inBoth(t, f, "c-pr-word", "prword")
	cs := env.pushTwice(t, f, checkout{f.A, f.KeyA, pManager}, env.remove(t, f, "c-pr-word"))

	held, _, _ := env.conceptRow(t, "c-pr-word")
	env.ask(t, pOwner, f, http.MethodPatch, "/concepts/c-pr-word", json.RawMessage(conceptSave(t, held, func(c *termtypes.Concept) {
		c.Definition = "Somebody else's words."
	})), nil)

	status, res := env.approveAndMerge(t, pOwner, f, cs)
	assert.Equal(t, http.StatusConflict, status)
	require.NotEmpty(t, res.Conflicts)
	require.NotNil(t, res.Conflicts[0].Current)
	assert.Equal(t, "Somebody else's words.", res.Conflicts[0].Current.Definition)
	held, _, _ = env.conceptRow(t, "c-pr-word")
	assert.Equal(t, []string{f.A, f.B}, platstore.ConceptProjects(held))
}

// A term of the whole workspace belongs to no project, so its removal takes it
// out of the workspace.
func TestPushedRemoval_OfAWorkspaceTerm(t *testing.T) {
	for who, author := range map[string]principalKind{"manages one project": pManager, "manages both": pAdmin} {
		t.Run(who, func(t *testing.T) {
			env, f := writerEnv(t)
			env.ask(t, pOwner, f, http.MethodPost, "/concepts", AddConceptRequest{
				Definition: "everywhere", Terms: []TermInfoResponse{{Text: "wideword", Locale: "en", Status: string(model.TermApproved)}},
			}, nil)
			id := env.conceptIDWithTerm(t, "wideword")
			status, res := env.approveAndMerge(t, pOwner, f, env.pushTwice(t, f, checkout{f.A, f.KeyA, author}, env.remove(t, f, id)))
			require.Equal(t, http.StatusOK, status, res.Conflicts)
			_, _, ok := env.conceptRow(t, id)
			assert.False(t, ok)
		})
	}
}

// A rule from a member who may not manage terms waits as a change too. Once a
// manager approves it, it applies in the project it was pushed from, beside
// another project that holds the same rule already.
func TestPushedRule_AppliesInItsProject(t *testing.T) {
	env, f := writerEnv(t)
	at := checkout{f.A, f.KeyA, pTranslator}
	word := banned("c-pr-new", "newword")
	status, res := env.approveAndMerge(t, pOwner, f, env.pushTwice(t, f, at, create(word)))
	require.Equal(t, http.StatusOK, status, res.Conflicts)
	held, _, _ := env.conceptRow(t, word.ID)
	assert.Equal(t, []string{f.A}, platstore.ConceptProjects(held))

	word = banned("c-pr-other", "otherword")
	env.inForce(t, f, checkout{f.B, f.KeyB, pAdmin}, word)
	status, res = env.approveAndMerge(t, pOwner, f, env.pushTwice(t, f, at, create(word)))
	require.Equal(t, http.StatusOK, status, res.Conflicts)
	held, _, _ = env.conceptRow(t, word.ID)
	assert.Equal(t, []string{f.A, f.B}, platstore.ConceptProjects(held))
}

// A change shows the texts of the projects it reaches. To a reader who may not
// view one of these, it shows neither the project's text nor its name, only
// that there is another project.
func TestPushedChange_ShowsTheTextsItReaches(t *testing.T) {
	const wordInB = "Our seeword is confidential"
	env, f := writerEnv(t)
	env.inBoth(t, f, "c-pr-see", "seeword")
	for project, text := range map[string]string{f.A: "Press the seeword", f.B: wordInB} {
		b := &model.Block{ID: "b-" + project, Translatable: true, SourceLocale: "en"}
		b.SetSourceText(text)
		require.NoError(t, env.cs.StoreBlocks(t.Context(), project, "main", []*model.Block{b}))
	}
	require.NoError(t, env.s.AuthStore.CreateDenyRule(t.Context(), &platauth.DenyRule{
		WorkspaceID: "test-ws", SubjectType: platauth.DenySubjectUser, SubjectID: matrixTranslator,
		ProjectID: f.B, DeniedPerms: platauth.PermViewContent,
	}, nil))

	// shown is what a reader sees of the change-set: the texts it affects, by
	// project, in its first answer and in a fresh look.
	shown := func(t *testing.T, who principalKind, cs *knowledge.ChangeSet) (ChangeSetDetailResponse, []string) {
		t.Helper()
		env.s.recordChangeSetImpact(t.Context(), "test", "test-ws", cs.ID)
		status, raw := env.send(t, who, f, http.MethodGet, "/api/v1/test/changesets/"+cs.ID, nil)
		require.Equal(t, http.StatusOK, status, string(raw))
		var detail ChangeSetDetailResponse
		require.NoError(t, json.Unmarshal(raw, &detail))
		status, fresh := env.send(t, who, f, http.MethodGet, "/api/v1/test/changesets/"+cs.ID+"/blast-radius?fresh=1", nil)
		require.Equal(t, http.StatusOK, status, string(fresh))
		var impact knowledge.ChangeSetImpact
		require.NoError(t, json.Unmarshal(fresh, &impact))
		var first, now []string
		for _, p := range detail.Affected {
			first = append(first, p.ProjectID)
		}
		for _, p := range impact.Projects {
			now = append(now, p.ProjectID)
		}
		assert.ElementsMatch(t, first, now, "both answers show the same projects")
		if who == pTranslator {
			for _, answer := range [][]byte{raw, fresh} {
				assert.NotContains(t, string(answer), f.B)
				assert.NotContains(t, string(answer), "confidential")
			}
		}
		return detail, now
	}
	at := checkout{f.A, f.KeyA, pManager}

	cs := env.pushTwice(t, f, at, env.remove(t, f, "c-pr-see"))
	for _, who := range []principalKind{pOwner, pTranslator} {
		_, in := shown(t, who, cs)
		assert.Equal(t, []string{f.A}, in, "the removal reaches its own project alone")
	}
	env.ask(t, pOwner, f, http.MethodPost, "/changesets/"+cs.ID+"/abandon", nil, nil)

	status := knowledge.TermStatusPayload{ConceptID: "c-pr-see", Locale: "en", Text: "seeword", From: model.TermForbidden, To: model.TermAdmitted}
	to := banned("c-pr-see", "seeword")
	to.Terms[0].Status = model.TermAdmitted
	cs = env.pushTwice(t, f, at, sentEdit{env.over(t, f, projector.TermsChange{PutConcepts: []termtypes.Concept{to}}), knowledge.OpTermStatus, status})
	detail, in := shown(t, pOwner, cs)
	assert.ElementsMatch(t, []string{f.A, f.B}, in, "an edit reaches each project that holds the term")
	require.NotNil(t, detail.Approval)
	assert.Len(t, detail.Approval.Projects, 2)
	detail, in = shown(t, pTranslator, cs)
	assert.Equal(t, []string{f.A}, in)
	require.NotNil(t, detail.Approval)
	assert.Len(t, detail.Approval.Projects, 1)
	assert.Equal(t, 1, detail.Approval.MoreProjects)
}
