package host

import (
	"context"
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

// stalenessRecipeWith is the staleness fixture's recipe with constraints added
// under defaults.
func stalenessRecipeWith(constraints string) string {
	return `version: v1
name: staleness
defaults:
  source_language: en
  target_languages: [fr]
` + constraints + `
collections:
  - path: "locales/en/*.json"
    target: "locales/{lang}/*.json"
`
}

// TestConstraintsMoveTheGoverningContext: the constraint in force at a point
// is part of the governing context, so declaring one, or changing the target
// language's allowance, moves the fingerprint a producer stamps, and an
// approval made under the old limit is re-made as a new decision.
func TestConstraintsMoveTheGoverningContext(t *testing.T) {
	root := writeStalenessProjectWith(t, "")
	recipe := filepath.Join(root, "kapi.yaml")
	a := &App{}
	a.InitRegistries()
	ctx := context.Background()
	ref := ReviewUnitRef{File: "locales/fr/app.json", Key: "greeting", Locale: "fr"}

	write := func(constraints string) {
		require.NoError(t, os.WriteFile(recipe, []byte(stalenessRecipeWith(constraints)), 0o644))
	}

	write("  constraints:\n    max_chars: 20\n    allowance: {fr: 10%}")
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
	write("  constraints:\n    max_chars: 20\n    allowance: {fr: 10%, de: 40%}")
	assert.Equal(t, first, governingNow(t, a, recipe, root))

	// The French allowance moves: the approval was made under another limit.
	write("  constraints:\n    max_chars: 20\n    allowance: {fr: 30%}")
	moved := governingNow(t, a, recipe, root)
	require.NotEqual(t, first, moved)

	changed, err = decideUnit(ctx, a, recipe, ref, "approved", "")
	require.NoError(t, err)
	assert.True(t, changed, "an approval re-made under a changed constraint is a new decision")
	got, ok = st.Get(ctx, key)
	require.True(t, ok)
	assert.Equal(t, moved, got.GoverningFingerprint)
}

// constraintsCheckProject writes a project whose mobile channel binds a
// 20-character limit with a Norwegian allowance, and a source and translation
// that each break it once.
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
        constraints: {max_chars: 20, kind: button, allowance: {nb: 15%}}
collections:
  - name: ui
    channel: app/mobile
    content:
      - path: locales/en/*.json
        target: "locales/{lang}"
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
// point's limit, the translation to the limit with its language's allowance,
// and --max-chars overrides the declared limit.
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
			messages = append(messages, d.Location.Block+": "+d.Message)
		}
	}
	assert.ElementsMatch(t, []string{
		"long: Source has 35 characters, exceeds maximum of 20",
		"save: Translation (nb) has 26 characters, exceeds maximum of 23 (20 + 15% for nb)",
	}, messages)

	// The flag overrides the declared limit; the allowance still applies.
	cmd = newCheckCmd(t, root)
	require.NoError(t, cmd.Flags().Set("target", filepath.Join(root, "locales", "nb", "app.json")))
	require.NoError(t, cmd.Flags().Set("target-lang", "nb"))
	require.NoError(t, cmd.Flags().Set("max-chars", "40"))
	report, err = a.ComputeCheck(cmd, []string{filepath.Join(root, "locales", "en", "app.json")})
	require.NoError(t, err)
	for _, d := range report.Findings {
		assert.False(t, strings.HasPrefix(d.Rule, check.FamilyLength+"."), "every text fits 40 characters: %s", d.Message)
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
	assert.Equal(t, 20, answer.Limits.Declared.MaxChars)
	require.NotNil(t, answer.Limits.Limit)
	assert.Equal(t, 23, answer.Limits.Limit.MaxChars)
	assert.Equal(t, []string{"profiles.app.channels[0].constraints"}, answer.Limits.From)
	var text strings.Builder
	require.NoError(t, answer.FormatText(&text))
	assert.Contains(t, text.String(), "Limits: At most 23 characters (20 + 15% for nb); element: button.")

	_, err = app.WriteRulesFiles(t.Context(), recipeOf(root))
	require.NoError(t, err)
	files := rulesFilesIn(t, root)
	assert.Contains(t, files[agentrules.RootFile]+strings.Join(mapValues(files), ""),
		"Limits: At most 20 characters; element: button; a translation may run longer: nb 15%.")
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
