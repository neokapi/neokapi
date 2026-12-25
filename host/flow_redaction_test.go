package host

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A flow whose redact step detects entities, with no entity-extract step
// ahead of it, is refused before it reads a file: the step would withhold
// nothing, and the provider would read the name.
func TestFlowRun_AnEntitiesPolicyWithNoEntityStepIsRefused(t *testing.T) {
	isolateKapiEnv(t)
	onlyDemoProvider(t)
	recipe := redactProject(t, "  redaction:\n    enabled: true\n    detectors: [entities]\n"+
		"flows:\n  secure:\n    steps:\n      - tool: redact\n"+
		"      - tool: translate\n        config:\n          provider: demo\n      - tool: unredact\n")
	saw := providerSaw(t)
	_, _, err := runRecipeFlow(t, recipe, "secure", "target-lang", "fr")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `the project's redaction policy (defaults.redaction) detects entities, which needs an entity-extract step that flow "secure" does not have ahead of its redact step`)
	assert.Contains(t, err.Error(), "set defaults.redaction.detectors to [rules]")
	assert.Empty(t, saw(), "the provider read nothing")
}

// Nothing looks for names in an instruction typed for one run, so a flow that
// withholds the names in a text does not send one. An instruction in kapi.yaml is
// a rule of the project.
func TestFlowRun_ATypedInstructionIsNotSentUnderAnEntitiesPolicy(t *testing.T) {
	const flow = "flows:\n  secure:\n    steps:\n      - tool: entity-extract\n        config:\n          provider: demo\n      - tool: redact\n%s" +
		"      - tool: translate\n        config:\n          provider: demo\n%s      - tool: unredact\n"
	for what, tc := range map[string]struct {
		detectors      string // the policy's
		redact, step   string // the settings of the redact and the translate step
		typed, refused bool
	}{
		"typed, with entities":                  {detectors: "[entities]", typed: true, refused: true},
		"typed, with rules alone":               {detectors: "[rules]", typed: true},
		"typed, a step names entities":          {detectors: "[rules]", redact: "detectors: [entities]", typed: true, refused: true},
		"typed, a step names entity categories": {detectors: "[rules]", redact: "entity_types: [person]", typed: true, refused: true},
		"in kapi.yaml, with entities":           {detectors: "[entities]", step: "          instruction: Keep to the tone of Ada Lovelace.\n"},
	} {
		t.Run(what, func(t *testing.T) {
			isolateKapiEnv(t)
			onlyDemoProvider(t)
			if tc.redact != "" {
				tc.redact = "        config:\n          " + tc.redact + "\n"
			}
			recipe := redactProject(t, "  redaction:\n    enabled: true\n    rules: redact.yaml\n    detectors: "+tc.detectors+"\n"+fmt.Sprintf(flow, tc.redact, tc.step))
			saw := providerSaw(t)
			flags := []string{"target-lang", "fr"}
			if tc.typed {
				flags = append(flags, "instruction", "Keep to the tone of Ada Lovelace.")
			}
			_, _, err := runRecipeFlow(t, recipe, "secure", flags...)
			if !tc.refused {
				require.NoError(t, err)
				assert.Equal(t, tc.typed, strings.Contains(saw(), "Keep to the tone of "))
				return
			}
			require.ErrorContains(t, err, "nothing looks for names in --instruction, so kapi did not send it")
			assert.NotContains(t, err.Error(), "Ada")
			assert.Empty(t, saw(), "the provider read nothing")
		})
	}
}
