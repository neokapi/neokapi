package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// quickRepeats repeats with pauses a test can wait for, and counts the lines a
// person reads.
func quickRepeats(t *testing.T, limit time.Duration) (context.Context, *atomic.Int32) {
	t.Helper()
	var lines atomic.Int32
	return WithRepeats(t.Context(), Repeats{
		Tell:  func(line string) { assert.Equal(t, NoResponseLine, line); lines.Add(1) },
		First: time.Millisecond, Longest: 4 * time.Millisecond, Limit: limit,
	}), &lines
}

// failing is a server that fails the first fails requests and then responds.
type failing struct {
	*httptest.Server
	requests atomic.Int32
	bodies   chan string
}

func failTwice(t *testing.T, fail http.HandlerFunc, respond string) *failing {
	t.Helper()
	f := &failing{bodies: make(chan string, 64)}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.bodies <- string(body)
		if f.requests.Add(1) <= 2 {
			fail(w, r)
			return
		}
		_, _ = io.WriteString(w, respond)
	}))
	t.Cleanup(f.Close)
	return f
}

func gateway(status int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, "<html><body>"+http.StatusText(status)+"</body></html>")
	}
}

// hangUp closes the connection without a response.
func hangUp(w http.ResponseWriter, _ *http.Request) {
	conn, _, _ := w.(http.Hijacker).Hijack()
	_ = conn.Close()
}

// hangUpWithin closes the connection in the middle of the response.
func hangUpWithin(w http.ResponseWriter, _ *http.Request) {
	conn, buf, _ := w.(http.Hijacker).Hijack()
	_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 500\r\n\r\n{\"id\":")
	_ = buf.Flush()
	_ = conn.Close()
}

func TestRepeats_AReadSurvivesAServerThatFailsTwice(t *testing.T) {
	for name, fail := range map[string]http.HandlerFunc{
		"502":                            gateway(http.StatusBadGateway),
		"503":                            gateway(http.StatusServiceUnavailable),
		"504":                            gateway(http.StatusGatewayTimeout),
		"no response":                    hangUp,
		"a break within the response":    hangUpWithin,
		"a 503 that says when to repeat": retryAfter("0"),
	} {
		t.Run(name, func(t *testing.T) {
			srv := failTwice(t, fail, `{"id":"run1","state":"running"}`)
			ctx, lines := quickRepeats(t, 10*time.Second)

			run, err := NewProjectBearerClient(srv.URL, "p", "tok").GetConvergenceRun(ctx, "run1")

			require.NoError(t, err)
			assert.Equal(t, "running", run.State)
			assert.EqualValues(t, 3, srv.requests.Load())
			assert.EqualValues(t, 1, lines.Load(), "a person reads one line, however often a request is repeated")
		})
	}
}

func retryAfter(seconds string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", seconds)
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"error":"stream_lookup_failed","message":"Try again."}`)
	}
}

func TestRepeats_AWriteWithTheSameEffectIsSentWhole(t *testing.T) {
	srv := failTwice(t, gateway(http.StatusGatewayTimeout), `{"status":"unchanged"}`)
	ctx, _ := quickRepeats(t, 10*time.Second)

	resp, err := NewProjectBearerClient(srv.URL, "p", "tok").Push(ctx,
		map[string][]*model.Block{"a.md": nil}, nil, nil, nil)

	require.NoError(t, err)
	assert.Equal(t, PushUnchanged, resp.PushID)
	first := <-srv.bodies
	assert.Contains(t, first, "a.md")
	assert.Equal(t, first, <-srv.bodies)
	assert.Equal(t, first, <-srv.bodies, "each repeat contains the whole body")
}

// A commit is repeated only when init states that the server makes one push of
// an upload. An older server makes one push for each commit.
func TestRepeats_ACommitDependsOnTheServer(t *testing.T) {
	block := &model.Block{ID: "b1", Translatable: true}
	block.SetSourceText("Hello")
	decisions := []venue.UnitDecision{{ItemName: "a.md", Unit: "u1"}}
	for name, tc := range map[string]struct {
		init    PushInitResponse
		content map[string][]*model.Block
		commits int
	}{
		"one push of an upload":            {PushInitResponse{UploadID: "up1", Status: "diff_computed", CommitOnce: true}, map[string][]*model.Block{"a.md": {block}}, 3},
		"one push of an unchanged content": {PushInitResponse{UploadID: "up1", Status: "unchanged", CommitOnce: true}, nil, 3},
		"an older server":                  {PushInitResponse{UploadID: "up1", Status: "diff_computed"}, map[string][]*model.Block{"a.md": {block}}, 1},
		"an older server, unchanged":       {PushInitResponse{Status: "unchanged"}, nil, 1},
	} {
		t.Run(name, func(t *testing.T) {
			var commits []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/push/init"):
					_ = json.NewEncoder(w).Encode(tc.init)
				case strings.HasSuffix(r.URL.Path, "/push/commit"):
					body, _ := io.ReadAll(r.Body)
					commits = append(commits, string(body))
					if len(commits) <= 2 {
						gateway(http.StatusGatewayTimeout)(w, r)
						return
					}
					_ = json.NewEncoder(w).Encode(SyncPushResponse{PushID: tc.init.UploadID})
				}
			}))
			defer srv.Close()
			ctx, _ := quickRepeats(t, 10*time.Second)

			resp, err := NewProjectBearerClient(srv.URL, "p", "tok").Push(ctx, tc.content, nil, nil, decisions)

			require.Len(t, commits, tc.commits)
			if tc.commits == 1 {
				var status *StatusError
				require.ErrorAs(t, err, &status)
				assert.Equal(t, http.StatusGatewayTimeout, status.StatusCode)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "up1", resp.PushID)
			assert.Contains(t, commits[0], `"upload_id":"up1"`)
			assert.Equal(t, commits[0], commits[2])
		})
	}
}

func TestRepeats_AnAssetUploadIsSentWhole(t *testing.T) {
	srv := failTwice(t, hangUp, "")
	ctx, _ := quickRepeats(t, 10*time.Second)

	require.NoError(t, UploadBlob(ctx, srv.URL, map[string]string{"X-Signed": "1"}, []byte("picture"), "image/png"))

	for range 3 {
		assert.Equal(t, "picture", <-srv.bodies)
	}
}

func TestRepeats_OtherWritesAreSentOnce(t *testing.T) {
	srv := failTwice(t, gateway(http.StatusGatewayTimeout), `{}`)
	ctx, lines := quickRepeats(t, 10*time.Second)

	_, err := NewProjectBearerClient(srv.URL, "p", "tok").TagRelease(ctx, "v1")

	var status *StatusError
	require.ErrorAs(t, err, &status)
	assert.Equal(t, http.StatusGatewayTimeout, status.StatusCode)
	assert.EqualValues(t, 1, srv.requests.Load())
	assert.Zero(t, lines.Load())
}

// The server never got a request for which no connection was made, so any
// request is repeated then.
func TestRepeats_AnyRequestIsRepeatedWhenNothingWasSent(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := listener.Addr().String()
	require.NoError(t, listener.Close())

	var requests atomic.Int32
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, `{"name":"v1","snapshot":true}`)
	})}
	t.Cleanup(func() { _ = srv.Close() })
	started := make(chan error, 1)
	ctx := WithRepeats(t.Context(), Repeats{First: 10 * time.Millisecond, Tell: func(string) {
		l, err := net.Listen("tcp", address)
		started <- err
		if err == nil {
			go func() { _ = srv.Serve(l) }()
		}
	}})

	tag, err := NewProjectBearerClient("http://"+address, "p", "tok").TagRelease(ctx, "v1")

	require.NoError(t, <-started)
	require.NoError(t, err)
	assert.Equal(t, "v1", tag.Name)
	assert.EqualValues(t, 1, requests.Load())
}

func TestRepeats_ARefusalIsNotRepeated(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"404":                      {http.StatusNotFound, `{"error":"not_found"}`},
		"409":                      {http.StatusConflict, `{"error":"conflict"}`},
		"429":                      {http.StatusTooManyRequests, `{"error":"rate_limited"}`},
		"500":                      {http.StatusInternalServerError, `{"error":"internal"}`},
		"503 of the server itself": {http.StatusServiceUnavailable, `{"error":"content store not configured"}`},
	} {
		t.Run(name, func(t *testing.T) {
			srv := failTwice(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}, `{}`)
			ctx, lines := quickRepeats(t, 10*time.Second)

			_, err := NewProjectBearerClient(srv.URL, "p", "tok").GetConvergenceRun(ctx, "run1")

			var status *StatusError
			require.ErrorAs(t, err, &status)
			assert.Equal(t, tc.status, status.StatusCode)
			assert.Equal(t, tc.body, status.Body, "the caller reads the response as it came")
			assert.EqualValues(t, 1, srv.requests.Load())
			assert.Zero(t, lines.Load())
		})
	}
}

func TestRepeats_WithoutThemARequestIsSentOnce(t *testing.T) {
	srv := failTwice(t, gateway(http.StatusBadGateway), `{}`)
	_, err := NewProjectBearerClient(srv.URL, "p", "tok").GetConvergenceRun(t.Context(), "run1")
	require.Error(t, err)
	assert.EqualValues(t, 1, srv.requests.Load())
}

// The limit covers the absence of the server, not each request, so a command
// that sends many requests does not wait for each.
func TestRepeats_TheLimitCoversEveryRequestOfTheCommand(t *testing.T) {
	const limit = 60 * time.Millisecond
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		gateway(http.StatusBadGateway)(w, r)
	}))
	defer srv.Close()
	ctx, lines := quickRepeats(t, limit)
	c := NewProjectBearerClient(srv.URL, "p", "tok")

	_, err := c.GetConvergenceRun(ctx, "run1")
	var status *StatusError
	require.ErrorAs(t, err, &status, "the last response is the result")
	assert.Equal(t, http.StatusBadGateway, status.StatusCode)
	assert.Greater(t, requests.Load(), int32(2))
	time.Sleep(limit)

	before := requests.Load()
	_, err = c.GetConvergenceRun(ctx, "run1")
	require.Error(t, err)
	assert.Equal(t, before+1, requests.Load())
	assert.EqualValues(t, 1, lines.Load())
}

func TestRepeats_ACancelledCommandStopsAtOnce(t *testing.T) {
	srv := failTwice(t, gateway(http.StatusBadGateway), `{}`)
	ctx, cancel := context.WithCancel(t.Context())
	ctx = WithRepeats(ctx, Repeats{First: time.Hour, Limit: 2 * time.Hour, Tell: func(string) { cancel() }})

	_, err := NewProjectBearerClient(srv.URL, "p", "tok").GetConvergenceRun(ctx, "run1")

	require.ErrorIs(t, err, context.Canceled)
	assert.EqualValues(t, 1, srv.requests.Load())
}

// A caller that gives a request a short time gets the response it has.
func TestRepeats_ADeadlineBeforeTheNextTryEndsThem(t *testing.T) {
	srv := failTwice(t, gateway(http.StatusBadGateway), `{}`)
	ctx, cancel := context.WithTimeout(WithRepeats(t.Context(), Repeats{First: time.Hour, Limit: 2 * time.Hour}), time.Minute)
	defer cancel()

	_, err := NewProjectBearerClient(srv.URL, "p", "tok").GetConvergenceRun(ctx, "run1")

	var status *StatusError
	require.ErrorAs(t, err, &status)
	assert.Equal(t, http.StatusBadGateway, status.StatusCode)
}

func TestRepeats_ALongResponseIsComplete(t *testing.T) {
	long := strings.Repeat("x", maxReceived+1000)
	srv := failTwice(t, gateway(http.StatusBadGateway), long)
	ctx, _ := quickRepeats(t, 10*time.Second)

	data, err := NewProjectBearerClient(srv.URL, "p", "tok").DownloadBlob(ctx, "/blob")

	require.NoError(t, err)
	assert.Len(t, data, len(long))
}

func TestBroken(t *testing.T) {
	dns := &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", IsNotFound: true}}
	assert.False(t, broken(dns), "a machine that is offline does not wait")
	assert.False(t, broken(context.DeadlineExceeded))
	assert.False(t, broken(&net.OpError{Op: "remote error", Err: errors.New("tls: bad certificate")}))
	assert.True(t, broken(&net.OpError{Op: "dial", Err: errors.New("connection refused")}))
	assert.True(t, broken(&net.OpError{Op: "read", Err: errors.New("connection reset by peer")}))
	assert.True(t, broken(io.ErrUnexpectedEOF))
	assert.True(t, broken(&url.Error{Op: "Post", Err: errors.New("http: server closed idle connection")}))
	assert.False(t, broken(&url.Error{Op: "Post", Err: errors.New("stopped after 10 redirects")}))
}

// A gateway breaks off a response over HTTP/2 with a reset of the stream.
func TestRepeats_AResetHTTP2StreamIsABrokenConnection(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) <= 2 {
			_, _ = io.WriteString(w, `{"id":`)
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}
		_, _ = io.WriteString(w, `{"id":"run1","state":"running"}`)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	c := NewProjectBearerClient(srv.URL, "p", "tok")
	c.httpClient = srv.Client()
	ctx, _ := quickRepeats(t, 10*time.Second)

	run, err := c.GetConvergenceRun(ctx, "run1")

	require.NoError(t, err)
	assert.Equal(t, "running", run.State)
	assert.EqualValues(t, 3, requests.Load())
}
