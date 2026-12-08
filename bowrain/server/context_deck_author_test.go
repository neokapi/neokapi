package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// pushImportedTerm pushes, as the manager, what `kapi store import` and
// `kapi push` send for one concept read from a terms file: the import
// operation, which carries who wrote the file, and the concept itself.
func pushImportedTerm(t *testing.T, env *matrixEnv, f *matrixFixture, source, target string, written *contextop.Authorship) {
	t.Helper()
	d := newDesktop(t, f.KeyA)
	_, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), contextop.Record{
		Project: f.KeyA,
		Actor:   contextop.Actor{Kind: contextop.ActorPerson},
		Kind:    contextop.KindImport,
		Subject: contextop.Subject{Kind: contextop.SubjectNote, Text: "terms bundle .kapi/profiles/source/terms.json, 1 concept"},
		Import: &contextop.ImportSource{
			Source: contextop.ImportTerms, Path: ".kapi/profiles/source/terms.json", Count: 1, WrittenBy: written,
		},
	})
	require.NoError(t, err)
	pushConcept(t, env, f, source, target, desktopOps(t, d, f.KeyA)...)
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

// A term an agent wrote, imported and pushed by a manager, is the agent's
// work done for the manager: the card says so, and offers the manager a keep
// on the agent_authored basis.
func TestContextDeck_ImportedTermWrittenByAnAgent(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	pushImportedTerm(t, env, f, "project", "prosjekt", &contextop.Authorship{
		Commit: "c1", Name: "Manager", Email: matrixManager + "@example.com", Agent: "Claude", Session: "session_x",
	})

	card := conceptCard(t, deckAs(t, env, f, pManager), "project")
	assert.Equal(t, string(contextop.ActorAgent), card.Author.Kind)
	assert.Equal(t, "Claude", card.Author.Name)
	assert.Equal(t, "session_x", card.Author.Session)
	assert.Equal(t, matrixManager, card.Author.OnBehalfOf, "the agent ran for the member who pushed it")
	assert.True(t, card.Author.AgentAuthored)
	assert.Equal(t, contextop.BasisAgentAuthored, card.Basis)
	assert.Contains(t, card.Actions, deckActionKeep)
	assert.Empty(t, card.KeepRefused)
	assert.False(t, card.OwnWork)
}

// An agent's commit whose author is no member of the workspace is still the
// agent's work for the member who pushed it.
func TestContextDeck_ImportedTermForTheImporterWhenTheCommitAuthorIsNoMember(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	pushImportedTerm(t, env, f, "workspace", "arbeidsområde", &contextop.Authorship{
		Commit: "c2", Name: "Someone", Email: "someone@elsewhere.example", Agent: "Codex",
	})

	card := conceptCard(t, deckAs(t, env, f, pManager), "workspace")
	assert.Equal(t, "Codex", card.Author.Name)
	assert.Equal(t, matrixManager, card.Author.OnBehalfOf)
	assert.Equal(t, contextop.BasisAgentAuthored, card.Basis)
}

// With no history, the member who pushed the import wrote the term: their own
// work, which another member keeps.
func TestContextDeck_ImportedTermWithoutHistoryIsThePushers(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	pushImportedTerm(t, env, f, "collection", "samling", nil)

	own := conceptCard(t, deckAs(t, env, f, pManager), "collection")
	assert.Equal(t, string(contextop.ActorPerson), own.Author.Kind)
	assert.Equal(t, matrixManager, own.Author.Name)
	assert.True(t, own.OwnWork)
	assert.NotContains(t, own.Actions, deckActionKeep)
	assert.Equal(t, keepRefusedOwnWork, own.KeepRefused)

	peer := conceptCard(t, deckAs(t, env, f, pAdmin), "collection")
	assert.Equal(t, contextop.BasisPeer, peer.Basis)
	assert.Contains(t, peer.Actions, deckActionKeep)
}

// A commit a person wrote alone credits nobody but the member who pushed
// it, whatever address the commit names: git takes any address, so a pusher
// cannot credit their own work to a colleague and keep it as a peer.
func TestContextDeck_ImportedTermByAPersonStaysThePushers(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	pushImportedTerm(t, env, f, "branch", "grein", &contextop.Authorship{
		Commit: "c3", Name: matrixAdmin, Email: matrixAdmin + "@example.com",
	})

	card := conceptCard(t, deckAs(t, env, f, pManager), "branch")
	assert.Equal(t, string(contextop.ActorPerson), card.Author.Kind)
	assert.Equal(t, matrixManager, card.Author.Name)
	assert.True(t, card.OwnWork)
	assert.NotContains(t, card.Actions, deckActionKeep)
	assert.Equal(t, keepRefusedOwnWork, card.KeepRefused)
}

// A concept no record names an author for offers no keep in a workspace of
// several members, and the card says why.
func TestContextDeck_UnknownAuthorSaysWhyNoKeep(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	pushConcept(t, env, f, "stream", "strøm")

	card := conceptCard(t, deckAs(t, env, f, pManager), "stream")
	assert.Empty(t, card.Author.Name)
	assert.NotContains(t, card.Actions, deckActionKeep)
	assert.Equal(t, keepRefusedUnknownAuthor, card.KeepRefused)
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

// Under the block policy, agent work counts as the work of the member who
// pushed it: they directed the agent. A Claude trailer on an import then
// refuses that member's keep and leaves the keep to another member, so naming
// an agent never removes the separation-of-duties check.
func TestContextDeck_AgentWorkUnderSoDBlockIsThePushersOwn(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
	pushImportedTerm(t, env, f, "harbour", "havn", &contextop.Authorship{
		Commit: "c4", Name: "Manager", Email: matrixManager + "@example.com", Agent: "Claude",
	})

	own := conceptCard(t, deckAs(t, env, f, pManager), "harbour")
	assert.Equal(t, "Claude", own.Author.Name, "the card still names the agent")
	assert.True(t, own.Author.AgentAuthored)
	assert.True(t, own.OwnWork)
	assert.Empty(t, own.Basis)
	assert.NotContains(t, own.Actions, deckActionKeep)
	assert.Equal(t, keepRefusedOwnWork, own.KeepRefused)
	status, raw := env.send(t, pManager, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/deck/decide",
		contextDeckDecideRequest{Item: own.Item, Revision: own.Revision, BaseRevision: own.BaseRevision, Action: deckActionKeep})
	assert.Equal(t, http.StatusForbidden, status, string(raw))

	peer := conceptCard(t, deckAs(t, env, f, pAdmin), "harbour")
	assert.Equal(t, contextop.BasisAgentAuthored, peer.Basis)
	assert.Contains(t, peer.Actions, deckActionKeep)
	status, raw = env.send(t, pAdmin, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/deck/decide",
		contextDeckDecideRequest{Item: peer.Item, Revision: peer.Revision, BaseRevision: peer.BaseRevision, Action: deckActionKeep})
	assert.Equal(t, http.StatusOK, status, string(raw))
}

// With the policy off, the member who pushed an agent's work keeps it, on the
// agent_authored basis.
func TestContextDeck_AgentWorkWithSoDOffIsKeptByThePusher(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDOff))
	pushImportedTerm(t, env, f, "pier", "brygge", &contextop.Authorship{Commit: "c5", Agent: "Claude"})

	card := conceptCard(t, deckAs(t, env, f, pManager), "pier")
	assert.Equal(t, contextop.BasisAgentAuthored, card.Basis)
	assert.Contains(t, card.Actions, deckActionKeep)
}
