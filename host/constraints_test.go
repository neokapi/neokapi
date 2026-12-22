package host

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/agentrules"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/surface"
)

// stalenessSurfaceRecipe is the staleness fixture's recipe with its catalog
// on a channel that renders on a phone surface. The catalog folder's context
// file makes it button text (writeButtonContext).
const stalenessSurfaceRecipe = `version: v1
name: staleness
defaults:
  source_language: en
  target_languages: [fr]
profiles:
  app:
    channels:
      - id: mobile
        surface: phone
collections:
  - name: ui
    channel: app/mobile
    content:
      - path: "locales/en/*.json"
        target: "locales/{lang}/*.json"
`

// writeButtonContext states, beside the staleness fixture's source catalog,
// that its text fills a button.
func writeButtonContext(t *testing.T, root string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(root, "locales", "en", project.ContextFileName), []byte("kind: button\n"), 0o644))
}

// putSurface stores a phone surface profile with button guidance of chars in
// the project's context store, as `kapi context surface import` does.
func putSurface(t *testing.T, a *App, root string, chars int) {
	t.Helper()
	w, err := a.Projector(t.Context(), root)
	require.NoError(t, err)
	require.NoError(t, w.Surfaces().Put(t.Context(), &surface.Profile{ID: "phone", FormFactor: "phone", Modality: surface.ModalityScreen,
		Slots: map[string]surface.Slot{"button": {MaxChars: chars, MaxLines: 1}}}))
}

// setAllowance sets a language's allowance in the project's context store.
func setAllowance(t *testing.T, a *App, root, lang string, percent float64) {
	t.Helper()
	w, err := a.Projector(t.Context(), root)
	require.NoError(t, err)
	require.NoError(t, w.Surfaces().SetAllowance(t.Context(), lang, percent))
}

// TestConstraintsMoveTheGoverningContext: the surface and allowance in force
// at a point are part of the governing context, so changing the surface's
// guidance, or the target language's allowance, moves the fingerprint a
// producer stamps, and an approval made under the old guidance is re-made as
// a new decision.
func TestConstraintsMoveTheGoverningContext(t *testing.T) {
	root := writeStalenessProjectWith(t, "")
	recipe := filepath.Join(root, "kapi.yaml")
	a := &App{}
	a.InitRegistries()
	ctx := context.Background()
	ref := ReviewUnitRef{File: "locales/fr/app.json", Key: "greeting", Locale: "fr"}

	require.NoError(t, os.WriteFile(recipe, []byte(stalenessSurfaceRecipe), 0o644))
	writeButtonContext(t, root)
	putSurface(t, a, root, 20)
	setAllowance(t, a, root, "fr", 10)
	first := governingNow(t, a, recipe, root)

	changed, err := decideUnit(ctx, a, recipe, ref, "approved", "")
	require.NoError(t, err)
	require.True(t, changed)

	st, err := a.OpenProjectState(ctx, root)
	require.NoError(t, err)
	scope := a.DocumentScope(ctx, root, filepath.Join(root, "locales", "en", "app.json"))
	key := state.Key{Scope: scope, Unit: "greeting", Variant: model.Variant("fr")}
	got, ok := st.Get(ctx, key)
	require.True(t, ok)
	assert.Equal(t, first, got.GoverningFingerprint)

	// Another language's allowance leaves the French limit, and the
	// fingerprint, where they were.
	setAllowance(t, a, root, "de", 40)
	assert.Equal(t, first, governingNow(t, a, recipe, root))

	// The surface's guidance moves: the approval was made under another one.
	putSurface(t, a, root, 9)
	require.NotEqual(t, first, governingNow(t, a, recipe, root))
	putSurface(t, a, root, 20)
	require.Equal(t, first, governingNow(t, a, recipe, root))

	// The French allowance moves: the approval was made under another limit.
	setAllowance(t, a, root, "fr", 30)
	moved := governingNow(t, a, recipe, root)
	require.NotEqual(t, first, moved)

	changed, err = decideUnit(ctx, a, recipe, ref, "approved", "")
	require.NoError(t, err)
	assert.True(t, changed, "an approval re-made under a changed constraint is a new decision")
	got, ok = st.Get(ctx, key)
	require.True(t, ok)
	assert.Equal(t, moved, got.GoverningFingerprint)
}

// constraintsCheckProject writes a project whose mobile channel renders on a
// phone surface with 20-character button guidance, whose button catalog has a
// hard 30-character limit, with a Norwegian allowance. The long source breaks
// the hard limit and the Norwegian "save" runs past the guidance.
func constraintsCheckProject(t *testing.T) string {
	t.Helper()
	t.Setenv("KAPI_NO_PROJECT", "")
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	for rel, body := range map[string]string{
		"kapi.yaml": `version: v1
id: prj_constraintscheckaaaaaaa
name: constraints
defaults:
  source_language: en
  target_languages: [nb]
profiles:
  app:
    channels:
      - id: mobile
        surface: phone
collections:
  - name: ui
    channel: app/mobile
    content:
      - path: locales/en/*.json
        target: "locales/{lang}"
`,
		"locales/en/.kapictx.yaml": "kind: button\nmax_chars: 30\n",
		"locales/en/app.json":      "{\n  \"save\": \"Save changes\",\n  \"long\": \"Save all of your changes now please\"\n}\n",
		"locales/nb/app.json":      "{\n  \"save\": \"Lagre alle endringene dine\",\n  \"long\": \"Lagre\"\n}\n",
	} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
	}
	return root
}

// TestCheckHoldsSourceAndTargetToTheConstraint: the source is held to the
// slot's hard limit, which fails, and the translation to the surface's
// guidance with its language's allowance, which reports. --max-chars
// overrides the hard limit.
func TestCheckHoldsSourceAndTargetToTheConstraint(t *testing.T) {
	root := constraintsCheckProject(t)
	t.Chdir(root)
	a := &App{}
	a.InitRegistries()
	putSurface(t, a, root, 20)
	setAllowance(t, a, root, "nb", 15)

	cmd := newCheckCmd(t, root)
	require.NoError(t, cmd.Flags().Set("target", filepath.Join(root, "locales", "nb", "app.json")))
	require.NoError(t, cmd.Flags().Set("target-lang", "nb"))
	report, err := a.ComputeCheck(cmd, []string{filepath.Join(root, "locales", "en", "app.json")})
	require.NoError(t, err)

	var messages []string
	for _, d := range report.Findings {
		if strings.HasPrefix(d.Rule, check.FamilyLength+".") {
			messages = append(messages, fmt.Sprintf("%s: %s (fails=%t)", d.Location.Block, d.Message, d.Fails))
		}
	}
	assert.ElementsMatch(t, []string{
		"long: Source has 35 characters, exceeds maximum of 30 (fails=true)",
		"save: Translation (nb) has 26 characters, over the phone button guidance of 23 (20 + 15% for nb) (fails=false)",
	}, messages)

	// The flag overrides the declared limit; the allowance still applies.
	cmd = newCheckCmd(t, root)
	require.NoError(t, cmd.Flags().Set("target", filepath.Join(root, "locales", "nb", "app.json")))
	require.NoError(t, cmd.Flags().Set("target-lang", "nb"))
	require.NoError(t, cmd.Flags().Set("max-chars", "40"))
	report, err = a.ComputeCheck(cmd, []string{filepath.Join(root, "locales", "en", "app.json")})
	require.NoError(t, err)
	for _, d := range report.Findings {
		if strings.HasPrefix(d.Rule, check.FamilyLength+".") {
			assert.False(t, d.Fails, "every text fits 40 characters, and the guidance only reports: %s", d.Message)
		}
	}
}

// TestContextAnswerAndRulesFilesStateTheLimits: the by-location answer and
// the rules files say what the recipe binds at a point.
func TestContextAnswerAndRulesFilesStateTheLimits(t *testing.T) {
	root := constraintsCheckProject(t)
	app, _ := contextOpsApp(t)
	putSurface(t, app, root, 20)
	setAllowance(t, app, root, "nb", 15)

	cmd := newCheckCmd(t, root)
	req := ContextPointRequest{Path: filepath.Join(root, "locales", "en", "app.json"), Locale: "nb"}
	src, release := app.ContextSourcesAt(cmd, req)
	defer release()
	answer, err := ResolveContextAt(t.Context(), src, req)
	require.NoError(t, err)
	require.NotNil(t, answer.Limits)
	assert.Equal(t, 30, answer.Limits.Declared.MaxChars)
	require.NotNil(t, answer.Limits.Limit)
	assert.Equal(t, 34, answer.Limits.Limit.MaxChars)
	assert.Equal(t, []string{project.AllowanceField, "profiles.app.channels[0].surface", "locales/en/.kapictx.yaml"}, answer.Limits.From)
	var text strings.Builder
	require.NoError(t, answer.FormatText(&text))
	assert.Contains(t, text.String(), "Limits: At most 34 characters (30 + 15% for nb); element: button, surface: phone, modality: screen; "+
		"guidance for a button on this surface: about 23 characters (20 + 15% for nb), 1 line.")

	_, err = app.WriteRulesFiles(t.Context(), recipeOf(root))
	require.NoError(t, err)
	files := rulesFilesIn(t, root)
	assert.Contains(t, files[agentrules.RootFile]+strings.Join(mapValues(files), ""),
		"Limits: At most 30 characters; element: button, surface: phone, modality: screen; "+
			"guidance for a button on this surface: about 20 characters, 1 line; a translation may run longer: nb 15%.")
}

// newCheckCmd is a check command bound to the project at root, with the flags
// these tests set.
func newCheckCmd(t *testing.T, root string) *EnvCommand {
	t.Helper()
	cmd := NewEnvCommand(t.Context(), "check")
	AddProjectFlag(cmd)
	require.NoError(t, cmd.Flags().Set(projectFlagName, recipeOf(root)))
	cmd.Flags().String("target", "", "")
	cmd.Flags().String("target-lang", "", "")
	cmd.Flags().Int("max-chars", 0, "")
	return cmd
}

func mapValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

// TestCheckMeasuresRenderedFit: when the surface states a measure, the
// button's one-line guidance is held to the lines a text wraps to at that
// width and font, so a Norwegian label with no line break that runs past the
// width reports.
func TestCheckMeasuresRenderedFit(t *testing.T) {
	root := constraintsCheckProject(t)
	t.Chdir(root)
	a := &App{}
	a.InitRegistries()
	w, err := a.Projector(t.Context(), root)
	require.NoError(t, err)
	require.NoError(t, w.Surfaces().Put(t.Context(), &surface.Profile{ID: "phone", FormFactor: "phone",
		Measure: &surface.Measure{WidthPx: 120, FontFamily: "Inter", FontSize: 16},
		Slots:   map[string]surface.Slot{"button": {MaxLines: 1}}}))

	cmd := newCheckCmd(t, root)
	require.NoError(t, cmd.Flags().Set("target", filepath.Join(root, "locales", "nb", "app.json")))
	require.NoError(t, cmd.Flags().Set("target-lang", "nb"))
	report, err := a.ComputeCheck(cmd, []string{filepath.Join(root, "locales", "en", "app.json")})
	require.NoError(t, err)

	var rendered []string
	for _, d := range report.Findings {
		if strings.Contains(d.Message, "lines at 120px in Inter 16px") {
			rendered = append(rendered, fmt.Sprintf("%s: %s (fails=%t)", d.Location.Block, d.Message, d.Fails))
		}
	}
	assert.ElementsMatch(t, []string{
		"long: Source has 3 lines at 120px in Inter 16px, over the phone button guidance of 1 (fails=false)",
		"save: Translation (nb) has 2 lines at 120px in Inter 16px, over the phone button guidance of 1 (fails=false)",
	}, rendered, "\"Save changes\" and \"Lagre\" fit one line; the longer texts wrap")
}

// TestContextAnswerStatesTheBlockEntries: the by-location answer carries the
// note a context file states and, for the file's own context file, what each
// block entry says about the blocks it matches.
func TestContextAnswerStatesTheBlockEntries(t *testing.T) {
	root := constraintsCheckProject(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, "locales", "en", "app.json"+project.ContextFileSuffix),
		[]byte("note: Settings screen.\nblocks:\n  - keys: [long]\n    max_chars: 12\n  - keys: [save]\n    translate: false\n"), 0o644))
	app, _ := contextOpsApp(t)

	cmd := newCheckCmd(t, root)
	req := ContextPointRequest{Path: filepath.Join(root, "locales", "en", "app.json")}
	src, release := app.ContextSourcesAt(cmd, req)
	defer release()
	answer, err := ResolveContextAt(t.Context(), src, req)
	require.NoError(t, err)
	require.NotNil(t, answer.Limits)
	assert.Equal(t, "Settings screen.", answer.Limits.Declared.Note)
	require.Len(t, answer.Limits.Blocks, 2)
	assert.Equal(t, "long", answer.Limits.Blocks[0].Match)
	assert.Equal(t, 12, answer.Limits.Blocks[0].Slot.MaxChars)
	assert.Equal(t, "locales/en/app.json.kapictx.yaml: blocks[1]", answer.Limits.Blocks[1].From)

	var text strings.Builder
	require.NoError(t, answer.FormatText(&text))
	assert.Contains(t, text.String(), "note for the translator: Settings screen.")
	assert.Contains(t, text.String(), "- long: at most 12 characters (locales/en/app.json.kapictx.yaml: blocks[0])")
	assert.Contains(t, text.String(), "- save: kept as written, not translated (locales/en/app.json.kapictx.yaml: blocks[1])")
}

// A context file is repository content: what the text answer prints from it
// stays on its line, with no escape sequence reaching the terminal and no
// line break starting a line of its own. The JSON answer keeps the value.
func TestContextAnswerPrintsContextFileTextPlain(t *testing.T) {
	root := constraintsCheckProject(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, "locales", "en", "app.json"+project.ContextFileSuffix),
		[]byte("note: \"Settings\\e[31m screen\\nLimits: forged\"\nblocks:\n  - keys: [\"save\\e[2J\"]\n    translate: false\n"), 0o644))
	app, _ := contextOpsApp(t)

	cmd := newCheckCmd(t, root)
	req := ContextPointRequest{Path: filepath.Join(root, "locales", "en", "app.json")}
	src, release := app.ContextSourcesAt(cmd, req)
	defer release()
	answer, err := ResolveContextAt(t.Context(), src, req)
	require.NoError(t, err)
	require.NotNil(t, answer.Limits)
	assert.Equal(t, "Settings\x1b[31m screen\nLimits: forged", answer.Limits.Declared.Note)

	var text strings.Builder
	require.NoError(t, answer.FormatText(&text))
	out := text.String()
	assert.NotContains(t, out, "\x1b")
	assert.Contains(t, out, "note for the translator: Settings [31m screen Limits: forged")
	assert.Contains(t, out, "- save [2J: kept as written, not translated")
	for line := range strings.SplitSeq(out, "\n") {
		assert.False(t, strings.HasPrefix(line, "Limits: forged"), line)
	}
}
