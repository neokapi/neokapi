package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// The pulled arm's whole claim is that the agent can fetch the same guide the
// pushed arm is handed. If it fetches something else, or nothing, the page shows
// a comparison between two governances while saying it compares two deliveries.

// TestResolvedProfileSurvivesYAML.
//
// The workspace binds THIS point's profile, resolved, so `kapi voice show` with
// no flags prints what the pushed arm gets. That only holds if the resolved
// profile survives being written out and read back — a field without a yaml tag
// would be dropped on the way to disk, and the arm would quietly fetch a
// weaker guide than the one it is being compared against.
func TestResolvedProfileSurvivesYAML(t *testing.T) {
	base, err := loadProfile()
	require.NoError(t, err)

	for _, p := range points {
		t.Run(p.Audience, func(t *testing.T) {
			resolved := coreprofile.ResolveProfile(base, "", "", p.Persona)
			require.NotNil(t, resolved)
			want := coreprofile.RenderVoiceGuide(resolved)
			require.NotEmpty(t, want)

			body, err := yaml.Marshal(resolved)
			require.NoError(t, err)
			var back coreprofile.VoiceProfile
			require.NoError(t, yaml.Unmarshal(body, &back))

			assert.Equal(t, want, coreprofile.RenderVoiceGuide(&back),
				"the guide the pulled arm would fetch differs from the one the pushed arm is given")
		})
	}
}

// TestPulledWorkspaceServesTheGuide is the measurement rather than the schema:
// it builds the workspace and runs the command the skill tells an assistant to
// run. Skipped without the archive or the binary, because both are built by
// targets a plain `go test` does not run.
func TestPulledWorkspaceServesTheGuide(t *testing.T) {
	root := testRepoRoot(t)
	if _, err := pristineTar(root); err != nil {
		t.Skip("no subject archive: ./scripts/fetch-lab-repo.sh")
	}
	kapiBin, err := findKapi(root)
	if err != nil {
		t.Skip("no kapi binary: make build")
	}

	base, err := loadProfile()
	require.NoError(t, err)
	p := points[0]
	guide, err := guideFor(base, p)
	require.NoError(t, err)

	require.NoError(t, checkPull(context.Background(), root, kapiBin,
		coreprofile.ResolveProfile(base, "", "", p.Persona), guide))
}

// TestRulesFilesArmCarriesKapisSection: the rules-files arm's CLAUDE.md
// loads the rules file kapi writes, which names the voice the store holds, so
// the follow-up experiment measures the files a user of `kapi init` has.
// Skipped without the archive or the binary.
func TestRulesFilesArmCarriesKapisSection(t *testing.T) {
	root := testRepoRoot(t)
	if _, err := pristineTar(root); err != nil {
		t.Skip("no subject archive: ./scripts/fetch-lab-repo.sh")
	}
	kapiBin, err := findKapi(root)
	if err != nil {
		t.Skip("no kapi binary: make build")
	}
	base, err := loadProfile()
	require.NoError(t, err)
	profile := coreprofile.ResolveProfile(base, "", "", points[0].Persona)

	home := t.TempDir()
	tree, err := prepareWorkspace(t.Context(), root, home, armSetup{pull: true, profile: profile, rulesFiles: true})
	require.NoError(t, err)
	require.NoError(t, importPulledContext(t.Context(), kapiBin, home, tree))
	require.NoError(t, writeLabRulesFiles(t.Context(), kapiBin, home, tree))

	claude, err := os.ReadFile(filepath.Join(tree, "CLAUDE.md"))
	require.NoError(t, err)
	assert.Contains(t, string(claude), "@.kapi/rules.md", "CLAUDE.md loads the rules file")
	body, err := os.ReadFile(filepath.Join(tree, ".kapi", "rules.md"))
	require.NoError(t, err)
	assert.Contains(t, string(body), profile.Name, "the rules file names the voice in force")
	assert.Contains(t, string(body), "kapi check", "the rules file ends on the check")
}

// TestPulledWorkspaceCarriesTheSkillAndNothingElseDoes.
//
// The arms differ in the workspace, so what each workspace holds IS the
// independent variable. A skill or a recipe leaking into the bare tree would
// make the comparison meaningless while every number still looked fine.
func TestPulledWorkspaceCarriesTheSkillAndNothingElseDoes(t *testing.T) {
	root := testRepoRoot(t)
	if _, err := pristineTar(root); err != nil {
		t.Skip("no subject archive: ./scripts/fetch-lab-repo.sh")
	}
	base, err := loadProfile()
	require.NoError(t, err)
	profile := coreprofile.ResolveProfile(base, "", "", points[0].Persona)

	for _, tc := range []struct {
		name string
		arm  armSetup
		want bool
	}{
		{"bare", armSetup{}, false},
		{"pulled", armSetup{pull: true, profile: profile}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			tree, err := prepareWorkspace(t.Context(), root, home, tc.arm)
			require.NoError(t, err)

			// The source tree itself, in both.
			assert.FileExists(t, filepath.Join(tree, "README.md"))

			for _, path := range []string{
				filepath.Join(tree, "kapi.yaml"),
				filepath.Join(tree, ".kapi", "voice.yaml"),
				filepath.Join(tree, ".claude", "skills", "kapi", "SKILL.md"),
			} {
				_, err := os.Stat(path)
				if tc.want {
					assert.NoError(t, err, "the pulled arm needs %s", filepath.Base(path))
				} else {
					assert.ErrorIs(t, err, os.ErrNotExist,
						"%s must not be in a tree the arm was not given it in", filepath.Base(path))
				}
			}
		})
	}
}

// TestEachRunGetsItsOwnTree. The arms shared one directory once, and an agent
// with a shell left 402MB of build output in it that every later run read.
func TestEachRunGetsItsOwnTree(t *testing.T) {
	root := testRepoRoot(t)
	if _, err := pristineTar(root); err != nil {
		t.Skip("no subject archive: ./scripts/fetch-lab-repo.sh")
	}
	first, err := prepareWorkspace(t.Context(), root, t.TempDir(), armSetup{})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(first, "LEFTOVER"), []byte("x"), 0o644))

	second, err := prepareWorkspace(t.Context(), root, t.TempDir(), armSetup{})
	require.NoError(t, err)
	assert.NotEqual(t, first, second)
	assert.NoFileExists(t, filepath.Join(second, "LEFTOVER"),
		"what one run writes must not be in the tree the next one reads")
}

func TestKapiCalls(t *testing.T) {
	for _, tc := range []struct {
		name    string
		command string
		want    []string
	}{
		{"one voice command", "kapi voice show", []string{"kapi voice show"}},
		{"after a cd", "cd crates && kapi context README.md", []string{"kapi context README.md"}},
		{"piped", "kapi voice show | head -40", []string{"kapi voice show"}},
		{"two of them", "kapi voice profiles; kapi voice show", []string{"kapi voice profiles", "kapi voice show"}},
		{"an absolute path to it", "/usr/local/bin/kapi voice show", []string{"/usr/local/bin/kapi voice show"}},
		// `&` both separates segments and sits inside `2>&1`, so the split leaves
		// a redirect fragment behind. The command is shown to a reader, and
		// `kapi voice show 2>` is not a command anyone ran.
		{"redirecting stderr", "kapi voice show 2>&1", []string{"kapi voice show"}},
		{"redirecting and piping", "kapi context README.md 2>&1 | head", []string{"kapi context README.md"}},
		// The word appearing in a command is not the command being run, and an
		// arm credited with asking because it grepped for the word would be the
		// measurement reporting its own bug.
		{"grepping for the word", "rg kapi .claude", nil},
		{"reading the skill instead", "cat .claude/skills/kapi/SKILL.md", nil},
		{"nothing", "ls crates", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, kapiCalls(tc.command))
		})
	}
}

func TestWithKapiOnPath(t *testing.T) {
	env := withKapiOnPath([]string{"HOME=/h", "PATH=/usr/bin"}, "/repo/bin/kapi")
	assert.Contains(t, env, "PATH=/repo/bin:/usr/bin")
	assert.Len(t, env, 2, "the PATH is replaced, not appended: a child reads the first one")

	assert.Equal(t, []string{"PATH=/usr/bin"}, withKapiOnPath([]string{"PATH=/usr/bin"}, ""),
		"an arm with no binary is left alone")
}

// TestPullEnvNamesTheProjectInsteadOfDisablingDiscovery.
//
// The isolation contract says an in-repo agent must not bind to the dogfood
// recipe, and KAPI_NO_PROJECT is how every other harness here meets it. This arm
// cannot use it — discovery is the thing being measured — so it meets the same
// contract by naming the project, which is consulted before the upward walk.
func TestPullEnvNamesTheProjectInsteadOfDisablingDiscovery(t *testing.T) {
	// Not a path under /home or /Users, even a made-up one: check-abs-paths.sh
	// sweeps every tracked file for that shape and cannot tell a fixture from a
	// developer's real directory.
	env := pullEnv("/scratch/run", "/scratch/run/workspace/ripgrep")

	assert.Contains(t, env, "KAPI_PROJECT=/scratch/run/workspace/ripgrep/kapi.yaml")
	for _, kv := range env {
		assert.False(t, strings.HasPrefix(kv, "KAPI_NO_PROJECT="),
			"KAPI_NO_PROJECT would opt out of the discovery this arm exists to measure")
	}
	// Everything else the contract asks for is still there.
	for _, name := range []string{"KAPI_CONFIG_DIR", "KAPI_SERVER_CONFIG_DIR", "XDG_DATA_HOME", "XDG_CACHE_HOME", "KAPI_DATA_DIR", "KAPI_PLUGINS_DIR_ONLY"} {
		assert.True(t, hasEnv(env, name), "%s is still part of the contract", name)
	}
}

func hasEnv(env []string, name string) bool {
	for _, kv := range env {
		if strings.HasPrefix(kv, name+"=") {
			return true
		}
	}
	return false
}

func testRepoRoot(t *testing.T) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "git", "rev-parse", "--show-toplevel").Output()
	require.NoError(t, err)
	return strings.TrimSpace(string(out))
}
