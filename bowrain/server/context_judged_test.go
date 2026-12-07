package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
)

const judgedKey = workspace.ProjectKey("prj_judgedjudgedjudgedjudgedjud")

// noTxStore is a context object store that offers no transaction to judge a
// write on.
type noTxStore struct{ platstore.ContextObjectStore }

// The server's context ledger writes through admission alone: a governed
// operation is stored with its judgement, a member with no permission to
// write stores nothing, and a store with no transaction to judge on stores
// nothing.
func TestContextLog_WritesThroughAdmission(t *testing.T) {
	srv, _ := newTestServer(t)
	ctx := t.Context()
	cs := withPostgresTerms(t, srv)
	boundProject(t, cs, "p-judged", judgedKey)
	logOf := func(objects platstore.ContextObjectStore, member LedgerMember) *contextLog {
		return &contextLog{objects: objects, cache: srv.contextLogs.project("p-judged"), project: "p-judged", member: member, nameOf: srv.displayName}
	}
	segments := func() int {
		t.Helper()
		names, err := cs.ListContextObjects(ctx, "p-judged", workspace.RemoteLogDir)
		require.NoError(t, err)
		return len(names)
	}
	manager := principal.Principal{Kind: principal.Person, UserID: "test-user", ProjectID: "p-judged",
		Project: platauth.PermViewContent | platauth.PermManageTerms, Workspace: platauth.PermViewContent | platauth.PermManageTerms}

	write, err := projector.TermsWrite(judgedKey, time.Now(), projector.Origin{}, projector.TermsChange{
		PutConcepts: []terms.Concept{{ID: "c-pier", Terms: []terms.Term{{Text: "pier", Locale: "en"}}}},
	})
	require.NoError(t, err)
	before := segments()

	_, err = logOf(noTxStore{cs}, LedgerMember{UserID: "test-user", Principal: &manager}).Record(ctx, write)
	require.ErrorIs(t, err, errNoContextTx)
	assert.Equal(t, before, segments(), "a store with no transaction to judge on stores nothing")

	_, err = logOf(cs, LedgerMember{UserID: "test-user"}).Record(ctx, write)
	require.ErrorIs(t, err, contextop.ErrRefused, "a member with no permission writes nothing")
	assert.Equal(t, before, segments())

	recorded, err := logOf(cs, LedgerMember{UserID: "test-user", Principal: &manager}).Record(ctx, write)
	require.NoError(t, err)
	judged, err := termslog.ReadJudged(ctx, cs.LedgerReadsOn(cs.DB()), "p-judged")
	require.NoError(t, err)
	assert.True(t, judged[recorded[0].ID], "a governed operation is stored with its judgement")
	assert.Equal(t, before+1, segments())

	require.NoError(t, logOf(cs, LedgerMember{UserID: "test-user", Principal: &manager}).put(ctx, judgedKey, platstore.ContextObject{}, nil),
		"an empty batch stores nothing and needs no operation to take a key from")
	assert.Equal(t, before+1, segments())
}

// A request is judged by the principal the access middleware resolved. A
// server with an auth store that resolved none refuses the write; only a
// server configured with no auth store judges by unguardedPrincipal.
func TestAdmissionPrincipal_NeverInventsPermissions(t *testing.T) {
	srv, _ := newTestServer(t)
	require.NotNil(t, srv.AuthStore)
	c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), httptest.NewRecorder())
	c.Set("user_id", "test-user")

	_, err := srv.admissionPrincipal(c, "p-judged")
	require.ErrorIs(t, err, contextop.ErrRefused, "no resolved principal on a guarded server refuses the write")
	m := srv.ledgerMemberOf(c)
	assert.Nil(t, m.Principal)
	assert.Zero(t, m.admissionPrincipal("p-judged").Project, "nor does the ledger invent one")

	resolved := principal.Principal{Kind: principal.Person, UserID: "test-user", ProjectID: "p-judged", Project: platauth.PermTranslate}
	setPrincipal(c, resolved)
	got, err := srv.admissionPrincipal(c, "p-judged")
	require.NoError(t, err)
	assert.Equal(t, resolved, got)

	unguarded := &Server{}
	bare := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), httptest.NewRecorder())
	bare.Set("user_id", "dev")
	got, err = unguarded.admissionPrincipal(bare, "p-judged")
	require.NoError(t, err)
	assert.Equal(t, unguardedPrincipal(requestActor{Kind: actorKindPerson, UserID: "dev"}, "p-judged"), got)
}
