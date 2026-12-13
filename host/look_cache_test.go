package host

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The Overview counts each file's blocks from the check it runs, or from the
// read the check cache recorded with the file's findings, so a warm look reads
// no file. These run the Overview with the check cache on and off, before and
// after each kind of change it must notice, and require the same Overview.

// lookCacheRecipe declares a translated catalog, a docs collection whose
// translations live beside it, a YAML file read for its comments alone, and a
// Go file no format reads.
var lookCacheRecipe = `version: v1
id: ` + projectIDFor("lookcache") + `
name: lookcache
defaults:
  source_language: en
  target_languages: [nb]
collections:
  - name: app
    content:
      - path: en.json
        target: "{lang}.json"
  - name: docs
    content:
      - path: docs/*.json
        target: "i18n/{lang}/{path}.json"
  - name: config
    source_only: true
    content:
      - path: "conf/*.yaml"
        comments:
          only: true
      - path: "tools/*.go"
        comments:
          only: true
`

// lookCacheProject writes the project and returns its root and a function
// that opens a new App on its workspace, as each command run does.
func lookCacheProject(t *testing.T) (string, func() *App) {
	t.Helper()
	isolateCheckExecution(t)
	t.Setenv("KAPI_NO_PROJECT", "")
	workspace := t.TempDir()
	newApp := func() *App {
		a := &App{SourceLang: "en"}
		a.SetWorkspaceRoot(workspace)
		t.Cleanup(a.Shutdown)
		return a
	}
	root := t.TempDir()
	for rel, body := range map[string]string{
		"kapi.yaml":           lookCacheRecipe,
		"en.json":             `{"a":"Apple","b":"Banana","c":"Cherry"}`,
		"nb.json":             `{"a":"Eple","b":"Banan","c":"Kirsebær"}`,
		"docs/berths.json":    `{"title":"Berths","intro":"Declare a berth."}`,
		"docs/alerts.json":    `{"title":"Alerts","intro":"An alert opens."}`,
		"i18n/nb/berths.json": `{"title":"Kaiplasser","intro":"Meld en kaiplass."}`,
		"conf/app.yaml":       "# Send an e-mail when a berth opens.\nname: app\nlabel: Harbour app\n",
		"tools/gen.go":        "// Package gen writes the catalog.\npackage gen\n",
	} {
		writeRel(t, root, rel, body)
	}
	return root, newApp
}

// lookOnce runs the Overview in a new App with the check cache on or off, and
// returns its JSON and its text, and how many files the check replayed and the
// Overview read itself.
func lookOnce(t *testing.T, newApp func() *App, root string, cached bool) (m *LookProject, out string, replayed, read int64) {
	t.Helper()
	if cached {
		t.Setenv("KAPI_NO_CHECK_CACHE", "")
	} else {
		t.Setenv("KAPI_NO_CHECK_CACHE", "1")
	}
	app := newApp()
	replays, reads := checkCacheReplays.Load(), overviewReads.Load()
	m, err := app.LookProject(lookCommand(t.Context(), recipeOf(root)))
	require.NoError(t, err)
	app.Shutdown()
	js, err := json.MarshalIndent(m, "", " ")
	require.NoError(t, err)
	var text bytes.Buffer
	require.NoError(t, m.FormatText(&text))
	return m, string(js) + "\n" + text.String(), checkCacheReplays.Load() - replays, overviewReads.Load() - reads
}

// requireLookEquivalent looks at the project without the check cache, then
// through it cold and warm, and requires one Overview. The warm look replays
// every file it can and reads none itself. It returns the Overview.
func requireLookEquivalent(t *testing.T, newApp func() *App, root string) *LookProject {
	t.Helper()
	m, want, _, _ := lookOnce(t, newApp, root, false)
	_, first, _, _ := lookOnce(t, newApp, root, true)
	_, warm, replayed, read := lookOnce(t, newApp, root, true)
	assert.Equal(t, want, first, "the look that fills the check cache shows what an uncached look shows")
	assert.Equal(t, want, warm, "the look served from the check cache shows what an uncached look shows")
	assert.Positive(t, replayed, "the warm look replays files from the check cache")
	assert.Zero(t, read, "the warm look reads no file to count its blocks")
	return m
}

// lookFile returns the Overview's line for one file.
func lookFile(t *testing.T, m *LookProject, path string) LookFileSummary {
	t.Helper()
	for _, f := range m.Files {
		if f.Path == path {
			return f
		}
	}
	t.Fatalf("the Overview lists no %s: %+v", path, m.Files)
	return LookFileSummary{}
}

func TestLookCache_UnchangedProject(t *testing.T) {
	root, newApp := lookCacheProject(t)
	m := requireLookEquivalent(t, newApp, root)
	assert.Equal(t, 3, lookFile(t, m, "en.json").Blocks)
	assert.Equal(t, 2, lookFile(t, m, "docs/berths.json").Blocks)
	assert.Equal(t, 2, lookFile(t, m, "conf/app.yaml").Blocks, "a file read for its comments counts the blocks its reader reads")
	assert.Equal(t, "no reader for .go", lookFile(t, m, "tools/gen.go").Unread)
	require.NotNil(t, m.Languages)
	assert.Equal(t, 2, m.Languages.Languages)
	assert.Equal(t, 5, m.Languages.AwaitingReview, "three catalog strings and two docs strings wait for review")
}

func TestLookCache_NoticesAnEditedFile(t *testing.T) {
	root, newApp := lookCacheProject(t)
	requireLookEquivalent(t, newApp, root)
	writeRel(t, root, "docs/alerts.json", `{"title":"Alerts","intro":"An alert opens.","outro":"It closes."}`)
	m := requireLookEquivalent(t, newApp, root)
	assert.Equal(t, 3, lookFile(t, m, "docs/alerts.json").Blocks)
	// The same size, so only the content tells the versions apart.
	writeRel(t, root, "conf/app.yaml", "# Send an e-mail when a berth opens.\nname: app\nlabel: Harbo\nx: Qu\n")
	m = requireLookEquivalent(t, newApp, root)
	assert.Equal(t, 3, lookFile(t, m, "conf/app.yaml").Blocks)
}

func TestLookCache_NoticesAKeptRule(t *testing.T) {
	root, newApp := lookCacheProject(t)
	before := requireLookEquivalent(t, newApp, root)
	app := newApp()
	op, err := app.RecordContextObservation(t.Context(), ContextObserveRequest{
		Actor: person, Project: recipeOf(root), Term: "email", InsteadOf: []string{"e-mail"},
		Evidence: []optypes.Evidence{{Path: "conf/app.yaml", Quote: "Send an e-mail"}},
	})
	require.NoError(t, err)
	_, err = app.KeepContextOperation(t.Context(), ContextKeepRequest{Actor: person, Project: recipeOf(root), ID: op.ID})
	require.NoError(t, err)
	app.Shutdown()
	after := requireLookEquivalent(t, newApp, root)
	assert.Greater(t, after.Rules, before.Rules, "the kept rule is counted")
}

func TestLookCache_NoticesAReviewDecision(t *testing.T) {
	root, newApp := lookCacheProject(t)
	before := requireLookEquivalent(t, newApp, root)
	app := newApp()
	rep, err := app.ProjectConvergence(t.Context(), recipeOf(root), "en")
	require.NoError(t, err)
	decided := false
	for _, it := range rep.Review {
		if it.Source == "Apple" {
			ok, derr := decideUnit(t.Context(), app, recipeOf(root), ReviewUnitRef{File: it.File, Key: it.Key, Locale: it.Locale}, ReviewDecisionApproved, "")
			require.NoError(t, derr)
			decided = ok
		}
	}
	app.Shutdown()
	require.True(t, decided)
	after := requireLookEquivalent(t, newApp, root)
	require.NotNil(t, after.Languages)
	assert.Equal(t, before.Languages.AwaitingReview-1, after.Languages.AwaitingReview)
}

func TestLookCache_NoticesANewTranslation(t *testing.T) {
	root, newApp := lookCacheProject(t)
	before := requireLookEquivalent(t, newApp, root)
	writeRel(t, root, "i18n/nb/alerts.json", `{"title":"Varsler","intro":"Et varsel åpnes."}`)
	after := requireLookEquivalent(t, newApp, root)
	require.NotNil(t, after.Languages)
	assert.Equal(t, before.Languages.AwaitingReview+2, after.Languages.AwaitingReview)
}
