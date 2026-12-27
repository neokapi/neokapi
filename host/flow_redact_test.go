//go:build !js

package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/schema"
	"github.com/neokapi/neokapi/core/segment"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/host/credentials"
)

// The project's redaction rules apply in every flow, whichever way the flow is
// started. Each test here records what the demo provider is sent.

// inputs are the arguments of runRecipeFlow for `-i a -i b --provider demo
// --target-lang fr`.
func inputs(recipe string, files ...string) []string {
	args := []string{"provider", "demo", "target-lang", "fr"}
	for _, f := range files {
		args = append(args, "input", filepath.Join(filepath.Dir(recipe), filepath.FromSlash(f)))
	}
	return args
}

// secure-translate withholds what defaults.redaction withholds, over the files
// a person names and over the project's files.
func TestBuiltInFlow_SecureTranslateTakesTheProjectsRules(t *testing.T) {
	for name, files := range map[string][]string{
		"a named file":        {"docs/page.json"},
		"several named files": {"docs/page.json", "docs/more.json"},
		"the project's files": nil,
	} {
		t.Run(name, func(t *testing.T) {
			isolateKapiEnv(t)
			onlyDemoProvider(t)
			recipe := redactProject(t, redactionYAML)
			root := filepath.Dir(recipe)
			writeFixtureFile(t, root, "docs/more.json", `{"line": "Then Ada Lovelace replies."}`+"\n")
			sent := exchangesSent(t)
			_, _, err := runRecipeFlow(t, recipe, "secure-translate", inputs(recipe, files...)...)
			require.NoError(t, err)
			requireNoCallHolds(t, sent())
			out, err := os.ReadFile(filepath.Join(root, "out", "page.json"))
			require.NoError(t, err)
			assert.Contains(t, string(out), redactedName, "the output carries the name again")
			assert.NotContains(t, string(out), "REDACTED")
		})
	}
}

// Each named file is redacted under the policy that covers it.
func TestBuiltInFlow_SecureTranslateRedactsEachFileUnderItsPolicy(t *testing.T) {
	isolateKapiEnv(t)
	onlyDemoProvider(t)
	recipe := collectionRedactProject(t, redactionYAML)
	saw := providerSaw(t)
	_, _, err := runRecipeFlow(t, recipe, "secure-translate", inputs(recipe, "docs/page.json", "legal/memo.json")...)
	require.NoError(t, err)
	sent := saw()
	assert.Contains(t, sent, redactedName+" leads", "the legal file reads under its collection's rules")
	assert.Contains(t, sent, "leads "+legalName, "the docs file reads under the defaults")
	assert.NotContains(t, sent, redactedName+" leads "+legalName, "no file reaches the provider whole")
}

// secure-translate stops when it has no rules for the file, and nothing is
// sent or written.
func TestBuiltInFlow_SecureTranslateStopsWithoutRules(t *testing.T) {
	const off = "collections:\n  - name: docs\n    redaction:\n      enabled: false\n"
	for name, tc := range map[string]struct {
		recipe func(t *testing.T) string
		want   string
	}{
		"no project": {
			func(*testing.T) string { return "" },
			"The rules come from a project: set defaults.redaction, with enabled: true and rules: <rules file> in its kapi.yaml",
		},
		"a project without a policy": {
			func(t *testing.T) string { return redactProject(t, "") },
			"Set defaults.redaction, with enabled: true and rules: <rules file> in kapi.yaml, or a redaction: on a collection",
		},
		"a policy for other files": {
			func(t *testing.T) string { return collectionRedactProject(t, "") },
			"Set defaults.redaction",
		},
		"a policy that is off for the file": {
			func(t *testing.T) string {
				recipe := redactProject(t, redactionYAML)
				raw, err := os.ReadFile(recipe)
				require.NoError(t, err)
				changed := strings.Replace(string(raw), "collections:\n  - name: docs\n", off, 1)
				require.Contains(t, changed, off)
				require.NoError(t, os.WriteFile(recipe, []byte(changed), 0o600))
				return recipe
			},
			"kapi.yaml turns them off there (collections[0].redaction)",
		},
	} {
		t.Run(name, func(t *testing.T) {
			isolateKapiEnv(t)
			onlyDemoProvider(t)
			recipe := tc.recipe(t)
			sent := exchangesSent(t)
			var err error
			if recipe == "" {
				recipe = redactProject(t, redactionYAML) // for its files alone
				a := &App{SourceLang: "en"}
				a.InitRegistries()
				cmd := flowRunCmd(a, "run")
				for i, args := 0, inputs(recipe, "docs/page.json"); i+1 < len(args); i += 2 {
					require.NoError(t, cmd.Flags().Set(args[i], args[i+1]))
				}
				require.NoError(t, cmd.Flags().Set("output", filepath.Join(filepath.Dir(recipe), "out", "{name}.{ext}")))
				err = a.RunFlow(t.Context(), cmd, "secure-translate")
			} else {
				_, _, err = runRecipeFlow(t, recipe, "secure-translate", inputs(recipe, "docs/page.json")...)
			}
			require.ErrorContains(t, err, "nothing was sent. Flow \"secure-translate\" withholds values by redaction rules, and there are none for ")
			require.ErrorContains(t, err, tc.want)
			assert.Empty(t, sent(), "the provider is not asked")
			assert.NoFileExists(t, filepath.Join(filepath.Dir(recipe), "out", "page.json"))
		})
	}
}

// A rules file without rules withholds nothing, so every route that reads it
// stops.
func TestRedaction_AnEmptyRulesFileStopsTheRun(t *testing.T) {
	const flows = "flows:\n  secure:\n    steps:\n      - tool: redact\n" +
		"      - tool: translate\n        config:\n          provider: demo\n      - tool: unredact\n"
	for name, run := range map[string]func(t *testing.T, recipe string) error{
		"a built-in flow": func(t *testing.T, recipe string) error {
			_, _, err := runRecipeFlow(t, recipe, "secure-translate", inputs(recipe, "docs/page.json")...)
			return err
		},
		"a project flow": func(t *testing.T, recipe string) error {
			_, _, err := runRecipeFlow(t, recipe, "secure", "target-lang", "fr")
			return err
		},
		"one tool": func(t *testing.T, recipe string) error {
			a := &App{SourceLang: "en"}
			a.InitRegistries()
			return a.RunToolOnFiles(t.Context(), translateRun(a, recipe, filepath.Join(filepath.Dir(recipe), "docs", "page.json")))
		},
	} {
		t.Run(name, func(t *testing.T) {
			isolateKapiEnv(t)
			onlyDemoProvider(t)
			recipe := redactProject(t, redactionYAML+flows)
			require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(recipe), "redact.yaml"), []byte("version: v1\nrules: []\n"), 0o600))
			sent := exchangesSent(t)
			err := run(t, recipe)
			var empty *tools.EmptyRulesError
			require.ErrorAs(t, err, &empty)
			assert.Contains(t, err.Error(), "redact.yaml has no rules, so nothing would be withheld")
			assert.Empty(t, sent(), "the provider is not asked")
		})
	}
}

// `kapi translate` under a policy stops, and the error gives a command that
// withholds the values.
func TestBuiltInFlow_TranslateUnderAPolicyLeadsToSecureTranslate(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"a named file":        {[]string{"input", "docs/page.json"}, "kapi run secure-translate -i docs/page.json --target-lang fr"},
		"the project's files": {nil, "kapi run secure-translate --target-lang fr"},
	} {
		t.Run(name, func(t *testing.T) {
			isolateKapiEnv(t)
			onlyDemoProvider(t)
			// A cloud provider with a key, so the redaction policy is what stops
			// the run.
			t.Setenv("ANTHROPIC_API_KEY", "test-key")
			recipe := redactProject(t, redactionYAML)
			t.Chdir(filepath.Dir(recipe))
			sent := exchangesSent(t)
			_, _, err := runRecipeFlow(t, recipe, "translate", append(tc.args, "provider", "anthropic", "target-lang", "fr")...)
			require.Error(t, err)
			assert.Equal(t, `nothing was sent. kapi.yaml withholds values from models (defaults.redaction), and flow "translate" has no redact step. To translate with the values withheld, run: `+tc.want, err.Error())
			assert.Empty(t, sent(), "the provider is not asked")
		})
	}
}

// redact-pii applies the project's rules to the text before the step that looks
// for names reads it. A cloud model there is no exception.
func TestBuiltInFlow_RedactPIIAppliesTheRulesFirst(t *testing.T) {
	for name, files := range map[string][]string{"a named file": {"docs/page.json"}, "the project's files": nil} {
		t.Run(name, func(t *testing.T) {
			isolateKapiEnv(t)
			onlyDemoProvider(t)
			recipe := redactProject(t, redactionYAML)
			sent := exchangesSent(t)
			_, _, err := runRecipeFlow(t, recipe, "redact-pii", inputs(recipe, files...)...)
			require.NoError(t, err)
			requireNoCallHolds(t, sent())
			out, err := os.ReadFile(filepath.Join(filepath.Dir(recipe), "out", "page.json"))
			require.NoError(t, err)
			assert.NotContains(t, string(out), redactedName, "the name stays withheld in the output")
		})
	}

	isolateKapiEnv(t)
	recipe := redactProject(t, redactionYAML)
	a := redactApp(t, recipe)
	policies := a.filePolicies(filepath.Join(filepath.Dir(recipe), "docs", "page.json"))
	spec := builtInFlowSteps("redact-pii", map[string]any{"provider": "anthropic"})
	steps := a.rulesFirst(policies, spec.Steps)
	built, err := a.holdFlow("redact-pii", policies, steps, steps)
	require.NoError(t, err)
	require.Len(t, built, 3)
	assert.Equal(t, "redact", built[0].Tool)
	assert.Equal(t, []string{"rules"}, built[0].Config["detectors"])
	assert.Equal(t, filepath.Join(filepath.Dir(recipe), "redact.yaml"), built[0].Config["rules_path"])
	assert.Equal(t, "entity-extract", built[1].Tool)
	assert.Len(t, a.rulesFirst(flowPolicies{}, spec.Steps), 2, "without a policy the flow keeps its steps")
}

func redactApp(t *testing.T, recipe string) *App {
	t.Helper()
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	a := &App{SourceLang: "en", ProjectContext: project.NewProjectContext(proj, recipe)}
	a.InitRegistries()
	return a
}

// In a project's own flow the author puts the steps in order, so a cloud model
// that would read the text before the rules are applied stops the flow. A
// redact step ahead of it lets the flow run.
func TestHoldFlow_ACloudExtractorNeedsTheRulesFirst(t *testing.T) {
	entities := map[string]any{"detectors": []any{"entities"}}
	extract := func(provider string) flow.FlowStep {
		return flow.FlowStep{Tool: "entity-extract", Config: map[string]any{"provider": provider}}
	}
	redact, after := flow.FlowStep{Tool: "redact"}, flow.FlowStep{Tool: "redact", Config: entities}
	translate := flow.FlowStep{Tool: "translate", Config: map[string]any{"provider": "anthropic"}}
	const want = "entity-extract would send the text out before the redaction rules at defaults.redaction are applied to it"
	for name, tc := range map[string]struct {
		defaults string
		steps    []flow.FlowStep
		want     string
	}{
		"rules, a cloud model":                       {redactionYAML, []flow.FlowStep{extract("anthropic"), after, translate}, want},
		"rules, a cloud model after a redact step":   {redactionYAML, []flow.FlowStep{redact, extract("anthropic"), after, translate}, ""},
		"rules, a model on this machine":             {redactionYAML, []flow.FlowStep{extract("ollama"), after, translate}, ""},
		"entity detection alone, a cloud model":      {"  redaction:\n    enabled: true\n    detectors: [entities]\n", []flow.FlowStep{extract("anthropic"), after, translate}, ""},
		"rules and entity detection, a cloud model":  {strings.Replace(redactionYAML, "[rules]", "[rules, entities]", 1), []flow.FlowStep{extract("anthropic"), after, translate}, want},
		"rules and entity detection, a redact first": {strings.Replace(redactionYAML, "[rules]", "[rules, entities]", 1), []flow.FlowStep{redact, extract("anthropic"), after, translate}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			isolateKapiEnv(t)
			recipe := redactProject(t, tc.defaults)
			a := redactApp(t, recipe)
			_, err := a.holdFlow("own", a.filePolicies("docs/page.json"), tc.steps, tc.steps)
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.want)
			require.ErrorContains(t, err, "Put a redact step ahead of entity-extract as well, and set detectors: [entities] on the redact step after it")
		})
	}
}

// The order the error asks for works: rules, then the step that finds names,
// then the names it found, and everything is restored.
func TestFlowRun_RulesThenEntities(t *testing.T) {
	isolateKapiEnv(t)
	onlyDemoProvider(t)
	recipe := redactProject(t, strings.Replace(redactionYAML, "[rules]", "[rules, entities]", 1)+
		"flows:\n  secure:\n    steps:\n      - tool: redact\n      - tool: entity-extract\n        config:\n          provider: demo\n"+
		"      - tool: redact\n        config:\n          detectors: [entities]\n"+
		"      - tool: translate\n        config:\n          provider: demo\n      - tool: unredact\n")
	a := redactApp(t, recipe)
	a.TargetLang = "fr"
	built, cleanup, err := a.buildProjectFlowTools(flowRunCmd(a, "run"), "secure", a.ProjectContext.Project.Flows["secure"], nil, nil)
	require.NoError(t, err)
	defer cleanup()

	// The demo model finds no names, so the step marks one here, in the text it
	// is given.
	const other = "Grace Hopper"
	extracted := ""
	built[1] = &tool.BaseTool{ToolName: "entity-extract", Annotate: func(v tool.BlockView) error {
		extracted = v.SourceText()
		at := strings.Index(extracted, other)
		require.Positive(t, at)
		v.AddOverlaySpan(model.OverlayEntity, model.Span{ID: "e1", Range: model.RangeAnchorForBytes(v.SourceRuns(), at, at+len(other)),
			Value: &model.EntityAnnotation{Text: other, Type: model.EntityPerson}})
		return nil
	}}
	sent := exchangesSent(t)
	const text = "Write to Ada Lovelace and Grace Hopper today."
	block := model.NewBlock("greeting", text)
	block.SourceLocale = "en"
	parts, err := runChain(t.Context(), built, []*model.Part{{Type: model.PartBlock, Resource: block}})
	require.NoError(t, err)
	assert.NotContains(t, extracted, redactedName, "the rules are applied before the step that looks for names")
	requireNoCallHolds(t, sent())
	for _, call := range sent() {
		assert.NotContains(t, call, "Hopper", "the name the step found is withheld too")
	}
	got := parts[len(parts)-1].Resource.(*model.Block)
	assert.Equal(t, text, model.RunsText(got.SourceRuns()), "the source is restored")
	assert.Contains(t, got.TargetText("fr"), redactedName)
	assert.Contains(t, got.TargetText("fr"), other)
}

// A project flow over files that no policy covers runs, when the project has a
// policy for others: the redact step is there for those.
func TestFlowRun_FilesWithoutAPolicyRunBesideFilesWithOne(t *testing.T) {
	const flows = "flows:\n  secure:\n    steps:\n      - tool: redact\n" +
		"      - tool: translate\n        config:\n          provider: demo\n      - tool: unredact\n"
	isolateKapiEnv(t)
	onlyDemoProvider(t)
	recipe := collectionRedactProject(t, flows)
	saw := providerSaw(t)
	_, _, err := runRecipeFlow(t, recipe, "secure", "target-lang", "fr")
	require.NoError(t, err)
	sent := saw()
	assert.Contains(t, sent, redactedName+" leads "+legalName, "no policy covers the docs file")
	assert.Contains(t, sent, redactedName+" leads <x", "the legal file reads under its collection's rules")

	// In a project without any policy the step has nothing to withhold, so the
	// flow stops.
	recipe = redactProject(t, flows)
	saw = providerSaw(t)
	_, _, err = runRecipeFlow(t, recipe, "secure", "target-lang", "fr")
	require.ErrorIs(t, err, tools.ErrNoRedactRules)
	require.ErrorContains(t, err, "Set rules_path to a rules file")
	assert.Empty(t, saw(), "the provider is not asked")
}

// A package holds files of every collection under one chain, so a built-in
// flow over it applies every policy of the project.
func TestBuiltInFlow_APackageTakesEveryPolicyOfTheProject(t *testing.T) {
	for name, defaults := range map[string]string{"with defaults": redactionYAML, "a collection's policy alone": ""} {
		t.Run(name, func(t *testing.T) {
			isolateKapiEnv(t)
			onlyDemoProvider(t)
			recipe := collectionRedactProject(t, defaults)
			root := filepath.Dir(recipe)
			plain := &App{SourceLang: "en", Quiet: true}
			plain.InitRegistries()
			pkg := filepath.Join(root, "work.kpz")
			require.NoError(t, plain.ExtractToKpz(t.Context(), []string{
				filepath.Join(root, "docs", "page.json"), filepath.Join(root, "legal", "memo.json"),
			}, pkg, "fr", "", false))

			a := redactApp(t, recipe)
			built, cleanup, err := a.BuildFlowTools("secure-translate", pkg, "en", "fr", demoFlowCmd(t, a))
			require.NoError(t, err)
			t.Cleanup(cleanup)
			step := built[0].Config().(*tools.RedactConfig)
			saw := providerSaw(t)
			require.NoError(t, a.transformKpzInPlace(t.Context(), pkg, "secure-translate", func() ([]tool.Tool, func(), error) {
				return built, nil, nil
			}, "fr", "", false, false))
			sent := saw()
			require.Contains(t, sent, "leads", "the run asked the provider")
			assert.NotContains(t, sent, legalName, "the legal collection's rules apply to the whole package")
			if defaults == "" {
				assert.Equal(t, filepath.Join(root, "legal.yaml"), step.RulesPath)
				return
			}
			assert.NotContains(t, sent, redactedName, "and so do the defaults")
			assert.Equal(t, []string{filepath.Join(root, "legal.yaml")}, step.PolicyRules)
		})
	}
}

// demoFlowCmd is a flow run's command with --provider demo.
func demoFlowCmd(t *testing.T, a *App) Command {
	t.Helper()
	cmd := flowRunCmd(a, "run")
	require.NoError(t, cmd.Flags().Set("provider", "demo"))
	return cmd
}

// `kapi exec redact` applies the policy that covers the file, beside the rules
// the command gives, and stops when there are neither.
func TestToolRun_RedactTakesTheProjectsRules(t *testing.T) {
	own := filepath.Join(t.TempDir(), "own.yaml")
	require.NoError(t, os.WriteFile(own, []byte("version: v1\nrules:\n  - term: today\n    category: date\n"), 0o600))
	run := func(t *testing.T, recipe string, project bool, config map[string]any) (string, error) {
		a := &App{SourceLang: "en"}
		a.InitRegistries()
		out := filepath.Join(t.TempDir(), "out.json")
		cfg := ToolRunConfig{
			ToolName: "redact", Files: []string{filepath.Join(filepath.Dir(recipe), "docs", "page.json")},
			OutputTemplate: out, ToolConfig: config,
			NewTool: func() (tool.Tool, error) {
				return a.ToolReg.NewToolWithConfig(registry.ToolID("redact"), config, "")
			},
		}
		if project {
			cfg.Project = recipe
		}
		err := a.RunToolOnFiles(t.Context(), cfg)
		raw, rerr := os.ReadFile(out)
		if err != nil {
			require.ErrorIs(t, rerr, os.ErrNotExist, "nothing is written")
		}
		return string(raw), err
	}
	for name, tc := range map[string]struct {
		defaults string
		project  bool
		config   map[string]any
		want     string // the text, or the error when stops is set
		stops    bool
	}{
		"the project's rules":           {redactionYAML, true, map[string]any{}, "Write to [REDACTED:Person] today.", false},
		"and the command's":             {redactionYAML, true, map[string]any{"rules_path": own}, "Write to [REDACTED:Person] [REDACTED:Date].", false},
		"the command's alone":           {"", true, map[string]any{"rules_path": own}, "Write to " + redactedName + " [REDACTED:Date].", false},
		"no rules in a project":         {"", true, map[string]any{}, "Give it a rules file with --rules-path", true},
		"no rules outside a project":    {"", false, map[string]any{}, "Give it a rules file with --rules-path", true},
		"a policy without a rules file": {"  redaction:\n    enabled: true\n    detectors: [rules]\n", true, map[string]any{}, "redaction is enabled but no rules file is set", true},
	} {
		t.Run(name, func(t *testing.T) {
			isolateKapiEnv(t)
			got, err := run(t, redactProject(t, tc.defaults), tc.project, tc.config)
			if tc.stops {
				require.ErrorContains(t, err, tc.want)
				return
			}
			require.NoError(t, err)
			assert.Contains(t, got, tc.want)
		})
	}
}

// A flow without a redact step stops under a policy when its model is in the
// cloud, in a run over the project's files and in `kapi up`.
func TestProjectRuns_ACloudModelNeedsARedactStep(t *testing.T) {
	const flows = "  flow: bare\nflows:\n  bare:\n    steps:\n      - tool: translate\n        config:\n          provider: anthropic\n"
	for name, tc := range map[string]struct {
		defaults string
		run      func(t *testing.T, recipe string) error
	}{
		"kapi run": {redactionYAML + flows, func(t *testing.T, recipe string) error {
			_, _, err := runRecipeFlow(t, recipe, "bare", "target-lang", "fr")
			return err
		}},
		"kapi up": {redactionYAML + "  target_languages: [fr]\n" + flows, func(t *testing.T, recipe string) error {
			_, err := (&App{SourceLang: "en"}).RunUp(t.Context(), recipe, "", UpOptions{MaxPasses: 1, NoChecks: true})
			return err
		}},
		"kapi up without a flow of its own": {
			redactionYAML + "  target_languages: [fr]\n  tools:\n    translate:\n      provider: anthropic\n",
			func(t *testing.T, recipe string) error {
				_, err := (&App{SourceLang: "en"}).RunUp(t.Context(), recipe, "", UpOptions{MaxPasses: 1, NoChecks: true})
				return err
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			isolateKapiEnv(t)
			onlyDemoProvider(t)
			t.Setenv("ANTHROPIC_API_KEY", "test-key")
			recipe := redactProject(t, tc.defaults)
			raw, err := os.ReadFile(recipe)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(recipe, append(raw, "        target: \"out/{name}.{lang}.{ext}\"\n"...), 0o600))
			sent := exchangesSent(t)
			err = tc.run(t, recipe)
			require.ErrorContains(t, err, "has no redact step")
			assert.Empty(t, sent(), "the provider is not asked")
		})
	}
}

// A segmentation step whose engine is a cloud model sends text out, so a flow
// with one needs a redact step ahead of it. The test builds the flow and never
// runs it.
func TestProjectFlow_SegmentationWithACloudModelNeedsARedactStep(t *testing.T) {
	isolateKapiEnv(t)
	seg := func(config map[string]any) flow.FlowStep { return flow.FlowStep{Tool: "segmentation", Config: config} }
	redact := flow.FlowStep{Tool: "redact"}
	for name, tc := range map[string]struct {
		steps []flow.FlowStep
		want  string
	}{
		"a cloud model":                     {[]flow.FlowStep{seg(map[string]any{"engine": "llm", "provider": "anthropic"})}, "has no redact step"},
		"the default model":                 {[]flow.FlowStep{seg(map[string]any{"engine": "llm"})}, "has no redact step"},
		"a cloud model ahead of redact":     {[]flow.FlowStep{seg(map[string]any{"engine": "llm"}), redact}, "must run before"},
		"a cloud model after a redact step": {[]flow.FlowStep{redact, seg(map[string]any{"engine": "llm"})}, ""},
		"a model on the machine":            {[]flow.FlowStep{seg(map[string]any{"engine": "llm", "provider": "demo"})}, ""},
		"rules":                             {[]flow.FlowStep{seg(nil)}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			recipe := redactProject(t, redactionYAML)
			a := redactApp(t, recipe)
			_, cleanup, err := a.BuildProjectFlowTools(t.Context(), "seg", &flow.StepsSpec{Steps: tc.steps}, a.ProjectContext, recipe,
				filepath.Join(filepath.Dir(recipe), "docs", "page.json"), "en", "fr")
			if tc.want != "" {
				require.ErrorContains(t, err, tc.want)
				return
			}
			require.NoError(t, err)
			cleanup()
		})
	}
}

// The segmentation step takes the key and the default model of a tool that
// calls one. Without a key it stops before it asks the model.
func TestToolRun_SegmentationWithAModelNeedsAKey(t *testing.T) {
	isolateKapiEnv(t)
	onlyDemoProvider(t)
	sent := exchangesSent(t)
	a := &App{SourceLang: "en"}
	require.NoError(t, a.Init())
	build := func(config map[string]any) error {
		_, err := a.ToolReg.NewToolWithConfig(registry.ToolID("segmentation"), config, "")
		return err
	}
	_, missing := errors.AsType[*credentials.MissingCredentialError](build(map[string]any{"engine": "llm"}))
	assert.True(t, missing, "the model has no key")
	require.NoError(t, build(nil), "the rules need no key")
	require.NoError(t, build(map[string]any{"engine": "llm", "provider": "demo"}))
	assert.Empty(t, sent())
}

// A call to the model that fails is an error of the run.
func TestToolRun_SegmentationWithAFailedCallFails(t *testing.T) {
	isolateKapiEnv(t)
	onlyDemoProvider(t)
	config := map[string]any{"engine": "llm", "provider": "ollama", "base_url": "http://127.0.0.1:1"}
	recipe := redactProject(t, "")
	a := &App{SourceLang: "en"}
	a.InitRegistries()
	err := a.RunToolOnFiles(t.Context(), ToolRunConfig{
		ToolName:   "segmentation",
		Project:    recipe,
		Files:      []string{filepath.Join(filepath.Dir(recipe), "docs", "page.json")},
		ToolConfig: config,
		NewTool: func() (tool.Tool, error) {
			return a.ToolReg.NewToolWithConfig(registry.ToolID("segmentation"), config, "")
		},
	})
	require.ErrorContains(t, err, "llm segmentation")
}

// readingEngine is a segmentation engine that records the text it reads.
type readingEngine struct{ read *[]string }

func (readingEngine) Layer() string { return segment.LayerSentence }

func (e readingEngine) Segment(_ context.Context, runs []model.Run, _ model.LocaleID) ([]model.Span, error) {
	*e.read = append(*e.read, model.RunsText(runs))
	return nil, nil
}

// An engine that states no side effects, such as one of a plugin whose
// manifest has none, counts as sending text out: it reads the redacted blocks,
// and a project flow needs a redact step ahead of it. An engine that states
// that it has none reads the blocks as they are.
func TestSegmentation_AnEngineWithoutAStatementCountsAsSendingTextOut(t *testing.T) {
	for name, tc := range map[string]struct {
		effects func(map[string]any) []schema.SideEffect
		redacts bool
	}{
		"no statement": {nil, true},
		"a service": {func(map[string]any) []schema.SideEffect {
			return []schema.SideEffect{schema.SideEffectRemoteSourceEgress}
		}, true},
		"on the machine": {segment.NoSideEffects, false},
	} {
		t.Run(name, func(t *testing.T) {
			isolateKapiEnv(t)
			onlyDemoProvider(t)
			var read []string
			live := segment.SnapshotEnginesForTest()
			t.Cleanup(func() { segment.ReplaceEnginesForTest(live) })
			segment.Register(segment.EngineDescriptor{
				Name:        "reading",
				SideEffects: tc.effects,
				New: func(segment.BaseConfig, map[string]any) (segment.Segmenter, error) {
					return readingEngine{&read}, nil
				},
			})
			recipe := redactProject(t, redactionYAML)
			config := map[string]any{"engine": "reading"}

			a := redactApp(t, recipe)
			_, cleanup, err := a.BuildProjectFlowTools(t.Context(), "seg",
				&flow.StepsSpec{Steps: []flow.FlowStep{{Tool: "segmentation", Config: config}}}, a.ProjectContext, recipe,
				filepath.Join(filepath.Dir(recipe), "docs", "page.json"), "en", "fr")
			if cleanup != nil {
				cleanup()
			}
			if tc.redacts {
				require.ErrorContains(t, err, "has no redact step")
			} else {
				require.NoError(t, err)
			}

			a = &App{SourceLang: "en"}
			a.InitRegistries()
			require.NoError(t, a.RunToolOnFiles(t.Context(), ToolRunConfig{
				ToolName:   "segmentation",
				Project:    recipe,
				Files:      []string{filepath.Join(filepath.Dir(recipe), "docs", "page.json")},
				ToolConfig: config,
				NewTool: func() (tool.Tool, error) {
					return a.ToolReg.NewToolWithConfig(registry.ToolID("segmentation"), config, "")
				},
			}))
			require.Len(t, read, 1)
			assert.Equal(t, tc.redacts, !strings.Contains(read[0], redactedName), read[0])
		})
	}
}

// A server builds the flows of several projects at once on one App. Each chain
// takes the policy of its own project, and the App keeps its own state.
func TestBuildFlowTools_CallsAtOnceKeepTheirProjects(t *testing.T) {
	isolateKapiEnv(t)
	onlyDemoProvider(t)
	const flows = "  tools:\n    translate:\n      provider: demo\nflows:\n  own:\n    steps:\n      - tool: redact\n" +
		"      - tool: translate\n      - tool: unredact\n"
	var recipes []string
	for range 3 {
		recipes = append(recipes, redactProject(t, redactionYAML+flows))
	}
	start := redactApp(t, redactProject(t, "")) // the server's own project has no policy
	started := start.ProjectContext

	var (
		wg   sync.WaitGroup
		errs [60]error
	)
	for i := range errs {
		recipe := recipes[i%len(recipes)]
		source, lang := []string{"en", "nb"}[i%2], []string{"fr", "de"}[i%2]
		wg.Go(func() {
			root := filepath.Dir(recipe)
			page := filepath.Join(root, "docs", "page.json")
			proj, err := project.Load(recipe)
			if err != nil {
				errs[i] = err
				return
			}
			pctx := project.NewProjectContext(proj, recipe)
			for name, build := range map[string]func() ([]tool.Tool, func(), error){
				"built in": func() ([]tool.Tool, func(), error) {
					return start.BuildFlowToolsIn(pctx, "secure-translate", page, source, lang)
				},
				"the project's": func() ([]tool.Tool, func(), error) {
					return start.BuildProjectFlowTools(t.Context(), "own", proj.Flows["own"], pctx, recipe, page, source, lang)
				},
			} {
				built, cleanup, err := build()
				if err != nil {
					errs[i] = fmt.Errorf("%s: %w", name, err)
					return
				}
				step := built[0].Config().(*tools.RedactConfig)
				assert.Equal(t, filepath.Join(root, "redact.yaml"), step.RulesPath, name)
				assert.Equal(t, model.LocaleID(source), step.SourceLocale, name)
				cleanup()
			}
		})
	}
	wg.Wait()
	require.NoError(t, errors.Join(errs[:]...))
	assert.Same(t, started, start.ProjectContext)
	assert.Nil(t, start.flowRedaction)
	assert.Equal(t, "en", start.SourceLang)
	assert.Empty(t, start.TargetLang)
}

// The `up` tool of a server runs the loops of several projects at once. A
// project with a policy keeps it while another without one runs.
func TestCallApp_LoopsAtOnceKeepTheirPolicies(t *testing.T) {
	isolateKapiEnv(t)
	onlyDemoProvider(t)
	const own = "  target_languages: [fr]\n  flow: own\n  tools:\n    translate:\n      provider: demo\nflows:\n  own:\n    steps:\n"
	server := redactApp(t, redactProject(t, ""))
	sent := exchangesSent(t)

	var wg sync.WaitGroup
	for i := range 6 {
		defaults, steps := redactionYAML, "      - tool: redact\n      - tool: translate\n      - tool: unredact\n"
		if i%2 == 1 {
			defaults, steps = "", "      - tool: translate\n"
		}
		recipe := redactProject(t, defaults+own+steps)
		raw, err := os.ReadFile(recipe)
		require.NoError(t, err)
		raw = append(raw, "        target: \"out/{name}.{lang}.{ext}\"\n"...)
		raw = []byte(strings.Replace(string(raw), "name: ", "name: loop"+strconv.Itoa(i), 1))
		require.NoError(t, os.WriteFile(recipe, raw, 0o600))
		if i%2 == 1 {
			page := filepath.Join(filepath.Dir(recipe), "docs", "page.json")
			require.NoError(t, os.WriteFile(page, []byte(`{"line": "Nobody is here."}`+"\n"), 0o600))
		}
		wg.Go(func() {
			_, err := server.callApp(recipe).RunUp(t.Context(), recipe, "en", UpOptions{MaxPasses: 1, NoChecks: true})
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	assert.NotEmpty(t, sent(), "the loops asked the provider")
	assert.NotContains(t, strings.Join(sent(), "\n"), redactedName)
	assert.NotNil(t, server.ProjectContext, "the server keeps its own project")
}

// `kapi exec redact` over a package applies every policy of the project,
// because the package holds files of every collection.
func TestToolRun_RedactOverAPackageTakesEveryPolicy(t *testing.T) {
	for name, tc := range map[string]struct {
		defaults string
		keeps    bool // no policy withholds the person's name
	}{"with defaults": {redactionYAML, false}, "a collection's policy alone": {"", true}} {
		t.Run(name, func(t *testing.T) {
			isolateKapiEnv(t)
			recipe := collectionRedactProject(t, tc.defaults)
			root := filepath.Dir(recipe)
			a := &App{SourceLang: "en", Quiet: true}
			a.InitRegistries()
			pkg := filepath.Join(root, "work.kpz")
			require.NoError(t, a.ExtractToKpz(t.Context(), []string{
				filepath.Join(root, "docs", "page.json"), filepath.Join(root, "legal", "memo.json"),
			}, pkg, "fr", "", false))

			proj, err := project.Load(recipe)
			require.NoError(t, err)
			cfg, err := a.filePolicy(ToolRunConfig{ToolName: "redact", Project: recipe, Files: []string{pkg}, ToolConfig: map[string]any{}}, proj, pkg)
			require.NoError(t, err)
			chain, err := a.newToolChain(cfg)
			require.NoError(t, err)
			block := model.NewBlock("b1", bothNames)
			parts, err := runChain(t.Context(), chain.tools(chain.main), []*model.Part{{Type: model.PartBlock, Resource: block}})
			require.NoError(t, err)
			got := model.RunsText(parts[len(parts)-1].Resource.(*model.Block).SourceRuns())
			assert.NotContains(t, got, legalName)
			assert.Equal(t, tc.keeps, strings.Contains(got, redactedName), got)
			require.NoError(t, a.RunToolOnFiles(t.Context(), cfg))
		})
	}
}

// A policy that detects entities means the default kinds of names. A step that
// lists kinds of its own adds to them.
func TestRedactStepConfig_JoinsTheKindsOfNames(t *testing.T) {
	isolateKapiEnv(t)
	both := strings.Replace(redactionYAML, "[rules]", "[rules, entities]", 1)
	for name, tc := range map[string]struct {
		defaults string
		config   map[string]any
		want     []string
	}{
		"the step's and the policy's": {both, map[string]any{"entity_types": []any{"date"}}, []string{"date", "person", "org", "product", "location"}},
		"the step lists none":         {both, map[string]any{"detectors": []any{"entities"}}, nil},
		"the policy has rules alone":  {redactionYAML, map[string]any{"entity_types": []string{"date"}}, []string{"date"}},
	} {
		t.Run(name, func(t *testing.T) {
			recipe := redactProject(t, tc.defaults)
			a := redactApp(t, recipe)
			config, err := a.redactStepConfig(a.filePolicies(filepath.Join(filepath.Dir(recipe), "docs", "page.json")), "redact", tc.config)
			require.NoError(t, err)
			assert.Equal(t, tc.want, stringList(config["entity_types"]))

			rt, err := a.ToolReg.NewToolWithConfig("redact", config, "")
			require.NoError(t, err)
			block := model.NewBlock("b1", "Ask Grace Hopper on 3 May.")
			for i, e := range []model.EntityAnnotation{{Text: "Grace Hopper", Type: model.EntityPerson}, {Text: "3 May", Type: model.EntityDate}} {
				at := strings.Index("Ask Grace Hopper on 3 May.", e.Text)
				block.AddOverlaySpan(model.OverlayEntity, model.Span{ID: "e" + strconv.Itoa(i), Range: model.RangeAnchorForBytes(block.SourceRuns(), at, at+len(e.Text)), Value: &e})
			}
			parts, err := runChain(t.Context(), []tool.Tool{rt}, []*model.Part{{Type: model.PartBlock, Resource: block}})
			require.NoError(t, err)
			got := model.RunsText(parts[0].Resource.(*model.Block).SourceRuns())
			if tc.defaults == both {
				assert.NotContains(t, got, "Hopper", "the policy withholds a person")
			}
			if tc.want != nil {
				assert.NotContains(t, got, "3 May", "the step withholds a date")
			}
		})
	}
}
