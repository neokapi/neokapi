package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	mcpserver "github.com/neokapi/neokapi/bowrain/server/mcp"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/contextop"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// routeEntries are the remaining routes: rules decide and deck decide (S7),
// voice suggestion keep (S8), the MCP terms tools (S11), and a pushed context
// operation whose payload names another actor than the push's stamp
// (S1.context).
func routeEntries() []matrixEntry {
	pg := []matrixBackend{backendPostgres}
	return []matrixEntry{
		{
			ID: "S1.context", Routes: []string{"POST /api/v1/:ws/:id/context/objects"},
			Writes: "a pushed context keep of a term rule", Submit: contextObjectPushPermission, SubmitAny: true,
			Govern: platauth.PermManageTerms, Pushed: true, ActorPayload: true, Reviewed: true,
			Reaches: []effectReach{reachOwn, reachOther}, Backends: []matrixBackend{backendPostgres, backendSQLite},
			Drive: driveS1Context,
		},
		{
			ID: "S7.rules-decide", Routes: []string{"POST /api/v1/:ws/:id/rules/:ref/decide"},
			Writes: "a kept term rule suggestion", Submit: platauth.PermManageTerms, Govern: platauth.PermManageTerms,
			Reaches: []effectReach{reachOwn, reachOther}, Backends: pg,
			Drive: driveS7RulesDecide,
		},
		{
			// A POST because the form is content, which no address holds.
			ID: "S7.rules-consequence", Routes: []string{"POST /api/v1/:ws/:id/rules/:ref/decide/consequence"},
			Writes: "nothing: it says what keeping a name with a typed form does", Submit: platauth.PermViewContent, Reads: true,
			Reaches: []effectReach{reachOwn, reachOther}, Backends: pg,
			Drive: driveS7RulesConsequence,
		},
		{
			// A POST because the wordings are content, which no address holds.
			ID: "S7.context-uses", Routes: []string{"POST /api/v1/:ws/:id/context/uses"},
			Writes: "nothing: it says which blocks write a wording", Submit: platauth.PermViewContent, Reads: true,
			Reaches: []effectReach{reachOwn, reachOther}, Backends: pg,
			Drive: driveS7ContextUses,
		},
		{
			ID: "S7.deck-decide", Routes: []string{"POST /api/v1/:ws/:id/context/deck/decide"},
			Writes: "a term rule suggestion kept from the deck", Submit: platauth.PermManageTerms, Govern: platauth.PermManageTerms,
			Reaches: []effectReach{reachOwn, reachOther}, Backends: pg, OwnersWork: true,
			Drive: driveS7DeckDecide,
		},
		// A drop of a voice rule writes the voice profile, which applies in the
		// whole workspace. The deck offers it to the people whose edit of the
		// voice takes effect at once, and keeps nobody else's as a suggestion.
		{
			ID: "S7.deck-drop-voice", Routes: []string{"POST /api/v1/:ws/:id/context/deck/decide"},
			Writes: "a voice rule dropped from the deck", Submit: platauth.PermManageVoice, Govern: platauth.PermManageVoice,
			Reaches: []effectReach{reachWorkspace}, Backends: pg, Principals: []principalKind{pAdmin},
			Drive: driveS7DeckDropVoice,
		},
		{
			ID: "S7.deck-drop-voice-refused", Routes: []string{"POST /api/v1/:ws/:id/context/deck/decide"},
			Writes: "nothing: this sender may not change the voice at once, or is a token", Refuses: true,
			Reaches: []effectReach{reachWorkspace}, Backends: pg, Principals: noVoiceDrop,
			Drive: driveS7DeckDropVoice,
		},
		{
			ID: "S7.deck-undo", Routes: []string{"POST /api/v1/:ws/:id/context/deck/undo"},
			Writes: "a dropped voice rule put back", Submit: platauth.PermManageVoice, Govern: platauth.PermManageVoice,
			Reaches: []effectReach{reachWorkspace}, Backends: pg, Principals: []principalKind{pAdmin},
			Drive: driveS7DeckUndo,
		},
		{
			ID: "S7.deck-undo-refused", Routes: []string{"POST /api/v1/:ws/:id/context/deck/undo"},
			Writes: "nothing: this sender did not drop the rule", Refuses: true,
			Reaches: []effectReach{reachWorkspace}, Backends: pg, Principals: noVoiceDrop,
			Drive: driveS7DeckUndo,
		},
		// An agent's rule, pushed by the workspace owner who directed it. The
		// owner keeps their agent's work under every policy
		// (contextDeckCard.judge), so their tokens follow the ordinary rule
		// rather than the own-work refusal S7.deck-decide holds them to.
		directedDeckEntry(platauth.SoDOff),
		directedDeckEntry(platauth.SoDWarn),
		directedDeckEntry(platauth.SoDBlock),
		{
			ID: "S8.voice-keep", Routes: []string{"POST /api/v1/:ws/:id/voice/suggestions/:op/keep"},
			Writes: "a kept voice suggestion", Submit: platauth.PermManageVoice, Govern: platauth.PermManageVoice,
			Reaches: []effectReach{reachWorkspace}, Backends: pg,
			Drive: driveS8VoiceKeep,
		},
		{
			ID: "S11.term-add", Routes: []string{"mcp term_add"},
			Writes: "a concept added through the MCP tool", Submit: platauth.PermManageTerms, Govern: platauth.PermManageTerms,
			Reaches: []effectReach{reachWorkspace}, Backends: pg,
			Drive: driveS11TermAdd,
		},
		{
			ID: "S11.promote-rule", Routes: []string{"mcp promote_rule"},
			Writes: "a forbidden term promoted through the MCP tool", Submit: platauth.PermManageTerms, Govern: platauth.PermManageTerms,
			Reaches: []effectReach{reachWorkspace}, Backends: pg,
			Drive: driveS11PromoteRule,
		},
	}
}

// payloadActor is the person a cell's context operations name in their
// payload: the principal's own member, or for a forged actor the workspace
// owner.
func payloadActor(p principalKind) string {
	switch p {
	case pForgedActor:
		return matrixOwner
	case pViewer:
		return matrixViewer
	case pTranslator, pForgedSegment, pForgedVerdict:
		return matrixTranslator
	case pManager:
		return matrixManager
	case pAdmin:
		return matrixAdmin
	}
	return "mx-actor"
}

// recordRule records, on a desktop for the project key, a term rule
// suggestion by the person named, and returns the desktop and the record.
func recordRule(t *testing.T, key workspace.ProjectKey, person, term string) (*desktop, contextop.Record) {
	t.Helper()
	d := newDesktop(t, key)
	r, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), contextop.Record{
		Project: key,
		Actor:   optypes.Actor{Kind: optypes.ActorPerson, Name: person},
		Kind:    contextop.KindObserve,
		Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &coreprofile.TermRule{Term: term, Replacement: "use"}},
	})
	require.NoError(t, err)
	return d, r
}

// desktopOps returns the operations a desktop recorded for a project, in
// order.
func desktopOps(t *testing.T, d *desktop, key workspace.ProjectKey) []workspace.Op {
	t.Helper()
	ops, err := d.ws.Select(t.Context(), workspace.OpQuery{Project: key})
	require.NoError(t, err)
	workspace.SortOps(ops)
	return ops
}

// ruleStatus reads a context operation's status as the server's ledger folds
// it.
func (env *matrixEnv) ruleStatus(t *testing.T, projectID, id string) optypes.Status {
	t.Helper()
	ledger, err := env.s.ContextSettler(projectID)
	require.NoError(t, err)
	r, err := ledger.Get(t.Context(), id)
	require.NoError(t, err)
	return r.Status
}

// cellProject is the project and key a cell's reach names.
func cellProject(f *matrixFixture, r effectReach) (string, workspace.ProjectKey) {
	if r == reachOther {
		return f.B, f.KeyB
	}
	return f.A, f.KeyA
}

// driveS1Context pushes a term rule suggestion and a keep of it, both naming
// a person in their payload, as the principal.
func driveS1Context(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	pid, key := cellProject(f, c.Reach)
	person := payloadActor(c.Principal)
	d, rule := recordRule(t, key, person, "mx-rule-"+env.cellSuffix())
	keep, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), contextop.Record{
		Project: key, Actor: optypes.Actor{Kind: optypes.ActorPerson, Name: person},
		Kind: contextop.KindKeep, Target: rule.ID,
	})
	require.NoError(t, err)
	ops := desktopOps(t, d, key)
	if c.Principal == pForgedVerdict {
		ops = append(ops, newOp(t)(workspace.GateVerdict(key, time.Now(), []string{keep.ID})))
	}
	if accepted, _ := env.pushOps(t, c.Principal, f, pid, pushedWriter(c.Principal), ops...); !accepted {
		return env.result(t, f, outRefused)
	}
	if env.backend == backendSQLite {
		if env.judgedByVerdict(t, f, pid, key, keep.ID) {
			return env.result(t, f, outSuggested)
		}
		return env.result(t, f, outAdmitted)
	}
	if env.ruleStatus(t, pid, rule.ID) == optypes.StatusEstablished {
		return env.result(t, f, outAdmitted)
	}
	return env.result(t, f, outSuggested)
}

// pushRuleSuggestion pushes, as the owner, a term rule suggestion a person
// recorded, and returns its id.
func (env *matrixEnv) pushRuleSuggestion(t *testing.T, f *matrixFixture, pid string, key workspace.ProjectKey) string {
	t.Helper()
	d, rule := recordRule(t, key, "asgeir", "mx-rule-"+env.cellSuffix())
	env.pushAsOwner(t, f, pid, desktopOps(t, d, key)...)
	return rule.ID
}

// directedDeckEntry keeps, from the deck, a rule suggestion an agent the
// workspace owner directed recorded, under the policy given.
func directedDeckEntry(sod platauth.SoDMode) matrixEntry {
	return matrixEntry{
		ID: "S7.deck-decide-directed-" + string(sod), Routes: []string{"POST /api/v1/:ws/:id/context/deck/decide"},
		Writes: "an agent's term rule suggestion kept from the deck, its director's tokens among the reviewers",
		Submit: platauth.PermManageTerms, Govern: platauth.PermManageTerms,
		Reaches: []effectReach{reachOwn, reachOther}, Backends: []matrixBackend{backendPostgres}, SoD: sod,
		Drive: driveS7DeckDecideDirected,
	}
}

// pushAgentRuleSuggestion pushes, as the workspace owner, a term rule
// suggestion an agent recorded in the owner's checkout, and returns its id.
func (env *matrixEnv) pushAgentRuleSuggestion(t *testing.T, f *matrixFixture, pid string, key workspace.ProjectKey) string {
	t.Helper()
	d := newDesktop(t, key)
	r, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), contextop.Record{
		Project: key,
		Actor:   optypes.Actor{Kind: optypes.ActorAgent, Name: "claude"},
		Kind:    contextop.KindObserve,
		Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &coreprofile.TermRule{Term: "mx-agent-rule-" + env.cellSuffix(), Replacement: "use"}},
	})
	require.NoError(t, err)
	env.pushAsOwner(t, f, pid, desktopOps(t, d, key)...)
	return r.ID
}

// decidedOutcome reads a decision route's answer and what it left in the
// server's ledger.
func (env *matrixEnv) decidedOutcome(t *testing.T, pid, ruleID string, status int) matrixOutcome {
	t.Helper()
	out := routeOutcome(status)
	if out == outAdmitted && env.ruleStatus(t, pid, ruleID) != optypes.StatusEstablished {
		out = outSuggested
	}
	return out
}

// driveS7RulesDecide keeps a term rule suggestion through the Decide route.
func driveS7RulesDecide(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	pid, key := cellProject(f, c.Reach)
	ruleID := env.pushRuleSuggestion(t, f, pid, key)
	status, _ := env.send(t, c.Principal, f, http.MethodPost, "/api/v1/test/"+pid+"/rules/main/decide",
		ruleDecideRequest{ID: ruleID, Answer: "keep"})
	return env.result(t, f, env.decidedOutcome(t, pid, ruleID, status))
}

// driveS7RulesConsequence asks what keeping a suggested name with a typed form
// does, and holds the logs of both projects to what they were.
func driveS7RulesConsequence(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	pid, key := cellProject(f, c.Reach)
	d := newDesktop(t, key)
	// Two spellings of one name: only a name takes a form a person types.
	r, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), contextop.Record{
		Project: key,
		Actor:   optypes.Actor{Kind: optypes.ActorPerson, Name: "asgeir"},
		Kind:    contextop.KindObserve,
		Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &coreprofile.TermRule{
			Term: "MxName" + env.cellSuffix(), Replacement: "Mx Name" + env.cellSuffix(),
		}},
	})
	require.NoError(t, err)
	env.pushAsOwner(t, f, pid, desktopOps(t, d, key)...)

	before := env.loggedOps(t, f)
	status, _ := env.send(t, c.Principal, f, http.MethodPost, "/api/v1/test/"+pid+"/rules/main/decide/consequence",
		ruleConsequenceRequest{ID: r.ID, Form: "Mx-Name" + env.cellSuffix()})
	out := routeOutcome(status)
	if out == outAdmitted {
		out = outAnswered
	}
	var wrote []string
	if after := env.loggedOps(t, f); !slices.Equal(before, after) {
		wrote = append(wrote, fmt.Sprintf("the question changed the logs from %v to %v", before, after))
	}
	return env.result(t, f, out, wrote...)
}

// driveS7ContextUses asks where a project writes a wording, and holds the
// answer to leaving the logs as they were.
func driveS7ContextUses(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	t.Helper()
	f := env.fixture(t)
	pid, _ := cellProject(f, c.Reach)
	before := env.loggedOps(t, f)
	status, _ := env.send(t, c.Principal, f, http.MethodPost, "/api/v1/test/"+pid+"/context/uses",
		contextUsesRequest{Forms: []string{"word"}})
	out := routeOutcome(status)
	if out == outAdmitted {
		out = outAnswered
	}
	var wrote []string
	if after := env.loggedOps(t, f); !slices.Equal(before, after) {
		wrote = append(wrote, fmt.Sprintf("asking changed the logs from %v to %v", before, after))
	}
	return env.result(t, f, out, wrote...)
}

// loggedOps names every operation the logs of the fixture's projects hold.
func (env *matrixEnv) loggedOps(t *testing.T, f *matrixFixture) []string {
	t.Helper()
	cos, ok := env.s.contextObjects()
	require.True(t, ok)
	var out []string
	for pid, key := range map[string]workspace.ProjectKey{f.A: f.KeyA, f.B: f.KeyB} {
		entries, err := termslog.ReadProjectLog(t.Context(), cos, pid, key)
		require.NoError(t, err)
		for _, e := range entries {
			out = append(out, e.Op.ID)
		}
	}
	slices.Sort(out)
	return out
}

// noVoiceDrop is every principal that sends a request and may not drop a voice
// rule.
var noVoiceDrop = []principalKind{pViewer, pTranslator, pManager, pNarrowed, pMalformed, pTool, pClaim, pUnattributed}

// voiceRuleToDrop stores a voice with one rule, bound in project A, and returns
// it with the card of the rule.
func (env *matrixEnv) voiceRuleToDrop(t *testing.T, f *matrixFixture) (string, contextDeckCard) {
	t.Helper()
	p := harbour()
	p.Name = "mx-vd-" + env.cellSuffix()
	// Whoever wrote a rule does not find it in their own deck.
	env.bearer[pOwner] = env.owner
	voice := boundVoice(t, env, f, pOwner, p)
	f.voices = append(f.voices, voice.ID)
	return voice.ID, env.voiceCard(t, f, pAdmin, ruleSynergy)
}

// driveS7DeckDropVoice drops a voice rule through the context deck.
func driveS7DeckDropVoice(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	id, card := env.voiceRuleToDrop(t, f)
	status, _, _ := env.dropCard(t, f, c.Principal, card, "")
	out := routeOutcome(status)
	if held := slices.Contains(env.prohibited(t, id), ruleSynergy); held == (out == outAdmitted) {
		return env.result(t, f, out, fmt.Sprintf("the drop answered %d, and the voice has the rule: %t", status, held))
	}
	return env.result(t, f, out)
}

// driveS7DeckUndo puts back a voice rule that the admin dropped.
func driveS7DeckUndo(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	id, card := env.voiceRuleToDrop(t, f)
	status, res, raw := env.dropCard(t, f, pAdmin, card, "")
	require.Equal(t, http.StatusOK, status, raw)
	status, _ = env.undoDrop(t, f, c.Principal, card, res.Undo)
	out := routeOutcome(status)
	if held := slices.Contains(env.prohibited(t, id), ruleSynergy); held != (out == outAdmitted) {
		return env.result(t, f, out, fmt.Sprintf("the undo answered %d, and the voice has the rule: %t", status, held))
	}
	return env.result(t, f, out)
}

// driveS7DeckDecide keeps a term rule suggestion through the context deck.
func driveS7DeckDecide(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	pid, key := cellProject(f, c.Reach)
	return env.keepFromDeck(t, f, c, pid, env.pushRuleSuggestion(t, f, pid, key))
}

func driveS7DeckDecideDirected(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	pid, key := cellProject(f, c.Reach)
	return env.keepFromDeck(t, f, c, pid, env.pushAgentRuleSuggestion(t, f, pid, key))
}

// keepFromDeck keeps the rule's card from the deck as the cell's principal.
func (env *matrixEnv) keepFromDeck(t *testing.T, f *matrixFixture, c matrixCell, pid, ruleID string) cellResult {
	t.Helper()
	// The owner reads the card's handle: from their working deck, or from
	// Mine when they wrote the suggestion and wait for another person.
	var deck contextDeckResponse
	for _, query := range []string{"", "?coauthored=mine"} {
		rec := serve(t, env.s, http.MethodGet, "/api/v1/test/"+pid+"/context/deck"+query, env.owner, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var view contextDeckResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &view))
		deck.Cards = append(deck.Cards, view.Cards...)
	}
	card := deckCardWhere(t, deck, func(card contextDeckCard) bool { return card.Item.ID == ruleID })
	status, _ := env.send(t, c.Principal, f, http.MethodPost, "/api/v1/test/"+pid+"/context/deck/decide",
		contextDeckDecideRequest{Item: card.Item, Revision: card.Revision, BaseRevision: card.BaseRevision, Action: "keep"})
	return env.result(t, f, env.decidedOutcome(t, pid, ruleID, status))
}

// driveS8VoiceKeep keeps a translator's pushed voice suggestion.
func driveS8VoiceKeep(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	id := "mx-vk-" + env.cellSuffix()
	f.voices = append(f.voices, id)
	op := newOp(t)(projector.VoiceWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"},
		[]*coreprofile.VoiceProfile{{ID: id, Name: id, Description: "edited"}}, nil))
	accepted, body := env.pushOps(t, pTranslator, f, f.A, "mxkapi", op)
	require.True(t, accepted, body)
	require.True(t, env.listedVoiceSuggestion(t, f.A, op.ID), "the translator's write stands as a suggestion")

	status, _ := env.send(t, c.Principal, f, http.MethodPost, "/api/v1/test/"+f.A+"/voice/suggestions/"+op.ID+"/keep", nil)
	out := routeOutcome(status)
	if out == outAdmitted {
		require.NoError(t, env.s.materializeVoice(t.Context(), "test-ws"))
		if row, err := env.s.voiceIn("test-ws").GetProfile(t.Context(), id); err != nil || row == nil || row.Description != "edited" {
			out = outSuggested
		}
	}
	return env.result(t, f, out)
}

// mcpSession opens an MCP session on the server's MCP endpoint, wired as the
// server wires it, signed in with the principal's bearer token. A session
// the endpoint refuses is reported as nil.
func (env *matrixEnv) mcpSession(t *testing.T, p principalKind) *mcp.ClientSession {
	t.Helper()
	s := env.s
	ms, err := mcpserver.NewMCPServerWithStore(s.VoiceStore, s.ContentStore, mcpserver.Config{JWTSecret: s.Config.JWTSecret},
		mcpserver.WithMemoryResolver(&memoryResolverAdapter{s: s}),
		mcpserver.WithTermsResolver(&tbResolverAdapter{s: s}),
		mcpserver.WithChangeSetProposer(&changeSetProposerAdapter{s: s}),
		mcpserver.WithMembershipChecker(&mcpMembershipAdapter{auth: s.AuthStore, s: s}),
	)
	require.NoError(t, err)
	hs := httptest.NewServer(ms.Handler())
	t.Cleanup(hs.Close)
	client := &http.Client{Transport: bearerTransport{header: env.authorization(p, nil)}}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "matrix", Version: "1"}, nil).
		Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: hs.URL, HTTPClient: client}, nil)
	if err != nil {
		return nil
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// bearerTransport sets an Authorization header on every request.
type bearerTransport struct{ header string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if b.header != "" {
		r.Header.Set("Authorization", b.header)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// callTool calls an MCP tool and reports whether it succeeded.
func callTool(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) bool {
	t.Helper()
	if session == nil {
		return false
	}
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	return err == nil && res != nil && !res.IsError
}

// conceptWithTerm finds the workspace concept holding a term.
func (env *matrixEnv) conceptWithTerm(t *testing.T, text string) (termtypes.Concept, bool) {
	t.Helper()
	tb, err := env.s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	concepts, _, err := tb.Search(t.Context(), text, "", "", 0, 10)
	require.NoError(t, err)
	for _, c := range concepts {
		for _, term := range c.Terms {
			if term.Text == text {
				return c, true
			}
		}
	}
	return termtypes.Concept{}, false
}

// driveS11TermAdd adds a concept through the MCP term_add tool.
func driveS11TermAdd(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	text := "mx-mcp-" + env.cellSuffix()
	if c.Principal == pClaim {
		// A claim token signs in nowhere but its project's sync routes.
		return env.result(t, f, outRefused)
	}
	ok := callTool(t, env.mcpSession(t, c.Principal), "term_add", map[string]any{
		"workspace_id": "test-ws",
		"terms":        []map[string]any{{"term": text, "definition": "edited", "locale": "en"}},
	})
	concept, held := env.conceptWithTerm(t, text)
	if held {
		f.concepts = append(f.concepts, concept.ID)
	}
	switch {
	case ok && held:
		return env.result(t, f, outAdmitted)
	case ok:
		return env.result(t, f, outSuggested)
	}
	return env.result(t, f, outRefused)
}

// driveS11PromoteRule promotes a forbidden term through the MCP promote_rule
// tool.
func driveS11PromoteRule(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	n := env.cellSuffix()
	rec := serve(t, env.s, http.MethodPost, "/api/v1/test/voice-profiles", env.owner,
		VoiceProfileRequest{Name: "mx-promote-" + n, Description: "plain"})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var profile coreprofile.VoiceProfile
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &profile))
	if c.Principal == pClaim {
		return env.result(t, f, outRefused)
	}
	bad := "mx-bad-" + n
	ok := callTool(t, env.mcpSession(t, c.Principal), "promote_rule", map[string]any{
		"workspace_id": "test-ws", "profile_id": profile.ID, "term": bad, "replacement": "mx-good-" + n, "locale": "en",
	})
	concept, held := env.conceptWithTerm(t, bad)
	if held {
		f.concepts = append(f.concepts, concept.ID)
	}
	switch {
	case ok && held:
		return env.result(t, f, outAdmitted)
	case ok:
		return env.result(t, f, outSuggested)
	}
	return env.result(t, f, outRefused)
}
