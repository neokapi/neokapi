package host

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
)

// newConvergedPlacedProject converges a strings file that ships on desktop,
// with a selector placing its tab labels on mobile and its shared strings on
// both. The two profiles bind different voices, so a tab is drafted under
// another context than the body, and a shared string under the file's voice.
func newConvergedPlacedProject(t *testing.T) (*App, string, string) {
	t.Helper()
	devenvtest.DataRoot(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("KAPI_PLUGINS_DIR_ONLY", "1")
	t.Setenv("KAPI_PLUGINS_DIR", t.TempDir())
	t.Setenv("KAPI_NO_PROJECT", "1")

	write := func(name, body string) {
		t.Helper()
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	}
	write(project.RecipeFileName, `version: v1
name: PlacedConverge
defaults:
  source_language: en
  target_languages: [fr]
  flow: converge
profiles:
  desktop:
    channels: [app]
  mobile:
    channels: [app]
collections:
  - name: ui
    channel: desktop/app
    content:
      - path: src/en.json
        target: "src/{lang}.json"
        blocks:
          - keys: ["tabs.*"]
            channels: [mobile/app]
            constraints: {max_chars: 12}
          - keys: ["shared.*"]
            channels: [mobile/app, desktop/app]
flows:
  converge:
    steps:
      - tool: translate
        config: {provider: demo}
`)
	write(".kapi/profiles/desktop/voice.yaml", "id: desktop\nname: Desktop\nversion: 1\ntone:\n  formality: formal\n")
	write(".kapi/profiles/mobile/voice.yaml", "id: mobile\nname: Mobile\nversion: 1\ntone:\n  formality: casual\n")
	write("src/en.json", `{"tabs":{"home":"Home"},"shared":{"ok":"Done"},"body":"Open the settings to change your plan"}`)
	require.NoError(t, os.MkdirAll(filepath.Join(root, project.StateDirName), 0o755))
	readProjectContext(t, root)
	t.Chdir(root)

	recipe := filepath.Join(root, project.RecipeFileName)
	a := &App{}
	a.InitRegistries()
	a.SourceLang = "en"
	cmd := NewEnvCommand(context.Background(), "up")
	a.AddFlowRunFlags(cmd)
	AddProjectFlag(cmd)
	require.NoError(t, cmd.Flags().Set("project", recipe))
	runConverge(t, a, cmd, recipe)
	return a, recipe, root
}

// A convergence drafts a placed block under its point's context and records
// that context, and the staleness gate recomputes each block where it sits:
// the run's own drafts are fresh, and the tab's context differs from the
// body's.
func TestConvergeDraftsAPlacedBlockUnderItsPoint(t *testing.T) {
	_, recipe, root := newConvergedPlacedProject(t)
	a, cmd, proj, units := freshStalenessCheck(t, recipe, root)

	fps, err := newContextFingerprints(a, cmd, proj, root)
	require.NoError(t, err)
	defer fps.close()
	point := a.unitGovernancePoint(root, units[0])

	ctx := context.Background()
	blocks, err := a.readBlocks(ctx, units[0].SourcePath, "en")
	require.NoError(t, err)
	want := map[string]string{}
	for _, b := range blocks {
		g, err := fps.forBlock(t.Context(), point, units[0].Locale, b)
		require.NoError(t, err)
		want[blockKey(b)] = g.fingerprint
	}
	require.Len(t, want, 3)
	assert.NotEqual(t, want["tabs.home"], want["body"], "the tab sits at another point than the body")

	db, err := a.ProjectDB(ctx, root)
	require.NoError(t, err)
	rows, err := db.History().Document(ctx, a.documentIndexOrEmpty(ctx, root).Key("src/en.json"))
	require.NoError(t, err)
	require.Len(t, rows, 3, "the run records each translation it produced")
	for _, r := range rows {
		assert.Equal(t, want[r.Block], r.Producer.ContextFingerprint,
			"block %s is stamped with the context of the point it sits at", r.Block)
		assert.Equal(t, model.OriginAI, r.Producer.Kind)
	}
	profiles := map[string]string{}
	for _, r := range rows {
		profiles[r.Block] = r.Producer.Profile
	}
	assert.Equal(t, map[string]string{"tabs.home": "mobile", "shared.ok": "desktop", "body": "desktop"}, profiles,
		"each block is drafted under the voice of the point it sits at, and a block at both under the file's")

	gate, judged, err := a.verifyStaleness(cmd, proj, root, units, nil)
	require.NoError(t, err)
	require.True(t, judged)
	assert.True(t, gate.Pass, "the run's own drafts are fresh: %+v", gate.Findings)
	assert.Empty(t, gate.Findings)
}

// Changing the voice of the point a block is placed at makes that block's
// draft stale and leaves the rest of the file's drafts fresh.
func TestStalenessGate_APlacedBlockFallsStaleWithItsPointsVoice(t *testing.T) {
	_, recipe, root := newConvergedPlacedProject(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, ".kapi/profiles/mobile/voice.yaml"),
		[]byte("id: mobile\nname: Mobile\nversion: 2\ntone:\n  formality: formal\n"), 0o644))
	readProjectContext(t, root)

	a, cmd, proj, units := freshStalenessCheck(t, recipe, root)
	gate, judged, err := a.verifyStaleness(cmd, proj, root, units, nil)
	require.NoError(t, err)
	require.True(t, judged)
	assert.False(t, gate.Pass)
	require.Len(t, gate.Findings, 1)
	assert.True(t, gate.Findings[0].Fails)
	assert.Contains(t, gate.Findings[0].Message, "1 of 3 targets", "only the tab, placed on mobile alone, falls stale")
}
