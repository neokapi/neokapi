package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"
)

var ansiRE = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// stripANSI removes ANSI escape codes from a string.
func stripANSI(s string) string { return ansiRE.ReplaceAllString(s, "") }

// inputPathFor returns the absolute path engines should pass to their
// CLI for fixture f. DiscoverFixtures sets SourcePath; legacy callers
// that hand-curate TestFile lists can still pass an inputDir + Name.
func inputPathFor(f TestFile, inputDir string) string {
	if f.SourcePath != "" {
		return f.SourcePath
	}
	return filepath.Join(inputDir, f.Name)
}

// Engine processes a batch of files and returns metrics.
type Engine interface {
	Name() string
	Version() string
	// ProcessBatch processes all files. When traceFile is non-empty, kapi engines
	// pass --trace to capture internal concurrency data.
	ProcessBatch(ctx context.Context, files []TestFile, inputDir, outputDir, traceFile string) (*RunResult, []FileResult, error)
}

// scratchDir is the temporary folder of one benchmark run. It is the home, the
// configuration, the data and the working directory of every kapi process, and
// runBenchmarks removes it when the run ends.
type scratchDir string

// newScratchDir makes the folder with the subfolders that must exist before a
// kapi process starts.
func newScratchDir() (scratchDir, error) {
	root, err := os.MkdirTemp("", "pseudobench-home-*")
	if err != nil {
		return "", fmt.Errorf("make the scratch folder: %w", err)
	}
	s := scratchDir(root)
	for _, dir := range []string{s.cwd(), s.plugins()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", errors.Join(fmt.Errorf("make the scratch folder: %w", err), s.remove())
		}
	}
	return s, nil
}

func (s scratchDir) remove() error { return os.RemoveAll(string(s)) }

// cwd is the empty working directory of every kapi process. Every fixture and
// output path the engines pass is absolute, so the working directory has no
// effect on the result. Outside the repository, the upward search for a project
// finds no kapi.yaml. KAPI_NO_PROJECT=1 in nativeOnlyEnv also turns it off.
func (s scratchDir) cwd() string { return filepath.Join(string(s), "cwd") }

// plugins is the empty folder that kapi looks for plugins in.
func (s scratchDir) plugins() string { return filepath.Join(string(s), "plugins") }

// runProcess executes a command in dir and collects resource usage metrics.
func runProcess(ctx context.Context, dir string, env []string, name string, args ...string) (*RunResult, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Stdout = nil
	var stderrBuf strings.Builder
	cmd.Stderr = &stderrBuf
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}

	start := time.Now()
	runErr := cmd.Run()
	wallTime := time.Since(start)

	var userCPU, sysCPU time.Duration
	var peakRSS int64

	if ps := cmd.ProcessState; ps != nil {
		userCPU = ps.UserTime()
		sysCPU = ps.SystemTime()
		if ru, ok := ps.SysUsage().(*syscall.Rusage); ok {
			peakRSS = ru.Maxrss
			if runtime.GOOS == "darwin" {
				peakRSS /= 1024
			}
		}
	}

	// The timing is returned even on a non-zero exit, because it is a fact
	// either way: the process ran, and how long it took is what this harness
	// exists to record. Discarding it made the caller unable to tell a run that
	// did the work and reported two bad fixtures from one that never started,
	// and kapi now exits non-zero for the former. Three iterations of a
	// 843-file corpus were thrown away over two files, and the engine
	// disappeared from the comparison entirely.
	//
	// Whether the exit code should sink the measurement is the caller's call.
	result := &RunResult{
		WallTime:  wallTime,
		UserCPU:   userCPU,
		SystemCPU: sysCPU,
		PeakRSSKB: peakRSS,
	}
	if runErr != nil {
		if errMsg := stderrBuf.String(); errMsg != "" {
			return result, fmt.Errorf("command %s failed: %w\nstderr: %s", name, runErr, errMsg)
		}
		return result, fmt.Errorf("command %s failed: %w", name, runErr)
	}
	return result, nil
}

// runProcessWithOutput executes a command in dir, captures stdout, and collects
// resource usage metrics.
func runProcessWithOutput(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, *RunResult, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	var stdoutBuf strings.Builder
	cmd.Stdout = &stdoutBuf
	var stderrBuf strings.Builder
	cmd.Stderr = &stderrBuf
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}

	start := time.Now()
	if err := cmd.Run(); err != nil {
		errMsg := stderrBuf.String()
		if errMsg != "" {
			return nil, nil, fmt.Errorf("command %s failed: %w\nstderr: %s", name, err, errMsg)
		}
		return nil, nil, fmt.Errorf("command %s failed: %w", name, err)
	}
	wallTime := time.Since(start)

	var userCPU, sysCPU time.Duration
	var peakRSS int64

	if ps := cmd.ProcessState; ps != nil {
		userCPU = ps.UserTime()
		sysCPU = ps.SystemTime()
		if ru, ok := ps.SysUsage().(*syscall.Rusage); ok {
			peakRSS = ru.Maxrss
			if runtime.GOOS == "darwin" {
				peakRSS /= 1024
			}
		}
	}

	return []byte(stdoutBuf.String()), &RunResult{
		WallTime:  wallTime,
		UserCPU:   userCPU,
		SystemCPU: sysCPU,
		PeakRSSKB: peakRSS,
	}, nil
}

// parseBlockCount extracts the block count from kapi JSON output with --stats.
func parseBlockCount(stdout []byte) int64 {
	var result struct {
		Stats *struct {
			BlockCount int64 `json:"block_count"`
		} `json:"stats"`
	}
	if err := json.Unmarshal(stdout, &result); err != nil || result.Stats == nil {
		return 0
	}
	return result.Stats.BlockCount
}

// --- Kapi Native Engine ---

// KapiNativeEngine runs kapi with no plugins loaded (native formats only).
// It points XDG_DATA_HOME at a scratch dir so no plugin under the user's
// real ~/.local/share/kapi/plugins registers, and the native filter wins
// format dispatch for every supported format.
type KapiNativeEngine struct {
	BinaryPath string
	VersionStr string
	Scratch    scratchDir
}

func (e *KapiNativeEngine) Name() string    { return "kapi-native" }
func (e *KapiNativeEngine) Version() string { return e.VersionStr }

// nativeOnlyEnv suppresses plugin discovery and isolates the run from the
// developer's config, caches, and the repo's dogfood project. This is the full
// dogfooding contract (CLAUDE.md, Makefile $(KAPI_ISO_ENV)). KAPI_PLUGINS_DIR
// points at an empty folder and KAPI_PLUGINS_DIR_ONLY pins discovery to
// exactly that dir, so neither the user's XDG root nor the absolute system
// roots the host also walks can leak a Homebrew plugin into the "kapi-native"
// numbers. Without _ONLY, XDG_DATA_HOME alone leaves the system roots live.
func nativeOnlyEnv(dir scratchDir) []string {
	scratch := string(dir)
	return []string{
		"KAPI_NO_PROJECT=1",
		"KAPI_TELEMETRY=0",
		"KAPI_PLUGINS_DIR_ONLY=1",
		"KAPI_PLUGINS_DIR=" + dir.plugins(),
		"KAPI_CONFIG_DIR=" + filepath.Join(scratch, "config"),
		"KAPI_SERVER_CONFIG_DIR=" + filepath.Join(scratch, "config", "kapi-server"),
		"KAPI_DATA_DIR=" + filepath.Join(scratch, "kapi"),
		"XDG_DATA_HOME=" + scratch,
		"XDG_CACHE_HOME=" + filepath.Join(scratch, "cache"),
		"HOME=" + scratch,
	}
}

func (e *KapiNativeEngine) ProcessBatch(ctx context.Context, files []TestFile, inputDir, outputDir, traceFile string) (*RunResult, []FileResult, error) {
	return runKapiBatch(ctx, e.BinaryPath, files, inputDir, outputDir, traceFile, e.Scratch)
}

// runKapiBatch runs one kapi batch over the fixtures. It runs
// `kapi pseudo-translate <files...> --fail-on-unknown -o <template>`,
// then verifies that every input produced an output file. If kapi exits
// 0 but didn't actually write the expected output (e.g. filter dispatch
// failed and the file was silently dropped), the
// fixture is marked as failed so the timing for that engine isn't
// silently misreported as success. --fail-on-unknown ensures kapi
// itself fails the run on any format-detection skip.
func runKapiBatch(ctx context.Context, binPath string, files []TestFile, inputDir, outputDir, traceFile string, scratch scratchDir) (*RunResult, []FileResult, error) {
	args := []string{"pseudo-translate"}
	fileResults := make([]FileResult, len(files))
	inputs := make([]string, len(files))
	for i, f := range files {
		inputs[i] = inputPathFor(f, inputDir)
		args = append(args, inputs[i])
		fileResults[i] = FileResult{Name: f.Name, Format: f.Format, Success: true}
	}
	// Set when the process exited non-zero but still ran: kept for the record
	// on the files that did not produce output, rather than applied to all.
	var partialErr string

	outputTemplate := filepath.Join(outputDir, "{name}_{lang}{ext}")
	// Don't pass --fail-on-unknown: some engines legitimately can't
	// handle some formats (no native idml/openxml reader), and we want
	// them to skip rather than fail the whole batch. Per-file success
	// is determined post-hoc by checking output existence below. That
	// catches the silent-skip class of bugs without losing engine-wide
	// timing on partial-coverage formats.
	args = append(args, "--target-lang", "qps", "-q", "-o", outputTemplate)
	if traceFile != "" {
		args = append(args, "--trace", traceFile)
	}

	result, err := runProcess(ctx, scratch.cwd(), nativeOnlyEnv(scratch), binPath, args...)
	if err != nil {
		if result == nil {
			// The process could not be started or produced no timing at all.
			// Nothing to salvage.
			for i := range fileResults {
				fileResults[i].Success = false
				fileResults[i].Error = scrubPaths(err.Error())
			}
			return nil, fileResults, err
		}
		// A non-zero exit with a completed run means SOME files failed, not
		// that the run is worthless: kapi reports "2 of 843 file(s) failed"
		// and writes the other 841. Blanket-failing here threw the whole
		// iteration away over two bad fixtures, and with all three iterations
		// discarded the engine reported "all iterations failed" and vanished
		// from the comparison.
		//
		// The per-file output check below is authoritative and already accepts
		// partial coverage; the exit code is recorded rather than obeyed.
		partialErr = scrubPaths(err.Error())
	}

	// Sanity check 1: did each input actually produce an output file?
	// kapi may exit 0 even when a filter silently failed downstream
	// (e.g. bridge can't instantiate okf_json) and the file got
	// skipped via --no-warn. This catches the silent-skip bug class.
	written := collectOutputs(outputDir)
	missing := 0
	for i, in := range inputs {
		if hasOutputFor(written, in) {
			continue
		}
		fileResults[i].Success = false
		fileResults[i].Error = "no output written"
		if partialErr != "" {
			// The run reported why. Better than "no output written" alone,
			// which cannot tell an unreadable fixture from a silent skip.
			fileResults[i].Error = partialErr
		}
		missing++
	}
	// We don't fail the engine when missing > 0. Partial coverage is
	// expected (e.g. native can't handle idml). Per-file Success flags
	// already record exactly which fixtures the engine processed. Only
	// fail if the engine produced literally nothing AND wasn't told it
	// could skip; the runner will continue with the next iteration.
	_ = missing

	// Sanity check 2: does each output ACTUALLY contain pseudo-
	// translated content? kapi may write an output that's byte-identical
	// to the input (engine short-circuited pseudo, filter dropped the
	// translatable units, etc.). Without this check the timing for
	// "I read 5MB and wrote 5MB really fast" looks great but the bench
	// is meaningless. Count SCRIPT_EXT_LATIN destination runes in each
	// output; flag fixtures where input had letters but output has zero
	// pseudo runes.
	for i, in := range inputs {
		if !fileResults[i].Success {
			continue
		}
		outPath := findOutputFor(written, in)
		if outPath == "" {
			continue
		}
		letters := countLetters(in)
		vr, err := verifyPseudoOutput(outPath, letters)
		if err != nil {
			fileResults[i].VerifyNote = err.Error()
			continue
		}
		fileResults[i].PseudoChars = vr.PseudoChars
		fileResults[i].Verified = vr.Verified
		if vr.Reason != "" {
			fileResults[i].VerifyNote = vr.Reason
		}
	}

	result.OutputBytes = sumDirSize(outputDir)
	return result, fileResults, nil
}

// findOutputFor returns the first output path whose basename matches
// the input. Returns "" if none. Used by verifyPseudoOutput to locate
// the bytes to scan.
func findOutputFor(written []string, inputPath string) string {
	base := filepath.Base(inputPath)
	stem := base
	if i := strings.LastIndex(base, "."); i >= 0 {
		stem = base[:i]
	}
	for _, w := range written {
		wb := filepath.Base(w)
		if wb == base {
			return w
		}
		if strings.HasPrefix(wb, stem+"_") || strings.HasPrefix(wb, stem+".") {
			return w
		}
	}
	return ""
}

// collectOutputs returns the set of all files (with absolute paths)
// under outputDir, recursively. Used to verify that an engine actually
// wrote an output for each input fixture.
func collectOutputs(outputDir string) []string {
	var files []string
	_ = filepath.Walk(outputDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		if info.Size() > 0 {
			files = append(files, path)
		}
		return nil
	})
	return files
}

// hasOutputFor returns true if any file in `written` looks like the
// pseudo-translated output of inputPath. kapi's `{name}_{lang}{ext}`
// template can collapse to a directory containing the original
// filename, so we accept any match by basename. Exact path matching
// is too brittle across engines and versions.
func hasOutputFor(written []string, inputPath string) bool {
	base := filepath.Base(inputPath)
	stem := base
	if i := strings.LastIndex(base, "."); i >= 0 {
		stem = base[:i]
	}
	for _, w := range written {
		wb := filepath.Base(w)
		if wb == base {
			return true
		}
		if strings.HasPrefix(wb, stem+"_") || strings.HasPrefix(wb, stem+".") {
			return true
		}
	}
	return false
}

// --- Per-file processing (for timeline trace) ---

// FileProcessor processes a single file. Used for per-file timing trace.
type FileProcessor interface {
	ProcessFile(ctx context.Context, file TestFile, inputDir, outputDir string) (*RunResult, error)
}

func (e *KapiNativeEngine) ProcessFile(ctx context.Context, file TestFile, inputDir, outputDir string) (*RunResult, error) {
	args := []string{"--output-format", "json", "pseudo-translate",
		inputPathFor(file, inputDir), "--target-lang", "qps",
		"--json", "-o", filepath.Join(outputDir, "{name}_{lang}{ext}")}
	stdout, result, err := runProcessWithOutput(ctx, e.Scratch.cwd(), nativeOnlyEnv(e.Scratch), e.BinaryPath, args...)
	if err != nil {
		return nil, err
	}
	result.BlockCount = parseBlockCount(stdout)
	return result, nil
}

func sumDirSize(dir string) int64 {
	var total int64
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	for _, e := range entries {
		if !e.IsDir() {
			info, err := e.Info()
			if err == nil {
				total += info.Size()
			}
		}
	}
	return total
}

// runCommand runs a command and returns stdout as a string.
func runCommand(name string, args ...string) (string, error) {
	out, err := exec.CommandContext(context.Background(), name, args...).Output()
	return string(out), err
}

// runKapi runs a kapi or bridge binary without the developer's plugins and
// configuration (nativeOnlyEnv) and returns stdout as a string.
func runKapi(scratch scratchDir, binPath string, args ...string) (string, error) {
	cmd := exec.CommandContext(context.Background(), binPath, args...)
	cmd.Env = append(os.Environ(), nativeOnlyEnv(scratch)...)
	out, err := cmd.Output()
	return string(out), err
}

// detectVersion tries to get the version string from a binary.
// Both kapi and kapi-okapi-bridge expose a `version` subcommand; the
// bridge prints a bare version string ("0.0.0-dev"), kapi prints JSON
// when given --json. Never invoke the binary with no args. The bridge
// launcher treats that as "start gRPC daemon" and blocks forever.
func detectVersion(scratch scratchDir, binPath string) string {
	// kapi-style first: `binary version --json` → {"version": "..."}
	if out, err := runKapi(scratch, binPath, "version", "--json"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			line = strings.TrimSpace(line)
			if strings.Contains(line, `"version"`) {
				if _, after, ok := strings.Cut(line, ":"); ok {
					v := strings.TrimSpace(after)
					v = strings.Trim(v, `",`)
					if v != "" {
						return v
					}
				}
			}
		}
		// Bridge case: `version --json` ignores the flag and prints the
		// bare string anyway. First non-empty stripped line wins.
		for _, line := range strings.Split(out, "\n") {
			clean := strings.TrimSpace(stripANSI(line))
			if clean != "" && !strings.HasPrefix(clean, "[") {
				return clean
			}
		}
	}

	// Last resort: `binary version` with no flag.
	if out, err := runKapi(scratch, binPath, "version"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			clean := strings.TrimSpace(stripANSI(line))
			if clean != "" && !strings.HasPrefix(clean, "[") {
				return clean
			}
		}
	}

	return filepath.Base(binPath)
}

// scrubPaths removes absolute paths from anything that reaches the committed
// dataset.
//
// The results are checked in, and scripts/check-abs-paths.sh holds every
// tracked file to zero of them: /Users/<name>/... resolves on exactly one
// laptop. Error strings are the way they get in, because a failing engine
// reports the binary and the fixture by full path, and a run where nothing
// fails carries none. So the guard stays quiet until the first bad run and
// then fails a build that looks unrelated.
func scrubPaths(msg string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		msg = strings.ReplaceAll(msg, home, "~")
	}
	return absPathPattern.ReplaceAllString(msg, "<path>")
}

// absPathPattern matches the absolute paths that survive the home-directory
// substitution: a temp dir, a system root, another checkout.
var absPathPattern = regexp.MustCompile(`(?:/(?:Users|home|private|var|tmp|opt)/)[^\s"']*`)
