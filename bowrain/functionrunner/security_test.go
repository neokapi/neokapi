package functionrunner

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func invokeRecorder(h http.Handler, token string, body io.Reader) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, InvokePath, body)
	req.RemoteAddr = "10.0.1.5:4000"
	req.Header.Set("Content-Type", ContentType)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestFailsClosedWithoutTokenOrHosts(t *testing.T) {
	t.Parallel()
	body, err := proto.Marshal(checkRequest("x", nil))
	require.NoError(t, err)
	hosts := URLPolicy{Hosts: []string{"bucket.example"}}

	for _, tc := range []struct {
		name   string
		opts   Options
		token  string
		want   int
		reason string
	}{
		{name: "no token", opts: Options{URLs: hosts}, token: "anything", want: http.StatusServiceUnavailable, reason: "no token"},
		{name: "no blob hosts", opts: Options{Token: "t"}, token: "t", want: http.StatusServiceUnavailable, reason: "no blob hosts"},
		{name: "configured", opts: Options{Token: "t", URLs: hosts}, token: "t", want: http.StatusOK},
		{name: "local needs neither", opts: Options{Local: true}, want: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := New(tc.opts)
			h := r.Handler()
			rec := invokeRecorder(h, tc.token, bytes.NewReader(body))
			assert.Equal(t, tc.want, rec.Code, rec.Body.String())
			if tc.reason != "" {
				assert.Contains(t, rec.Body.String(), tc.reason)
				assert.Contains(t, r.Refusal(), tc.reason)
			}
			// The health check answers whatever the configuration.
			req := httptest.NewRequest(http.MethodGet, HealthPath, nil)
			req.RemoteAddr = "10.0.1.5:4000"
			hrec := httptest.NewRecorder()
			h.ServeHTTP(hrec, req)
			assert.Equal(t, http.StatusOK, hrec.Code)
		})
	}
}

func TestBlobDialRefusesInternalAddresses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		addr string
		ok   bool
	}{
		{"127.0.0.1:443", false},
		{"[::1]:443", false},
		{"169.254.169.254:80", false}, // instance metadata
		{"169.254.170.2:80", false},   // ECS task metadata and credentials
		{"10.40.1.9:5432", false},
		{"172.16.0.1:443", false},
		{"192.168.1.1:443", false},
		{"100.64.0.1:443", false},
		{"[fd00::1]:443", false},
		{"[fe80::1]:443", false},
		{"0.0.0.0:443", false},
		{"[::ffff:127.0.0.1]:443", false},
		{"52.95.169.1:443", true},
		{"[2600:1f14::1]:443", true},
	} {
		err := URLPolicy{}.dialAllowed(tc.addr)
		if tc.ok {
			require.NoError(t, err, tc.addr)
		} else {
			require.Error(t, err, tc.addr)
		}
	}
	assert.NoError(t, URLPolicy{AllowAddrs: []netip.Prefix{netip.MustParsePrefix("10.40.0.0/16")}}.dialAllowed("10.40.1.9:443"),
		"an explicitly allowed prefix is reachable")
	assert.NoError(t, URLPolicy{local: true}.dialAllowed("127.0.0.1:80"))

	// End to end through the runner's client: a host name that resolves to
	// loopback is refused when the connection is dialled, whatever the URL
	// check said about the name.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "secret") }))
	defer srv.Close()
	port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
	for _, target := range []string{"http://localhost:" + port + "/", srv.URL + "/", "http://169.254.169.254/latest/meta-data/"} {
		resp, err := BlobHTTPClient(URLPolicy{Hosts: []string{"localhost"}}).Get(target)
		if resp != nil {
			_ = resp.Body.Close()
		}
		require.Error(t, err, target)
		assert.Contains(t, err.Error(), "refused address", target)
	}
	resp, err := BlobHTTPClient(URLPolicy{AllowAddrs: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}}).
		Get("http://localhost:" + port + "/")
	require.NoError(t, err)
	_ = resp.Body.Close()

	// The URL check refuses http and unlisted hosts before any dial.
	policy := URLPolicy{Hosts: []string{"localhost"}}
	require.ErrorContains(t, policy.check("http://localhost/x"), "not https")
	assert.ErrorContains(t, policy.check("https://169.254.169.254/x"), "not allowed")
}

// countingReader records how many bytes the handler read from a body.
type countingReader struct {
	n    atomic.Int64
	left int
}

func (c *countingReader) Read(p []byte) (int, error) {
	if c.left == 0 {
		return 0, io.EOF
	}
	n := min(len(p), c.left)
	c.left -= n
	c.n.Add(int64(n))
	return n, nil
}

func TestAdmissionComesBeforeTheBody(t *testing.T) {
	t.Parallel()
	const limit = 1 << 20
	r := New(Options{Local: true, Concurrency: 1, Queue: 1, MaxRequestBytes: limit})
	h := r.Handler()

	// Two requests hold both admission slots, each still sending its body.
	var held sync.WaitGroup
	release := make(chan struct{})
	started := make(chan struct{}, 2)
	for range 2 {
		pr, pw := io.Pipe()
		held.Go(func() {
			rec := invokeRecorder(h, "", pr)
			assert.Equal(t, http.StatusBadRequest, rec.Code, "an unfinished protobuf body")
		})
		go func() {
			_, _ = pw.Write([]byte{0x0a}) // the handler is now reading
			started <- struct{}{}
			<-release
			_ = pw.Close()
		}()
	}
	<-started
	<-started

	// Every further request is refused before a byte of its body is read,
	// so the runner holds no more than two bodies however many arrive.
	var refused sync.WaitGroup
	var read atomic.Int64
	for range 16 {
		refused.Go(func() {
			body := &countingReader{left: limit}
			rec := invokeRecorder(h, "", body)
			assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
			assert.Equal(t, "1", rec.Header().Get("Retry-After"))
			read.Add(body.n.Load())
		})
	}
	refused.Wait()
	assert.Zero(t, read.Load(), "no refused body was read")

	close(release)
	held.Wait()

	// With the slots free again, a request is admitted.
	body, err := proto.Marshal(checkRequest("x", nil))
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, invokeRecorder(h, "", bytes.NewReader(body)).Code)
}

// While the secret is rotated the runner accepts the new token and the old
// one; once the old one is cleared, only the new. A previous token alone
// configures nothing.
func TestAcceptsThePreviousTokenDuringRotation(t *testing.T) {
	t.Parallel()
	body, err := proto.Marshal(checkRequest("x", nil))
	require.NoError(t, err)
	hosts := URLPolicy{Hosts: []string{"bucket.example"}}

	for _, tc := range []struct {
		name  string
		opts  Options
		token string
		want  int
	}{
		{name: "new token", opts: Options{Token: "new", PreviousToken: "old", URLs: hosts}, token: "new", want: http.StatusOK},
		{name: "old token while rotating", opts: Options{Token: "new", PreviousToken: "old", URLs: hosts}, token: "old", want: http.StatusOK},
		{name: "another token while rotating", opts: Options{Token: "new", PreviousToken: "old", URLs: hosts}, token: "other", want: http.StatusUnauthorized},
		{name: "no token while rotating", opts: Options{Token: "new", PreviousToken: "old", URLs: hosts}, want: http.StatusUnauthorized},
		{name: "old token after rotation", opts: Options{Token: "new", URLs: hosts}, token: "old", want: http.StatusUnauthorized},
		{name: "previous token alone", opts: Options{PreviousToken: "old", URLs: hosts}, token: "old", want: http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := invokeRecorder(New(tc.opts).Handler(), tc.token, bytes.NewReader(body))
			assert.Equal(t, tc.want, rec.Code, rec.Body.String())
		})
	}
}
