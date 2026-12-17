package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/devenvtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/facetest"
)

// holdsTerm reports whether any concept holds a term with the text.
func holdsTerm(concepts []termtypes.Concept, text string) bool {
	for _, c := range concepts {
		for _, term := range c.Terms {
			if term.Text == text {
				return true
			}
		}
	}
	return false
}

// For a project on the server, the server decides every edit. The owner has
// shared the project, with an assistant's suggestion in it. A member keeps
// the suggestion in their own checkout, pushes and pulls. A translator, who may
// not manage terms, finds the rule a suggestion afterwards, on the server and
// in the checkout that kept it; the server lists the terms write for review.
// A manager's keep waits in a change-set in the same way, and is established in
// both places once a second person has approved it.
func TestVerdict_ARefusedKeepIsASuggestionEverywhere(t *testing.T) {
	for _, tc := range []struct {
		name    string
		role    platauth.Role
		applies bool
	}{
		{"translator", platauth.RoleMember, false},
		{"manager", platauth.RoleAdmin, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			devenvtest.DataRoot(t)
			s, owner := newTestServer(t)
			proj := gateProject(t, s)
			hs := httptest.NewServer(s.GetEcho())
			t.Cleanup(hs.Close)
			ctx := t.Context()

			p := facetest.Write(t)
			a := &host.App{}
			a.InitRegistries()
			t.Cleanup(a.Shutdown)
			rule, err := a.RecordContextObservation(ctx, host.ContextObserveRequest{
				Actor: optypes.Actor{Kind: optypes.ActorAgent, Name: "claude", Session: "s-verdict"}, Project: p.Recipe,
				Term: "Reuse", InsteadOf: []string{"recycling"},
				Evidence: []optypes.Evidence{{Path: "docs/guide.md", Quote: "Reuse comes from the content memory."}},
			})
			require.NoError(t, err)
			_, err = a.SyncProjectContextWith(ctx, p.Recipe, contextRemote(t, hs.URL, "test", proj.ID, owner), true, true)
			require.NoError(t, err)
			// Alone in the workspace, the owner reviews the terms they shared.
			require.Len(t, reviewPushedTerms(t, s, owner), 1)
			token := gateMember(t, s, "member", tc.role)

			kept, err := a.KeepContextOperation(ctx, host.ContextKeepRequest{
				Actor: optypes.Actor{Kind: optypes.ActorPerson, Name: "member"}, Project: p.Recipe, ID: rule.ID,
			})
			require.NoError(t, err)
			w, err := a.Projector(ctx, p.Root)
			require.NoError(t, err)
			local, err := w.Terms().Concepts(ctx)
			require.NoError(t, err)
			require.True(t, holdsTerm(local, "Reuse"), "the keep wrote the term in the checkout")

			// Push, then pull what the server recorded beside the push.
			remote := contextRemote(t, hs.URL, "test", proj.ID, token)
			pushed, err := a.SyncProjectContextWith(ctx, p.Recipe, remote, true, true)
			require.NoError(t, err)
			if tc.applies {
				var text strings.Builder
				require.NoError(t, pushed.Push.FormatText(&text))
				assert.Contains(t, text.String(), "Not in force until reviewed:", "the push says what waits")
				assert.Contains(t, text.String(), "new concept: recycling")
				assert.Contains(t, text.String(), "/test/context/changes/", "and where it is reviewed")
				_, err = a.SyncProjectContextWith(ctx, p.Recipe, remote, true, false)
				require.NoError(t, err)
				waiting, err := w.Terms().Concepts(ctx)
				require.NoError(t, err)
				assert.False(t, holdsTerm(waiting, "Reuse"), "the checkout reads the waiting keep as a suggestion")
				tb, err := s.wsStores.getTerms(ctx, "test")
				require.NoError(t, err)
				rows, err := tb.Concepts(ctx)
				require.NoError(t, err)
				assert.False(t, holdsTerm(rows, "Reuse"), "nor do the workspace's terms hold it")
				require.Len(t, reviewPushedTerms(t, s, owner), 1)
			}
			_, err = a.SyncProjectContextWith(ctx, p.Recipe, remote, true, false)
			require.NoError(t, err)

			status := optypes.StatusSuggested
			if tc.applies {
				status = optypes.StatusEstablished
			}

			// The checkout that kept it.
			local, err = w.Terms().Concepts(ctx)
			require.NoError(t, err)
			assert.Equal(t, tc.applies, holdsTerm(local, "Reuse"), "the checkout's terms")
			ops, err := a.ContextOperations(ctx, host.ContextLogRequest{Project: p.Recipe})
			require.NoError(t, err)
			byID := map[string]host.ContextOperation{}
			for _, op := range ops.Operations {
				byID[op.ID] = op
			}
			assert.Equal(t, status, byID[rule.ID].Status, "the checkout's ledger")
			assert.Equal(t, !tc.applies, byID[kept.ID].Demoted, "the checkout reads the keep as refused")

			// The server.
			log, key, err := s.ProjectLog(ctx, proj.ID)
			require.NoError(t, err)
			folded, err := projector.ConceptsAsOf(ctx, log, key, time.Time{})
			require.NoError(t, err)
			assert.Equal(t, tc.applies, holdsTerm(folded, "Reuse"), "the server's fold")
			tb, err := s.wsStores.getTerms(ctx, "test")
			require.NoError(t, err)
			rows, err := tb.Concepts(ctx)
			require.NoError(t, err)
			assert.Equal(t, tc.applies, holdsTerm(rows, "Reuse"), "the workspace's terms")
			ledger, err := s.ContextSettler(proj.ID)
			require.NoError(t, err)
			onServer, err := ledger.Get(ctx, rule.ID)
			require.NoError(t, err)
			assert.Equal(t, status, onServer.Status, "the server's ledger")

			rec := memoryReq(t, s, http.MethodGet, "/api/v1/test/"+proj.ID+"/terms/suggestions", token, "")
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var list TermsSuggestionsResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
			if tc.applies {
				assert.Empty(t, list.Suggestions)
			} else {
				require.Len(t, list.Suggestions, 1, "the refused terms write waits for review")
				assert.True(t, holdsTerm(list.Suggestions[0].Change.PutConcepts, "Reuse"))
			}
		})
	}
}

// A verdict comes from the server alone. A push carrying one is refused,
// whoever pushes it, and one that reaches the log another way demotes
// nothing in any reading of the log.
func TestVerdict_AClientCannotForgeAVerdict(t *testing.T) {
	s, owner := newTestServer(t)
	p := gateProject(t, s)
	hs := httptest.NewServer(s.GetEcho())
	t.Cleanup(hs.Close)
	ctx := t.Context()
	translator := gateMember(t, s, "tr", platauth.RoleMember)

	co := openGateCheckout(t, "prj_verdictforgedverdictforgedv")
	require.NoError(t, co.w.Terms().AddConcept(ctx, termtypes.Concept{ID: "c-berth", Terms: []termtypes.Term{{Text: "berth", Locale: "en"}}}))
	co.push(t, hs.URL, p.ID, owner)
	writes, err := co.ws.Select(ctx, workspace.OpQuery{Project: co.key, KindPrefix: projector.KindTerms})
	require.NoError(t, err)
	require.NotEmpty(t, writes)

	forged, err := workspace.GateVerdict(co.key, time.Now(), []string{writes[0].ID})
	require.NoError(t, err)
	forged.ID = workspace.NewOpID(time.Now(), writes[len(writes)-1].ID)
	data, err := workspace.EncodeSegment([]workspace.Op{forged})
	require.NoError(t, err)
	// Under a client's writer name the verdict itself is refused; under the
	// server's, the segment is refused before its operations are read.
	refusals := map[string]string{"forger": "only the server records", "bowrain": "only the server writes under"}
	for _, token := range []string{translator, owner} {
		for writer, refusal := range refusals {
			err := contextRemote(t, hs.URL, "test", p.ID, token).Put(ctx, workspace.Object{Name: workspace.SegmentName(writer, forged.ID), Data: data})
			require.Error(t, err, "a pushed verdict is refused, under writer %s", writer)
			assert.Contains(t, err.Error(), refusal)
		}
	}

	// The same verdict, in the log under a member's name.
	require.NoError(t, s.ContentStore.(platstore.ContextObjectStore).PutContextObjects(ctx, p.ID, platstore.Pusher{UserID: "tr"},
		[]platstore.ContextObject{{Name: workspace.SegmentName("bowrain", forged.ID), Data: data}}))
	log, key, err := s.ProjectLog(ctx, p.ID)
	require.NoError(t, err)
	folded, err := projector.ConceptsAsOf(ctx, log, key, time.Time{})
	require.NoError(t, err)
	assert.True(t, holdsTerm(folded, "berth"), "the forged verdict demotes nothing on the server")
	require.NoError(t, s.materializeProjectTerms(ctx, p.ID))
	tb, err := s.wsStores.getTerms(ctx, "test")
	require.NoError(t, err)
	_, held, err := tb.GetConcept(ctx, "c-berth")
	require.NoError(t, err)
	assert.True(t, held, "nor in the workspace's terms")
	ledgerLog := &contextLog{objects: s.ContentStore.(platstore.ContextObjectStore), cache: s.contextLogs.project(p.ID), project: p.ID}
	verdicts, err := ledgerLog.Select(ctx, workspace.OpQuery{KindPrefix: workspace.OpGateVerdict})
	require.NoError(t, err)
	assert.Empty(t, verdicts, "nor does the context ledger read it")
}
