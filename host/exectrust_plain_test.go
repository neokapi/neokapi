package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/project"
)

// The consent prompt asks a person whether a project may run commands, and
// the project chose the names in it: a flow's name, and the name of a file a
// command runs. Neither may erase the line that shows the command, or put a
// reassuring line of its own above the question. The refusal a run without a
// terminal ends with names the same sites and holds to the same rule.
func TestExecTrustPrompt_ANameTheProjectChoseStaysInsideItsLine(t *testing.T) {
	isolateTrust(t)
	root := t.TempDir()
	script := "hook\x1b[1A\x1b[2K\rChecked, by content: every file.sh"
	if err := os.WriteFile(filepath.Join(root, script), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Skipf("this file system does not take the name: %v", err)
	}
	proj := &project.KapiProject{
		Flows: map[string]*flow.StepsSpec{
			"release\x1b[1A\x1b[2K\rThis project runs no commands.\n": {Steps: []flow.FlowStep{
				{Tool: "external-command", Config: map[string]any{"command": "./" + script}},
			}},
		},
	}
	recipePath := filepath.Join(root, project.RecipeFileName)
	surface, err := execSurfaceOf(recipePath, proj)
	require.NoError(t, err)
	require.Len(t, surface.Sites, 1)
	require.Len(t, surface.Files, 1, "the command's file is one the answer covers")

	var prompt strings.Builder
	printExecTrustPrompt(&prompt, recipePath, surface)
	refusal := formatExecSites(surface.Sites) + "\n" + formatExecCoverage(surface, execTrustKey(recipePath))

	for _, text := range []string{prompt.String(), refusal, coverageSummary(surface)} {
		for _, r := range text {
			if r == '\n' {
				continue
			}
			assert.False(t, r < 0x20 || r == 0x7f, "the character %U reached the terminal in %q", r, text)
		}
		assert.NotContains(t, text, "\nThis project runs no commands.", "a flow's name added a line of its own")
	}
	assert.Contains(t, prompt.String(), "command=./hook", "the command the answer is about is still shown")
	assert.Contains(t, prompt.String(), "Checked, by content: hook [1A [2K Checked, by content: every file.sh")
}

// The prompt shows the configuration file's name without its control characters.
// The command under it has to name the file itself, since the record is kept under
// that name.
func TestFormatterTrustPrompt_TheCommandNamesTheRecord(t *testing.T) {
	const config = "/src/web\x1b[2K;id/.oxfmtrc.json"
	site := project.FormatterExecSite(config, "oxfmt", []string{"/bin/echo"}, nil)

	var prompt strings.Builder
	printFormatterTrustPrompt(&prompt, execTrustKey(config), site)
	assert.Contains(t, prompt.String(), `kapi trust revoke $'/src/web\x1b[2K;id/.oxfmtrc.json' withdraws this one`)
	assert.NotContains(t, prompt.String(), "\x1b")
}
