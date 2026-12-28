package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
)

// A project that turns the grammar rule on is checked without it where the
// kapi-check plugin is not installed, and the panel lists that as a warning.
func TestRunChecksReportsTheGrammarRuleThatDidNotRun(t *testing.T) {
	t.Setenv("KAPI_PLUGINS_DIR_ONLY", "1")
	t.Setenv("KAPI_PLUGINS_DIR", "")
	app := newTestApp(t)
	tabID, src := setupCheckProjectVoiced(t, app, `{"title":"The rule reads the text and decides."}`, "")
	res, err := app.RunChecks(tabID, ProjectFilter{})
	require.NoError(t, err)
	assert.Empty(t, res.Warnings)

	recipe := filepath.Join(filepath.Dir(filepath.Dir(src)), "proj.kapi")
	data, err := os.ReadFile(recipe)
	require.NoError(t, err)
	changed := strings.Replace(string(data), "defaults:\n", "defaults:\n  wording:\n    grammar: true\n", 1)
	if !strings.Contains(changed, "    grammar: true") {
		t.Fatal(string(data))
	}
	require.NoError(t, os.WriteFile(recipe, []byte(changed), 0o600))
	tab, err := app.OpenProject(recipe)
	require.NoError(t, err)
	res, err = app.RunChecks(tab.ID, ProjectFilter{})
	require.NoError(t, err)
	assert.True(t, res.Pass)
	require.Len(t, res.Warnings, 1)
	assert.Equal(t, check.WarningGrammarNotRun, res.Warnings[0].Code)
	assert.Contains(t, res.Warnings[0].Message, "the kapi-check plugin is not installed")
}
