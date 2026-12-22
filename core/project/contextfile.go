package project

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/ignore"
	"github.com/neokapi/neokapi/core/model"
	"gopkg.in/yaml.v3"
)

// Context files.
//
// The recipe addresses folders and files. What is true of one part of a
// file (a slot kind, an exact limit, a note for the translator, text that
// stays as written) is stated beside the content, in a context file:
//
//   - `.kapictx.yaml` in a folder applies to every file in the folder and
//     below it;
//   - `<file>.kapictx.yaml` beside one file applies to that file, and its
//     `blocks:` entries apply to the blocks of the file they match.
//
// A context file may also place its content at coordinates and a channel the
// recipe declares. It binds no governance: a voice or a terms store is bound
// at a point in the recipe.
//
// The context files are read when the recipe is loaded (LoadContextFiles) and
// travel with it in the governance document, so a venue resolves the same
// facts a checkout does.

// ContextFileName is the name of a folder's context file.
const ContextFileName = ".kapictx.yaml"

// ContextFileSuffix ends the name of a file's context file:
// `en.json.kapictx.yaml` describes `en.json`.
const ContextFileSuffix = ".kapictx.yaml"

// ContextFile is one context file as written.
type ContextFile struct {
	// Coordinates place the content at a point on the axes the recipe
	// declares.
	Coordinates map[string]string `yaml:"coordinates,omitempty" json:"coordinates,omitempty"`
	// Channel places the content at a channel the recipe declares, in the
	// qualified `profile/channel` form.
	Channel string `yaml:"channel,omitempty" json:"channel,omitempty"`
	// Slot holds the slot facts: kind, max_chars, max_lines, note and
	// translate.
	constraint.Slot `yaml:",inline"`
	// Blocks are the entries that state facts for some blocks of the file. A
	// folder's context file holds none.
	Blocks []ContextBlockEntry `yaml:"blocks,omitempty" json:"blocks,omitempty"`
}

// ContextBlockEntry states facts for the blocks of one file that match it:
// its key globs and its signals, as a constraint.BlockRule matches them.
type ContextBlockEntry struct {
	// Keys are globs over a block's key, its name in the file: `*` matches
	// any run of characters, dots included, and `?` one character.
	Keys []string `yaml:"keys,omitempty" json:"keys,omitempty"`
	// Signals are globs over the properties a reader records on a block,
	// keyed by property name, such as `androidxml.product: tablet`.
	Signals map[string]string `yaml:"signals,omitempty" json:"signals,omitempty"`
	// Channel places the matching blocks at a channel of their own.
	Channel string `yaml:"channel,omitempty" json:"channel,omitempty"`
	// Coordinates place the matching blocks at coordinates of their own.
	Coordinates map[string]string `yaml:"coordinates,omitempty" json:"coordinates,omitempty"`
	// Slot holds the slot facts of the matching blocks.
	constraint.Slot `yaml:",inline"`
}

// rule is the entry as the constraint layer matches and applies it.
func (e ContextBlockEntry) rule() constraint.BlockRule {
	return constraint.BlockRule{Keys: e.Keys, Signals: e.Signals, Constraints: e.Slot}
}

// Matches reports whether the entry matches the block.
func (e ContextBlockEntry) Matches(b constraint.BlockRef) bool { return e.rule().Matches(b) }

// Describe names the blocks the entry matches, "nav.*" or
// "tab_*;androidxml.product=tablet".
func (e ContextBlockEntry) Describe() string { return e.rule().Describe() }

// contextFileKeys and contextEntryKeys are the keys a context file and a
// block entry may hold.
var (
	contextSlotKeys  = []string{"kind", "max_chars", "max_lines", "note", "translate"}
	contextFileKeys  = append([]string{"coordinates", "channel", "blocks"}, contextSlotKeys...)
	contextEntryKeys = append([]string{"keys", "signals", "channel", "coordinates"}, contextSlotKeys...)
)

// governanceKeys are recipe keys that bind governance, which a context file
// cannot hold.
var governanceKeys = map[string]bool{
	"voice": true, "termstore": true, "terms": true, "profiles": true, "surface": true,
	"allowance": true, "channels": true, "redaction": true,
}

// ParseContextFile reads a context file. name is its project-relative path,
// which errors name. A folder's context file holds no `blocks:`.
func ParseContextFile(name string, data []byte) (*ContextFile, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	cf := &ContextFile{}
	if len(root.Content) == 0 {
		return cf, nil
	}
	doc := root.Content[0]
	if doc.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: want a mapping of facts, such as `kind: label`", name)
	}
	folder := path.Base(name) == ContextFileName
	if err := checkContextKeys(name, "", doc, contextFileKeys); err != nil {
		return nil, err
	}
	for i := 0; i+1 < len(doc.Content); i += 2 {
		if doc.Content[i].Value != "blocks" {
			continue
		}
		v := doc.Content[i+1]
		if folder {
			return nil, fmt.Errorf("%s: line %d: blocks: a folder's context file applies to whole files; state facts for blocks in `<file>%s` beside the file", name, doc.Content[i].Line, ContextFileSuffix)
		}
		if v.Kind != yaml.SequenceNode {
			return nil, fmt.Errorf("%s: line %d: blocks: want a list of entries, each with `keys:` or `signals:`", name, v.Line)
		}
		for j, e := range v.Content {
			if e.Kind != yaml.MappingNode {
				return nil, fmt.Errorf("%s: line %d: blocks[%d]: want a mapping", name, e.Line, j)
			}
			if err := checkContextKeys(name, fmt.Sprintf("blocks[%d].", j), e, contextEntryKeys); err != nil {
				return nil, err
			}
		}
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(cf); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return cf, nil
}

// checkContextKeys rejects a key a context file or a block entry does not
// hold, and says where a governance key belongs.
func checkContextKeys(name, at string, node *yaml.Node, allowed []string) error {
	for i := 0; i+1 < len(node.Content); i += 2 {
		key := node.Content[i].Value
		if slices.Contains(allowed, key) {
			continue
		}
		line := node.Content[i].Line
		switch {
		case key == "channels":
			return fmt.Errorf("%s: line %d: %schannels: a context file names one point with `channel: profile/channel`; add an entry for each further channel", name, line, at)
		case key == "constraints":
			return fmt.Errorf("%s: line %d: %sconstraints: write the facts directly, such as `kind: label` and `max_chars: 24`", name, line, at)
		case governanceKeys[key]:
			return fmt.Errorf("%s: line %d: %s%s: a context file binds no governance; bind it at a point in %s and place the content there with `channel:` or `coordinates:`", name, line, at, key, RecipeFileName)
		}
		return fmt.Errorf("%s: line %d: %s%s: unknown key (want one of %s)", name, line, at, key, strings.Join(allowed, ", "))
	}
	return nil
}

// IsContextFileName reports whether a file's base name is a context file's.
func IsContextFileName(base string) bool {
	return base == ContextFileName || strings.HasSuffix(base, ContextFileSuffix)
}

// ContextFileFor returns the project-relative path of the context file that
// describes the file at rel.
func ContextFileFor(rel string) string { return rel + ContextFileSuffix }

// FolderContextFile returns the project-relative path of the context file of
// the folder dir, "" or "." for the project root.
func FolderContextFile(dir string) string {
	if dir == "" || dir == "." {
		return ContextFileName
	}
	return strings.TrimSuffix(dir, "/") + "/" + ContextFileName
}

// skipContextDir reports a directory no context file is read from: a hidden
// one (.git, .kapi) and installed dependencies.
func skipContextDir(name string) bool {
	return strings.HasPrefix(name, ".") || name == "node_modules"
}

// LoadContextFiles reads the context files that can apply to the project's
// content from fsys, the project directory: the folder context files of the
// folders on the way to each content item's files, and every context file
// beneath the fixed directory of an item's pattern. Hidden directories and
// node_modules are not read. The files are held on the project
// (ContextFiles) and checked against the recipe (validateContextFiles).
//
// The same fsys walk serves a checkout's working tree and the tree of a git
// commit, so both compute the same governance document.
func (p *KapiProject) LoadContextFiles(fsys fs.FS) error {
	return p.loadContextFiles(fsys, nil)
}

// loadContextFiles is LoadContextFiles. A non-nil disk is the directory fsys
// reads, and lets the walk reuse what an earlier load in this process saw in
// a folder that has not changed since (scanRootDir).
func (p *KapiProject) loadContextFiles(fsys fs.FS, disk *diskRoot) error {
	if p == nil {
		return nil
	}
	found := map[string][]byte{}
	tried := map[string]bool{}
	read := func(name string) {
		if tried[name] {
			return
		}
		tried[name] = true
		data, err := fs.ReadFile(fsys, name)
		if err == nil {
			found[name] = data
		}
	}
	dirs := p.contentDirs()
	prune := p.contentPruned(disk)
	walks := contextWalks(dirs)
	for _, dir := range dirs {
		// The folders on the way to the item's directory. A folder a walk
		// lists needs no read of its own.
		for d := dir.prefix; ; d = path.Dir(d) {
			if !walkedBy(walks, d, prune) {
				read(FolderContextFile(d))
			}
			if d == "." || d == "" || d == "/" {
				break
			}
		}
		if dir.literal != "" && !walkedBy(walks, path.Dir(dir.literal), prune) {
			read(ContextFileFor(dir.literal))
		}
	}
	for _, w := range walks {
		for _, name := range heldWalk(disk, w, func() []string {
			return walkContextDirs(fsys, disk, w.prefix, w.depth, prune)
		}) {
			read(name)
		}
	}
	files := make(map[string]*ContextFile, len(found))
	for _, name := range slices.Sorted(maps.Keys(found)) {
		cf, err := ParseContextFile(name, found[name])
		if err != nil {
			return err
		}
		files[name] = cf
	}
	if len(files) == 0 {
		files = nil
	}
	p.ContextFiles = files
	return p.validateContextFiles()
}

// cleanRel cleans a project-relative path to slash form with no leading
// slash, "" for the root.
func cleanRel(p string) string {
	return strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(p, "\\", "/")), "/")
}

// LoadContextFilesAt is LoadContextFiles over the directory dir, read
// through a root on it so a link cannot lead the read out of the project.
func (p *KapiProject) LoadContextFilesAt(dir string) error {
	if p == nil {
		return nil
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		p.ContextFiles = nil
		return nil //nolint:nilerr // a project directory that cannot be read holds no context file
	}
	defer r.Close()
	disk := &diskRoot{path: dir, root: r}
	if abs, err := filepath.Abs(dir); err == nil {
		disk.path = abs
	}
	return p.loadContextFiles(r.FS(), disk)
}

// diskRoot is a project directory on disk: its absolute path, which keys the
// discovery caches and the ignore rules, and the os.Root every listing goes
// through.
type diskRoot struct {
	path string
	root *os.Root
}

// walkContextDirs returns the context files in dir and in the folders below
// it, down to depth folders (any number when depth is negative), sorted.
func walkContextDirs(fsys fs.FS, disk *diskRoot, dir string, depth int, prune func(string) bool) []string {
	if disk != nil {
		return walkRootDirs(disk, dir, depth, prune)
	}
	type level struct {
		dir  string
		left int
	}
	var out []string
	pending := []level{{dir, depth}}
	for len(pending) > 0 {
		d := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		sub, ctx := splitEntries(d.dir, readDirFS(fsys, d.dir))
		out = append(out, ctx...)
		if d.left != 0 {
			for _, s := range sub {
				if !prune(s) {
					pending = append(pending, level{s, d.left - 1})
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

// readDirFS lists a folder of fsys, or nothing when it cannot be read.
func readDirFS(fsys fs.FS, dir string) []fs.DirEntry {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil
	}
	return entries
}

// splitEntries returns a folder's entries as the folders to descend into and
// the context files, project-relative. Hidden folders and node_modules are
// not descended into, and a link is neither.
func splitEntries(dir string, entries []fs.DirEntry) (dirs, ctx []string) {
	for _, e := range entries {
		name := path.Join(dir, e.Name())
		switch {
		case e.IsDir():
			if !skipContextDir(e.Name()) {
				dirs = append(dirs, name)
			}
		case IsContextFileName(e.Name()):
			ctx = append(ctx, name)
		}
	}
	return dirs, ctx
}

// walkedBy reports whether one of walks lists folder dir: dir sits at or
// below the walk's folder, within its depth, and no folder on the way down
// is one the walk skips.
func walkedBy(walks []contentDir, dir string, prune func(string) bool) bool {
	for _, w := range walks {
		rest, ok := strings.CutPrefix(dir, w.prefix+"/")
		switch {
		case dir == w.prefix:
			return true
		case w.prefix == ".":
			rest, ok = dir, true
		}
		if !ok {
			continue
		}
		parts := strings.Split(rest, "/")
		if w.depth >= 0 && len(parts) > w.depth {
			continue
		}
		skipped := false
		cur := w.prefix
		for _, part := range parts {
			cur = path.Join(cur, part)
			if skipContextDir(part) || prune(cur) {
				skipped = true
				break
			}
		}
		if !skipped {
			return true
		}
	}
	return false
}

// sharedRoot is an os.Root that the folder it opens and the folders below
// it share: whoever releases the last reference closes it.
type sharedRoot struct {
	root *os.Root
	refs atomic.Int32
}

func (s *sharedRoot) release() {
	if s.refs.Add(-1) == 0 {
		s.root.Close()
	}
}

// walkRootDirs is walkContextDirs on disk. Each folder is opened from its
// parent's os.Root by its own name, which costs one lookup however deep the
// folder sits, and up to 16 folders are listed at once.
func walkRootDirs(disk *diskRoot, dir string, depth int, prune func(string) bool) []string {
	start, err := disk.root.OpenRoot(dir)
	if err != nil {
		return nil
	}
	var (
		mu  sync.Mutex
		out []string
		wg  sync.WaitGroup
		sem = make(chan struct{}, 16)
	)
	var visit func(parent *sharedRoot, rel string, left int)
	visit = func(parent *sharedRoot, rel string, left int) {
		defer wg.Done()
		sem <- struct{}{}
		r := start
		if parent != nil {
			var oerr error
			r, oerr = parent.root.OpenRoot(path.Base(rel))
			parent.release()
			if oerr != nil {
				<-sem
				return
			}
		}
		sub, ctx := scanRootDir(disk.path, r, rel)
		<-sem
		if len(ctx) > 0 {
			mu.Lock()
			out = append(out, ctx...)
			mu.Unlock()
		}
		var next []string
		if left != 0 {
			for _, s := range sub {
				if !prune(s) {
					next = append(next, s)
				}
			}
		}
		self := &sharedRoot{root: r}
		self.refs.Store(int32(len(next)) + 1)
		for _, s := range next {
			wg.Add(1)
			go visit(self, s, left-1)
		}
		self.release()
	}
	wg.Add(1)
	visit(nil, dir, depth)
	wg.Wait()
	slices.Sort(out)
	return out
}

// scanKey keys scannedDirs: a project directory and a folder in it.
type scanKey struct{ root, dir string }

// scanRootDir returns the folders below the folder r opens to descend into,
// and its context files, as splitEntries does. A folder unchanged since the
// last scan in this process (its modification time) is answered from
// scannedDirs without listing it.
func scanRootDir(project string, r *os.Root, rel string) (dirs, ctx []string) {
	f, err := r.Open(".")
	if err != nil {
		return nil, nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, nil
	}
	key := scanKey{root: project, dir: rel}
	if v, ok := scannedDirs.Load(key); ok {
		if s := v.(scannedDir); s.mod.Equal(info.ModTime()) {
			return s.dirs, s.ctx
		}
	}
	entries, err := f.ReadDir(-1)
	if err != nil {
		return nil, nil
	}
	dirs, ctx = splitEntries(rel, entries)
	scannedDirs.Store(key, scannedDir{mod: info.ModTime(), dirs: dirs, ctx: ctx})
	return dirs, ctx
}

// scannedDir is what one folder holds for discovery: its folders to descend
// into and its context files, as of its modification time.
type scannedDir struct {
	mod  time.Time
	dirs []string
	ctx  []string
}

// scannedDirs caches scannedDir per folder, keyed by the project directory
// and the folder, for the life of the process. A folder's modification time
// moves when an entry is added to it, removed or renamed, so an entry whose
// time still matches lists what the folder holds. A context file's content
// is read on every load.
var scannedDirs sync.Map

// contentDir is where one content item's files are: the fixed directory of
// its pattern, and the file itself when the pattern names one file. depth is
// how many folders below prefix a matching file can sit, or -1 for any
// number (a `**` in the pattern's folders).
type contentDir struct {
	prefix  string
	literal string
	depth   int
}

// discoveryHolds counts the holds HoldContextDiscovery has given out and
// not released; heldWalks keeps each walk's result while one is held.
var (
	discoveryMu    sync.Mutex
	discoveryHolds int
	heldWalks      = map[walkKey][]string{}
)

// HoldContextDiscovery keeps the folder listing context-file discovery reads
// until the returned release is called: every recipe load in between finds
// the context files the first one found, and reads each file's content
// again. One command loads its recipe several times; it holds discovery for
// its own run so the folders are listed once. A context file added or
// removed while any hold is out is seen by the first load after the last
// release. Release is safe to call more than once.
func HoldContextDiscovery() (release func()) {
	discoveryMu.Lock()
	discoveryHolds++
	discoveryMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			discoveryMu.Lock()
			defer discoveryMu.Unlock()
			discoveryHolds--
			if discoveryHolds == 0 {
				clear(heldWalks)
			}
		})
	}
}

// walkKey keys heldWalks: a project directory and one walk in it.
type walkKey struct {
	root, prefix string
	depth        int
}

// heldWalk answers walk w from heldWalks while discovery is held, and runs
// walk otherwise. A project directory not on disk (no disk) is always
// walked.
func heldWalk(disk *diskRoot, w contentDir, walk func() []string) []string {
	if disk == nil {
		return walk()
	}
	key := walkKey{root: disk.path, prefix: w.prefix, depth: w.depth}
	discoveryMu.Lock()
	held := discoveryHolds > 0
	files, ok := heldWalks[key]
	discoveryMu.Unlock()
	if ok {
		return files
	}
	files = walk()
	if held {
		discoveryMu.Lock()
		if discoveryHolds > 0 {
			heldWalks[key] = files
		}
		discoveryMu.Unlock()
	}
	return files
}

// contentPruned returns whether discovery skips a folder, the way content
// resolution does: a folder an `exclude:` entry ending in `/**` names, and,
// with a project directory on disk, one the ignore rules match.
// No content file sits below either, so no context file there applies.
func (p *KapiProject) contentPruned(disk *diskRoot) func(string) bool {
	var excl []string
	for _, exc := range p.Defaults.Exclude {
		if prefix, ok := strings.CutSuffix(exc, "/**"); ok && prefix != "" {
			excl = append(excl, prefix)
		}
	}
	var ig *ignore.Matcher
	if disk != nil {
		ig = ignore.ForProjectDir(disk.path)
	}
	return func(rel string) bool {
		if ig != nil && ig.Match(rel, true) {
			return true
		}
		return slices.ContainsFunc(excl, func(e string) bool {
			ok, _ := doublestar.Match(e, rel)
			return ok
		})
	}
}

// contextWalks returns the folder walks that cover every content directory
// once: a walk to any depth covers each walk inside its folder, and of two
// bounded walks from one folder the deeper covers the other.
func contextWalks(dirs []contentDir) []contentDir {
	var deep, bounded []contentDir
	for _, d := range dirs {
		switch {
		case d.literal != "":
		case d.depth < 0:
			deep = append(deep, d)
		default:
			bounded = append(bounded, d)
		}
	}
	inside := func(prefix, root string) bool {
		return root == "." || prefix == root || strings.HasPrefix(prefix, root+"/")
	}
	slices.SortFunc(deep, func(a, b contentDir) int { return strings.Compare(a.prefix, b.prefix) })
	var out []contentDir
	for _, d := range deep {
		if !slices.ContainsFunc(out, func(k contentDir) bool { return inside(d.prefix, k.prefix) }) {
			out = append(out, d)
		}
	}
	walks := len(out)
	deepest := map[string]int{}
	for _, d := range bounded {
		if slices.ContainsFunc(out[:walks], func(k contentDir) bool { return inside(d.prefix, k.prefix) }) {
			continue
		}
		if cur, ok := deepest[d.prefix]; !ok || d.depth > cur {
			deepest[d.prefix] = d.depth
		}
	}
	for _, prefix := range slices.Sorted(maps.Keys(deepest)) {
		out = append(out, contentDir{prefix: prefix, depth: deepest[prefix]})
	}
	return out
}

// maxBraceExpansions bounds how many patterns one pattern's braces expand to
// for discovery. Past it, the pattern is walked from its fixed prefix to any
// depth.
const maxBraceExpansions = 256

// expandBracesUpTo is expandBraces that stops once the alternatives exceed
// limit, reporting false, so a pattern whose braces multiply out to millions
// costs no more than limit patterns to refuse.
func expandBracesUpTo(p string, limit int) ([]string, bool) {
	var out []string
	var expand func(p string) bool
	expand = func(p string) bool {
		open, end := findBraceSet(p)
		if open < 0 {
			if len(out) == limit {
				return false
			}
			out = append(out, p)
			return true
		}
		prefix, suffix := p[:open], p[end+1:]
		for _, alt := range splitTopLevel(p[open+1 : end]) {
			if !expand(prefix + alt + suffix) {
				return false
			}
		}
		return true
	}
	if !expand(p) {
		return nil, false
	}
	return out, true
}

// patternDir returns where the files one brace-free pattern matches sit: the
// folder of its fixed prefix, and how many folders below it (-1 for any).
func patternDir(pattern string) contentDir {
	fixed := GlobFixedPrefix(pattern)
	d := contentDir{depth: -1}
	if strings.HasSuffix(fixed, "/") || fixed == "" {
		d.prefix = cleanRel(fixed)
	} else {
		// The wildcard sits inside the last fixed segment (`ui/en*.json`).
		d.prefix = path.Dir(cleanRel(fixed))
	}
	if d.prefix == "" {
		d.prefix = "."
	}
	rest := strings.TrimPrefix(pattern, d.prefix+"/")
	if d.prefix == "." {
		rest = pattern
	}
	if !strings.Contains(rest, "**") {
		d.depth = strings.Count(rest, "/")
	}
	return d
}

// contentDirs returns the directories the recipe's content items read files
// from, in recipe order.
func (p *KapiProject) contentDirs() []contentDir {
	var out []contentDir
	for i := range p.Collections {
		c := &p.Collections[i]
		for j := range c.effectiveLen() {
			raw := c.effectivePath(j)
			if raw == "" || strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "..") {
				continue
			}
			pattern := cleanRel(raw)
			if !strings.ContainsAny(pattern, "*?[{") {
				// A pattern with no wildcard names one file.
				out = append(out, contentDir{prefix: path.Dir(pattern), literal: pattern})
				continue
			}
			expanded, ok := expandBracesUpTo(pattern, maxBraceExpansions)
			if !ok {
				d := patternDir(pattern)
				d.depth = -1
				out = append(out, d)
				continue
			}
			for _, e := range expanded {
				out = append(out, patternDir(e))
			}
		}
	}
	return out
}

// validateContextFiles checks each context file against the recipe: a
// channel resolves to a channel the recipe declares, each coordinate names an
// axis the recipe declares and is legal for it, a slot fact is well formed,
// and each block entry names the blocks it matches and states something.
func (p *KapiProject) validateContextFiles() error {
	for _, name := range slices.Sorted(maps.Keys(p.ContextFiles)) {
		if err := p.ValidateContextFile(name, p.ContextFiles[name]); err != nil {
			return err
		}
	}
	return nil
}

// ValidateContextFile checks one context file, name its project-relative
// path, against the recipe, as loading the project does for the files it
// reads (validateContextFiles).
func (p *KapiProject) ValidateContextFile(name string, cf *ContextFile) error {
	declared := p.DeclaredAxisNames()
	space := p.AxisSpace()
	checkPoint := func(at, channel string, coords map[string]string) error {
		if channel != "" {
			ref, err := p.ResolveChannel(channel)
			if err != nil {
				return fmt.Errorf("%schannel: %w", at, err)
			}
			if ref.Channel == "" {
				return fmt.Errorf("%schannel: %q names no channel (want `profile/channel`)", at, channel)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(coords)) {
			if name == ProductAxis || name == ChannelAxis {
				return fmt.Errorf("%scoordinates.%s: %q is derived from the channel; write `channel: profile/channel`", at, name, name)
			}
			if !slices.Contains(declared, name) {
				return fmt.Errorf("%scoordinates.%s: %s declares no axis %q; declare it under `axes:` or a collection's `coordinates:` first", at, name, RecipeFileName, name)
			}
			if err := validateCoordinate(space, name, coords[name]); err != nil {
				return fmt.Errorf("%scoordinates.%s: %w", at, name, err)
			}
		}
		return nil
	}
	if err := checkPoint(name+": ", cf.Channel, cf.Coordinates); err != nil {
		return err
	}
	if err := cf.Slot.Validate(name); err != nil {
		return err
	}
	for i, e := range cf.Blocks {
		at := fmt.Sprintf("%s: blocks[%d]", name, i)
		if len(e.Keys) == 0 && len(e.Signals) == 0 {
			return fmt.Errorf("%s: name the blocks the entry describes, by `keys:` such as `nav.*` or by `signals:` such as `androidxml.product: tablet`", at)
		}
		for k, g := range e.Keys {
			if strings.TrimSpace(g) == "" {
				return fmt.Errorf("%s.keys[%d]: an empty glob matches no key", at, k)
			}
		}
		for _, sig := range slices.Sorted(maps.Keys(e.Signals)) {
			if strings.TrimSpace(sig) == "" {
				return fmt.Errorf("%s.signals: a signal needs the name of the property it reads", at)
			}
			if strings.TrimSpace(e.Signals[sig]) == "" {
				return fmt.Errorf("%s.signals.%s: an empty glob matches no value", at, sig)
			}
		}
		if e.Channel == "" && len(e.Coordinates) == 0 && e.Slot.IsZero() {
			return fmt.Errorf("%s: state a fact for the matching blocks (kind, max_chars, max_lines, note or translate), or place them with `channel:` or `coordinates:`", at)
		}
		if err := checkPoint(at+".", e.Channel, e.Coordinates); err != nil {
			return err
		}
		if err := e.Slot.Validate(at); err != nil {
			return err
		}
	}
	return nil
}

// contextLayer is one context file that applies to a file: its
// project-relative path and what it states.
type contextLayer struct {
	name string
	file *ContextFile
}

// contextChain returns the context files that apply to the file at rel,
// outermost first: each folder's from the project root down to the file's
// folder, then the file's own.
func (p *KapiProject) contextChain(rel string) []contextLayer {
	if p == nil || len(p.ContextFiles) == 0 || rel == "" {
		return nil
	}
	rel = cleanRel(rel)
	var dirs []string
	for d := path.Dir(rel); ; d = path.Dir(d) {
		dirs = append(dirs, d)
		if d == "." || d == "/" {
			break
		}
	}
	var out []contextLayer
	for _, d := range slices.Backward(dirs) {
		name := FolderContextFile(d)
		if cf, ok := p.ContextFiles[name]; ok {
			out = append(out, contextLayer{name: name, file: cf})
		}
	}
	if cf, ok := p.ContextFiles[ContextFileFor(rel)]; ok {
		out = append(out, contextLayer{name: ContextFileFor(rel), file: cf})
	}
	return out
}

// contextChainAt is the context chain of a point for a file's own content.
// A point for its comments, a point with no file, and a file no content item
// claims have none.
func (p *KapiProject) contextChainAt(pt GovernancePoint) []contextLayer {
	if pt.Comments || pt.Path == "" || pt.Profile != "" {
		return nil
	}
	if item, _ := p.pointAt(pt); item == nil {
		return nil
	}
	return p.contextChain(pt.Path)
}

// ContextFileFacts is what the context files state for one file, resolved
// through its chain: the context files that apply, outermost first, and the
// facts each fact came from.
type ContextFileFacts struct {
	// Files are the context files that apply, outermost first.
	Files []string `json:"files,omitempty"`
	// Slot is the file's slot facts: the narrowest kind, note and translate,
	// and the strictest limits.
	Slot constraint.Slot `json:"slot,omitzero"`
	// Coordinates and Channel are where the context files place the file.
	Coordinates map[string]string `json:"coordinates,omitempty"`
	Channel     string            `json:"channel,omitempty"`
	// Blocks are the block entries of the file's own context file.
	Blocks []ContextBlockEntry `json:"blocks,omitempty"`
}

// ContextFactsFor resolves what the context files state for the file at rel,
// a project-relative path.
func (p *KapiProject) ContextFactsFor(rel string) ContextFileFacts {
	var out ContextFileFacts
	c := constraint.Constraint{}
	for _, l := range p.contextChain(rel) {
		out.Files = append(out.Files, l.name)
		c = l.file.Slot.Over(c)
		out.Coordinates = MergeCoordinates(out.Coordinates, l.file.Coordinates, nil)
		if l.file.Channel != "" {
			out.Channel = l.file.Channel
		}
		if path.Base(l.name) != ContextFileName {
			out.Blocks = l.file.Blocks
		}
	}
	out.Slot = constraint.Slot{Kind: c.Kind, MaxChars: c.MaxChars, MaxLines: c.MaxLines, Note: c.Note, Translate: c.Translate}
	return out
}

// Translates reports whether the block b of the file at rel (a
// project-relative path) is text to translate, as far as the context files
// say: false when the narrowest scope that sets `translate` sets it false.
// A block entry of the file's own context file is narrower than the file, and
// the file narrower than its folders.
func (p *KapiProject) Translates(rel string, b constraint.BlockRef) bool {
	var t *bool
	for _, l := range p.contextChain(rel) {
		if l.file.Translate != nil {
			t = l.file.Translate
		}
		if path.Base(l.name) == ContextFileName {
			continue
		}
		for _, e := range l.file.Blocks {
			if e.Translate != nil && e.Matches(b) {
				t = e.Translate
			}
		}
	}
	return t == nil || *t
}

// KeepAsWritten marks b not translatable when the context files of the file
// at rel say `translate: false` for it, the way a format marks text that is
// not the translator's. Every consumer that reads Block.Translatable (the
// translate tools, quality checks, coverage, status and convergence) then
// leaves the block as written. It also sets model.PropKeptAsWritten, so a
// redact step still redacts the block. A block the format already marks stays
// marked.
func (p *KapiProject) KeepAsWritten(rel string, b *model.Block) {
	if p == nil || b == nil || !b.Translatable || len(p.ContextFiles) == 0 {
		return
	}
	if !p.Translates(rel, constraint.BlockOf(b)) {
		b.SetKeptAsWritten()
	}
}

// ContextFilesDigest is a digest of the context files the project holds, for
// a cache whose results they decide. Empty when there are none.
func (p *KapiProject) ContextFilesDigest() string {
	if p == nil || len(p.ContextFiles) == 0 {
		return ""
	}
	data, err := json.Marshal(p.ContextFiles)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// UnusedContextFiles returns the context files that describe nothing: a
// folder's whose folder holds no file of any content item, and a file's whose
// file no content item claims. files are the project's content files,
// project-relative. A context file that does not apply is most often left
// behind by a move.
func (p *KapiProject) UnusedContextFiles(files []string) []string {
	if p == nil || len(p.ContextFiles) == 0 {
		return nil
	}
	used := map[string]bool{}
	for _, f := range files {
		for _, l := range p.contextChain(f) {
			used[l.name] = true
		}
	}
	var out []string
	for _, name := range slices.Sorted(maps.Keys(p.ContextFiles)) {
		if !used[name] {
			out = append(out, name)
		}
	}
	return out
}

// retiredSlotKey is the error for a content item's `constraints:` or
// `blocks:`, which a context file beside the content now holds.
func retiredSlotKey(field string, node *yaml.Node, item string) error {
	where := ContextFileFor(item)
	if strings.ContainsAny(item, "*?[{") {
		where = FolderContextFile(cleanRel(GlobFixedPrefix(item)))
		if strings.HasSuffix(field, ".blocks") {
			where = "`<file>" + ContextFileSuffix + "` beside each file"
		}
	}
	return fmt.Errorf("line %d: %s: %s addresses folders and files, never blocks or slots. Move the facts to %s (see the context files reference)",
		node.Line, field, RecipeFileName, where)
}
