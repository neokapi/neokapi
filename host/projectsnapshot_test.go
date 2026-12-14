package host

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/storage"
)

// The project snapshot serves a whole-project result again while nothing it
// was computed from has changed. Its contract is equivalence: a served result
// is the one a run that computes everything returns. These run the Overview
// and the check uncached, then through the snapshot, before and after each
// change it must notice.
//
// A snapshot is trusted only when every input is older than it by
// checkCacheRacy, so ageTree moves the test's files into the past before each
// run, as time does for a person's files between two commands.

// ageTree sets the modification time of every file under the test's
// temporary directories written since the last call an hour back. A file
// aged before keeps its time, and each call ages to a time of its own, so a
// file written between two calls has a time no other version of it had.
func ageTree(t *testing.T) {
	t.Helper()
	now := time.Now()
	at, recent := now.Add(-time.Hour), now.Add(-30*time.Minute)
	root := filepath.Dir(t.TempDir())
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if err != nil || info.ModTime().Before(recent) {
			return err
		}
		return os.Chtimes(path, at, at)
	}))
}

// snapshotLook runs the Overview through the snapshot, with the files aged,
// and reports whether it was served.
func snapshotLook(t *testing.T, newApp func() *App, root string) (string, bool) {
	t.Helper()
	ageTree(t)
	before := projectSnapshotServed.Load()
	_, out, _, _ := lookOnce(t, newApp, root, true)
	return out, projectSnapshotServed.Load() > before
}

// requireSnapshotLook requires the Overview computed without any cache, the
// Overview that records the snapshot, and the one served from it, to be the
// same, and the last to be served.
func requireSnapshotLook(t *testing.T, newApp func() *App, root string) string {
	t.Helper()
	_, want, _, _ := lookOnce(t, newApp, root, false)
	first, _ := snapshotLook(t, newApp, root)
	warm, served := snapshotLook(t, newApp, root)
	assert.Equal(t, want, first, "the Overview that records the snapshot is the uncached one")
	assert.Equal(t, want, warm, "the Overview served from the snapshot is the uncached one")
	assert.True(t, served, "an unchanged project is served from the snapshot")
	return want
}

// requireRecomputed requires the next Overview to be computed, not served,
// and to be the uncached one.
func requireRecomputed(t *testing.T, newApp func() *App, root string) {
	t.Helper()
	_, want, _, _ := lookOnce(t, newApp, root, false)
	got, served := snapshotLook(t, newApp, root)
	assert.False(t, served, "a changed project is not served from the snapshot")
	assert.Equal(t, want, got)
	requireSnapshotLook(t, newApp, root)
}

func TestProjectSnapshot_ServesAnUnchangedOverview(t *testing.T) {
	root, newApp := lookCacheProject(t)
	requireSnapshotLook(t, newApp, root)
}

func TestProjectSnapshot_NoticesFileChanges(t *testing.T) {
	root, newApp := lookCacheProject(t)
	requireSnapshotLook(t, newApp, root)

	steps := []struct {
		name   string
		change func()
	}{
		{"an edited file of the same size", func() {
			writeRel(t, root, "conf/app.yaml", "# Send an e-mail when a berth opens.\nname: app\nlabel: Harbo\nx: Qu\n")
		}},
		{"an edited file", func() {
			writeRel(t, root, "docs/alerts.json", `{"title":"Alerts","intro":"An alert opens.","outro":"It closes."}`)
		}},
		{"an added file", func() { writeRel(t, root, "docs/tides.json", `{"title":"Tides"}`) }},
		{"a renamed file", func() {
			require.NoError(t, os.Rename(filepath.Join(root, "docs/tides.json"), filepath.Join(root, "docs/currents.json")))
		}},
		{"a deleted file", func() { require.NoError(t, os.Remove(filepath.Join(root, "docs/currents.json"))) }},
		{"a new translation", func() { writeRel(t, root, "i18n/nb/alerts.json", `{"title":"Varsler","intro":"Et varsel åpnes."}`) }},
		{"a changed ignore file", func() { writeRel(t, root, ".kapiignore", "docs/alerts.json\n") }},
		{"a changed recipe", func() {
			body, err := os.ReadFile(recipeOf(root))
			require.NoError(t, err)
			writeRel(t, root, "kapi.yaml", strings.Replace(string(body), "  - name: config\n", "  - name: config\n    description: settings\n", 1))
		}},
	}
	for _, step := range steps {
		t.Log(step.name)
		step.change()
		requireRecomputed(t, newApp, root)
	}

	// A directory no pattern reaches holds nothing the Overview reads.
	writeRel(t, root, "conf/extra/more.yaml", "# Another e-mail.\nname: more\n")
	_, want, _, _ := lookOnce(t, newApp, root, false)
	got, served := snapshotLook(t, newApp, root)
	assert.True(t, served, "a file outside the content changes nothing the Overview reads")
	assert.Equal(t, want, got)
}

func TestProjectSnapshot_NoticesAKeptRule(t *testing.T) {
	root, newApp := lookCacheProject(t)
	before := requireSnapshotLook(t, newApp, root)
	app := newApp()
	op, err := app.RecordContextObservation(t.Context(), ContextObserveRequest{
		Actor: person, Project: recipeOf(root), Term: "email", InsteadOf: []string{"e-mail"},
		Evidence: []optypes.Evidence{{Path: "conf/app.yaml", Quote: "Send an e-mail"}},
	})
	require.NoError(t, err)
	_, err = app.KeepContextOperation(t.Context(), ContextKeepRequest{Actor: person, Project: recipeOf(root), ID: op.ID})
	require.NoError(t, err)
	app.Shutdown()
	requireRecomputed(t, newApp, root)
	after := requireSnapshotLook(t, newApp, root)
	assert.NotEqual(t, before, after, "the kept rule is counted")
}

func TestProjectSnapshot_NoticesAReviewDecision(t *testing.T) {
	root, newApp := lookCacheProject(t)
	before := requireSnapshotLook(t, newApp, root)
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
	requireRecomputed(t, newApp, root)
	after := requireSnapshotLook(t, newApp, root)
	assert.NotEqual(t, before, after, "the decision leaves one block fewer waiting")
}

func TestProjectSnapshot_NoticesAnotherBuild(t *testing.T) {
	root, newApp := lookCacheProject(t)
	requireSnapshotLook(t, newApp, root)
	prev := checkCacheBuild
	t.Cleanup(func() { checkCacheBuild = prev })
	checkCacheBuild = func(*storage.DB) string { return "another build" }
	requireRecomputed(t, newApp, root)
}

// snapshotCheck runs a check of the whole project through the snapshot, with
// the files aged, and reports whether it was served.
func snapshotCheck(t *testing.T, app *App, root string) (string, bool) {
	t.Helper()
	ageTree(t)
	before := projectSnapshotServed.Load()
	report, _ := cacheCheck(t, app, root, true, nil)
	return comparable(t, report), projectSnapshotServed.Load() > before
}

func TestProjectSnapshot_ServesAnUnchangedCheck(t *testing.T) {
	app, root := spacesProject(t)
	want, _ := cacheCheck(t, app, root, false, nil)
	first, _ := snapshotCheck(t, app, root)
	warm, served := snapshotCheck(t, app, root)
	assert.Equal(t, comparable(t, want), first)
	assert.Equal(t, comparable(t, want), warm)
	assert.True(t, served, "an unchanged project's check is served from the snapshot")

	writeRel(t, root, "help/getting-started.md", "Each board belongs to a Workspace.\n\nThe Workspace admin invites people today.\n")
	want, _ = cacheCheck(t, app, root, false, nil)
	got, served := snapshotCheck(t, app, root)
	assert.False(t, served, "an edited file is checked again")
	assert.Equal(t, comparable(t, want), got)
}

// A check served from the snapshot before the voice profile changes is
// computed again after it, with the files aged so the change is old enough to
// trust, and reports what the new profile finds.
func TestProjectSnapshot_NoticesAChangedVoiceProfile(t *testing.T) {
	app, root := spacesProject(t)
	// The first check of a new workspace creates the widened-rule tables in
	// workspace.db. With WAL off (storage_oneconn) that write moves the
	// database's modification time, so the snapshot run that makes it is too
	// recent to record. An uncached check makes it first.
	_, _ = cacheCheck(t, app, root, false, nil)
	_, _ = snapshotCheck(t, app, root)
	before, served := snapshotCheck(t, app, root)
	require.True(t, served, "the unchanged project's check is served from the snapshot")

	writeRel(t, root, ".kapi/voice.yaml", "id: house\nname: House\ndescription: Plain and direct, for busy team leads.\n"+
		"tone:\n  guidelines: Lead with the answer.\nstyle:\n  prohibited_patterns:\n    - regex: '(?i)\\bboard\\b'\n      description: say project\n")
	_, err := app.ImportProjectContext(t.Context(), recipeOf(root), ContextImportRequest{})
	require.NoError(t, err)

	want, _ := cacheCheck(t, app, root, false, nil)
	got, served := snapshotCheck(t, app, root)
	assert.False(t, served, "a check after the voice profile changed is not served from the snapshot")
	assert.Equal(t, comparable(t, want), got, "the check reports what an uncached check reports")
	assert.NotEqual(t, before, got, "the new pattern changes the report")
	assert.Contains(t, got, "say project", "the new pattern's finding is reported")

	// The run after it records the new result and is served from it.
	warm, served := snapshotCheck(t, app, root)
	assert.True(t, served, "the changed project's next check is served from the snapshot")
	assert.Equal(t, comparable(t, want), warm)
}

// A result computed at one instant is served at a later one only while no
// validity window opens or closes between them.
func TestProjectSnapshot_NoticesAValidityBoundary(t *testing.T) {
	app, root := spacesProject(t)
	body, err := os.ReadFile(recipeOf(root))
	require.NoError(t, err)
	writeRel(t, root, "kapi.yaml", strings.Replace(string(body), "  legal:\n    channels: [terms]\n", "  legal:\n    channels: [terms]\n    valid_to: 2099-01-01\n", 1))

	at := func(instant string) {
		parsed, perr := time.Parse(time.RFC3339, instant)
		require.NoError(t, perr)
		app.GovernanceInstant()
		app.governance = &governanceRun{at: parsed, noted: map[string]bool{}}
	}
	at("2098-12-31T10:00:00Z")
	// The first check of the project writes to the workspace. Where the
	// workspace keeps no write-ahead log (the storage_oneconn mode and the
	// browser), that moves workspace.db's modification time, so the run is
	// too recent to record from. The run after it records.
	_, _ = cacheCheck(t, app, root, true, nil)
	_, _ = snapshotCheck(t, app, root)
	at("2098-12-31T11:00:00Z")
	_, served := snapshotCheck(t, app, root)
	assert.True(t, served, "no boundary lies between the two instants")

	at("2099-01-02T00:00:00Z")
	want, _ := cacheCheck(t, app, root, false, nil)
	got, served := snapshotCheck(t, app, root)
	assert.False(t, served, "the legal profile's window closed between the two instants")
	assert.Equal(t, comparable(t, want), got)
}

// Switching the check cache off switches the snapshot off with it, so a run
// that asks for every file to be checked checks every file.
func TestProjectSnapshot_OffWithTheCheckCache(t *testing.T) {
	root, newApp := lookCacheProject(t)
	requireSnapshotLook(t, newApp, root)
	ageTree(t)
	before := projectSnapshotServed.Load()
	lookOnce(t, newApp, root, false)
	assert.Equal(t, before, projectSnapshotServed.Load())
}
