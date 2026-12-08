package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/terms"
)

// importedTerm pushes, as p, what `kapi store import` and `kapi push` send
// for one concept read from a terms file: the import operation, carrying
// what the file's git history says, and the terms write that read the
// concept in, which names the import as its cause. It returns the import's
// id.
func importedTerm(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, writer, id, source, target string, written *contextop.Authorship, rows map[string]contextop.Authorship) string {
	t.Helper()
	d := newDesktop(t, f.KeyA)
	importID := workspace.NewOpID(time.Now(), "")
	_, err := contextop.NewLedger(d.ws, nil).AppendAs(t.Context(), importID, contextop.Record{
		Project: f.KeyA,
		Actor:   contextop.Actor{Kind: contextop.ActorPerson},
		Kind:    contextop.KindImport,
		Subject: contextop.Subject{Kind: contextop.SubjectNote, Text: "terms bundle .kapi/profiles/source/terms.json, 1 concept"},
		Import: &contextop.ImportSource{
			Source: contextop.ImportTerms, Path: ".kapi/profiles/source/terms.json", Count: 1, WrittenBy: written, Rows: rows,
		},
	})
	require.NoError(t, err)
	op := termsWriteOp(t, f, id, source, target, projector.Origin{By: "import", Source: ".kapi/profiles/source/terms.json", Cause: importID})
	_, err = d.ws.Record(t.Context(), op)
	require.NoError(t, err)
	require.Less(t, env.commitOps(t, p, f, f.A, writer, desktopOps(t, d, f.KeyA)...), 300)
	return importID
}

// termsWriteOp is a checkout's terms write putting one concept.
func termsWriteOp(t *testing.T, f *matrixFixture, id, source, target string, origin projector.Origin) workspace.Op {
	t.Helper()
	op, err := projector.TermsWrite(f.KeyA, time.Now(), origin, projector.TermsChange{PutConcepts: []terms.Concept{{
		ID: id, Definition: "a body of work",
		Terms: []terms.Term{
			{Text: source, Locale: "en", Status: model.TermApproved},
			{Text: target, Locale: "nb", Status: model.TermApproved},
		},
	}}})
	require.NoError(t, err)
	op.ID = workspace.NewOpID(time.Now(), "")
	return op
}

// pushConcept commits a concept through a push's terms part as the manager,
// with whatever ledger operations ride with it.
func pushConcept(t *testing.T, env *matrixEnv, f *matrixFixture, source, target string, ops ...workspace.Op) {
	t.Helper()
	body := map[string]any{"terms": apiclient.TermsEdits{Creates: []apiclient.CreateConceptParams{{
		ProjectID:  f.A,
		Definition: "a body of work",
		Terms: []apiclient.TermInfo{
			{Text: source, Locale: "en", Status: string(model.TermApproved)},
			{Text: target, Locale: "nb", Status: string(model.TermApproved)},
		},
	}}}}
	if len(ops) > 0 {
		data, err := workspace.EncodeSegment(ops)
		require.NoError(t, err)
		name := workspace.SegmentName("mxmanager", ops[0].ID)
		f.pushed = append(f.pushed, name)
		body["context_objects"] = []apiclient.ContextObjectWire{{Name: name, Data: data}}
	}
	require.Less(t, env.commit(t, pManager, f, f.A, body), 300)
}

// deckAs reads project A's context deck as a principal.
func deckAs(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind) contextDeckResponse {
	t.Helper()
	status, raw := env.send(t, p, f, http.MethodGet, "/api/v1/test/"+f.A+"/context/deck", nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	var deck contextDeckResponse
	require.NoError(t, json.Unmarshal(raw, &deck))
	return deck
}

func conceptCard(t *testing.T, deck contextDeckResponse, term string) contextDeckCard {
	t.Helper()
	return deckCardWhere(t, deck, func(c contextDeckCard) bool {
		return c.Kind == deckKindConcept && len(c.Terms) > 0 && c.Terms[0].Text == term
	})
}

// keepAs sends a keep of a card as a principal and returns the status.
func keepAs(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, card contextDeckCard) (int, string) {
	t.Helper()
	status, raw := env.send(t, p, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/deck/decide",
		contextDeckDecideRequest{Item: card.Item, Revision: card.Revision, BaseRevision: card.BaseRevision, Action: deckActionKeep})
	return status, string(raw)
}

var claude = &contextop.Authorship{Commit: "c1", Name: "Someone", Email: "someone@elsewhere.example", Agent: "Claude", Session: "session_x"}

// The agent a file's git history names is shown on the card and decides
// nothing: the member who pushed the import is the item's author, so their
// keep is refused as their own work and another member keeps it as a peer.
func TestContextDeck_ImportedAgentWorkIsThePushersOwn(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	importedTerm(t, env, f, pManager, "mxmanager", "c-project", "project", "prosjekt", claude, nil)

	own := conceptCard(t, deckAs(t, env, f, pManager), "project")
	assert.Equal(t, string(contextop.ActorAgent), own.Author.Kind)
	assert.Equal(t, "Claude", own.Author.Name)
	assert.Equal(t, "session_x", own.Author.Session)
	assert.Equal(t, matrixManager, own.Author.OnBehalfOf)
	assert.True(t, own.OwnWork)
	assert.Empty(t, own.Basis)
	assert.NotContains(t, own.Actions, deckActionKeep)
	assert.Equal(t, keepRefusedOwnWork, own.KeepRefused)
	status, raw := keepAs(t, env, f, pManager, own)
	assert.Equal(t, http.StatusForbidden, status, raw)

	peer := conceptCard(t, deckAs(t, env, f, pAdmin), "project")
	assert.Equal(t, "Claude", peer.Author.Name, "every reader sees the agent")
	assert.Equal(t, contextop.BasisPeer, peer.Basis, "the claim creates no agent_authored basis")
	assert.Contains(t, peer.Actions, deckActionKeep)
	status, raw = keepAs(t, env, f, pAdmin, peer)
	assert.Equal(t, http.StatusOK, status, raw)
}

// With no history, the member who pushed the import wrote the term: their
// own work, which another member keeps.
func TestContextDeck_ImportedTermWithoutHistoryIsThePushers(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	importedTerm(t, env, f, pManager, "mxmanager", "c-collection", "collection", "samling", nil, nil)

	own := conceptCard(t, deckAs(t, env, f, pManager), "collection")
	assert.Equal(t, string(contextop.ActorPerson), own.Author.Kind)
	assert.Equal(t, matrixManager, own.Author.Name)
	assert.True(t, own.OwnWork)
	assert.Equal(t, keepRefusedOwnWork, own.KeepRefused)

	peer := conceptCard(t, deckAs(t, env, f, pAdmin), "collection")
	assert.Equal(t, contextop.BasisPeer, peer.Basis)
	assert.Contains(t, peer.Actions, deckActionKeep)
}

// A commit a person wrote alone credits nobody but the member who pushed
// it, whatever address the commit names.
func TestContextDeck_ImportedTermByAPersonStaysThePushers(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	importedTerm(t, env, f, pManager, "mxmanager", "c-branch", "branch", "grein",
		&contextop.Authorship{Commit: "c3", Name: matrixAdmin, Email: matrixAdmin + "@example.com"}, nil)

	card := conceptCard(t, deckAs(t, env, f, pManager), "branch")
	assert.Equal(t, matrixManager, card.Author.Name)
	assert.True(t, card.OwnWork)
	assert.Equal(t, keepRefusedOwnWork, card.KeepRefused)
}

// A later import that lists the same item, by another member and naming an
// agent, never rewrites who wrote it: only the import whose write created
// the item is credited.
func TestContextDeck_LaterImportDoesNotRewriteTheAuthor(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	importedTerm(t, env, f, pManager, "mxmanager", "c-harbour", "harbour", "havn", nil, nil)
	importedTerm(t, env, f, pAdmin, "mxadmin", "c-harbour", "harbour", "havn", claude,
		map[string]contextop.Authorship{"harbour": *claude})

	card := conceptCard(t, deckAs(t, env, f, pManager), "harbour")
	assert.Equal(t, string(contextop.ActorPerson), card.Author.Kind)
	assert.Equal(t, matrixManager, card.Author.Name, "the creating import's pusher stays the author")
	assert.True(t, card.OwnWork)
	assert.Equal(t, keepRefusedOwnWork, card.KeepRefused)

	peer := conceptCard(t, deckAs(t, env, f, pAdmin), "harbour")
	assert.Equal(t, matrixManager, peer.Author.Name)
	assert.Equal(t, contextop.BasisPeer, peer.Basis)
}

// An item no import provably created keeps an author no record names, and
// no keep: neither an import pushed beside it nor one naming it as cause
// from another member's segment credits anyone.
func TestContextDeck_NoProvableImportLeavesTheAuthorUnnamed(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)

	// An import op rides in the same push as a concept the push's terms part
	// creates. The server's write names no import, so nothing links them.
	d := newDesktop(t, f.KeyA)
	_, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), contextop.Record{
		Project: f.KeyA,
		Actor:   contextop.Actor{Kind: contextop.ActorPerson},
		Kind:    contextop.KindImport,
		Subject: contextop.Subject{Kind: contextop.SubjectNote, Text: "terms bundle terms.json, 1 concept"},
		Import:  &contextop.ImportSource{Source: contextop.ImportTerms, Path: "terms.json", Count: 1, WrittenBy: claude},
	})
	require.NoError(t, err)
	pushConcept(t, env, f, "stream", "strøm", desktopOps(t, d, f.KeyA)...)

	card := conceptCard(t, deckAs(t, env, f, pManager), "stream")
	assert.True(t, card.Author.unnamed(), "an import near in time credits nobody")
	assert.NotContains(t, card.Actions, deckActionKeep)
	assert.Equal(t, keepRefusedUnknownAuthor, card.KeepRefused)

	// The manager's import, and a write naming it as cause that the admin
	// pushed: the two pushers differ, so the import is not credited.
	importID := importedTerm(t, env, f, pManager, "mxmanager", "c-dock", "dock", "dokk", claude, nil)
	op := termsWriteOp(t, f, "c-pier", "pier", "brygge", projector.Origin{By: "import", Cause: importID})
	require.Less(t, env.commitOps(t, pAdmin, f, f.A, "mxadmin", op), 300)

	pier := conceptCard(t, deckAs(t, env, f, pManager), "pier")
	assert.True(t, pier.Author.unnamed(), "a cause another member pushed credits nobody")
	assert.Equal(t, keepRefusedUnknownAuthor, pier.KeepRefused)
}

// Under the block policy, a tool's work is the work of the member who issued
// its token, resolved from the stamp on the segment the tool pushed: the
// issuer's keep is refused, and another member keeps it.
func TestContextDeck_ToolWorkUnderSoDBlockIsTheIssuersOwn(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
	d, rule := recordRule(t, f.KeyA, "", "mx-tool-rule")
	require.Less(t, env.commitOps(t, pTool, f, f.A, "mxtool", desktopOps(t, d, f.KeyA)...), 300)
	ruleCard := func(c contextDeckCard) bool { return c.Item.ID == rule.ID }

	rec := serve(t, env.s, http.MethodGet, "/api/v1/test/"+f.A+"/context/deck", env.owner, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var issuerDeck contextDeckResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &issuerDeck))
	own := deckCardWhere(t, issuerDeck, ruleCard)
	assert.Equal(t, string(contextop.ActorTool), own.Author.Kind)
	assert.True(t, own.OwnWork, "the token's issuer directed the tool")
	assert.NotContains(t, own.Actions, deckActionKeep)
	assert.Equal(t, keepRefusedOwnWork, own.KeepRefused)

	peer := deckCardWhere(t, deckAs(t, env, f, pAdmin), ruleCard)
	assert.Equal(t, contextop.BasisAgentAuthored, peer.Basis)
	assert.Contains(t, peer.Actions, deckActionKeep)
}

// A card that offers no keep says why, and one that offers a keep says
// nothing.
func TestContextDeckCardJudge_KeepRefused(t *testing.T) {
	all := platauth.PermManageTerms | platauth.PermManageVoice
	ada := deckReviewer{userID: "u1", name: "Ada", perms: all}
	tests := []struct {
		name   string
		author contextDeckAuthor
		status string
		rv     deckReviewer
		bound  bool
		want   string
	}{
		{"another person's concept", contextDeckAuthor{Kind: "person", Name: "Bea"}, "", ada, true, ""},
		{"an agent's concept", contextDeckAuthor{Kind: "agent", Name: "Claude", AgentAuthored: true}, "", ada, true, ""},
		{"the reader's own concept", contextDeckAuthor{Kind: "person", userID: "u1"}, "", ada, true, keepRefusedOwnWork},
		{"a concept nobody is recorded as writing", contextDeckAuthor{Kind: "person"}, "", ada, true, keepRefusedUnknownAuthor},
		{"the sole member keeps a concept nobody is recorded as writing", contextDeckAuthor{Kind: "person"}, "",
			deckReviewer{userID: "u1", name: "Ada", perms: all, solo: true}, true, ""},
		{"a contested item", contextDeckAuthor{Kind: "person", Name: "Bea"}, string(contextop.StatusContested), ada, true, keepRefusedContested},
		{"a reader who may not decide it", contextDeckAuthor{Kind: "person", Name: "Bea"}, "", deckReviewer{userID: "u1", name: "Ada"}, true, keepRefusedNoPermission},
		{"an unbound project", contextDeckAuthor{Kind: "person", Name: "Bea"}, "", ada, false, ""},
		{"an agent a file's history names, read by its importer", contextDeckAuthor{Kind: "agent", Name: "Claude", AgentAuthored: true,
			importer: &contextDeckAuthor{Kind: "person", Name: "Ada", userID: "u1"}}, "", ada, true, keepRefusedOwnWork},
		{"an agent a file's history names, read by another member", contextDeckAuthor{Kind: "agent", Name: "Claude", AgentAuthored: true,
			importer: &contextDeckAuthor{Kind: "person", Name: "Bea", userID: "u2"}}, "", ada, true, ""},
		{"a tool no record names an issuer for, under block", contextDeckAuthor{Kind: "tool", Name: "bot", AgentAuthored: true}, "",
			deckReviewer{userID: "u1", name: "Ada", perms: all, sod: platauth.SoDBlock}, true, keepRefusedUnknownAuthor},
		{"a tool no record names an issuer for, policy off", contextDeckAuthor{Kind: "tool", Name: "bot", AgentAuthored: true}, "",
			deckReviewer{userID: "u1", name: "Ada", perms: all}, true, ""},
		{"the server's own scan, under block", contextDeckAuthor{Kind: "tool", Name: "context-scan", AgentAuthored: true, system: true}, "",
			deckReviewer{userID: "u1", name: "Ada", perms: all, sod: platauth.SoDBlock}, true, ""},
		{"an agent the reader directed, under block", contextDeckAuthor{Kind: "agent", Name: "Claude", AgentAuthored: true, directedBy: "u1"}, "",
			deckReviewer{userID: "u1", name: "Ada", perms: all, sod: platauth.SoDBlock}, true, keepRefusedOwnWork},
		{"an agent another member directed, under block", contextDeckAuthor{Kind: "agent", Name: "Claude", AgentAuthored: true, directedBy: "u2"}, "",
			deckReviewer{userID: "u1", name: "Ada", perms: all, sod: platauth.SoDBlock}, true, ""},
		{"the sole member keeps an agent they directed, under block", contextDeckAuthor{Kind: "agent", Name: "Claude", AgentAuthored: true, directedBy: "u1"}, "",
			deckReviewer{userID: "u1", name: "Ada", perms: all, sod: platauth.SoDBlock, solo: true}, true, ""},
		{"an agent the reader directed, under warn", contextDeckAuthor{Kind: "agent", Name: "Claude", AgentAuthored: true, directedBy: "u1"}, "",
			deckReviewer{userID: "u1", name: "Ada", perms: all, sod: platauth.SoDWarn}, true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			card := contextDeckCard{Kind: deckKindConcept, Status: tt.status, Author: tt.author}
			card.judge(tt.rv, platauth.PermManageTerms, true, tt.bound, false)
			assert.Equal(t, tt.want, card.KeepRefused)
			assert.Equal(t, tt.want == "" && tt.bound, slices.Contains(card.Actions, deckActionKeep))
		})
	}
}
