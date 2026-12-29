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
	"github.com/neokapi/neokapi/host/credentials"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	mtprovider "github.com/neokapi/neokapi/providers/mt"
)

// The plan states about as many tokens as the requests of the run take, in a
// checkout without a project store and in one with a store, and with a voice,
// which every request contains. A hosted provider gets several texts in a
// request, and a local one gets each block on its own, as every provider does
// behind a redact step. The last run has one changed block in each language.
func TestUpPlan_StatesTheTokensOfTheRun(t *testing.T) {
	const hosted = "test-plan-hosted"
	aiprovider.RegisterProvider(aiprovider.ProviderInfo{Name: hosted, Label: "Test hosted"},
		func(cfg aiprovider.Config) aiprovider.LLMProvider { return aiprovider.NewDemoProvider(cfg) })
	const voice = "  voice: {pack: technical-docs}\n"
	const redact = "  flow: safely\nflows:\n  safely:\n    steps:\n      - tool: redact\n        config: {rules: [{term: Nightfall, category: product}]}\n" +
		"      - tool: recycle\n      - tool: translate\n        config: {skip_matched: true}\n      - tool: unredact\n"
	cases := map[string]struct {
		defaults, provider string
		requests           []int64
	}{
		"local, without a voice":  {"", "demo", []int64{110, 40, 2}},
		"local, with a voice":     {voice, "demo", []int64{110, 40, 2}},
		"hosted, without a voice": {"", hosted, []int64{4, 2, 2}},
		"hosted, with a voice":    {voice, hosted, []int64{4, 2, 2}},
		"hosted, with redaction":  {redact, hosted, []int64{110}},
	}
	for name, c := range cases {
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
			write("kapi.yaml", "version: v1\nname: tokens\ndefaults:\n  source_language: en\n  target_languages: [nb, de]\n"+c.defaults+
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
			// The hosted provider has a saved credential. The test provider takes
			// no key, so none is read from the keychain.
			a.Credentials = credentials.NewStore(filepath.Join(t.TempDir(), "credentials.json"))
			_, err = a.Credentials.Upsert(credentials.ProviderConfig{Name: "test", ProviderType: hosted})
			require.NoError(t, err)
			a.ToolReg.SetConfigPreprocessor(func(_ string, _ []string, cfg map[string]any) (map[string]any, error) { return cfg, nil })
			agree := func(texts int, made int64) {
				t.Helper()
				out, err := runUp(t, a, filepath.Join(root, "kapi.yaml"), "--plan", "--json", "--provider", c.provider)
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
				out, err = runUp(t, a, filepath.Join(root, "kapi.yaml"), "--provider", c.provider)
				require.NoError(t, err, out)
				require.Equal(t, made, requests.Load(), out)
				ratio := float64(plan.Totals.TokenEstimate) / float64(took.Load())
				t.Logf("%d requests took %d tokens, the plan stated %d: %+.0f%%", requests.Load(), took.Load(), plan.Totals.TokenEstimate, 100*(ratio-1))
				assert.InDelta(t, 1, ratio, 0.25)
			}

			catalog("interface.json", ui[:30])
			catalog("page.json", document[:25])
			agree(2*55, c.requests[0])
			if len(c.requests) == 1 {
				return // the store keeps no draft of a block that a redact step read
			}
			catalog("second.json", document[25:45])
			agree(2*20, c.requests[1])
			page := slices.Clone(document[:25])
			page[12] = document[50]
			catalog("page.json", page)
			agree(2, c.requests[2])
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
