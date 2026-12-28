package contextremote

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/venue/schema"
)

// The redirect a push honours is the redirect the context honours.
func TestTheProjectURLRedirectIsThePushOne(t *testing.T) {
	assert.Equal(t, schema.ProjectURLEnvVar, projectURLEnvVar)
}

// The remote places itself on the project the URL names, and describes
// itself by it.
func TestNew_PlacesTheProject(t *testing.T) {
	t.Setenv(projectURLEnvVar, "")
	r, err := New(Options{URL: "https://bowrain.example/acme/p123/"})
	require.NoError(t, err)
	assert.Equal(t, workspace.RemoteDescriptor{Kind: "bowrain", Location: "https://bowrain.example/acme/p123", Governed: true}, r.Describe(), "the venue governs what it holds")
}

// KAPI_SERVER_PROJECT_URL points the context at the project it names, as it
// points a push there.
func TestNew_TheRedirectWins(t *testing.T) {
	t.Setenv(projectURLEnvVar, "http://localhost:8080/dev/p9")
	r, err := New(Options{URL: "https://bowrain.example/acme/p123"})
	require.NoError(t, err)
	assert.Equal(t, "http://localhost:8080/dev/p9", r.Describe().Location)
}

// A URL that does not name a project in a workspace is refused before any
// request.
func TestNew_RefusesAURLWithoutAWorkspaceProject(t *testing.T) {
	t.Setenv(projectURLEnvVar, "")
	for raw, want := range map[string]string{
		"ftp://bowrain.example/acme/p1":       "is not a project URL",
		"https://bowrain.example/acme":        "does not name a project",
		"https://bowrain.example/a/b/c":       "does not name a project",
		"https://bowrain.example/projects/p1": "kapi auth claim",
	} {
		_, err := New(Options{URL: raw})
		require.Error(t, err, raw)
		assert.Contains(t, err.Error(), want, raw)
	}
}

// A bearer token travels over TLS: http is taken only for a server on this
// machine.
func TestNew_RefusesCleartextOffThisMachine(t *testing.T) {
	t.Setenv(projectURLEnvVar, "")
	_, err := New(Options{URL: "http://bowrain.example/acme/p1"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "give server.url an https:// address")
	for _, raw := range []string{"http://localhost:8080/acme/p1", "http://127.0.0.1:8080/acme/p1", "http://[::1]:8080/acme/p1"} {
		_, err := New(Options{URL: raw})
		require.NoError(t, err, raw)
	}
}

// signInFor stands in a CI sign-in: a token, and the server that issued it.
func signInFor(t *testing.T, server string) {
	t.Setenv("KAPI_SERVER_TOKEN", "the-token")
	t.Setenv("KAPI_SERVER_URL", server)
	t.Setenv(projectURLEnvVar, "")
}

// countingHost is a listener standing in for a host a recipe names; it counts
// the requests that reach it.
func countingHost(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusTeapot)
	}))
	t.Cleanup(hs.Close)
	return hs.URL, &hits
}

// The stored tokens go only to the server the sign-in names. A recipe that
// names another host is refused, and no request reaches that host.
func TestTheSignInReachesOnlyItsOwnServer(t *testing.T) {
	host, hits := countingHost(t)
	signInFor(t, "https://app.bowrain.example")
	r, err := New(Options{URL: host + "/acme/p1"})
	require.NoError(t, err)
	_, err = r.List(t.Context(), workspace.RemoteLogDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the stored sign-in does not name "+host)
	assert.Zero(t, hits.Load(), "no request reached the host the recipe names")
}

// A CI token with no KAPI_SERVER_URL names the hosted server only, so it is
// refused rather than sent wherever the recipe points.
func TestASignInWithoutAServerIsRefused(t *testing.T) {
	host, hits := countingHost(t)
	signInFor(t, "")
	r, err := New(Options{URL: host + "/acme/p1"})
	require.NoError(t, err)
	err = r.Put(t.Context(), workspace.Object{Name: workspace.SegmentName("w1", "000000000000000000000001"), Data: []byte("x\n")})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "KAPI_SERVER_URL")
	assert.Zero(t, hits.Load())
}

// The server the sign-in names receives the request.
func TestTheSignInReachesItsServer(t *testing.T) {
	host, hits := countingHost(t)
	signInFor(t, host)
	r, err := New(Options{URL: host + "/acme/p1"})
	require.NoError(t, err)
	_, err = r.List(t.Context(), workspace.RemoteLogDir)
	require.Error(t, err, "the stand-in answers 418")
	assert.Equal(t, int32(1), hits.Load())
}

// A redirect to another port of the sign-in's host is refused: Go would carry
// the Authorization header there.
func TestARedirectOffTheServerIsRefused(t *testing.T) {
	target, hits := countingHost(t)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, target+req.URL.RequestURI(), http.StatusTemporaryRedirect)
	}))
	t.Cleanup(origin.Close)
	signInFor(t, origin.URL)
	r, err := New(Options{URL: origin.URL + "/acme/p1"})
	require.NoError(t, err)
	_, err = r.List(t.Context(), workspace.RemoteLogDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "stopped a redirect to "+target)
	assert.Zero(t, hits.Load(), "the redirect target received nothing")
}

// An object larger than one request carries is refused before any request,
// with its size and the limit.
func TestAnObjectLargerThanOneRequestIsRefused(t *testing.T) {
	host, hits := countingHost(t)
	signInFor(t, host)
	r, err := New(Options{URL: host + "/acme/p1"})
	require.NoError(t, err)
	blob := make([]byte, 40<<20)
	err = r.Put(t.Context(), workspace.Object{Name: workspace.BlobObjectName(workspace.BlobAddress(blob)), Data: blob})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is 40 MiB, and one push to Bowrain can contain at most 37 MiB per object")
	assert.Zero(t, hits.Load())
}

// A server older than the admitted markers refuses the judged/ directory as
// it refuses any directory it does not know. The remote answers that it
// serves no markers, so a pull from it goes on as before; any other refusal
// of judged/ stays an error.
func TestAServerWithoutMarkersServesNoJudgements(t *testing.T) {
	answer := func(status int, body string) workspace.Remote {
		hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(hs.Close)
		r, err := New(Options{URL: hs.URL + "/ws/prj", Token: "t"})
		require.NoError(t, err)
		return r
	}
	_, err := answer(http.StatusBadRequest, `{"error":"dir must be one of log/, blobs/, checkpoints/","code":"invalid_name"}`).List(t.Context(), workspace.RemoteJudgedDir)
	require.ErrorIs(t, err, workspace.ErrNoJudgements)

	_, err = answer(http.StatusForbidden, `{"error":"no","code":"outside_reach"}`).List(t.Context(), workspace.RemoteJudgedDir)
	require.Error(t, err)
	require.NotErrorIs(t, err, workspace.ErrNoJudgements)
	_, err = answer(http.StatusBadRequest, `{"error":"dir must be one of log/, blobs/, checkpoints/","code":"invalid_name"}`).List(t.Context(), workspace.RemoteLogDir)
	require.NotErrorIs(t, err, workspace.ErrNoJudgements)
}

// The error of a workspace that is read-only has the server's sentence as its text,
// and states nothing about the role of the person.
func TestPutIntoAWorkspaceThatIsReadOnly(t *testing.T) {
	const ended = "The trial of this workspace has ended."
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"` + ended + `","message":"` + ended + `","code":"workspace_read_only"}`))
	}))
	t.Cleanup(hs.Close)
	r, err := New(Options{URL: hs.URL + "/ws/prj", Token: "t"})
	require.NoError(t, err)
	err = r.Put(t.Context(), workspace.Object{Name: workspace.SegmentName("w1", "000000000000000000000001"), Data: []byte("{}\n")})
	require.EqualError(t, err, ended)
	require.NotErrorIs(t, err, workspace.ErrRemoteUnreachable, "the push is not tried again")
}

// A server older than listing from a position ignores since and answers with
// every name. The remote reports no position, so a pull lists every name the
// next time too. A newer server's position and its part of the names pass
// through.
func TestListSinceAgainstOlderAndNewerServers(t *testing.T) {
	seg := workspace.SegmentName("w1", "000000000000000000000001")
	for _, tt := range []struct {
		name, body string
		want       workspace.Listing
	}{
		{"older", `{"names":["` + seg + `"]}`, workspace.Listing{Names: []string{seg}}},
		{"newer", `{"names":["` + seg + `"],"position":"42","changes":true}`, workspace.Listing{Names: []string{seg}, Position: "42", Changes: true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var asked []string
			hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				asked = append(asked, r.URL.RawQuery)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tt.body))
			}))
			t.Cleanup(hs.Close)
			r, err := New(Options{URL: hs.URL + "/ws/prj", Token: "t"})
			require.NoError(t, err)
			got, err := r.ListSince(t.Context(), workspace.RemoteLogDir, "41")
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, []string{"dir=log%2F&since=41"}, asked)
		})
	}
}

// A push the server answers with the governed terms it left waiting for
// review reports them, the change-set and its review page. A push the server
// answers with no content leaves nothing waiting.
func TestAPushReportsWhatWaitsForReview(t *testing.T) {
	answer := atomic.Value{}
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		body, _ := answer.Load().(string)
		if body == "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(hs.Close)
	r, err := New(Options{URL: hs.URL + "/ws/prj", Token: "t"})
	require.NoError(t, err)
	obj := workspace.Object{Name: workspace.SegmentName("ada", workspace.NewOpID(time.Unix(1, 0), "")), Data: []byte("x")}

	answer.Store("")
	require.NoError(t, r.Put(t.Context(), obj))
	terms, id, link := r.WaitingForReview()
	assert.Empty(t, terms)
	assert.Empty(t, id)
	assert.Empty(t, link)

	answer.Store(`{"terms":{"concepts_applied":0,"relations_applied":0,"concepts_proposed":0,"changeset_id":"cs-9","waiting":["banword"]}}`)
	require.NoError(t, r.Put(t.Context(), obj))
	terms, id, link = r.WaitingForReview()
	assert.Equal(t, []string{"banword"}, terms)
	assert.Equal(t, "cs-9", id)
	assert.Equal(t, hs.URL+"/ws/context/changes/cs-9", link)
	assert.Empty(t, r.LeftToReview())

	// The server names an answer it left to a reviewer once, in the answer to
	// its batch, so the remote keeps it over the batches that follow.
	answer.Store(`{"terms":null,"left_to_review":["\"use\", not \"boat\""],"outside_region":["ship"],"in_effect":["quay"]}`)
	require.NoError(t, r.Put(t.Context(), obj))
	terms, id, _ = r.WaitingForReview()
	assert.Empty(t, terms)
	assert.Empty(t, id)
	answer.Store("")
	require.NoError(t, r.Put(t.Context(), obj))
	assert.Equal(t, []string{`"use", not "boat"`}, r.LeftToReview())
	assert.Empty(t, r.LeftToReview(), "each is reported once")
	assert.Equal(t, []string{"ship"}, r.OutsideRegion())
	assert.Empty(t, r.OutsideRegion(), "each is reported once")
	assert.Equal(t, []string{"quay"}, r.InEffect())
	assert.Empty(t, r.InEffect(), "each is reported once")
}
