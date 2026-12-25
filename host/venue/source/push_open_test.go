package source

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// The answers a venue gives about a push, in the order a push goes through
// them.
var (
	applying = map[string]any{"push_id": "p1", "status": "in_progress", "total": 1, "in_progress": 1}
	landed   = map[string]any{"push_id": "p1", "status": "completed", "total": 1, "completed": 1}
	refused  = map[string]any{"push_id": "p1", "status": "failed", "total": 1, "failed": 1,
		"reason": "Another push changed kapi.yaml. Push again."}
	unlisted = map[string]any{"push_id": "p1", "status": "unknown", "total": 0}
)

// answeringServer is a ledgerServer whose answers about a push a test
// scripts: the first of answers each time it is asked, and the last one from
// then on. A nil answer is a server that is restarting.
type answeringServer struct {
	*httptest.Server
	mu      sync.Mutex
	answers []map[string]any
	asked   int
}

func newAnsweringServer(t *testing.T, projectID string, answers ...map[string]any) *answeringServer {
	t.Helper()
	rest := newLedgerServer(t, projectID, "completed")
	as := &answeringServer{answers: answers}
	as.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/sync/main/status") {
			rest.Config.Handler.ServeHTTP(w, r)
			return
		}
		as.mu.Lock()
		defer as.mu.Unlock()
		as.asked++
		answer := as.answers[0]
		if len(as.answers) > 1 {
			as.answers = as.answers[1:]
		}
		if answer == nil {
			http.Error(w, "restarting", http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(answer)
	}))
	t.Cleanup(as.Close)
	return as
}

// says replaces what the server answers from here on.
func (as *answeringServer) says(answers ...map[string]any) {
	as.mu.Lock()
	defer as.mu.Unlock()
	as.answers = answers
}

func (as *answeringServer) connect(t *testing.T, projectID string) *Connector {
	t.Helper()
	conn := scopeConnector(t, as.Server, projectID)
	conn.ingestWait = ingestWait{apply: time.Minute, silent: time.Minute, first: time.Millisecond}
	return conn
}

// toPush is how many texts the checkout counts as still to be pushed.
func toPush(t *testing.T, conn *Connector) int {
	t.Helper()
	st, err := conn.Status(t.Context())
	require.NoError(t, err)
	require.Empty(t, st.Errors)
	return st.PendingPush
}

// A push waits until the server has applied it, through a restart of the
// server, and says once that it is waiting.
func TestPush_WaitsUntilTheServerAppliedIt(t *testing.T) {
	srv := newAnsweringServer(t, "p-wait", applying, applying, nil, applying, landed)
	conn := srv.connect(t, "p-wait")
	require.Positive(t, toPush(t, conn))
	var told []string
	res, err := conn.Push(t.Context(), venueconn.PushOptions{Waiting: func(id string) { told = append(told, id) }})
	require.NoError(t, err)
	assert.Equal(t, venueconn.IngestApplied, res.Ingest)
	assert.Equal(t, []string{"p1"}, told)
	assert.Zero(t, toPush(t, conn))
	assert.Nil(t, bproject.LoadSyncCache(conn.project.Layout).OpenPush)
}

// A push the server took and then refused is an error, however late the
// refusal comes. The checkout still counts its content as to be pushed, and
// keeps the reason for `kapi status` until the next push.
func TestPush_ALateRefusalLeavesTheContentToPush(t *testing.T) {
	srv := newAnsweringServer(t, "p-late", applying, applying, applying, refused)
	conn := srv.connect(t, "p-late")
	before := toPush(t, conn)
	_, err := conn.Push(t.Context(), venueconn.PushOptions{})
	failed, ok := errors.AsType[*PushNotAppliedError](err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, "push p1 was not applied: Another push changed kapi.yaml. Push again. Nothing of it was stored", failed.Error())
	assert.Equal(t, before, toPush(t, conn))

	conn = reopen(t, srv, conn)
	assert.Equal(t, before, toPush(t, conn))
	open, err := conn.SettleOpenPush(t.Context())
	require.NoError(t, err)
	require.NotNil(t, open)
	assert.Equal(t, venueconn.IngestFailed, open.State)
	assert.Equal(t, "Another push changed kapi.yaml. Push again.", open.Reason)

	srv.says(landed)
	_, err = conn.Push(t.Context(), venueconn.PushOptions{})
	require.NoError(t, err)
	assert.Zero(t, toPush(t, conn))
	open, err = conn.SettleOpenPush(t.Context())
	require.NoError(t, err)
	assert.Nil(t, open)
}

// A push that outlasts the wait is still open. Asked again later, the checkout
// learns what became of it.
func TestPush_ThatOutlastsTheWaitIsAskedAboutLater(t *testing.T) {
	for name, tc := range map[string]struct {
		later  map[string]any
		state  string
		reason string
		sent   bool
	}{
		"it landed":                            {later: landed, sent: true},
		"it is still being applied":            {later: applying, state: venueconn.IngestQueued},
		"it was refused":                       {later: refused, state: venueconn.IngestFailed, reason: "Another push changed kapi.yaml. Push again."},
		"the server cannot be asked":           {later: nil, state: venueconn.IngestUnknown},
		"the server lost its record of a push": {later: unlisted, state: venueconn.IngestFailed, reason: "the server holds no record of it"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newAnsweringServer(t, "p-later", applying)
			conn := srv.connect(t, "p-later")
			conn.ingestWait.apply = 0
			before := toPush(t, conn)
			res, err := conn.Push(t.Context(), venueconn.PushOptions{})
			require.NoError(t, err)
			require.Equal(t, venueconn.IngestQueued, res.Ingest)
			assert.Equal(t, before, toPush(t, conn), "what the server has not applied is still to be pushed")

			srv.says(tc.later)
			conn = reopen(t, srv, conn)
			open, err := conn.SettleOpenPush(t.Context())
			require.NoError(t, err)
			if tc.sent {
				assert.Nil(t, open)
				assert.Zero(t, toPush(t, reopen(t, srv, conn)))
				return
			}
			require.NotNil(t, open)
			assert.Equal(t, venueconn.OpenPush{ID: "p1", State: tc.state, SentAt: open.SentAt, Reason: tc.reason}, *open)
			assert.NotEmpty(t, open.SentAt)
			assert.Equal(t, before, toPush(t, reopen(t, srv, conn)))
		})
	}
}

// A push that may wait only until a given time asks once, and then says what
// it knows. It stays on record for a later question.
func TestPush_WaitsNoLongerThanItMay(t *testing.T) {
	for name, tc := range map[string]struct {
		answers []map[string]any
		want    string
		open    bool
	}{
		"the server is applying it":     {answers: []map[string]any{applying}, want: venueconn.IngestQueued, open: true},
		"the server has applied it":     {answers: []map[string]any{landed}, want: venueconn.IngestApplied},
		"the server does not answer":    {answers: []map[string]any{nil}, want: venueconn.IngestUnknown, open: true},
		"the server has not started it": {answers: []map[string]any{unlisted}, want: venueconn.IngestUnknown, open: true},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newAnsweringServer(t, "p-until", tc.answers...)
			conn := srv.connect(t, "p-until")
			conn.ingestWait.unlisted = time.Minute
			res, err := conn.Push(t.Context(), venueconn.PushOptions{Until: time.Now()})
			require.NoError(t, err)
			assert.Equal(t, tc.want, res.Ingest)
			assert.Equal(t, "p1", res.PushID)
			assert.Equal(t, tc.open, bproject.LoadSyncCache(conn.project.Layout).OpenPush != nil)
		})
	}
}

// A push somebody interrupts while it waits stays on record.
func TestPush_InterruptedWhileItWaits(t *testing.T) {
	srv := newAnsweringServer(t, "p-stop", applying)
	conn := srv.connect(t, "p-stop")
	before := toPush(t, conn)
	ctx, stop := context.WithCancel(t.Context())
	_, err := conn.Push(ctx, venueconn.PushOptions{Waiting: func(string) { stop() }})
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "`kapi status` shows what became of it")
	assert.Empty(t, loadRefs(t, conn).Ref("main").Context, "the next push does not assert what this one may have changed")

	conn = reopen(t, srv, conn)
	assert.Equal(t, before, toPush(t, conn))
	srv.says(landed)
	open, err := conn.SettleOpenPush(t.Context())
	require.NoError(t, err)
	assert.Nil(t, open)
	assert.Zero(t, toPush(t, conn))
}

// A server that does not list a push, or refuses the question, ends the wait
// at once: asking again would not change the answer.
func TestConfirmIngest_AServerThatCannotSay(t *testing.T) {
	t.Run("no record of the push", func(t *testing.T) {
		srv := newAnsweringServer(t, "p-none", unlisted)
		state, _, _, err := srv.connect(t, "p-none").confirmIngest(t.Context(), "p1", venueconn.PushOptions{})
		require.NoError(t, err)
		assert.Equal(t, venueconn.IngestUnknown, state)
	})
	t.Run("no such question", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		t.Cleanup(srv.Close)
		conn := scopeConnector(t, srv, "p-old")
		began := time.Now()
		state, _, _, err := conn.confirmIngest(t.Context(), "p1", venueconn.PushOptions{})
		require.NoError(t, err)
		assert.Equal(t, venueconn.IngestUnknown, state)
		assert.Less(t, time.Since(began), defaultIngestWait.unlisted)
	})
}

// reopen is the connector another kapi command opens on the same checkout.
func reopen(t *testing.T, srv *answeringServer, conn *Connector) *Connector {
	t.Helper()
	next := *conn
	next.cache = bproject.LoadSyncCache(conn.project.Layout)
	next.cacheRead, next.refsRead = nil, nil
	next.noteCache()
	next.client = apiclient.NewProjectBearerClient(srv.URL, conn.project.Recipe.Server.ProjectID(), "test-token")
	next.client.SetStream("main")
	return &next
}
