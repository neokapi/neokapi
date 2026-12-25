package host

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/comment"
	"github.com/neokapi/neokapi/core/diffscope"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/termtext"
)

// readScopedSource reads a file a diff-scoped check covers. A test replaces it
// to show that a file the diff does not name is never read.
var readScopedSource = os.ReadFile

// onDisk is where a diff of the working tree finds its files.
const onDisk = "on disk"

// diffSource is a parsed diff and the directory its paths are relative to.
type diffSource struct {
	// label says where the diff came from, for the report.
	label string
	root  string
	files []diffscope.File
	// objects holds each file as the diff leaves it, when that version is in
	// git's objects and not in the working tree. It is nil for a diff of the
	// working tree.
	objects *gitObjects
}

// read returns the file at abs, whose path in the diff is path, as the diff
// leaves it.
func (s *diffSource) read(ctx context.Context, path, abs string) ([]byte, error) {
	if s.objects != nil {
		return readScopedObject(ctx, s.objects, path)
	}
	return readScopedSource(abs)
}

// where names the version of the files a diff is held to, for a message.
func (s *diffSource) where() string {
	if s.objects != nil {
		return s.objects.where
	}
	return onDisk
}

func (s *diffSource) close() {
	if s != nil {
		_ = s.objects.close()
	}
}

// oneDiffSource refuses a check given more than one diff, each named by the
// flag or parameter that gave it.
func oneDiffSource(named ...string) error {
	if len(named) < 2 {
		return nil
	}
	last := len(named) - 1
	return fmt.Errorf("%s and %s each name a diff; pass one", strings.Join(named[:last], ", "), named[last])
}

// diffSourceFromFlags reads the diff named by --diff-file, --diff-against,
// --staged or --diff-range, or returns nil when the check is not scoped to a
// diff.
func (a *App) diffSourceFromFlags(cmd Command) (*diffSource, error) {
	file, _ := cmd.Flags().GetString("diff-file")
	against, _ := cmd.Flags().GetString("diff-against")
	staged, _ := cmd.Flags().GetBool("staged")
	commits, _ := cmd.Flags().GetString("diff-range")
	var named []string
	for _, source := range []struct {
		flag string
		set  bool
	}{{"--diff-file", file != ""}, {"--diff-against", against != ""}, {"--staged", staged}, {"--diff-range", commits != ""}} {
		if source.set {
			named = append(named, source.flag)
		}
	}
	if err := oneDiffSource(named...); err != nil {
		return nil, err
	}
	ctx := CmdContext(cmd)
	switch {
	case staged:
		cwd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		return gitDiffStaged(ctx, cwd)
	case commits != "":
		cwd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		return gitDiffRange(ctx, cwd, commits)
	case file != "":
		var data []byte
		var err error
		if file == StdinName {
			data, err = io.ReadAll(cmd.InOrStdin())
		} else {
			data, err = os.ReadFile(file)
		}
		if err != nil {
			return nil, fmt.Errorf("read the diff %s: %w", DisplayName(file), err)
		}
		cwd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		return parsedDiff(ctx, file, data, cwd)
	case against != "":
		cwd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		return gitDiffAgainst(ctx, cwd, against)
	}
	return nil, nil
}

// parsedDiff parses a supplied diff. git writes paths relative to the top of
// the work tree whatever directory it ran in, so inside a work tree they resolve
// against its top, and elsewhere against dir.
func parsedDiff(ctx context.Context, label string, data []byte, dir string) (*diffSource, error) {
	files, err := diffscope.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("parse the diff %s: %w", DisplayName(label), err)
	}
	root := dir
	if top, err := gitOutput(ctx, dir, "rev-parse", "--show-toplevel"); err == nil {
		root = strings.TrimSpace(string(top))
	}
	return &diffSource{label: label, root: root, files: files}, nil
}

// gitDiffAgainst diffs the working tree in dir against rev, read-only, and adds
// every untracked file as wholly added: an untracked file is part of the change
// the working tree holds, and git diff does not show it.
func gitDiffAgainst(ctx context.Context, dir, rev string) (*diffSource, error) {
	if strings.HasPrefix(rev, "-") {
		return nil, fmt.Errorf("%q is not a revision", rev)
	}
	top, err := gitOutput(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("--diff-against needs a git work tree: %w", err)
	}
	root := strings.TrimSpace(string(top))
	out, err := gitOutput(ctx, root, slices.Concat(gitDiffArgs, []string{"--end-of-options", rev, "--"})...)
	if err != nil {
		return nil, fmt.Errorf("git diff %s: %w", rev, err)
	}
	files, err := diffscope.Parse(out)
	if err != nil {
		return nil, fmt.Errorf("parse git diff %s: %w", rev, err)
	}
	untracked, err := gitOutput(ctx, root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, fmt.Errorf("list untracked files: %w", err)
	}
	for path := range strings.SplitSeq(string(untracked), "\x00") {
		if path == "" {
			continue
		}
		files = append(files, diffscope.File{
			NewPath: path,
			Status:  diffscope.Added,
			Changes: []diffscope.Change{{Lines: format.LineRange{First: 1, Last: math.MaxInt}}},
		})
	}
	return &diffSource{label: "git diff " + rev, root: root, files: files}, nil
}

func gitOutput(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	return out, nil
}

// diffCheckRun is what one diff-scoped check resolves before it reads a file.
type diffCheckRun struct {
	src *diffSource
	// named narrows the check to these files when non-empty.
	named []string
	cmd   Command
	opts  checkRunOptions
	// voice and vocab resolve governance per file. voice is nil when a profile
	// was named explicitly and opts already holds it.
	voice *checkVoice
	vocab *checkTerms
	// unread collects the changed files the recipe declares in a format no
	// installed reader opens. It is nil when the check names its files.
	unread *UnreadSet
	// held is the language each declared bilingual file holds its
	// translation in, by scope key, so a block it holds is named with its
	// edition.
	held map[string]model.LocaleID
}

// runDiffCheck checks the content blocks a diff touches, each block whole, and
// reports every file the diff names with what became of it.
//
// Inside a project only declared content is checked, and a changed file outside
// it is listed as out of scope. Outside a project every file a format reads is
// checked. A file whose touched content cannot be located did not run, and so
// does the check as a whole. A file the diff does not name is never read.
func (a *App) runDiffCheck(ctx context.Context, run diffCheckRun) (check.Report, error) {
	defer run.src.close()
	declared, recipe, err := a.declaredContent(ctx, run)
	if err != nil {
		return check.Report{}, err
	}
	editions, held := a.declaredEditions(run)
	run.held = held
	var named map[string]bool
	if len(run.named) > 0 {
		named = map[string]bool{}
		for _, n := range run.named {
			named[scopeKey(n)] = true
		}
	} else {
		run.unread = a.newUnreadSet()
	}

	files := slices.Clone(run.src.files)
	slices.SortStableFunc(files, func(x, y diffscope.File) int { return strings.Compare(x.Path(), y.Path()) })
	scope := &check.Scope{Diff: run.src.label, Files: []check.ScopeFile{}}
	var diags []check.Diagnostic
	checked := 0
	for _, f := range files {
		abs := filepath.Join(run.src.root, filepath.FromSlash(f.Path()))
		entry := check.ScopeFile{Path: displayRelative(abs)}
		key := scopeKey(abs)
		switch {
		case named != nil && !named[key]:
			entry.Status, entry.Reason = check.ScopeOutOfScope, "not among the files named"
		case f.Status == diffscope.Deleted:
			entry.Status = check.ScopeDeleted
		case declared != nil && declared[key] == "":
			entry.Status, entry.Reason = check.ScopeOutOfScope, "not content "+recipe+" declares"
			if u, ok := editions[key]; ok {
				src := displayRelative(u.SourcePath)
				entry.Reason = fmt.Sprintf("the %s edition of %s, and a check of a diff covers source content: "+
					"to check the translation, run `kapi check %s --target %s --target-lang %s`",
					u.Locale, src, termtext.ShellArg(src), termtext.ShellArg(entry.Path), termtext.ShellArg(u.Locale))
			}
		default:
			// The recipe binds a format under the path as it resolved it.
			path := abs
			if declared != nil {
				path = declared[key]
			}
			fileDiags, blocks, err := a.checkDiffFile(ctx, run, f, path, &entry)
			if err != nil {
				return check.Report{}, err
			}
			diags = append(diags, fileDiags...)
			checked += blocks
		}
		scope.Files = append(scope.Files, entry)
	}

	report := run.opts.execution.report(ctx, a, run.cmd, check.Target{Kind: "diff", File: run.src.label, Blocks: checked}, diags)
	report.Scope = scope
	report.Decide()
	run.unread.Report(&report)
	run.unread.warn(a, run.cmd)
	return report, nil
}

// blockLocator reads one changed file's content into its blocks and the extent
// of each in that content. It is where a diff-scoped check learns a file's
// blocks, so a provider other than a format reader plugs in by returning one
// from locatorFor.
type blockLocator func(ctx context.Context, content []byte) (scopedRead, error)

// locatorFor returns how to locate the blocks of the changed file at path, or
// nil when nothing reads it. A format reader locates them by aligning its
// skeleton with the content. A file read for its comments is located by its
// language's comment provider, which also brings the analyzers its comments are
// checked with. When a recipe declares the comments of a file a reader parses,
// the comment blocks join the reader's, and when it declares the file for its
// comments alone they are its only blocks.
func (a *App) locatorFor(ctx context.Context, run diffCheckRun, path string) blockLocator {
	fmtName, cfg := run.opts.formats.forFile(a, path)
	directives := run.opts.formats.directivesFor(path)
	if p, ok := a.commentLayerFor(ctx, path, fmtName); ok {
		return func(_ context.Context, content []byte) (scopedRead, error) {
			layer, err := locateComments(path, content, p, directives)
			if err != nil {
				return scopedRead{}, err
			}
			return scopedRead{blocks: layer.blocks, extents: layer.extents, analyzers: layer.analyzers, unread: layer.unread, comments: layer.located}, nil
		}
	}
	// The format is the one the content read names: a changed .xlf is XLIFF
	// 1.2 or XLIFF 2 by what the version under check holds.
	named := fmtName
	if named == "" {
		detected, err := a.FormatReg.Detect(path, registry.DetectOptions{ExtensionOnly: true})
		if err != nil || detected == "" {
			return nil
		}
	}
	formatOf := func(content []byte) string {
		if named != "" {
			return named
		}
		detected, err := a.FormatReg.Detect(path, registry.DetectOptions{
			Content: func() (io.ReadSeeker, error) { return bytes.NewReader(content), nil },
		})
		if err != nil {
			return ""
		}
		return string(detected)
	}
	if run.opts.formats.commentsOnly(path) {
		return func(ctx context.Context, content []byte) (scopedRead, error) {
			layer, err := a.declaredComments(ctx, path, formatOf(content), content, directives)
			if err != nil {
				return scopedRead{}, err
			}
			return scopedRead{blocks: layer.blocks, extents: layer.extents, analyzers: layer.analyzers, unread: layer.unread, comments: layer.located}, nil
		}
	}
	declared := run.opts.formats.commentsFor(path)
	source := run.opts.source(a)
	return func(ctx context.Context, content []byte) (scopedRead, error) {
		fmtName := formatOf(content)
		read, err := a.readWithExtents(ctx, path, content, fmtName, cfg, source)
		if err != nil || !declared {
			return read, err
		}
		layer, err := a.declaredComments(ctx, path, fmtName, content, directives)
		if err != nil {
			return scopedRead{}, err
		}
		read.blocks = append(read.blocks, layer.blocks...)
		read.extents = append(read.extents, layer.extents...)
		read.analyzers = append(read.analyzers, layer.analyzers...)
		read.unread = layer.unread
		read.comments = layer.located
		return read, nil
	}
}

// checkDiffFile reads one changed file once, locates its blocks, and checks the
// ones the change touched. It fills entry with the outcome and returns the
// findings and how many blocks it checked.
func (a *App) checkDiffFile(ctx context.Context, run diffCheckRun, f diffscope.File, abs string, entry *check.ScopeFile) ([]check.Diagnostic, int, error) {
	locate := a.locatorFor(ctx, run, abs)
	if locate == nil {
		entry.Status, entry.Reason = check.ScopeNoReader, "no format reads this file"
		// A file whose comments a plugin reads names that plugin, and a check over
		// the project's content counts it as unread.
		if missing := a.missingCommentReader(abs); missing != nil {
			run.unread.Skip(missing, entry.Path, "")
			entry.Reason = noReaderReason(missing, "")
		}
		return nil, 0, nil
	}
	content, err := run.src.read(ctx, f.Path(), abs)
	if err != nil {
		return nil, 0, fmt.Errorf("read %s: %w", entry.Path, err)
	}
	read, err := locate(ctx, content)
	if format, _ := run.opts.formats.forFile(a, abs); run.unread.Skip(err, entry.Path, format) {
		entry.Status = check.ScopeNoReader
		entry.Reason = noReaderReason(err, format, a.discoveredPlugins()...)
		return nil, 0, nil
	}
	// A changed file that does not parse is a failing finding, and the check
	// reads the other files the diff names.
	if d, ok := readFailure(asReadFailure(err), entry.Path); ok {
		entry.Status, entry.Reason = check.ScopeDidNotRun, err.Error()
		return []check.Diagnostic{d}, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	// A file whose touched blocks cannot be told apart is still checked
	// whole, so the reason ends with the command that does it.
	whole := fmt.Sprintf("; to check the whole file, run `kapi check %s`", termtext.ShellArg(entry.Path))
	notRun := func(reason string) ([]check.Diagnostic, int, error) {
		entry.Status, entry.Reason = check.ScopeDidNotRun, reason+whole
		return nil, 0, nil
	}
	// Content that could not be read into blocks at all leaves the file's
	// blocks unknown, so finding none says nothing.
	if read.unread != nil {
		entry.Status, entry.Reason = check.ScopeDidNotRun, read.unread.Error()
		return nil, 0, nil
	}
	if len(read.blocks) == 0 {
		entry.Status = check.ScopeNoContent
		return nil, 0, nil
	}
	switch {
	case f.Binary:
		return notRun("the diff reports a binary change, which names no lines")
	case read.unlocated != nil:
		return notRun(read.unlocated.Error())
	}
	if err := verifyPostImage(f, content, run.src.where()); err != nil {
		return nil, 0, fmt.Errorf("%s: %w", entry.Path, err)
	}
	located := map[string]bool{}
	for _, x := range read.extents {
		located[x.Block] = true
	}
	for _, c := range read.confined {
		located[c.Region.Block] = true
	}
	for _, b := range read.blocks {
		if !located[b.ID] {
			return notRun(fmt.Sprintf("block %s has no position in the file", blockKey(b)))
		}
	}

	touchedExtents := diffscope.Touched(read.extents, f.Changes)
	if len(diffscope.Bordered(touchedExtents, f.Changes)) > 0 {
		touchedExtents = settleBordered(ctx, locate, f, content, touchedExtents)
	}
	// A block confined to a region may sit on any line the region covers, so a
	// change on those lines may touch it, and its content is not checked. The
	// blocks the file places exactly are checked either way.
	unplaced := touchedConfined(read, f.Changes, run.held[scopeKey(abs)])
	lines := map[string]format.LineRange{}
	for _, x := range touchedExtents {
		if _, seen := lines[x.Block]; !seen {
			lines[x.Block] = x.Lines
		}
	}
	var touched []*model.Block
	byKey := map[string]format.LineRange{}
	for _, b := range read.blocks {
		if l, ok := lines[b.ID]; ok {
			touched = append(touched, b)
			byKey[blockKey(b)] = l
			entry.Blocks = append(entry.Blocks, check.ScopeBlock{Block: blockKey(b), Lines: l})
		}
	}
	switch {
	case unplaced != "":
		entry.Status, entry.Reason = check.ScopeDidNotRun, unplaced+whole
	case len(touched) == 0:
		entry.Status = check.ScopeUntouched
	default:
		entry.Status = check.ScopeChecked
	}
	if len(touched) == 0 {
		return nil, 0, nil
	}

	g, err := a.governFile(ctx, run.voice, run.vocab, abs, run.opts.here())
	if err != nil {
		return nil, 0, err
	}
	opts := run.opts.govern(g)
	if read.comments != nil {
		opts.change = &commentChange{kinds: lineKinds(read.comments, content), added: addedLines(f.Changes)}
	}
	opts.execution.recordContexts(entry.Path, "", opts, touched)
	// The analyzers the file's provider brings run over the touched blocks, and
	// are recorded as a whole-file check records them.
	diags, err := recordProviderAnalyzers(ctx, read.analyzers, touched, entry.Path, opts.execution)
	if err != nil {
		return nil, 0, err
	}
	// Document-scope rules read the whole file the change touched.
	opts.documentBlocks = read.blocks
	fileDiags, err := a.collectFileDiagnostics(ctx, touched, entry.Path, opts)
	if err != nil {
		return nil, 0, err
	}
	diags = append(diags, fileDiags...)
	opts.stampPoints(diags, touched)
	fingerprints := map[string]string{}
	if read.comments != nil {
		for i, b := range read.comments.Blocks() {
			fingerprints[blockKey(b)] = comment.Fingerprint(content, read.comments.Comments[i])
		}
	}
	for i := range diags {
		if l, ok := byKey[diags[i].Location.Block]; ok && diags[i].Location.Block != "" {
			diags[i].Location.Lines = &l
			diags[i].Location.CommentSHA256 = fingerprints[diags[i].Location.Block]
		}
	}
	return diags, len(touched), nil
}

// settleBordered narrows a scope a deletion widened: a block the deletion only
// borders is dropped when the file as it was before the change holds the same
// block on the same lines. It rebuilds that pre-image from the diff and locates
// its blocks the same way, a second parse that happens only here. Anything that
// stops it keeps the wider scope.
func settleBordered(ctx context.Context, locate blockLocator, f diffscope.File, post []byte, touched []format.Extent) []format.Extent {
	pre, err := f.PreImage(post)
	if err != nil || pre == nil {
		return touched
	}
	read, err := locate(ctx, pre)
	if err != nil || read.unlocated != nil || read.unread != nil {
		return touched
	}
	return diffscope.Settle(f, post, touched, pre, read.extents)
}

// touchedConfined names the confined content blocks whose region a change's
// lines reach, each with the lines it could sit on, as the reason the file did
// not run. It returns "" when no change reaches one.
func touchedConfined(read scopedRead, changes []diffscope.Change, held model.LocaleID) string {
	keys := map[string]string{}
	for _, b := range read.blocks {
		keys[b.ID] = blockKey(b)
		// A bilingual file's block is named with the edition it holds:
		// key@locale.
		if held != "" {
			keys[b.ID] += "@" + string(held)
		}
	}
	var regions []format.Extent
	reasons := map[string]string{}
	for _, c := range read.confined {
		if _, ok := keys[c.Region.Block]; ok {
			regions = append(regions, c.Region)
			reasons[c.Region.Block] = c.Reason
		}
	}
	hit := diffscope.Touched(regions, changes)
	if len(hit) == 0 {
		return ""
	}
	const named = 3
	var parts []string
	for _, x := range hit[:min(len(hit), named)] {
		parts = append(parts, fmt.Sprintf("block %s (somewhere in lines %d-%d)", keys[x.Block], x.Lines.First, x.Lines.Last))
	}
	if len(hit) > named {
		parts = append(parts, fmt.Sprintf("%d more", len(hit)-named))
	}
	return fmt.Sprintf("the change touches lines where %s cannot be located exactly: %s", strings.Join(parts, ", "), reasons[hit[0].Block])
}

// scopedRead is one file read for a diff-scoped check.
type scopedRead struct {
	blocks  []*model.Block
	extents []format.Extent
	// confined are the blocks the file's structure confines to a region of it
	// without placing them exactly.
	confined []format.Confined
	// unlocated says why the blocks could not be placed in the file, and is nil
	// when extents and confined locate them.
	unlocated error
	// unread says why some of the file's content could not be read into blocks
	// at all, such as declared comments a provider could not place. The file did
	// not run even when no block was found.
	unread error
	// analyzers are what the provider that located the blocks runs beside the
	// checkset, over the blocks a change touched. A format reader brings none.
	analyzers []providerAnalyzer
	// comments is what a comment provider located in the file, nil when no
	// comment layer reads it.
	comments *comment.File
}

// readWithExtents reads content once with a skeleton store wired, returning the
// translatable blocks and where each sits in content. source is the language
// the content is read in, the language of the project the check acts on.
func (a *App) readWithExtents(ctx context.Context, path string, content []byte, fmtName string, cfg map[string]any, source string) (scopedRead, error) {
	a.recordFormatPlugin(ctx, path, fmtName)
	reader, err := a.FormatReg.NewReader(registry.FormatID(fmtName))
	if err != nil {
		return scopedRead{}, fmt.Errorf("no reader for %q: %w", fmtName, err)
	}
	defer reader.Close()
	if err := applyFormatConfig(reader, cfg); err != nil {
		return scopedRead{}, fmt.Errorf("apply format config for %q: %w", filepath.Base(path), err)
	}
	var store *format.SkeletonStore
	if emitter, ok := reader.(format.SkeletonStoreEmitter); ok {
		store = format.NewMemorySkeletonStore()
		emitter.SetSkeletonStore(store)
	}
	doc := &model.RawDocument{
		URI:          path,
		SourceLocale: model.LocaleID(source),
		Encoding:     a.InputEncoding(),
		Reader:       io.NopCloser(bytes.NewReader(content)),
	}
	if err := format.OpenDocument(ctx, reader, doc); err != nil {
		return scopedRead{}, fmt.Errorf("open %q: %w", filepath.Base(path), err)
	}
	var out scopedRead
	var readErr error
	for result := range reader.Read(ctx) {
		if result.Error != nil {
			readErr = fmt.Errorf("read %q: %w", filepath.Base(path), result.Error)
			break
		}
		if result.Part == nil || result.Part.Type != model.PartBlock {
			continue
		}
		if b, ok := result.Part.Resource.(*model.Block); ok && b.Translatable {
			out.blocks = append(out.blocks, b)
		}
	}
	if readErr != nil {
		return scopedRead{}, readErr
	}
	if store == nil {
		out.unlocated = fmt.Errorf("the %s format keeps no record of where its content sits in the file", fmtName)
		return out, nil
	}
	if err := store.Flush(); err != nil {
		return scopedRead{}, err
	}
	al, err := format.LocateFromSkeleton(content, store)
	out.extents, out.confined, out.unlocated = al.Extents, al.Confined, err
	return out, nil
}

// verifyPostImage confirms that every line the diff shows is the file's line at
// that number, in the content read from where. A diff taken from another tree
// would otherwise scope the wrong blocks with nothing to show for it.
func verifyPostImage(f diffscope.File, content []byte, where string) error {
	if len(f.PostLines) == 0 {
		return nil
	}
	lines := strings.Split(string(content), "\n")
	numbers := make([]int, 0, len(f.PostLines))
	for n := range f.PostLines {
		numbers = append(numbers, n)
	}
	slices.Sort(numbers)
	for _, n := range numbers {
		want := f.PostLines[n]
		got := ""
		if n >= 1 && n <= len(lines) {
			got = lines[n-1]
		}
		if n < 1 || n > len(lines) || got != want {
			msg := fmt.Sprintf("the diff does not match the file: line %d is %q in the diff and %q %s", n, want, got, where)
			if where == onDisk {
				msg += ". Take the diff from the working tree being checked"
			}
			return errors.New(msg)
		}
	}
	return nil
}

// declaredEditions maps each translation file the recipe declares for its
// content, by scope key, to the source and language it is the edition of, and
// each declared bilingual file that keeps its translation in it to the
// language it holds. Both are empty outside a project, and for a diff read
// from git's objects.
func (a *App) declaredEditions(run diffCheckRun) (map[string]VerifyUnit, map[string]model.LocaleID) {
	projectPath, err := ResolveProjectPath(run.cmd)
	if err != nil || projectPath == "" || run.src.objects != nil {
		return nil, nil
	}
	proj, err := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return nil, nil
	}
	root := filepath.Dir(projectPath)
	resolved, err := project.NewProjectContext(proj, projectPath).ResolveContent(a.FormatReg)
	if err != nil {
		return nil, nil
	}
	editions := map[string]VerifyUnit{}
	held := map[string]model.LocaleID{}
	for _, rf := range resolved {
		for _, u := range a.unitsOfFile(proj, root, rf, "") {
			editions[scopeKey(u.TargetPath)] = u
		}
		if rf.Item != nil && rf.Item.Target == "" && a.editionsOf(rf.Format) == change.EditionsInFile {
			declared := a.declaredLanguages(root, rf.Format, rf.Path, model.LocaleID(ResolveSourceLocale("", proj.Defaults.SourceLanguage)))
			if loc := heldLocale(rf.Relative, declared, rf.Item.ResolvedTargetLanguages(nil, proj.Defaults)); loc != "" {
				held[scopeKey(rf.Path)] = loc
			}
		}
	}
	return editions, held
}

// declaredContent maps each file of the project's declared content from its
// scope key to the path the recipe resolved, and returns the recipe's name.
// Both are empty outside a project.
//
// A diff of the working tree resolves the files the recipe matches on disk. A
// diff whose files are read from git's objects resolves the paths it names
// instead, each detected from its object, and binds their formats for the run.
// A file the working tree lacks, or holds in another version, is then declared
// as the version the diff leaves.
func (a *App) declaredContent(ctx context.Context, run diffCheckRun) (map[string]string, string, error) {
	projectPath, err := ResolveProjectPath(run.cmd)
	if err != nil || projectPath == "" {
		return nil, "", err
	}
	proj, err := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return nil, "", fmt.Errorf("load project: %w", err)
	}
	recipe := filepath.Base(projectPath)
	if run.src.objects != nil {
		return a.declaredObjects(ctx, run, proj, projectPath), recipe, nil
	}
	files, err := a.projectSourceFiles(proj, filepath.Dir(projectPath))
	if err != nil {
		return nil, "", err
	}
	declared := make(map[string]string, len(files))
	for _, f := range files {
		declared[scopeKey(f)] = f
	}
	return declared, recipe, nil
}

// declaredObjects is declaredContent for a diff read from git's objects.
func (a *App) declaredObjects(ctx context.Context, run diffCheckRun, proj *project.KapiProject, projectPath string) map[string]string {
	pctx := project.NewProjectContext(proj, projectPath)
	dir := scopeKey(pctx.ProjectDir)
	keys := map[string]string{}
	paths := map[string]string{}
	var rels []string
	for _, f := range run.src.files {
		if f.Status == diffscope.Deleted {
			continue
		}
		key := scopeKey(filepath.Join(run.src.root, filepath.FromSlash(f.Path())))
		if rel, ok := projectRelPath(dir, key); ok {
			keys[rel], paths[rel] = key, f.Path()
			rels = append(rels, rel)
		}
	}
	content := func(rel string) (io.ReadSeeker, error) {
		data, err := readScopedObject(ctx, run.src.objects, paths[rel])
		if err != nil {
			return nil, err
		}
		return bytes.NewReader(data), nil
	}
	resolved := pctx.ResolvePaths(a.FormatReg, rels, content)
	if a.FormatFlag == "" {
		run.opts.formats.rebind(proj, pctx, rels, resolved)
	}
	declared := make(map[string]string, len(resolved))
	for _, rf := range resolved {
		declared[keys[filepath.ToSlash(rf.Relative)]] = rf.Path
	}
	return declared
}

// scopeKey is a path in absolute, symlink-free form, so a path git reports and
// a path a recipe resolves compare equal whichever spelling of one directory
// each used (macOS /var and /private/var).
func scopeKey(path string) string {
	return NormalizeCheckoutPath(path)
}

// displayRelative names a path the way a user in the working directory would.
func displayRelative(abs string) string {
	cwd, err := os.Getwd()
	if err != nil {
		return abs
	}
	if rel, err := filepath.Rel(scopeKey(cwd), scopeKey(abs)); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return abs
}
