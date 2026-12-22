package function

import (
	"bytes"
	"context"
	"io"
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

	"github.com/neokapi/neokapi/core/function/protocol"
	"github.com/neokapi/neokapi/core/model"
	contentv1 "github.com/neokapi/neokapi/core/proto/content/v1"
	functionv1 "github.com/neokapi/neokapi/core/proto/function/v1"
)

// Modules are built once per test binary with the toolchain running the
// tests: mainline Go, GOOS=wasip1, as a reactor.
var (
	buildOnce   sync.Once
	buildDir    string
	buildErr    error
	moduleCache *CompilationCache
	compileMu   sync.Mutex
)

const (
	exampleModule = "names"
	hostileModule = "hostile"
	commandModule = "command"
)

func buildModules(t *testing.T) {
	t.Helper()
	buildOnce.Do(func() {
		buildDir, buildErr = os.MkdirTemp("", "function-modules-")
		if buildErr != nil {
			return
		}
		builds := []struct {
			name, pkg string
			reactor   bool
		}{
			{exampleModule, "../../examples/functions/names", true},
			{hostileModule, "./testdata/hostile", true},
			{commandModule, "./testdata/hostile", false},
		}
		for _, b := range builds {
			args := []string{"build", "-trimpath"}
			if b.reactor {
				args = append(args, "-buildmode=c-shared")
			}
			args = append(args, "-o", filepath.Join(buildDir, b.name+".wasm"), b.pkg)
			cmd := exec.Command("go", args...)
			cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")
			if out, err := cmd.CombinedOutput(); err != nil {
				buildErr = &buildError{pkg: b.pkg, out: string(out), err: err}
				return
			}
		}
		moduleCache, buildErr = NewCompilationCache("")
	})
	require.NoError(t, buildErr)
}

type buildError struct {
	pkg, out string
	err      error
}

func (e *buildError) Error() string { return "build " + e.pkg + ": " + e.err.Error() + "\n" + e.out }

func TestMain(m *testing.M) {
	code := m.Run()
	if moduleCache != nil {
		_ = moduleCache.Close(context.Background())
	}
	if buildDir != "" {
		_ = os.RemoveAll(buildDir)
	}
	os.Exit(code)
}

func compile(t *testing.T, limits Limits, name string) *Module {
	t.Helper()
	buildModules(t)
	ctx := context.Background()
	// Share only the compiled code. Each test owns its runtime and limits.
	rt, err := NewRuntime(ctx, limits, WithCompilationCache(moduleCache))
	require.NoError(t, err)
	t.Cleanup(func() { _ = rt.Close(ctx) })
	wasm, err := os.ReadFile(filepath.Join(buildDir, name+".wasm"))
	require.NoError(t, err)
	// Concurrent misses can each compile the same Go module. Let the
	// first compile populate the cache before the other tests look it up.
	compileMu.Lock()
	mod, err := rt.Compile(ctx, wasm)
	compileMu.Unlock()
	require.NoError(t, err)
	return mod
}

func part(b *model.Block) *model.Part { return &model.Part{Type: model.PartBlock, Resource: b} }

func textBlock(id, name string, runs ...model.Run) *model.Part {
	b := &model.Block{ID: id, Name: name, Translatable: true}
	b.SetSourceRuns(runs)
	return part(b)
}

func parts(p ...*model.Part) protocol.BlockSource { return PartsSource(p) }

func TestExampleCheckFunction(t *testing.T) {
	t.Parallel()
	mod := compile(t, Limits{}, exampleModule)

	plural := &model.PluralRun{Pivot: "n", Forms: map[model.PluralForm][]model.Run{
		model.PluralOne:   {model.Run{Text: &model.TextRun{Text: "one NeoKapi project"}}},
		model.PluralOther: {model.Run{Text: &model.TextRun{Text: "# neokapi projects"}}},
	}}
	findings, inv, err := mod.Check(context.Background(), CheckCall{
		Function:     "names",
		Config:       map[string]string{"names": "neokapi"},
		SourceLocale: "en",
		Blocks: parts(
			textBlock("b1", "", model.Run{Text: &model.TextRun{Text: "Install NeoKapi, then "}},
				model.Run{Ph: &model.PlaceholderRun{ID: "1", Data: "{NEOKAPI}"}},
				model.Run{Text: &model.TextRun{Text: "run neokapi."}}),
			textBlock("b2", "", model.Run{Text: &model.TextRun{Text: "Nothing to see."}}),
			textBlock("b3", "", model.Run{Plural: plural}),
		),
	})
	require.NoError(t, err, "log:\n%s", logOf(inv))
	require.Len(t, findings, 2)

	f := findings[0]
	assert.Equal(t, "b1", f.BlockID)
	assert.Empty(t, f.Locale)
	assert.Equal(t, "names", f.Finding.Check)
	assert.Equal(t, "names", f.Finding.Category)
	assert.True(t, f.Finding.Fails)
	assert.Equal(t, "NeoKapi", f.Finding.OriginalText)
	assert.Equal(t, "neokapi", f.Finding.Suggestion)
	assert.Equal(t, model.Anchor{
		Kind:  model.AnchorRange,
		Start: model.RunPos{Run: 0, Offset: 8},
		End:   model.RunPos{Run: 0, Offset: 15},
	}, f.Finding.Position)

	g := findings[1]
	assert.Equal(t, "b3", g.BlockID)
	assert.Equal(t, model.RunPath{
		{Kind: model.StepIndex, Index: 0},
		{Kind: model.StepPlural, PluralForm: model.PluralOne},
	}, g.Finding.Position.Path)

	assert.Contains(t, inv.Log, "INFO checked 3 blocks for 1 names")
	assert.Equal(t, 4, inv.Session.Calls, "get input, log, emit findings, set output")
	assert.Equal(t, 1, inv.Session.Batches, "three small blocks arrive inline")
	t.Logf("invocation took %s, %s on a CPU (known: %t)", inv.Duration, inv.CPUTime, inv.CPUTimeKnown)
}

// TestModulesRunConcurrently runs without t.Parallel. Each invocation's time
// limit is wall-clock and starts before the module is instantiated, so time
// spent waiting for a CPU counts against it. Beside this package's other
// tests, which run guests that spin and flood, eight start-ups under -race
// on one CPU can use the whole default limit waiting. Run alone, they
// compete only with each other.
func TestModulesRunConcurrently(t *testing.T) {
	mod := compile(t, Limits{}, hostileModule)
	var wg sync.WaitGroup
	errs := make([]error, 8)
	took := make([]time.Duration, len(errs))
	for i := range errs {
		wg.Go(func() {
			found, inv, err := mod.Check(context.Background(), CheckCall{
				Config: map[string]string{"mode": "echo"},
				Blocks: parts(textBlock("b", "call", model.Run{Text: &model.TextRun{Text: "x"}})),
			})
			if inv != nil {
				took[i] = inv.Duration
			}
			if err == nil && (len(found) != 1 || found[0].Finding.Message != "call") {
				err = assert.AnError
			}
			errs[i] = err
		})
	}
	wg.Wait()
	for i, err := range errs {
		require.NoError(t, err, "invocation %d took %s", i, took[i])
	}
	t.Logf("invocations took %v", took)
}

func TestLimitsAndFailures(t *testing.T) {
	t.Parallel()
	two := func() protocol.BlockSource {
		return parts(
			textBlock("b1", "", model.Run{Text: &model.TextRun{Text: "x"}}),
			textBlock("b2", "", model.Run{Text: &model.TextRun{Text: "y"}}),
		)
	}
	cases := []struct {
		mode    string
		limits  Limits
		want    error
		logHas  string
		maxTime time.Duration
	}{
		{mode: "loop", limits: Limits{Timeout: 300 * time.Millisecond}, want: ErrTimeout, maxTime: 5 * time.Second},
		{mode: "alloc", limits: Limits{MemoryPages: 512}, want: ErrTrap, logHas: "out of memory"},
		{mode: "big", limits: Limits{Session: protocol.Limits{MaxCallBytes: 256 << 10}}, want: ErrCallTooLarge},
		{mode: "logflood", limits: Limits{Session: protocol.Limits{MaxHostCalls: 1000}}, want: ErrHostCallLimit},
		{mode: "blobflood", limits: Limits{Session: protocol.Limits{MaxBlobBytes: 1 << 20}}, want: ErrBlobLimit},
		{mode: "findingflood", limits: Limits{Session: protocol.Limits{MaxFindings: 1000}}, want: ErrFindingLimit},
		{mode: "findingfat", limits: Limits{Session: protocol.Limits{MaxFindingBytes: 1 << 20}}, want: ErrFindingLimit},
		{mode: "blobmany", want: ErrBlobLimit},
		{mode: "exit", want: ErrTrap},
		{mode: "panic", want: ErrFunction},
		{mode: "error", want: ErrFunction},
		{mode: "stray", want: ErrABI},
		{mode: "ahead", limits: Limits{Session: protocol.Limits{BatchBlocks: 1}}, want: ErrABI},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			mod := compile(t, tc.limits, hostileModule)
			start := time.Now()
			found, inv, err := mod.Check(context.Background(), CheckCall{
				Config: map[string]string{"mode": tc.mode},
				Blocks: two(),
				Blobs:  protocol.NewMemoryBlobs(),
			})
			require.ErrorIs(t, err, tc.want, "log:\n%s", logOf(inv))
			if tc.limits.Session.MaxFindings > 0 {
				assert.LessOrEqual(t, len(found), tc.limits.Session.MaxFindings, "the host kept no more findings than the cap")
			}
			if tc.logHas != "" {
				assert.Contains(t, logOf(inv), tc.logHas)
			}
			if tc.maxTime > 0 {
				assert.Less(t, time.Since(start), tc.maxTime)
			}
		})
	}
}

// generated streams n blocks, each named with size bytes, built as they are
// asked for so the host holds none of them either.
type generated struct {
	n, size, next int
}

func (g *generated) Next(context.Context) (*contentv1.ContentBlock, error) {
	if g.next >= g.n {
		return nil, io.EOF
	}
	g.next++
	return &contentv1.ContentBlock{Id: "b" + strconv.Itoa(g.next), Name: strings.Repeat("n", g.size)}, nil
}

// A timeout reports the wall-clock time and the CPU time the run got, so an
// author can tell a run that waited for a CPU from one that was slow.
func TestTimeoutReportsCPUTime(t *testing.T) {
	mod := compile(t, Limits{Timeout: 300 * time.Millisecond}, hostileModule)
	inv, err := mod.Invoke(context.Background(), protocol.Config{
		Request: &functionv1.InvokeRequest{
			AbiVersion: functionv1.AbiVersion_ABI_VERSION_1,
			Config:     map[string]string{"mode": "loop"},
			Kind:       &functionv1.InvokeRequest_Check{Check: &functionv1.CheckRequest{}},
		},
		Blocks: protocol.Slice([]*contentv1.ContentBlock{{Id: "b1"}}),
	})
	require.ErrorIs(t, err, ErrTimeout)
	require.NotNil(t, inv)
	assert.Contains(t, err.Error(), "wall clock")
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		assert.False(t, inv.CPUTimeKnown)
		return
	}
	require.True(t, inv.CPUTimeKnown)
	assert.Contains(t, err.Error(), "on a CPU")
	assert.Positive(t, inv.CPUTime)
	assert.LessOrEqual(t, inv.CPUTime, inv.Duration)
	t.Logf("%s; wall %s, CPU %s", err, inv.Duration, inv.CPUTime)
}

func TestStreamingKeepsMemoryUnderTheCap(t *testing.T) {
	t.Parallel()
	// 96 MiB of blocks through a module capped at 32 MiB of memory.
	const blocks, size = 12_288, 8 << 10
	limits := Limits{MemoryPages: 512, Timeout: 60 * time.Second}

	t.Run("streaming", func(t *testing.T) {
		t.Parallel()
		mod := compile(t, limits, hostileModule)
		found, inv, err := mod.Check(context.Background(), CheckCall{
			Config: map[string]string{"mode": "count"},
			Blocks: &generated{n: blocks, size: size},
		})
		require.NoError(t, err, "log:\n%s", logOf(inv))
		require.Len(t, found, 1)
		assert.Equal(t, strconv.Itoa(blocks)+" "+strconv.Itoa(blocks*size), found[0].Finding.Message)
		assert.Greater(t, inv.Session.Batches, 90, "1 MiB batches")
		t.Logf("%d blocks in %d batches, %d calls, %s", blocks, inv.Session.Batches, inv.Session.Calls, inv.Duration)
	})
	t.Run("hoarding", func(t *testing.T) {
		t.Parallel()
		mod := compile(t, limits, hostileModule)
		_, inv, err := mod.Check(context.Background(), CheckCall{
			Config: map[string]string{"mode": "hoard"},
			Blocks: &generated{n: blocks, size: size},
		})
		require.ErrorIs(t, err, ErrTrap, "log:\n%s", logOf(inv))
		assert.Contains(t, logOf(inv), "out of memory")
	})
}

func TestInvokeWithinLowersLimits(t *testing.T) {
	t.Parallel()
	mod := compile(t, Limits{Timeout: 30 * time.Second}, hostileModule)
	call := func(mode string) protocol.Config {
		return protocol.Config{
			Request: &functionv1.InvokeRequest{
				AbiVersion: functionv1.AbiVersion_ABI_VERSION_1,
				Config:     map[string]string{"mode": mode},
				Kind:       &functionv1.InvokeRequest_Check{Check: &functionv1.CheckRequest{}},
			},
			Blocks: protocol.Slice([]*contentv1.ContentBlock{{Id: "b1"}, {Id: "b2"}}),
		}
	}

	start := time.Now()
	_, err := mod.InvokeWithin(context.Background(), call("loop"), Limits{Timeout: 200 * time.Millisecond})
	require.ErrorIs(t, err, ErrTimeout)
	assert.Less(t, time.Since(start), 20*time.Second, "the lower timeout applies, not the runtime's")

	_, err = mod.InvokeWithin(context.Background(), call("echo"), Limits{Session: protocol.Limits{MaxFindings: 1}})
	require.ErrorIs(t, err, ErrFindingLimit)

	// GetInput needs a second call to collect its oversized reply.
	// EmitFindings and SetOutput bring the total to four calls.
	for _, limit := range []int{1, 2, 3, 4} {
		cfg := call("echo")
		cfg.Blocks = parts(textBlock("b", "named", model.Run{Text: &model.TextRun{Text: strings.Repeat("a", 200<<10)}}))
		var emitted bool
		cfg.OnFindings = func([]*functionv1.Finding) error {
			emitted = true
			return nil
		}
		inv, err := mod.InvokeWithin(context.Background(), cfg, Limits{Session: protocol.Limits{MaxHostCalls: limit}})
		assert.Equal(t, limit >= 3, emitted, "limit %d", limit)
		if limit < 4 {
			require.ErrorIs(t, err, ErrHostCallLimit, "limit %d", limit)
			assert.Nil(t, inv.Session.Output)
			continue
		}
		require.NoError(t, err)
		assert.Equal(t, limit, inv.Session.Calls+inv.Collects)
	}

	got := lowerLimits(mod.r.limits, Limits{Timeout: time.Hour, MaxLogBytes: 10, Session: protocol.Limits{MaxHostCalls: 1 << 30}})
	assert.Equal(t, 30*time.Second, got.Timeout, "a higher timeout is not granted")
	assert.Equal(t, 10, got.MaxLogBytes)
	assert.Equal(t, 10_000, got.Session.MaxHostCalls, "a higher call budget is not granted")
}

func TestBlobsByHandle(t *testing.T) {
	t.Parallel()
	mod := compile(t, Limits{}, hostileModule)
	store := protocol.NewMemoryBlobs()
	data := []byte(strings.Repeat("abcdefgh", 40<<10)) // 320 KiB, several chunks each way
	in := store.Put("text/plain", data)

	_, inv, err := mod.Check(context.Background(), CheckCall{
		Config: map[string]string{"mode": "blobcopy"},
		Inputs: map[string]*functionv1.Blob{"in": in},
		Blobs:  store,
	})
	require.NoError(t, err, "log:\n%s", logOf(inv))
	out, ok := inv.Session.Emitted["out"]
	require.True(t, ok)
	assert.Equal(t, "text/plain", out.GetMediaType())
	assert.EqualValues(t, len(data), out.GetSize())
	got, ok := store.Bytes(out.GetHandle())
	require.True(t, ok)
	assert.Equal(t, bytes.ToUpper(data), got)
}

func TestLogIsCappedAndCapturesStdio(t *testing.T) {
	t.Parallel()
	t.Run("capped", func(t *testing.T) {
		t.Parallel()
		// The flood writes about 60 times the cap. Lines past the cap are
		// dropped without ending the run, and the host's refusal of the first
		// dropped line stops the SDK sending more.
		mod := compile(t, Limits{MaxLogBytes: 1024, Timeout: 30 * time.Second}, hostileModule)
		_, inv, err := mod.Check(context.Background(), CheckCall{Config: map[string]string{"mode": "logflood"}})
		require.NoError(t, err, "%d calls in %s", inv.Session.Calls, inv.Duration)
		t.Logf("%d calls in %s", inv.Session.Calls, inv.Duration)
		assert.True(t, inv.LogTruncated)
		assert.Len(t, inv.Log, 1024)
		assert.True(t, strings.HasPrefix(inv.Log, "INFO line 0\nINFO line 1\n"), "the log keeps the first lines")
		assert.Less(t, inv.Session.Calls, 200, "the lines up to the first one the log dropped, then the request and the response")
	})
	t.Run("stdio", func(t *testing.T) {
		t.Parallel()
		mod := compile(t, Limits{}, hostileModule)
		_, inv, err := mod.Check(context.Background(), CheckCall{Config: map[string]string{"mode": "stdout"}})
		require.NoError(t, err)
		assert.Contains(t, inv.Log, "to stdout\n")
		assert.Contains(t, inv.Log, "to stderr\n")
	})
}

func TestLargeBatchCrossesThroughHeldReply(t *testing.T) {
	t.Parallel()
	// The SDK's first reply buffer is 64 KiB, so a 200 KiB first batch
	// reaches the guest through the held-reply path.
	mod := compile(t, Limits{}, hostileModule)
	found, inv, err := mod.Check(context.Background(), CheckCall{
		Config: map[string]string{"mode": "echo"},
		Blocks: parts(textBlock("b", "named", model.Run{Text: &model.TextRun{Text: strings.Repeat("a", 200<<10)}})),
	})
	require.NoError(t, err, "log:\n%s", logOf(inv))
	require.Len(t, found, 1)
	assert.Equal(t, "named", found[0].Finding.Message)
	assert.Equal(t, 3, inv.Session.Calls, "get input, emit findings, set output")
	assert.Equal(t, 1, inv.Collects, "the first batch did not fit the guest's buffer")
}
func TestCompileRefusesModulesOutsideTheABI(t *testing.T) {
	t.Parallel()
	buildModules(t)
	ctx := context.Background()
	rt, err := NewRuntime(ctx, Limits{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = rt.Close(ctx) })

	t.Run("no export", func(t *testing.T) {
		_, err := rt.Compile(ctx, []byte("\x00asm\x01\x00\x00\x00"))
		require.ErrorIs(t, err, ErrABI)
	})
	t.Run("command", func(t *testing.T) {
		wasm, err := os.ReadFile(filepath.Join(buildDir, commandModule+".wasm"))
		require.NoError(t, err)
		_, err = rt.Compile(ctx, wasm)
		require.ErrorIs(t, err, ErrABI)
		assert.ErrorContains(t, err, "reactor")
	})
	t.Run("foreign import", func(t *testing.T) {
		_, err := rt.Compile(ctx, foreignImportModule())
		require.ErrorIs(t, err, ErrABI)
		assert.ErrorContains(t, err, "env.secret")
	})
}

// foreignImportModule is a module that exports the function export and also
// imports env.secret, a function this host does not provide.
func foreignImportModule() []byte {
	return []byte{
		0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00,
		// type section: () -> i32
		0x01, 0x05, 0x01, 0x60, 0x00, 0x01, 0x7f,
		// import section: env.secret, type 0
		0x02, 0x0e, 0x01, 0x03, 'e', 'n', 'v', 0x06, 's', 'e', 'c', 'r', 'e', 't', 0x00, 0x00,
		// function section: one function of type 0
		0x03, 0x02, 0x01, 0x00,
		// export section: kapi_function_v1_invoke = func 1
		0x07, 0x1b, 0x01, 0x17,
		'k', 'a', 'p', 'i', '_', 'f', 'u', 'n', 'c', 't', 'i', 'o', 'n', '_', 'v', '1', '_', 'i', 'n', 'v', 'o', 'k', 'e',
		0x00, 0x01,
		// code section: i32.const 0, end
		0x0a, 0x06, 0x01, 0x04, 0x00, 0x41, 0x00, 0x0b,
	}
}

func TestABIVersionMismatch(t *testing.T) {
	t.Parallel()
	mod := compile(t, Limits{}, hostileModule)
	_, err := mod.Invoke(context.Background(), protocol.Config{
		Request: &functionv1.InvokeRequest{
			Kind: &functionv1.InvokeRequest_Check{Check: &functionv1.CheckRequest{}},
		},
	})
	require.ErrorIs(t, err, ErrFunction)
	assert.ErrorContains(t, err, "ABI version 1")
}

func logOf(inv *Invocation) string {
	if inv == nil {
		return ""
	}
	return inv.Log
}

func TestConcurrentRuntimeAndDiskCache(t *testing.T) {
	t.Parallel()
	// Each process reads wazero's version once. Start with a fresh copy
	// even when another test has already opened a runtime or disk cache.
	const child = "KAPI_TEST_CONCURRENT_WAZERO_INIT"
	if os.Getenv(child) == "" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestConcurrentRuntimeAndDiskCache$")
		cmd.Env = append(os.Environ(), child+"=1")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		return
	}

	ctx := t.Context()
	dir := t.TempDir()
	var wg sync.WaitGroup
	wg.Go(func() {
		rt, err := NewRuntime(ctx, Limits{})
		if assert.NoError(t, err) {
			assert.NoError(t, rt.Close(ctx))
		}
	})
	cache, err := NewCompilationCache(dir)
	if assert.NoError(t, err) {
		assert.NoError(t, cache.Close(ctx))
	}
	wg.Wait()
}

func TestCompilationCacheInADirectory(t *testing.T) {
	buildModules(t)
	ctx := context.Background()
	wasm, err := os.ReadFile(filepath.Join(buildDir, exampleModule+".wasm"))
	require.NoError(t, err)
	dir := t.TempDir()

	compileAndRun := func() {
		t.Helper()
		cache, err := NewCompilationCache(dir)
		require.NoError(t, err)
		defer func() { require.NoError(t, cache.Close(ctx)) }()
		rt, err := NewRuntime(ctx, Limits{}, WithCompilationCache(cache))
		require.NoError(t, err)
		defer func() { _ = rt.Close(ctx) }()
		mod, err := rt.Compile(ctx, wasm)
		require.NoError(t, err)
		findings, inv, err := mod.Check(ctx, CheckCall{
			Function:     "names",
			Config:       map[string]string{"names": "neokapi"},
			SourceLocale: "en",
			Blocks:       parts(textBlock("b1", "", model.Run{Text: &model.TextRun{Text: "Install NeoKapi."}})),
		})
		require.NoError(t, err, "log:\n%s", logOf(inv))
		require.Len(t, findings, 1, "a module compiled through the cache runs")
	}
	// files maps each cached file to its modification time.
	files := func() map[string]time.Time {
		t.Helper()
		out := map[string]time.Time{}
		require.NoError(t, filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			info, err := d.Info()
			if err == nil {
				out[path] = info.ModTime()
			}
			return err
		}))
		return out
	}

	compileAndRun()
	first := files()
	require.NotEmpty(t, first, "the compiled code is kept in the directory")
	// A second cache over the same directory, as after a restart, reads the
	// compiled code back rather than writing it again.
	compileAndRun()
	assert.Equal(t, first, files())
}
