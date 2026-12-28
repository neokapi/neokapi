package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// preparedPush is a push whose content is uploaded and whose commit was not
// sent yet.
type preparedPush struct {
	t      *testing.T
	srv    *Server
	token  string
	pid    string
	commit []byte
	upload string
}

func (p *preparedPush) do(method, path string, body []byte) *httptest.ResponseRecorder {
	p.t.Helper()
	req := httptest.NewRequest(method, "/api/v1/projects/"+p.pid+"/sync/main"+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.token)
	rec := httptest.NewRecorder()
	p.srv.GetEcho().ServeHTTP(rec, req)
	return rec
}

// send commits the push and returns its id.
func (p *preparedPush) send() string {
	p.t.Helper()
	rec := p.do(http.MethodPost, "/push/commit", p.commit)
	require.Equal(p.t, http.StatusAccepted, rec.Code, rec.Body.String())
	var resp struct {
		PushID string `json:"push_id"`
	}
	require.NoError(p.t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.NotEmpty(p.t, resp.PushID)
	return resp.PushID
}

func preparePush(t *testing.T, srv *Server, token, pid, text string) *preparedPush {
	t.Helper()
	p := &preparedPush{t: t, srv: srv, token: token, pid: pid}
	body, err := json.Marshal(map[string]any{
		"item_hashes": map[string]string{"en.json": "new"}, "content_model_epoch": venue.ContentModelEpoch,
	})
	require.NoError(t, err)
	rec := p.do(http.MethodPost, "/push/init", body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var init struct {
		UploadID   string `json:"upload_id"`
		CommitOnce bool   `json:"commit_once"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &init))
	require.True(t, init.CommitOnce, "init states that a commit may arrive twice")
	p.upload = init.UploadID
	p.commit = p.commitOf(text)
	return p
}

// commitOf uploads the text as the one chunk of the push and returns the
// commit of it.
func (p *preparedPush) commitOf(text string) []byte {
	t := p.t
	t.Helper()
	b := &model.Block{ID: "b1", Translatable: true}
	b.SetSourceText(text)
	chunk, err := proto.Marshal(&pb.SyncChunk{ContentType: "blocks", RecordCount: 1,
		Blocks: []*pb.SyncBlock{venue.BlockToProto(b, "en.json")}})
	require.NoError(t, err)
	rec := p.do(http.MethodPut, "/push/chunks/"+p.upload+"/0", chunk)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	sum := sha256.Sum256(chunk)
	commit, err := json.Marshal(map[string]any{
		"upload_id": p.upload,
		"chunks": []map[string]any{{"index": 0, "content_type": "blocks",
			"hash": hex.EncodeToString(sum[:]), "record_count": 1, "byte_size": len(chunk)}},
		"items": []map[string]string{{"name": "en.json", "format": "json"}},
	})
	require.NoError(t, err)
	return commit
}

// A client whose connection broke during the commit does not know whether the
// commit arrived, and sends it again. The second one is the same push, before
// the worker applied the first and after, when the uploaded chunks are gone.
func TestPushCommit_ArrivingTwiceIsOnePush(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	p := preparePush(t, srv, token, pid, "Hello")

	first := p.send()
	assert.Equal(t, first, p.send(), "before the worker applied it")
	drainPushQueue(t, srv)
	assert.Equal(t, first, p.send(), "after the worker applied it")
	drainPushQueue(t, srv)

	pushed, err := srv.JobStore.ListJobsByPushID(t.Context(), first)
	require.NoError(t, err)
	require.Len(t, pushed, 1)
	assert.Equal(t, jobs.StatusCompleted, pushed[0].Status, pushed[0].Error)
}

// The server adds who pushed to what the client sent. A repeat with a new
// token, or under a changed name, is still the same commit.
func TestPushCommit_ArrivingAgainWithANewTokenIsOnePush(t *testing.T) {
	srv, token := newTestServer(t)
	p := preparePush(t, srv, token, createProject(t, srv, token), "Hello")
	first := p.send()

	user, err := srv.AuthStore.GetUser(t.Context(), "test-user")
	require.NoError(t, err)
	user.Name = "Changed"
	p.token, err = platauth.GenerateToken(user, srv.Config.JWTSecret, time.Hour)
	require.NoError(t, err)
	require.NotEqual(t, token, p.token)

	assert.Equal(t, first, p.send())
}

// An upload is one push of one content. Other content under the same upload
// id is rejected, before the worker applied the push and after, and the push
// stays as it is.
func TestPushCommit_OtherContentOfTheSameUploadIsRejected(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	p := preparePush(t, srv, token, pid, "Hello")
	first := p.send()
	other := p.commitOf("World")

	for _, when := range []string{"queued", "applied"} {
		rec := p.do(http.MethodPost, "/push/commit", other)
		require.Equal(t, http.StatusConflict, rec.Code, "%s: %s", when, rec.Body.String())
		assert.Equal(t, apiclient.PushUploadCommittedCode, pushRefusalCode(t, rec.Body.Bytes()), when)
		assert.Contains(t, rec.Body.String(), "push again", when)
		drainPushQueue(t, srv)
	}

	job, err := srv.JobStore.GetJob(t.Context(), first)
	require.NoError(t, err)
	assert.Equal(t, jobs.StatusCompleted, job.Status, job.Error)
	blocks, err := srv.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: pid, Stream: "main"})
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	assert.Equal(t, "Hello", blocks[0].SourceText())
}

// Two commits of one upload with different content that arrive at the same
// moment make one push, and the other one is rejected.
func TestPushCommit_OtherContentAtTheSameMomentIsRejected(t *testing.T) {
	srv, token := newTestServer(t)
	p := preparePush(t, srv, token, createProject(t, srv, token), "Hello")
	commits := [][]byte{p.commit, p.commitOf("World")}
	codes := make([]int, len(commits))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range commits {
		wg.Go(func() {
			<-start
			codes[i] = p.do(http.MethodPost, "/push/commit", commits[i]).Code
		})
	}
	close(start)
	wg.Wait()

	assert.ElementsMatch(t, []int{http.StatusAccepted, http.StatusConflict}, codes)
}

// Commits of one upload that arrive at the same moment find no push yet, and
// only one of them can make it. Each round has a project of its own, because
// the route takes three commits at once for one project.
func TestPushCommit_ArrivingAtTheSameMomentIsOnePush(t *testing.T) {
	srv, token := newTestServer(t)
	for range 5 {
		p := preparePush(t, srv, token, createProject(t, srv, token), "Hello")
		responses := make([]*httptest.ResponseRecorder, 3)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range responses {
			wg.Go(func() {
				<-start
				responses[i] = p.do(http.MethodPost, "/push/commit", p.commit)
			})
		}
		close(start)
		wg.Wait()

		for _, rec := range responses {
			require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), `"push_id":"`+p.upload+`"`)
		}
		drainPushQueue(t, srv)
		pushed, err := srv.JobStore.ListJobsByPushID(t.Context(), p.upload)
		require.NoError(t, err)
		require.Len(t, pushed, 1)
		assert.Equal(t, jobs.StatusCompleted, pushed[0].Status, pushed[0].Error)
	}
}

// A server that stops between the job row and the queue leaves a job without a
// message. The commit that arrives again puts it in the queue.
func TestPushCommit_ArrivingAgainQueuesAJobTheQueueNeverGot(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	p := preparePush(t, srv, token, pid, "Hello")
	queue := srv.JobQueue
	srv.JobQueue = jobs.NewChannelQueue(4)
	first := p.send()
	srv.JobQueue = queue

	assert.Equal(t, first, p.send())
	drainPushQueue(t, srv)

	job, err := srv.JobStore.GetJob(t.Context(), first)
	require.NoError(t, err)
	assert.Equal(t, jobs.StatusCompleted, job.Status, job.Error)
}

// refusingQueue rejects the first job after it ran before.
type refusingQueue struct {
	jobs.Queue
	before func()
}

func (q *refusingQueue) Enqueue(ctx context.Context, jobID string) error {
	if before := q.before; before != nil {
		q.before = nil
		before()
		return errors.New("the queue is away")
	}
	return q.Queue.Enqueue(ctx, jobID)
}

// A commit whose job the queue rejects leaves no push, so the commit can be
// sent again.
func TestPushCommit_AJobTheQueueRejectsLeavesNoPush(t *testing.T) {
	srv, token := newTestServer(t)
	p := preparePush(t, srv, token, createProject(t, srv, token), "Hello")
	srv.JobQueue = &refusingQueue{Queue: srv.JobQueue, before: func() {}}

	rec := p.do(http.MethodPost, "/push/commit", p.commit)

	require.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
	pushed, err := srv.JobStore.ListJobsByPushID(t.Context(), p.upload)
	require.NoError(t, err)
	assert.Empty(t, pushed)
}

// The queue can reject the job of a commit after the same commit arrived
// again and was accepted. The push that the second one got stays.
func TestPushCommit_ALateQueueErrorKeepsThePushOfTheSecondCommit(t *testing.T) {
	srv, token := newTestServer(t)
	p := preparePush(t, srv, token, createProject(t, srv, token), "Hello")
	var second string
	srv.JobQueue = &refusingQueue{Queue: srv.JobQueue, before: func() { second = p.send() }}

	first := p.send()

	assert.Equal(t, second, first)
	drainPushQueue(t, srv)
	pushed, err := srv.JobStore.ListJobsByPushID(t.Context(), second)
	require.NoError(t, err)
	require.Len(t, pushed, 1)
	assert.Equal(t, jobs.StatusCompleted, pushed[0].Status, pushed[0].Error)
}

// changingStore changes the job just before the mark that its message is sent
// again.
type changingStore struct {
	jobs.JobStore
	change func(id string)
}

func (s *changingStore) MarkResent(ctx context.Context, id string) (bool, error) {
	if change := s.change; change != nil {
		s.change = nil
		change(id)
	}
	return s.JobStore.MarkResent(ctx, id)
}

// Between the look at a push and the mark on its job, the first commit can
// delete the job, or a worker can claim it. The second commit then makes the
// push, or returns the one that runs.
func TestPushCommit_TheJobChangesUnderTheSecondCommit(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(srv *Server, id string) error
		status jobs.JobStatus
	}{
		"deleted": {func(srv *Server, id string) error { return srv.JobStore.DeleteJob(t.Context(), id) }, jobs.StatusQueued},
		"claimed": {func(srv *Server, id string) error {
			_, _, err := srv.JobStore.ClaimJob(t.Context(), id)
			return err
		}, jobs.StatusProcessing},
	} {
		t.Run(name, func(t *testing.T) {
			srv, token := newTestServer(t)
			p := preparePush(t, srv, token, createProject(t, srv, token), "Hello")
			first := p.send()
			srv.JobStore = &changingStore{JobStore: srv.JobStore, change: func(id string) {
				require.NoError(t, tc.change(srv, id))
			}}

			assert.Equal(t, first, p.send())

			job, err := srv.JobStore.GetJob(t.Context(), first)
			require.NoError(t, err)
			assert.Equal(t, tc.status, job.Status)
		})
	}
}

// The id of an upload comes from the client, so one that is the id of another
// project's push makes a push of its own and shows nothing of the other.
func TestPushCommit_AnUploadIDOfAnotherProjectIsNotItsPush(t *testing.T) {
	srv, token := newTestServer(t)
	other := preparePush(t, srv, token, createProject(t, srv, token), "Hello").send()
	drainPushQueue(t, srv)

	p := preparePush(t, srv, token, createProject(t, srv, token), "World")
	p.commit = bytes.Replace(p.commit, []byte(p.upload), []byte(other), 1)

	assert.NotEqual(t, other, p.send())
}

// A push without content still commits its decisions and its context, so init
// gives it an upload id as well.
func TestPushInit_AnUnchangedPushHasAnUploadID(t *testing.T) {
	srv, token := newTestServer(t)
	p := &preparedPush{t: t, srv: srv, token: token, pid: createProject(t, srv, token)}
	body, err := json.Marshal(map[string]any{"root_hash": venue.ComputeRootHash(nil), "content_model_epoch": venue.ContentModelEpoch})
	require.NoError(t, err)

	rec := p.do(http.MethodPost, "/push/init", body)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var init map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &init))
	assert.Equal(t, "unchanged", init["status"])
	assert.Equal(t, true, init["commit_once"])
	assert.Len(t, init["upload_id"], len(id.New()))
}
