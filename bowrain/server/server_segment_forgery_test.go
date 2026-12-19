package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/neokapi/neokapi/terms/termtypes"

	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/projector"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// anonymousProject creates an unclaimed project through the route kapi uses
// before anyone signs in, and returns its id and claim token.
func anonymousProject(t *testing.T, s *Server, id string) (string, string) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"id": id, "name": "anon", "default_source_language": "en"})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/projects/anonymous", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.GetEcho().ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var resp AnonymousProjectResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	return resp.ProjectID, resp.ClaimToken
}

// pushLedgerThroughRoutes runs a push through the flat sync routes: init, one
// chunk of one block, and a commit carrying objects as its context ledger
// part. It returns the commit's answer.
func pushLedgerThroughRoutes(t *testing.T, s *Server, authHeader, projectID string, objects []apiclient.ContextObjectWire) *httptest.ResponseRecorder {
	t.Helper()
	e := s.GetEcho()
	do := func(method, path string, body []byte, contentType string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/projects/"+projectID+"/sync/main"+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("Authorization", authHeader)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	block := &pb.SyncBlock{Id: "b1", ItemName: "en.json", SourceText: "Hello", Translatable: true}
	chunk, err := proto.Marshal(&pb.SyncChunk{ContentType: "blocks", RecordCount: 1, Blocks: []*pb.SyncBlock{block}})
	require.NoError(t, err)
	itemHash := venue.ComputeItemHash(map[string]string{"b1": "h1"})
	initBody, err := json.Marshal(map[string]any{
		"project_id": projectID, "item_hashes": map[string]string{"en.json": itemHash},
		"content_model_epoch": venue.ContentModelEpoch,
	})
	require.NoError(t, err)
	rec := do(http.MethodPost, "/push/init", initBody, "application/json")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var initResp struct {
		UploadID string `json:"upload_id"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &initResp))
	rec = do(http.MethodPut, "/push/chunks/"+initResp.UploadID+"/0", chunk, "application/octet-stream")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	sum := sha256.Sum256(chunk)
	commit, err := json.Marshal(map[string]any{
		"upload_id": initResp.UploadID, "project_id": projectID, "stream": "main",
		"chunks": []map[string]any{{
			"index": 0, "content_type": "blocks", "hash": hex.EncodeToString(sum[:]),
			"record_count": 1, "byte_size": len(chunk),
		}},
		"items":               []map[string]string{{"name": "en.json", "format": "json"}},
		"content_model_epoch": venue.ContentModelEpoch,
		"context_objects":     objects,
	})
	require.NoError(t, err)
	return do(http.MethodPost, "/push/commit", commit, "application/json")
}

// drainPushQueueGated is drainPushQueue with the worker wired as
// bowrain-worker wires it: one PostgreSQL transition per push, and the review
// gate resolving each pusher's principal from the auth store.
func drainPushQueueGated(t *testing.T, s *Server) []error {
	t.Helper()
	cs, ok := s.ContentStore.(*bstore.PostgresStore)
	require.True(t, ok)
	gate := func(wsID string) termslog.Principals {
		return (&principal.Resolver{Store: s.AuthStore}).PusherPrincipals(wsID)
	}
	transition, err := jobs.NewPostgresPushTransition(t.Context(), cs.DB(), cs, nil, nil, gate)
	require.NoError(t, err)
	var failed []error
	for {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		jobID, ack, _, err := s.JobQueue.Dequeue(ctx)
		cancel()
		if err != nil || jobID == "" {
			return failed
		}
		deps := &jobs.WorkerDeps{
			JobStore: s.JobStore, ContentStore: s.ContentStore, BlobStore: s.BlobStore,
			Queue: s.JobQueue, PushTransition: transition,
		}
		if err := jobs.ProcessSyncPushJobForTest(t.Context(), deps, jobID); err != nil {
			failed = append(failed, err)
		}
		ack()
	}
}

// checkoutSegment is a segment of terms writes a checkout made, named under
// writer, and the ids of its operations.
func checkoutSegment(t *testing.T, key workspace.ProjectKey, writer string) (apiclient.ContextObjectWire, []string) {
	t.Helper()
	ctx := t.Context()
	co := openGateCheckout(t, key)
	require.NoError(t, co.w.Terms().AddConcept(ctx, termtypes.Concept{ID: "c-forged", Terms: []termtypes.Term{{Text: "forged", Locale: "en"}}}))
	ops, err := co.ws.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: projector.KindTerms})
	require.NoError(t, err)
	require.NotEmpty(t, ops)
	ids := make([]string, 0, len(ops))
	for i := range ops {
		ops[i].Seq = 0
		ids = append(ids, ops[i].ID)
	}
	data, err := workspace.EncodeSegment(ops)
	require.NoError(t, err)
	return apiclient.ContextObjectWire{Name: workspace.SegmentName(writer, ops[0].ID), Data: data}, ids
}

// admittedOps reads a project's log as every reader on the server reads it,
// through the review gate, and returns the ids of the operations that take
// effect.
func admittedOps(t *testing.T, s *Server, projectID string) []string {
	t.Helper()
	ctx := t.Context()
	cos, ok := s.contextObjects()
	require.True(t, ok)
	key, err := cos.ContextKey(ctx, projectID)
	require.NoError(t, err)
	if key == "" {
		return nil
	}
	gate, err := s.termsGate(ctx, projectID)
	require.NoError(t, err)
	rd, err := termslog.ReadGated(ctx, cos, gate, projectID, workspace.ProjectKey(key))
	require.NoError(t, err)
	var out []string
	for _, e := range rd.Admitted {
		out = append(out, e.Op.ID)
	}
	return out
}

// A claim token authenticates nobody: it lets kapi push to one unclaimed
// project before anyone signs in. A push made with one cannot name a segment
// as the server's: the commit refuses it, nothing is queued or stored, and no
// operation it carried takes effect.
func TestClaimTokenPush_CannotForgeAServerSegment(t *testing.T) {
	s, _ := newTestServer(t)
	withPostgresTerms(t, s)
	pid, claim := anonymousProject(t, s, "")
	key := workspace.ProjectKey("prj_claimforgedclaimforgedclaim")
	seg, ids := checkoutSegment(t, key, termslog.Writer)

	rec := pushLedgerThroughRoutes(t, s, "ClaimToken "+claim, pid, []apiclient.ContextObjectWire{seg})
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), contextReservedWriterCode)
	assert.Empty(t, drainPushQueueGated(t, s), "nothing was queued")

	cos, _ := s.contextObjects()
	names, err := cos.ListContextObjects(t.Context(), pid, workspace.RemoteLogDir)
	require.NoError(t, err)
	assert.NotContains(t, names, seg.Name, "the segment is not stored")
	admitted := admittedOps(t, s, pid)
	for _, id := range ids {
		assert.NotContains(t, admitted, id, "operation %s takes effect", id)
	}
}

// No push writes under the server's writer name, whoever makes it: the
// owner's push of context objects and the owner's push commit are refused as
// a claim token's is.
func TestServerSegment_RefusedOnEveryPushPath(t *testing.T) {
	s, owner := newTestServer(t)
	p := gateProject(t, s)
	hs := httptest.NewServer(s.GetEcho())
	t.Cleanup(hs.Close)
	key := workspace.ProjectKey("prj_ownerforgedownerforgedowner")
	seg, ids := checkoutSegment(t, key, termslog.Writer)

	err := contextRemote(t, hs.URL, "test", p.ID, owner).Put(t.Context(), workspace.Object{Name: seg.Name, Data: seg.Data})
	require.Error(t, err, "the push of context objects is refused")
	assert.Contains(t, err.Error(), "only the server writes under")

	rec := commitWithParts(t, s, p.ID, platauth.PermAll, map[string]any{"context_objects": []apiclient.ContextObjectWire{seg}})
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), contextReservedWriterCode)
	assert.NotContains(t, rec.Body.String(), "push_id", "a refused part queues nothing")

	admitted := admittedOps(t, s, p.ID)
	for _, id := range ids {
		assert.NotContains(t, admitted, id)
	}
}

// A claim token's push stores what it carries under the claim, never under
// nobody, and a governed operation in it takes effect nowhere: it waits as a
// suggestion for a member to keep.
func TestClaimTokenPush_GovernedOperationsStandAsSuggestions(t *testing.T) {
	s, _ := newTestServer(t)
	withPostgresTerms(t, s)
	// The checkout created the project from its recipe, whose id is the key
	// its context is recorded under.
	key := workspace.ProjectKey("prj_claimpushclaimpushclaimpush")
	pid, claim := anonymousProject(t, s, string(key))
	seg, ids := checkoutSegment(t, key, "w0claim")

	rec := pushLedgerThroughRoutes(t, s, "ClaimToken "+claim, pid, []apiclient.ContextObjectWire{seg})
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	require.Empty(t, drainPushQueueGated(t, s))

	cos, _ := s.contextObjects()
	obj, err := cos.GetContextObject(t.Context(), pid, seg.Name)
	require.NoError(t, err)
	assert.Equal(t, platstore.Pusher{Claim: pid}, obj.PushedBy, "the segment names the claim")
	admitted := admittedOps(t, s, pid)
	for _, id := range ids {
		assert.NotContains(t, admitted, id, "operation %s takes effect", id)
	}
}

// A verdict the server recorded stands whatever repeats its id. A push that
// carries the same operation is refused, though the project holds it; and a
// copy that reaches the log another way, in a member's segment whose name
// sorts before the server's, leaves the server's verdict trusted on every
// reader.
func TestServerVerdict_ARepeatedIDLeavesTheVerdictStanding(t *testing.T) {
	s, owner := newTestServer(t)
	p := gateProject(t, s)
	hs := httptest.NewServer(s.GetEcho())
	t.Cleanup(hs.Close)
	ctx := t.Context()
	key := workspace.ProjectKey("prj_verdictrepeatverdictrepeatv")
	seg, ids := checkoutSegment(t, key, "w0member")
	require.NoError(t, contextRemote(t, hs.URL, "test", p.ID, owner).Put(ctx, workspace.Object{Name: seg.Name, Data: seg.Data}))

	// The server's own verdict, demoting the member's terms write.
	cos, _ := s.contextObjects()
	verdict, err := workspace.GateVerdict(key, time.Now(), ids[:1])
	require.NoError(t, err)
	verdict.ID = workspace.NewOpID(time.Now(), ids[len(ids)-1])
	data, err := workspace.EncodeSegment([]workspace.Op{verdict})
	require.NoError(t, err)
	require.NoError(t, cos.PutContextObjects(ctx, p.ID, platstore.ServerPusher(),
		[]platstore.ContextObject{{Name: workspace.SegmentName(termslog.Writer, verdict.ID), Data: data}}))

	repeated := workspace.SegmentName("a0", verdict.ID)
	err = contextRemote(t, hs.URL, "test", p.ID, owner).Put(ctx, workspace.Object{Name: repeated, Data: data})
	require.Error(t, err, "a push repeating the verdict is refused")
	assert.Contains(t, err.Error(), "only the server records")

	require.NoError(t, cos.PutContextObjects(ctx, p.ID, platstore.Member("test-user"),
		[]platstore.ContextObject{{Name: repeated, Data: data}}))
	ledgerLog := &contextLog{objects: cos, cache: s.contextLogs.project(p.ID), project: p.ID}
	verdicts, err := ledgerLog.Select(ctx, workspace.OpQuery{KindPrefix: workspace.OpGateVerdict})
	require.NoError(t, err)
	require.Len(t, verdicts, 1, "the context ledger still reads the server's verdict")
	assert.Equal(t, verdict.ID, verdicts[0].ID)
	assert.NotContains(t, admittedOps(t, s, p.ID), ids[0], "the review gate still demotes the write")
}

// The server's admitted markers are read by a checkout and written by no push.
// A member reads them through the context objects routes, under judged/, and
// they name the governed operations admission admitted. A push naming an
// object under judged/ is refused on both push paths, and nothing is stored.
func TestAdmittedMarkers_ReadByACheckoutAndWrittenByNoPush(t *testing.T) {
	s, owner := newTestServer(t)
	p := gateProject(t, s)
	hs := httptest.NewServer(s.GetEcho())
	t.Cleanup(hs.Close)
	ctx := t.Context()
	cos, _ := s.contextObjects()
	key := workspace.ProjectKey("prj_markersmarkersmarkersmarker")
	_, err := cos.BindContextKey(ctx, p.ID, string(key))
	require.NoError(t, err)
	seg, ids := checkoutSegment(t, key, "kapiowner")
	remote := contextRemote(t, hs.URL, "test", p.ID, owner)
	require.NoError(t, remote.Put(ctx, workspace.Object{Name: seg.Name, Data: seg.Data}))

	names, err := remote.List(ctx, workspace.RemoteJudgedDir)
	require.NoError(t, err)
	require.NotEmpty(t, names, "the owner's admitted write has a marker")
	var marked []string
	for _, name := range names {
		data, err := remote.Get(ctx, name)
		require.NoError(t, err)
		got, err := workspace.DecodeJudgement(data)
		require.NoError(t, err)
		marked = append(marked, got...)
	}
	for _, id := range ids {
		assert.Contains(t, marked, id, "operation %s is marked admitted", id)
	}

	forged, err := workspace.EncodeJudgement([]string{workspace.NewOpID(time.Now(), "")})
	require.NoError(t, err)
	name := workspace.JudgementName("kapiowner", workspace.NewOpID(time.Now(), ""))
	require.Error(t, remote.Put(ctx, workspace.Object{Name: name, Data: forged}), "the push of context objects is refused")
	rec := commitWithParts(t, s, p.ID, platauth.PermAll, map[string]any{"context_objects": []apiclient.ContextObjectWire{{Name: name, Data: forged}}})
	assert.GreaterOrEqual(t, rec.Code, http.StatusBadRequest, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "push_id", "a refused part queues nothing")
	held, err := cos.ListContextObjects(ctx, p.ID, workspace.RemoteJudgedDir)
	require.NoError(t, err)
	assert.NotContains(t, held, name, "the forged marker is not stored")
}

// The writer id a claim token pushed under passes to the member who redeemed
// the claim, and to no other member of the workspace the project moved to.
func TestClaimTokenPush_TheWriterIDPassesToTheRedeemer(t *testing.T) {
	s, owner := newTestServer(t)
	withPostgresTerms(t, s)
	key := workspace.ProjectKey("prj_claimwriterclaimwriterclaimw")
	pid, claim := anonymousProject(t, s, string(key))
	first, _ := checkoutSegment(t, key, "w0claim")
	rec := pushLedgerThroughRoutes(t, s, "ClaimToken "+claim, pid, []apiclient.ContextObjectWire{first})
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	require.Empty(t, drainPushQueueGated(t, s))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/projects/claim", strings.NewReader(`{"claim_token":"`+claim+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+owner)
	claimed := httptest.NewRecorder()
	s.GetEcho().ServeHTTP(claimed, req)
	require.Equal(t, http.StatusOK, claimed.Code, claimed.Body.String())

	other := gateMember(t, s, "other-admin", platauth.RoleAdmin)
	second, _ := checkoutSegment(t, key, "w0claim")
	rec = pushLedgerThroughRoutes(t, s, "Bearer "+other, pid, []apiclient.ContextObjectWire{second})
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	var refused ErrorResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &refused))
	assert.Equal(t, apiclient.ContextWriterAccountCode, refused.Code, "a member who did not redeem the claim is refused")

	rec = pushLedgerThroughRoutes(t, s, "Bearer "+owner, pid, []apiclient.ContextObjectWire{second})
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	require.Empty(t, drainPushQueueGated(t, s), "the member who redeemed the claim pushes on under its writer id")
	cos, _ := s.contextObjects()
	obj, err := cos.GetContextObject(t.Context(), pid, second.Name)
	require.NoError(t, err)
	assert.Equal(t, platstore.Member("test-user"), obj.PushedBy)
}
