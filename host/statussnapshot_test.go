package host

import (
	"bytes"
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `kapi status` keeps its coverage and source readiness in the project
// snapshot. These require a served report to equal one computed without any
// cache, in text and in JSON, and a run to compute again after each change
// the coverage depends on.

// statusOnce runs `kapi status` over the project at root, cached or not, in
// text or JSON, and returns its output and whether it was served.
func statusOnce(t *testing.T, newApp func() *App, root string, cached, asJSON bool) (string, bool) {
	t.Helper()
	if cached {
		t.Setenv("KAPI_NO_CHECK_CACHE", "")
		ageTree(t)
	} else {
		t.Setenv("KAPI_NO_CHECK_CACHE", "1")
	}
	app := newApp()
	// A progress line appears on stderr only once a run has taken
	// ProgressDelay, so whether the uncached run prints one depends on the
	// machine's speed, and a run served from the snapshot never does. The
	// command runs inside a progress line that writes nowhere, which takes its
	// phases, so the stderr compared below is only what the report says.
	quiet := newStepProgress(io.Discard, "status", 0, false)
	cmd := NewEnvCommand(withProgress(t.Context(), quiet), "status")
	AddProjectFlag(cmd)
	AddStatusFlags(cmd)
	require.NoError(t, cmd.Flags().Set("project", recipeOf(root)))
	if asJSON {
		require.NoError(t, cmd.Flags().Set("json", "true"))
	}
	var stderr bytes.Buffer
	cmd.SetErr(&stderr)
	before := projectSnapshotServed.Load()
	out, err := captureStdout(t, func() error { return app.RunStatus(cmd, nil) })
	require.NoError(t, err, stderr.String())
	app.Shutdown()
	return out + "\nstderr:\n" + stderr.String(), projectSnapshotServed.Load() > before
}

// requireStatusEquivalent requires the uncached report, the one that records
// the snapshot and the one served from it to be the same, in text and JSON.
func requireStatusEquivalent(t *testing.T, newApp func() *App, root string) string {
	t.Helper()
	var text string
	for _, asJSON := range []bool{false, true} {
		want, _ := statusOnce(t, newApp, root, false, asJSON)
		first, _ := statusOnce(t, newApp, root, true, asJSON)
		warm, served := statusOnce(t, newApp, root, true, asJSON)
		assert.Equal(t, want, first, "the report that records the snapshot is the uncached one")
		assert.Equal(t, want, warm, "the report served from the snapshot is the uncached one")
		assert.True(t, served, "an unchanged project's status is served from the snapshot")
		if !asJSON {
			text = want
		}
	}
	return text
}

func TestStatusSnapshot_ServesAndNoticesChanges(t *testing.T) {
	root, newApp := lookCacheProject(t)
	before := requireStatusEquivalent(t, newApp, root)

	writeRel(t, root, "i18n/nb/alerts.json", `{"title":"Varsler","intro":"Et varsel åpnes."}`)
	_, served := statusOnce(t, newApp, root, true, false)
	assert.False(t, served, "a new translation is measured again")
	after := requireStatusEquivalent(t, newApp, root)
	assert.NotEqual(t, before, after, "the new translation raises the coverage")

	require.NoError(t, os.Remove(recipeOf(root)[:len(recipeOf(root))-len("kapi.yaml")]+"nb.json"))
	_, served = statusOnce(t, newApp, root, true, false)
	assert.False(t, served, "a removed translation is measured again")
	requireStatusEquivalent(t, newApp, root)
}
