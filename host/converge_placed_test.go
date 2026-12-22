package host

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/terms/ktb"
)

// newConvergedPlacedProject converges a strings file that ships on desktop,
// with a selector placing its tab labels on mobile and its shared strings on
// both. The two profiles bind different voices, so a tab is drafted under
// another context than the body, and a shared string under the file's voice.
func newConvergedPlacedProject(t *testing.T) (*App, string, string) {
	t.Helper()
	return newConvergedPlacedProjectWith(t, mobileVoice)
}

// mobileVoice is the fixture's voice for the mobile profile.
const mobileVoice = "id: mobile\nname: Mobile\nversion: 1\ntone:\n  formality: casual\n"

// mobileKeepSpanVoice is the mobile voice with a keep_span rule.
const mobileKeepSpanVoice = `id: mobile
name: Mobile
version: 2
tone:
  formality: casual
constraints:
  - id: foreign
    version: 1
    source: guide.md#foreign
    statement: Foreign words stay as written.
    kind: keep_span
    span: {language: other}
`

// newConvergedPlacedProjectWith is newConvergedPlacedProject with the given
// mobile voice.
func newConvergedPlacedProjectWith(t *testing.T, mobile string) (*App, string, string) {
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
flows:
  converge:
    steps:
      - tool: translate
        config: {provider: demo}
`)
	write("src/en.json"+project.ContextFileSuffix, `blocks:
  - keys: ["tabs.*"]
    channel: mobile/app
    max_chars: 12
  - keys: ["shared.*"]
    channel: mobile/app
  - keys: ["shared.*"]
    channel: desktop/app
`)
	write(".kapi/profiles/desktop/voice.yaml", "id: desktop\nname: Desktop\nversion: 1\ntone:\n  formality: formal\n")
	write(".kapi/profiles/mobile/voice.yaml", mobile)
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

// placedFingerprints is the context the gate recomputes for each block of the
// converged file, by block key.
func placedFingerprints(t *testing.T, recipe, root string) map[string]string {
	t.Helper()
	a, cmd, proj, units := freshStalenessCheck(t, recipe, root)
	fps, err := newContextFingerprints(a, cmd, proj, root)
	require.NoError(t, err)
	defer fps.close()
	point := a.unitGovernancePoint(root, units[0])
	blocks, err := a.readBlocks(t.Context(), units[0].SourcePath, "en")
	require.NoError(t, err)
	out := map[string]string{}
	for _, b := range blocks {
		g, err := fps.forBlock(t.Context(), point, units[0].Locale, b)
		require.NoError(t, err)
		out[blockKey(b)] = g.fingerprint
	}
	return out
}

// staleAfter changes the project's context with change, then runs the gate
// and returns its one finding's message.
func staleAfter(t *testing.T, recipe, root string, change func()) string {
	t.Helper()
	change()
	readProjectContext(t, root)
	a, cmd, proj, units := freshStalenessCheck(t, recipe, root)
	gate, judged, err := a.verifyStaleness(cmd, proj, root, units, nil)
	require.NoError(t, err)
	require.True(t, judged)
	assert.False(t, gate.Pass)
	require.Len(t, gate.Findings, 1)
	return gate.Findings[0].Message
}

// A term rule scoped to the mobile profile holds for the block at both points
// as well as for the tab, since a rule at any of a block's points applies:
// both drafts fall stale, and the body's stays fresh.
func TestStalenessGate_AMobileTermRuleMakesTheBlockAtBothPointsStale(t *testing.T) {
	_, recipe, root := newConvergedPlacedProject(t)
	before := placedFingerprints(t, recipe, root)

	msg := staleAfter(t, recipe, root, func() {
		data, err := ktb.Marshal(ktb.FromConcepts([]termtypes.Concept{{ID: "done",
			Properties: map[string]string{termtypes.PropProfile: "mobile"},
			Terms: []termtypes.Term{
				{Text: "Done", Locale: model.LocaleEnglish, Status: model.TermPreferred},
				{Text: "OK", Locale: model.LocaleFrench, Status: model.TermPreferred},
			}}}))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(root, ".kapi", "terms.json"), data, 0o600))
	})
	assert.Contains(t, msg, "2 of 3 targets", "the tab and the block at both points fall stale")

	after := placedFingerprints(t, recipe, root)
	assert.NotEqual(t, before["shared.ok"], after["shared.ok"], "mobile's terms are in the union")
	assert.NotEqual(t, before["tabs.home"], after["tabs.home"])
	assert.Equal(t, before["body"], after["body"], "the body sits at desktop alone")
	assertUpConverges(t, recipe, root)
}

// A keep_span rule added to the mobile voice masked the block at both points
// differently, so its draft falls stale with the tab's, though the block is
// drafted under the desktop voice.
func TestStalenessGate_AMobileKeepSpanMakesTheBlockAtBothPointsStale(t *testing.T) {
	_, recipe, root := newConvergedPlacedProject(t)
	before := placedFingerprints(t, recipe, root)

	msg := staleAfter(t, recipe, root, func() {
		require.NoError(t, os.WriteFile(filepath.Join(root, ".kapi/profiles/mobile/voice.yaml"), []byte(mobileKeepSpanVoice), 0o644))
	})
	assert.Contains(t, msg, "2 of 3 targets", "the tab and the block at both points fall stale")

	after := placedFingerprints(t, recipe, root)
	assert.NotEqual(t, before["shared.ok"], after["shared.ok"], "mobile's keep spans masked the shared string")
	assert.Equal(t, before["body"], after["body"], "the body sits at desktop alone")
	assertUpConverges(t, recipe, root)
}

// A convergence under a mobile voice that keeps spans stamps the block at both
// points with those spans folded in, as the gate recomputes it: the run's own
// drafts are fresh.
func TestConvergeStampsTheKeepSpansOfEveryPoint(t *testing.T) {
	_, recipe, root := newConvergedPlacedProjectWith(t, mobileKeepSpanVoice)
	a, cmd, proj, units := freshStalenessCheck(t, recipe, root)
	gate, judged, err := a.verifyStaleness(cmd, proj, root, units, nil)
	require.NoError(t, err)
	require.True(t, judged)
	assert.True(t, gate.Pass, "the run's own drafts are fresh: %+v", gate.Findings)

	fps := placedFingerprints(t, recipe, root)
	ctx := t.Context()
	db, err := a.ProjectDB(ctx, root)
	require.NoError(t, err)
	rows, err := db.History().Document(ctx, a.documentIndexOrEmpty(ctx, root).Key("src/en.json"))
	require.NoError(t, err)
	require.Len(t, rows, 3)
	for _, r := range rows {
		assert.Equal(t, fps[r.Block], r.Producer.ContextFingerprint, "block %s", r.Block)
	}
}

// assertUpConverges runs `kapi up` again and checks the gate then passes: the
// run drafted again what the gate held stale.
func assertUpConverges(t *testing.T, recipe, root string) {
	t.Helper()
	reconverge(t, recipe)
	a, cmd, proj, units := freshStalenessCheck(t, recipe, root)
	gate, judged, err := a.verifyStaleness(cmd, proj, root, units, nil)
	require.NoError(t, err)
	require.True(t, judged)
	assert.True(t, gate.Pass, "the next up redrafted under the context in force: %+v", gate.Findings)
}
