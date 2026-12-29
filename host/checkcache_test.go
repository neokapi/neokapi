package host

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/storage"
)

// The check cache is an optimization, so its whole contract is equivalence: a
// whole-project check served from it reports exactly what a check that reads
// and analyzes every file reports. These run the check with the cache on and
// off over the same project, before and after each kind of change the cache
// must notice, and compare the reports with the clock values removed.

// cacheCheck runs a whole-project check of the project at root, with the
// cache on or off, and returns its report and how many files it replayed.
func cacheCheck(t *testing.T, app *App, root string, cached bool, flags func(*EnvCommand)) (check.Report, int64) {
	t.Helper()
	if cached {
		t.Setenv("KAPI_NO_CHECK_CACHE", "")
	} else {
		t.Setenv("KAPI_NO_CHECK_CACHE", "1")
	}
	cmd := executionCommand(t)
	cmd.Flags().String(projectFlagName, recipeOf(root), "")
	if flags != nil {
		flags(cmd)
	}
	before := checkCacheReplays.Load()
	report, err := app.ComputeCheck(cmd, nil)
	require.NoError(t, err)
	return report, checkCacheReplays.Load() - before
}

// comparable is a report's JSON with the wall-clock values removed: the
// timings, each analyzer's duration and the evaluation's time.
func comparable(t *testing.T, r check.Report) string {
	t.Helper()
	b, err := json.Marshal(r)
	require.NoError(t, err)
	var v any
	require.NoError(t, json.Unmarshal(b, &v))
	var strip func(any) any
	strip = func(v any) any {
		switch x := v.(type) {
		case map[string]any:
			out := map[string]any{}
			for k, val := range x {
				if k == "duration_ms" || k == "timings" || k == "at" {
					continue
				}
				out[k] = strip(val)
			}
			return out
		case []any:
			for i := range x {
				x[i] = strip(x[i])
			}
			return x
		}
		return v
	}
	out, err := json.MarshalIndent(strip(v), "", " ")
	require.NoError(t, err)
	return string(out)
}

// requireEquivalent checks the project cold through the cache, warm through
// it, and without it, and requires the three reports to be the same. It
// returns the uncached report.
//
// The project snapshot is switched off, so the warm run is served file by
// file. With it on, a run that starts more than checkCacheRacy after the
// project's files were last written records a snapshot, and the warm run is
// then served whole from it and replays no file: on a slow runner, that is
// how TestCheckCacheNoticesAChangedVoiceProfile reported no replays (#4280).
// The snapshot has tests of its own (projectsnapshot_test.go).
func requireEquivalent(t *testing.T, app *App, root string, flags func(*EnvCommand)) check.Report {
	t.Helper()
	t.Setenv("KAPI_NO_PROJECT_SNAPSHOT", "1")
	want, _ := cacheCheck(t, app, root, false, flags)
	first, _ := cacheCheck(t, app, root, true, flags)
	warm, replayed := cacheCheck(t, app, root, true, flags)
	assert.Equal(t, comparable(t, want), comparable(t, first), "the run that fills the cache reports what an uncached run reports")
	assert.Equal(t, comparable(t, want), comparable(t, warm), "the run served from the cache reports what an uncached run reports")
	assert.Positive(t, replayed, "the warm run replays files from the cache")
	return want
}

func writeRel(t *testing.T, root, rel, body string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
}

func TestCheckCacheReplaysAnUnchangedProject(t *testing.T) {
	app, root := spacesProject(t)
	report := requireEquivalent(t, app, root, nil)
	assert.NotEmpty(t, report.Findings, "the project has findings to replay")
	require.NotNil(t, report.Execution)
	assert.NotEmpty(t, report.Execution.Analyzers, "the analyzer runs and canaries are replayed with the findings")
}

func TestCheckCacheNoticesAnEditedFile(t *testing.T) {
	app, root := spacesProject(t)
	requireEquivalent(t, app, root, nil)
	// The same size, so only the content tells the versions apart.
	writeRel(t, root, "help/getting-started.md", "Each board belongs to a Workplace.\n\nThe Workplace admin invites people.\n")
	after := requireEquivalent(t, app, root, nil)
	for _, d := range after.Findings {
		assert.NotContains(t, d.Message, `"Workspace"`, "no finding about the wording the edit removed: %s", d.Message)
	}
}

// A file whose time and size are old enough to stand for its content is
// replayed without being read; one modified since is read and checked.
func TestCheckCacheTrustsAnOldFileByItsTimeAndSize(t *testing.T) {
	app, root := spacesProject(t)
	old := time.Now().Add(-time.Hour)
	require.NoError(t, filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			return os.Chtimes(path, old, old)
		}
		return err
	}))
	requireEquivalent(t, app, root, nil)
	writeRel(t, root, "legal/terms.md", "The Space is provided as is.\n")
	requireEquivalent(t, app, root, nil)
}

func TestCheckCacheNoticesATermRuleInTheTermsStore(t *testing.T) {
	app, root := spacesProject(t)
	writeRel(t, root, "help/board.md", "Archive the board when the project ends.\n")
	before := requireEquivalent(t, app, root, nil)

	// Written straight to the terms store, as a pull from a venue writes it:
	// nothing else the check reads moves.
	db, err := app.ProjectDB(t.Context(), root)
	require.NoError(t, err)
	require.NoError(t, db.Terms().AddConcept(t.Context(), termtypes.Concept{
		ID: "concept:close", Source: termtypes.TermSourceTerminology,
		Terms: []termtypes.Term{
			{Text: "close", Locale: model.LocaleEnglish, Status: model.TermPreferred},
			{Text: "archive", Locale: model.LocaleEnglish, Status: model.TermForbidden},
		},
	}))

	after := requireEquivalent(t, app, root, nil)
	assert.NotEqual(t, comparable(t, before), comparable(t, after), "the new concept changes the report")
}

func TestCheckCacheNoticesAChangedVoiceProfile(t *testing.T) {
	app, root := spacesProject(t)
	before := requireEquivalent(t, app, root, nil)

	writeRel(t, root, ".kapi/voice.yaml", "id: house\nname: House\ndescription: Plain and direct, for busy team leads.\n"+
		"tone:\n  guidelines: Lead with the answer.\nstyle:\n  prohibited_patterns:\n    - regex: '(?i)\\bboard\\b'\n      description: say project\n")
	_, err := app.ImportProjectContext(t.Context(), recipeOf(root), ContextImportRequest{})
	require.NoError(t, err)

	after := requireEquivalent(t, app, root, nil)
	assert.NotEqual(t, comparable(t, before), comparable(t, after), "the new pattern changes the report")
}

func TestCheckCacheNoticesAChangedRecipe(t *testing.T) {
	app, root := spacesProject(t)
	before := requireEquivalent(t, app, root, nil)
	// The help pages move to the API's channel: other governance and other
	// coordinates for the same files.
	recipe, err := os.ReadFile(recipeOf(root))
	require.NoError(t, err)
	moved := []byte(strings.Replace(string(recipe), "channel: customer/help", "channel: api/reference", 1))
	require.NoError(t, os.WriteFile(recipeOf(root), moved, 0o644))
	after := requireEquivalent(t, app, root, nil)
	assert.NotEqual(t, comparable(t, before), comparable(t, after), "the help pages are held to another channel's rules")
}

func TestCheckCacheNoticesACheckFlag(t *testing.T) {
	app, root := spacesProject(t)
	requireEquivalent(t, app, root, nil)
	limited := requireEquivalent(t, app, root, func(cmd *EnvCommand) { cmd.Flags().Int("max-chars", 20, "") })
	found := false
	for _, d := range limited.Findings {
		if d.Check == check.FamilyLength {
			found = true
		}
	}
	assert.True(t, found, "the length limit is checked, not replayed from the run without one")
}

func TestCheckCacheNoticesAnotherBuild(t *testing.T) {
	app, root := spacesProject(t)
	requireEquivalent(t, app, root, nil)
	prev := checkCacheBuild
	t.Cleanup(func() { checkCacheBuild = prev })
	checkCacheBuild = func(db *storage.DB) string { return "another build" }
	_, replayed := cacheCheck(t, app, root, true, nil)
	assert.Zero(t, replayed, "nothing another build recorded is replayed")
	requireEquivalent(t, app, root, nil)
}

// The cache of each project records the digest of the executable that runs, also
// when this process read the executable for another project before.
func TestExecutableDigest_IsTheSameForEachProject(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	body, err := os.ReadFile(exe)
	require.NoError(t, err)
	want := sha256.Sum256(body)
	for range 2 {
		db, err := storage.Open(filepath.Join(t.TempDir(), "checks.db"))
		require.NoError(t, err)
		_, err = db.Exec("CREATE TABLE builds (path TEXT PRIMARY KEY, size INTEGER, mtime INTEGER, digest TEXT)")
		require.NoError(t, err)
		assert.Equal(t, hex.EncodeToString(want[:]), executableDigest(db))
		var recorded string
		require.NoError(t, db.QueryRow("SELECT digest FROM builds").Scan(&recorded))
		assert.Equal(t, hex.EncodeToString(want[:]), recorded)
		require.NoError(t, db.Close())
	}
}

func TestOverLimitBlocksCountsEachBlockOnce(t *testing.T) {
	diags := []check.Diagnostic{
		{Rule: "length.max-chars-exceeded", Check: "length", Location: check.Location{Block: "b1"}},
		{Rule: "length.max-words-exceeded", Check: "length", Location: check.Location{Block: "b1"}},
		{Rule: "length.max-seconds-exceeded", Check: "length", Location: check.Location{Block: "b2"}},
		{Rule: "terms.vocabulary", Check: "terms", Location: check.Location{Block: "b3"}},
		{Rule: "length.max-lines-exceeded", Check: "length"},
	}
	assert.Equal(t, 3, overLimitBlocks(diags))
}
