// Package functionrunner is the Bowrain function runner and its client.
//
// The runner is a small HTTP service that runs function modules with
// core/function, one invocation per request, in a process that holds no
// credentials. The server and worker call it with the protocol in
// bowrain/proto/functionrunner/v1: the module (or its digest, when the runner
// already holds it), the limits, the blocks, and presigned URLs for the blobs.
// The runner host fetches and uploads the blobs; the function sees handles.
//
// The client side (Client, Probe) is what the server and worker use when
// BOWRAIN_FUNCTIONS_ENABLED is set.
package functionrunner

import (
	"container/list"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"google.golang.org/protobuf/proto"

	runnerv1 "github.com/neokapi/neokapi/bowrain/proto/functionrunner/v1"
	"github.com/neokapi/neokapi/core/function"
	"github.com/neokapi/neokapi/core/function/protocol"
	functionv1 "github.com/neokapi/neokapi/core/proto/function/v1"
)

// Paths and the content type of the protocol.
const (
	InvokePath  = "/v1/invoke"
	HealthPath  = "/healthz"
	ContentType = "application/x-protobuf"
)

// Options configure a runner. A zero field takes its default.
type Options struct {
	// Ceiling is the most an invocation may use. A request's limits can only
	// lower it. Default: core/function's defaults, with a 30 second timeout.
	Ceiling function.Limits
	// Concurrency caps the invocations that run at once. Default 2.
	Concurrency int
	// Queue caps the requests admitted beyond Concurrency, which wait for a
	// slot. A request past Concurrency + Queue is answered 503 before its
	// body is read, so at most that many bodies are held. Default 2.
	Queue int
	// ModuleCache caps the compiled modules kept by digest. Default 4.
	ModuleCache int
	// MaxRequestBytes caps a request body. Default 32 MiB.
	MaxRequestBytes int64
	// Token must arrive as a bearer token on every invoke request. Without
	// one, and outside Local and InvokeAuthorized, the runner refuses every
	// invoke with 503 while its health check stays up.
	Token string
	// PreviousToken is also accepted while Token is set, so the secret can be
	// rotated without refusing invokes: the runner takes the new token as
	// Token and the old one here, the callers move to the new token, and
	// PreviousToken is then cleared. It never stands in for Token.
	PreviousToken string
	// InvokeAuthorized says the platform authorizes every invocation before
	// it reaches the runner, so no token is required. On AWS Lambda the
	// caller needs lambda:InvokeFunction on the runner function.
	InvokeAuthorized bool
	// ModuleDir keeps module bytes by digest and the code wazero compiles
	// them to, so a module evicted from the in-memory cache is not fetched
	// or compiled again. Empty keeps nothing on disk. On Lambda: under /tmp,
	// which lasts as long as the execution environment.
	ModuleDir string
	// MaxModuleBytes caps a module fetched from Module.get_url. Default
	// 64 MiB.
	MaxModuleBytes int64
	// MaxInlineResponse caps the encoded response returned to the caller. A
	// larger one is written to the request's response slot, or ends with
	// STATUS_LIMIT when there is none. Zero means no cap.
	MaxInlineResponse int
	// URLs says which presigned URLs the runner will request.
	URLs URLPolicy
	// Local is for a developer's machine or a test: no token is required,
	// blob URLs may be http and name any host, and blob requests may reach
	// loopback and private addresses. Never set in a deployment.
	Local bool
	// HTTPClient makes the blob requests. Default BlobHTTPClient(URLs,
	// Local).
	HTTPClient *http.Client
	// Logger receives the runner's logs. Default slog.Default().
	Logger *slog.Logger
}

func (o Options) withDefaults() Options {
	if o.Ceiling.Timeout == 0 {
		o.Ceiling.Timeout = 30 * time.Second
	}
	o.Ceiling = defaultsOf(o.Ceiling)
	if o.Concurrency <= 0 {
		o.Concurrency = 2
	}
	if o.Queue < 0 {
		o.Queue = 0
	} else if o.Queue == 0 {
		o.Queue = 2
	}
	if o.ModuleCache <= 0 {
		o.ModuleCache = 4
	}
	if o.MaxRequestBytes <= 0 {
		o.MaxRequestBytes = 32 << 20
	}
	if o.MaxModuleBytes <= 0 {
		o.MaxModuleBytes = 64 << 20
	}
	o.URLs.local = o.Local
	if o.HTTPClient == nil {
		o.HTTPClient = BlobHTTPClient(o.URLs)
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	return o
}

// defaultsOf fills the zero fields of l with core/function's defaults.
func defaultsOf(l function.Limits) function.Limits {
	if l.MemoryPages == 0 {
		l.MemoryPages = 1024
	}
	if l.Timeout == 0 {
		l.Timeout = 5 * time.Second
	}
	if l.MaxLogBytes == 0 {
		l.MaxLogBytes = 64 << 10
	}
	l.Session = l.Session.WithDefaults()
	return l
}

// BlobHTTPClient is the client the runner fetches and uploads blobs with. It
// uses no proxy from the environment and follows no redirect, so the only
// hosts it reaches are the ones the presigned URLs name. Every connection is
// checked at dial time against the address it actually reaches
// (URLPolicy.dialAllowed), so a host name that resolves, or re-resolves, to
// loopback, link-local (the instance and task metadata endpoints) or a
// private range is refused.
func BlobHTTPClient(policy URLPolicy) *http.Client {
	dialer := &net.Dialer{
		Timeout: 10 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			return policy.dialAllowed(address)
		},
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DialContext = dialer.DialContext
	return &http.Client{
		Transport: tr,
		Timeout:   60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// Runner serves the runner protocol. Create one with New.
type Runner struct {
	opts     Options
	admit    chan struct{} // requests admitted: running or waiting to run
	sem      chan struct{} // invocations running
	cache    *moduleCache
	stored   *moduleStore // nil without Options.ModuleDir
	draining atomic.Bool
	log      *slog.Logger
}

// New returns a runner. A ModuleDir that cannot be used is logged and
// ignored: the runner then keeps compiled modules in memory only.
func New(opts Options) *Runner {
	opts = opts.withDefaults()
	r := &Runner{
		opts:  opts,
		admit: make(chan struct{}, opts.Concurrency+opts.Queue),
		sem:   make(chan struct{}, opts.Concurrency),
		cache: newModuleCache(opts.ModuleCache),
		log:   opts.Logger,
	}
	if opts.ModuleDir != "" {
		st, err := openModuleStore(opts.ModuleDir)
		if err != nil {
			r.log.Warn("function runner keeps no modules on disk", "dir", opts.ModuleDir, "error", err)
		} else {
			r.stored = st
		}
	}
	return r
}

// Options returns the options in force, defaults filled in.
func (r *Runner) Options() Options { return r.opts }

// Refusal says why the runner refuses every invoke, or "" when it accepts
// them. Outside Local mode it needs a token and at least one blob host;
// without either it fails closed, while its health check stays up so the
// deployment is visible and its logs readable.
func (r *Runner) Refusal() string {
	if r.opts.Local {
		return ""
	}
	var missing []string
	if r.opts.Token == "" && !r.opts.InvokeAuthorized {
		missing = append(missing, "no token")
	}
	if len(r.opts.URLs.Hosts) == 0 {
		missing = append(missing, "no blob hosts")
	}
	if len(missing) == 0 {
		return ""
	}
	return "the runner is not configured: " + strings.Join(missing, ", ")
}

// Drain makes the health check fail and new invocations be refused, so a
// load balancer stops sending work before the process exits.
func (r *Runner) Drain() { r.draining.Store(true) }

// Close releases every compiled module.
func (r *Runner) Close(ctx context.Context) {
	r.cache.closeAll(ctx)
	if r.stored != nil {
		r.stored.close(ctx)
	}
}

// Handler returns the runner's HTTP handler.
func (r *Runner) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+HealthPath, r.handleHealth)
	mux.HandleFunc("POST "+InvokePath, r.handleInvoke)
	return r.callers(mux)
}

// callers refuses requests from outside loopback and the private ranges. The
// network is the main control: the runner is reachable only through a
// private endpoint. This is the second.
func (r *Runner) callers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !privateCaller(req.RemoteAddr) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, req)
	})
}

func privateCaller(remoteAddr string) bool {
	ap, err := netip.ParseAddrPort(remoteAddr)
	if err != nil {
		return false
	}
	a := ap.Addr().Unmap()
	return a.IsLoopback() || a.IsPrivate()
}

func (r *Runner) handleHealth(w http.ResponseWriter, _ *http.Request) {
	if r.draining.Load() {
		http.Error(w, "draining", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, "ok\n")
}

func (r *Runner) handleInvoke(w http.ResponseWriter, req *http.Request) {
	if r.draining.Load() {
		http.Error(w, "draining", http.StatusServiceUnavailable)
		return
	}
	if reason := r.Refusal(); reason != "" {
		http.Error(w, reason, http.StatusServiceUnavailable)
		return
	}
	if r.opts.Token != "" && !r.bearerAccepted(req) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if ct, _, _ := strings.Cut(req.Header.Get("Content-Type"), ";"); strings.TrimSpace(ct) != ContentType {
		http.Error(w, "content type must be "+ContentType, http.StatusUnsupportedMediaType)
		return
	}
	// Admission comes before the body is read, so the bodies held at once
	// are at most Concurrency + Queue, each at most MaxRequestBytes.
	select {
	case r.admit <- struct{}{}:
		defer func() { <-r.admit }()
	default:
		w.Header().Set("Retry-After", "1")
		http.Error(w, "the runner is busy", http.StatusServiceUnavailable)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, r.opts.MaxRequestBytes))
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "unreadable body", http.StatusBadRequest)
		return
	}
	in := &runnerv1.InvokeRequest{}
	if err := proto.Unmarshal(body, in); err != nil {
		http.Error(w, "unreadable body", http.StatusBadRequest)
		return
	}

	select {
	case r.sem <- struct{}{}:
	case <-req.Context().Done():
		return
	}
	resp := r.Invoke(req.Context(), in)
	<-r.sem

	out, err := proto.Marshal(resp)
	if err != nil {
		http.Error(w, "encode response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", ContentType)
	_, _ = w.Write(out)
}

// bearerAccepted reports whether the request carries Token, or PreviousToken
// when one is set. Both are compared, so the time taken says nothing about
// which one matched.
func (r *Runner) bearerAccepted(req *http.Request) bool {
	current := bearerMatches(req, r.opts.Token)
	previous := r.opts.PreviousToken != "" && bearerMatches(req, r.opts.PreviousToken)
	return current || previous
}

func bearerMatches(req *http.Request, want string) bool {
	got, ok := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
	return ok && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// Invoke runs one invocation. It never returns nil; every outcome is a
// status in the response.
func (r *Runner) Invoke(ctx context.Context, in *runnerv1.InvokeRequest) *runnerv1.InvokeResponse {
	resp, err := r.invoke(ctx, in)
	if err != nil {
		resp.Status, resp.Error = classify(err)
	} else {
		resp.Status = runnerv1.Status_STATUS_OK
	}
	resp = r.inline(ctx, in, resp)
	r.log.Info("function invocation",
		"function", in.GetFunction(),
		"module", in.GetModule().GetDigest(),
		"status", resp.GetStatus().String(),
		"findings", len(resp.GetFindings()),
		"outputs", len(resp.GetOutputs()),
		"module_cached", resp.GetStats().GetModuleCached(),
		"compile_ms", resp.GetStats().GetCompileMs(),
		"run_ms", resp.GetStats().GetRunMs(),
		"cpu_ms", resp.GetStats().GetCpuMs(),
		"spilled", resp.GetSpilledTo() != "")
	return resp
}

// inline keeps the response within Options.MaxInlineResponse. A larger one
// is written whole to the request's response slot, and the answer keeps only
// the status, the error and the stats.
func (r *Runner) inline(ctx context.Context, in *runnerv1.InvokeRequest, resp *runnerv1.InvokeResponse) *runnerv1.InvokeResponse {
	maxBytes := r.opts.MaxInlineResponse
	size := proto.Size(resp)
	if maxBytes <= 0 || size <= maxBytes {
		return resp
	}
	short := &runnerv1.InvokeResponse{Status: resp.GetStatus(), Error: resp.GetError(), Stats: resp.GetStats()}
	slot := in.GetResponseSlot()
	if slot.GetPutUrl() == "" {
		short.Status = runnerv1.Status_STATUS_LIMIT
		short.Error = fmt.Sprintf("the response is %d bytes, over the inline limit of %d, and the request has no response slot", size, maxBytes)
		return short
	}
	body, err := proto.Marshal(resp)
	if err == nil {
		err = putBytes(ctx, r.opts.HTTPClient, slot.GetPutUrl(), body, ContentType)
	}
	if err != nil {
		short.Status = runnerv1.Status_STATUS_BLOB_TRANSFER
		short.Error = fmt.Sprintf("write the %d-byte response to its slot: %v", size, err)
		return short
	}
	short.SpilledTo = slot.GetId()
	return short
}

// requestError is a malformed request: STATUS_BAD_REQUEST.
type requestError struct{ msg string }

func (e *requestError) Error() string { return e.msg }

func badRequest(format string, args ...any) error {
	return &requestError{msg: fmt.Sprintf(format, args...)}
}

var (
	errModuleNotCached = errors.New("function runner: module not cached")
	errCompile         = errors.New("function runner: module refused")
)

func (r *Runner) invoke(ctx context.Context, in *runnerv1.InvokeRequest) (*runnerv1.InvokeResponse, error) {
	resp := &runnerv1.InvokeResponse{Stats: &runnerv1.Stats{}}
	if in.GetProtocolVersion() != runnerv1.ProtocolVersion_PROTOCOL_VERSION_1 {
		return resp, badRequest("protocol version %d is not supported", in.GetProtocolVersion())
	}
	check := in.GetCheck()
	if check == nil {
		return resp, badRequest("the request names no kind of invocation")
	}
	limits := r.limitsFor(in.GetLimits())

	// Every URL is checked before anything runs.
	for name, b := range in.GetInputs() {
		if err := r.opts.URLs.check(b.GetGetUrl()); err != nil {
			return resp, badRequest("input %q: %v", name, err)
		}
		if b.GetSize() < 0 {
			return resp, badRequest("input %q: negative size", name)
		}
	}
	for i, s := range in.GetOutputs() {
		if err := r.opts.URLs.check(s.GetPutUrl()); err != nil {
			return resp, badRequest("output slot %d: %v", i, err)
		}
	}
	if s := in.GetResponseSlot(); s != nil {
		if err := r.opts.URLs.check(s.GetPutUrl()); err != nil {
			return resp, badRequest("response slot: %v", err)
		}
	}
	if u := in.GetModule().GetGetUrl(); u != "" {
		if err := r.opts.URLs.check(u); err != nil {
			return resp, badRequest("module URL: %v", err)
		}
	}

	mod, cached, compileTime, err := r.module(ctx, in.GetModule(), limits)
	if err != nil {
		return resp, err
	}
	defer r.cache.release(ctx, mod)
	resp.Stats.ModuleCached = cached
	resp.Stats.CompileMs = uint32(compileTime.Milliseconds())

	blobs := newPresignedBlobs(r.opts.HTTPClient)
	inputs := make(map[string]*functionv1.Blob, len(in.GetInputs()))
	for name, b := range in.GetInputs() {
		inputs[name] = blobs.addInput(b)
	}

	inv, runErr := mod.module.InvokeWithin(ctx, protocol.Config{
		Request: &functionv1.InvokeRequest{
			AbiVersion: functionv1.AbiVersion_ABI_VERSION_1,
			Function:   in.GetFunction(),
			Config:     in.GetConfig(),
			Inputs:     inputs,
			Kind: &functionv1.InvokeRequest_Check{Check: &functionv1.CheckRequest{
				SourceLocale: check.GetSourceLocale(),
				TargetLocale: check.GetTargetLocale(),
			}},
		},
		Blocks: protocol.Slice(check.GetBlocks()),
		Blobs:  blobs,
		OnFindings: func(found []*functionv1.Finding) error {
			resp.Findings = append(resp.Findings, found...)
			return nil
		},
	}, limits)
	if inv != nil {
		resp.Log, resp.LogTruncated = inv.Log, inv.LogTruncated
		resp.Stats.RunMs = uint32(inv.Duration.Milliseconds())
		if inv.CPUTimeKnown {
			resp.Stats.CpuMs = new(uint32(inv.CPUTime.Milliseconds()))
		}
		resp.Stats.HostCalls = uint32(inv.Session.Calls + inv.Collects)
		resp.Stats.Batches = uint32(inv.Session.Batches)
		// Emitted blobs are uploaded whatever the outcome: outputs emitted
		// before a failure are partial, as findings are.
		if err := r.uploadOutputs(ctx, blobs, inv.Session.Emitted, in.GetOutputs(), resp); err != nil && runErr == nil {
			runErr = err
		}
	}
	return resp, runErr
}

// uploadOutputs PUTs each emitted blob to the next output slot, in name
// order so that the assignment does not depend on map iteration.
func (r *Runner) uploadOutputs(ctx context.Context, blobs *presignedBlobs, emitted map[string]*functionv1.Blob, slots []*runnerv1.OutputSlot, resp *runnerv1.InvokeResponse) error {
	if len(emitted) == 0 {
		return nil
	}
	names := make([]string, 0, len(emitted))
	for n := range emitted {
		names = append(names, n)
	}
	slices.Sort(names)
	resp.Outputs = map[string]*runnerv1.OutputBlob{}
	for i, name := range names {
		if i >= len(slots) {
			return fmt.Errorf("%w: no output slot for blob %q (%d slots)", errBlobTransfer, name, len(slots))
		}
		b := emitted[name]
		if err := blobs.upload(ctx, b.GetHandle(), slots[i].GetPutUrl()); err != nil {
			return fmt.Errorf("blob %q: %w", name, err)
		}
		resp.Outputs[name] = &runnerv1.OutputBlob{SlotId: slots[i].GetId(), MediaType: b.GetMediaType(), Size: b.GetSize()}
	}
	return nil
}

// limitsFor lowers the runner's ceiling to what the request asks.
func (r *Runner) limitsFor(l *runnerv1.Limits) function.Limits {
	c := r.opts.Ceiling
	out := c
	lower := func(want, ceiling int64) int64 {
		if want <= 0 || want > ceiling {
			return ceiling
		}
		return want
	}
	out.MemoryPages = uint32(lower(int64(l.GetMemoryPages()), int64(c.MemoryPages)))
	// The timeout defaults to core/function's, not to the ceiling.
	timeout := time.Duration(l.GetTimeoutMs()) * time.Millisecond
	if timeout <= 0 {
		timeout = defaultsOf(function.Limits{}).Timeout
	}
	out.Timeout = min(timeout, c.Timeout)
	out.MaxLogBytes = int(lower(int64(l.GetMaxLogBytes()), int64(c.MaxLogBytes)))
	out.Session.MaxHostCalls = int(lower(int64(l.GetMaxHostCalls()), int64(c.Session.MaxHostCalls)))
	out.Session.MaxFindings = int(lower(int64(l.GetMaxFindings()), int64(c.Session.MaxFindings)))
	out.Session.MaxBlobBytes = lower(l.GetMaxBlobBytes(), c.Session.MaxBlobBytes)
	return out
}

// module returns the compiled module for a request, compiling and caching it
// when the request carries the bytes.
func (r *Runner) module(ctx context.Context, m *runnerv1.Module, limits function.Limits) (*cachedModule, bool, time.Duration, error) {
	digest := m.GetDigest()
	if !validDigest(digest) {
		return nil, false, 0, badRequest("module digest %q is not sha256:<64 hex digits>", digest)
	}
	key := cacheKey{digest: digest, memoryPages: limits.MemoryPages}
	if cm := r.cache.acquire(key); cm != nil {
		return cm, true, 0, nil
	}
	wasm, fromDisk := m.GetWasm(), false
	if len(wasm) == 0 && r.stored != nil {
		wasm = r.stored.read(digest)
		fromDisk = len(wasm) > 0
	}
	if len(wasm) == 0 && m.GetGetUrl() != "" {
		var err error
		if wasm, err = fetchModule(ctx, r.opts.HTTPClient, m.GetGetUrl(), r.opts.MaxModuleBytes); err != nil {
			return nil, false, 0, err
		}
	}
	if len(wasm) == 0 {
		return nil, false, 0, errModuleNotCached
	}
	if got := Digest(wasm); got != digest {
		return nil, false, 0, badRequest("module bytes hash to %s, not %s", got, digest)
	}
	if r.stored != nil && !fromDisk {
		if err := r.stored.write(digest, wasm); err != nil {
			r.log.Warn("function runner could not keep a module on disk", "module", digest, "error", err)
		}
	}
	start := time.Now()
	rtLimits := r.opts.Ceiling
	rtLimits.MemoryPages = limits.MemoryPages
	var rtOpts []function.RuntimeOption
	if r.stored != nil {
		rtOpts = append(rtOpts, function.WithCompilationCache(r.stored.compiled))
	}
	rt, err := function.NewRuntime(context.WithoutCancel(ctx), rtLimits, rtOpts...)
	if err != nil {
		return nil, false, 0, err
	}
	mod, err := rt.Compile(ctx, wasm)
	if err != nil {
		_ = rt.Close(ctx)
		return nil, false, 0, fmt.Errorf("%w: %w", errCompile, err)
	}
	cm := r.cache.add(ctx, key, &cachedModule{runtime: rt, module: mod})
	return cm, false, time.Since(start), nil
}

func validDigest(d string) bool {
	hexPart, ok := strings.CutPrefix(d, "sha256:")
	if !ok || len(hexPart) != 64 {
		return false
	}
	_, err := hex.DecodeString(hexPart)
	return err == nil && strings.ToLower(hexPart) == hexPart
}

// Digest returns the module digest the protocol names a module by.
func Digest(wasm []byte) string {
	sum := sha256.Sum256(wasm)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// classify maps an invocation error to a status and a message.
func classify(err error) (runnerv1.Status, string) {
	msg := err.Error()
	var re *requestError
	switch {
	case errors.As(err, &re):
		return runnerv1.Status_STATUS_BAD_REQUEST, msg
	case errors.Is(err, errModuleNotCached):
		return runnerv1.Status_STATUS_MODULE_NOT_CACHED, msg
	case errors.Is(err, errBlobTransfer):
		return runnerv1.Status_STATUS_BLOB_TRANSFER, msg
	case errors.Is(err, function.ErrFunction):
		return runnerv1.Status_STATUS_FUNCTION_ERROR, msg
	case errors.Is(err, function.ErrTimeout):
		return runnerv1.Status_STATUS_TIMEOUT, msg
	case errors.Is(err, function.ErrHostCallLimit), errors.Is(err, function.ErrCallTooLarge),
		errors.Is(err, function.ErrBlobLimit), errors.Is(err, function.ErrFindingLimit):
		return runnerv1.Status_STATUS_LIMIT, msg
	case errors.Is(err, function.ErrABI), errors.Is(err, function.ErrNoResponse), errors.Is(err, errCompile):
		return runnerv1.Status_STATUS_ABI, msg
	}
	return runnerv1.Status_STATUS_TRAP, msg
}

// ─────────────────────────────────────────────────────────────────────────
// Module cache
// ─────────────────────────────────────────────────────────────────────────

// cacheKey names a compiled module. The memory cap is part of it because a
// wazero runtime fixes it, and a module is compiled with a runtime. The other
// limits apply per invocation (function.Module.InvokeWithin).
type cacheKey struct {
	digest      string
	memoryPages uint32
}

type cachedModule struct {
	runtime *function.Runtime
	module  *function.Module
	key     cacheKey
	refs    int
	evicted bool
	elem    *list.Element
}

// moduleCache keeps the most recently used compiled modules. A module evicted
// while an invocation uses it is closed when that invocation releases it.
type moduleCache struct {
	mu    sync.Mutex
	max   int
	byKey map[cacheKey]*cachedModule
	lru   *list.List // front: most recent
}

func newModuleCache(maxEntries int) *moduleCache {
	return &moduleCache{max: maxEntries, byKey: map[cacheKey]*cachedModule{}, lru: list.New()}
}

func (c *moduleCache) acquire(k cacheKey) *cachedModule {
	c.mu.Lock()
	defer c.mu.Unlock()
	cm, ok := c.byKey[k]
	if !ok {
		return nil
	}
	cm.refs++
	c.lru.MoveToFront(cm.elem)
	return cm
}

// add stores a freshly compiled module, already acquired once. When another
// request compiled the same module first, that one is kept and this one is
// closed.
func (c *moduleCache) add(ctx context.Context, k cacheKey, cm *cachedModule) *cachedModule {
	c.mu.Lock()
	if existing, ok := c.byKey[k]; ok {
		existing.refs++
		c.lru.MoveToFront(existing.elem)
		c.mu.Unlock()
		_ = cm.runtime.Close(ctx)
		return existing
	}
	cm.key, cm.refs = k, 1
	cm.elem = c.lru.PushFront(cm)
	c.byKey[k] = cm
	var closing []*cachedModule
	for c.lru.Len() > c.max {
		old := c.lru.Back().Value.(*cachedModule)
		c.lru.Remove(old.elem)
		delete(c.byKey, old.key)
		old.evicted = true
		if old.refs == 0 {
			closing = append(closing, old)
		}
	}
	c.mu.Unlock()
	for _, old := range closing {
		_ = old.runtime.Close(ctx)
	}
	return cm
}

func (c *moduleCache) release(ctx context.Context, cm *cachedModule) {
	c.mu.Lock()
	cm.refs--
	closeIt := cm.evicted && cm.refs == 0
	c.mu.Unlock()
	if closeIt {
		_ = cm.runtime.Close(context.WithoutCancel(ctx))
	}
}

func (c *moduleCache) closeAll(ctx context.Context) {
	c.mu.Lock()
	all := make([]*cachedModule, 0, len(c.byKey))
	for _, cm := range c.byKey {
		cm.evicted = true
		if cm.refs == 0 {
			all = append(all, cm)
		}
	}
	c.byKey = map[cacheKey]*cachedModule{}
	c.lru.Init()
	c.mu.Unlock()
	for _, cm := range all {
		_ = cm.runtime.Close(ctx)
	}
}

func (c *moduleCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.byKey)
}
