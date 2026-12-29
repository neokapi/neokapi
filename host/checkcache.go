package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/dataroot"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/core/version"
)

// The check cache keeps each source file's contribution to a whole-project
// check, and replays it while every input of it is unchanged: the run
// (checkCacheRunKey), the file and the governance at its points (fileKey),
// and its content (lookup). docs/internals/performance.md, "The check cache",
// lists the inputs and what an entry holds. Deleting the cache changes no
// report.

// checkCacheFileName is the check cache's index in the checkout's cache
// directory.
const checkCacheFileName = "checks.db"

// checkCacheFormat names the shape of an entry and of the keys. A change to
// either changes it, so no entry of another shape is read.
const checkCacheFormat = "check-cache/4"

// unfingerprinted is the digest of an input the cache cannot name. It is
// never equal to a digest the cache records, so a key that holds it misses.
var unfingerprinted = "unfingerprinted:" + time.Now().Format(time.RFC3339Nano)

// checkCacheReplays counts the files the check cache replayed in this
// process, for the tests that prove a run was served from it.
var checkCacheReplays atomic.Int64

// checkCacheRacy is how close to the time an entry was recorded a file's
// modification time must be for the time and size to stand for its content.
// A file written within it of the recording may have changed in the same
// clock tick, so its content is compared instead.
const checkCacheRacy = 2 * time.Second

var checkCacheMigrations = []storage.Migration{
	{
		Version:     1,
		Description: "per-file check results keyed by run, file inputs and content",
		SQL: `CREATE TABLE files (
			path         TEXT NOT NULL,
			run_key      TEXT NOT NULL,
			build        TEXT NOT NULL,
			file_key     TEXT NOT NULL,
			content_hash TEXT NOT NULL,
			mtime        INTEGER NOT NULL,
			size         INTEGER NOT NULL,
			recorded     INTEGER NOT NULL,
			payload      BLOB NOT NULL,
			PRIMARY KEY (path, run_key)
		);
		CREATE TABLE builds (
			path   TEXT PRIMARY KEY,
			size   INTEGER NOT NULL,
			mtime  INTEGER NOT NULL,
			digest TEXT NOT NULL
		);`,
	},
	{
		Version:     2,
		Description: "the blocks over a limit per file, for the project run the map reads",
		SQL: `ALTER TABLE files ADD COLUMN project_run INTEGER NOT NULL DEFAULT 0;
		ALTER TABLE files ADD COLUMN over_limit INTEGER NOT NULL DEFAULT 0;
		CREATE INDEX files_over_limit ON files (project_run, path, recorded, over_limit);`,
	},
	{
		Version:     3,
		Description: "the parses of the grammar rule, by text and parser version",
		SQL: `CREATE TABLE parses (
			key   TEXT PRIMARY KEY,
			words BLOB NOT NULL,
			used  INTEGER NOT NULL
		);
		CREATE INDEX parses_used ON parses (used);`,
	},
}

// openCheckIndex opens the index of the check cache of the project in root, or
// returns nil when it cannot.
func openCheckIndex(root string) *storage.DB {
	layout, err := project.ResolveLayout(root)
	if err != nil {
		return nil
	}
	if err := project.EnsureLayout(layout); err != nil {
		return nil
	}
	db, err := storage.Open(filepath.Join(layout.CacheDir(), checkCacheFileName))
	if err != nil {
		return nil
	}
	if err := storage.Migrate(db, "check_cache_migrations", checkCacheMigrations); err != nil {
		_ = db.Close()
		return nil
	}
	return db
}

// checkCacheRecord is one file's recorded contribution to a check report.
type checkCacheRecord struct {
	Diags        []check.Diagnostic        `json:"diags,omitempty"`
	Links        []linkedBlock             `json:"links,omitempty"`
	Analyzers    []check.AnalyzerExecution `json:"analyzers,omitempty"`
	Contexts     []check.CheckContext      `json:"contexts,omitempty"`
	TermMatching []check.TermMatching      `json:"term_matching,omitempty"`
	ExtractionMS float64                   `json:"extraction_ms,omitempty"`
	AnalyzersMS  float64                   `json:"analyzers_ms,omitempty"`
	Blocks       int                       `json:"blocks"`
	Content      bool                      `json:"content,omitempty"`
	Comments     bool                      `json:"comments,omitempty"`
	Usage        []usageDelta              `json:"usage,omitempty"`
	Plugins      []ledgerEntry             `json:"plugins,omitempty"`
	Read         *overviewRead             `json:"read,omitempty"`
}

// checkCacheRow is an index row, read once for the run.
type checkCacheRow struct {
	fileKey     string
	contentHash string
	mtime, size int64
	recorded    int64
}

// checkCacheWrite is an entry to record when the run ends.
type checkCacheWrite struct {
	path, fileKey, contentHash string
	mtime, size, recorded      int64
	payload                    []byte
	// overLimit is the number of the file's blocks with a length finding
	// (overLimitBlocks).
	overLimit int
}

// checkCache is the check cache of one run. It belongs to the run and is
// closed when the run ends.
type checkCache struct {
	db     *storage.DB
	fsroot *os.Root
	// projectRun marks the run whose counts the project map reads
	// (projectRun).
	projectRun bool
	// dirs stats a source through a root on its directory.
	dirs   *dirRoots
	root   string
	runKey string
	build  string
	rows   map[string]checkCacheRow
	// paths makes a source named relative to the working directory absolute.
	paths runPaths

	mu      sync.Mutex
	pending []checkCacheWrite
	// profiles memoizes the digests of the profiles the run's points share.
	profiles sync.Map
}

// checkCacheBuild names the build running, for the run key: its version and
// commit, and the digest of its executable, so a rebuilt binary of the same
// version misses. Tests replace it.
var checkCacheBuild = func(db *storage.DB) string {
	return version.Version + "|" + version.Commit + "|" + executableDigest(db)
}

// executableDigests holds the digests that this process made, by executableFile.
// Each project has a check cache of its own, so a process that opens several
// projects would read the complete executable for each of them.
var executableDigests sync.Map

// executableFile is a state of the executable on disk.
type executableFile struct {
	path        string
	size, mtime int64
}

// executableDigest returns the digest of the running executable, read once per
// size and modification time and remembered in the cache's builds table and in
// executableDigests. "" when the executable cannot be read, which the caller
// treats as no build it can name.
func executableDigest(db *storage.DB) string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
		exe = resolved
	}
	// The executable is read through a root on its own directory, as a file
	// that directory holds.
	dir, err := os.OpenRoot(filepath.Dir(exe))
	if err != nil {
		return ""
	}
	defer dir.Close()
	name := filepath.Base(exe)
	st, err := dir.Stat(name)
	if err != nil {
		return ""
	}
	var size, mtime int64
	var digest string
	row := db.QueryRow(`SELECT size, mtime, digest FROM builds WHERE path = ?`, exe)
	if row.Scan(&size, &mtime, &digest) == nil && size == st.Size() && mtime == st.ModTime().UnixNano() {
		return digest
	}
	file := executableFile{path: exe, size: st.Size(), mtime: st.ModTime().UnixNano()}
	if known, ok := executableDigests.Load(file); ok {
		digest = known.(string)
	} else {
		f, err := dir.Open(name)
		if err != nil {
			return ""
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return ""
		}
		digest = hex.EncodeToString(h.Sum(nil))
		executableDigests.Store(file, digest)
	}
	_, _ = db.Exec(`INSERT OR REPLACE INTO builds (path, size, mtime, digest) VALUES (?, ?, ?, ?)`,
		exe, st.Size(), st.ModTime().UnixNano(), digest)
	return digest
}

// checkCacheRun is what a run's key is built from beside the build.
type checkCacheRun struct {
	recipe       string
	validateMode format.ValidationMode
	opts         checkRunOptions
}

// openCheckCache opens the check cache of the project at recipe for one run
// of collectFileDiagnostics over whole files, or returns nil when the run's
// results cannot be cached: no project, a run that asks a plugin for
// similarity, or a run input the cache cannot name. Every failure leaves the
// run to check each file.
func (a *App) openCheckCache(run checkCacheRun) *checkCache {
	if run.recipe == "" || run.opts.voice || os.Getenv("KAPI_NO_CHECK_CACHE") != "" {
		return nil
	}
	root := filepath.Dir(run.recipe)
	// Every source file is reached through a root on the project directory,
	// so a link that leads out of the project is never followed.
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil
	}
	fsroot, err := os.OpenRoot(realRoot)
	if err != nil {
		return nil
	}
	db := openCheckIndex(root)
	if db == nil {
		_ = fsroot.Close()
		return nil
	}
	c := &checkCache{db: db, fsroot: fsroot, dirs: newDirRoots(fsroot), root: root, rows: map[string]checkCacheRow{}}
	c.build = checkCacheBuild(db)
	if c.build == "" {
		c.discard()
		return nil
	}
	key, ok := a.checkCacheRunKey(c, run)
	if !ok {
		c.discard()
		return nil
	}
	c.runKey = key
	c.projectRun = a.projectRun(run)
	// An entry another build recorded is never served again, so it is
	// dropped rather than kept beside the ones this build records.
	_, _ = db.Exec(`DELETE FROM files WHERE build != ?`, c.build)
	rows, err := db.Query(`SELECT path, file_key, content_hash, mtime, size, recorded FROM files WHERE run_key = ?`, key)
	if err != nil {
		c.discard()
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var path string
		var r checkCacheRow
		if err := rows.Scan(&path, &r.fileKey, &r.contentHash, &r.mtime, &r.size, &r.recorded); err != nil {
			continue
		}
		c.rows[path] = r
	}
	return c
}

// checkCacheRunKey digests what every file of the run is checked under.
func (a *App) checkCacheRunKey(c *checkCache, run checkCacheRun) (string, bool) {
	build := c.build
	recipe, err := c.readFile(filepath.Base(run.recipe))
	if err != nil {
		return "", false
	}
	recipeSum := recipeInputsSum(run.recipe, recipe)
	cwd, err := os.Getwd()
	if err != nil {
		return "", false
	}
	plugins, ok := a.checkCachePlugins()
	if !ok {
		return "", false
	}
	o := run.opts
	return digestJSON(struct {
		Format       string   `json:"format"`
		Build        string   `json:"build"`
		Recipe       string   `json:"recipe"`
		RecipeSum    string   `json:"recipe_sum"`
		Cwd          string   `json:"cwd"`
		Root         string   `json:"root"`
		FormatFlag   string   `json:"format_flag"`
		Encoding     string   `json:"encoding"`
		Source       string   `json:"source"`
		Validate     int      `json:"validate"`
		MaxChars     int      `json:"max_chars"`
		MaxWords     int      `json:"max_words"`
		Forbid       []string `json:"forbid"`
		Require      []string `json:"require"`
		VoiceMin     float64  `json:"voice_min"`
		Named        bool     `json:"named"`
		Fixes        bool     `json:"fixes"`
		EditionsOnly bool     `json:"editions_only"`
		Plugins      []string `json:"plugins"`
		Usage        string   `json:"usage"`
		UsageOn      bool     `json:"usage_on"`
		Grammar      string   `json:"grammar"`
	}{
		Format: checkCacheFormat, Build: build, Recipe: run.recipe, RecipeSum: hex.EncodeToString(recipeSum[:]),
		Cwd: cwd, Root: a.projectRoot(), FormatFlag: a.FormatFlag, Encoding: a.Encoding, Source: o.source(a),
		Validate: int(run.validateMode), MaxChars: o.maxChars, MaxWords: o.maxWords, Forbid: o.forbid, Require: o.require,
		VoiceMin: o.voiceMin, Named: o.named, Fixes: o.fixes != nil, EditionsOnly: o.editionsOnly,
		Plugins: plugins, Usage: o.usage.indexFingerprint(), UsageOn: o.usage != nil,
		Grammar: o.grammar.key(),
	}), true
}

// checkOverLimits counts the blocks over a limit per file from the check
// cache, as the last project run (projectRun) recorded each file
// (contextnav.OverLimitIndex). A file no project run recorded is left out.
type checkOverLimits struct {
	// path is the check cache's index; catalog files each counted path
	// under its collection.
	path    string
	catalog blockstore.Catalog
}

// checkOverLimitIndex is the project's over-limit index, nil when its block
// cache cannot say which collection a file sits in.
func checkOverLimitIndex(root string, blocks blockstore.Store) contextnav.OverLimitIndex {
	cat, ok := blocks.(blockstore.Catalog)
	if !ok {
		return nil
	}
	layout, err := project.ResolveLayout(root)
	if err != nil {
		return nil
	}
	return checkOverLimits{path: filepath.Join(layout.CacheDir(), checkCacheFileName), catalog: cat}
}

// FileOverLimits implements contextnav.OverLimitIndex: one grouped query over
// the cache's over_limit column, keeping each file's latest project run.
func (o checkOverLimits) FileOverLimits(ctx context.Context) ([]contextnav.FileOverLimit, error) {
	// A project no check has run in has no cache, and opening one here
	// would create it.
	dir, err := os.OpenRoot(filepath.Dir(o.path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the check cache: %w", err)
	}
	_, err = dir.Stat(filepath.Base(o.path))
	_ = dir.Close()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err := dataroot.AdmitBuild(o.path); err != nil {
		return nil, err
	}
	db, err := storage.Open(o.path)
	if err != nil {
		return nil, fmt.Errorf("read the check cache: %w", err)
	}
	defer db.Close()
	if err := storage.Migrate(db, "check_cache_migrations", checkCacheMigrations); err != nil {
		return nil, fmt.Errorf("read the check cache: %w", err)
	}
	// SQLite reads a bare column from the row max() picks, so each file
	// answers from its latest project run.
	rows, err := db.QueryContext(ctx, `SELECT path, over_limit, max(recorded) FROM files WHERE project_run = 1 GROUP BY path`)
	if err != nil {
		return nil, fmt.Errorf("read the check cache: %w", err)
	}
	counts := map[string]int{}
	for rows.Next() {
		var path string
		var n int
		var recorded int64
		if err := rows.Scan(&path, &n, &recorded); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("read the check cache: %w", err)
		}
		counts[path] = n
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("read the check cache: %w", err)
	}
	if len(counts) == 0 {
		return nil, nil
	}
	docs, err := o.catalog.CountBlocks(ctx, blockstore.CountQuery{By: blockstore.CountByDocument})
	if err != nil {
		return nil, err
	}
	var out []contextnav.FileOverLimit
	for _, d := range docs {
		if n, ok := counts[d.Document]; ok {
			out = append(out, contextnav.FileOverLimit{Collection: d.Collection, Document: d.Document, Blocks: n})
		}
	}
	return out, nil
}

// projectRun reports the run whose over-limit counts the project map reads: a
// whole-project check (the only run the cache holds) with no flag that changes
// which findings a block gets. Limits from the command line, forbidden or
// required patterns, a voice gate, reader validation, a format override, an
// encoding other than the default and an editions-only check each give a block findings the project's
// own check would not. Where the run is checked from does not count.
func (a *App) projectRun(run checkCacheRun) bool {
	o := run.opts
	return !o.named && o.maxChars == 0 && o.maxWords == 0 && len(o.forbid) == 0 && len(o.require) == 0 &&
		!o.voice && o.voiceMin == 0 && !o.editionsOnly && run.validateMode == format.ValidationOff &&
		a.FormatFlag == "" && (a.Encoding == "" || strings.EqualFold(a.Encoding, DefaultEncoding))
}

// overLimitBlocks counts the blocks of one file with a length finding
// (check.LengthCategory), each block once however many limits it passes. A
// finding with no block counts as a block of its own.
func overLimitBlocks(diags []check.Diagnostic) int {
	blocks := map[string]bool{}
	n := 0
	for _, d := range diags {
		category, ok := strings.CutPrefix(d.Rule, d.Check+".")
		if !ok || !check.LengthCategory(category) {
			continue
		}
		if d.Location.Block == "" {
			n++
			continue
		}
		if !blocks[d.Location.Block] {
			blocks[d.Location.Block] = true
			n++
		}
	}
	return n
}

// checkCachePlugins names every installed plugin by its bytes. A plugin can
// read a format, locate a language's comments or decide that a file has no
// reader, so installing, removing or rebuilding one changes what a check
// reports. false when a plugin has no fingerprint.
func (a *App) checkCachePlugins() ([]string, bool) {
	var out []string
	for _, p := range a.discoveredPlugins() {
		fp, err := p.Fingerprint()
		if err != nil {
			return nil, false
		}
		out = append(out, p.Name()+"@"+p.Version()+"#"+fp)
	}
	sort.Strings(out)
	return out, true
}

// fileKey digests what one file's contribution depends on besides its
// content: its spelling, its format binding and the governance at its points.
// false when the file's reader cannot be named, so its contribution is never
// cached.
func (c *checkCache) fileKey(a *App, file string, opts checkRunOptions, g fileGovernance, vocab *checkTerms) (string, bool) {
	name, cfg := opts.formats.forFile(a, file)
	read := a.readFormatOf(file, name)
	if read == "" && neverOpened(a, file, opts) {
		return "", false
	}
	producer, cacheable := a.parseProducer(read)
	if !cacheable {
		return "", false
	}
	return digestJSON(struct {
		File       string   `json:"file"`
		Abs        string   `json:"abs"`
		Format     string   `json:"format"`
		Config     string   `json:"config"`
		Producer   string   `json:"producer"`
		Comments   bool     `json:"comments"`
		Only       bool     `json:"comments_only"`
		Directives []string `json:"directives"`
		Content    string   `json:"content"`
		AtComments string   `json:"at_comments"`
		Apart      bool     `json:"apart"`
	}{
		File: file, Abs: opts.formats.paths.abs(file), Format: name, Config: formatConfigDigest(cfg), Producer: producer,
		Comments: opts.formats.commentsFor(file), Only: opts.formats.commentsOnly(file), Directives: opts.formats.directivesFor(file),
		Content: c.atFingerprint(g.content, vocab), AtComments: c.atFingerprint(g.comments, vocab), Apart: g.apart(),
	}), true
}

// neverOpened reports that a check of file, which no format claims, fails
// without opening it: no comment provider reads it, and the project does not
// declare its comments alone. Such a file contributes nothing to cache.
func neverOpened(a *App, file string, opts checkRunOptions) bool {
	return !a.hasCommentProvider(file) && !(opts.formats.commentsOnly(file) && !opts.named)
}

// atFingerprint digests the governance at one point.
func (c *checkCache) atFingerprint(at atPoint, vocab *checkTerms) string {
	return digestJSON(struct {
		Point        *check.Point          `json:"point"`
		VoiceContext check.VoiceContext    `json:"voice_context"`
		Profile      string                `json:"profile"`
		Terms        string                `json:"terms"`
		Binding      []profile.TermRule    `json:"binding"`
		Advisory     []profile.TermRule    `json:"advisory"`
		Keep         []profile.TermRuleSet `json:"keep"`
		Coordinates  map[string]string     `json:"coordinates"`
	}{
		Point: at.point, VoiceContext: at.voiceContext, Profile: c.profileFingerprint(at.profile),
		Terms: vocab.termsFingerprint(at.terms), Binding: at.context.Binding, Advisory: at.context.Advisory,
		Keep: at.keep, Coordinates: at.coordinates,
	})
}

// profileFingerprint is p.Fingerprint, digested once per profile the run
// resolves.
func (c *checkCache) profileFingerprint(p *profile.VoiceProfile) string {
	if p == nil {
		return ""
	}
	if fp, ok := c.profiles.Load(p); ok {
		return fp.(string)
	}
	fp := p.Fingerprint()
	c.profiles.Store(p, fp)
	return fp
}

// fileState is a source file's size, modification time and digest, read
// before it is checked.
type fileState struct {
	// path is the file's path beneath the project directory, slash-separated.
	path                  string
	mtime, size, recorded int64
	hash                  string
}

// lookup returns the entry recorded for file under fileKey when the file's
// content is the content it was recorded for.
func (c *checkCache) lookup(file, fileKey string) (checkCacheRecord, bool) {
	path, inside := c.keyPath(file)
	row, ok := c.rows[path]
	if !inside || !ok || row.fileKey != fileKey {
		return checkCacheRecord{}, false
	}
	native := filepath.FromSlash(path)
	st, err := c.dirs.lstat(native)
	if err != nil || !st.Mode().IsRegular() {
		return checkCacheRecord{}, false
	}
	trusted := st.ModTime().UnixNano() == row.mtime && st.Size() == row.size &&
		row.mtime < row.recorded-int64(checkCacheRacy)
	if !trusted {
		h, herr := c.hashFile(native)
		if herr != nil || h != row.contentHash {
			return checkCacheRecord{}, false
		}
	}
	// The entry itself is read by its primary key, only for a file it is
	// served for.
	var payload []byte
	if err := c.db.QueryRow(`SELECT payload FROM files WHERE path = ? AND run_key = ?`, path, c.runKey).Scan(&payload); err != nil {
		return checkCacheRecord{}, false
	}
	var e checkCacheRecord
	if err := json.Unmarshal(payload, &e); err != nil {
		return checkCacheRecord{}, false
	}
	return e, true
}

// state reads file's size and modification time before it is checked, for
// the entry the check records. A file modified within checkCacheRacy of now
// is digested now too: a change made while it is checked could keep its time
// and size, and only the digest taken before tells the versions apart. An
// older file is digested when the entry is recorded, after its time and size
// are found unchanged, so a file that fails to read costs no digest. false
// when the file is no regular file the cache can read.
func (c *checkCache) state(file string) (fileState, bool) {
	recorded := time.Now().UnixNano()
	path, inside := c.keyPath(file)
	if !inside {
		return fileState{}, false
	}
	native := filepath.FromSlash(path)
	st, err := c.dirs.lstat(native)
	if err != nil || !st.Mode().IsRegular() {
		return fileState{}, false
	}
	s := fileState{path: path, mtime: st.ModTime().UnixNano(), size: st.Size(), recorded: recorded}
	if s.mtime >= recorded-int64(checkCacheRacy) {
		if s.hash, err = c.hashFile(native); err != nil {
			return fileState{}, false
		}
	}
	return s, true
}

// record queues e as file's entry, read in state before. A file whose size
// or modification time moved while it was checked is not recorded, because
// the entry may describe either version.
func (c *checkCache) record(fileKey string, before fileState, e checkCacheRecord) {
	native := filepath.FromSlash(before.path)
	st, err := c.dirs.lstat(native)
	if err != nil || st.ModTime().UnixNano() != before.mtime || st.Size() != before.size {
		return
	}
	if before.hash == "" {
		if before.hash, err = c.hashFile(native); err != nil {
			return
		}
	}
	payload, err := json.Marshal(e)
	if err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pending = append(c.pending, checkCacheWrite{
		path: before.path, fileKey: fileKey, contentHash: before.hash,
		mtime: before.mtime, size: before.size, recorded: before.recorded, payload: payload,
		overLimit: overLimitBlocks(e.Diags),
	})
}

// close records the queued entries in one transaction and closes the index.
// A failure to record leaves the next run to check those files again.
func (c *checkCache) close() {
	if c == nil {
		return
	}
	defer c.discard()
	c.mu.Lock()
	pending := c.pending
	c.pending = nil
	c.mu.Unlock()
	if len(pending) == 0 {
		return
	}
	tx, err := c.db.Begin()
	if err != nil {
		return
	}
	stmt, err := tx.Prepare(`INSERT OR REPLACE INTO files (path, run_key, build, file_key, content_hash, mtime, size, recorded, payload, project_run, over_limit) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		return
	}
	for _, w := range pending {
		if _, err := stmt.Exec(w.path, c.runKey, c.build, w.fileKey, w.contentHash, w.mtime, w.size, w.recorded, w.payload, c.projectRun, w.overLimit); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			return
		}
	}
	_ = stmt.Close()
	_ = tx.Commit()
}

// discard closes the index and the project root without recording.
func (c *checkCache) discard() {
	_ = c.db.Close()
	c.dirs.closeAll()
	_ = c.fsroot.Close()
}

// keyPath is the source's path beneath the project directory, slash-separated,
// which an entry is filed under. false for a file outside the project, which
// the cache does not hold.
func (c *checkCache) keyPath(file string) (string, bool) {
	rel, err := filepath.Rel(c.root, c.paths.abs(file))
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// readFile reads the file at native, a path beneath the project directory.
func (c *checkCache) readFile(native string) ([]byte, error) {
	f, err := c.fsroot.Open(native)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// hashFile returns the digest of the file at native, a path beneath the
// project directory.
func (c *checkCache) hashFile(native string) (string, error) {
	f, err := c.fsroot.Open(native)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// conceptsFingerprint is a digest of the concepts a terms store is built from,
// in the order it is built.
func conceptsFingerprint(concepts []termtypes.Concept) string {
	return digestJSON(concepts)
}

// digestJSON is the sha256 of v's JSON form, or unfingerprinted when v does
// not serialize.
func digestJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	if err := enc.Encode(v); err != nil {
		return unfingerprinted
	}
	sum := sha256.Sum256(buf.Bytes())
	return hex.EncodeToString(sum[:])
}

// cachedFile checks one file of a whole-project run through the cache. A file
// whose inputs are unchanged is replayed. Any other file is checked with run,
// and what it contributed is recorded. g is the governance resolved for the
// file. opts holds the options governed by it, with the file's own execution.
func (c *checkCache) cachedFile(ctx context.Context, a *App, file string, opts checkRunOptions, g fileGovernance, vocab *checkTerms,
	run func(ctx context.Context, opts checkRunOptions) checkedFile,
) checkedFile {
	parent := pluginLedgerFrom(ctx)
	fileKey, cacheable := c.fileKey(a, file, opts, g, vocab)
	var before fileState
	readable := false
	if cacheable {
		if e, ok := c.lookup(file, fileKey); ok {
			parent.replay(e.Plugins)
			return c.replay(opts, e)
		}
		before, readable = c.state(file)
	}
	usage := opts.usage
	fileOpts := opts
	fileOpts.usage = usage.fork()
	ledger := newPluginLedger()
	r := run(withPluginLedger(ctx, ledger), fileOpts)
	plugins := ledger.entries()
	parent.replay(plugins)
	deltas := fileOpts.usage.deltas()
	usage.absorb(deltas)
	r.opts.usage = usage
	if !cacheable || !readable || emptyReadsFrom(ctx).has(file) || len(r.carried) > 0 || r.err != nil || r.governErr != nil || r.execution == nil || !r.execution.warnings.empty() || opts.grammar.failed() {
		return r
	}
	content, comments := splitCommentBlocks(r.blocks)
	c.record(fileKey, before, checkCacheRecord{
		Diags:        r.diags,
		Links:        r.links,
		Analyzers:    r.execution.Analyzers,
		Contexts:     r.execution.Contexts,
		TermMatching: r.execution.TermMatching,
		ExtractionMS: r.execution.Timings.ExtractionMS,
		AnalyzersMS:  r.execution.Timings.AnalyzersMS,
		Blocks:       contentBlockCount(r.blocks),
		Content:      len(content) > 0,
		Comments:     len(comments) > 0,
		Usage:        deltas,
		Plugins:      plugins,
		Read:         r.read,
	})
	return r
}

// replay is the checkedFile a recorded entry stands for: its findings, with
// its analyzer runs, timings and usage counts recorded on the run as checking
// the file recorded them.
func (c *checkCache) replay(opts checkRunOptions, e checkCacheRecord) checkedFile {
	checkCacheReplays.Add(1)
	x := opts.execution
	if x != nil {
		x.Analyzers = append(x.Analyzers, e.Analyzers...)
		x.Contexts = append(x.Contexts, e.Contexts...)
		for _, m := range e.TermMatching {
			x.TermMatching = check.MergeTermMatching(x.TermMatching, m)
		}
		x.Timings.ExtractionMS += e.ExtractionMS
		x.Timings.AnalyzersMS += e.AnalyzersMS
	}
	opts.usage.absorb(e.Usage)
	return checkedFile{opts: opts, diags: e.Diags, links: e.Links, execution: x, read: e.Read, counted: true, blockCount: e.Blocks, hasContent: e.Content, hasComments: e.Comments}
}

// recipeInputsSum digests a recipe's bytes and the context files beside its
// content, which together decide every result a project cache keeps. A
// recipe that does not load digests its bytes alone.
func recipeInputsSum(recipePath string, recipe []byte) [sha256.Size]byte {
	h := sha256.New()
	h.Write(recipe)
	if proj, err := project.LoadWithOptions(recipePath, project.LoadOptions{SkipRequiresCheck: true}); err == nil {
		h.Write([]byte("\x00" + proj.ContextFilesDigest()))
	}
	var out [sha256.Size]byte
	copy(out[:], h.Sum(nil))
	return out
}
