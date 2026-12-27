package host

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/neokapi/neokapi/core/container"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/core/tool"
)

// containerSkipFormats are entry formats the container binding never processes:
// binary assets (whole-asset localisation, pointless to re-encode inside a
// container) and nested containers (copied verbatim rather than recursed).
var containerSkipFormats = map[string]bool{
	"image": true, "audio": true, "video": true,
	"pdf": true, "archive": true, "mo": true,
}

// runContainer runs a tool over the documents inside an archive (ZIP, TAR or
// TAR.GZ) and writes the archive with the results in their places. It reads one
// entry at a time and never loads the whole archive into memory. Each eligible
// entry runs as a file of its own, with its reader, writer and skeleton, so a
// Word file in the archive round-trips as it does on disk. Every other entry is
// copied through.
//
// An entry that cannot be read is copied through with a warning, or fails the
// run under FailOnUnknown. Any other failure of an entry fails the run. The
// output is staged beside the destination and commits through the file home, as
// a flow's output does.
func (a *App) runContainer(ctx context.Context, cfg ToolRunConfig, inputPath, outputPath string, progress progressGroup) error {
	runner := flow.NewFileRunner(flow.FileRunnerConfig{
		FormatReg:       a.FormatReg,
		SourceLocale:    model.LocaleID(a.SourceLocale()),
		Encoding:        a.InputEncoding(),
		ConfigureReader: a.containerConfigureReader(),
		LeftOut:         warnKeptTexts(os.Stderr),
		Edits: flow.Document{
			InputPath: inputPath, OutputPath: outputPath, TargetLocale: model.LocaleID(cfg.TargetLang),
		}.Edits(),
	})

	if a.printOps != nil {
		// A change set addresses the documents inside an archive one at a
		// time; a run that rebuilds the archive is not printed as one.
		a.printOps.note(outputPath + ": an archive the run rebuilds whole, which no change set writes; it is not printed")
		return nil
	}
	// The archive commits through the file home a flow commits through, only
	// while the destination still holds what it held when the run began.
	home := a.flowHome(cfg.toolRunRoot(inputPath, outputPath))
	before, err := home.Digest(outputPath)
	if err != nil {
		return err
	}
	base := filepath.Base(inputPath)
	produced, err := home.Produce(ctx, outputPath, before, func(f io.Writer) error {
		return container.Transform(inputPath, f, func(name string, read func() ([]byte, error)) ([]byte, bool, error) {
			fmtName, eligible := a.containerEntryFormat(name)
			if !eligible {
				return nil, false, nil // copied through without being read into memory
			}
			content, rerr := read()
			if rerr != nil {
				return nil, false, rerr
			}
			out, eerr := a.runContainerEntry(ctx, cfg, runner, fmtName, container.Entry{Name: name, Data: content})
			if err := ctx.Err(); err != nil {
				// A read that the cancelled run cut short says nothing of the entry.
				return nil, false, err
			}
			if eerr != nil {
				// An entry kapi cannot read is skipped as a file is. A tool that
				// failed, or an entry kapi read and could not write, fails the run.
				if _, unreadable := errors.AsType[*flow.InputError](eerr); !unreadable || cfg.FailOnUnknown {
					return nil, false, fmt.Errorf("%s!%s: %w", base, name, eerr)
				}
				if !cfg.NoWarn {
					warnf(progress, "Warning: leaving %s!%s unchanged: %v\n", base, name, eerr)
				}
				return nil, false, nil // pass the original entry through unchanged
			}
			return out, true, nil
		})
	})
	if err != nil {
		return err
	}
	defer func() { _ = produced.Release() }()
	return produced.Commit(ctx)
}

// runContainerEntry runs one archive entry through a single-file pipeline and
// returns the localized bytes. It drives the shared FileRunner stream-to-stream
// (FileRunner.RunStream): the entry's bytes go in and the localized bytes come
// out with no temp files staged on disk, and for a streaming-capable inner
// format (AD-005) the entry is not even buffered whole. Only this one entry is
// held at a time (AD-026 §6).
func (a *App) runContainerEntry(ctx context.Context, cfg ToolRunConfig, runner *flow.FileRunner, fmtName string, e container.Entry) ([]byte, error) {
	chain, err := a.newToolChain(cfg)
	if err != nil {
		return nil, err
	}
	t := chain.main
	if cfg.ParallelBlocks > 1 {
		t = tool.NewParallelBlockTool(t, cfg.ParallelBlocks)
	}

	var out bytes.Buffer
	err = runner.RunStream(ctx, cfg.ToolName, chain.tools(t), bytes.NewReader(e.Data), e.Name, registry.FormatID(fmtName), &out, cfg.TargetLang)
	for _, line := range leftOutLines(chain.main) {
		fmt.Fprintf(os.Stderr, "warning: %s: %s\n", termtext.Path(e.Name), line)
	}
	if err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// containerEntryFormat decides whether the container binding processes an entry.
// It goes by the extension alone, so an untouched entry is never loaded. The
// format must have a reader and a writer. A bilingual interchange format belongs
// to extract and merge, and binary assets and nested containers are copied.
func (a *App) containerEntryFormat(name string) (string, bool) {
	ext := filepath.Ext(name)
	if ext == "" {
		return "", false
	}
	detected, err := a.FormatReg.Detect(name, registry.DetectOptions{ExtensionOnly: true})
	if err != nil || detected == "" {
		return "", false
	}
	fmtName := string(detected)
	if containerSkipFormats[fmtName] {
		return fmtName, false
	}
	info := a.FormatReg.FormatInfo(detected)
	if info == nil || !info.HasReader || !info.HasWriter || info.Interchange {
		return fmtName, false
	}
	return fmtName, true
}

// containerConfigureReader applies project/preset format config to each inner
// entry's reader, so per-format settings declared in the recipe reach content
// inside the container too.
func (a *App) containerConfigureReader() func(format.DataFormatReader, registry.FormatID) error {
	if a.ProjectContext == nil {
		return nil
	}
	return func(reader format.DataFormatReader, detectedFmt registry.FormatID) error {
		return a.ProjectContext.ConfigureReader(reader, string(detectedFmt))
	}
}
