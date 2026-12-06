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
	"github.com/neokapi/neokapi/core/state"
)

// stalenessRecipeWith is the staleness fixture's recipe with a phone surface
// profile whose button guidance is buttonChars, bound under defaults, and the
// given allowance.
func stalenessRecipeWith(buttonChars, allowance string) string {
	return `version: v1
name: staleness
surfaces:
  phone:
    slots:
      button: {max_chars: ` + buttonChars + `}
defaults:
  source_language: en
  target_languages: [fr]
  surface: phone
  constraints:
    allowance: ` + allowance + `
collections:
  - path: "locales/en/*.json"
    target: "locales/{lang}/*.json"
`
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

	write := func(buttonChars, allowance string) {
		require.NoError(t, os.WriteFile(recipe, []byte(stalenessRecipeWith(buttonChars, allowance)), 0o644))
	}

	write("20", "{fr: 10%}")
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
	write("20", "{fr: 10%, de: 40%}")
	assert.Equal(t, first, governingNow(t, a, recipe, root))

	// The surface's guidance moves: the approval was made under another one.
	write("9", "{fr: 10%}")
	require.NotEqual(t, first, governingNow(t, a, recipe, root))

	// The French allowance moves: the approval was made under another limit.
	write("20", "{fr: 30%}")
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
  constraints:
    allowance: {nb: 15%}
surfaces:
  phone:
    form_factor: phone
    modality: screen
    slots:
      button: {max_chars: 20, max_lines: 1}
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
        constraints: {kind: button, max_chars: 30}
`,
		"locales/en/app.json": "{\n  \"save\": \"Save changes\",\n  \"long\": \"Save all of your changes now please\"\n}\n",
		"locales/nb/app.json": "{\n  \"save\": \"Lagre alle endringene dine\",\n  \"long\": \"Lagre\"\n}\n",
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
	assert.Equal(t, []string{"defaults.constraints", "profiles.app.channels[0].surface", "collections[0].content[0].constraints"}, answer.Limits.From)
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
