package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/auditoutbox"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	bevent "github.com/neokapi/neokapi/bowrain/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These servers run no audit consumer, so an intent a write committed stays in
// audit_outbox for the test to read.

func outboxDB(t *testing.T, s *Server) *sql.DB {
	t.Helper()
	pg, ok := s.ContentStore.(*bstore.PostgresStore)
	require.True(t, ok)
	return pg.SQLDB()
}

// intentFor reports whether the outbox holds the intent of ev, under the id
// the bus carried.
func intentFor(t *testing.T, db *sql.DB, ev platev.Event) bool {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRowContext(t.Context(),
		`SELECT COUNT(*) FROM audit_outbox WHERE event_id = $1 AND event_type = $2`, ev.ID, string(ev.Type)).Scan(&n))
	return n == 1
}

func TestProjectMembershipCommitsItsAuditIntent(t *testing.T) {
	srv, jwt, wsSlug, wsID, pid := newProjectMembersTestServer(t)
	db := outboxDB(t, srv)
	snapshot, stop := collectEvents(t, srv)
	defer stop()

	member := &platauth.User{Email: "outbox-member@example.com", Name: "Member"}
	require.NoError(t, srv.AuthStore.CreateUser(t.Context(), member))
	templates, err := srv.AuthStore.ListRoleTemplates(t.Context(), wsID)
	require.NoError(t, err)
	roleID := templates[0].ID

	call := func(method, path, body string) int {
		req := httptest.NewRequest(method, "/api/v1/"+wsSlug+"/"+pid+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+jwt)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		return rec.Code
	}
	require.Equal(t, http.StatusCreated, call(http.MethodPost, "/members",
		`{"user_id":"`+member.ID+`","role_id":"`+roleID+`"}`))

	var added platev.Event
	require.Eventually(t, func() bool {
		var ok bool
		added, ok = findEvent(snapshot(), platev.EventMemberAdded)
		return ok
	}, 2*time.Second, 10*time.Millisecond)
	assert.True(t, intentFor(t, db, added), "the published event's intent committed with the membership")

	// Removing a membership that does not exist records nothing.
	var before int
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM audit_outbox`).Scan(&before))
	require.Equal(t, http.StatusNotFound, call(http.MethodDelete, "/members/nobody", ""))
	var after int
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM audit_outbox`).Scan(&after))
	assert.Equal(t, before, after)
}

// The entry of a changed role template says what the locked row held before and
// after, and the outbox holds the same as the bus.
func TestRoleTemplateChangeCommitsItsAuditIntent(t *testing.T) {
	g := newGrantWorkspace(t)
	db := outboxDB(t, g.srv)
	snapshot, stop := collectEvents(t, g.srv)
	defer stop()
	rec := g.do(t, http.MethodPut, "/api/v1/"+g.slug+"/roles/role-people", g.bearer["owner"],
		`{"name":"staff","permissions":["view_content"]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var changed platev.Event
	require.Eventually(t, func() bool {
		var ok bool
		changed, ok = findEvent(snapshot(), platev.EventRoleTemplateUpdated)
		return ok
	}, 2*time.Second, 10*time.Millisecond)
	assert.Equal(t, "staff", changed.Data["name"])
	assert.Equal(t, map[string]string{"permissions": (platauth.PermViewContent | platauth.PermManageMembers).String()}, changed.Before)
	assert.Equal(t, map[string]string{"permissions": platauth.PermViewContent.String()}, changed.After)
	var payload string
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT payload FROM audit_outbox WHERE event_id = $1`, changed.ID).Scan(&payload))
	stored, err := auditoutbox.Decode(payload)
	require.NoError(t, err)
	assert.Equal(t, changed.Data, stored.Data)
	assert.Equal(t, changed.Before, stored.Before)
	assert.Equal(t, changed.After, stored.After)
}

func TestReviewDecisionCommitsItsAuditIntent(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{
		pendingFrBlock("b1", "Hello", "Bonjour"),
	})
	db := outboxDB(t, s)
	snapshot, stop := collectEvents(t, s)
	defer stop()

	rec := callReviewBlockGoverned(t, s, wsID, projID, ids["Hello"], approveBody("fr"), testReviewer, "u-reviewer")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// A subscriber receives events in the order they were published, so once
	// this marker arrives every event the request published has too.
	s.EventBus.Publish(platev.Event{Type: "test.marker"})
	require.Eventually(t, func() bool {
		_, ok := findEvent(snapshot(), "test.marker")
		return ok
	}, 2*time.Second, 10*time.Millisecond)

	var decided []platev.Event
	for _, ev := range snapshot() {
		if ev.Type == platev.EventReviewDecided {
			decided = append(decided, ev)
		}
	}
	require.Len(t, decided, 1, "one record of the decision: the staged one")
	assert.Equal(t, "approved", decided[0].Data["decision"])
	assert.True(t, intentFor(t, db, decided[0]), "the decision's intent committed with the rung it moved")
}

func TestHandleAdminAuditGaps(t *testing.T) {
	srv, _, _, _, _ := newProjectMembersTestServer(t)
	srv.AuditLogger = bevent.NewAuditLogger(outboxDB(t, srv), srv.EventBus)
	t.Cleanup(srv.AuditLogger.Close)

	call := func(query string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		c := srv.GetEcho().NewContext(httptest.NewRequest(http.MethodGet, "/api/admin/audit/gaps"+query, nil), rec)
		require.NoError(t, srv.HandleAdminAuditGaps(c))
		return rec
	}

	rec := call("?older_than=1m&window=48h&limit=10&max_chain_rows=500")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var rep bevent.AuditGapReport
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &rep))
	assert.EqualValues(t, 60, rep.OlderThanSeconds)
	assert.EqualValues(t, 48*3600, rep.WindowSeconds)
	assert.NotNil(t, rep.UndeliveredIntents)
	assert.NotNil(t, rep.BrokenChains)

	for _, bad := range []string{"?older_than=soon", "?window=-1h", "?limit=0", "?max_chain_rows=-3", "?cursor=not-a-cursor"} {
		assert.Equal(t, http.StatusBadRequest, call(bad).Code, bad)
	}
}
