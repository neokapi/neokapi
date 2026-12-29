package flow

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/atomicfile"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/change/filehome"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/observe"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/safeio"
	"github.com/neokapi/neokapi/core/structure"
	"github.com/neokapi/neokapi/core/tool"
)

// budgetedSource wraps a source stream with the shared safeio byte budget and a
// closer, so every reader fed by the file-run path is bounded uniformly
// (core/safeio) regardless of whether the format reader self-wraps. It is the
// streaming twin of the old "os.ReadFile then bytes.Reader": the file's bytes
// flow through on demand instead of being buffered whole up front.
type budgetedSource struct {
	io.Reader
	closer io.Closer

	// readerAt and size, when set, are the random-access view of the same
	// bytes, that is, the file handle behind the stream. openReader hands them to the
	// RawDocument so a container format reads its entries in place instead of
	// buffering the archive (see model.RawDocument.ReaderAt).
	readerAt io.ReaderAt
	size     int64
}

func (b *budgetedSource) Close() error {
	if b.closer != nil {
		return b.closer.Close()
	}
	return nil
}

// openBudgetedFile opens path as a streaming, budget-bounded io.ReadCloser. The
// reader pulls bytes lazily, so a streaming format never holds the whole file in
// memory; a whole-document format still io.ReadAll-s it, but only once (no
// separate up-front os.ReadFile buffer). A container format takes neither copy:
// it reads entries through the random-access view carried alongside.
//
// A file beneath root (the project, when the run has one) is opened through
// rootpath.OpenRegular, so a symbolic link that leads out of the project, or
// anything that is not a regular file, is refused at the moment of reading.
// A file outside root is one a person named, and is opened as named.
func openBudgetedFile(root, path string) (io.ReadCloser, error) {
	f, err := openInRoot(root, path)
	if err != nil {
		return nil, err
	}
	src := &budgetedSource{Reader: safeio.DefaultBudget().Reader(f), closer: f}
	if info, serr := f.Stat(); serr == nil {
		src.readerAt, src.size = f, info.Size()
	}
	return src, nil
}

// budgetedBytes wraps an in-memory source with the same byte budget, for the
// buffered path where a writer needs the original bytes (OpenXML/AsciiDoc) and
// the source is read once and shared with the reader. The bytes are already
// resident, so they double as the random-access view.
func budgetedBytes(content []byte) io.ReadCloser {
	return &budgetedSource{
		Reader:   safeio.DefaultBudget().Reader(bytes.NewReader(content)),
		readerAt: bytes.NewReader(content),
		size:     int64(len(content)),
	}
}

// structuralExportWriters are the document writers that render the canonical
// table structure (GroupStart "table"/"table-row" + table-cell/header roles).
// On a cross-format export to one of these, spreadsheet cell geometry is
// normalized into table groups so a grid renders as a real table (see
// structure.SpreadsheetGridToTables). Catalog/list writers are excluded so
// their flat extraction is unchanged.
var structuralExportWriters = map[string]bool{
	"markdown": true,
	"html":     true,
	"asciidoc": true,
	"doclang":  true,
}

// FileRunnerConfig configures a FileRunner.
type FileRunnerConfig struct {
	// FormatReg is the format registry for reader/writer creation.
	FormatReg *registry.FormatRegistry

	// SourceLocale is the BCP-47 source locale.
	SourceLocale model.LocaleID

	// ProjectRoot, when set, is the project directory. Every run mode tags each
	// file's session context with the input's path relative to this root, so the
	// target overlays it commits are keyed globally-unique per source file
	// (blockstore.StoreKey) rather than by the collision-prone file-local block
	// id. The file-writing and process-only paths write the same key, and merge
	// reads it. Empty ⇒ ad-hoc run: overlays keep the raw id (a single document
	// can't collide with itself).
	ProjectRoot string

	// TargetElsewhere says that the translations of the input into the run's
	// language have a file of their own (model.RawDocument.TargetElsewhere).
	TargetElsewhere bool

	// Encoding is the file encoding (default: "UTF-8").
	Encoding string

	// DetectFormat is an optional callback for project-scoped format detection.
	// When set, it replaces the default FormatReg.DetectByExtension call.
	// Use this to restrict detection to project-declared plugin sources.
	DetectFormat func(path string) registry.FormatID

	// ConfigureReader is an optional callback applied to each reader after
	// creation. Use this to apply project format defaults or preset config.
	// The formatName parameter is the detected format name (e.g., "json").
	ConfigureReader func(reader format.DataFormatReader, formatName registry.FormatID) error

	// ConfigureWriter is an optional callback applied to each writer after
	// creation. Use this to apply project encoding, shared output options
	// (format.OutputOptions), or other defaults. The formatName parameter is
	// the writer's format id.
	ConfigureWriter func(writer format.DataFormatWriter, formatName registry.FormatID) error

	// WriterFormat, when set, is the format RunFile writes its output in,
	// whatever the output's extension. Empty lets the extension decide: the
	// input's own format, or the one another extension calls for
	// (registry.WriterFormatFor).
	WriterFormat registry.FormatID

	// Edits says a RunStream caller puts what the run writes back where it was
	// read, as a run over an archive that rewrites the archive does. A run over
	// a file answers for itself (Document.Edits).
	Edits bool

	// SeedBlockState is an optional callback applied to each block as it leaves
	// the reader and before any tool sees it. Use it to stamp workflow state a
	// file does not carry.
	//
	// A source file records wording, never whether a person approved that
	// wording; that lives in the project's state store, which the framework
	// knows nothing about. Without this the translate-after stage re-derives
	// readiness from the checks alone on every run, so a committed approval was
	// invisible in-flow: `kapi status` reported a unit `established` while the
	// run beside it held the same unit below `translate_after: established`, and the two
	// disagreed with nothing to say why.
	//
	// It is a host-supplied function value like DetectFormat and
	// ConfigureReader above, which is what keeps the state store on the host
	// side of the line. The block is mutated in place; a nil hook costs nothing.
	SeedBlockState func(sourcePath string, b *model.Block)

	// Recorder, when non-nil, captures a flow trace: an initial snapshot of
	// each Part as it leaves the reader plus reader-exit events, and
	// writer enter/exit events. The caller is responsible for wrapping the
	// tools with TracingTool to capture per-tool snapshots. This is what makes
	// `kapi run <flow> --trace` produce the same rich trace as a single tool.
	Recorder *TraceRecorder

	// Store, when non-nil, is the block store the executor runs the tool
	// chain against. A persistent store (e.g. a project's work/store.db in the checkout's state directory) makes
	// SessionTools cache per-block work as overlays and skip already-done
	// steps on a later run, which is the substrate of resumable .kpz workspaces
	// (AD-025 §5). nil (the default) uses an ephemeral in-memory store, so
	// one-shot runs are unchanged.
	Store blockstore.Store

	// PartCache, when non-nil, is the project's document cache: the runner
	// consults it before parsing a source so a file another operation (status,
	// a prior run) already parsed under the same config is replayed from the
	// cache instead of re-read. It is the L1 companion to Store's L2 overlay
	// cache; together they are the project's one internal model. nil (ad-hoc,
	// no project) parses directly. See PartCacheKey for the config key.
	PartCache PartCache

	// PartCacheKey fingerprints the parse configuration the caller applied
	// (format config map + source locale) so the document cache never serves a
	// document parsed under different config. The runner combines it with the
	// per-file detected format. Empty when PartCache is nil.
	PartCacheKey string

	// FormatProducer names what produces a parse of a file read in the given
	// format, for the cache key: "" for a built-in format, and a plugin's
	// identity (name, version, fingerprint) for one a plugin reads. An upgraded
	// plugin's files are then parsed again. cacheable false means the file
	// is parsed every time. Nil treats every format as built in.
	FormatProducer func(format string) (identity string, cacheable bool)

	// Home is the file home every document the run writes is committed
	// through (see documents.go). The kapi host passes the home its change
	// service commits through, so both take the same lock for one file. Nil
	// is a home over the default lock directory.
	Home *filehome.Home

	// LeftOut, when set, is called for each document the run has written with
	// texts that a step left out and the file keeps. path is the file the run
	// read, or the name of the entry of an archive.
	LeftOut func(path string, texts []LeftOutTexts)

	// Documents, when set, follows each document the run writes: it sees
	// every block as it enters the run and as it reaches the writer, and it
	// commits the staged document. The kapi host records the run's changes
	// through it, or prints them as a change set. Nil commits each document
	// and records nothing.
	Documents Documents
}

// PartCache is the file runner's optional streaming document cache: a parse-once
// source/sink in front of the file collections. Implemented by the CLI over the
// project's `work/cache` in the checkout's state directory (rebuildable from the files), it makes kapi parse each
// source once in project mode and hold no whole document in memory. The configKey
// the runner passes folds in the detected format and the caller's PartCacheKey, so
// implementations key on (path, configKey) plus a staleness check over the file.
type PartCache interface {
	// OpenDocument returns a streaming reader for a fresh cached document under
	// (path, configKey), or nil on a miss/staleness. The caller streams parts one
	// at a time and, ONLY when reconstructing output, opens the skeleton, so a
	// process-only flow never materializes it. Nothing whole is held in memory.
	OpenDocument(path, configKey string) CachedDocument
	// RecordDocument returns a sink to persist a freshly-parsed document as it
	// streams: the reader's skeleton emitter is wired to the recorder, each part is
	// Add()-ed as it is read, then Commit() (or Abort()). nil → don't record.
	RecordDocument(path, configKey, format string) DocumentRecorder
}

// CachedDocument is a streaming reader over a previously-parsed document. Parts
// come one at a time; the skeleton is opened lazily, only by a reconstructing
// writer.
type CachedDocument interface {
	// Feed streams the document's parts to inCh one at a time and closes inCh.
	Feed(ctx context.Context, inCh chan<- *model.Part) error
	// OpenSkeleton opens the reconstruction skeleton (streamed from its file) for
	// a writer. A nil store with a nil error means the document genuinely has
	// none (a generative format) and the writer reconstructs from the content
	// model alone. A non-nil error means the entry PROMISED a skeleton it cannot
	// deliver. The two must not be conflated, because writing without a
	// skeleton the source needs silently degrades the output. The caller closes
	// the store.
	OpenSkeleton() (*format.SkeletonStore, error)
	Close() error
}

// DocumentRecorder persists a document as it parses, without buffering it: the
// skeleton is written to its file via the wired SkeletonStore, each part appended
// to a streamed log.
type DocumentRecorder interface {
	// SkeletonStore is wired to the reader's skeleton emitter so structure is
	// captured as the document parses. May be nil if unavailable.
	SkeletonStore() *format.SkeletonStore
	// Add persists one parsed part (streamed; not buffered into a slice).
	Add(p *model.Part) error
	Commit() error
	Abort()
}

// FormatsRecorder is a DocumentRecorder that records, with its entry, the
// formats a parse handed embedded content to. formats is called at Commit.
type FormatsRecorder interface {
	RecordFormatsFrom(formats func() []string)
}

// FileRunner runs a full read → process → write pipeline for a single file.
// It handles format detection, reader/writer creation, skeleton store wiring,
// tool execution, and output writing. Shared by CLI, desktop, and MCP.
type FileRunner struct {
	cfg FileRunnerConfig
}

// NewFileRunner creates a FileRunner with the given configuration.
func NewFileRunner(cfg FileRunnerConfig) *FileRunner {
	if cfg.Encoding == "" {
		cfg.Encoding = "UTF-8"
	}
	return &FileRunner{cfg: cfg}
}

// inputReader detects the format of inputPath and returns a configured reader
// for it.
func (r *FileRunner) inputReader(inputPath string) (format.DataFormatReader, registry.FormatID, error) {
	reg := r.cfg.FormatReg

	var fmtName registry.FormatID
	if r.cfg.DetectFormat != nil {
		fmtName = r.cfg.DetectFormat(inputPath)
	}
	if fmtName == "" {
		var err error
		// Content-aware: an extension claimed by several formats (.xliff 1.x/2.x,
		// .xml, …) is disambiguated by the file head, not extension alone.
		fmtName, err = reg.Detect(inputPath, registry.DetectOptions{})
		if err != nil {
			return nil, "", fmt.Errorf("detect format for %q: %w", filepath.Base(inputPath), err)
		}
	}

	reader, err := reg.NewReader(fmtName)
	if err != nil {
		return nil, "", fmt.Errorf("no reader for %q: %w", fmtName, err)
	}

	// Apply reader configuration (project defaults, presets).
	if r.cfg.ConfigureReader != nil {
		if err := r.cfg.ConfigureReader(reader, fmtName); err != nil {
			reader.Close()
			return nil, "", fmt.Errorf("configure reader for %q: %w", fmtName, err)
		}
	}
	return reader, fmtName, nil
}

// RunFile detects the format, creates a reader and writer, and runs the
// standard read → process → write pipeline. The writer is the one
// FileRunnerConfig.WriterFormat names, else the one the output's extension
// calls for (registry.WriterFormatFor). Mode-C plugin formats are transparently
// routed through their daemon by the registered factories.
func (r *FileRunner) RunFile(ctx context.Context, flowName string, tools []tool.Tool, inputPath, outputPath, targetLang string) error {
	reader, fmtName, err := r.inputReader(inputPath)
	if err != nil {
		return err
	}

	writerFmt := r.cfg.WriterFormat
	if writerFmt == "" {
		writerFmt = r.cfg.FormatReg.WriterFormatFor(fmtName, inputPath, outputPath)
	}
	writer, err := r.cfg.FormatReg.NewWriter(writerFmt)
	if err != nil {
		reader.Close()
		return fmt.Errorf("no writer for %q: %w", writerFmt, err)
	}

	if err := r.configureWriter(writer, writerFmt); err != nil {
		reader.Close()
		return err
	}

	return r.RunFileWithReaderWriter(ctx, flowName, tools, inputPath, outputPath, targetLang, reader, writer)
}

// RunFileProcessOnly detects the format, creates and configures a reader, and
// runs a process-only pipeline (no writer) against the configured Store. It
// commits `targets/<locale>` overlays and emits no output file
// (AD-026 §3). It is the process-only twin of RunFile: same detection and
// reader-configuration path, but no sink. Requires a persistent Store.
func (r *FileRunner) RunFileProcessOnly(ctx context.Context, flowName string, tools []tool.Tool, inputPath, targetLang string) error {
	reader, _, err := r.inputReader(inputPath)
	if err != nil {
		return err
	}
	return r.RunFileToStore(ctx, flowName, tools, inputPath, targetLang, reader)
}

// RunFileDiscard detects the format, creates and configures a reader, runs the
// tool chain and keeps nothing: the run of a `none` sink (AD-026 §3). The steps
// still report what they find.
func (r *FileRunner) RunFileDiscard(ctx context.Context, flowName string, tools []tool.Tool, inputPath, targetLang string) error {
	reader, _, err := r.inputReader(inputPath)
	if err != nil {
		return err
	}
	return r.RunReaderDiscard(ctx, flowName, tools, inputPath, targetLang, reader)
}

// configureWriter gives writer the run's encoding, so it writes back in the
// charset the input was read in, then applies the ConfigureWriter callback
// (project encoding, shared output options, format defaults) over it.
func (r *FileRunner) configureWriter(writer format.DataFormatWriter, fmtName registry.FormatID) error {
	writer.SetEncoding(r.cfg.Encoding)
	if r.cfg.ConfigureWriter != nil {
		if err := r.cfg.ConfigureWriter(writer, fmtName); err != nil {
			return fmt.Errorf("configure writer for %q: %w", fmtName, err)
		}
	}
	return nil
}

// InputError is a run's failure to read its input: the document does not open or
// does not parse. A caller that skips what it cannot read tells it by this from
// a tool that failed or a document that could not be written.
type InputError struct{ Err error }

func (e *InputError) Error() string { return e.Err.Error() }
func (e *InputError) Unwrap() error { return e.Err }

// openReader opens reader over a budget-bounded streaming source for inputPath.
// The reader pulls bytes on demand (phase 1: no eager whole-file os.ReadFile);
// the caller is responsible for closing the reader, which closes the source.
func (r *FileRunner) openReader(ctx context.Context, reader format.DataFormatReader, source io.ReadCloser, inputPath, targetLang string) error {
	doc := &model.RawDocument{
		URI:          inputPath,
		SourceLocale: r.cfg.SourceLocale,
		TargetLocale: model.LocaleID(targetLang),
		Encoding:     r.cfg.Encoding,
		Reader:       source,

		TargetElsewhere: r.cfg.TargetElsewhere,
	}
	if bs, ok := source.(*budgetedSource); ok && bs.readerAt != nil {
		doc.ReaderAt, doc.Size = bs.readerAt, bs.size
	}
	if err := format.OpenDocument(ctx, reader, doc); err != nil {
		reader.Close()
		return fmt.Errorf("open %q: %w", filepath.Base(inputPath), &InputError{Err: err})
	}
	return nil
}

// readParts opens the reader over the given source and drains every Part into a
// slice, recording reader-stage trace events when a Recorder is configured. It
// closes the reader before returning (for daemon-backed plugin formats this
// lets the daemon enter its idle state). This is the buffered read path used by
// non-streaming readers and the structural-grid cross-format case; streaming
// readers feed the executor directly via feedReader instead.
func (r *FileRunner) readParts(ctx context.Context, reader format.DataFormatReader, source io.ReadCloser, inputPath, targetLang string) (parts []*model.Part, err error) {
	ctx, span := observe.Start(ctx, spanOpFormatRead, reader.Name())
	defer func() { span.End(err) }()

	if err := r.openReader(ctx, reader, source, inputPath, targetLang); err != nil {
		return nil, err
	}

	for result := range reader.Read(ctx) {
		if result.Error != nil {
			reader.Close()
			return nil, fmt.Errorf("read %q: %w", filepath.Base(inputPath), &InputError{Err: result.Error})
		}
		if result.Part == nil {
			continue
		}
		parts = append(parts, result.Part)
		// Record the reader-stage trace: an initial snapshot (so per-tool
		// TracingTool snapshots have a set to attach to) plus a reader-exit
		// event as the Part heads into the pipeline.
		if r.cfg.Recorder != nil && result.Part.Resource != nil {
			r.cfg.Recorder.SnapshotPart(result.Part, "reader", "initial")
			r.cfg.Recorder.Record(TraceExit, "reader", PartKey(result.Part), nil)
		}
	}
	// Close reader immediately after reading. For daemon-backed plugin
	// formats this lets the daemon enter its idle state, freeing the
	// stream for the subsequent writer call.
	reader.Close()
	return parts, nil
}

// errCacheUnavailable signals that the document cache could not serve or record a
// document (no cache configured, or the recorder could not be created). It always
// leaves the reader OPEN so the caller can fall back to the live read path.
var errCacheUnavailable = errors.New("document cache unavailable")

// cachedSource ensures the document is in the streaming cache and returns a
// streaming reader over it. On a hit it closes the (unused) reader. On a miss it
// parses the source ONCE, recording the parts (append log) + skeleton (file)
// without running tools or a writer, then returns a reader over the fresh entry.
// Every consumer (process-only executor, file-writing writer) replays from the
// cache one part at a time, opening the skeleton lazily when a writer needs it. Returns errCacheUnavailable (reader left open)
// when no cache is configured.
// reconstructs indicates whether the run will reconstruct output (a file-writing
// run that needs the skeleton) or not (a process-only / read run that only feeds
// the executor). It is the demand-driven signal for what to RECORD: a
// non-reconstructing run records lean (no skeleton, and the reader skips skeleton
// generation entirely), keyed separately so a writer never gets its
// skeleton-less entry.
func (r *FileRunner) cachedSource(ctx context.Context, reader format.DataFormatReader, inputPath, targetLang string, reconstructs bool) (CachedDocument, error) {
	if r.cfg.PartCache == nil {
		return nil, errCacheUnavailable
	}
	key := r.partCacheKey(reader.Name(), reconstructs)
	if _, ok := reader.(format.TranslationLanguages); ok {
		// The language of the run decides which one its translations are filed
		// under (format.TranslationLocale).
		key += fmt.Sprintf("|%s|%t", targetLang, r.cfg.TargetElsewhere)
	}
	if r.cfg.FormatProducer != nil {
		id, ok := r.cfg.FormatProducer(reader.Name())
		if !ok {
			return nil, errCacheUnavailable
		}
		if id != "" {
			key += "|" + id
		}
	}
	if doc := r.cfg.PartCache.OpenDocument(inputPath, key); doc != nil {
		reader.Close()
		return doc, nil
	}
	rec := r.cfg.PartCache.RecordDocument(inputPath, key, reader.Name())
	if rec == nil {
		return nil, errCacheUnavailable
	}
	if err := r.recordDocument(ctx, reader, inputPath, targetLang, rec, reconstructs); err != nil {
		return nil, err
	}
	doc := r.cfg.PartCache.OpenDocument(inputPath, key)
	if doc == nil {
		return nil, errCacheUnavailable
	}
	return doc, nil
}

// recordDocument drives the reader once, streaming each part into the recorder
// without buffering the document. It wires the recorder's skeleton store ONLY
// when the run reconstructs output (captureSkeleton), so a process-only parse,
// whose reader RunFileToStore wired with a store that keeps nothing, writes no
// skeleton file. The reader is consumed and closed.
func (r *FileRunner) recordDocument(ctx context.Context, reader format.DataFormatReader, inputPath, targetLang string, rec DocumentRecorder, captureSkeleton bool) (err error) {
	ctx, span := observe.Start(ctx, spanOpFormatRead, reader.Name())
	defer func() { span.End(err) }()

	if captureSkeleton {
		if emitter, ok := reader.(format.SkeletonStoreEmitter); ok {
			// The reader HAS structure to capture. If the recorder cannot give it
			// somewhere to go, recording anyway commits a skeleton-less entry that
			// every later run replays into a re-serialized (lower-fidelity) file,
			// silently and permanently until the cache is deleted. Decline to
			// record instead: errCacheUnavailable leaves the reader open and the
			// live path below produces a faithful file.
			store := rec.SkeletonStore()
			if store == nil {
				rec.Abort()
				return errCacheUnavailable
			}
			emitter.SetSkeletonStore(store)
		}
	}
	// Every format the reader hands embedded content to is recorded with the
	// entry, so the cache can tell when a reader behind any part of the parse
	// changed.
	if fr, ok := rec.(FormatsRecorder); ok && r.cfg.FormatReg != nil {
		fr.RecordFormatsFrom(format.TraceSubfilters(reader, r.cfg.FormatReg).Formats)
	}
	source, err := r.openInput(inputPath)
	if err != nil {
		reader.Close()
		rec.Abort()
		return fmt.Errorf("open %q: %w", filepath.Base(inputPath), err)
	}
	if err := r.openReader(ctx, reader, source, inputPath, targetLang); err != nil {
		rec.Abort()
		return err
	}
	for result := range reader.Read(ctx) {
		if result.Error != nil {
			reader.Close()
			rec.Abort()
			return fmt.Errorf("read %q: %w", filepath.Base(inputPath), &InputError{Err: result.Error})
		}
		if result.Part == nil {
			continue
		}
		if err := rec.Add(result.Part); err != nil {
			reader.Close()
			rec.Abort()
			return fmt.Errorf("cache document: %w", err)
		}
	}
	reader.Close()
	return rec.Commit()
}

// tracedReplay records the reader stage of the trace for each part a cached
// document replays, as the live read does (readParts, the streaming feed), so a
// traced run shows the same parts whether the parse came from the file or from
// the document cache. With no recorder it returns feed unchanged.
func (r *FileRunner) tracedReplay(feed func(context.Context, chan<- *model.Part) error) func(context.Context, chan<- *model.Part) error {
	rec := r.cfg.Recorder
	if rec == nil {
		return feed
	}
	return func(ctx context.Context, inCh chan<- *model.Part) error {
		defer close(inCh)
		replayed := make(chan *model.Part)
		done := make(chan error, 1)
		go func() { done <- feed(ctx, replayed) }()
		for p := range replayed {
			if p.Resource != nil {
				rec.SnapshotPart(p, "reader", "initial")
				rec.Record(TraceExit, "reader", PartKey(p), nil)
			}
			select {
			case inCh <- p:
			case <-ctx.Done():
				// Drain, so a replay that does not watch ctx still finishes
				// and closes its channel.
				for range replayed {
				}
				// The feed has stopped. An error of its own, other than the
				// cancellation it was stopped by, travels with the cancellation.
				if err := <-done; err != nil && !errors.Is(err, ctx.Err()) {
					return errors.Join(ctx.Err(), err)
				}
				return ctx.Err()
			}
		}
		return <-done
	}
}

// sliceFeed adapts a buffered Part slice to the streaming feed shape (closes
// inCh) so the live (no-cache) path shares the executor-feeding helper.
func sliceFeed(parts []*model.Part) func(context.Context, chan<- *model.Part) error {
	return func(ctx context.Context, inCh chan<- *model.Part) error {
		defer close(inCh)
		for _, p := range parts {
			select {
			case inCh <- p:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
}

// cacheableWriter reports whether a same-format writer reconstructs output from
// the content model (+ skeleton bytes) alone, so the file-writing path may
// replay it from the document cache. Writers that re-read the original source,
// by path (SourcePathSetter) or as raw bytes (OriginalContentSetter), are
// excluded. These are the packaged/binary formats; they stay on the live read path.
func cacheableWriter(w format.DataFormatWriter) bool {
	if _, ok := w.(format.SourcePathSetter); ok {
		return false
	}
	if _, ok := w.(format.OriginalContentSetter); ok {
		return false
	}
	return true
}

// cachedFileWrite serves the same-format file-writing path through the streaming
// document cache: it ensures the source is cached (parse → record on a miss),
// then replays the parts one at a time to the writer and opens the skeleton
// lazily from its file. The reader never runs on a hit, and nothing is held
// whole in memory. Returns errCacheUnavailable (reader left open) when the cache
// can't serve, so the caller falls back to the live read path.
func (r *FileRunner) cachedFileWrite(ctx context.Context, flowName string, tools []tool.Tool, inputPath, outputPath, targetLang string, reader format.DataFormatReader, writer format.DataFormatWriter, out *writtenDocument) error {
	doc, err := r.cachedSource(ctx, reader, inputPath, targetLang, true) // reconstructs → record the skeleton
	if err != nil {
		return err
	}
	defer doc.Close()

	// Open the reconstruction skeleton ONLY for a writer that consumes one,
	// streamed from its file. A generative writer (no consumer) reconstructs from
	// the content model alone and never touches it.
	var skel *format.SkeletonStore
	if consumer, ok := writer.(format.SkeletonStoreConsumer); ok {
		s, serr := doc.OpenSkeleton()
		if serr != nil {
			// The cached entry promised a skeleton it cannot produce. Writing
			// anyway would re-serialize the document from the content model and
			// quietly lose the source's exact formatting: the same silent
			// degradation-reported-as-success as #1449. The cache is rebuildable,
			// so say so rather than shipping a lesser file.
			return fmt.Errorf("%s: cached parse is unusable: %w (delete work/cache in the checkout's state directory, which `kapi state path` prints, to rebuild it)",
				filepath.Base(inputPath), serr)
		}
		if s != nil {
			skel = s
			consumer.SetSkeletonStore(skel)
		}
	}
	// The cached document is closed by this function's own defer, so the feed
	// owns nothing beyond the replay itself.
	replay := r.tracedReplay(doc.Feed)
	feed := &partFeed{
		feed: func(fctx context.Context, inCh chan<- *model.Part, errOut *error) {
			*errOut = replay(fctx, inCh)
		},
		source: inputPath,
	}
	return r.runPipelineToWriter(ctx, flowName, tools, feed, outputPath, targetLang, writer, skel, "", nil, out)
}

// partCacheKey is the document-cache key for a parse: the per-file detected
// format, a kind namespace, and the caller's config fingerprint. The kind keeps a
// lean, skeleton-less process-only entry ("read") separate from a full
// file-writing entry ("write", parts + skeleton), so the demand-driven recording
// never serves a skeleton-less entry to a writer. A "read" entry holds the parts
// a reader gives with a read skeleton wired (wireReadSkeleton). (A process-only run then a
// file-writing run of the same source re-parse once to capture the skeleton. That
// is the trade for not recording a skeleton on every default run.) Returns "" when no
// cache is configured (the key is then unused).
func (r *FileRunner) partCacheKey(formatName string, reconstructs bool) string {
	if r.cfg.PartCache == nil {
		return ""
	}
	kind := "read"
	if reconstructs {
		kind = "write"
	}
	return formatName + "|" + kind + "|" + r.cfg.PartCacheKey
}

// feedReader streams the reader's Parts directly into inCh (phase 2/3): the
// reader runs concurrently with the executor and writer, so neither the whole
// input nor the whole Part stream is buffered. It records reader-stage trace
// events inline, closes inCh and (for a streaming skeleton) its write side when
// the reader's channel drains, and closes the reader. A read error is returned
// via errOut. Used only for StreamingReader formats, which are in-process and
// pure-Go, so overlapping the read with the write is safe (no daemon "one
// Process stream at a time" constraint).
func (r *FileRunner) feedReader(ctx context.Context, feedCtx context.Context, reader format.DataFormatReader, skel *format.SkeletonStore, inCh chan<- *model.Part, errOut *error) {
	// Registered before the cleanup defer so it runs after it: defers are LIFO,
	// and *errOut is only final once the reader has closed.
	_, span := observe.Start(ctx, spanOpFormatRead, reader.Name())
	defer func() { span.End(*errOut) }()

	defer func() {
		close(inCh)
		if skel != nil {
			skel.CloseWrite()
		}
		reader.Close()
	}()
	for result := range reader.Read(ctx) {
		if result.Error != nil {
			*errOut = fmt.Errorf("read: %w", &InputError{Err: result.Error})
			return
		}
		if result.Part == nil {
			continue
		}
		if r.cfg.Recorder != nil && result.Part.Resource != nil {
			r.cfg.Recorder.SnapshotPart(result.Part, "reader", "initial")
			r.cfg.Recorder.Record(TraceExit, "reader", PartKey(result.Part), nil)
		}
		select {
		case inCh <- result.Part:
		case <-feedCtx.Done():
			return
		}
	}
}

// newExecutor builds the executor, wiring the configured block store when set.
// Shared by the file-writing and process-only paths so both run the tool chain
// against the same store (SessionTools commit overlays on a persistent store).
func (r *FileRunner) newExecutor() *DefaultExecutor {
	var execOpts []ExecutorOption
	if r.cfg.Store != nil {
		execOpts = append(execOpts, WithBlockStore(r.cfg.Store))
	}
	return NewExecutor(execOpts...)
}

// overlayScope returns ctx carrying the namespace under which this run addresses
// every block overlay it reads or writes: blockstore.OverlayKey resolves to
// blockstore.StoreKey(namespace, blockID, sourceText), which is the same Hash the
// project store's own blocks carry.
//
// ONE namespace across both run modes lets a convergence pass (which writes
// files, so coverage sees real output) and a later merge (which reads the
// overlays back) meet on the same overlay. An untagged file-writing path puts
// its work under the bare, file-local block id, where no reader looks. A missing
// overlay is blockstore.ErrNotFound, the legitimate "not translated yet"
// sentinel, so merge would write source text over translated files and exit 0.
func (r *FileRunner) overlayScope(ctx context.Context, inputPath string) context.Context {
	// A caller that already named the file keeps its tag: merge spells the
	// namespace exactly as the recipe resolver does, which is the spelling the
	// store was populated with. Outside a project (ad-hoc runs, the per-document
	// .kpz workspace store) the context stays untagged and the bare id is the
	// key, which cannot collide in a store holding one document.
	if r.cfg.ProjectRoot == "" || blockstore.SourceRel(ctx) != "" {
		return ctx
	}
	return blockstore.WithSourceRel(ctx, blockstore.SourceNamespace(r.cfg.ProjectRoot, inputPath))
}

// wireReadSkeleton gives reader the skeleton store a write of the document
// would give it, one that keeps nothing (format.NewWiredReadSkeleton). It does
// nothing when the format has no skeleton path. It is core/project's
// WireReadSkeleton, held here because core/project imports this package.
func (r *FileRunner) wireReadSkeleton(reader format.DataFormatReader) {
	id := registry.FormatID(reader.Name())
	if _, ok := reader.(format.SkeletonStoreEmitter); !ok || !r.cfg.FormatReg.HasWriter(id) {
		return
	}
	writer, err := r.cfg.FormatReg.NewWriter(id)
	if err != nil {
		return
	}
	format.NewWiredReadSkeleton(reader, writer)
}

// commitsTargets reports whether the run should append the implicit
// commit-targets step: the store outlives the run, so the `targets/<locale>`
// overlays are state a later merge reads rather than throwaway per-run caching.
func (r *FileRunner) commitsTargets(targetLang string) bool {
	return targetLang != "" && r.cfg.Store != nil && r.cfg.Store.Capabilities().Persistent
}

// RunFileToStore reads and parses the input via the reader, runs the tool chain
// against the configured persistent Store so SessionTools commit
// `targets/<locale>` overlays, commits the session, and writes NO output file
// (AD-026 §3, a process-only run). It requires a non-nil persistent Store: the
// whole point is to land the work as overlays for a later `merge` / `export`.
//
// The caller configures the reader (presets, project defaults) before calling,
// exactly as for RunFileWithReaderWriter. The reader is closed by this method.
func (r *FileRunner) RunFileToStore(ctx context.Context, flowName string, tools []tool.Tool, inputPath, targetLang string, reader format.DataFormatReader) error {
	if r.cfg.Store == nil {
		reader.Close()
		return errors.New("process-only run requires a persistent block store; none configured")
	}
	if !r.cfg.Store.Capabilities().Persistent {
		reader.Close()
		return errors.New("process-only run requires a persistent block store; the configured store is ephemeral")
	}

	// A process-only run's ONLY deliverable is the overlays, and merge materializes
	// exactly the files the recipe resolves. An input the project root cannot name
	// has nowhere to put its work, so that is fatal rather than a fallback to some
	// other namespace. Refusing to start beats silently producing a wrong
	// deliverable. ProjectRel absolutises both sides first, so a plain relative CLI
	// argument against the absolute project root resolves; what remains an error is
	// genuinely unaddressable. The file-writing path, whose deliverable is the file
	// itself, keeps going (see overlayScope / blockstore.SourceNamespace).
	if r.cfg.ProjectRoot != "" && blockstore.SourceRel(ctx) == "" {
		if _, err := blockstore.ProjectRel(r.cfg.ProjectRoot, inputPath); err != nil {
			reader.Close()
			return fmt.Errorf("process-only run: %w", err)
		}
	}
	return r.runUnwritten(ctx, flowName, tools, inputPath, targetLang, reader)
}

// RunReaderDiscard is RunFileDiscard with a reader the caller has configured.
// The reader is closed by this method. A persistent store would keep the work of
// the steps, so the run refuses one.
func (r *FileRunner) RunReaderDiscard(ctx context.Context, flowName string, tools []tool.Tool, inputPath, targetLang string, reader format.DataFormatReader) error {
	if r.cfg.Store != nil && r.cfg.Store.Capabilities().Persistent {
		reader.Close()
		return errors.New("a run that keeps nothing takes no persistent block store")
	}
	return r.runUnwritten(ctx, flowName, tools, inputPath, targetLang, reader)
}

// runUnwritten reads the input and runs the tool chain with no writer. What the
// run keeps is what its store keeps.
func (r *FileRunner) runUnwritten(ctx context.Context, flowName string, tools []tool.Tool, inputPath, targetLang string, reader format.DataFormatReader) error {
	ctx = r.overlayScope(ctx, inputPath)

	// A merge reads this document with its skeleton wired and finds the overlays
	// by the block ids that read gives. Some readers number blocks differently
	// with a skeleton wired (the HTML reader around comments and tables written
	// without a tbody, the MDX reader inside a JSX element), so this read gets a
	// store that keeps nothing and the overlays carry the ids a merge reads.
	r.wireReadSkeleton(reader)

	// Project mode: stream the source through the document cache (parse → record
	// once on a miss, replay one part at a time thereafter). No whole document is
	// buffered, and no skeleton is kept (a process-only run writes no file).
	// Falls back to the live read when no cache is configured.
	if doc, err := r.cachedSource(ctx, reader, inputPath, targetLang, false); err == nil { // process-only → record lean (no skeleton)
		defer doc.Close()
		return r.runProcessOnly(ctx, flowName, tools, targetLang, r.seededFeed(inputPath, r.tracedReplay(doc.Feed)))
	} else if !errors.Is(err, errCacheUnavailable) {
		return err
	}

	source, err := r.openInput(inputPath)
	if err != nil {
		reader.Close()
		return fmt.Errorf("open %q: %w", filepath.Base(inputPath), err)
	}
	parts, err := r.readParts(ctx, reader, source, inputPath, targetLang)
	if err != nil {
		return err
	}
	return r.runProcessOnly(ctx, flowName, tools, targetLang, r.seededFeed(inputPath, sliceFeed(parts)))
}

// runProcessOnly builds the flow, runs the executor, and feeds it from `feed` (a
// cache replay or a buffered slice) while draining the output, so it writes no
// file. With a store, the implicit commit-targets step commits the
// `targets/<locale>` overlays to it. `feed` closes inCh.
// seededFeed applies SeedBlockState to each block feed yields, under
// sourcePath, before the first tool sees it: the process-only twin of the
// relay in runExecuteWrite. Without a hook it returns feed.
func (r *FileRunner) seededFeed(sourcePath string, feed func(context.Context, chan<- *model.Part) error) func(context.Context, chan<- *model.Part) error {
	seed := r.cfg.SeedBlockState
	if seed == nil {
		return feed
	}
	return func(ctx context.Context, out chan<- *model.Part) error {
		defer close(out)
		mid := make(chan *model.Part, cap(out))
		errc := make(chan error, 1)
		go func() {
			defer func() {
				if rec := recover(); rec != nil {
					errc <- fmt.Errorf("panicked: %v\n%s", rec, debug.Stack())
				}
			}()
			errc <- feed(ctx, mid) // feed closes mid
		}()
		for p := range mid {
			if p != nil && p.Type == model.PartBlock {
				if b, ok := p.Resource.(*model.Block); ok && b != nil {
					seed(sourcePath, b)
				}
			}
			select {
			case out <- p:
			case <-ctx.Done():
				for range mid { //nolint:revive // drain so the feed finishes
				}
				return <-errc
			}
		}
		return <-errc
	}
}

func (r *FileRunner) runProcessOnly(ctx context.Context, flowName string, tools []tool.Tool, targetLang string, feed func(context.Context, chan<- *model.Part) error) error {
	fb := NewFlow(flowName)
	for _, t := range tools {
		bindProjectRoot(t, r.cfg.ProjectRoot)
		fb.AddTool(t)
	}
	// Append the implicit commit-targets step so channel-based translate tools
	// (recycle and other capability-typed Produce BaseTools that set the
	// target on the block but don't implement SessionTool) have their work
	// persisted as targets/<locale> overlays for a later merge. Bespoke
	// SessionTools already wrote their overlay; this step idempotently re-affirms
	// the same key from the block's final target text.
	if r.cfg.Store != nil {
		fb.AddTool(newCommitTargetsTool(model.LocaleID(targetLang)))
	}
	f, err := fb.Build()
	if err != nil {
		return fmt.Errorf("build flow: %w", err)
	}

	executor := r.newExecutor()

	feedCtx, feedCancel := context.WithCancel(ctx)
	defer feedCancel()

	inCh, outCh, wait := executor.ExecuteWithChannels(ctx, f)

	feedDone := make(chan struct{})
	var feedErr error
	go func() {
		defer close(feedDone)
		// The feeder runs reader/cache code on its own goroutine, where an
		// unrecovered panic would crash the process. Every feed defers its
		// close(inCh), so the pipeline still sees EOF after a recovery.
		defer func() {
			if rec := recover(); rec != nil {
				feedErr = fmt.Errorf("panicked: %v\n%s", rec, debug.Stack())
			}
		}()
		feedErr = feed(feedCtx, inCh) // feed closes inCh
	}()

	// Drain (and discard) the executor output, since there is no sink. Draining is
	// required so the executor's tool goroutines can make progress and so
	// ExecuteWithChannels' wait() commits the session. When tracing, emit a
	// writer enter/exit per Part so the trace shape matches a file run.
	for p := range outCh {
		if r.cfg.Recorder != nil && p != nil && p.Resource != nil {
			key := PartKey(p)
			r.cfg.Recorder.Record(TraceEnter, "writer", key, nil)
			r.cfg.Recorder.Record(TraceExit, "writer", key, nil)
		}
	}

	waitErr := wait()
	feedCancel()
	<-feedDone
	if waitErr != nil {
		return fmt.Errorf("execute flow: %w", waitErr)
	}
	if feedErr != nil && !errors.Is(feedErr, context.Canceled) {
		return fmt.Errorf("feed document: %w", feedErr)
	}
	return nil
}

// RunFileWithReaderWriter runs the pipeline with pre-created reader and writer.
// The caller is responsible for configuring the reader (presets, project
// defaults) before calling. This is the primary integration point for CLI
// and MCP which need to apply format presets and project config.
func (r *FileRunner) RunFileWithReaderWriter(ctx context.Context, flowName string, tools []tool.Tool, inputPath, outputPath, targetLang string, reader format.DataFormatReader, writer format.DataFormatWriter) error {
	sameFormat := reader.Name() == writer.Name()

	// The destination is digested before anything is read, so the commit
	// can tell whether it changed while the run worked.
	doc, err := r.openDocument(ctx, flowName, tools, inputPath, outputPath, targetLang, reader.Name(), writer.Name())
	if err != nil {
		reader.Close()
		return err
	}
	defer doc.abort()

	// A file-writing run in project scope commits the same `targets/<locale>`
	// overlays a process-only run does (convergence deliberately runs this path so
	// each pass's coverage sees real files), so it addresses them by the same key.
	ctx = r.overlayScope(ctx, inputPath)

	// Document-cache fast path (project mode): for a same-format round-trip whose
	// writer reconstructs from the content model + skeleton (not the raw source
	// bytes), a prior parse of this source under the same config replays straight
	// to the writer, with parts from the cache and the skeleton from the cached
	// bytes. The reader never runs. The raw-source-coupled binary/markup writers
	// (openxml, odf, epub, idml, html, asciidoc) reconstruct from the original file
	// and stay on the live path below.
	if sameFormat && cacheableWriter(writer) && r.cfg.PartCache != nil {
		if err := r.cachedFileWrite(ctx, flowName, tools, inputPath, outputPath, targetLang, reader, writer, doc); !errors.Is(err, errCacheUnavailable) {
			return err
		}
		// errCacheUnavailable → the reader was left open; fall through to live.
	}

	// Decide how the writer gets the original source (same-format only; a
	// cross-format writer reconstructs from the content model). A SourcePathSetter
	// reads the file itself by path; an OriginalContentSetter-only writer
	// (OpenXML, AsciiDoc) needs the raw bytes, which we read once and share with
	// the reader (those formats are non-streaming whole-document parsers anyway).
	srcPath := ""
	var preReadContent []byte
	if sameFormat {
		if _, ok := writer.(format.SourcePathSetter); ok && filepath.IsAbs(inputPath) {
			srcPath = inputPath
		} else if _, ok := writer.(format.OriginalContentSetter); ok {
			content, rerr := r.readInput(inputPath)
			if rerr != nil {
				reader.Close()
				return fmt.Errorf("read %q: %w", filepath.Base(inputPath), &InputError{Err: rerr})
			}
			preReadContent = content
		}
	}

	// One decision drives the rest of this run: whether the reader feeds the
	// executor concurrently with the writer.
	streaming := streamingFeed(reader, preReadContent)

	// Wire skeleton store if both support it AND reader and writer are the
	// SAME format. A skeleton holds opaque, format-specific bytes (e.g. the
	// WordprocessingML XML fragments an openxml reader captures); feeding it to
	// a different writer would dump that foreign markup verbatim. A
	// cross-format conversion (e.g. report.docx → report.md) leaves the
	// skeleton unwired, so the writer reconstructs output from the content
	// model + the structural layer (role-driven semantic export, WS6).
	//
	// The concurrent (channel-backed) store keeps a streaming round-trip
	// bounded-memory; the file-backed store serves every other run (the writer
	// buffers the block map). Output is byte-identical either way.
	var skeletonStore *format.SkeletonStore
	if sameFormat {
		store, storeErr := wireSkeleton(reader, writer, streaming)
		// A store that cannot be created fails the run: without it the writer
		// re-serializes the document from the content model and reports
		// success, losing the structure the reader could not model.
		if storeErr != nil {
			reader.Close()
			return fmt.Errorf("cannot process %s: %w", filepath.Base(inputPath), storeErr)
		}
		skeletonStore = store
	}

	// Streaming path: a StreamingReader feeds the executor directly, concurrently
	// with the writer, so neither the input nor the Part stream is buffered. This
	// never co-occurs with the structural-grid case (spreadsheet sources are not
	// StreamingReaders), so that buffered-only concern is excluded by
	// construction.
	if streaming {
		source, oerr := r.openInput(inputPath)
		if oerr != nil {
			reader.Close()
			if skeletonStore != nil {
				skeletonStore.Close()
			}
			return fmt.Errorf("open %q: %w", filepath.Base(inputPath), oerr)
		}
		if err := r.openReader(ctx, reader, source, inputPath, targetLang); err != nil {
			if skeletonStore != nil {
				skeletonStore.Close()
			}
			return err
		}
		feed := r.readerFeeder(ctx, reader, skeletonStore)
		feed.source = inputPath
		return r.runPipelineToWriter(ctx, flowName, tools, feed, outputPath, targetLang, writer, skeletonStore, srcPath, preReadContent, doc)
	}

	// Buffered path (non-streaming readers): read every Part up front, exactly as
	// before. The source still streams into the reader (phase 1) rather than being
	// pre-buffered with a separate os.ReadFile.
	var source io.ReadCloser
	if preReadContent != nil {
		source = budgetedBytes(preReadContent)
	} else {
		s, oerr := r.openInput(inputPath)
		if oerr != nil {
			reader.Close()
			if skeletonStore != nil {
				skeletonStore.Close()
			}
			return fmt.Errorf("open %q: %w", filepath.Base(inputPath), oerr)
		}
		source = s
	}
	parts, err := r.readParts(ctx, reader, source, inputPath, targetLang)
	if err != nil {
		if skeletonStore != nil {
			skeletonStore.Close()
		}
		return err
	}

	tables := !sameFormat && structuralExportWriters[writer.Name()]
	if tables {
		// Cross-format export to a structural document writer: synthesize table
		// structure from spreadsheet cell geometry so a worksheet renders as a
		// real table rather than a flat list of cell values. A no-op when the
		// stream carries no cell-grid blocks.
		counter := 0
		parts = structure.SpreadsheetGridToTables(parts, &counter)
	}
	feed := sliceFeeder(parts)
	feed.source, feed.cells = inputPath, tables
	return r.runPipelineToWriter(ctx, flowName, tools, feed, outputPath, targetLang, writer, skeletonStore, srcPath, preReadContent, doc)
}

// partFeed supplies a pipeline's Part stream and owns whatever produces it: an
// open reader, a cached document handle. Feed closes inCh, reports a read error
// through errOut, and releases those resources as it finishes. Abort releases
// the same resources for a run that ends before the pipeline starts (a rejected
// destination, an output file that cannot be created), where Feed's own cleanup
// would never run. Exactly one of the two takes effect, so callers defer Abort
// unconditionally.
type partFeed struct {
	feed    func(feedCtx context.Context, inCh chan<- *model.Part, errOut *error)
	release func()
	once    sync.Once
	// source is the file the parts were read from, for SeedBlockState. It is
	// empty for parts that have no file of their own: an entry of a container, a
	// skeleton.
	source string
	// cells is set where the writer draws the cells of a worksheet, so each cell
	// needs the text it shows (model.CellTexts).
	cells bool
}

// Feed streams the Parts into inCh and closes it.
func (f *partFeed) Feed(feedCtx context.Context, inCh chan<- *model.Part, errOut *error) {
	f.once.Do(func() { f.feed(feedCtx, inCh, errOut) })
}

// Abort releases the feed's resources without reading.
func (f *partFeed) Abort() {
	f.once.Do(func() {
		if f.release != nil {
			f.release()
		}
	})
}

// sliceFeeder returns a feed that streams a pre-read Part slice into the
// executor and closes the input channel: the buffered (non-streaming) feed.
// The reader it came from is already closed, so there is nothing to release.
func sliceFeeder(parts []*model.Part) *partFeed {
	return &partFeed{
		feed: func(feedCtx context.Context, inCh chan<- *model.Part, _ *error) {
			defer close(inCh)
			for _, p := range parts {
				select {
				case inCh <- p:
				case <-feedCtx.Done():
					return
				}
			}
		},
	}
}

// readerFeeder returns the streaming feed: the reader runs concurrently with the
// executor and writer (feedReader). The reader is opened before the pipeline is
// built, so the feed owns closing it. A run rejected before the pipeline starts
// must not strand the open file behind it.
func (r *FileRunner) readerFeeder(ctx context.Context, reader format.DataFormatReader, skel *format.SkeletonStore) *partFeed {
	return &partFeed{
		feed: func(feedCtx context.Context, inCh chan<- *model.Part, errOut *error) {
			r.feedReader(ctx, feedCtx, reader, skel, inCh, errOut)
		},
		release: func() {
			if skel != nil {
				skel.CloseWrite()
			}
			reader.Close()
		},
	}
}

// streamingFeed reports whether the run feeds the reader concurrently with the
// writer: the reader streams its input, and no writer forced the source to be
// materialized up front. It is the single predicate behind both halves of the
// streaming decision, the feed AND the skeleton backing, because pairing a
// channel-backed skeleton store with a buffered feed deadlocks: the store blocks
// the writer inside Next() until the reader's feeder calls CloseWrite, which
// only the concurrent protocol reaches.
func streamingFeed(reader format.DataFormatReader, preReadContent []byte) bool {
	return format.IsStreamingReader(reader) && preReadContent == nil
}

// wireSkeleton creates and wires the skeleton store for a same-format pair.
// streaming must be streamingFeed's answer for this same run: the concurrent
// store is only safe when the reader in fact feeds concurrently, and the writer
// declares it can consume a skeleton interleaved with the Part stream.
func wireSkeleton(reader format.DataFormatReader, writer format.DataFormatWriter, streaming bool) (*format.SkeletonStore, error) {
	if streaming && format.IsStreamingWriter(writer) {
		return format.NewWiredStreamingSkeleton(reader, writer), nil
	}
	return format.NewWiredSkeleton(reader, writer)
}

// RunSkeletonReconstruct runs the tool chain when the raw source is absent but
// a round-trip skeleton is present: the skeleton-only .kpz handoff case
// (AD-025 §6). The source's blocks are rebuilt from the skeleton's block refs
// (so their identities match the cached overlays and the merge hydrate step),
// the tool chain runs against the configured Store, and a writer of the given
// format reconstructs byte-exact output from the skeleton. For a transform the
// caller points outputPath at a throwaway file (the persisted work is the
// overlays); for a merge it is the localized destination.
func (r *FileRunner) RunSkeletonReconstruct(ctx context.Context, flowName string, tools []tool.Tool, formatID registry.FormatID, skelBytes []byte, outputPath, targetLang string) error {
	writer, err := r.cfg.FormatReg.NewWriter(formatID)
	if err != nil {
		return fmt.Errorf("no writer for %q: %w", formatID, err)
	}
	consumer, ok := writer.(format.SkeletonStoreConsumer)
	if !ok {
		return fmt.Errorf("format %q cannot reconstruct from a skeleton (no skeleton consumer)", formatID)
	}
	if err := r.configureWriter(writer, formatID); err != nil {
		return err
	}

	parts, err := partsFromSkeleton(skelBytes)
	if err != nil {
		return err
	}

	doc, err := r.openDocument(ctx, flowName, tools, outputPath, outputPath, targetLang, string(formatID), string(formatID))
	if err != nil {
		return err
	}
	defer doc.abort()

	// A fresh read-mode store drives the writer; partsFromSkeleton consumed its
	// own copy enumerating the block refs.
	skeletonStore := format.NewSkeletonStoreFromBytes(skelBytes)
	consumer.SetSkeletonStore(skeletonStore)

	return r.runPipelineToWriter(ctx, flowName, tools, sliceFeeder(parts), outputPath, targetLang, writer, skeletonStore, "", nil, doc)
}

// partsFromSkeleton rebuilds the translatable blocks a skeleton references,
// one Part per distinct SkeletonRef (layer refs are skipped, since embedded
// layers are not reconstructed from overlays). The blocks carry only their
// identity (ID); their source text is unknown (it lived in the dropped raw
// source), so callers rely on cached target overlays to supply content.
func partsFromSkeleton(skelBytes []byte) ([]*model.Part, error) {
	store := format.NewSkeletonStoreFromBytes(skelBytes)
	defer store.Close()
	var parts []*model.Part
	seen := make(map[string]bool)
	for {
		entry, err := store.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("reconstruct from skeleton: %w", err)
		}
		if entry.Type != format.SkeletonRef {
			continue
		}
		id := string(entry.Data)
		if id == "" || strings.HasPrefix(id, "layer:") || seen[id] {
			continue
		}
		seen[id] = true
		parts = append(parts, &model.Part{Type: model.PartBlock, Resource: model.NewBlock(id, "")})
	}
	return parts, nil
}

// runExecuteWrite is the shared core of the write paths: it builds the flow,
// wires the writer's source (path/bytes) and locale, runs the executor while
// feed supplies Parts concurrently, and streams the result through writer to its
// already-configured output. It does NOT close the writer or the skeleton store
// and does NOT finalize the output. The caller owns those, so it can wrap the
// run in atomic temp-file/rename (runPipelineToWriter) or write straight to an
// in-memory/stream sink (RunStream). label names the destination for errors.
// kept is set when writer writes over the layout of the input, so a part that a
// step leaves out still goes to it (LeftOut).
func (r *FileRunner) runExecuteWrite(ctx context.Context, flowName string, tools []tool.Tool, feed *partFeed, targetLang string, writer format.DataFormatWriter, sourcePath string, inputContent []byte, label string, doc *writtenDocument, kept *LeftOut) error {
	// A run that never reaches the feed (an unbuildable flow) still has to
	// release what the feed owns; once the feed has run this is a no-op.
	defer feed.Abort()

	fb := NewFlow(flowName)
	for _, t := range tools {
		bindProjectRoot(t, r.cfg.ProjectRoot)
		fb.AddTool(t)
	}
	bindProjectRoot(writer, r.cfg.ProjectRoot)
	// Against a store that outlives the run, the file is only half the deliverable:
	// the `targets/<locale>` overlays are what a later merge replays. The
	// channel-based producers (recycle, which is the first step of the built-in
	// convergence flow, and every other capability-typed Produce BaseTool) set the
	// target on the in-flight block without implementing SessionTool, so their work
	// reaches the file and nothing else. Appending the same implicit step the
	// process-only path appends persists it; it is idempotent for the bespoke
	// SessionTools that already wrote their overlay.
	if r.commitsTargets(targetLang) {
		fb.AddTool(newCommitTargetsTool(model.LocaleID(targetLang)))
	}
	f, err := fb.Build()
	if err != nil {
		return fmt.Errorf("build flow: %w", err)
	}

	// Pass the source bytes/path to the writer ONLY for same-format
	// conversions (e.g. an HTML reader → HTML writer re-parse, or OpenXML's
	// skeleton-rebuild). The source is in the READER's format; handing it to a
	// different-format writer (e.g. DocLang → HTML) would make the writer
	// re-parse foreign bytes and echo the source markup. For a cross-format
	// conversion, or a skeleton-reconstructed run with no source, the caller
	// passes these empty so the writer reconstructs from the content model +
	// structural layer (role-driven semantic export, WS6) / the skeleton.
	if sps, ok := writer.(format.SourcePathSetter); ok && sourcePath != "" && filepath.IsAbs(sourcePath) {
		sps.SetSourcePath(sourcePath)
	} else if ocs, ok := writer.(format.OriginalContentSetter); ok && len(inputContent) > 0 {
		ocs.SetOriginalContent(inputContent)
	}
	if r.cfg.Edits || (doc != nil && doc.edits) {
		if err := format.CheckEdit(writer); err != nil {
			return fmt.Errorf("edit %s: %w", label, err)
		}
	}

	var spelled model.LocaleID
	if doc != nil {
		spelled = doc.spelled
	}
	format.WriteInLanguage(writer, model.LocaleID(targetLang), spelled)

	// Single concurrent pipeline: feed Parts into the executor's input channel
	// from a goroutine while the writer drains the executor's output channel
	// directly. For the buffered feeder the reader has already been fully read
	// and closed (preserving the read-then-write ordering daemon-backed plugin
	// formats require). For the streaming feeder the reader runs concurrently
	// here. That is safe because only in-process StreamingReaders take that path,
	// never a daemon plugin, and a streaming skeleton store lets the writer
	// consume the skeleton interleaved rather than after a Flush.
	executor := r.newExecutor()

	// Derive a cancellable context for the feeder so a tool error (which
	// cancels the executor's own internal context and stops the tools)
	// can also unblock the feeder if it's parked on an inCh send. Without
	// this the feeder goroutine would leak. feedDone lets us join it.
	feedCtx, feedCancel := context.WithCancel(ctx)
	defer feedCancel()

	inCh, outCh, wait := executor.ExecuteWithChannels(kept.Context(ctx), f)

	// Seed committed workflow state onto each block before the first tool sees
	// it. Interposed here rather than inside each feeder because there are two
	// (buffered and streaming) and they must not diverge on this.
	//
	// The same relay shows each block to the caller following the document
	// (DocumentRun.Enter) as it leaves the reader, before any tool sees it.
	feedCh := inCh
	seedDone := make(chan struct{})
	if r.cfg.SeedBlockState != nil || doc.following() {
		seeded := make(chan *model.Part, cap(inCh))
		feedCh = seeded
		go func() {
			defer close(seedDone)
			defer close(inCh)
			for p := range seeded {
				if p != nil && p.Type == model.PartBlock {
					if b, ok := p.Resource.(*model.Block); ok && b != nil {
						if r.cfg.SeedBlockState != nil {
							r.cfg.SeedBlockState(feed.source, b)
						}
						doc.enter(b)
					}
				}
				select {
				case inCh <- p:
				case <-feedCtx.Done():
					// The executor stopped early (a tool error). Drain the rest
					// so the feeder is not left parked on a send, then finish:
					// this relay owns close(inCh), so returning without draining
					// would deadlock the feeder instead of leaking one goroutine.
					for range seeded { //nolint:revive // intentional drain
					}
					return
				}
			}
		}()
	} else {
		close(seedDone)
	}

	var feedErr error
	feedDone := make(chan struct{})
	go func() {
		defer close(feedDone)
		// The feeder runs reader/cache code on its own goroutine, where an
		// unrecovered panic would crash the process. Every feed defers its
		// close(inCh) (and, for a streaming feeder, the skeleton store's
		// write side and the reader), so the writer/skeleton still see EOF
		// after a recovery.
		defer func() {
			if rec := recover(); rec != nil {
				feedErr = fmt.Errorf("panicked: %v\n%s", rec, debug.Stack())
			}
		}()
		// feed closes inCh itself so the writer/skeleton see EOF.
		feed.Feed(feedCtx, feedCh, &feedErr)
	}()

	// The writer drains outCh (every DataFormatWriter loops
	// `for part := range parts`), so the executor's tool goroutines can
	// make progress and close outCh without deadlock.
	//
	// When tracing, relay the executor output through a tap that records a
	// writer enter/exit event per Part before the writer consumes it. The
	// relay drains outCh and closes its own channel when outCh closes.
	// The same relay shows each block to the caller following the document
	// (DocumentRun.Leave) as the writer receives it, and gives a cell that repeats
	// a text of its workbook that text in every language the tools left it in.
	// A part that a step left out comes back first, so the rest of the relay
	// treats it as any other part.
	writerIn := outCh
	if r.cfg.Recorder != nil || doc.following() || feed.cells || kept != nil {
		tapCh := make(chan *model.Part, cap(outCh))
		go func() {
			defer close(tapCh)
			for p := range shownCells(kept.Restored(received(outCh)), feed.cells) {
				if r.cfg.Recorder != nil && p != nil && p.Resource != nil {
					key := PartKey(p)
					r.cfg.Recorder.Record(TraceEnter, "writer", key, nil)
					r.cfg.Recorder.Record(TraceExit, "writer", key, nil)
				}
				if p != nil && p.Type == model.PartBlock {
					if b, ok := p.Resource.(*model.Block); ok && b != nil {
						doc.leave(b)
					}
				}
				tapCh <- p
			}
		}()
		writerIn = tapCh
	}

	_, writeSpan := observe.Start(ctx, spanOpFormatWrite, writer.Name())
	writeErr := writer.Write(ctx, writerIn)
	writeSpan.End(writeErr)
	// Should a writer return early without draining (e.g. it rejects the
	// input before consuming all parts), drain the remainder here so a tool
	// goroutine blocked on an `outCh <- p` send can still finish. Otherwise
	// the executor's errgroup Wait(), and thus this function, would hang.
	if writeErr != nil {
		for range writerIn { //nolint:revive // intentional drain to unblock tools
		}
	}
	waitErr := wait()
	// The executor has finished; cancel and join the feeder so it never
	// leaks (it may still be parked on an inCh send if the tools stopped
	// early on a tool error before reading every part).
	feedCancel()
	<-feedDone
	<-seedDone
	if waitErr != nil {
		return fmt.Errorf("execute flow: %w", waitErr)
	}
	if feedErr != nil {
		return fmt.Errorf("read %q: %w", label, feedErr)
	}
	if writeErr != nil {
		return fmt.Errorf("write %q: %w", label, writeErr)
	}
	if err := kept.Err(); err != nil {
		return fmt.Errorf("write %q: %w", label, err)
	}
	return nil
}

// runPipelineToWriter executes the tool chain over the Parts supplied by feed
// and writes the result through writer into a document staged in the file
// home, which it then commits (documents.go). A tool or writer error never
// leaves a partial destination, and a destination that changed while the run
// worked is left as it is. feed is responsible for closing inCh and reporting
// any read error via its *error argument. A buffered caller ranges a pre-read
// slice, a streaming caller drives the reader concurrently (feedReader). When
// skeletonStore is non-nil it is closed before returning.
// sourcePath/inputContent are handed to the writer only when non-empty
// (same-format runs); skeleton-reconstructed runs pass them empty.
func (r *FileRunner) runPipelineToWriter(ctx context.Context, flowName string, tools []tool.Tool, feed *partFeed, outputPath, targetLang string, writer format.DataFormatWriter, skeletonStore *format.SkeletonStore, sourcePath string, inputContent []byte, doc *writtenDocument) error {
	if skeletonStore != nil {
		defer skeletonStore.Close()
	}
	// Every destination check below can reject the run before the pipeline
	// starts, which is exactly when the feed's own cleanup never happens: a
	// streaming feed holds the open reader until then. Once the feed has run
	// this is a no-op.
	defer feed.Abort()
	label := filepath.Base(outputPath)
	outputDir := filepath.Dir(outputPath)
	var kept *LeftOut
	if skeletonStore != nil || sourcePath != "" || inputContent != nil {
		kept = &LeftOut{}
	}

	// Refuse a blocked destination BEFORE running the pipeline (#1449). A
	// directory (or a device, or an unwritable directory) standing where the
	// writer needs a file would otherwise surface only at the closing rename, as a
	// bare "file exists", after the tools had already run and, for an AI flow,
	// already been paid for. Checking first makes the failure actionable and
	// free.
	if err := CheckOutputPath(outputPath); err != nil {
		return err
	}

	// The writer gets a buffered io.Writer over the staged file rather than
	// opening the destination itself (#608, S4). Skeleton-driven writers emit
	// one (often tiny) write per skeleton entry; an unbuffered *os.File turns
	// each into a syscall. A 64 KiB buffer coalesces them. The buffer is
	// flushed AFTER writer.Close() returns, because some writers (e.g. the KBF
	// writer) only emit their payload in Close, so the buffer must outlive
	// Close. Output bytes are unchanged.
	//
	// The staged file sits beside the destination with its mode, and the
	// destination's directory is created only when the document commits.
	produced, werr := r.home().Produce(ctx, outputPath, doc.before, func(dst io.Writer) error {
		bw := bufio.NewWriterSize(dst, 64*1024)
		if err := writer.SetOutputWriter(bw); err != nil {
			return fmt.Errorf("set output: %w", err)
		}
		if err := r.runExecuteWrite(ctx, flowName, tools, feed, targetLang, writer, sourcePath, inputContent, label, doc, kept); err != nil {
			return err
		}
		// Close the writer first (lets writers that emit on Close, like KBF,
		// finish writing into the buffer), then flush the buffer to the file.
		if cerr := writer.Close(); cerr != nil {
			return fmt.Errorf("close writer %q: %w", label, cerr)
		}
		if ferr := bw.Flush(); ferr != nil {
			return fmt.Errorf("flush %q: %w", label, ferr)
		}
		return nil
	})
	if werr == nil {
		defer func() { _ = produced.Release() }()
		werr = doc.commit(ctx, produced)
	}
	if werr != nil {
		// The pre-flight cleared this path, so a failure at the destination is
		// a race (or a condition stat cannot see). Classify it the same way
		// rather than leaking the raw errno. A failure of the run itself is
		// the run's error, and travels as it is.
		if perr, ok := errors.AsType[*atomicfile.Error](werr); ok {
			return ClassifyOutputPathError(outputPath, outputDir, perr.Err)
		}
		// A run that edits its file in place reads the file it watches. A
		// save that lands during the read can make the reader fail on bytes
		// that are half old and half new, and the save is then the cause.
		if !IsMoved(werr) {
			if now, derr := r.home().Digest(outputPath); derr == nil && now != doc.before {
				return errors.Join(&filehome.MovedError{Path: outputPath, Before: doc.before, Now: now}, werr)
			}
		}
		return werr
	}
	r.reportLeftOut(doc.input, kept)
	return nil
}

// reportLeftOut hands the texts in kept to the caller (FileRunnerConfig.LeftOut).
func (r *FileRunner) reportLeftOut(path string, kept *LeftOut) {
	if texts := kept.Texts(); len(texts) > 0 && r.cfg.LeftOut != nil {
		r.cfg.LeftOut(path, texts)
	}
}

// RunStream runs the full read → process → write pipeline from an in-memory /
// streamed source to an io.Writer, with no temporary files for the document
// itself (AD-026 §6). It is the stream-based twin of RunFile. The container
// binding drives one archive entry through it (bytes in, bytes out) without
// staging the entry on disk. For a streaming-capable inner format the entry
// is never even buffered whole. fmtID is the already-detected format of the
// content (a container knows each entry's format); reader and writer are created
// and configured exactly as RunFile does.
func (r *FileRunner) RunStream(ctx context.Context, flowName string, tools []tool.Tool, in io.Reader, srcURI string, fmtID registry.FormatID, out io.Writer, targetLang string) error {
	reg := r.cfg.FormatReg
	reader, err := reg.NewReader(fmtID)
	if err != nil {
		return fmt.Errorf("no reader for %q: %w", fmtID, err)
	}
	if r.cfg.ConfigureReader != nil {
		if err := r.cfg.ConfigureReader(reader, fmtID); err != nil {
			reader.Close()
			return fmt.Errorf("configure reader for %q: %w", fmtID, err)
		}
	}
	writer, err := reg.NewWriter(fmtID)
	if err != nil {
		reader.Close()
		return fmt.Errorf("no writer for %q: %w", fmtID, err)
	}
	if err := r.configureWriter(writer, fmtID); err != nil {
		reader.Close()
		return err
	}

	// A writer that rebuilds its document from the original (OpenXML, ODF, EPUB,
	// AsciiDoc) gets it as bytes, one that could open a path included: a stream
	// has none. The source is then held whole and shared with the reader.
	var preReadContent []byte
	if _, ok := writer.(format.OriginalContentSetter); ok {
		content, rerr := io.ReadAll(safeio.DefaultBudget().Reader(in))
		if rerr != nil {
			reader.Close()
			return fmt.Errorf("read %q: %w", srcURI, &InputError{Err: rerr})
		}
		preReadContent = content
	}

	// Same format in and out (a container round-trips each entry), so wire a
	// skeleton exactly as the file path does, from the same streaming decision
	// that picks the feed, and fail the entry rather than repacking a
	// reconstruction of it.
	streaming := streamingFeed(reader, preReadContent)
	skeletonStore, skelErr := wireSkeleton(reader, writer, streaming)
	if skelErr != nil {
		reader.Close()
		return fmt.Errorf("cannot process %s: %w", srcURI, skelErr)
	}
	if skeletonStore != nil {
		defer skeletonStore.Close()
	}

	if err := writer.SetOutputWriter(out); err != nil {
		reader.Close()
		return fmt.Errorf("set output: %w", err)
	}

	label := filepath.Base(srcURI)
	var kept *LeftOut
	if skeletonStore != nil || preReadContent != nil {
		kept = &LeftOut{}
	}
	if streaming {
		// Streaming inner format: feed the reader directly from the source
		// stream; the entry is never buffered whole.
		if err := r.openReader(ctx, reader, &budgetedSource{Reader: safeio.DefaultBudget().Reader(in)}, srcURI, targetLang); err != nil {
			return err
		}
		if err := r.runExecuteWrite(ctx, flowName, tools, r.readerFeeder(ctx, reader, skeletonStore), targetLang, writer, "", preReadContent, label, nil, kept); err != nil {
			return err
		}
		return r.closeStream(writer, srcURI, kept)
	}

	// Buffered inner format.
	var source io.ReadCloser
	if preReadContent != nil {
		source = budgetedBytes(preReadContent)
	} else {
		source = &budgetedSource{Reader: safeio.DefaultBudget().Reader(in)}
	}
	parts, err := r.readParts(ctx, reader, source, srcURI, targetLang)
	if err != nil {
		return err
	}
	if err := r.runExecuteWrite(ctx, flowName, tools, sliceFeeder(parts), targetLang, writer, "", preReadContent, label, nil, kept); err != nil {
		return err
	}
	return r.closeStream(writer, srcURI, kept)
}

// closeStream ends what RunStream wrote.
func (r *FileRunner) closeStream(writer format.DataFormatWriter, name string, kept *LeftOut) error {
	if err := writer.Close(); err != nil {
		return err
	}
	r.reportLeftOut(name, kept)
	return nil
}

// openInput opens one input of the run (openBudgetedFile).
func (r *FileRunner) openInput(path string) (io.ReadCloser, error) {
	return openBudgetedFile(r.cfg.ProjectRoot, path)
}

// ProjectRootSetter is implemented by a tool or writer that reads a file the
// content names (a Media URI, a source path): it then reads it only through
// the project directory. The runner sets it before the run, with "" when the
// run has no project.
type ProjectRootSetter interface {
	SetProjectRoot(root string)
}

// bindProjectRoot hands root to v when v reads files the content names.
func bindProjectRoot(v any, root string) {
	if s, ok := v.(ProjectRootSetter); ok {
		s.SetProjectRoot(root)
	}
}

// openInRoot opens path through the root when it lies beneath root, decided
// by directory identity rather than spelling (rootpath.Open), and as named
// otherwise: a path beneath no root is one a person named.
func openInRoot(root, path string) (*os.File, error) {
	return rootpath.Open(root, path)
}

// readInput reads one input of the run whole, through rootpath when it lies
// beneath the project (openInRoot).
func (r *FileRunner) readInput(path string) ([]byte, error) {
	f, err := openInRoot(r.cfg.ProjectRoot, path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(safeio.DefaultBudget().Reader(f))
}
