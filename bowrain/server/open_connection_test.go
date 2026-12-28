package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/service"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// openEnv is a workspace whose connections are judged every few milliseconds,
// behind a real HTTP server.
type openEnv struct {
	*thingsEnv
	url string
	// refresh are the refresh tokens of the callers signIn signed in, and
	// token the id of the API token.
	refresh map[string]string
	token   string
}

// openCheckEvery is how often an openEnv judges its connections.
const openCheckEvery = 25 * time.Millisecond

func newOpenEnv(t *testing.T) *openEnv {
	t.Helper()
	return newOpenEnvJudging(t, openCheckEvery)
}

func newOpenEnvJudging(t *testing.T, every time.Duration) *openEnv {
	t.Helper()
	env := &openEnv{thingsEnv: newThingsEnv(t), refresh: map[string]string{}}
	env.srv.changeRelay = event.NewChangeRelay(env.srv.EventBus, &contentStoreWorkspaceResolver{store: env.srv.ContentStore})
	env.srv.convergence = newConvergenceOrchestrator(env.srv)
	env.srv.connectionCheckEvery = every
	httpSrv := httptest.NewServer(env.srv.GetEcho())
	env.url = httpSrv.URL
	t.Cleanup(func() {
		httpSrv.CloseClientConnections()
		httpSrv.Close()
	})
	return env
}

// signIn gives who the JWT of a sign-in, as the sign-in routes issue it.
func (e *openEnv) signIn(t *testing.T, who string) {
	t.Helper()
	user, err := e.srv.AuthStore.GetUser(t.Context(), e.userID(t, who))
	require.NoError(t, err)
	e.jwts[who], e.refresh[who], err = e.srv.startSession(t.Context(), user)
	require.NoError(t, err)
}

// apiToken adds the caller "token", an API token of the owner's.
func (e *openEnv) apiToken(t *testing.T) {
	t.Helper()
	token, raw, err := e.srv.Services.Auth.CreateAPIToken(t.Context(), service.APITokenSpec{
		UserID: e.userID(t, "owner"), WorkspaceID: e.wsID, Name: "ci", ScopesJSON: `["*"]`,
	})
	require.NoError(t, err)
	e.token, e.jwts["token"] = token.ID, raw
}

// How a connection ended: its client was told that it may no longer have it,
// or it only ended and the client may try again.
const (
	told  = "told"
	ended = "ended"
)

// opened is an open connection, as its client sees it.
type opened struct {
	name string
	over chan string
}

// end requires every connection to end the given way.
func end(t *testing.T, how string, conns ...opened) {
	t.Helper()
	for _, conn := range conns {
		select {
		case got := <-conn.over:
			assert.Equal(t, how, got, conn.name)
		case <-time.After(5 * time.Second):
			assert.Fail(t, "still open", conn.name)
		}
	}
}

// stay requires every connection to be open after many more checks.
func stay(t *testing.T, conns ...opened) {
	t.Helper()
	time.Sleep(10 * openCheckEvery)
	for _, conn := range conns {
		select {
		case got := <-conn.over:
			assert.Fail(t, "over", "%s: %s", conn.name, got)
		default:
		}
	}
}

// open opens one connection with the given Authorization header.
func (e *openEnv) open(t *testing.T, authorization, path string) opened {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	header := http.Header{"Authorization": {authorization}}
	conn := opened{name: path, over: make(chan string, 1)}

	if strings.Contains(path, "/collab/") || strings.HasSuffix(path, "/ws") {
		sock, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.url, "http")+path, &websocket.DialOptions{HTTPHeader: header})
		require.NoError(t, err, path)
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
		go func() {
			_, _, err := sock.Read(ctx)
			if websocket.CloseStatus(err) == closeAccessEnded {
				conn.over <- told
				return
			}
			conn.over <- ended
		}()
		return conn
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.url+path, nil)
	require.NoError(t, err)
	req.Header = header
	status := make(chan int, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			status <- 0
			return
		}
		defer func() { _ = resp.Body.Close() }()
		status <- resp.StatusCode
		body, _ := io.ReadAll(resp.Body)
		if strings.HasSuffix(string(body), "event: closed\n\n") {
			conn.over <- told
			return
		}
		conn.over <- ended
	}()
	require.Equal(t, http.StatusOK, <-status, path)
	return conn
}

// ofProject opens every connection that is about one project.
func (e *openEnv) ofProject(t *testing.T, who, project string) (out []opened) {
	t.Helper()
	paths := []string{"/events?project=" + project, "/" + project + "/collab/main?item=en.json&locale=fr"}
	if project == e.feeds {
		paths = append(paths, "/"+project+"/automations/runs/"+e.run+"/events", "/"+project+"/convergence/runs/"+e.convergence+"/events")
	}
	for _, path := range paths {
		out = append(out, e.open(t, "Bearer "+e.jwts[who], "/api/v1/"+e.ws+path))
	}
	return out
}

// ofWorkspace opens the connection that is about no project.
func (e *openEnv) ofWorkspace(t *testing.T, who string) opened {
	t.Helper()
	return e.open(t, "Bearer "+e.jwts[who], "/api/v1/"+e.ws+"/events")
}

// An open connection ends once its caller would no longer be let in, and its
// client is told, whatever took the access away.
func TestOpenConnections_EndWithTheAccess(t *testing.T) {
	for _, tc := range []struct {
		name string
		who  string
		take func(t *testing.T, e *openEnv)
		// kept says that the connection of the workspace stays open.
		kept bool
	}{
		{name: "a project is withheld", who: "member", take: func(t *testing.T, e *openEnv) { e.shutOut(t) }, kept: true},
		{name: "a member leaves", who: "member", take: func(t *testing.T, e *openEnv) {
			require.NoError(t, e.srv.AuthStore.RemoveMember(t.Context(), e.wsID, e.userID(t, "member"), platauth.WorkspaceRoles))
		}},
		{name: "a member signs out", who: "member", take: func(t *testing.T, e *openEnv) {
			rec := e.askServer(t, "member", http.MethodPost, "/api/v1/auth/logout")
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			e.signIn(t, "member") // a later sign-in is another one
		}},
		{name: "a token is deleted", who: "token", take: func(t *testing.T, e *openEnv) {
			require.NoError(t, e.srv.AuthStore.DeleteAPIToken(t.Context(), e.token))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newOpenEnv(t)
			env.signIn(t, "member")
			env.signIn(t, "owner")
			env.apiToken(t)
			project, workspace := env.ofProject(t, tc.who, env.feeds), env.ofWorkspace(t, tc.who)
			others := env.ofProject(t, "owner", env.feeds)
			stay(t, append(slices.Concat(project, others), workspace)...)

			tc.take(t, env)
			end(t, told, project...)
			if tc.kept {
				others = append(others, workspace)
			} else {
				end(t, told, workspace)
			}
			stay(t, others...)
		})
	}
}

// askServer sends a request to a path of the server.
func (e *openEnv) askServer(t *testing.T, who, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, nil)
	req.Header.Set("Authorization", "Bearer "+e.jwts[who])
	rec := httptest.NewRecorder()
	e.srv.GetEcho().ServeHTTP(rec, req)
	return rec
}

// Callers whose access is narrow keep what they may open, and a refreshed
// session is the same sign-in.
func TestOpenConnections_StayOpen(t *testing.T) {
	env := newOpenEnv(t)
	env.ofTheGuide(t)
	env.signIn(t, "member")
	var conns []opened
	for _, who := range []string{"guest", "token", "member"} {
		conns = append(conns, env.ofProject(t, who, env.pid)...)
		conns = append(conns, env.ofWorkspace(t, who))
	}

	sum := sha256.Sum256([]byte(env.refresh["member"]))
	_, sessionID, err := env.srv.AuthStore.RotateRefreshToken(t.Context(), hex.EncodeToString(sum[:]), "next", time.Now().Add(time.Hour))
	require.NoError(t, err)
	claims, err := platauth.ValidateToken(env.jwts["member"], env.srv.Config.JWTSecret)
	require.NoError(t, err)
	assert.Equal(t, claims.SessionID, sessionID)

	stay(t, conns...)
}

// unanswering is an auth store that does not answer while down is set.
type unanswering struct {
	auth.AuthStore
	down  atomic.Bool
	asked atomic.Int32
}

func (s *unanswering) GetMembership(ctx context.Context, workspaceID, userID string) (*platauth.Membership, error) {
	if s.down.Load() {
		s.asked.Add(1)
		return nil, errors.New("connection refused")
	}
	return s.AuthStore.GetMembership(ctx, workspaceID, userID)
}

// A database that does not answer takes nobody's access away: the connection
// stays, and ends only after several failures in a row, for the client to try
// again.
func TestOpenConnections_WaitForAnAnswer(t *testing.T) {
	env := newOpenEnv(t)
	store := &unanswering{AuthStore: env.srv.AuthStore}
	env.srv.AuthStore = store
	conn := env.open(t, "Bearer "+env.jwts["member"], "/api/v1/"+env.ws+"/"+env.feeds+"/collab/main?item=en.json&locale=fr")

	store.down.Store(true)
	require.Eventually(t, func() bool { return store.asked.Load() > 0 }, 5*time.Second, time.Millisecond)
	store.down.Store(false)
	stay(t, conn)

	store.asked.Store(0)
	store.down.Store(true)
	end(t, ended, conn)
	assert.Equal(t, int32(connectionCheckFailures), store.asked.Load())
}

// A JWT that belongs to no sign-in holds a connection until it expires.
func TestOpenConnections_EndWithAnExpiredJWT(t *testing.T) {
	env := newOpenEnv(t)
	who := caller{userID: env.userID(t, "member"), until: time.Now().Add(time.Hour)}
	held, release := env.srv.holdOpen(t.Context(), who, env.wsID, env.feeds, principal.Need{Permission: platauth.PermViewContent})
	defer release()
	who.until = time.Now().Add(-time.Second)
	over, releaseOver := env.srv.holdOpen(t.Context(), who, env.wsID, env.feeds, principal.Need{Permission: platauth.PermViewContent})
	defer releaseOver()
	select {
	case <-over.Done():
	case <-time.After(5 * time.Second):
	}
	require.ErrorIs(t, context.Cause(over), errSignInExpired)
	require.NoError(t, held.Err())
}

// A connection is judged as it opens, not only after the first interval.
func TestOpenConnections_JudgeTheSignInAtOnce(t *testing.T) {
	env := newOpenEnvJudging(t, time.Hour)
	env.signIn(t, "member")
	require.Equal(t, http.StatusOK, env.askServer(t, "member", http.MethodPost, "/api/v1/auth/logout").Code)
	end(t, told, append(env.ofProject(t, "member", env.feeds), env.ofWorkspace(t, "member"))...)
}

// A claim token holds the stream of its project's run until the project is
// claimed.
func TestOpenConnections_EndWithTheClaimToken(t *testing.T) {
	env := newOpenEnv(t)
	member := env.open(t, "Bearer "+env.jwts["member"], "/api/v1/projects/"+env.feeds+"/convergence/runs/"+env.convergence+"/events")
	for name, over := range map[string]func(projectID string){
		"the token is spent": func(projectID string) {
			require.NoError(t, env.srv.AuthStore.DeleteUnclaimed(t.Context(), projectID))
		},
		// The project is claimed from the moment it is in a workspace, before
		// the claim spends the token.
		"the project is in a workspace": func(projectID string) {
			setProjectWorkspace(t, env.srv.ContentStore, projectID, env.wsID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			pid, claim := anonymousProject(t, env.srv, "")
			run := &bstore.ConvergenceRun{ID: "run-" + pid, ProjectID: pid, Stream: "main", Trigger: "cli", State: "running"}
			require.NoError(t, env.srv.ConvergenceRunStore.CreateRun(t.Context(), run))
			conn := env.open(t, "ClaimToken "+claim, "/api/v1/projects/"+pid+"/convergence/runs/"+run.ID+"/events")
			stay(t, conn)
			over(pid)
			end(t, told, conn)
		})
	}
	stay(t, member)
}

// A connection stays open for hours, so a server that stops ends the open ones
// itself. The time it has to stop is then left for its background work.
func TestOpenConnections_EndWhenTheServerStops(t *testing.T) {
	env := newOpenEnvJudging(t, time.Hour)
	addr := freeAddr(t)
	served := make(chan error, 1)
	go func() { served <- env.srv.Start(addr) }()
	env.url = "http://" + addr
	require.Eventually(t, func() bool {
		var d net.Dialer
		conn, err := d.DialContext(t.Context(), "tcp", addr)
		if err != nil {
			return false
		}
		return conn.Close() == nil
	}, 10*time.Second, 25*time.Millisecond, "the server never listened")
	conns := append(env.ofProject(t, "owner", env.feeds), env.ofWorkspace(t, "owner"))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, env.srv.Shutdown(ctx))
	require.ErrorIs(t, <-served, http.ErrServerClosed)
	end(t, ended, conns...)
}
