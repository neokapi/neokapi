package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/storage"
)

// The project snapshot keeps the result of a whole-project command (the
// Overview `kapi explain` assembles, a check of the whole project) beside the
// fingerprint of what it was computed from, and serves it again while the
// fingerprint is unchanged. docs/internals/performance.md, "The project
// snapshot", lists the inputs. Deleting it changes no result.

// projectSnapshotFileName is the snapshot index in the checkout's cache
// directory.
const projectSnapshotFileName = "snapshots.db"

// projectSnapshotFormat names the shape of a fingerprint and of a stored
// result. A change to either changes it, so no snapshot of another shape is
// served.
const projectSnapshotFormat = "project-snapshot/1"

// projectSnapshotServed counts the results served from a snapshot in this
// process, for the tests that prove a run was served from one.
var projectSnapshotServed atomic.Int64

var projectSnapshotMigrations = []storage.Migration{
	{
		Version:     1,
		Description: "whole-project results keyed by the fingerprint of their inputs",
		SQL: `CREATE TABLE snapshots (
			purpose     TEXT PRIMARY KEY,
			fingerprint TEXT NOT NULL,
			taken       INTEGER NOT NULL,
			instant     INTEGER NOT NULL,
			stores      TEXT NOT NULL,
			boundaries  TEXT NOT NULL,
			payload     BLOB NOT NULL
		);
		CREATE TABLE builds (
			path   TEXT PRIMARY KEY,
			size   INTEGER NOT NULL,
			mtime  INTEGER NOT NULL,
			digest TEXT NOT NULL
		);`,
	},
}

// snapshotInputs is what a whole-project result is computed from, besides
// the stores and the build, which every fingerprint holds.
type snapshotInputs struct {
	// purpose names the result: one snapshot is kept per purpose.
	purpose string
	recipe  string
	// files are the files the result reads: the content the project resolved
	// and any other file whose presence or bytes the result depends on. Each
	// is held by its size, modification time and file number.
	files []string
	// run is everything else the result depends on, as a JSON value: the
	// resolution, the flags and settings of the run.
	run any
}

// projectFingerprint is the digest of a result's inputs.
type projectFingerprint struct {
	digest string
	// stores digests the stores alone, with the recipe, which is what the
	// validity boundaries are read from.
	stores string
	// storeFiles are the databases among the stores.
	storeFiles []string
	// newest is the latest modification time among the inputs, and taken
	// when the fingerprint was taken. A fingerprint whose newest input is not
	// older than taken by checkCacheRacy cannot stand for the inputs: one of
	// them may change again within its clock tick.
	newest, taken int64
}

// trusted reports whether every input is older than the fingerprint by
// checkCacheRacy.
func (f projectFingerprint) trusted() bool {
	return f.digest != "" && f.newest < f.taken-int64(checkCacheRacy)
}

// projectSnapshot is the snapshot of one result for one run.
type projectSnapshot struct {
	db      *storage.DB
	in      snapshotInputs
	root    string
	build   string
	fp      projectFingerprint
	instant time.Time
	prior   *snapshotRow
}

// snapshotRow is a stored snapshot.
type snapshotRow struct {
	fingerprint, stores string
	taken, instant      int64
	boundaries          []int64
	payload             []byte
}

// openProjectSnapshot opens the snapshot of a result of the project at
// in.recipe, or returns nil when the result cannot be kept: the snapshot or
// the check cache is switched off, or an input cannot be named.
func (a *App) openProjectSnapshot(ctx context.Context, in snapshotInputs) *projectSnapshot {
	if in.recipe == "" || os.Getenv("KAPI_NO_CHECK_CACHE") != "" || os.Getenv("KAPI_NO_PROJECT_SNAPSHOT") != "" {
		return nil
	}
	root := filepath.Dir(in.recipe)
	layout, err := project.ResolveLayout(root)
	if err != nil {
		return nil
	}
	if err := project.EnsureLayout(layout); err != nil {
		return nil
	}
	db, err := storage.Open(filepath.Join(layout.CacheDir(), projectSnapshotFileName))
	if err != nil {
		return nil
	}
	if err := storage.Migrate(db, "project_snapshot_migrations", projectSnapshotMigrations); err != nil {
		_ = db.Close()
		return nil
	}
	s := &projectSnapshot{db: db, in: in, root: root, instant: a.GovernanceInstant()}
	if s.build = checkCacheBuild(db); s.build == "" {
		s.close()
		return nil
	}
	fp, ok := a.projectFingerprint(ctx, s)
	if !ok {
		s.close()
		return nil
	}
	s.fp = fp
	var row snapshotRow
	var boundaries string
	err = db.QueryRowContext(ctx, `SELECT fingerprint, taken, instant, stores, boundaries, payload FROM snapshots WHERE purpose = ?`, in.purpose).
		Scan(&row.fingerprint, &row.taken, &row.instant, &row.stores, &boundaries, &row.payload)
	if err == nil && json.Unmarshal([]byte(boundaries), &row.boundaries) == nil {
		s.prior = &row
	}
	return s
}

// lookup decodes the stored result into dst when its fingerprint is this
// run's, its inputs were older than its recording by checkCacheRacy, and no
// validity boundary lies between the instant it was computed at and this
// run's.
func (s *projectSnapshot) lookup(dst any) bool {
	if s == nil || s.prior == nil || s.prior.fingerprint != s.fp.digest {
		return false
	}
	if s.fp.newest >= s.prior.taken-int64(checkCacheRacy) {
		return false
	}
	now := s.instant.UnixNano()
	for _, b := range s.prior.boundaries {
		if s.prior.instant < b && b <= now {
			return false
		}
	}
	if json.Unmarshal(s.prior.payload, dst) != nil {
		return false
	}
	projectSnapshotServed.Add(1)
	return true
}

// record stores v as the result of this run's inputs. Nothing is stored when
// an input changed while the result was computed, when an input is too recent
// to trust, or when the stored snapshot already holds the same.
func (a *App) recordProjectSnapshot(ctx context.Context, s *projectSnapshot, v any) {
	if s == nil || !s.fp.trusted() {
		return
	}
	after, ok := a.projectFingerprint(ctx, s)
	if !ok || after.digest != s.fp.digest {
		return
	}
	payload, err := json.Marshal(v)
	if err != nil {
		return
	}
	var boundaries []int64
	if s.prior != nil && s.prior.stores == s.fp.stores {
		boundaries = s.prior.boundaries
	} else if boundaries, ok = a.validityBoundaries(ctx, s); !ok {
		return
	}
	if p := s.prior; p != nil && p.fingerprint == s.fp.digest && p.instant == s.instant.UnixNano() &&
		bytes.Equal(p.payload, payload) && slices.Equal(p.boundaries, boundaries) {
		return
	}
	if boundaries == nil {
		boundaries = []int64{}
	}
	encoded, err := json.Marshal(boundaries)
	if err != nil {
		return
	}
	_, _ = s.db.ExecContext(ctx, `INSERT OR REPLACE INTO snapshots (purpose, fingerprint, taken, instant, stores, boundaries, payload) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		s.in.purpose, s.fp.digest, s.fp.taken, s.instant.UnixNano(), s.fp.stores, string(encoded), payload)
}

// close closes the snapshot index.
func (s *projectSnapshot) close() {
	if s == nil {
		return
	}
	_ = s.db.Close()
}

// fileStamp is one input file as a fingerprint holds it.
type fileStamp struct {
	Path  string      `json:"p"`
	Mode  fs.FileMode `json:"m,omitempty"`
	Size  int64       `json:"s,omitempty"`
	Mtime int64       `json:"t,omitempty"`
	Ino   uint64      `json:"i,omitempty"`
	Gone  bool        `json:"g,omitempty"`
	// Header is the start of a write-ahead log (stampLog).
	Header string `json:"h,omitempty"`
}

// snapshotIgnoredEnv are the variables that change how a run is observed and
// nothing it computes: a CPU profile and an execution trace.
var snapshotIgnoredEnv = map[string]bool{"KAPI_CPUPROFILE": true, "KAPI_TRACE": true}

// projectFingerprint digests the inputs of s's result: the build, the
// plugins, the recipe, the working directory and the settings of the run, the
// environment kapi reads, the files the result reads, and the stores the
// project's governance, decisions and context are kept in.
func (a *App) projectFingerprint(ctx context.Context, s *projectSnapshot) (projectFingerprint, bool) {
	taken := time.Now().UnixNano()
	recipe, err := os.ReadFile(s.in.recipe)
	if err != nil {
		return projectFingerprint{}, false
	}
	recipeSum := sha256.Sum256(recipe)
	cwd, err := os.Getwd()
	if err != nil {
		return projectFingerprint{}, false
	}
	plugins, ok := a.checkCachePlugins()
	if !ok {
		return projectFingerprint{}, false
	}
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "KAPI_") && !snapshotIgnoredEnv[name] {
			env = append(env, kv)
		}
	}
	sort.Strings(env)

	files := statFiles(s.in.files)
	stores, storeFiles := a.storeStamps(s.root)
	newest := int64(0)
	for _, list := range [][]fileStamp{files, stores} {
		for _, st := range list {
			newest = max(newest, st.Mtime)
		}
	}
	storesDigest := digestJSON(struct {
		Recipe string      `json:"recipe"`
		Stores []fileStamp `json:"stores"`
	}{hex.EncodeToString(recipeSum[:]), stores})
	run, err := json.Marshal(s.in.run)
	if err != nil {
		return projectFingerprint{}, false
	}
	digest := digestJSON(struct {
		Format    string          `json:"format"`
		Purpose   string          `json:"purpose"`
		Build     string          `json:"build"`
		Plugins   []string        `json:"plugins"`
		Recipe    string          `json:"recipe"`
		RecipeSum string          `json:"recipe_sum"`
		Cwd       string          `json:"cwd"`
		DataDir   string          `json:"data_dir"`
		ConfigDir string          `json:"config_dir"`
		Settings  []string        `json:"settings"`
		Env       []string        `json:"env"`
		Run       json.RawMessage `json:"run"`
		Files     []fileStamp     `json:"files"`
		Stores    string          `json:"stores"`
	}{
		Format: projectSnapshotFormat, Purpose: s.in.purpose, Build: s.build, Plugins: plugins,
		Recipe: s.in.recipe, RecipeSum: hex.EncodeToString(recipeSum[:]), Cwd: cwd, DataDir: DataDir(), ConfigDir: ConfigDir(),
		Settings: []string{a.FormatFlag, a.Encoding, a.SourceLang, a.projectRoot()}, Env: env, Run: run,
		Files: files, Stores: storesDigest,
	})
	if digest == unfingerprinted {
		return projectFingerprint{}, false
	}
	_ = ctx
	return projectFingerprint{digest: digest, stores: storesDigest, storeFiles: storeFiles, newest: newest, taken: taken}, true
}

// statFiles stamps each file by its size, modification time and file number,
// in parallel and in the order given. A file that does not exist is stamped
// as gone, so a translation appearing changes the fingerprint.
func statFiles(paths []string) []fileStamp {
	out := make([]fileStamp, len(paths))
	workers := min(len(paths), 8)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			for i := w; i < len(paths); i += workers {
				out[i] = stampFile(paths[i], paths[i])
			}
		})
	}
	wg.Wait()
	return out
}

// stampFile stamps the file at path, recorded under name.
func stampFile(path, name string) fileStamp {
	st, err := os.Lstat(path)
	if err != nil {
		return fileStamp{Path: name, Gone: true}
	}
	return fileStamp{Path: name, Mode: st.Mode().Type(), Size: st.Size(), Mtime: st.ModTime().UnixNano(), Ino: project.FileNumber(st)}
}

// stampLog stamps a SQLite write-ahead log by its size and its header, and
// leaves its modification time out. The log is created when its database is
// opened, so its time moves with every run that reads the database; a write
// appends frames, which changes its size, and a log restarted from its
// beginning carries new salts in its header.
func stampLog(path string) fileStamp {
	st := stampFile(path, path)
	st.Mtime, st.Ino = 0, 0
	if st.Gone {
		return st
	}
	f, err := os.Open(path)
	if err != nil {
		return fileStamp{Path: path, Gone: true}
	}
	defer f.Close()
	header := make([]byte, 32)
	n, _ := f.Read(header)
	st.Header = hex.EncodeToString(header[:n])
	return st
}

// storeStamps stamps every file of the stores a project's results read: the
// workspace (the registry, the operation log and each project's context
// store), the configuration directory (named terms stores and the settings),
// and the checkout's state (the project store) apart from its caches. It
// returns the stamps, in path order, and the databases among them.
func (a *App) storeStamps(root string) ([]fileStamp, []string) {
	layout := project.LayoutAt(root)
	cache := layout.CacheDir()
	var stamps []fileStamp
	var dbs []string
	for _, dir := range []string{a.ensureProjectStores().workspaceRootFor(root), ConfigDir(), layout.LocalStateDir()} {
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil //nolint:nilerr // a store that cannot be read is stamped as what can be
			}
			if d.IsDir() {
				if path == cache {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if strings.HasSuffix(name, ".lock") || strings.HasSuffix(name, "-shm") {
				return nil
			}
			if strings.HasSuffix(name, "-wal") {
				// An empty log holds no write: the database reads as it would
				// without one, which is how a run that has not opened it yet
				// finds it.
				if st := stampLog(path); !st.Gone && st.Size > 0 {
					stamps = append(stamps, st)
				}
				return nil
			}
			stamps = append(stamps, stampFile(path, path))
			if strings.HasSuffix(name, ".db") {
				dbs = append(dbs, path)
			}
			return nil
		})
	}
	return stamps, dbs
}

// validityBoundaries reads every instant at which governance in force may
// change: the validity windows of the recipe's profiles, and every
// valid_from and valid_to the stores hold, in a column of that name or in a
// recorded operation. A result computed at one instant stands at a later
// one only when no boundary lies between them. false when a store cannot be
// read.
func (a *App) validityBoundaries(ctx context.Context, s *projectSnapshot) ([]int64, bool) {
	seen := map[int64]bool{}
	add := func(v string) {
		if t, err := project.ParseValidityBound(v); err == nil && t != nil {
			seen[t.UnixNano()] = true
		}
	}
	proj, err := project.LoadWithOptions(s.in.recipe, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return nil, false
	}
	for _, p := range proj.Profiles {
		add(p.ValidFrom)
		add(p.ValidTo)
	}
	for _, path := range s.fp.storeFiles {
		if !storeBoundaries(ctx, path, add) {
			return nil, false
		}
	}
	out := make([]int64, 0, len(seen))
	for b := range seen {
		out = append(out, b)
	}
	slices.Sort(out)
	return out, true
}

// storeBoundaries hands add every valid_from and valid_to the database at
// path holds: the values of columns of those names, and the values under
// those keys in the JSON its payload columns hold.
func storeBoundaries(ctx context.Context, path string, add func(string)) bool {
	db, err := storage.OpenReadOnly(path)
	if err != nil {
		return false
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		return false
	}
	var tables []string
	for rows.Next() {
		var name string
		if rows.Scan(&name) == nil {
			tables = append(tables, name)
		}
	}
	_ = rows.Close()
	for _, table := range tables {
		cols, err := tableColumns(ctx, db, table)
		if err != nil {
			return false
		}
		quoted := `"` + strings.ReplaceAll(table, `"`, `""`) + `"`
		for _, col := range []string{"valid_from", "valid_to"} {
			if !cols[col] {
				continue
			}
			if !scanStrings(ctx, db, `SELECT `+col+` FROM `+quoted+` WHERE `+col+` IS NOT NULL`, add) {
				return false
			}
		}
		for _, col := range []string{"payload", "properties"} {
			if !cols[col] {
				continue
			}
			q := `SELECT ` + col + ` FROM ` + quoted + ` WHERE instr(` + col + `, '"valid_') > 0`
			if !scanStrings(ctx, db, q, func(v string) { jsonBoundaries([]byte(v), add) }) {
				return false
			}
		}
	}
	return true
}

// tableColumns names the columns of a table.
func tableColumns(ctx context.Context, db *storage.DB, table string) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

// scanStrings hands each value of a one-column query to add.
func scanStrings(ctx context.Context, db *storage.DB, query string, add func(string)) bool {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var v []byte
		if rows.Scan(&v) == nil {
			add(string(v))
		}
	}
	return rows.Err() == nil
}

// jsonBoundaries hands add the string values under the keys valid_from and
// valid_to anywhere in a JSON document. A document that does not parse holds
// none a reader of it could apply.
func jsonBoundaries(data []byte, add func(string)) {
	var v any
	if json.Unmarshal(data, &v) != nil {
		return
	}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, val := range x {
				if s, ok := val.(string); ok && (k == "valid_from" || k == "valid_to") {
					add(s)
					continue
				}
				walk(val)
			}
		case []any:
			for _, val := range x {
				walk(val)
			}
		}
	}
	walk(v)
}
