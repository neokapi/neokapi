package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// importedTerm pushes, as p, what `kapi store import` and `kapi push` send
// for one concept read from a terms file: the import operation, carrying
// what the file's git history says, and the terms write that read the
// concept in, which names the import as its cause. It returns the import's
// id.
func importedTerm(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, writer, id, source, target string, written *contextop.Authorship, rows map[string]contextop.Authorship) string {
	t.Helper()
	return pushImport(t, env, f, p, writer, importPush{id: id, source: source, target: target, written: written, rows: rows, at: time.Now()})
}

// importPush is one import pushImport sends: the concept it reads in, what
// the file's history says, and the instant its operation ids are drawn at,
// which a client chooses.
type importPush struct {
	id, source, target string
	written            *contextop.Authorship
	rows               map[string]contextop.Authorship
	at                 time.Time
}

// pushImport is importedTerm with the import's op ids chosen.
func pushImport(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, writer string, in importPush) string {
	t.Helper()
	d := newDesktop(t, f.KeyA)
	importID := workspace.NewOpID(in.at, "")
	_, err := contextop.NewLedger(d.ws, nil).AppendAs(t.Context(), importID, contextop.Record{
		Project: f.KeyA,
		Actor:   optypes.Actor{Kind: optypes.ActorPerson},
		At:      in.at,
		Kind:    contextop.KindImport,
		Subject: optypes.Subject{Kind: optypes.SubjectNote, Text: "terms bundle .kapi/profiles/source/terms.json, 1 concept"},
		Import: &contextop.ImportSource{
			Source: contextop.ImportTerms, Path: ".kapi/profiles/source/terms.json", Count: 1, WrittenBy: in.written, Rows: in.rows,
		},
	})
	require.NoError(t, err)
	op := termsWriteOp(t, f, in.id, in.source, in.target, projector.Origin{By: "import", Source: ".kapi/profiles/source/terms.json", Cause: importID})
	op.At, op.ID = in.at, workspace.NewOpID(in.at, importID)
	_, err = d.ws.Record(t.Context(), op)
	require.NoError(t, err)
	require.Less(t, env.commitOps(t, p, f, f.A, writer, desktopOps(t, d, f.KeyA)...), 300)
	return importID
}

// termsWriteOp is a checkout's terms write putting one concept.
func termsWriteOp(t *testing.T, f *matrixFixture, id, source, target string, origin projector.Origin) workspace.Op {
	t.Helper()
	op, err := projector.TermsWrite(f.KeyA, time.Now(), origin, projector.TermsChange{PutConcepts: []termtypes.Concept{{
		ID: id, Definition: "a body of work",
		Terms: []termtypes.Term{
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

// mineAs reads the deck under Mine, where a card the reader wrote and may not
// keep shows, read-only.
func mineAs(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind) contextDeckResponse {
	t.Helper()
	status, raw := env.send(t, p, f, http.MethodGet, "/api/v1/test/"+f.A+"/context/deck?coauthored=mine", nil)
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

// keepAs sends a keep of a card as a principal and returns the status. A
// card that approves a waiting change sends back what it showed of it.
func keepAs(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, card contextDeckCard) (int, string) {
	t.Helper()
	req := contextDeckDecideRequest{Item: card.Item, Revision: card.Revision, BaseRevision: card.BaseRevision, Action: deckActionKeep}
	if card.Approval != nil {
		req.Approval = &reviewShown{Waiting: card.Approval.Waiting, Digest: card.Approval.Digest}
	}
	status, raw := env.send(t, p, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/deck/decide", req)
	return status, string(raw)
}

var claude = &contextop.Authorship{Commit: "c1", Name: "Someone", Email: "someone@elsewhere.example", Agent: "Claude", Session: "session_x"}

// The agent a file's git history names co-authored the item, and the member
// who pushed the import directed it: under every policy, including block,
// that member self-reviews it under every policy, including block, and
// another member keeps it with the agent_authored basis.
func TestContextDeck_ImportedAgentWorkIsDirectedByItsPusher(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
	importedTerm(t, env, f, pManager, "mxmanager", "c-project", "project", "prosjekt", claude, nil)
	importedTerm(t, env, f, pManager, "mxmanager", "c-island", "island", "øy", claude, nil)

	own := conceptCard(t, deckAs(t, env, f, pManager), "project")
	assert.Equal(t, string(optypes.ActorAgent), own.Author.Kind)
	assert.Equal(t, "Claude", own.Author.Name)
	assert.Equal(t, "session_x", own.Author.Session)
	assert.Equal(t, matrixManager, own.Author.OnBehalfOf)
	assert.True(t, own.Author.AgentAuthored)
	assert.False(t, own.OwnWork)
	assert.Equal(t, contextop.BasisSelfReview, own.Basis, "in a team under block, the director's keep is a self-review")
	assert.Contains(t, own.Actions, deckActionKeep)
	status, raw := keepAs(t, env, f, pManager, own)
	assert.Equal(t, http.StatusOK, status, raw)

	peer := conceptCard(t, deckAs(t, env, f, pAdmin), "island")
	assert.Equal(t, "Claude", peer.Author.Name, "every reader sees the agent")
	assert.Equal(t, contextop.BasisAgentAuthored, peer.Basis)
	assert.Contains(t, peer.Actions, deckActionKeep)
	status, raw = keepAs(t, env, f, pAdmin, peer)
	assert.Equal(t, http.StatusOK, status, raw)
}

// With no history, the member who pushed the import wrote the term: their
// own work, which another member keeps under block.
func TestContextDeck_ImportedTermWithoutHistoryIsThePushers(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
	importedTerm(t, env, f, pManager, "mxmanager", "c-collection", "collection", "samling", nil, nil)

	own := conceptCard(t, mineAs(t, env, f, pManager), "collection")
	assert.Equal(t, string(optypes.ActorPerson), own.Author.Kind)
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
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
	importedTerm(t, env, f, pManager, "mxmanager", "c-branch", "branch", "grein",
		&contextop.Authorship{Commit: "c3", Name: matrixAdmin, Email: matrixAdmin + "@example.com"}, nil)

	card := conceptCard(t, mineAs(t, env, f, pManager), "branch")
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
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
	importedTerm(t, env, f, pManager, "mxmanager", "c-harbour", "harbour", "havn", nil, nil)
	importedTerm(t, env, f, pAdmin, "mxadmin", "c-harbour", "harbour", "havn", claude,
		map[string]contextop.Authorship{"harbour": *claude})

	card := conceptCard(t, mineAs(t, env, f, pManager), "harbour")
	assert.Equal(t, string(optypes.ActorPerson), card.Author.Kind)
	assert.Equal(t, matrixManager, card.Author.Name, "the creating import's pusher stays the author")
	assert.True(t, card.OwnWork)
	assert.Equal(t, keepRefusedOwnWork, card.KeepRefused)

	peer := conceptCard(t, deckAs(t, env, f, pAdmin), "harbour")
	assert.Equal(t, matrixManager, peer.Author.Name)
	assert.Equal(t, contextop.BasisPeer, peer.Basis)
}

// An import whose actor names a colleague is refused at the push, as
// another account's work, and leaves no card.
func TestContextDeck_ImportActorNamingAColleagueIsRefused(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	d := newDesktop(t, f.KeyA)
	importID := workspace.NewOpID(time.Now(), "")
	_, err := contextop.NewLedger(d.ws, nil).AppendAs(t.Context(), importID, contextop.Record{
		Project: f.KeyA,
		Actor:   optypes.Actor{Kind: optypes.ActorPerson, Name: matrixAdmin},
		Kind:    contextop.KindImport,
		Subject: optypes.Subject{Kind: optypes.SubjectNote, Text: "terms bundle, 1 concept"},
		Import:  &contextop.ImportSource{Source: contextop.ImportTerms, Path: ".kapi/profiles/source/terms.json", Count: 1},
	})
	require.NoError(t, err)
	_, err = d.ws.Record(t.Context(), termsWriteOp(t, f, "c-quay", "quay", "kai", projector.Origin{By: "import", Cause: importID}))
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, env.commitOps(t, pManager, f, f.A, "mxmanager", desktopOps(t, d, f.KeyA)...))

	deck := deckAs(t, env, f, pAdmin)
	assert.False(t, slices.ContainsFunc(deck.Cards, func(c contextDeckCard) bool {
		return len(c.Terms) > 0 && c.Terms[0].Text == "quay"
	}), "nothing of the refused push lands")
}

// Op ids are drawn by the client, so an import pushed later with ids dated
// before the creating write claims nothing: the write the server accepted
// first created the item.
func TestContextDeck_BackdatedImportDoesNotClaimTheItem(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	importedTerm(t, env, f, pManager, "mxmanager", "c-pier", "pier", "brygge", nil, nil)
	pushImport(t, env, f, pAdmin, "mxadmin", importPush{
		id: "c-pier", source: "pier", target: "brygge", at: time.Now().Add(-24 * time.Hour),
		written: claude, rows: map[string]contextop.Authorship{"pier": *claude},
	})

	card := conceptCard(t, mineAs(t, env, f, pManager), "pier")
	assert.Equal(t, string(optypes.ActorPerson), card.Author.Kind)
	assert.Equal(t, matrixManager, card.Author.Name, "the first accepted write's import is credited")
	assert.True(t, card.OwnWork)

	peer := conceptCard(t, deckAs(t, env, f, pAdmin), "pier")
	assert.Equal(t, matrixManager, peer.Author.Name)
	assert.False(t, peer.OwnWork)
	assert.Equal(t, contextop.BasisPeer, peer.Basis)
}

// legacySource is the file the import writes of these tests read.
const legacySource = ".kapi/profiles/source/terms.json"

// pushAttribution pushes, as a principal, an import record of legacySource
// that carries who wrote rows of the file and writes nothing to the store:
// what kapi records for a file read before imports named their operation.
func pushAttribution(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, writer string, rows map[string]contextop.Authorship) {
	t.Helper()
	d := newDesktop(t, f.KeyA)
	_, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), contextop.Record{
		Project: f.KeyA,
		Actor:   optypes.Actor{Kind: optypes.ActorPerson},
		Kind:    contextop.KindImport,
		Subject: optypes.Subject{Kind: optypes.SubjectNote, Text: "terms bundle " + legacySource + ", 0 concepts"},
		Import:  &contextop.ImportSource{Source: contextop.ImportTerms, Path: legacySource, Rows: rows, Attributes: true},
	})
	require.NoError(t, err)
	require.Less(t, env.commitOps(t, p, f, f.A, writer, desktopOps(t, d, f.KeyA)...), 300)
}

// A store write an import made before imports named their operation
// (projector.Origin.Cause empty) is credited to the member the server
// stamped on it: their own work, which another member keeps. The git
// authorship a later import of the same file by the same member carries is
// shown, and never decides a keep; one another member pushed is not shown.
func TestContextDeck_ImportWriteWithoutACauseIsTheStampedMembers(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
	legacy := func(id, source, target string) workspace.Op {
		return termsWriteOp(t, f, id, source, target, projector.Origin{By: "import", Source: legacySource})
	}
	require.Less(t, env.commitOps(t, pManager, f, f.A, "mxmanager", legacy("c-anchor", "anchor", "anker"), legacy("c-buoy", "buoy", "bøye")), 300)

	own := conceptCard(t, mineAs(t, env, f, pManager), "anchor")
	assert.Equal(t, matrixManager, own.Author.Name, "the member stamped on the write")
	assert.True(t, own.OwnWork)
	assert.Equal(t, keepRefusedOwnWork, own.KeepRefused)
	peer := conceptCard(t, deckAs(t, env, f, pAdmin), "anchor")
	assert.Equal(t, contextop.BasisPeer, peer.Basis)
	assert.Contains(t, peer.Actions, deckActionKeep)

	pushAttribution(t, env, f, pAdmin, "mxadmin", map[string]contextop.Authorship{"buoy": *claude})
	pushAttribution(t, env, f, pManager, "mxmanager", map[string]contextop.Authorship{"anchor": *claude})

	anchor := conceptCard(t, deckAs(t, env, f, pManager), "anchor")
	assert.Equal(t, "Claude", anchor.Author.Name, "the history the stamped member's import carries is shown")
	assert.Equal(t, matrixManager, anchor.Author.OnBehalfOf)
	assert.Empty(t, anchor.KeepRefused, "the stamped member directed the agent the history names")
	assert.Equal(t, contextop.BasisSelfReview, anchor.Basis)
	assert.Nil(t, anchor.Origin, "a record that only says who wrote the file brought no item")
	assert.Equal(t, contextop.BasisAgentAuthored, conceptCard(t, deckAs(t, env, f, pAdmin), "anchor").Basis)

	buoy := conceptCard(t, deckAs(t, env, f, pAdmin), "buoy")
	assert.Equal(t, matrixManager, buoy.Author.Name, "another member's import of the file names nobody")
	assert.Equal(t, contextop.BasisPeer, buoy.Basis)
}

// An item no import provably created is credited to the member the server
// stamped on its write: neither an import pushed beside it nor one it names
// as its cause from another member's segment changes the author.
func TestContextDeck_AnImportNothingProvesIsThePushers(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))

	// An import op rides in the same push as a concept the push's terms part
	// creates. The server's write names no import, so nothing links them.
	d := newDesktop(t, f.KeyA)
	_, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), contextop.Record{
		Project: f.KeyA,
		Actor:   optypes.Actor{Kind: optypes.ActorPerson},
		Kind:    contextop.KindImport,
		Subject: optypes.Subject{Kind: optypes.SubjectNote, Text: "terms bundle terms.json, 1 concept"},
		Import:  &contextop.ImportSource{Source: contextop.ImportTerms, Path: "terms.json", Count: 1, WrittenBy: claude},
	})
	require.NoError(t, err)
	pushConcept(t, env, f, "stream", "strøm", desktopOps(t, d, f.KeyA)...)

	card := conceptCard(t, mineAs(t, env, f, pManager), "stream")
	assert.Equal(t, string(optypes.ActorPerson), card.Author.Kind, "an import near in time does not lend its history")
	assert.Equal(t, matrixManager, card.Author.Name)
	assert.NotContains(t, card.Actions, deckActionKeep)
	assert.Equal(t, keepRefusedOwnWork, card.KeepRefused)

	// The manager's import, and a write naming it as cause that the admin
	// pushed: the two pushers differ, so the import is not credited.
	importID := importedTerm(t, env, f, pManager, "mxmanager", "c-dock", "dock", "dokk", claude, nil)
	op := termsWriteOp(t, f, "c-pier", "pier", "brygge", projector.Origin{By: "import", Cause: importID})
	require.Less(t, env.commitOps(t, pAdmin, f, f.A, "mxadmin", op), 300)

	pier := conceptCard(t, deckAs(t, env, f, pManager), "pier")
	assert.Equal(t, string(optypes.ActorPerson), pier.Author.Kind)
	assert.Equal(t, matrixAdmin, pier.Author.Name, "a cause another member pushed is not the writer's, and the stamp is")
	assert.Equal(t, contextop.BasisPeer, pier.Basis)
}

// Under the block policy, a tool's work is directed by the member who issued
// its token, resolved from the stamp on the segment the tool pushed. In a
// team under block the issuer self-reviews it first, and another member keeps
// it on the agent_authored basis.
func TestContextDeck_ToolWorkUnderSoDBlockIsKeptByItsIssuer(t *testing.T) {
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
	assert.Equal(t, string(optypes.ActorTool), own.Author.Kind)
	assert.False(t, own.OwnWork, "a tool's work is not hand-written by its issuer")
	ownerName := env.s.personName(t.Context(), matrixOwner)
	require.NotEqual(t, matrixOwner, ownerName)
	assert.Equal(t, ownerName, own.Author.OnBehalfOf, "the issuer shows by name, never by id")
	assert.False(t, own.Author.namesAgent(), "a tool run is not an agent's co-authorship")
	assert.Equal(t, contextop.BasisSelfReview, own.Basis, "the issuer reviews it first; a peer decides")
	assert.Contains(t, own.Actions, deckActionKeep)
	assert.Empty(t, own.KeepRefused)

	peer := deckCardWhere(t, deckAs(t, env, f, pAdmin), ruleCard)
	assert.Equal(t, contextop.BasisAgentAuthored, peer.Basis)
	assert.Contains(t, peer.Actions, deckActionKeep)
}

// The scan's identity is a concept property a client can write, so it
// proves nothing. A concept a member wrote naming the scan as its proposer is
// that member's. Under block, a candidate the scan filed has no keep basis
// until a record proves a server job's work its own (#4205).
func TestContextDeck_ScanIdentityIsNotTheScans(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))

	forged, err := projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: "push"}, projector.TermsChange{PutConcepts: []termtypes.Concept{{
		ID: "c-forged-candidate", Definition: "a place ships tie up",
		Terms: []termtypes.Term{{Text: "wharf", Locale: "en", Status: model.TermProposed}},
		Properties: map[string]string{
			termcandidate.PropProposedBy: termcandidate.ScanIdentity,
			termcandidate.PropProject:    f.A,
		},
	}}})
	require.NoError(t, err)
	forged.ID = workspace.NewOpID(time.Now(), "")
	d := newDesktop(t, f.KeyA)
	_, err = d.ws.Record(t.Context(), forged)
	require.NoError(t, err)
	require.Less(t, env.commitOps(t, pManager, f, f.A, "mxmanager", desktopOps(t, d, f.KeyA)...), 300)

	// The scan files into the store; it records no log write, so no
	// member's stamp is on the candidate.
	tb, err := sqlterms.NewPostgresStoreFromDBContext(t.Context(), env.s.wsStores.pgDB, storekeytest.Key(t, "test"))
	require.NoError(t, err)
	_, err = termcandidate.File(t.Context(), tb, f.A, "en",
		[]termcandidate.Candidate{{Term: "jetty", Definition: "a structure built out into the water"}},
		nil, termcandidate.ScanIdentity, time.Now().UTC(), termcandidate.Scan{})
	require.NoError(t, err)

	fake := conceptCard(t, mineAs(t, env, f, pManager), "wharf")
	assert.Equal(t, string(optypes.ActorPerson), fake.Author.Kind, "a member's write is not the scan's work")
	assert.Equal(t, matrixManager, fake.Author.Name)
	assert.Empty(t, fake.Basis)
	assert.Equal(t, keepRefusedOwnWork, fake.KeepRefused)

	filed := conceptCard(t, deckAs(t, env, f, pManager), "jetty")
	assert.Empty(t, filed.Basis, "a row no system write in the log put is not the scan's work")
	assert.Equal(t, keepRefusedUnknownAuthor, filed.KeepRefused)

	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDOff))
	off := deckAs(t, env, f, pAdmin)
	assert.Equal(t, contextop.BasisAgentAuthored, conceptCard(t, off, "jetty").Basis, "without the policy a tool's work is keepable")
}

// A candidate the scan files on the server's own account, a system write in
// the log, is the scan's work, directed by the member who requested the scan.
// That member keeps it as a tool's, as another member does. A scan nobody requested leaves its candidates with no
// director, so under block nobody can keep them on its behalf. Once a
// member's write puts a concept too, it is no longer only the scan's, and
// the requester recorded on it directs nothing.
func TestContextDeck_ScanFilingIsTheScans(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
	tb, err := env.s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	sys := principal.WithContext(t.Context(), principal.SystemOf(f.A))
	res, err := termcandidate.File(sys, tb, f.A, "en",
		[]termcandidate.Candidate{{Term: "slipway"}, {Term: "bollard"}}, nil, termcandidate.ScanIdentity, time.Now().UTC(),
		termcandidate.Scan{RequestedBy: []string{matrixManager}})
	require.NoError(t, err)
	require.Len(t, res.Filed, 2)
	_, err = termcandidate.File(sys, tb, f.A, "en",
		[]termcandidate.Candidate{{Term: "capstan"}}, nil, termcandidate.ScanIdentity, time.Now().UTC(), termcandidate.Scan{})
	require.NoError(t, err)

	requester := conceptCard(t, deckAs(t, env, f, pManager), "slipway")
	assert.Equal(t, contextop.BasisSelfReview, requester.Basis, "the member who asked for the scan directed it, so they self-review it")
	assert.Contains(t, requester.Actions, deckActionKeep)
	peer := conceptCard(t, deckAs(t, env, f, pAdmin), "slipway")
	assert.Equal(t, contextop.BasisAgentAuthored, peer.Basis)
	assert.Contains(t, peer.Actions, deckActionKeep)

	for _, p := range []principalKind{pManager, pAdmin} {
		unasked := conceptCard(t, deckAs(t, env, f, p), "capstan")
		assert.Empty(t, unasked.Basis, p)
		assert.Equal(t, keepRefusedUnknownAuthor, unasked.KeepRefused, "a scan nobody requested has no director: %s", p)
	}

	// A member's write that puts the second candidate again.
	cp, _, err := tb.GetConcept(t.Context(), res.Filed[1])
	require.NoError(t, err)
	op, err := projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: "push"}, env.over(t, f, projector.TermsChange{PutConcepts: []termtypes.Concept{cp}}))
	require.NoError(t, err)
	op.ID = workspace.NewOpID(time.Now(), "")
	d := newDesktop(t, f.KeyA)
	_, err = d.ws.Record(t.Context(), op)
	require.NoError(t, err)
	require.Less(t, env.commitOps(t, pManager, f, f.A, "mxmanager", desktopOps(t, d, f.KeyA)...), 300)
	touched := conceptCard(t, deckAs(t, env, f, pAdmin), "bollard")
	assert.Empty(t, touched.Basis)
	assert.Equal(t, keepRefusedUnknownAuthor, touched.KeepRefused)
}

// No token may carry a tool name the server's own work is filed under, so
// none can pose as the scan or the corrections loop.
func TestMintToolToken_RefusesAReservedName(t *testing.T) {
	for _, name := range platauth.ReservedToolNames {
		require.ErrorIs(t, platauth.ValidateToolName(name), platauth.ErrReservedToolName, name)
		identity := platauth.ToolIdentityPrefix + name
		assert.Contains(t, []string{termcandidate.ScanIdentity, termcandidate.ProposerIdentity, termcandidate.CorrectionsIdentity}, identity)
	}
	assert.NoError(t, platauth.ValidateToolName("context-scanner"))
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
		{"a contested item", contextDeckAuthor{Kind: "person", Name: "Bea"}, string(optypes.StatusContested), ada, true, keepRefusedContested},
		{"a reader who may not decide it", contextDeckAuthor{Kind: "person", Name: "Bea"}, "", deckReviewer{userID: "u1", name: "Ada"}, true, keepRefusedNoPermission},
		{"an unbound project", contextDeckAuthor{Kind: "person", Name: "Bea"}, "", ada, false, ""},
		{"an agent a file's history names, read by its importer", contextDeckAuthor{Kind: "agent", Name: "Claude", AgentAuthored: true,
			importer: &contextDeckAuthor{Kind: "person", Name: "Ada", userID: "u1"}}, "", ada, true, ""},
		{"an agent a file's history names, read by its importer, under block", contextDeckAuthor{Kind: "agent", Name: "Claude", AgentAuthored: true,
			importer: &contextDeckAuthor{Kind: "person", Name: "Ada", userID: "u1"}}, "", deckReviewer{userID: "u1", name: "Ada", perms: all, sod: platauth.SoDBlock}, true, ""},
		{"an agent a file's history names, read by another member", contextDeckAuthor{Kind: "agent", Name: "Claude", AgentAuthored: true,
			importer: &contextDeckAuthor{Kind: "person", Name: "Bea", userID: "u2"}}, "", ada, true, ""},
		{"a tool no record names an issuer for, under block", contextDeckAuthor{Kind: "tool", Name: "bot", AgentAuthored: true}, "",
			deckReviewer{userID: "u1", name: "Ada", perms: all, sod: platauth.SoDBlock}, true, keepRefusedUnknownAuthor},
		{"a tool no record names an issuer for, policy off", contextDeckAuthor{Kind: "tool", Name: "bot", AgentAuthored: true}, "",
			deckReviewer{userID: "u1", name: "Ada", perms: all}, true, ""},
		{"the scan's candidate, under block", contextDeckAuthor{Kind: "tool", Name: "context-scan", AgentAuthored: true}, "",
			deckReviewer{userID: "u1", name: "Ada", perms: all, sod: platauth.SoDBlock}, true, keepRefusedUnknownAuthor},
		{"an agent the reader directed, under block", contextDeckAuthor{Kind: "agent", Name: "Claude", AgentAuthored: true, directedBy: []string{"u1"}}, "",
			deckReviewer{userID: "u1", name: "Ada", perms: all, sod: platauth.SoDBlock}, true, ""},
		{"agent work the reader recorded and another member pushed, under block", contextDeckAuthor{Kind: "person", Name: "Ada", userID: "u1", Host: "claude-code", AgentAuthored: true, directedBy: []string{"u2", "u1"}}, "",
			deckReviewer{userID: "u1", name: "Ada", perms: all, sod: platauth.SoDBlock}, true, ""},
		{"the reader's own hand-written concept, under block", contextDeckAuthor{Kind: "person", userID: "u1"}, "",
			deckReviewer{userID: "u1", name: "Ada", perms: all, sod: platauth.SoDBlock}, true, keepRefusedOwnWork},
		{"the reader's own hand-written concept, read with an API token under warn", contextDeckAuthor{Kind: "person", userID: "u1"}, "",
			deckReviewer{userID: "u1", name: "Ada", perms: all, sod: platauth.SoDWarn}, true, keepRefusedOwnWork},
		{"an agent the reader directed, policy off", contextDeckAuthor{Kind: "agent", Name: "Claude", AgentAuthored: true, directedBy: []string{"u1"}}, "",
			deckReviewer{userID: "u1", name: "Ada", perms: all, sod: platauth.SoDOff}, true, ""},
		{"an agent another member directed, under block", contextDeckAuthor{Kind: "agent", Name: "Claude", AgentAuthored: true, directedBy: []string{"u2"}}, "",
			deckReviewer{userID: "u1", name: "Ada", perms: all, sod: platauth.SoDBlock}, true, ""},
		{"the sole member keeps an agent they directed, under block", contextDeckAuthor{Kind: "agent", Name: "Claude", AgentAuthored: true, directedBy: []string{"u1"}}, "",
			deckReviewer{userID: "u1", name: "Ada", perms: all, sod: platauth.SoDBlock, solo: true}, true, ""},
		{"an agent the reader directed, under warn", contextDeckAuthor{Kind: "agent", Name: "Claude", AgentAuthored: true, directedBy: []string{"u1"}}, "",
			deckReviewer{userID: "u1", name: "Ada", perms: all, sod: platauth.SoDWarn}, true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			card := contextDeckCard{Kind: deckKindConcept, Status: tt.status, Author: tt.author}
			card.judge(tt.rv, platauth.PermManageTerms, true, tt.bound, false)
			assert.Equal(t, tt.want, card.KeepRefused)
			assert.Equal(t, tt.want == "" && tt.bound, slices.Contains(card.Actions, deckActionKeep))
			if tt.author.AgentAuthored && tt.author.importer == nil && tt.want == "" && tt.bound {
				want := contextop.BasisAgentAuthored
				if slices.Contains(tt.author.directedBy, tt.rv.userID) && !tt.rv.solo && tt.rv.sod != "" && tt.rv.sod != platauth.SoDOff {
					want = contextop.BasisSelfReview
				}
				assert.Equal(t, want, card.Basis, "agent work is kept on the agent_authored basis, or self-reviewed by its director in a team under a policy")
			}
		})
	}
}

// The member who directed an agent keeps its work under every policy, and
// each such keep is a self-review the audit log records, with the policy it
// was made under. Another member's keep of the same kind of work records
// none.
func TestContextDeck_DirectorsKeepIsAudited(t *testing.T) {
	for _, mode := range []platauth.SoDMode{platauth.SoDOff, platauth.SoDWarn, platauth.SoDBlock} {
		t.Run(string(mode), func(t *testing.T) {
			env := newMatrixEnv(t, backendPostgres)
			f := env.fixture(t)
			require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", mode))
			snapshot, stop := collectEvents(t, env.s)
			defer stop()

			keep := func(p principalKind, ruleID string) {
				t.Helper()
				card := deckCardWhere(t, deckAs(t, env, f, p), func(c contextDeckCard) bool { return c.Item.ID == ruleID })
				require.Contains(t, card.Actions, deckActionKeep)
				status, raw := keepAs(t, env, f, p, card)
				require.Equal(t, http.StatusOK, status, raw)
			}
			selfReviews := func() []platev.Event {
				var out []platev.Event
				for _, ev := range snapshot() {
					if ev.Type == platev.EventType(eventContextSelfReview) {
						out = append(out, ev)
					}
				}
				return out
			}

			peerRule := env.pushAgentRuleSuggestion(t, f, f.A, f.KeyA)
			keep(pAdmin, peerRule)
			// Another word: nobody is asked about a rule that is in force.
			env.seq++
			ownRule := env.pushAgentRuleSuggestion(t, f, f.A, f.KeyA)
			rec := serve(t, env.s, http.MethodGet, "/api/v1/test/"+f.A+"/context/deck", env.owner, nil)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var deck contextDeckResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &deck))
			card := deckCardWhere(t, deck, func(c contextDeckCard) bool { return c.Item.ID == ownRule })
			require.Contains(t, card.Actions, deckActionKeep, "the director keeps their agent's work")
			rec = serve(t, env.s, http.MethodPost, "/api/v1/test/"+f.A+"/context/deck/decide", env.owner,
				contextDeckDecideRequest{Item: card.Item, Revision: card.Revision, BaseRevision: card.BaseRevision, Action: deckActionKeep})
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

			require.Eventually(t, func() bool { return len(selfReviews()) > 0 }, 2*time.Second, 20*time.Millisecond)
			got := selfReviews()
			require.Len(t, got, 1, "only the director's keep is a self-review")
			assert.Equal(t, matrixOwner, got[0].Data["actor"])
			assert.Equal(t, ownRule, got[0].Data["item"])
			assert.Equal(t, string(mode), got[0].Data["mode"])
			want := contextop.BasisSelfReview
			if mode == platauth.SoDOff {
				want = contextop.BasisAgentAuthored
			}
			assert.Equal(t, string(want), got[0].Data["basis"], "under a policy in a team the keep is a self-review; off, it decides")
			assert.Equal(t, "allow", got[0].Effect)
			assert.Equal(t, f.A, got[0].ProjectID)
		})
	}
}

// ?coauthored=agent narrows the deck to work an agent co-authored, and
// ?coauthored=mine to the part of it the reader directed. The counts name
// both, before either filter.
func TestContextDeck_CoAuthoredFilter(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
	rule := env.pushAgentRuleSuggestion(t, f, f.A, f.KeyA)
	importedTerm(t, env, f, pManager, "mxmanager", "c-island", "island", "øy", claude, nil)
	importedTerm(t, env, f, pManager, "mxmanager", "c-anchor", "anchor", "anker", nil, nil)

	deck := func(token, query string) contextDeckResponse {
		t.Helper()
		rec := serve(t, env.s, http.MethodGet, "/api/v1/test/"+f.A+"/context/deck"+query, token, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out contextDeckResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out
	}
	ids := func(d contextDeckResponse) []string {
		var out []string
		for _, c := range d.Cards {
			out = append(out, c.Item.ID)
		}
		return out
	}
	all := deck(env.owner, "")
	island := conceptCard(t, all, "island").Item.ID
	anchor := conceptCard(t, all, "anchor").Item.ID

	agent := deck(env.owner, "?coauthored=agent")
	assert.ElementsMatch(t, []string{rule, island}, ids(agent), "both agents' work, and no hand-written item")
	mine := deck(env.owner, "?coauthored=mine")
	assert.Equal(t, []string{rule}, ids(mine), "the owner directed the rule's agent, not the import's")
	assert.Equal(t, 1, mine.Counts.Mine)
	assert.Equal(t, 2, mine.Counts.Agent)
	assert.NotContains(t, ids(agent), anchor)

	status, raw := env.send(t, pManager, f, http.MethodGet, "/api/v1/test/"+f.A+"/context/deck?coauthored=mine", nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	var managers contextDeckResponse
	require.NoError(t, json.Unmarshal(raw, &managers))
	assert.ElementsMatch(t, []string{island, anchor}, ids(managers),
		"the agent the import's history names, which the member directed, and the term they wrote")
	assert.Equal(t, keepRefusedOwnWork, conceptCard(t, managers, "anchor").KeepRefused, "their own term shows read-only")
	assert.Equal(t, 2, managers.Counts.Mine)

	// Under block, a card the reader wrote and may not keep is out of their working deck,
	// and out of its counts.
	status, raw = env.send(t, pManager, f, http.MethodGet, "/api/v1/test/"+f.A+"/context/deck", nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	var managersAll contextDeckResponse
	require.NoError(t, json.Unmarshal(raw, &managersAll))
	assert.NotContains(t, ids(managersAll), anchor)
	assert.Contains(t, ids(managersAll), island)
	assert.Equal(t, len(managersAll.Cards), managersAll.Counts.Total)
	status, raw = env.send(t, pManager, f, http.MethodGet, "/api/v1/test/"+f.A+"/context/deck?coauthored=agent", nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	var managersAgent contextDeckResponse
	require.NoError(t, json.Unmarshal(raw, &managersAgent))
	assert.NotContains(t, ids(managersAgent), anchor)

	rec := serve(t, env.s, http.MethodGet, "/api/v1/test/"+f.A+"/context/deck?coauthored=everyone", env.owner, nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	// A session deals by the same filter.
	rec = serve(t, env.s, http.MethodPost, "/api/v1/test/"+f.A+"/context/sessions?coauthored=mine", env.owner, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var session contextSessionResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &session))
	var dealt []string
	for _, c := range session.Cards {
		dealt = append(dealt, c.Item.ID)
	}
	assert.Equal(t, []string{rule}, dealt)
	rec = serve(t, env.s, http.MethodPost, "/api/v1/test/"+f.A+"/context/sessions?coauthored=everyone", env.owner, nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
}

// In a team under a warn or block policy, the member who directed an agent
// reviews its work first: their keep is a self-review that puts nothing in
// force, the card leaves their deck, and a peer sees who self-reviewed it and
// decides it. With the policy off the director's keep decides.
func TestContextDeck_SelfReviewMovesTheCardToAPeer(t *testing.T) {
	for _, mode := range []platauth.SoDMode{platauth.SoDOff, platauth.SoDWarn, platauth.SoDBlock} {
		t.Run(string(mode), func(t *testing.T) {
			env := newMatrixEnv(t, backendPostgres)
			f := env.fixture(t)
			require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", mode))
			rule := env.pushAgentRuleSuggestion(t, f, f.A, f.KeyA)
			isRule := func(c contextDeckCard) bool { return c.Item.ID == rule }
			ownerDeck := func() contextDeckResponse {
				t.Helper()
				rec := serve(t, env.s, http.MethodGet, "/api/v1/test/"+f.A+"/context/deck", env.owner, nil)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				var out contextDeckResponse
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
				return out
			}
			decide := func(card contextDeckCard) contextDeckDecideResponse {
				t.Helper()
				rec := serve(t, env.s, http.MethodPost, "/api/v1/test/"+f.A+"/context/deck/decide", env.owner,
					contextDeckDecideRequest{Item: card.Item, Revision: card.Revision, BaseRevision: card.BaseRevision, Action: deckActionKeep})
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				var out contextDeckDecideResponse
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
				return out
			}

			own := deckCardWhere(t, ownerDeck(), isRule)
			require.Contains(t, own.Actions, deckActionKeep)
			if mode == platauth.SoDOff {
				assert.Equal(t, contextop.BasisAgentAuthored, own.Basis)
				assert.Equal(t, deckOutcomeKept, decide(own).Outcome, "with the policy off the director decides")
				assert.Empty(t, ownerDeck().Cards)
				return
			}
			assert.Equal(t, contextop.BasisSelfReview, own.Basis)
			assert.NotContains(t, own.Actions, deckActionEdit, "a self-review keeps the work as it stands")
			assert.Equal(t, deckOutcomeSelfReviewed, decide(own).Outcome)

			for _, c := range ownerDeck().Cards {
				assert.NotEqual(t, rule, c.Item.ID, "the card has moved to a peer")
			}
			status, raw := env.send(t, pAdmin, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/sessions", nil)
			require.Equal(t, http.StatusOK, status, string(raw))
			rec := serve(t, env.s, http.MethodPost, "/api/v1/test/"+f.A+"/context/sessions", env.owner, nil)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var session contextSessionResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &session))
			for _, c := range session.Cards {
				assert.NotEqual(t, rule, c.Item.ID, "the director's session deals it no more")
			}
			rec = serve(t, env.s, http.MethodPost, "/api/v1/test/"+f.A+"/context/sessions/"+session.Session.ID+"/end", env.owner, nil)
			require.Less(t, rec.Code, 300, rec.Body.String())

			peer := deckCardWhere(t, deckAs(t, env, f, pAdmin), isRule)
			assert.Equal(t, string(optypes.StatusSuggested), peer.Status, "a self-review puts nothing in force")
			require.NotNil(t, peer.SelfReview, "the peer sees who self-reviewed it")
			assert.Equal(t, env.s.personName(t.Context(), matrixOwner), peer.SelfReview.By)
			assert.NotEmpty(t, peer.SelfReview.By)
			assert.Equal(t, contextop.BasisAgentAuthored, peer.Basis)
			status, kept := keepAs(t, env, f, pAdmin, peer)
			require.Equal(t, http.StatusOK, status, kept)
			for _, c := range deckAs(t, env, f, pAdmin).Cards {
				assert.NotEqual(t, rule, c.Item.ID, "the peer's keep decides it")
			}
		})
	}
}

// A Co-Authored-By trailer is the pushing client's declaration, so in a team
// under warn or block it never lets the member who pushed the import be the
// only keep of the item: their keep is a self-review, the card stays open,
// and only another member's keep decides it.
func TestContextDeck_TrailerNeverMakesTheImporterTheOnlyKeep(t *testing.T) {
	for _, mode := range []platauth.SoDMode{platauth.SoDWarn, platauth.SoDBlock} {
		t.Run(string(mode), func(t *testing.T) {
			env := newMatrixEnv(t, backendPostgres)
			f := env.fixture(t)
			require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", mode))
			trailer := &contextop.Authorship{Commit: "c9", Name: "Manager", Email: "manager@example.com", Agent: "Claude"}
			importedTerm(t, env, f, pManager, "mxmanager", "c-hawser", "hawser", "trosse", trailer, nil)

			own := conceptCard(t, deckAs(t, env, f, pManager), "hawser")
			require.True(t, own.Author.AgentAuthored, "the trailer makes the item co-authored")
			require.Equal(t, contextop.BasisSelfReview, own.Basis)
			status, raw := keepAs(t, env, f, pManager, own)
			require.Equal(t, http.StatusOK, status, raw)
			var res contextDeckDecideResponse
			require.NoError(t, json.Unmarshal([]byte(raw), &res))
			assert.Equal(t, deckOutcomeSelfReviewed, res.Outcome)

			for _, c := range deckAs(t, env, f, pManager).Cards {
				assert.NotEqual(t, own.Item, c.Item, "the importer cannot keep it a second time")
			}
			peer := conceptCard(t, deckAs(t, env, f, pAdmin), "hawser")
			assert.False(t, peer.Reviewed, "the importer's keep did not decide it")
			require.NotNil(t, peer.SelfReview)
			assert.Equal(t, contextop.BasisAgentAuthored, peer.Basis)
			status, raw = keepAs(t, env, f, pAdmin, peer)
			require.Equal(t, http.StatusOK, status, raw)
			for _, c := range deckAs(t, env, f, pAdmin).Cards {
				assert.NotEqual(t, own.Item, c.Item, "the peer's keep decides it")
			}
		})
	}
}
