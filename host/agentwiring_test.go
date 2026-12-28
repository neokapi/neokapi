package host_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/skills"
)

// testSkills is a skill tree the shape of the real one: a directory named for
// the skill, a SKILL.md, and one reference file below it.
func testSkills() fstest.MapFS {
	return fstest.MapFS{
		"kapi/SKILL.md":            {Data: []byte("---\nname: kapi\n---\n")},
		"kapi/references/edit.md":  {Data: []byte("read, edit, write, verify\n")},
		"other/SKILL.md":           {Data: []byte("---\nname: other\n---\n")},
		"kapi/references/voice.md": {Data: []byte("retrieve, score, fix\n")},
	}
}

// wire runs the wiring over a fresh project root and returns the root and the
// result.
func wire(t *testing.T, hosts []host.AgentHost) (string, *host.AgentWiringResult) {
	t.Helper()
	root := t.TempDir()
	res, err := host.WriteAgentWiring(host.AgentWiringOptions{
		Root:   root,
		Hosts:  hosts,
		Skills: testSkills(),
	})
	require.NoError(t, err)
	return root, res
}

// readJSON reads a written config file back as a generic document.
func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err, "read %s", path)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

func TestAgentWiringWritesClaudeCodeConfigAndSkill(t *testing.T) {
	root, res := wire(t, []host.AgentHost{host.AgentHostClaudeCode})

	doc := readJSON(t, filepath.Join(root, ".mcp.json"))
	servers, ok := doc["mcpServers"].(map[string]any)
	require.True(t, ok, "Claude Code reads its servers under mcpServers")
	entry, ok := servers["kapi"].(map[string]any)
	require.True(t, ok, "the entry is named kapi")
	assert.Equal(t, "stdio", entry["type"])
	assert.Equal(t, "kapi", entry["command"])
	assert.Equal(t, []any{"mcp", "--project", "kapi.yaml"}, entry["args"],
		"the entry names the project, so the server never answers for whichever directory it started in")
	assert.NotContains(t, entry, "env", "no environment travels in a committed configuration file")

	body, err := os.ReadFile(filepath.Join(root, ".claude/skills/kapi/SKILL.md"))
	require.NoError(t, err, "the skill lands where Claude Code reads project skills")
	assert.Contains(t, string(body), "name: kapi")
	_, err = os.Stat(filepath.Join(root, ".claude/skills/kapi/references/edit.md"))
	require.NoError(t, err, "a skill's reference files travel with it")

	assert.Equal(t, []host.AgentHost{host.AgentHostClaudeCode}, res.Hosts)
	require.Len(t, res.Files, 3, "one config file and one entry per skill")
	for _, f := range res.Files {
		assert.Equal(t, host.AgentWiringCreated, f.Action, "%s", f.Path)
		assert.False(t, filepath.IsAbs(f.Path), "a reported path is project-relative: %s", f.Path)
	}
}

func TestAgentWiringWritesEachHostsOwnSpelling(t *testing.T) {
	root, _ := wire(t, host.AgentHosts())

	// VS Code reads `servers`; Claude Code and Cursor read `mcpServers`. A key
	// the host does not read is silently inert, which is the whole reason this
	// is asserted rather than remembered.
	cursor := readJSON(t, filepath.Join(root, ".cursor/mcp.json"))
	assert.Contains(t, cursor, "mcpServers")
	assert.NotContains(t, cursor, "servers")

	code := readJSON(t, filepath.Join(root, ".vscode/mcp.json"))
	assert.Contains(t, code, "servers")
	assert.NotContains(t, code, "mcpServers")

	_, err := os.Stat(filepath.Join(root, ".agents/skills/kapi/SKILL.md"))
	require.NoError(t, err, "the cross-client skills directory gets the same skill")
}

// TestAgentWiringWritesCodexTOML is issue #2911. Codex reads a repository's own
// .codex/config.toml, so the entry goes there rather than into anything under
// the person's home directory.
func TestAgentWiringWritesCodexTOML(t *testing.T) {
	root, res := wire(t, []host.AgentHost{host.AgentHostCodex})

	written, err := os.ReadFile(filepath.Join(root, ".codex/config.toml"))
	require.NoError(t, err)
	assert.Equal(t, "[mcp_servers.kapi]\ncommand = \"kapi\"\nargs = [\"mcp\", \"--project\", \"kapi.yaml\"]\n"+
		"env_vars = ["+quotedList(host.RootEnvVars)+"]\n",
		string(written))

	require.Len(t, res.Files, 1, "Codex takes the server entry; the skill reaches it through .agents")
	assert.Equal(t, ".codex/config.toml", res.Files[0].Path)
	assert.Equal(t, host.AgentWiringCreated, res.Files[0].Action)
}

// quotedList renders names the way a TOML array of strings holds them.
func quotedList(names []string) string {
	quoted := make([]string, 0, len(names))
	for _, name := range names {
		quoted = append(quoted, strconv.Quote(name))
	}
	return strings.Join(quoted, ", ")
}

// TestAgentWiringCodexForwardsEveryRoot is issue #2923. Codex starts a stdio
// server with a fixed environment and drops the rest, so the entry names every
// variable kapi resolves a root from; a kapi started by Codex then keeps its
// stores where the shell's kapi keeps them.
func TestAgentWiringCodexForwardsEveryRoot(t *testing.T) {
	root, _ := wire(t, []host.AgentHost{host.AgentHostCodex})
	written, err := os.ReadFile(filepath.Join(root, ".codex/config.toml"))
	require.NoError(t, err)
	for _, name := range []string{"KAPI_DATA_DIR", "KAPI_CONFIG_DIR", "XDG_DATA_HOME", "XDG_CACHE_HOME",
		"KAPI_PLUGINS_DIR", "KAPI_PLUGINS_DIR_ONLY", "KAPI_PROJECT", "KAPI_NO_PROJECT"} {
		assert.Contains(t, string(written), strconv.Quote(name))
	}
}

// An entry an earlier kapi wrote forwards no variable. It is kapi's own, so a
// run refreshes it to forward the roots; an entry forwarding a variable kapi
// never named is someone's and is kept.
func TestAgentWiringRefreshesACodexEntryWithoutEnvVars(t *testing.T) {
	root := t.TempDir()
	held := "# mine\n[sandbox_workspace_write]\nnetwork_access = true\n\n" +
		"[mcp_servers.kapi]\ncommand = \"kapi\"\nargs = [\"mcp\", \"--project\", \"kapi.yaml\"]\n"
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".codex"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".codex/config.toml"), []byte(held), 0o644))

	res, err := host.WriteAgentWiring(host.AgentWiringOptions{Root: root, Hosts: []host.AgentHost{host.AgentHostCodex}})
	require.NoError(t, err)
	assert.Equal(t, host.AgentWiringUpdated, res.Files[0].Action)
	written, err := os.ReadFile(filepath.Join(root, ".codex/config.toml"))
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(written), "# mine\n[sandbox_workspace_write]\nnetwork_access = true\n"), "the rest of the file is untouched:\n%s", written)
	assert.Equal(t, 1, strings.Count(string(written), "[mcp_servers.kapi]"))
	assert.Contains(t, string(written), "env_vars = ["+quotedList(host.RootEnvVars)+"]\n")

	theirs := "[mcp_servers.kapi]\ncommand = \"kapi\"\nargs = [\"mcp\", \"--project\", \"kapi.yaml\"]\nenv_vars = [\"KAPI_DATA_DIR\", \"MY_TOKEN\"]\n"
	require.NoError(t, os.WriteFile(filepath.Join(root, ".codex/config.toml"), []byte(theirs), 0o644))
	res, err = host.WriteAgentWiring(host.AgentWiringOptions{Root: root, Hosts: []host.AgentHost{host.AgentHostCodex}})
	require.NoError(t, err)
	assert.Equal(t, host.AgentWiringKept, res.Files[0].Action)
	written, err = os.ReadFile(filepath.Join(root, ".codex/config.toml"))
	require.NoError(t, err)
	assert.Equal(t, theirs, string(written))
}

// The JSON hosts take an `env` map of values, not names to forward, and a
// value would be one machine's path in a committed file. Their entries carry
// no environment.
func TestAgentWiringJSONHostsCarryNoEnv(t *testing.T) {
	root, _ := wire(t, []host.AgentHost{host.AgentHostClaudeCode, host.AgentHostCursor, host.AgentHostVSCode})
	for path, key := range map[string]string{".mcp.json": "mcpServers", ".cursor/mcp.json": "mcpServers", ".vscode/mcp.json": "servers"} {
		entry := readJSON(t, filepath.Join(root, path))[key].(map[string]any)["kapi"].(map[string]any)
		assert.NotContains(t, entry, "env", path)
		assert.NotContains(t, entry, "env_vars", path)
	}
}

// TestAgentWiringAppendsToAPersonsCodexConfig: the file carries their sandbox,
// hook and model settings for this repository, so the entry is appended and
// everything else is left byte for byte.
func TestAgentWiringAppendsToAPersonsCodexConfig(t *testing.T) {
	root := t.TempDir()
	held := "# the sandbox this repository runs under\n[sandbox_workspace_write]\nnetwork_access = true\n"
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".codex"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".codex/config.toml"), []byte(held), 0o644))

	res, err := host.WriteAgentWiring(host.AgentWiringOptions{
		Root: root, Hosts: []host.AgentHost{host.AgentHostCodex},
	})
	require.NoError(t, err)
	assert.Equal(t, host.AgentWiringUpdated, res.Files[0].Action)

	written, err := os.ReadFile(filepath.Join(root, ".codex/config.toml"))
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(written), held), "what was there is untouched")
	assert.Contains(t, string(written), "[mcp_servers.kapi]")
}

// TestAgentWiringKeepsACodexEntrySomeoneElseWrote: whatever it says, somebody
// put it there.
func TestAgentWiringKeepsACodexEntrySomeoneElseWrote(t *testing.T) {
	root := t.TempDir()
	held := "[mcp_servers.kapi]\ncommand = \"/usr/local/bin/kapi\"\nargs = [\"mcp\"]\n"
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".codex"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".codex/config.toml"), []byte(held), 0o644))

	res, err := host.WriteAgentWiring(host.AgentWiringOptions{
		Root: root, Hosts: []host.AgentHost{host.AgentHostCodex},
	})
	require.NoError(t, err)
	assert.Equal(t, host.AgentWiringKept, res.Files[0].Action)

	written, err := os.ReadFile(filepath.Join(root, ".codex/config.toml"))
	require.NoError(t, err)
	assert.Equal(t, held, string(written))
}

func TestAgentWiringIsIdempotent(t *testing.T) {
	root, _ := wire(t, host.AgentHosts())
	before := treeSnapshot(t, root)

	res, err := host.WriteAgentWiring(host.AgentWiringOptions{
		Root: root, Hosts: host.AgentHosts(), Skills: testSkills(),
	})
	require.NoError(t, err)
	assert.Equal(t, before, treeSnapshot(t, root), "a second run writes nothing new")
	for _, f := range res.Files {
		assert.Contains(t, []host.AgentWiringAction{host.AgentWiringKept, host.AgentWiringUnchanged}, f.Action,
			"%s", f.Path)
	}
}

func TestAgentWiringKeepsAnEntrySomeoneElseWrote(t *testing.T) {
	root := t.TempDir()
	held := `{
  "mcpServers": {
    "kapi": {"command": "/opt/mine/kapi", "args": ["mcp", "--all-tools"]},
    "other": {"command": "other"}
  },
  "extra": true
}
`
	require.NoError(t, os.WriteFile(filepath.Join(root, ".mcp.json"), []byte(held), 0o644))

	res, err := host.WriteAgentWiring(host.AgentWiringOptions{
		Root: root, Hosts: []host.AgentHost{host.AgentHostClaudeCode},
	})
	require.NoError(t, err)

	raw, err := os.ReadFile(filepath.Join(root, ".mcp.json"))
	require.NoError(t, err)
	assert.Equal(t, held, string(raw), "a file that already names a kapi server is read and left alone")
	require.NotEmpty(t, res.Files)
	assert.Equal(t, host.AgentWiringKept, res.Files[0].Action)
}

func TestAgentWiringKeepsWhatElseIsInTheFile(t *testing.T) {
	root := t.TempDir()
	held := `{"mcpServers":{"other":{"command":"other","args":["serve"]}},"inputs":[{"id":"token"}]}`
	require.NoError(t, os.WriteFile(filepath.Join(root, ".mcp.json"), []byte(held), 0o644))

	_, err := host.WriteAgentWiring(host.AgentWiringOptions{
		Root: root, Hosts: []host.AgentHost{host.AgentHostClaudeCode},
	})
	require.NoError(t, err)

	doc := readJSON(t, filepath.Join(root, ".mcp.json"))
	assert.Contains(t, doc, "inputs", "a key kapi does not know about survives")
	servers := doc["mcpServers"].(map[string]any)
	assert.Contains(t, servers, "other", "another server stays")
	assert.Contains(t, servers, "kapi", "kapi's server is added beside it")
}

func TestAgentWiringWritesNothingForNoHosts(t *testing.T) {
	root, res := wire(t, nil)
	assert.Empty(t, res.Files)
	assert.Empty(t, res.Hosts)
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	assert.Empty(t, entries, "`--agents none` leaves the project as it found it")
}

func TestAgentWiringStaysInsideTheProject(t *testing.T) {
	root, res := wire(t, host.AgentHosts())
	for _, f := range res.Files {
		abs := filepath.Join(root, filepath.FromSlash(f.Path))
		rel, err := filepath.Rel(root, abs)
		require.NoError(t, err)
		assert.NotContains(t, rel, "..", "every path written is under the project root: %s", f.Path)
	}
}

// TestAgentWiringNamesTheRecipeAndNotAPathToIt: the entry is committed and
// shared, so a directory that resolves on one machine must not reach it.
func TestAgentWiringNamesTheRecipeAndNotAPathToIt(t *testing.T) {
	root := t.TempDir()
	res, err := host.WriteAgentWiring(host.AgentWiringOptions{
		Root:   root,
		Hosts:  []host.AgentHost{host.AgentHostClaudeCode},
		Recipe: filepath.Join(root, "kapi.yaml"),
	})
	require.NoError(t, err)

	raw, err := os.ReadFile(filepath.Join(root, ".mcp.json"))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), root, "no machine path reaches a committed file")
	assert.Contains(t, string(raw), `"kapi.yaml"`)
	require.NotEmpty(t, res.Files)
	assert.Contains(t, res.Files[0].Detail, "kapi mcp --project kapi.yaml")
}

// TestAgentWiringRefreshesTheSkillItShips pins the one place the wiring
// overwrites something: the files of the skill kapi wrote before.
//
// The skill names commands and flags, so a copy that lags the binary teaches
// an assistant a kapi this binary does not have. What the binary did not put
// there is left where it is.
func TestAgentWiringRefreshesTheSkillItShips(t *testing.T) {
	root, _ := wire(t, []host.AgentHost{host.AgentHostClaudeCode})

	skill := filepath.Join(root, ".claude/skills/kapi")
	require.NoError(t, os.WriteFile(filepath.Join(skill, "SKILL.md"), skills.Stamp([]byte("stale\n"), "1.5.0"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(skill, "NOTES.md"), []byte("mine\n"), 0o644))

	res, err := host.WriteAgentWiring(host.AgentWiringOptions{
		Root: root, Hosts: []host.AgentHost{host.AgentHostClaudeCode}, Skills: testSkills(),
	})
	require.NoError(t, err)

	body, err := os.ReadFile(filepath.Join(skill, "SKILL.md"))
	require.NoError(t, err)
	assert.Contains(t, string(body), "name: kapi", "the shipped file is refreshed to what this binary carries")

	mine, err := os.ReadFile(filepath.Join(skill, "NOTES.md"))
	require.NoError(t, err)
	assert.Equal(t, "mine\n", string(mine), "a file the binary does not ship is left alone")

	var refreshed bool
	for _, f := range res.Files {
		if f.Path == ".claude/skills/kapi" {
			refreshed = f.Action == host.AgentWiringUpdated
		}
	}
	assert.True(t, refreshed, "the result says the skill was refreshed")
}

func TestParseAgentHosts(t *testing.T) {
	cases := []struct {
		name     string
		spec     string
		want     []host.AgentHost
		explicit bool
		wantErr  bool
	}{
		{name: "empty asks for detection", spec: "", explicit: false},
		{name: "none writes nothing", spec: "none", explicit: true},
		{name: "all is every host", spec: "all", want: host.AgentHosts(), explicit: true},
		{
			name: "a list is read in the order kapi writes them", spec: "vscode, claude-code",
			want:     []host.AgentHost{host.AgentHostClaudeCode, host.AgentHostVSCode},
			explicit: true,
		},
		{name: "a name kapi does not wire is refused", spec: "emacs", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, explicit, err := host.ParseAgentHosts(tc.spec)
			if tc.wantErr {
				require.Error(t, err)
				assert.ErrorIs(t, err, host.ErrUnknownAgentHost)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.explicit, explicit)
		})
	}
}

func TestDetectAgentHostsFollowsWhatTheProjectAlreadyKeeps(t *testing.T) {
	bare := t.TempDir()
	assert.Equal(t, []host.AgentHost{host.AgentHostClaudeCode}, host.DetectAgentHosts(bare),
		"a project that has met no agent is still wired for Claude Code")

	used := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(used, ".cursor"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(used, ".vscode"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(used, ".codex"), 0o755))
	assert.Equal(t,
		[]host.AgentHost{
			host.AgentHostClaudeCode, host.AgentHostCursor, host.AgentHostVSCode, host.AgentHostCodex,
		},
		host.DetectAgentHosts(used))
}

// treeSnapshot reads every file under root into a path-to-content map, so two
// runs can be compared byte for byte.
func treeSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		body, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return rerr
		}
		out[filepath.ToSlash(rel)] = string(body)
		return nil
	}))
	return out
}

// A project that declares target languages gets the translation tools beside
// the writing ones; a project with none gets the default set and no flag.
func TestAgentWiringNamesTheToolSets(t *testing.T) {
	root := t.TempDir()
	_, err := host.WriteAgentWiring(host.AgentWiringOptions{
		Root:  root,
		Hosts: []host.AgentHost{host.AgentHostClaudeCode, host.AgentHostCodex},
		Tools: []string{"writing", "translation"},
	})
	require.NoError(t, err)

	servers := readJSON(t, filepath.Join(root, ".mcp.json"))["mcpServers"].(map[string]any)
	assert.Equal(t, []any{"mcp", "--project", "kapi.yaml", "--tools", "writing,translation"},
		servers["kapi"].(map[string]any)["args"])
	codex, err := os.ReadFile(filepath.Join(root, ".codex/config.toml"))
	require.NoError(t, err)
	assert.Contains(t, string(codex), `args = ["mcp", "--project", "kapi.yaml", "--tools", "writing,translation"]`)
}

// An entry exactly as kapi writes it is kapi's own and follows the recipe: a
// project that gains target languages gets the translation tools on the next
// run, in the JSON configs and in Codex's TOML alike. An entry someone edited
// is theirs and is kept.
func TestAgentWiringRefreshesItsOwnEntry(t *testing.T) {
	root := t.TempDir()
	hosts := []host.AgentHost{host.AgentHostClaudeCode, host.AgentHostCodex}
	_, err := host.WriteAgentWiring(host.AgentWiringOptions{Root: root, Hosts: hosts})
	require.NoError(t, err)

	res, err := host.WriteAgentWiring(host.AgentWiringOptions{
		Root: root, Hosts: hosts, Tools: []string{"writing", "translation"},
	})
	require.NoError(t, err)
	for _, f := range res.Files {
		assert.Equal(t, host.AgentWiringUpdated, f.Action, "%s", f.Path)
	}
	servers := readJSON(t, filepath.Join(root, ".mcp.json"))["mcpServers"].(map[string]any)
	assert.Contains(t, servers["kapi"].(map[string]any)["args"], "--tools")
	codex, err := os.ReadFile(filepath.Join(root, ".codex/config.toml"))
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(codex), "[mcp_servers.kapi]"), "the block is replaced, not appended:\n%s", codex)
	assert.Contains(t, string(codex), `"--tools", "writing,translation"`)

	again, err := host.WriteAgentWiring(host.AgentWiringOptions{
		Root: root, Hosts: hosts, Tools: []string{"writing", "translation"},
	})
	require.NoError(t, err)
	for _, f := range again.Files {
		assert.Equal(t, host.AgentWiringUnchanged, f.Action, "%s", f.Path)
	}

	// A person's own entry, with an environment kapi never writes, is kept.
	own := `{"mcpServers":{"kapi":{"type":"stdio","command":"kapi","args":["mcp","--project","kapi.yaml"],"env":{"X":"1"}}}}`
	require.NoError(t, os.WriteFile(filepath.Join(root, ".mcp.json"), []byte(own), 0o644))
	kept, err := host.WriteAgentWiring(host.AgentWiringOptions{
		Root: root, Hosts: []host.AgentHost{host.AgentHostClaudeCode},
	})
	require.NoError(t, err)
	assert.Equal(t, host.AgentWiringKept, kept.Files[0].Action)
	after, err := os.ReadFile(filepath.Join(root, ".mcp.json"))
	require.NoError(t, err)
	assert.Equal(t, own, string(after))
}

// A skill directory an earlier kapi filled with reference files keeps only
// what this binary ships: the files kapi recognises as its own are removed,
// directories they leave empty go with them, and anything else stays and is
// reported.
func TestAgentWiringRemovesFilesAnEarlierKapiCopied(t *testing.T) {
	root, _ := wire(t, []host.AgentHost{host.AgentHostClaudeCode})
	skill := filepath.Join(root, ".claude/skills/kapi")
	require.NoError(t, os.WriteFile(filepath.Join(skill, "NOTES.md"), []byte("mine\n"), 0o644))

	short := fstest.MapFS{"kapi/SKILL.md": {Data: []byte("---\nname: kapi\n---\nshort\n")}}
	retired := func(body []byte) bool {
		s := string(body)
		return s == "read, edit, write, verify\n" || s == "retrieve, score, fix\n"
	}
	res, err := host.WriteAgentWiring(host.AgentWiringOptions{
		Root: root, Hosts: []host.AgentHost{host.AgentHostClaudeCode}, Skills: short, Retired: retired,
	})
	require.NoError(t, err)

	assert.NoDirExists(t, filepath.Join(skill, "references"), "an emptied directory is removed")
	assert.FileExists(t, filepath.Join(skill, "NOTES.md"))
	var file host.AgentWiringFile
	for _, f := range res.Files {
		if f.Path == ".claude/skills/kapi" {
			file = f
		}
	}
	assert.Equal(t, host.AgentWiringUpdated, file.Action)
	assert.Equal(t, []string{"references/edit.md", "references/voice.md"}, file.Removed)
	assert.Equal(t, []string{"NOTES.md"}, file.Kept)
	assert.Equal(t, "1 file", file.Detail)
}

// TestReadAgentWiringReadsWhatWasWritten: before wiring no host is wired;
// after wiring every host reads wired with the files that carry it; an entry
// a person wrote for this recipe reads wired too, and one for another recipe
// does not.
func TestReadAgentWiringReadsWhatWasWritten(t *testing.T) {
	root := t.TempDir()
	for h, st := range host.ReadAgentWiring(root, "kapi.yaml", testSkills()) {
		assert.False(t, st.Wired, "%s before wiring", h)
		assert.Empty(t, st.Files, "%s before wiring", h)
	}

	_, err := host.WriteAgentWiring(host.AgentWiringOptions{Root: root, Hosts: host.AgentHosts(), Recipe: "kapi.yaml", Skills: testSkills()})
	require.NoError(t, err)
	got := host.ReadAgentWiring(root, "kapi.yaml", testSkills())
	assert.Equal(t, host.AgentWiringStatus{Wired: true, Files: []string{".mcp.json", ".claude/skills/kapi", ".claude/skills/other"}}, got[host.AgentHostClaudeCode])
	assert.Equal(t, host.AgentWiringStatus{Wired: true, Files: []string{".cursor/mcp.json"}}, got[host.AgentHostCursor])
	assert.Equal(t, host.AgentWiringStatus{Wired: true, Files: []string{".vscode/mcp.json"}}, got[host.AgentHostVSCode])
	assert.Equal(t, host.AgentWiringStatus{Wired: true, Files: []string{".codex/config.toml"}}, got[host.AgentHostCodex])
	assert.Equal(t, host.AgentWiringStatus{Files: []string{".agents/skills/kapi", ".agents/skills/other"}}, got[host.AgentHostAgents],
		"the cross-client skills directory carries no MCP entry")

	other := host.ReadAgentWiring(root, "other.yaml", nil)
	assert.False(t, other[host.AgentHostCursor].Wired, "the entry runs kapi mcp for another recipe")

	mine := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(mine, ".mcp.json"),
		[]byte(`{"mcpServers": {"kapi": {"command": "/opt/kapi/bin/kapi", "args": ["mcp", "--project", "`+filepath.Join(mine, "kapi.yaml")+`"], "env": {"A": "b"}}}}`), 0o600))
	assert.True(t, host.ReadAgentWiring(mine, "kapi.yaml", nil)[host.AgentHostClaudeCode].Wired,
		"a person's own entry for this recipe serves it")
}

func TestServesRecipe(t *testing.T) {
	tests := []struct {
		args []string
		want bool
	}{
		{[]string{"mcp", "--project", "kapi.yaml"}, true},
		{[]string{"mcp", "--project", "kapi.yaml", "--tools", "writing"}, true},
		{[]string{"mcp", "-p", "/work/site/kapi.yaml"}, true},
		{[]string{"mcp", "--project", "/elsewhere/kapi.yaml"}, false},
		{[]string{"serve", "--project", "kapi.yaml"}, false},
		{[]string{"mcp"}, false},
		{nil, false},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, host.ServesRecipe(tt.args, "kapi.yaml", "/work/site/kapi.yaml"), "%v", tt.args)
	}
}
