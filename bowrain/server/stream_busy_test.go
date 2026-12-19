package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/apierror"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// pushApplying holds a project's main stream the way an applying push does and
// returns what ends the push.
func pushApplying(t *testing.T, cs *bstore.PostgresStore, pid string) (end func()) {
	t.Helper()
	held, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	ctx := context.WithoutCancel(t.Context())
	go func() {
		done <- cs.ApplyPush(ctx, func(tx platstore.PushApplier) error {
			if err := tx.SetBlockOrder(ctx, pid, "main", "greetings.txt", nil); err != nil {
				return err
			}
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	var once sync.Once
	end = func() {
		once.Do(func() {
			close(release)
			assert.NoError(t, <-done)
		})
	}
	t.Cleanup(end)
	return end
}

// busyFixture is a project of n translated blocks.
func busyFixture(t *testing.T, n int) (*Server, *bstore.PostgresStore, string, []string) {
	t.Helper()
	srv, cs := newReviewTestServer(t)
	srv.streamWait = 200 * time.Millisecond
	blocks := make([]*model.Block, n)
	for i := range blocks {
		blocks[i] = &model.Block{ID: fmt.Sprintf("b%d", i), Name: fmt.Sprintf("k%d", i), Translatable: true}
		blocks[i].SetSourceText(fmt.Sprintf("Hello %d", i))
		blocks[i].SetTargetText("fr", fmt.Sprintf("Bonjour %d", i))
	}
	pid, ids := seedReviewProject(t, cs, blocks)
	out := make([]string, n)
	for i := range out {
		out[i] = ids[fmt.Sprintf("Hello %d", i)]
	}
	return srv, cs, pid, out
}

// frHolds is the French translation of a block: its status, its text and the
// decision on record.
func frHolds(t *testing.T, srv *Server, cs *bstore.PostgresStore, pid, bid string) (model.TargetStatus, string, *venue.UnitDecision) {
	t.Helper()
	sb, err := cs.GetBlock(t.Context(), pid, "main", bid)
	require.NoError(t, err)
	target, _ := sb.Block.TargetEdition("fr")
	return model.TargetStatus(target.Status), sb.Block.TargetText("fr"), srv.unitDecisionFor(t.Context(), pid, "main", sb, "fr")
}

// callHandler calls handler with body as a caller who holds every permission.
func callHandler(t *testing.T, srv *Server, pid, body string, handler func(*echo.Context) error) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(req, rec)
	setCallerPermissions(c, platauth.PermAll)
	c.Set("user_id", "user-1")
	c.Set("workspace_id", "ws-1")
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "acme"}, {Name: "id", Value: pid}, {Name: "ref", Value: "main"}})
	if err := handler(c); err != nil {
		require.ErrorIs(t, err, errAnswered)
	}
	return rec
}

// A decision and a saved translation sent while a push is being applied are
// refused as busy, with Retry-After, and nothing of either is stored. The same
// change set lands once the push has ended.
func TestApplyChanges_RefusedWhileAPushIsApplied(t *testing.T) {
	srv, cs, pid, ids := busyFixture(t, 1)
	bid := ids[0]
	ref, rev := at("greetings.txt", bid, "fr"), targetRev(t, cs, pid, bid, "fr")
	was, text, _ := frHolds(t, srv, cs, pid, bid)
	for name, ops := range map[string][]change.Op{
		"approve":          {decide(ref, rev, change.OutcomeEstablish)},
		"reject":           {decide(ref, rev, change.OutcomeReject)},
		"save":             {setText(ref, rev, "Salut")},
		"save and approve": {setText(ref, rev, "Salut"), decide(ref, rev, change.OutcomeEstablish)},
	} {
		t.Run(name, func(t *testing.T) {
			end := pushApplying(t, cs, pid)
			start := time.Now()
			rec, res := sendChanges(t, srv, pid, fullCaller, change.Set{Ops: ops})
			assert.Less(t, time.Since(start), 5*time.Second)
			require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
			assert.Equal(t, streamRetryAfter, rec.Header().Get("Retry-After"))
			assert.Equal(t, change.SetRefused, res.Status)
			assert.Equal(t, change.CodeBusy, res.Ops[0].Error.Code)
			end()
			status, now, decision := frHolds(t, srv, cs, pid, bid)
			assert.Equal(t, was, status)
			assert.Equal(t, text, now)
			assert.Nil(t, decision)
		})
	}

	rec, res := sendChanges(t, srv, pid, fullCaller, change.Set{Ops: []change.Op{decide(ref, rev, change.OutcomeEstablish)}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, change.SetApplied, res.Status)
	status, _, decision := frHolds(t, srv, cs, pid, bid)
	assert.Equal(t, model.TargetStatusEstablished, status)
	require.NotNil(t, decision)
	assert.Equal(t, venue.ReviewStateApproved, decision.ReviewState)
}

// An approval of the source meets the same bound, and leaves neither the
// status nor a record.
func TestApplyChanges_ASourceApprovalIsRefusedWhileAPushIsApplied(t *testing.T) {
	srv, cs, pid, ids := busyFixture(t, 1)
	end := pushApplying(t, cs, pid)
	set := change.Set{Ops: []change.Op{decide(at("greetings.txt", ids[0], ""), sourceRev(t, cs, pid, ids[0]), change.OutcomeEstablish)}}
	rec, _ := sendChanges(t, srv, pid, fullCaller, set)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	end()
	assert.NotEqual(t, model.SourceStatusEstablished, sourceStatusOf(getStoredBlock(t, cs, pid, ids[0])))

	rec, _ = sendChanges(t, srv, pid, fullCaller, set)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, model.SourceStatusEstablished, sourceStatusOf(getStoredBlock(t, cs, pid, ids[0])))
}

// A change set of many decisions waits once, not once per decision, and so do
// the bulk review and the approve-passing pass. All answer the typed code.
func TestBulkReviewsWaitOnceForAPush(t *testing.T) {
	srv, cs, pid, ids := busyFixture(t, 20)
	srv.streamWait = 400 * time.Millisecond
	pushApplying(t, cs, pid)
	const atMost = 4 * time.Second // twenty waits would take eight

	set := change.Set{}
	for _, bid := range ids {
		set.Ops = append(set.Ops, decide(at("greetings.txt", bid, "fr"), targetRev(t, cs, pid, bid, "fr"), change.OutcomeEstablish))
	}
	start := time.Now()
	rec, res := sendChanges(t, srv, pid, fullCaller, set)
	assert.Less(t, time.Since(start), atMost)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	for _, op := range res.Ops {
		assert.Equal(t, change.CodeBusy, op.Error.Code)
	}

	bulk, err := json.Marshal(map[string]any{"block_ids": ids, "target_locale": "fr", "approve": true})
	require.NoError(t, err)
	for name, call := range map[string]func() *httptest.ResponseRecorder{
		"bulk review": func() *httptest.ResponseRecorder {
			return callHandler(t, srv, pid, string(bulk), srv.HandleBulkReviewBlocks)
		},
		"approve passing": func() *httptest.ResponseRecorder { return callHandler(t, srv, pid, `{}`, srv.HandleApprovePassing) },
	} {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			rec := call()
			assert.Less(t, time.Since(start), atMost)
			require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
			assert.Equal(t, streamRetryAfter, rec.Header().Get("Retry-After"))
			assert.Contains(t, rec.Body.String(), apierror.CodePushInProgress)
		})
	}
	for _, bid := range ids {
		status, _, decision := frHolds(t, srv, cs, pid, bid)
		assert.NotEqual(t, model.TargetStatusEstablished, status)
		assert.Nil(t, decision)
	}
}

// A tool's drafts meet the same bound and the same typed refusal.
func TestAToolsDraftsAreRefusedWhileAPushIsApplied(t *testing.T) {
	srv, cs, pid, ids := busyFixture(t, 1)
	proj, err := cs.GetProject(t.Context(), pid)
	require.NoError(t, err)
	sb, err := cs.GetBlock(t.Context(), pid, "main", ids[0])
	require.NoError(t, err)
	pushApplying(t, cs, pid)

	pass := beginToolPass([]*venue.StoredBlock{sb}, proj.DefaultSourceLanguage)
	sb.Block.SetTargetText("de", "Hallo")
	_, err = pass.commit(t.Context(), srv.commitTo(nil, proj, "main", proj.WorkspaceID), "tool", []*model.Block{sb.Block})
	require.ErrorIs(t, err, platstore.ErrStreamBusy)
	require.ErrorIs(t, srv.streamTakesWrites(t.Context(), pid, "main"), platstore.ErrStreamBusy)
}
