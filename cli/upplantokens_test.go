package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/ai/tools/toolstest"
	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/model"
	mttools "github.com/neokapi/neokapi/core/mt/tools"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/tool"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	mtprovider "github.com/neokapi/neokapi/providers/mt"
)

// The plan states about as many tokens as the requests of the run take, in a
// checkout without a project store and in one with a store, and with a voice,
// which every request contains.
func TestUpPlan_StatesTheTokensOfTheRun(t *testing.T) {
	for name, voice := range map[string]string{"without a voice": "", "with a voice": "  voice: {pack: technical-docs}\n"} {
		t.Run(name, func(t *testing.T) {
			devenvtest.DataRoot(t)
			t.Setenv("KAPI_NO_PROJECT", "1")
			t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
			t.Setenv("KAPI_PLUGINS_DIR_ONLY", "1")
			t.Setenv("KAPI_PLUGINS_DIR", "")
			root, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			write := func(name, body string) {
				path := filepath.Join(root, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
			}
			write("kapi.yaml", "version: v1\nname: tokens\ndefaults:\n  source_language: en\n  target_languages: [nb, de]\n"+voice+
				"collections:\n  - path: \"en/*.json\"\n    target: \"{lang}/*.json\"\nship_gate: { translated: 100 }\n")
			document, ui := toolstest.Translations()
			catalog := func(name string, texts []toolstest.Translation) {
				content := map[string]string{}
				for i, text := range texts {
					content[fmt.Sprintf("text%03d", i)] = text.Source
				}
				body, err := json.Marshal(content)
				require.NoError(t, err)
				write(filepath.Join("en", name), string(body))
			}

			a := processOnlyApp(t)
			agree := func(texts int) {
				t.Helper()
				out, err := runUp(t, a, filepath.Join(root, "kapi.yaml"), "--plan", "--json", "--provider", "demo")
				require.NoError(t, err, out)
				var plan UpPlanOutput
				require.NoError(t, json.Unmarshal([]byte(out), &plan), out)
				require.Equal(t, texts, plan.Totals.AIRemaining)

				var requests, took atomic.Int64
				defer aiprovider.AddRecorder(func(_ context.Context, ex aiprovider.Exchange) {
					requests.Add(1)
					var sent strings.Builder
					sent.WriteString(ex.Response)
					for _, message := range ex.Messages {
						sent.WriteString(message.Text())
					}
					took.Add(int64(tool.EstimateTokens(sent.String())))
				})()
				out, err = runUp(t, a, filepath.Join(root, "kapi.yaml"), "--provider", "demo")
				require.NoError(t, err, out)
				require.Positive(t, took.Load(), out)
				ratio := float64(plan.Totals.TokenEstimate) / float64(took.Load())
				t.Logf("%d requests took %d tokens, the plan stated %d: %+.0f%%", requests.Load(), took.Load(), plan.Totals.TokenEstimate, 100*(ratio-1))
				assert.InDelta(t, 1, ratio, 0.25)
			}

			catalog("interface.json", ui[:30])
			catalog("page.json", document[:25])
			agree(2 * 55)
			catalog("second.json", document[25:45])
			agree(2 * 20)
		})
	}
}

// A machine translation engine gets the texts without instructions, so the plan
// counts the texts alone.
func TestUpPlan_CountsTheTextsForAMachineTranslationEngine(t *testing.T) {
	const engine = "test-plan-mt"
	saved := mttools.Providers
	mttools.Providers = append(slices.Clone(saved), mttools.Provider{ID: engine, Label: "Test MT"})
	t.Cleanup(func() { mttools.Providers = saved })
	mtprovider.RegisterConfigFactory(engine, func(mtprovider.MTConfig) mtprovider.MTProvider { return mtprovider.NewDemoProvider() })

	a := processOnlyApp(t)
	recipe, _ := planFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": gate.Threshold{Pct: 100}})
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	proj.Flows["converge"].Steps[1].Config["provider"] = engine
	require.NoError(t, project.Save(recipe, proj))

	out, err := runUp(t, a, recipe, "--plan", "--json")
	require.NoError(t, err, out)
	var plan UpPlanOutput
	require.NoError(t, json.Unmarshal([]byte(out), &plan), out)
	assert.Equal(t, 2, plan.Totals.AIRemaining)
	assert.Equal(t, tool.EstimateTokens("Hello, world.")+tool.EstimateTokens("Goodbye."), plan.Totals.TokenEstimate)
}
