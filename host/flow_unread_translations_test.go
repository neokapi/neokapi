package host

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An extractor reads the original only. A step that sends translations is refused
// in a flow that withholds the names it finds, before anything is sent.
func TestFlowRun_AStepThatSendsTranslationsIsRefusedUnderAnEntitiesPolicy(t *testing.T) {
	const (
		review   = "      - tool: review\n        config:\n          provider: demo\n"
		aiCheck  = "      - tool: qa\n        config:\n          mode: ai\n          provider: demo\n"
		command  = "      - tool: external-command\n        config:\n          command: cat\n"
		onSource = command + "          apply_source: true\n          apply_target: false\n"
	)
	for what, tc := range map[string]struct {
		detectors string // the policy's
		redact    string // the settings of the redact step
		presets   string // further defaults of the project
		before    string // a step ahead of the translation
		step      string
		refused   string // what the refusal says to do, and "" for a flow that runs
	}{
		"a review": {detectors: "[entities]", step: review,
			refused: "To run it, set defaults.redaction.detectors to [rules], or leave review out of the flow"},
		"a review, with rules alone": {detectors: "[rules]", step: review},
		"a review, the step names entities": {detectors: "[rules]", redact: "detectors: [entities]", step: review,
			refused: "let the redact step detect by rules alone (detectors: [rules], and no entity_types), or leave review out"},
		"a check by a model":                                {detectors: "[entities]", step: aiCheck, refused: "or leave qa out of the flow"},
		"a check by a model, with rules":                    {detectors: "[rules]", step: aiCheck},
		"a check by rules":                                  {detectors: "[entities]", step: "      - tool: qa\n"},
		"a check by a model, from a preset":                 {detectors: "[entities]", presets: "  tools:\n    qa:\n      mode: ai\n      provider: demo\n", step: "      - tool: qa\n", refused: "or leave qa out of the flow"},
		"a check by a model, from the preset of a language": {detectors: "[entities]", presets: "  locales:\n    fr:\n      tools:\n        qa:\n          mode: ai\n          provider: demo\n", step: "      - tool: qa\n", refused: "or leave qa out of the flow"},
		"a command":                           {detectors: "[entities]", before: command, refused: "or set apply_target to false on that step"},
		"a command that reads the originals":  {detectors: "[entities]", before: onSource},
		"a command, with rules alone":         {detectors: "[rules]", before: command},
		"a translation of the original alone": {detectors: "[entities]"},
	} {
		t.Run(what, func(t *testing.T) {
			isolateKapiEnv(t)
			onlyDemoProvider(t)
			t.Setenv("KAPI_TRUST_EXEC", "1")
			if tc.redact != "" {
				tc.redact = "        config:\n          " + tc.redact + "\n"
			}
			recipe := redactProject(t, "  redaction:\n    enabled: true\n    rules: redact.yaml\n    detectors: "+tc.detectors+"\n"+tc.presets+
				"flows:\n  secure:\n    steps:\n      - tool: entity-extract\n        config:\n          provider: demo\n      - tool: redact\n"+tc.redact+tc.before+
				"      - tool: translate\n        config:\n          provider: demo\n"+tc.step+"      - tool: unredact\n")
			saw := providerSaw(t)
			_, _, err := runRecipeFlow(t, recipe, "secure", "target-lang", "fr")
			if tc.refused == "" {
				require.NoError(t, err)
				assert.NotEmpty(t, saw())
				return
			}
			require.ErrorContains(t, err, "nothing looks for names in the translations")
			require.ErrorContains(t, err, tc.refused)
			assert.Empty(t, saw(), "the provider read nothing")
			_, err = os.Stat(filepath.Join(filepath.Dir(recipe), "out"))
			assert.ErrorIs(t, err, os.ErrNotExist, "no file is written")
		})
	}
}

// The preset of a language can give a step an engine, so a flow that sends texts
// through it needs a redact step as well.
func TestFlowRun_ThePresetOfALanguageIsHeldToTheRedactionPolicy(t *testing.T) {
	isolateKapiEnv(t)
	onlyDemoProvider(t)
	t.Setenv("OPENAI_API_KEY", "test")
	recipe := redactProject(t, redactionYAML+"  locales:\n    fr:\n      tools:\n        qa:\n          mode: ai\n          provider: openai\n"+
		"flows:\n  check:\n    steps:\n      - tool: pseudo-translate\n      - tool: qa\n")
	saw := providerSaw(t)
	_, _, err := runRecipeFlow(t, recipe, "check", "target-lang", "fr")
	require.ErrorContains(t, err, `"qa" sends source to a remote sink and the flow has no redact step`)
	assert.Empty(t, saw(), "the provider read nothing")
}
