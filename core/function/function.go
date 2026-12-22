// Package function hosts functions: WebAssembly modules that speak the
// function/v1 contract (core/proto/function/v1) through one import and one
// export. It runs them on wazero, one fresh instance per invocation, with
// limits on memory, wall-clock time, host calls and the bytes that cross the
// boundary. The conversation itself (batches of blocks, emitted findings,
// blob handles) is core/function/protocol.
//
// A module may import nothing but the function import and WASI preview 1,
// which mainline Go's wasip1 port needs. WASI is served with no arguments, no
// environment, no filesystem, no network and fixed clocks; standard output and
// standard error go to the invocation's log.
//
// The guest side for Go is core/function/sdk.
package function

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"

	"github.com/neokapi/neokapi/core/function/protocol"
)

// The ABI names. They match the comment at the top of function.proto and the
// directives in core/function/sdk.
const (
	ImportModule = "kapi_function_v1"
	ImportName   = "call"
	ExportName   = "kapi_function_v1_invoke"
)

const (
	wasiStart = "_start"
	wasiInit  = "_initialize"
)

// Limits bound what one invocation may use. A zero field takes its default.
type Limits struct {
	// MemoryPages caps the module's linear memory, in 64 KiB pages.
	// Default 1024 (64 MiB). However large the input, a function's memory
	// stays under this cap: blocks arrive in batches and blobs in chunks.
	MemoryPages uint32
	// Timeout caps the wall-clock time of one invocation, start-up included.
	// Default 5 seconds.
	Timeout time.Duration
	// MaxLogBytes caps the log kept per invocation. Lines past the cap are
	// dropped and the invocation says so. Default 64 KiB.
	MaxLogBytes int
	// Session bounds the host calls: their number and size, batch sizes,
	// blob chunk sizes and blob bytes written.
	Session protocol.Limits
}

func (l Limits) withDefaults() Limits {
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

// Errors an invocation can end with. Each is wrapped with detail; test with
// errors.Is.
var (
	// ErrTimeout: the invocation ran past Limits.Timeout.
	ErrTimeout = errors.New("function: time limit reached")
	// ErrNoResponse: the export returned without handing back a response.
	ErrNoResponse = errors.New("function: no response")
	// ErrTrap: the module stopped abnormally (a trap, a panic, an exit,
	// memory it could not get). The invocation log holds what it wrote.
	ErrTrap = errors.New("function: module failed")
	// ErrFunction: the function answered with an error of its own.
	ErrFunction = errors.New("function: function reported an error")

	// The session's errors, for errors.Is without importing protocol.
	ErrHostCallLimit = protocol.ErrHostCallLimit
	ErrCallTooLarge  = protocol.ErrCallTooLarge
	ErrBlobLimit     = protocol.ErrBlobLimit
	ErrFindingLimit  = protocol.ErrFindingLimit
	ErrABI           = protocol.ErrABI
)

// wazeroInitMu guards the first access to wazero v1.12.0's unsynchronized
// version cache. Both the runtime and disk cache constructors access it.
var wazeroInitMu sync.Mutex

// Runtime compiles and runs function modules. It is safe for concurrent use.
type Runtime struct {
	rt     wazero.Runtime
	limits Limits
}

// CompilationCache keeps the machine code wazero compiles a module to, so a
// module compiled once is not compiled again by another runtime. Share one
// across runtimes; close it after the last of them.
type CompilationCache struct {
	c wazero.CompilationCache
}

// NewCompilationCache returns a cache kept in dir, which survives the
// runtimes that use it. An empty dir keeps the cache in memory.
func NewCompilationCache(dir string) (*CompilationCache, error) {
	if dir == "" {
		return &CompilationCache{c: wazero.NewCompilationCache()}, nil
	}
	wazeroInitMu.Lock()
	c, err := wazero.NewCompilationCacheWithDir(dir)
	wazeroInitMu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("function: compilation cache in %s: %w", dir, err)
	}
	return &CompilationCache{c: c}, nil
}

// Close releases the cache. Entries kept in a directory stay there.
func (c *CompilationCache) Close(ctx context.Context) error { return c.c.Close(ctx) }

// RuntimeOption configures NewRuntime.
type RuntimeOption func(*wazero.RuntimeConfig)

// WithCompilationCache makes the runtime read and write compiled code
// through c.
func WithCompilationCache(c *CompilationCache) RuntimeOption {
	return func(cfg *wazero.RuntimeConfig) {
		if c != nil {
			*cfg = (*cfg).WithCompilationCache(c.c)
		}
	}
}

// NewRuntime starts a runtime whose invocations run under limits.
func NewRuntime(ctx context.Context, limits Limits, opts ...RuntimeOption) (*Runtime, error) {
	limits = limits.withDefaults()
	cfg := wazero.NewRuntimeConfig().
		WithMemoryLimitPages(limits.MemoryPages).
		WithCloseOnContextDone(true)
	for _, opt := range opts {
		opt(&cfg)
	}
	wazeroInitMu.Lock()
	rt := wazero.NewRuntimeWithConfig(ctx, cfg)
	wazeroInitMu.Unlock()
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("function: start WASI: %w", err)
	}
	_, err := rt.NewHostModuleBuilder(ImportModule).
		NewFunctionBuilder().
		WithGoModuleFunction(api.GoModuleFunc(hostCall),
			[]api.ValueType{api.ValueTypeI32, api.ValueTypeI32, api.ValueTypeI32, api.ValueTypeI32},
			[]api.ValueType{api.ValueTypeI64}).
		Export(ImportName).
		Instantiate(ctx)
	if err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("function: register host import: %w", err)
	}
	return &Runtime{rt: rt, limits: limits}, nil
}

// Limits returns the limits the runtime enforces, defaults filled in.
func (r *Runtime) Limits() Limits { return r.limits }

// Close releases the runtime and every module compiled with it.
func (r *Runtime) Close(ctx context.Context) error { return r.rt.Close(ctx) }

// Module is a compiled function module. It is safe for concurrent use; each
// invocation gets an instance of its own.
type Module struct {
	r        *Runtime
	compiled wazero.CompiledModule
	init     bool
}

// Compile validates and compiles a module. It refuses a module that does not
// export the function export with its signature, that imports anything but
// the function import and WASI preview 1, or that is a WASI command rather
// than a reactor.
func (r *Runtime) Compile(ctx context.Context, wasm []byte) (*Module, error) {
	compiled, err := r.rt.CompileModule(ctx, wasm)
	if err != nil {
		return nil, fmt.Errorf("function: compile: %w", err)
	}
	if err := validate(compiled); err != nil {
		_ = compiled.Close(ctx)
		return nil, err
	}
	_, hasInit := compiled.ExportedFunctions()[wasiInit]
	return &Module{r: r, compiled: compiled, init: hasInit}, nil
}

// Close releases the compiled module.
func (m *Module) Close(ctx context.Context) error { return m.compiled.Close(ctx) }

func validate(c wazero.CompiledModule) error {
	exports := c.ExportedFunctions()
	inv, ok := exports[ExportName]
	if !ok {
		return fmt.Errorf("%w: the module does not export %s", ErrABI, ExportName)
	}
	if len(inv.ParamTypes()) != 0 || len(inv.ResultTypes()) != 1 || inv.ResultTypes()[0] != api.ValueTypeI32 {
		return fmt.Errorf("%w: %s must take no parameters and return one i32", ErrABI, ExportName)
	}
	if _, ok := exports[wasiStart]; ok {
		return fmt.Errorf("%w: the module is a WASI command; build it as a reactor (Go: -buildmode=c-shared)", ErrABI)
	}
	for _, def := range c.ImportedFunctions() {
		mod, name, _ := def.Import()
		switch {
		case mod == ImportModule && name == ImportName:
		case mod == wasi_snapshot_preview1.ModuleName:
		default:
			return fmt.Errorf("%w: the module imports %s.%s, which this host does not provide", ErrABI, mod, name)
		}
	}
	return nil
}

// Invocation is the record of one run.
type Invocation struct {
	// Session is the conversation the run held: its response, the blobs it
	// emitted, its call and batch counts.
	Session *protocol.Session
	// Log holds the function's log lines and anything it wrote to standard
	// output or standard error, up to Limits.MaxLogBytes.
	Log string
	// LogTruncated says that lines past the cap were dropped.
	LogTruncated bool
	// Collects counts the import calls that collected a reply too large for
	// the guest's buffer. They count against the host call limit.
	Collects int
	// Duration is the wall-clock time of the run. The time limit is measured
	// against it, so it includes time spent waiting for a CPU.
	Duration time.Duration
	// CPUTime is the CPU time the run got: instantiation, `_initialize` and
	// the export. Far below Duration, it means the run waited for a CPU
	// rather than ran slowly. Zero when CPUTimeKnown is false.
	CPUTime time.Duration
	// CPUTimeKnown says the platform measured CPUTime (Linux and macOS).
	CPUTimeKnown bool
}

// Invoke runs one invocation: a fresh instance driving a session built from
// cfg. cfg.Limits and cfg.Log are the runtime's. The returned Invocation is
// non-nil whenever the module ran, so its log is available on failure too.
func (m *Module) Invoke(ctx context.Context, cfg protocol.Config) (*Invocation, error) {
	return m.InvokeWithin(ctx, cfg, Limits{})
}

// InvokeWithin runs one invocation, as Invoke does, under limits that may
// lower the runtime's own for this invocation only. A zero field, or a value
// above the runtime's, takes the runtime's. MemoryPages is ignored: memory is
// capped per runtime, when the module is compiled.
func (m *Module) InvokeWithin(ctx context.Context, cfg protocol.Config, within Limits) (*Invocation, error) {
	lim := lowerLimits(m.r.limits, within)
	st := &state{}
	st.log.max = lim.MaxLogBytes
	cfg.Limits = lim.Session
	cfg.Log = &st.log

	ctx, cancel := context.WithTimeout(ctx, lim.Timeout)
	defer cancel()

	start := time.Now()
	sess, err := protocol.New(ctx, cfg)
	if err != nil {
		return nil, err
	}
	st.session = sess
	ctx = context.WithValue(ctx, stateKey{}, st)

	inv := &Invocation{Session: sess}
	cpu := startCPUClock()
	finish := func(err error) (*Invocation, error) {
		inv.Duration = time.Since(start)
		inv.CPUTime, inv.CPUTimeKnown = cpu.stop()
		inv.Log, inv.LogTruncated = st.log.String(), st.log.truncated
		inv.Collects = st.collects
		if errors.Is(err, ErrTimeout) {
			err = timeoutDetail(err, inv)
		}
		return inv, err
	}

	modCfg := wazero.NewModuleConfig().
		WithName("").
		WithStdout(&st.log).
		WithStderr(&st.log)
	if m.init {
		modCfg = modCfg.WithStartFunctions(wasiInit)
	} else {
		modCfg = modCfg.WithStartFunctions()
	}
	mod, err := m.r.rt.InstantiateModule(ctx, m.compiled, modCfg)
	if err != nil {
		return finish(classify(ctx, st, "start", err))
	}
	// The deadline may have passed; closing must still run.
	defer mod.Close(context.WithoutCancel(ctx))

	results, err := mod.ExportedFunction(ExportName).Call(ctx)
	if err != nil {
		return finish(classify(ctx, st, "run", err))
	}
	if sess.Output == nil {
		return finish(fmt.Errorf("%w: the export returned %d", ErrNoResponse, int32(results[0])))
	}
	if sess.Output.GetError() != "" {
		return finish(fmt.Errorf("%w: %s", ErrFunction, sess.Output.GetError()))
	}
	return finish(nil)
}

// timeoutDetail adds to a timeout the wall-clock time the run took and the
// CPU time it got, so a reader can tell a run that waited for a CPU from one
// that was slow.
func timeoutDetail(err error, inv *Invocation) error {
	wall := inv.Duration.Round(time.Millisecond)
	if !inv.CPUTimeKnown {
		return fmt.Errorf("%w (%s wall clock)", err, wall)
	}
	return fmt.Errorf("%w (%s wall clock, %s of it on a CPU)", err, wall, inv.CPUTime.Round(time.Millisecond))
}

// lowerLimits returns ceiling with each field that want sets below it
// lowered to want's value.
func lowerLimits(ceiling, want Limits) Limits {
	lower := func(w, c int64) int64 {
		if w <= 0 || w > c {
			return c
		}
		return w
	}
	out := ceiling
	out.Timeout = time.Duration(lower(int64(want.Timeout), int64(ceiling.Timeout)))
	out.MaxLogBytes = int(lower(int64(want.MaxLogBytes), int64(ceiling.MaxLogBytes)))
	s, c := want.Session, ceiling.Session
	out.Session = protocol.Limits{
		MaxCallBytes:    int(lower(int64(s.MaxCallBytes), int64(c.MaxCallBytes))),
		MaxHostCalls:    int(lower(int64(s.MaxHostCalls), int64(c.MaxHostCalls))),
		BatchBlocks:     int(lower(int64(s.BatchBlocks), int64(c.BatchBlocks))),
		BatchBytes:      int(lower(int64(s.BatchBytes), int64(c.BatchBytes))),
		ChunkBytes:      int(lower(int64(s.ChunkBytes), int64(c.ChunkBytes))),
		MaxBlobBytes:    lower(s.MaxBlobBytes, c.MaxBlobBytes),
		MaxBlobs:        int(lower(int64(s.MaxBlobs), int64(c.MaxBlobs))),
		MaxFindings:     int(lower(int64(s.MaxFindings), int64(c.MaxFindings))),
		MaxFindingBytes: int(lower(int64(s.MaxFindingBytes), int64(c.MaxFindingBytes))),
	}
	return out
}

// classify maps a wazero error to the host's errors. A limit the session
// enforced is reported as that limit, whatever the guest did after.
func classify(ctx context.Context, st *state, phase string, err error) error {
	if st.failure != nil {
		return st.failure
	}
	if exit, ok := errors.AsType[*sys.ExitError](err); ok {
		switch exit.ExitCode() {
		case sys.ExitCodeDeadlineExceeded:
			return fmt.Errorf("%w: %s did not finish within the limit", ErrTimeout, phase)
		case sys.ExitCodeContextCanceled:
			return fmt.Errorf("function: %s canceled: %w", phase, ctx.Err())
		}
		return fmt.Errorf("%w: %s exited with code %d", ErrTrap, phase, exit.ExitCode())
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("%w: %s did not finish within the limit", ErrTimeout, phase)
	}
	return fmt.Errorf("%w: %s: %w", ErrTrap, phase, err)
}

// ─────────────────────────────────────────────────────────────────────────
// The import
// ─────────────────────────────────────────────────────────────────────────

type stateKey struct{}

// state is one invocation's side of the import: the session, a reply held
// for collection, the log, and the error that ended the run.
type state struct {
	session  *protocol.Session
	pending  []byte
	collects int // calls that collected a held reply
	log      cappedLog
	failure  error
}

// fail records the error that ends the invocation and stops the guest.
// wazero turns the panic into the error the export's Call returns.
func (st *state) fail(err error) {
	if st.failure == nil {
		st.failure = err
	}
	panic(err)
}

// hostCall implements the import:
//
//	call(req_ptr, req_len, resp_ptr, resp_cap) -> i64
//
// With req_len > 0 it hands the HostCall at req_ptr to the session and writes
// the encoded HostReply at resp_ptr, returning its length. When the reply does
// not fit in resp_cap, it keeps the reply and returns minus its length; a call
// with req_len 0 then writes the kept reply.
func hostCall(ctx context.Context, mod api.Module, stack []uint64) {
	st, ok := ctx.Value(stateKey{}).(*state)
	if !ok {
		panic(fmt.Errorf("%w: host call outside an invocation", ErrABI))
	}
	reqPtr, reqLen := api.DecodeU32(stack[0]), api.DecodeU32(stack[1])
	respPtr, respCap := api.DecodeU32(stack[2]), api.DecodeU32(stack[3])

	// Requests and collections share the budget. Check it before either
	// path can advance the session or deliver a held reply.
	if lim := st.session.Limits().MaxHostCalls; st.session.Calls+st.collects >= lim {
		st.fail(fmt.Errorf("%w: more than %d calls", ErrHostCallLimit, lim))
	}

	var reply []byte
	if reqLen == 0 {
		st.collects++
		if st.pending == nil {
			st.fail(fmt.Errorf("%w: collected a reply when none was held", ErrABI))
		}
		reply = st.pending
	} else {
		// The session checks the size too; checking here first means an
		// oversized call is never copied out of guest memory.
		if int(reqLen) > st.session.Limits().MaxCallBytes {
			st.fail(fmt.Errorf("%w: %d bytes, limit %d", ErrCallTooLarge, reqLen, st.session.Limits().MaxCallBytes))
		}
		raw, ok := mod.Memory().Read(reqPtr, reqLen)
		if !ok {
			st.fail(fmt.Errorf("%w: request outside memory", ErrABI))
		}
		enc, err := st.session.Handle(ctx, raw)
		if err != nil {
			st.fail(err)
		}
		reply = enc
	}

	if len(reply) > int(respCap) {
		st.pending = reply
		stack[0] = api.EncodeI64(-int64(len(reply)))
		return
	}
	st.pending = nil
	if len(reply) > 0 && !mod.Memory().Write(respPtr, reply) {
		st.fail(fmt.Errorf("%w: reply buffer outside memory", ErrABI))
	}
	stack[0] = api.EncodeI64(int64(len(reply)))
}

// cappedLog keeps log output up to max bytes and drops the rest.
type cappedLog struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (l *cappedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	room := l.max - l.buf.Len()
	if room <= 0 {
		l.truncated = l.truncated || len(p) > 0
		return len(p), nil
	}
	if len(p) > room {
		l.buf.Write(p[:room])
		l.truncated = true
		return len(p), nil
	}
	l.buf.Write(p)
	return len(p), nil
}

// Full reports that the log dropped output for want of room.
func (l *cappedLog) Full() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.truncated
}

func (l *cappedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}
