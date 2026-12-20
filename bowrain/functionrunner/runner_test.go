package functionrunner

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	runnerv1 "github.com/neokapi/neokapi/bowrain/proto/functionrunner/v1"
	contentv1 "github.com/neokapi/neokapi/core/proto/content/v1"
)

// The modules are built once per test binary with the toolchain running the
// tests, as core/function's tests build them: mainline Go, GOOS=wasip1, as
// reactors. The paths are relative to this package in the repository.
var (
	buildOnce sync.Once
	buildDir  string
	buildErr  error
)

const (
	namesModule   = "names"
	hostileModule = "hostile"
)

func moduleBytes(t *testing.T, name string) []byte {
	t.Helper()
	buildOnce.Do(func() {
		buildDir, buildErr = os.MkdirTemp("", "function-runner-modules-")
		if buildErr != nil {
			return
		}
		for name, pkg := range map[string]string{
			namesModule:   "../../examples/functions/names",
			hostileModule: "../../core/function/testdata/hostile",
		} {
			cmd := exec.Command("go", "build", "-trimpath", "-buildmode=c-shared",
				"-o", filepath.Join(buildDir, name+".wasm"), pkg)
			cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")
			if out, err := cmd.CombinedOutput(); err != nil {
				buildErr = fmt.Errorf("build %s: %w\n%s", pkg, err, out)
				return
			}
		}
	})
	require.NoError(t, buildErr)
	wasm, err := os.ReadFile(filepath.Join(buildDir, name+".wasm"))
	require.NoError(t, err)
	return wasm
}

// tinyModule is the smallest module the host accepts: it exports the
// function export, imports nothing, and returns without a response. It
// compiles in microseconds, for tests about the cache and the request rather
// than about what a function does.
//
//	(module (func (export "kapi_function_v1_invoke") (result i32) i32.const 0))
var tinyModule = append([]byte{
	0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00, // magic, version
	0x01, 0x05, 0x01, 0x60, 0x00, 0x01, 0x7f, // type: () -> i32
	0x03, 0x02, 0x01, 0x00, // function 0 has type 0
	0x07, 0x1b, 0x01, 0x17, // export section, one export, 23-byte name
}, append([]byte("kapi_function_v1_invoke"),
	0x00, 0x00, // function 0
	0x0a, 0x06, 0x01, 0x04, 0x00, 0x41, 0x00, 0x0b, // code: i32.const 0
)...)

// A compile of a Go module takes seconds, and about a minute under the race
// detector, so the tests that need no options of their own share one runner
// and its module cache.
var (
	sharedOnce   sync.Once
	sharedRunner *Runner
	sharedServer *httptest.Server
)

func shared(t *testing.T) *Client {
	t.Helper()
	sharedOnce.Do(func() {
		sharedRunner = New(Options{Local: true, Queue: 8})
		sharedServer = httptest.NewServer(sharedRunner.Handler())
	})
	return testClient(sharedServer.URL, "")
}

// testClient has no timeout of its own: a test's deadline bounds it, so a
// slow compile under the race detector is not a failure.
func testClient(url, token string) *Client { return NewClient(url, token, &http.Client{}) }

func TestMain(m *testing.M) {
	code := m.Run()
	if sharedServer != nil {
		sharedServer.Close()
		sharedRunner.Close(context.Background())
	}
	if buildDir != "" {
		_ = os.RemoveAll(buildDir)
	}
	os.Exit(code)
}

func text(s string) *contentv1.RunMessage {
	return &contentv1.RunMessage{Kind: &contentv1.RunMessage_Text{Text: &contentv1.TextRunMessage{Text: s}}}
}

func block(id, s string) *contentv1.ContentBlock {
	return &contentv1.ContentBlock{Id: id, Name: s, Source: []*contentv1.SegmentMessage{{Runs: []*contentv1.RunMessage{text(s)}}}}
}

// startRunner serves a runner on a loopback httptest server.
func startRunner(t *testing.T, opts Options) (*Runner, *Client) {
	t.Helper()
	r := New(opts)
	srv := httptest.NewServer(r.Handler())
	t.Cleanup(func() {
		srv.Close()
		r.Close(context.Background())
	})
	return r, testClient(srv.URL, opts.Token)
}

func checkRequest(function string, config map[string]string, blocks ...*contentv1.ContentBlock) *runnerv1.InvokeRequest {
	return &runnerv1.InvokeRequest{
		Function: function,
		Config:   config,
		Kind:     &runnerv1.InvokeRequest_Check{Check: &runnerv1.CheckRequest{SourceLocale: "en", Blocks: blocks}},
	}
}

func TestInvokeNamesExample(t *testing.T) {
	t.Parallel()
	wasm := moduleBytes(t, namesModule)
	_, client := startRunner(t, Options{Local: true})
	req := checkRequest("names", map[string]string{"names": "neokapi"},
		block("b1", "Install NeoKapi first."),
		block("b2", "Nothing to see."),
		block("b3", "Neokapi and neokapi."),
	)

	resp, err := client.InvokeModule(t.Context(), req, wasm)
	require.NoError(t, err)
	require.Equal(t, runnerv1.Status_STATUS_OK, resp.GetStatus(), resp.GetError())
	assert.False(t, resp.GetStats().GetModuleCached(), "the first call compiles")
	require.Len(t, resp.GetFindings(), 2)
	assert.Equal(t, "b1", resp.GetFindings()[0].GetBlockId())
	assert.Equal(t, "NeoKapi", resp.GetFindings()[0].GetOriginalText())
	assert.Equal(t, "b3", resp.GetFindings()[1].GetBlockId())
	assert.Equal(t, "Neokapi", resp.GetFindings()[1].GetOriginalText())
	assert.Contains(t, resp.GetLog(), "checked 3 blocks for 1 names")

	again, err := client.InvokeModule(t.Context(), req, wasm)
	require.NoError(t, err)
	require.Equal(t, runnerv1.Status_STATUS_OK, again.GetStatus(), again.GetError())
	assert.True(t, again.GetStats().GetModuleCached(), "the second call sends only the digest")
	assert.Len(t, again.GetFindings(), 2)
}

func TestModuleNotCachedAndDigests(t *testing.T) {
	t.Parallel()
	wasm := tinyModule
	_, client := startRunner(t, Options{Local: true})
	req := checkRequest("names", nil, block("b1", "x"))
	req.ProtocolVersion = runnerv1.ProtocolVersion_PROTOCOL_VERSION_1

	req.Module = &runnerv1.Module{Digest: Digest(wasm)}
	resp, err := client.Invoke(t.Context(), req)
	require.NoError(t, err)
	assert.Equal(t, runnerv1.Status_STATUS_MODULE_NOT_CACHED, resp.GetStatus())

	req.Module = &runnerv1.Module{Digest: Digest([]byte("other")), Wasm: wasm}
	resp, err = client.Invoke(t.Context(), req)
	require.NoError(t, err)
	assert.Equal(t, runnerv1.Status_STATUS_BAD_REQUEST, resp.GetStatus())
	assert.Contains(t, resp.GetError(), "hash to")

	req.Module = &runnerv1.Module{Digest: "md5:abc", Wasm: wasm}
	resp, err = client.Invoke(t.Context(), req)
	require.NoError(t, err)
	assert.Equal(t, runnerv1.Status_STATUS_BAD_REQUEST, resp.GetStatus())

	req.Module = &runnerv1.Module{Digest: Digest([]byte("not wasm")), Wasm: []byte("not wasm")}
	resp, err = client.Invoke(t.Context(), req)
	require.NoError(t, err)
	assert.Equal(t, runnerv1.Status_STATUS_ABI, resp.GetStatus())

	req.ProtocolVersion = 0
	req.Module = &runnerv1.Module{Digest: Digest(wasm), Wasm: wasm}
	resp, err = client.Invoke(t.Context(), req)
	require.NoError(t, err)
	assert.Equal(t, runnerv1.Status_STATUS_BAD_REQUEST, resp.GetStatus())
	assert.Contains(t, resp.GetError(), "protocol version")
}

func TestStatuses(t *testing.T) {
	t.Parallel()
	wasm := moduleBytes(t, hostileModule)
	client := shared(t)
	for _, tc := range []struct {
		mode   string
		limits *runnerv1.Limits
		want   runnerv1.Status
	}{
		{mode: "echo", want: runnerv1.Status_STATUS_OK},
		{mode: "error", want: runnerv1.Status_STATUS_FUNCTION_ERROR},
		{mode: "panic", want: runnerv1.Status_STATUS_FUNCTION_ERROR},
		{mode: "exit", want: runnerv1.Status_STATUS_TRAP},
		{mode: "loop", limits: &runnerv1.Limits{TimeoutMs: 200}, want: runnerv1.Status_STATUS_TIMEOUT},
		{mode: "stray", want: runnerv1.Status_STATUS_ABI},
		{mode: "blobmany", limits: &runnerv1.Limits{TimeoutMs: 20_000}, want: runnerv1.Status_STATUS_LIMIT},
		{mode: "echo", limits: &runnerv1.Limits{MaxFindings: 1}, want: runnerv1.Status_STATUS_LIMIT},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			req := checkRequest("hostile", map[string]string{"mode": tc.mode}, block("b1", "one"), block("b2", "two"))
			req.Limits = tc.limits
			resp, err := client.InvokeModule(t.Context(), req, wasm)
			require.NoError(t, err)
			assert.Equal(t, tc.want, resp.GetStatus(), "error: %s\nlog: %s", resp.GetError(), resp.GetLog())
			if tc.want == runnerv1.Status_STATUS_TIMEOUT && (runtime.GOOS == "linux" || runtime.GOOS == "darwin") {
				// A timeout names the CPU time the run got beside its wall-clock
				// time, and the stats carry both.
				assert.Contains(t, resp.GetError(), "on a CPU")
				require.NotNil(t, resp.GetStats().CpuMs)
				assert.LessOrEqual(t, resp.GetStats().GetCpuMs(), resp.GetStats().GetRunMs())
			}
		})
	}
}

func TestLimitsAreLoweredNeverRaised(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	got := r.limitsFor(&runnerv1.Limits{MemoryPages: 1 << 20, TimeoutMs: 600_000, MaxFindings: 5})
	assert.EqualValues(t, 1024, got.MemoryPages)
	assert.Equal(t, 30*time.Second, got.Timeout)
	assert.Equal(t, 5, got.Session.MaxFindings)
	def := r.limitsFor(nil)
	assert.Equal(t, 5*time.Second, def.Timeout, "no timeout asked takes core/function's default")
	assert.Equal(t, 10_000, def.Session.MaxFindings)
}

// fakeS3 stands in for the exchange bucket behind presigned URLs: an object
// is reachable only with its own signature, GET honours Range, PUT stores.
type fakeS3 struct {
	mu      sync.Mutex
	objects map[string][]byte
	types   map[string]string
	ranges  int
	gets    int // GETs of a whole object
	srv     *httptest.Server
}

func newFakeS3(t *testing.T) *fakeS3 {
	f := &fakeS3{objects: map[string][]byte{}, types: map[string]string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func sig(method, key string) string { return Digest([]byte(method + " " + key))[7:23] }

func (f *fakeS3) presign(method, key string) string {
	return f.srv.URL + "/bucket/" + key + "?X-Amz-Signature=" + sig(method, key)
}

func (f *fakeS3) serve(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimPrefix(r.URL.Path, "/bucket/")
	if r.URL.Query().Get("X-Amz-Signature") != sig(r.Method, key) {
		http.Error(w, "SignatureDoesNotMatch", http.StatusForbidden)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.Method {
	case http.MethodGet:
		data, ok := f.objects[key]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if rg := r.Header.Get("Range"); rg != "" {
			f.ranges++
			var start, end int
			_, err := fmt.Sscanf(rg, "bytes=%d-%d", &start, &end)
			if err != nil || start > end || end >= len(data) {
				http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(data[start : end+1])
			return
		}
		f.gets++
		_, _ = w.Write(data)
	case http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		f.objects[key] = body
		f.types[key] = r.Header.Get("Content-Type")
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

func TestBlobsThroughPresignedURLs(t *testing.T) {
	t.Parallel()
	wasm := moduleBytes(t, hostileModule)
	s3 := newFakeS3(t)
	data := []byte(strings.Repeat("abcdefgh", 40<<10)) // 320 KiB: several range reads
	s3.objects["in.txt"] = data
	client := shared(t)

	req := checkRequest("blobcopy", map[string]string{"mode": "blobcopy"})
	req.Inputs = map[string]*runnerv1.InputBlob{
		"in": {GetUrl: s3.presign(http.MethodGet, "in.txt"), MediaType: "text/plain", Size: int64(len(data))},
	}
	req.Outputs = []*runnerv1.OutputSlot{{Id: "out-1.txt", PutUrl: s3.presign(http.MethodPut, "out-1.txt")}}

	resp, err := client.InvokeModule(t.Context(), req, wasm)
	require.NoError(t, err)
	require.Equal(t, runnerv1.Status_STATUS_OK, resp.GetStatus(), "error: %s\nlog: %s", resp.GetError(), resp.GetLog())
	out := resp.GetOutputs()["out"]
	require.NotNil(t, out)
	assert.Equal(t, "out-1.txt", out.GetSlotId())
	assert.EqualValues(t, len(data), out.GetSize())
	s3.mu.Lock()
	defer s3.mu.Unlock()
	assert.Equal(t, bytes.ToUpper(data), s3.objects["out-1.txt"])
	assert.Equal(t, "text/plain", s3.types["out-1.txt"])
	assert.Greater(t, s3.ranges, 1, "the input is read in ranges, not whole")
}

func TestBlobFailures(t *testing.T) {
	t.Parallel()
	wasm := moduleBytes(t, hostileModule)
	s3 := newFakeS3(t)
	s3.objects["in.txt"] = []byte("hello")
	client := shared(t)
	input := func(url string) map[string]*runnerv1.InputBlob {
		return map[string]*runnerv1.InputBlob{"in": {GetUrl: url, MediaType: "text/plain", Size: 5}}
	}

	t.Run("no output slot", func(t *testing.T) {
		req := checkRequest("blobcopy", map[string]string{"mode": "blobcopy"})
		req.Inputs = input(s3.presign(http.MethodGet, "in.txt"))
		resp, err := client.InvokeModule(t.Context(), req, wasm)
		require.NoError(t, err)
		assert.Equal(t, runnerv1.Status_STATUS_BLOB_TRANSFER, resp.GetStatus())
		assert.Contains(t, resp.GetError(), "no output slot")
	})
	t.Run("refused GET", func(t *testing.T) {
		req := checkRequest("blobcopy", map[string]string{"mode": "blobcopy"})
		req.Inputs = input(s3.srv.URL + "/bucket/in.txt?X-Amz-Signature=wrong")
		resp, err := client.InvokeModule(t.Context(), req, wasm)
		require.NoError(t, err)
		assert.Equal(t, runnerv1.Status_STATUS_BLOB_TRANSFER, resp.GetStatus(), resp.GetError())
		assert.NotContains(t, resp.GetError(), "X-Amz-Signature", "a presigned URL never reaches an error")
	})
	t.Run("refused PUT", func(t *testing.T) {
		req := checkRequest("blobcopy", map[string]string{"mode": "blobcopy"})
		req.Inputs = input(s3.presign(http.MethodGet, "in.txt"))
		req.Outputs = []*runnerv1.OutputSlot{{Id: "o", PutUrl: s3.srv.URL + "/bucket/o?X-Amz-Signature=wrong"}}
		resp, err := client.InvokeModule(t.Context(), req, wasm)
		require.NoError(t, err)
		assert.Equal(t, runnerv1.Status_STATUS_BLOB_TRANSFER, resp.GetStatus(), resp.GetError())
	})
}

func TestURLPolicy(t *testing.T) {
	t.Parallel()
	strict := URLPolicy{Hosts: []string{"bucket.s3.eu-north-1.amazonaws.com"}}
	require.NoError(t, strict.check("https://bucket.s3.eu-north-1.amazonaws.com/k?X-Amz-Signature=1"))
	for _, bad := range []string{
		"http://bucket.s3.eu-north-1.amazonaws.com/k",
		"https://169.254.169.254/latest/meta-data",
		"https://user:pw@bucket.s3.eu-north-1.amazonaws.com/k",
		"file:///etc/passwd",
		"https:///nohost",
	} {
		require.Error(t, strict.check(bad), bad)
	}
	assert.NoError(t, URLPolicy{local: true}.check("http://127.0.0.1:9000/b/k"))

	// A refused URL ends the request before anything runs.
	wasm := tinyModule
	_, client := startRunner(t, Options{URLs: strict, Token: "t"})
	req := checkRequest("names", nil)
	req.Inputs = map[string]*runnerv1.InputBlob{"in": {GetUrl: "https://169.254.169.254/x", Size: 1}}
	resp, err := client.InvokeModule(t.Context(), req, wasm)
	require.NoError(t, err)
	assert.Equal(t, runnerv1.Status_STATUS_BAD_REQUEST, resp.GetStatus())
	assert.False(t, resp.GetStats().GetModuleCached())
	assert.Zero(t, resp.GetStats().GetCompileMs(), "nothing compiled for a refused request")
}

func TestRequestGates(t *testing.T) {
	t.Parallel()
	r := New(Options{Token: "s3cret", MaxRequestBytes: 1 << 10, URLs: URLPolicy{Hosts: []string{"bucket.example"}}})
	h := r.Handler()
	body, err := proto.Marshal(checkRequest("x", nil))
	require.NoError(t, err)

	do := func(remote, ctype, token string, payload []byte) int {
		req := httptest.NewRequest(http.MethodPost, InvokePath, bytes.NewReader(payload))
		req.RemoteAddr = remote
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	assert.Equal(t, http.StatusForbidden, do("203.0.113.9:4000", ContentType, "s3cret", body), "a public caller")
	assert.Equal(t, http.StatusUnauthorized, do("10.41.1.5:4000", ContentType, "", body), "no token")
	assert.Equal(t, http.StatusUnauthorized, do("10.41.1.5:4000", ContentType, "wrong", body), "wrong token")
	assert.Equal(t, http.StatusUnsupportedMediaType, do("10.41.1.5:4000", "application/json", "s3cret", body))
	assert.Equal(t, http.StatusRequestEntityTooLarge, do("10.41.1.5:4000", ContentType, "s3cret", make([]byte, 2<<10)))
	assert.Equal(t, http.StatusBadRequest, do("10.41.1.5:4000", ContentType, "s3cret", []byte{0xff, 0xff}))
	assert.Equal(t, http.StatusOK, do("10.41.1.5:4000", ContentType, "s3cret", body), "answers with a status in the body")
	assert.Equal(t, http.StatusOK, do("[::1]:4000", ContentType, "s3cret", body))

	health := func(remote string) int {
		req := httptest.NewRequest(http.MethodGet, HealthPath, nil)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	assert.Equal(t, http.StatusOK, health("10.41.0.7:1234"))
	assert.Equal(t, http.StatusForbidden, health("198.51.100.1:1234"))
	r.Drain()
	assert.Equal(t, http.StatusServiceUnavailable, health("10.41.0.7:1234"))
	assert.Equal(t, http.StatusServiceUnavailable, do("10.41.1.5:4000", ContentType, "s3cret", body))
}

func TestModuleCacheEvicts(t *testing.T) {
	t.Parallel()
	r, client := startRunner(t, Options{Local: true, ModuleCache: 1})
	req := checkRequest("tiny", nil)
	invoke := func(limits *runnerv1.Limits) *runnerv1.InvokeResponse {
		t.Helper()
		req.Limits = limits
		resp, err := client.InvokeModule(t.Context(), req, tinyModule)
		require.NoError(t, err)
		// The tiny module returns without a response, which breaks the ABI.
		require.Equal(t, runnerv1.Status_STATUS_ABI, resp.GetStatus(), resp.GetError())
		return resp
	}

	assert.False(t, invoke(nil).GetStats().GetModuleCached())
	// Limits other than memory apply per invocation: the same entry serves.
	assert.True(t, invoke(&runnerv1.Limits{TimeoutMs: 100, MaxFindings: 3}).GetStats().GetModuleCached())
	// Each memory cap is an entry of its own; with room for one, each evicts
	// the last.
	for i := range 3 {
		resp := invoke(&runnerv1.Limits{MemoryPages: uint32(100 + i)})
		assert.False(t, resp.GetStats().GetModuleCached(), strconv.Itoa(i))
	}
	assert.Equal(t, 1, r.cache.len())
	assert.False(t, invoke(nil).GetStats().GetModuleCached(), "the default entry was evicted")
}

func TestConcurrentInvocations(t *testing.T) {
	t.Parallel()
	wasm := moduleBytes(t, namesModule)
	client := shared(t)
	req := checkRequest("names", nil, block("b1", "NeoKapi"))
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for range 6 {
		wg.Go(func() {
			resp, err := client.InvokeModule(t.Context(), req, wasm)
			if err == nil && (resp.GetStatus() != runnerv1.Status_STATUS_OK || len(resp.GetFindings()) != 1) {
				err = fmt.Errorf("status %s, %d findings: %s", resp.GetStatus(), len(resp.GetFindings()), resp.GetError())
			}
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		assert.NoError(t, err)
	}
}
