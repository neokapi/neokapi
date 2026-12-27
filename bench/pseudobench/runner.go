package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// NoSuccessfulFilesError reports an experiment in which the engine produced no
// successful file. Such a run measures the time the engine took to do nothing,
// so it is not a result: runEngines turns it into a failed run, and main exits
// without writing the dataset.
type NoSuccessfulFilesError struct {
	Engine    string
	Attempted int
}

func (e *NoSuccessfulFilesError) Error() string {
	return fmt.Sprintf("%s: 0 of %d files succeeded; the run produced nothing to publish", e.Engine, e.Attempted)
}

// runBenchmarks executes the mixed experiment for all engines.
func runBenchmarks(cfg *Config) (report *Report, err error) {
	scratch, err := newScratchDir()
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, scratch.remove()) }()

	engines := buildEngines(cfg, scratch)
	if len(engines) == 0 {
		return nil, errors.New("no engines available")
	}

	return runEngines(engines, cfg)
}

// runEngines runs one experiment per engine and assembles the report. An
// engine whose experiment produced no successful file fails the whole run:
// the error names the engine, and no report is returned, so nothing reaches
// the dataset.
func runEngines(engines []Engine, cfg *Config) (*Report, error) {
	report := &Report{
		Metadata: collectMetadata(),
	}

	for _, engine := range engines {
		fmt.Printf("\n=== %s ===\n", engine.Name())

		result, err := runExperiment(engine, cfg)
		if err != nil {
			fmt.Printf("  ERROR: %v\n", err)
			var none *NoSuccessfulFilesError
			if errors.As(err, &none) {
				return nil, err
			}
			continue
		}

		report.Experiments = append(report.Experiments, *result)

		successCount := 0
		for _, fr := range result.FileResults {
			if fr.Success {
				successCount++
			}
		}
		fmt.Printf("  Result: %.0fms median, %d/%d files OK\n",
			result.WallTimeMs.Median, successCount, len(result.FileResults))
	}

	return report, nil
}

// runExperiment runs warmup + measurement iterations for one engine.
func runExperiment(engine Engine, cfg *Config) (*ExperimentResult, error) {
	ctx := context.Background()

	// Warmup
	for i := range cfg.Warmup {
		fmt.Printf("  warmup %d/%d...\n", i+1, cfg.Warmup)
		tmpDir, err := os.MkdirTemp("", "pseudobench-warmup-*")
		if err != nil {
			return nil, err
		}
		_, _, _ = engine.ProcessBatch(ctx, cfg.Fixtures, "", tmpDir, "")
		os.RemoveAll(tmpDir)
	}

	// Measurement iterations
	var wallTimes, peakRSSs []float64
	var lastFileResults []FileResult

	// Prepare trace file path for the final iteration.
	var traceFile string
	if cfg.TraceDir != "" {
		if err := os.MkdirAll(cfg.TraceDir, 0o755); err != nil {
			return nil, fmt.Errorf("create trace dir: %w", err)
		}
		traceFile = filepath.Join(cfg.TraceDir, engine.Name()+"-trace.json")
	}

	for i := range cfg.Iterations {
		fmt.Printf("  iteration %d/%d...", i+1, cfg.Iterations)

		// Use a temp dir for all iterations except the last.
		var outputDir string
		isLast := i == cfg.Iterations-1
		if isLast {
			outputDir = filepath.Join(cfg.OutputDir, engine.Name())
			if err := os.MkdirAll(outputDir, 0o755); err != nil {
				return nil, fmt.Errorf("create output dir: %w", err)
			}
		} else {
			tmpDir, err := os.MkdirTemp("", "pseudobench-iter-*")
			if err != nil {
				return nil, err
			}
			defer os.RemoveAll(tmpDir)
			outputDir = tmpDir
		}

		// Only capture trace on the final iteration.
		iterTraceFile := ""
		if isLast {
			iterTraceFile = traceFile
		}

		result, fileResults, err := engine.ProcessBatch(ctx, cfg.Fixtures, "", outputDir, iterTraceFile)
		if err != nil {
			fmt.Printf(" ERROR: %v\n", err)
			// Record the error but continue with other iterations.
			lastFileResults = fileResults
			continue
		}

		wallTimes = append(wallTimes, float64(result.WallTime.Microseconds())/1000.0)
		peakRSSs = append(peakRSSs, float64(result.PeakRSSKB))
		lastFileResults = fileResults

		fmt.Printf(" %.0fms\n", float64(result.WallTime.Microseconds())/1000.0)
	}

	if len(wallTimes) == 0 {
		return nil, &NoSuccessfulFilesError{Engine: engine.Name(), Attempted: len(cfg.Fixtures)}
	}

	exp := &ExperimentResult{
		Engine:      engine.Name(),
		Version:     engine.Version(),
		Iterations:  len(wallTimes),
		WallTimeMs:  computeStats(wallTimes),
		PeakRssKB:   computeStats(peakRSSs),
		FileResults: lastFileResults,
	}

	// Aggregate verification stats from the last iteration's per-file
	// results. FilesUnverified counts fixtures whose output exists but
	// has zero pseudo-translated runes despite the input containing
	// letters. That is a strong signal the engine short-circuited pseudo or
	// dropped translatable content. Surfaced in the report so a "fast"
	// engine that does nothing useful is visibly distinct from a "fast"
	// engine that actually pseudo-translates.
	exp.FilesAttempted = len(lastFileResults)
	for _, fr := range lastFileResults {
		if fr.Success {
			exp.FilesSucceeded++
		}
		if fr.Verified {
			exp.FilesVerified++
		} else if fr.Success && fr.PseudoChars == 0 && fr.VerifyNote != "" {
			exp.FilesUnverified++
		}
		exp.TotalPseudoChars += fr.PseudoChars
	}
	fmt.Printf("  verified: %d/%d files have pseudo content (%d total runes)\n",
		exp.FilesVerified, exp.FilesAttempted, exp.TotalPseudoChars)
	if exp.FilesUnverified > 0 {
		fmt.Printf("  ⚠ %d files succeeded but produced zero pseudo runes\n", exp.FilesUnverified)
	}
	// FilesUnverified draws the line between a fast engine and a fast engine
	// that did nothing for the files it wrote. An engine that wrote nothing at
	// all is the case below that line: its timing describes no work, so the
	// experiment is not a result.
	if exp.FilesSucceeded == 0 {
		return nil, &NoSuccessfulFilesError{Engine: engine.Name(), Attempted: exp.FilesAttempted}
	}

	// Parse batch trace JSON if trace was captured.
	if traceFile != "" {
		data, err := os.ReadFile(traceFile)
		if err == nil {
			var bt BatchTrace
			if json.Unmarshal(data, &bt) == nil && len(bt.FileTraces) > 0 {
				exp.BatchTrace = &bt
				fmt.Printf("  batch trace: %d files, %d lanes\n", len(bt.FileTraces), bt.Concurrency)
			}
		}
	}

	// Per-file trace pass: run each file individually to get per-file timing.
	if fp, ok := engine.(FileProcessor); ok {
		fmt.Print("  per-file trace...")
		timings := runFileTrace(ctx, fp, cfg)
		exp.FileTimings = timings
		fmt.Printf(" %d files\n", len(timings))
	}

	return exp, nil
}

// runFileTrace processes each file individually to collect per-file timing.
func runFileTrace(ctx context.Context, fp FileProcessor, cfg *Config) []FileTiming {
	tmpDir, err := os.MkdirTemp("", "pseudobench-trace-*")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(tmpDir)

	traceStart := time.Now()
	var timings []FileTiming

	for _, f := range cfg.Fixtures {
		sizeBytes := f.SizeBytes
		if sizeBytes == 0 {
			if info, serr := os.Stat(f.SourcePath); serr == nil {
				sizeBytes = info.Size()
			}
		}

		fileStart := time.Since(traceStart)
		result, err := fp.ProcessFile(ctx, f, "", tmpDir)
		fileEnd := time.Since(traceStart)

		ft := FileTiming{
			Name:      f.Name,
			Format:    f.Format,
			Category:  f.Category,
			SizeBytes: sizeBytes,
			StartMs:   float64(fileStart.Microseconds()) / 1000.0,
			EndMs:     float64(fileEnd.Microseconds()) / 1000.0,
		}

		if err != nil {
			ft.Success = false
			ft.Error = scrubPaths(err.Error())
			ft.WallMs = ft.EndMs - ft.StartMs
		} else {
			ft.Success = true
			ft.WallMs = float64(result.WallTime.Microseconds()) / 1000.0
			ft.PeakRssKB = result.PeakRSSKB
			ft.UserCPUMs = float64(result.UserCPU.Microseconds()) / 1000.0
			ft.SysCPUMs = float64(result.SystemCPU.Microseconds()) / 1000.0
			ft.BlockCount = result.BlockCount
		}

		timings = append(timings, ft)
	}

	return timings
}

// buildEngines returns the engines the configuration names. The bench runs
// the native kapi engine; the bridge-comparison engines live with the parity
// suite in the okapi-bridge repository.
func buildEngines(cfg *Config, scratch scratchDir) []Engine {
	var engines []Engine
	if cfg.KapiBin != "" {
		engines = append(engines, &KapiNativeEngine{
			BinaryPath: cfg.KapiBin,
			VersionStr: detectVersion(scratch, cfg.KapiBin),
			Scratch:    scratch,
		})
	}
	return engines
}

func collectMetadata() Metadata {
	return Metadata{
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Platform:  fmt.Sprintf("%s/%s", osName(), archName()),
		GoVersion: goVersion(),
		CPUModel:  cpuModel(),
		CPUCores:  cpuCores(),
		MemoryGB:  memoryGB(),
	}
}

func printSummary(report *Report) {
	fmt.Println("\n--- Summary ---")
	fmt.Printf("Platform: %s | CPU: %s (%d cores) | Memory: %.0fGB\n",
		report.Metadata.Platform, report.Metadata.CPUModel,
		report.Metadata.CPUCores, report.Metadata.MemoryGB)

	for _, exp := range report.Experiments {
		successCount := 0
		for _, fr := range exp.FileResults {
			if fr.Success {
				successCount++
			}
		}
		fmt.Printf("  %-20s %s  %3d/%d files  %.0fms median  %.0fKB peak RSS",
			exp.Engine, exp.Version, successCount, len(exp.FileResults),
			exp.WallTimeMs.Median, exp.PeakRssKB.Max)
		fmt.Println()
	}
}
