package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"

	"github.com/neokapi/neokapi/terms/termtypes"
)

// pOwner is the workspace owner signed in as themselves.
const pOwner principalKind = "workspace-owner"

// writerEnv is the matrix environment with a knowledge store, for terms
// written through a change-set too.
func writerEnv(t *testing.T) (*matrixEnv, *matrixFixture) {
	t.Helper()
	env := newMatrixEnv(t, backendPostgres)
	know, err := knowledge.NewPostgresKnowledgeStore(env.cs.DB())
	require.NoError(t, err)
	env.s.KnowledgeStore = know
	env.bearer[pOwner] = env.owner
	return env, env.fixture(t)
}

// ask sends a request that must succeed and reads its answer into out.
func (env *matrixEnv) ask(t *testing.T, p principalKind, f *matrixFixture, method, path string, body, out any) {
	t.Helper()
	status, raw := env.send(t, p, f, method, "/api/v1/test"+path, body)
	require.Less(t, status, 300, "%s %s: %s", method, path, raw)
	if out != nil {
		require.NoError(t, json.Unmarshal(raw, out))
	}
}

// editConcept saves what edit changes in the stored concept holding term
// through the concept route.
func (env *matrixEnv) editConcept(t *testing.T, p principalKind, f *matrixFixture, term string, edit func(*termtypes.Concept)) {
	t.Helper()
	var held venue.ConceptInfo
	env.ask(t, p, f, http.MethodGet, "/concepts/"+env.conceptIDWithTerm(t, term), nil, &held)
	env.ask(t, p, f, http.MethodPatch, "/concepts/"+held.ID, json.RawMessage(conceptSave(t, conceptOf(held), edit)), nil)
}

// mergeOps proposes ops as author, and merges them as reviewer, who approves
// them first.
func (env *matrixEnv) mergeOps(t *testing.T, author, reviewer principalKind, f *matrixFixture, ops ...map[string]any) {
	t.Helper()
	var cs knowledge.ChangeSet
	env.ask(t, author, f, http.MethodPost, "/changesets", map[string]any{"name": "terms"}, &cs)
	for _, op := range ops {
		env.ask(t, author, f, http.MethodPost, "/changesets/"+cs.ID+"/ops", op, nil)
	}
	for _, step := range []struct {
		p    principalKind
		name string
	}{{author, "submit"}, {reviewer, "approve"}, {reviewer, "merge"}} {
		env.ask(t, step.p, f, http.MethodPost, "/changesets/"+cs.ID+"/"+step.name, map[string]any{}, nil)
	}
}

// createOp is the change-set op that creates a concept in project A.
func createOp(f *matrixFixture, id, term string, status model.TermStatus) map[string]any {
	return map[string]any{"op": knowledge.OpConceptCreate, "payload": knowledge.ConceptCreatePayload{Concept: termtypes.Concept{
		ID: id, ProjectID: f.A, Definition: "a body of work",
		Terms: []termtypes.Term{{Text: term, Locale: "en", Status: status}},
	}}}
}

// proposed is one proposed term as a client sends it.
func proposed(term string) []TermInfoResponse {
	return []TermInfoResponse{{Text: term, Locale: "en", Status: string(model.TermProposed)}}
}

// Every route that writes a term leaves a card that names the member who
// wrote it. That member keeps it as their own work under off and warn, and not
// under block. Another member keeps it as a peer under every policy.
func TestContextDeck_ATermsAuthorIsTheMemberWhoWroteIt(t *testing.T) {
	routes := []struct {
		name  string
		write func(t *testing.T, env *matrixEnv, f *matrixFixture, term string)
	}{
		{"concept route", func(t *testing.T, env *matrixEnv, f *matrixFixture, term string) {
			env.ask(t, pAdmin, f, http.MethodPost, "/concepts", AddConceptRequest{ProjectID: f.A, Definition: "a body of work", Terms: proposed(term)}, nil)
		}},
		{"concept edit", func(t *testing.T, env *matrixEnv, f *matrixFixture, term string) {
			env.ask(t, pOwner, f, http.MethodPost, "/concepts", AddConceptRequest{ProjectID: f.A, Definition: "a body of work", Terms: proposed("was " + term)}, nil)
			env.editConcept(t, pAdmin, f, "was "+term, func(c *termtypes.Concept) {
				c.Terms = []termtypes.Term{{Text: term, Locale: "en", Status: model.TermProposed}}
			})
		}},
		{"MCP tool", func(t *testing.T, env *matrixEnv, _ *matrixFixture, term string) {
			require.True(t, callTool(t, env.mcpSession(t, pAdmin), "term_add", map[string]any{
				"workspace_id": "test-ws",
				"terms":        []map[string]any{{"term": term, "definition": "a body of work", "locale": "en"}},
			}))
		}},
		{"push, terms part", func(t *testing.T, env *matrixEnv, f *matrixFixture, term string) {
			require.Less(t, env.commit(t, pAdmin, f, f.A, map[string]any{"terms": apiclient.TermsEdits{Creates: []apiclient.CreateConceptParams{{
				ProjectID: f.A, Definition: "a body of work",
				Terms: []apiclient.TermInfo{{Text: term, Locale: "en", Status: string(model.TermProposed)}},
			}}}}), 300)
		}},
		{"push, context log", func(t *testing.T, env *matrixEnv, f *matrixFixture, term string) {
			op := termsWriteOp(t, f, "c-"+term, term, "nb "+term, projector.Origin{By: "apply"})
			require.Less(t, env.commitOps(t, pAdmin, f, f.A, "mxadmin", op), 300)
		}},
		{"change-set", func(t *testing.T, env *matrixEnv, f *matrixFixture, term string) {
			env.mergeOps(t, pAdmin, pOwner, f, createOp(f, "c-"+term, term, model.TermPreferred))
		}},
	}
	policies := []platauth.SoDMode{platauth.SoDOff, platauth.SoDWarn, platauth.SoDBlock}
	env, _ := writerEnv(t)
	for _, r := range routes {
		t.Run(r.name, func(t *testing.T) {
			f := env.fixture(t)
			for _, policy := range policies {
				require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", policy))
				term := "mx " + string(policy) + env.cellSuffix()
				r.write(t, env, f, term)

				own := conceptCard(t, mineAs(t, env, f, pAdmin), term)
				assert.Equal(t, string(optypes.ActorPerson), own.Author.Kind)
				assert.Equal(t, env.s.personName(t.Context(), matrixAdmin), own.Author.Name, "%s: the writer is the author", policy)
				assert.True(t, own.OwnWork, "%s", policy)
				if policy == platauth.SoDBlock {
					assert.Equal(t, keepRefusedOwnWork, own.KeepRefused)
					status, body := keepAs(t, env, f, pAdmin, own)
					assert.Equal(t, http.StatusForbidden, status, body)
				} else {
					assert.Equal(t, contextop.BasisSelfWarned, own.Basis, "%s: the writer may keep it, as their own", policy)
					assert.Contains(t, own.Actions, deckActionKeep, "%s", policy)
				}

				peer := conceptCard(t, deckAs(t, env, f, pOwner), term)
				assert.Equal(t, contextop.BasisPeer, peer.Basis, "%s", policy)
				status, body := keepAs(t, env, f, pOwner, peer)
				assert.Equal(t, http.StatusOK, status, "%s: %s", policy, body)
			}
		})
	}
}

// A tool's term waits as a suggestion. Once a member kept it, its card still
// names the tool and the member who issued its token, and that member's keep
// is judged as the keep of a tool's work.
func TestContextDeck_AKeptToolTermStaysTheTools(t *testing.T) {
	env, f := writerEnv(t)
	const term = "mx tool term"
	status, raw := env.send(t, pTool, f, http.MethodPost, "/api/v1/test/concepts",
		AddConceptRequest{ProjectID: f.A, Definition: "a body of work", Terms: proposed(term)})
	require.Equal(t, http.StatusAccepted, status, string(raw))
	var waiting TermsSuggestionsResponse
	env.ask(t, pAdmin, f, http.MethodGet, "/"+f.A+"/terms/suggestions", nil, &waiting)
	require.Len(t, waiting.Suggestions, 1)
	env.ask(t, pAdmin, f, http.MethodPost, "/"+f.A+"/terms/suggestions/"+waiting.Suggestions[0].ID+"/keep", nil, nil)

	issuer := map[platauth.SoDMode]contextop.ReviewBasis{
		platauth.SoDOff:   contextop.BasisAgentAuthored,
		platauth.SoDWarn:  contextop.BasisSelfReview,
		platauth.SoDBlock: contextop.BasisSelfReview,
	}
	for policy, want := range issuer {
		require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", policy))
		for p, basis := range map[principalKind]contextop.ReviewBasis{pOwner: want, pAdmin: contextop.BasisAgentAuthored} {
			card := conceptCard(t, deckAs(t, env, f, p), term)
			assert.Equal(t, string(optypes.ActorTool), card.Author.Kind, "%s, %s", policy, p)
			assert.Equal(t, env.toolName, card.Author.Name)
			assert.Equal(t, env.s.personName(t.Context(), matrixOwner), card.Author.OnBehalfOf)
			assert.Equal(t, basis, card.Basis, "%s, %s", policy, p)
			assert.Contains(t, card.Actions, deckActionKeep, "%s, %s", policy, p)
		}
	}
}

// The author changes with the words, and with nothing else.
func TestContextDeck_TheAuthorChangesWithTheWords(t *testing.T) {
	env, f := writerEnv(t)
	admin, manager := env.s.personName(t.Context(), matrixAdmin), env.s.personName(t.Context(), matrixManager)
	author := func(term string) string {
		t.Helper()
		// Whoever wrote it, the card shows to the viewer.
		return conceptCard(t, deckAs(t, env, f, pViewer), term).Author.Name
	}

	t.Run("an edit", func(t *testing.T) {
		const term = "mx quay"
		env.ask(t, pAdmin, f, http.MethodPost, "/concepts", AddConceptRequest{ProjectID: f.A, Definition: "a body of work", Terms: proposed(term)}, nil)
		env.editConcept(t, pManager, f, term, func(c *termtypes.Concept) { c.Domain, c.Terms[0].Note = "harbours", "singular" })
		assert.Equal(t, admin, author(term), "a note and a domain are not the wording")
		env.editConcept(t, pManager, f, term, func(c *termtypes.Concept) { c.Terms[0].Status = model.TermApproved })
		assert.Equal(t, admin, author(term), "a proposed term that comes into use says what it said")
		env.editConcept(t, pManager, f, term, func(c *termtypes.Concept) { c.Definition = "where ships tie up" })
		assert.Equal(t, manager, author(term))
	})

	t.Run("a change-set", func(t *testing.T) {
		const term, id = "mx pier", "c-mx-pier"
		env.mergeOps(t, pAdmin, pOwner, f, createOp(f, id, term, model.TermPreferred))
		require.Equal(t, admin, author(term), "the member who merged is not the author")
		env.mergeOps(t, pOwner, pAdmin, f, map[string]any{"op": knowledge.OpTermUpdate, "base_rev": 1, "payload": knowledge.TermUpdatePayload{
			ConceptID: id, Locale: "en", Text: term,
			Term: termtypes.Term{Text: term, Locale: "en", Status: model.TermPreferred, Note: "singular"},
		}})
		assert.Equal(t, admin, author(term), "a later change-set that changed a note names nobody")
		env.editConcept(t, pManager, f, term, func(c *termtypes.Concept) { c.Definition = "a platform on pillars" })
		assert.Equal(t, manager, author(term), "an edit after the merge is the editor's")
	})

	t.Run("change-sets one member merged", func(t *testing.T) {
		const term, id = "mx jetty", "c-mx-jetty-merged"
		env.mergeOps(t, pTool, pOwner, f, createOp(f, id, term, model.TermPreferred))
		added := termtypes.Term{Text: "mx landing", Locale: "en", Status: model.TermAdmitted}
		env.mergeOps(t, pAdmin, pOwner, f, map[string]any{"op": knowledge.OpTermAdd, "base_rev": 1, "payload": knowledge.TermAddPayload{ConceptID: id, Term: added}})
		require.Equal(t, admin, author(term), "a term added is wording")
		added.Note = "singular"
		env.mergeOps(t, pTool, pOwner, f, map[string]any{"op": knowledge.OpTermUpdate, "base_rev": 2, "payload": knowledge.TermUpdatePayload{
			ConceptID: id, Locale: "en", Text: "MX landing", Term: added,
		}})
		assert.Equal(t, admin, author(term), "a note on the added term is not")
	})

	t.Run("a widening", func(t *testing.T) {
		const term = "mx mooring"
		env.ask(t, pAdmin, f, http.MethodPost, "/concepts", AddConceptRequest{ProjectID: f.A, Definition: "a body of work", Terms: proposed(term)}, nil)
		env.ask(t, pOwner, f, http.MethodPost, "/concepts/"+env.conceptIDWithTerm(t, term)+"/widen", nil, nil)
		assert.Equal(t, admin, author(term), "where it was written, the writer stays its author")
		other := *f
		other.A = f.B
		card := conceptCard(t, deckAs(t, env, &other, pViewer), term)
		assert.Equal(t, env.s.personName(t.Context(), matrixOwner), card.Author.Name, "in the other project it is the work of whoever brought it there")
	})
}

// What a write says about its own origin credits nobody but the member the
// server stamped on it.
func TestContextDeck_AWriteCannotNameAnotherAuthor(t *testing.T) {
	env, f := writerEnv(t)
	admin, manager := env.s.personName(t.Context(), matrixAdmin), env.s.personName(t.Context(), matrixManager)

	suggested := termsWriteOp(t, f, "c-mx-jetty", "mx jetty", "molo", projector.Origin{By: "apply"})
	require.Less(t, env.commitOps(t, pTranslator, f, f.A, "mxtranslator", suggested), 300)
	keep := func(definition string) workspace.Op {
		op, err := projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: projector.OriginKeep, Cause: suggested.ID},
			env.over(t, f, projector.TermsChange{PutConcepts: []termtypes.Concept{{
				ID: "c-mx-jetty", Definition: definition,
				Terms: []termtypes.Term{
					{Text: "mx jetty", Locale: "en", Status: model.TermApproved},
					{Text: "molo", Locale: "nb", Status: model.TermApproved},
				},
			}}}))
		require.NoError(t, err)
		op.ID = workspace.NewOpID(time.Now(), "")
		return op
	}
	author := func(term string) contextDeckAuthor {
		t.Helper()
		return conceptCard(t, deckAs(t, env, f, pViewer), term).Author
	}
	require.Less(t, env.commitOps(t, pManager, f, f.A, "mxmanager", keep("a body of work")), 300)
	assert.Equal(t, env.s.personName(t.Context(), matrixTranslator), author("mx jetty").Name, "a kept suggestion stays its writer's")
	require.Less(t, env.commitOps(t, pManager, f, f.A, "mxmanager", keep("another meaning")), 300)
	assert.Equal(t, manager, author("mx jetty").Name, "a keep that says something else is the keeper's own")

	// A project takes so many pushes at a time, so the next one is another's.
	f = env.fixture(t)
	claimed, err := projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"}, projector.TermsChange{PutConcepts: []termtypes.Concept{{
		ID: "c-mx-wharf", Definition: "a place ships tie up",
		Terms:      []termtypes.Term{{Text: "mx wharf", Locale: "en", Status: model.TermProposed}},
		Properties: map[string]string{termcandidate.PropProposedBy: matrixManager, termcandidate.PropProject: f.A},
	}}})
	require.NoError(t, err)
	claimed.ID = workspace.NewOpID(time.Now(), "")
	require.Less(t, env.commitOps(t, pAdmin, f, f.A, "mxadmin", claimed), 300)
	assert.Equal(t, admin, author("mx wharf").Name, "the concept's own record of its proposer decides nothing")
}

// A change-set's op that an agent or a tool wrote is directed by the member
// it ran for, or by the member who merged it where the change-set names none.
func TestContextDeck_AMergedToolOpIsDirectedByAMember(t *testing.T) {
	concept := termtypes.Concept{ID: "c-dock", Terms: []termtypes.Term{{Text: "dock", Locale: "en", Status: model.TermPreferred}}}
	snapshot, err := json.Marshal(map[string]any{"concept_id": concept.ID, "concept": concept})
	require.NoError(t, err)
	payload, err := json.Marshal(knowledge.ConceptCreatePayload{Concept: concept})
	require.NoError(t, err)
	for _, tt := range []struct {
		name, origin, want string
	}{
		{"a push for a member", knowledge.PushOrigin("p", "tool/ci", "member-a"), "member-a"},
		{"no member named", "", "member-b"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ks := newFakeKnowledgeStore()
			ks.changesets[fakeKey("ws", "cs")] = &knowledge.ChangeSet{ID: "cs", WorkspaceID: "ws", Status: knowledge.ChangeSetMerged, Origin: tt.origin}
			ks.ops[fakeKey("ws", "cs")] = []*knowledge.ChangeSetOp{{ChangesetID: "cs", Seq: 1, Op: knowledge.OpConceptCreate, Payload: payload, CreatedBy: "tool/ci"}}
			latest := map[string]*knowledge.ConceptRevision{concept.ID: {ConceptID: concept.ID, Rev: 1, Actor: "member-b", ChangesetID: "cs", Snapshot: snapshot}}

			got, err := (&Server{KnowledgeStore: ks}).mergedWriters(t.Context(), "ws", []termtypes.Concept{concept}, latest, logWriters{}, map[string]string{})
			require.NoError(t, err)
			author := got[concept.ID]
			assert.Equal(t, "ci", author.Name)
			assert.True(t, author.AgentAuthored)
			assert.Equal(t, []string{tt.want}, author.directedBy)
		})
	}
}

// blobReader is a log reader whose blobs answer err.
type blobReader struct {
	projector.LogReader
	err error
}

func (r blobReader) Blob(context.Context, string) ([]byte, error) { return nil, r.err }

// A blob nobody holds leaves a write unreadable, and a read the store failed
// says nothing about the write.
func TestStoreReads_TellAMissingBlobFromAFailedRead(t *testing.T) {
	missing := &storeReads{LogReader: blobReader{err: fmt.Errorf("%w: b3", workspace.ErrNoBlob)}}
	_, err := missing.Blob(t.Context(), "b3")
	require.Error(t, err)
	require.NoError(t, missing.failed)

	failed := &storeReads{LogReader: blobReader{err: errors.New("connection reset")}}
	_, err = failed.Blob(t.Context(), "b3")
	require.ErrorIs(t, failed.failed, err)
}

// logWrite is logWriteIn for project A.
func (env *matrixEnv) logWrite(t *testing.T, f *matrixFixture, by platstore.Pusher, op workspace.Op) {
	t.Helper()
	env.logWriteIn(t, f.A, by, op)
}

// logWriteIn stores a terms write the project admitted in its log and in no
// other, under a pusher's stamp, and nothing in the terms store.
func (env *matrixEnv) logWriteIn(t *testing.T, projectID string, by platstore.Pusher, op workspace.Op) {
	t.Helper()
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(t, err)
	// A writer id belongs to whoever pushed under it first.
	writer := "mxlog" + strings.ReplaceAll(by.UserID, "-", "")
	if by.Server {
		writer = admission.Writer
	}
	marker, err := admission.JudgementObject([]string{op.ID})
	require.NoError(t, err)
	require.NoError(t, env.cs.PutContextObjects(t.Context(), projectID, by, []platstore.ContextObject{{Name: workspace.SegmentName(writer, op.ID), Data: data}}))
	require.NoError(t, env.cs.PutContextObjects(t.Context(), projectID, platstore.ServerPusher(), []platstore.ContextObject{marker}))
}

// unreadTermsWrite is a terms write that names a blob nobody holds.
func unreadTermsWrite(f *matrixFixture) workspace.Op {
	return workspace.Op{
		ID: workspace.NewOpID(time.Now(), ""), Project: f.KeyA, Kind: projector.KindTerms, At: time.Now(),
		Payload: fmt.Appendf(nil, `{"origin":{"by":"apply"},"blob":%q}`, workspace.BlobAddress([]byte("nobody holds this"))),
	}
}

// over is a change as kapi writes it in a checkout of project A that has read
// the log.
func (env *matrixEnv) over(t *testing.T, f *matrixFixture, change projector.TermsChange) projector.TermsChange {
	t.Helper()
	require.NoError(t, env.cs.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
		logs, err := admission.ReadShared(ctx, tx, f.A)
		if err != nil {
			return err
		}
		change, err = change.Over(logs.Concepts(f.A))
		return err
	}))
	return change
}

// putConcept pushes a concept through the context log as p.
func (env *matrixEnv) putConcept(t *testing.T, p principalKind, f *matrixFixture, change projector.TermsChange) {
	t.Helper()
	op, err := projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"}, env.over(t, f, change))
	require.NoError(t, err)
	op.ID = workspace.NewOpID(time.Now(), "")
	require.Less(t, env.commitOps(t, p, f, f.A, map[principalKind]string{pManager: "mxmanager", pAdmin: "mxadmin"}[p], op), 300)
}

// A write the log cannot read may have changed any concept. Until a later
// write changes its words a concept has no author, whatever it says about its
// own proposer.
func TestContextDeck_AnUnreadWriteLeavesNoAuthor(t *testing.T) {
	env, f := writerEnv(t)
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
	named := func(id, term string) termtypes.Concept {
		return termtypes.Concept{
			ID: id, Definition: "a place ships tie up",
			Terms:      []termtypes.Term{{Text: term, Locale: "en", Status: model.TermProposed}},
			Properties: map[string]string{termcandidate.PropProposedBy: termcandidate.ScanIdentity, termcandidate.PropProject: f.A},
		}
	}
	env.putConcept(t, pManager, f, projector.TermsChange{PutConcepts: []termtypes.Concept{named("c-mx-wharf", "mx wharf"), named("c-mx-quay", "mx quay")}})
	env.mergeOps(t, pAdmin, pOwner, f, createOp(f, "c-mx-pier", "mx pier", model.TermPreferred))
	require.Equal(t, keepRefusedOwnWork, conceptCard(t, mineAs(t, env, f, pManager), "mx wharf").KeepRefused)

	env.logWrite(t, f, platstore.Member(matrixManager), unreadTermsWrite(f))
	for _, term := range []string{"mx wharf", "mx pier"} {
		for _, p := range []principalKind{pManager, pAdmin} {
			card := conceptCard(t, deckAs(t, env, f, p), term)
			assert.True(t, card.Author.unnamed(), "%s: %+v", term, card.Author)
			assert.Equal(t, keepRefusedUnknownAuthor, card.KeepRefused, term)
			status, body := keepAs(t, env, f, p, card)
			assert.Equal(t, http.StatusForbidden, status, "%s: %s", term, body)
		}
	}

	// Later writes: a member's names them, the server's names nobody.
	later := func(by platstore.Pusher, cp termtypes.Concept) {
		op, err := projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: admission.Writer}, projector.TermsChange{PutConcepts: []termtypes.Concept{cp}})
		require.NoError(t, err)
		op.ID = workspace.NewOpID(time.Now(), "")
		env.logWrite(t, f, by, op)
	}
	quay, wharf := named("c-mx-quay", "mx quay"), named("c-mx-wharf", "mx wharf")
	quay.Definition, wharf.Definition = "a stone landing", "a wooden landing"
	later(platstore.Member(matrixManager), quay)
	later(platstore.ServerPusher(), wharf)
	assert.Equal(t, env.s.personName(t.Context(), matrixManager), conceptCard(t, mineAs(t, env, f, pManager), "mx quay").Author.Name)
	assert.True(t, conceptCard(t, deckAs(t, env, f, pManager), "mx wharf").Author.unnamed(), "the server is not shown to be its only writer")
}

// A log that cannot be read is no log without writers.
func TestConceptWriters_ALogThatCannotBeRead(t *testing.T) {
	env, f := writerEnv(t)
	proj, err := env.cs.GetProject(t.Context(), f.A)
	require.NoError(t, err)
	stopped, stop := context.WithCancel(t.Context())
	stop()
	src := deckSource{project: proj, key: f.KeyA}
	_, err = env.s.conceptWriters(stopped, src)
	require.ErrorIs(t, err, context.Canceled)
	_, err = env.s.voiceImporters(stopped, src, []contextDeckCard{{Pattern: &contextDeckPattern{}}})
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, env.s.scanWork(stopped, src, []contextDeckCard{{scanConcept: "c"}}), context.Canceled)

	src.key = ""
	writers, err := env.s.conceptWriters(stopped, src)
	require.NoError(t, err, "a project that keeps no log")
	assert.False(t, writers.unknown("c"))
}

// A push cannot leave a write in the log that nobody can read.
func TestContextLog_RefusesATermsWriteWhoseBlobIsMissing(t *testing.T) {
	env, f := writerEnv(t)
	op := unreadTermsWrite(f)
	assert.Equal(t, http.StatusForbidden, env.commitOps(t, pManager, f, f.A, "mxmanager", op))
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(t, err)
	status, raw := env.send(t, pManager, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/objects", map[string]any{
		"objects": []apiclient.ContextObjectWire{{Name: workspace.SegmentName("mxmanager", op.ID), Data: data}},
	})
	assert.Equal(t, http.StatusForbidden, status, string(raw))
}

// What a candidate says about its proposer names the server's own jobs and
// never a member: a member can write the property on a candidate they did not
// file.
func TestContextDeck_AProposerPropertyNamesNoMember(t *testing.T) {
	env, f := writerEnv(t)
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDOff))
	tb, err := env.s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	res, err := termcandidate.File(principal.WithContext(t.Context(), principal.SystemOf(f.A)), tb, f.A, "en",
		[]termcandidate.Candidate{{Term: "mx slipway"}}, nil, termcandidate.ScanIdentity, time.Now().UTC(), termcandidate.Scan{})
	require.NoError(t, err)
	require.Len(t, res.Filed, 1)
	require.Equal(t, contextop.BasisAgentAuthored, conceptCard(t, deckAs(t, env, f, pManager), "mx slipway").Basis)

	cp, _, err := tb.GetConcept(t.Context(), res.Filed[0])
	require.NoError(t, err)
	cp.Properties[termcandidate.PropProposedBy] = matrixAdmin
	env.putConcept(t, pManager, f, projector.TermsChange{PutConcepts: []termtypes.Concept{cp}})

	card := conceptCard(t, deckAs(t, env, f, pManager), "mx slipway")
	assert.True(t, card.Author.unnamed(), "%+v", card.Author)
	assert.Equal(t, contextop.BasisUnknownAuthor, card.Basis, "it is neither the scan's work nor a peer's")
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
	assert.Equal(t, keepRefusedUnknownAuthor, conceptCard(t, deckAs(t, env, f, pManager), "mx slipway").KeepRefused)
}

// A concept that was taken out and written again is the work of whoever wrote
// it again, with the same words too, whether a member or a merged change-set
// had written it before.
func TestContextDeck_AConceptWrittenAgainIsTheNewWriters(t *testing.T) {
	env, _ := writerEnv(t)
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
	tb, err := env.s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	for name, write := range map[string]func(f *matrixFixture, cp termtypes.Concept){
		"a member's": func(f *matrixFixture, cp termtypes.Concept) {
			env.putConcept(t, pAdmin, f, projector.TermsChange{PutConcepts: []termtypes.Concept{cp}})
		},
		"a merged change-set's": func(f *matrixFixture, cp termtypes.Concept) {
			env.mergeOps(t, pAdmin, pOwner, f, map[string]any{"op": knowledge.OpConceptCreate, "payload": knowledge.ConceptCreatePayload{Concept: cp}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := env.fixture(t)
			cp := mxConcept("mx-again-"+f.A, "a post")
			cp.ProjectID = f.A
			term := cp.Terms[0].Text
			write(f, cp)
			require.Equal(t, env.s.personName(t.Context(), matrixAdmin), conceptCard(t, deckAs(t, env, f, pViewer), term).Author.Name)
			cp, held, err := tb.GetConcept(t.Context(), cp.ID)
			require.NoError(t, err)
			require.True(t, held)

			env.putConcept(t, pManager, f, projector.TermsChange{DeleteConcepts: []string{cp.ID}})
			_, held, err = tb.GetConcept(t.Context(), cp.ID)
			require.NoError(t, err)
			require.False(t, held, "it is taken out")
			env.putConcept(t, pManager, f, projector.TermsChange{PutConcepts: []termtypes.Concept{cp}})

			card := conceptCard(t, mineAs(t, env, f, pManager), term)
			assert.Equal(t, env.s.personName(t.Context(), matrixManager), card.Author.Name)
			assert.Equal(t, keepRefusedOwnWork, card.KeepRefused)
		})
	}
}
