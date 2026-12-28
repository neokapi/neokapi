package host

import (
	"bytes"
	"cmp"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/agentrules"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/version"
	"github.com/neokapi/neokapi/host/skills"
)

// The files kapi 1.5.1 wrote for Claude Code: its skill, and the same MCP entry
// as today.
const (
	skillPath = ".claude/skills/kapi/SKILL.md"
	mcp151    = `{
  "mcpServers": {
    "kapi": {
      "type": "stdio",
      "command": "kapi",
      "args": [
        "mcp",
        "--project",
        "kapi.yaml"
      ]
    }
  }
}
`
)

// runningVersion makes this process a kapi of the given version, so the test
// compares files as a release does.
func runningVersion(t *testing.T, v string) {
	t.Helper()
	was := version.Version
	version.Version = v
	t.Cleanup(func() { version.Version = was })
}

// skill151 is the SKILL.md of kapi 1.5.1, as that release wrote it into a
// project.
func skill151(t *testing.T) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "connect", "skill-1.5.1.md"))
	require.NoError(t, err)
	return strings.ReplaceAll(string(body), "\r\n", "\n")
}

// skillOf is a SKILL.md with another text, as the given version of kapi wrote it.
func skillOf(v string) string {
	return string(skills.Stamp([]byte("---\nname: kapi\n---\n\nAnother text.\n"), v))
}

// writeIn writes one file of a project.
func writeIn(t *testing.T, root, rel, body string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
}

// readIn reads one file of a project.
func readIn(t *testing.T, root, rel string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	require.NoError(t, err)
	return string(body)
}

func TestAssistantState(t *testing.T) {
	old := skill151(t)
	skill := func(body string) func(t *testing.T, root string) {
		return func(t *testing.T, root string) { writeIn(t, root, skillPath, body) }
	}

	tests := []struct {
		name string
		// running is the version of this kapi, 1.6.0 when empty.
		running string
		// connect are the assistants connected with the files of today, before
		// change.
		connect []AgentHost
		change  func(t *testing.T, root string)
		want    string
	}{
		{name: "no files", want: "not_connected"},
		{name: "the files of today", connect: []AgentHost{AgentHostClaudeCode}, want: "connected"},
		{
			name:    "the files of 1.5.1",
			connect: []AgentHost{AgentHostClaudeCode},
			change: func(t *testing.T, root string) {
				writeIn(t, root, skillPath, old)
				writeIn(t, root, ".mcp.json", mcp151)
			},
			want: "outdated",
		},
		{
			name:    "the skill of 1.5.1 with other line endings",
			connect: []AgentHost{AgentHostClaudeCode},
			change:  skill(strings.ReplaceAll(old, "\n", "\r\n")),
			want:    "outdated",
		},
		{
			name:    "the skill of 1.5.1 with a paragraph a person added",
			connect: []AgentHost{AgentHostClaudeCode},
			change:  skill(old + "\nAsk Kim before a release.\n"),
			want:    "connected",
		},
		{
			name:    "the skill of an older release, by its mark",
			connect: []AgentHost{AgentHostClaudeCode},
			change:  skill(skillOf("1.6.0-rc2")),
			want:    "outdated",
		},
		{
			name:    "the skill of an older release that a person changed",
			connect: []AgentHost{AgentHostClaudeCode},
			change:  skill(strings.Replace(skillOf("1.6.0-rc2"), "Another", "My", 1)),
			want:    "connected",
		},
		{
			name:    "the text of today, written by an older release",
			connect: []AgentHost{AgentHostClaudeCode},
			change: func(t *testing.T, root string) {
				body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(skillPath)))
				require.NoError(t, err)
				writeIn(t, root, skillPath, string(skills.Stamp(bytes.Split(body, []byte("\n<!-- "))[0], "1.5.9")))
			},
			want: "connected",
		},
		{
			name:    "the skill of a newer release",
			connect: []AgentHost{AgentHostClaudeCode},
			change:  skill(skillOf("1.7.0")),
			want:    "connected",
		},
		{
			name:    "the skill of a development build",
			connect: []AgentHost{AgentHostClaudeCode},
			change:  skill(skillOf("dev")),
			want:    "connected",
		},
		{
			name:    "the skill of 1.5.1 beside a development build",
			running: "v1.6.0-rc1-15-g8725414f93",
			connect: []AgentHost{AgentHostClaudeCode},
			change:  skill(old),
			want:    "connected",
		},
		{
			name:    "the entry of a version that forwarded no variables to Codex",
			connect: []AgentHost{AgentHostCodex},
			change: func(t *testing.T, root string) {
				writeIn(t, root, ".codex/config.toml",
					codexMCPServerBlock(mcpServerEntry{Command: "kapi", Args: []string{"mcp", "--project", "kapi.yaml"}}))
			},
			want: "outdated",
		},
		{
			name:    "one assistant with old files beside one with the files of today",
			connect: []AgentHost{AgentHostClaudeCode, AgentHostCursor},
			change:  skill(old),
			want:    "outdated",
		},
		{
			name:    "a target language added after the assistant was connected",
			connect: []AgentHost{AgentHostCursor},
			change: func(t *testing.T, root string) {
				proj, err := project.Load(recipeOf(root))
				require.NoError(t, err)
				proj.Defaults.TargetLanguages = []model.LocaleID{"nb"}
				require.NoError(t, project.Save(recipeOf(root), proj))
			},
			want: "outdated",
		},
		{
			name:    "a server entry a person changed",
			connect: []AgentHost{AgentHostClaudeCode},
			change: func(t *testing.T, root string) {
				writeIn(t, root, ".mcp.json", `{"mcpServers":{"kapi":{"command":"/opt/kapi","args":["mcp"],"env":{"A":"b"}}}}`)
			},
			want: "connected",
		},
		{
			name:    "an MCP configuration with no kapi server",
			connect: []AgentHost{AgentHostClaudeCode},
			change: func(t *testing.T, root string) {
				writeIn(t, root, ".mcp.json", `{"mcpServers":{"other":{"command":"other"}}}`)
				writeIn(t, root, skillPath, old)
			},
			want: "not_connected",
		},
		{
			name:    "the rules files deleted",
			connect: []AgentHost{AgentHostClaudeCode},
			change: func(t *testing.T, root string) {
				require.NoError(t, os.Remove(filepath.Join(root, filepath.FromSlash(agentrules.RootFile))))
			},
			want: "not_connected",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runningVersion(t, cmp.Or(tt.running, "1.6.0"))
			app, _ := contextOpsApp(t)
			root := connectFolder(t, "site")
			if len(tt.connect) > 0 {
				connectIn(t, app, root, ConnectOptions{Hosts: tt.connect})
			}
			if tt.change != nil {
				tt.change(t, root)
			}
			before := snapshot(t, root)
			assert.Equal(t, tt.want, app.AssistantState(t.Context(), recipeOf(root), root))
			assert.Equal(t, before, snapshot(t, root), "reading the state writes nothing")
		})
	}
}

// Connecting again updates kapi's own skill file and leaves every other as it is.
func TestConnectOverAnExistingSkillFile(t *testing.T) {
	old := skill151(t)
	const changed = "Kept .claude/skills/kapi/SKILL.md, because it was changed. " +
		"To get the current version, delete the file and run `kapi connect` again."

	tests := []struct {
		name    string
		running string
		held    string
		action  ConnectAction
		// note is the line about a file kapi left as it is.
		note string
	}{
		{"the skill of 1.5.1", "1.6.0", old, ConnectUpdated, ""},
		{"the skill of 1.5.1 with other line endings", "1.6.0", strings.ReplaceAll(old, "\n", "\r\n"), ConnectUpdated, ""},
		{"the skill of 1.5.1, a development build running", "dev", old, ConnectUpdated, ""},
		{"an older release's", "1.6.0", skillOf("1.5.9"), ConnectUpdated, ""},
		{"a development build's", "1.6.0", skillOf("dev"), ConnectUpdated, ""},
		{"a newer release's", "1.6.0", skillOf("1.7.0"), ConnectKept, "Kept .claude/skills/kapi/SKILL.md, because a newer version of kapi wrote it."},
		{"the skill of 1.5.1 with a paragraph a person added", "1.6.0", old + "\nAsk Kim before a release.\n", ConnectKept, changed},
		{"an older release's with a word changed", "1.6.0", strings.Replace(skillOf("1.5.9"), "Another", "My", 1), ConnectKept, changed},
		{"a person's own", "1.6.0", "---\nname: kapi\n---\n\nMine.\n", ConnectKept, changed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runningVersion(t, tt.running)
			app, _ := contextOpsApp(t)
			root := connectFolder(t, "site")
			connectIn(t, app, root, ConnectOptions{})
			today := readIn(t, root, skillPath)
			writeIn(t, root, skillPath, tt.held)

			dry := connectIn(t, app, root, ConnectOptions{DryRun: true})
			assert.Equal(t, tt.held, readIn(t, root, skillPath), "a dry run writes nothing")
			res := connectIn(t, app, root, ConnectOptions{})
			assert.Equal(t, tt.action, actions(res)[".claude/skills/kapi"])
			assert.Equal(t, actions(res), actions(dry))

			want := today
			if tt.action == ConnectKept {
				want = tt.held
			}
			assert.Equal(t, want, readIn(t, root, skillPath))
			assert.Equal(t, "connected", app.AssistantState(t.Context(), recipeOf(root), root))

			var text bytes.Buffer
			require.NoError(t, res.FormatText(&text))
			if tt.note == "" {
				assert.NotContains(t, text.String(), "Kept ")
			} else {
				assert.Equal(t, 1, strings.Count(text.String(), "\n"+tt.note+"\n"))
			}
		})
	}
}

// A new version of kapi with the same skill text rewrites no committed file.
func TestConnectLeavesTheSameTextOfAnotherVersion(t *testing.T) {
	runningVersion(t, "1.6.0")
	app, _ := contextOpsApp(t)
	root := connectFolder(t, "site")
	connectIn(t, app, root, ConnectOptions{})
	assert.Contains(t, readIn(t, root, skillPath), "<!-- kapi:owned 1.6.0 sha256:")
	before := snapshot(t, root)

	runningVersion(t, "1.7.0")
	res := connectIn(t, app, root, ConnectOptions{})
	assert.Equal(t, ConnectKept, actions(res)[".claude/skills/kapi"])
	assert.Equal(t, before, snapshot(t, root))
}

// The files an older kapi copied beside its SKILL.md stay with a SKILL.md a
// person changed, which may link to them.
func TestConnectKeepsTheFilesBesideAChangedSkill(t *testing.T) {
	runningVersion(t, "1.6.0")
	reference, err := fs.ReadFile(skills.Tree(), "kapi/references/check.md")
	require.NoError(t, err)
	const beside = ".claude/skills/kapi/references/check.md"
	app, _ := contextOpsApp(t)
	root := connectFolder(t, "site")
	connectIn(t, app, root, ConnectOptions{})

	writeIn(t, root, beside, string(reference))
	writeIn(t, root, skillPath, skill151(t)+"\nRead references/check.md.\n")
	connectIn(t, app, root, ConnectOptions{})
	assert.Equal(t, string(reference), readIn(t, root, beside))

	writeIn(t, root, skillPath, skill151(t))
	connectIn(t, app, root, ConnectOptions{})
	assert.NoFileExists(t, filepath.Join(root, filepath.FromSlash(beside)))
}

// kapi explain prints the hint for outdated files on a line of its own, and
// the next step stays the one of a connected project.
func TestLookPrintsTheHintForOutdatedFiles(t *testing.T) {
	const hint = "Update the assistant's files with `kapi connect`.\n"
	for state, want := range map[string]bool{"connected": false, "outdated": true, "not_connected": false} {
		t.Run(state, func(t *testing.T) {
			var out bytes.Buffer
			require.NoError(t, (&LookProject{Project: "site", Next: "kapi check", Assistant: state}).FormatText(&out))
			assert.Contains(t, out.String(), "Check with `kapi check`.")
			assert.Equal(t, want, bytes.HasSuffix(out.Bytes(), []byte(hint)))
			assert.Equal(t, want, bytes.Contains(out.Bytes(), []byte("kapi connect")))
		})
	}
}
