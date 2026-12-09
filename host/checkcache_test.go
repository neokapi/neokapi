package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/terms"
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
func requireEquivalent(t *testing.T, app *App, root string, flags func(*EnvCommand)) check.Report {
	t.Helper()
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
	require.NoError(t, db.Terms().AddConcept(t.Context(), terms.Concept{
		ID: "concept:close", Source: terms.TermSourceTerminology,
		Terms: []terms.Term{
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

// The project map counts each file's blocks over a limit as the last check of
// the whole project recorded them in the check cache. A file no such check has
// recorded says nothing, and a check whose flags change which findings a block
// gets leaves the count as the project's own check left it.
func TestContextMapCountsBlocksOverALimitFromTheProjectCheck(t *testing.T) {
	root := constraintsCheckProject(t)
	app := &App{}
	app.InitRegistries()
	t.Cleanup(app.Shutdown)
	recipe := recipeOf(root)
	extractNow(t, app, recipe)
	overLimit := func() *int {
		t.Helper()
		cmd := executionCommand(t)
		cmd.Flags().String(projectFlagName, recipe, "")
		m, err := app.ContextMap(t.Context(), cmd, contextnav.MapRequest{Zoom: true, Point: "app/mobile"})
		require.NoError(t, err)
		for _, u := range m.Unavailable {
			assert.NotContains(t, u, "over_limit", "the local project counts blocks over a limit")
		}
		for _, tile := range m.Tiles {
			if tile.Ref.ID == "locales/en/app.json" {
				return tile.Health.OverLimit
			}
		}
		t.Fatalf("no tile for the catalog in %+v", m.Tiles)
		return nil
	}
	assert.Nil(t, overLimit(), "no check of the project has recorded the file")

	report, _ := cacheCheck(t, app, root, true, nil)
	require.NotEmpty(t, report.Findings)
	got := overLimit()
	require.NotNil(t, got)
	assert.Equal(t, 1, *got, "the long string breaks the catalog's hard limit")

	cacheCheck(t, app, root, true, func(cmd *EnvCommand) {
		cmd.Flags().Int("max-chars", 0, "")
		require.NoError(t, cmd.Flags().Set("max-chars", "4"))
	})
	got = overLimit()
	require.NotNil(t, got)
	assert.Equal(t, 1, *got, "a check with --max-chars is not the project's check")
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
