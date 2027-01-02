package cli

import (
	"bytes"
	"context"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/host/config"
	"github.com/neokapi/neokapi/host/credentials"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runUp invokes `kapi up --project <recipe> [flags]`, capturing combined
// output. Mirrors runConverge (converge_test.go) for the porcelain command.
func runUp(t *testing.T, a *App, recipe string, flags ...string) (string, error) {
	t.Helper()
	cmd := NewUpCmd(a)
	args := append([]string{"--project", recipe}, flags...)
	cmd.SetArgs(args)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := cmd.Execute()
	return out.String(), err
}

// TestUp_ConvergesByDefault: `kapi up` runs the default flow across every
// target locale with until-gate looping on by default, materializes the
// targets, and reports converged when the gate is met.
func TestUp_ConvergesByDefault(t *testing.T) {
	a := processOnlyApp(t)
	recipe, root := convergeFixture(t, []model.LocaleID{"nb-NO", "de-DE"}, gate.Gate{"translated": {Pct: 100}})

	out, err := runUp(t, a, recipe)
	require.NoError(t, err, out)

	for _, loc := range []string{"nb-NO", "de-DE"} {
		target := filepath.Join(root, "src/locales", loc, "a.json")
		_, rerr := os.Stat(target)
		require.NoError(t, rerr, "up must write %s", loc)
	}
	assert.Contains(t, out, "over 2 locale(s)")
	assert.Contains(t, out, "Up to date: every gated locale is shippable")
}

// TestUp_BuiltinDefaultFlow: a recipe with NO defaults.flow and NO flows map
// converges through the built-in default flow (#1078 G6: recycle → translate),
// reported as "default (built-in)".
func TestUp_BuiltinDefaultFlow(t *testing.T) {
	a := demoProviderApp(t)
	recipe, root := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": {Pct: 100}})
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	proj.Defaults.Flow = ""
	proj.Flows = nil
	require.NoError(t, project.Save(recipe, proj))

	out, upErr := runUp(t, a, recipe)
	require.NoError(t, upErr, out)
	assert.Contains(t, out, `Ran flow "default (built-in)"`)
	assert.Contains(t, out, "Up to date: every gated locale is shippable")
	for _, f := range []string{"a.json", "b.json"} {
		_, statErr := os.Stat(filepath.Join(root, "src/locales/nb-NO", f))
		require.NoError(t, statErr, "the built-in default must materialize %s", f)
	}
}

// TestUp_PlanLabelsBuiltinDefaultFlow: `up --plan` on a flowless recipe labels
// the plan with the built-in default, mirroring what the run reports.
func TestUp_PlanLabelsBuiltinDefaultFlow(t *testing.T) {
	a := processOnlyApp(t)
	recipe, _ := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": {Pct: 100}})
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	proj.Defaults.Flow = ""
	proj.Flows = nil
	require.NoError(t, project.Save(recipe, proj))

	out, planErr := runUp(t, a, recipe, "--plan")
	require.NoError(t, planErr, out)
	assert.Contains(t, out, `Plan for flow "default (built-in)"`)
}

// TestUp_SinglePass: --passes 1 runs exactly one pass (the old bare
// `kapi run` behavior) with no until-gate loop.
func TestUp_SinglePass(t *testing.T) {
	a := processOnlyApp(t)
	recipe, _ := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": {Pct: 100}})

	out, err := runUp(t, a, recipe, "--passes", "1")
	require.NoError(t, err, out)
	assert.Contains(t, out, "in 1 pass.", "a single pass must be reported")
	assert.Contains(t, out, "Up to date")
}

// TestUp_ParksUnreachableGate: a gate the deterministic flow cannot satisfy
// (reviewed needs a human) parks after the loop stalls: reported, never a
// build failure. This is the default `up` behavior (no flag needed).
func TestUp_ParksUnreachableGate(t *testing.T) {
	a := processOnlyApp(t)
	recipe, _ := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"established": {Pct: 100}})

	out, err := runUp(t, a, recipe)
	require.NoError(t, err, "parked work is reported, never a build failure")
	assert.Contains(t, out, "waiting for review")
	assert.Contains(t, out, "Not yet up to date")
}

// TestUp_PassesCapsLoop: --passes N caps the until-gate loop at N passes.
func TestUp_PassesCapsLoop(t *testing.T) {
	a := processOnlyApp(t)
	recipe, _ := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"established": {Pct: 100}})

	out, err := runUp(t, a, recipe, "--passes", "2")
	require.NoError(t, err, out)
	// The pseudo flow stalls after pass 1 (reviewed needs a human); the loop
	// stops on no-progress before hitting the cap and parks the locale.
	assert.Contains(t, out, "waiting for review")
}

// TestUp_RejectsNegativePasses: a negative --passes is a usage error.
func TestUp_RejectsNegativePasses(t *testing.T) {
	a := processOnlyApp(t)
	recipe, _ := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": {Pct: 100}})

	_, err := runUp(t, a, recipe, "--passes", "-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--passes")
}

// TestUp_RequiresProject: outside a project, up errors actionably.
func TestUp_RequiresProject(t *testing.T) {
	t.Setenv("KAPI_NO_PROJECT", "1")
	a := processOnlyApp(t)
	cmd := NewUpCmd(a)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(nil)
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "needs a project")
}

// openStore opens a project's store for tests inspecting what a run left in
// it, through an App so both of its pools are the ones the run wrote.
func openStore(t *testing.T, root string) *projectdb.DB {
	t.Helper()
	return openProjectStore(t, root)
}

// storeBlockTexts reads every translatable block's source text from a
// project's block cache.
func storeBlockTexts(t *testing.T, root string) []string {
	t.Helper()
	sess, err := openStore(t, root).BlocksAutocommit().Begin(context.Background())
	require.NoError(t, err)
	defer sess.Close()
	var texts []string
	tr := true
	for b, berr := range sess.Blocks(blockstore.BlockFilter{Translatable: &tr}) {
		require.NoError(t, berr)
		var sb strings.Builder
		for _, r := range b.SourceRuns() {
			if r.Text != nil {
				sb.WriteString(r.Text.Text)
			}
		}
		texts = append(texts, sb.String())
	}
	return texts
}

// TestUp_AutoExtractsOnDrift: `kapi up` populates the project block store on
// first run (missing store = drift), stamps it, and after a source edit
// between runs re-extracts so the store mirrors the edited working tree.
func TestUp_AutoExtractsOnDrift(t *testing.T) {
	a := processOnlyApp(t)
	recipe, root := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": gate.Threshold{Pct: 100}})

	out, err := runUp(t, a, recipe)
	require.NoError(t, err, out)
	assert.Contains(t, out, "into the project store", "first up must auto-extract (missing store)")

	assert.False(t, openStore(t, root).BlockStoreStale(t.Context()),
		"auto-extract must stamp the store version")
	assert.Contains(t, storeBlockTexts(t, root), "Hello, world.")

	// No drift → the next up does not re-extract.
	a2 := processOnlyApp(t)
	out2, err := runUp(t, a2, recipe)
	require.NoError(t, err, out2)
	assert.NotContains(t, out2, "into the project store", "clean store must not re-extract")

	// Edit a source file → the next up re-extracts and the store reflects it.
	require.NoError(t, os.WriteFile(filepath.Join(root, "src/locales/en/a.json"),
		[]byte(`{"greeting":"Hello, edited world."}`), 0o644))
	a3 := processOnlyApp(t)
	out3, err := runUp(t, a3, recipe)
	require.NoError(t, err, out3)
	assert.Contains(t, out3, "source file(s) changed", "edited source must trigger a re-extract")
	texts := storeBlockTexts(t, root)
	assert.Contains(t, texts, "Hello, edited world.")
	assert.NotContains(t, texts, "Hello, world.", "re-extraction is a full rebuild: no stale blocks")
}

// TestUp_NoExtractOptsOut: --no-extract skips the drift check entirely; the
// store is never stamped by the convergence loop.
func TestUp_NoExtractOptsOut(t *testing.T) {
	a := processOnlyApp(t)
	recipe, root := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": gate.Threshold{Pct: 100}})

	out, err := runUp(t, a, recipe, "--no-extract")
	require.NoError(t, err, out)
	assert.NotContains(t, out, "into the project store")

	// The stamp is a row now, not a sidecar, so "never stamped" reads as the
	// store reporting itself stale: the same conclusion, asked of the table.
	db := openStore(t, root)
	assert.True(t, db.BlockStoreStale(t.Context()), "--no-extract must not stamp the store")
	has, herr := db.HasBlocks(t.Context())
	require.NoError(t, herr)
	assert.False(t, has, "--no-extract must not extract either")
}

// TestUp_MaterializePolicyManualByDefault: with the default policy (manual),
// a converged up does not run the post-loop materialize step.
func TestUp_MaterializePolicyManualByDefault(t *testing.T) {
	a := processOnlyApp(t)
	recipe, _ := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": gate.Threshold{Pct: 100}})

	out, err := runUp(t, a, recipe)
	require.NoError(t, err, out)
	assert.Contains(t, out, "Up to date", out)
	assert.NotContains(t, out, "Materialized", "defaults.materialize is manual: no post-loop write")
}

// TestUp_MaterializeOnConverge: with defaults.materialize: on-converge, a
// gated-green locale ends the run with its localized files on disk carrying the
// translation.
//
// What it must NOT do is rewrite them from a store that holds no target for the
// locale. The convergence pass writes the target files itself, so on this path
// the store can legitimately hold nothing; materializing from it then wrote the
// SOURCE text over every translation the pass had just produced, and a test that
// only stat'd the files called it a success.
func TestUp_MaterializeOnConverge(t *testing.T) {
	a := processOnlyApp(t)
	recipe, root := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": gate.Threshold{Pct: 100}})
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	proj.Defaults.Materialize = project.MaterializeOnConverge
	require.NoError(t, project.Save(recipe, proj))

	out, err := runUp(t, a, recipe)
	require.NoError(t, err, out)
	assert.Contains(t, out, "Up to date", out)
	for _, f := range []string{"a.json", "b.json"} {
		body, rerr := os.ReadFile(filepath.Join(root, "src/locales/nb-NO", f))
		require.NoError(t, rerr)
		assert.NotContains(t, string(body), "Hello, world.",
			"%s must hold the pseudo-translation, not the source it was written over", f)
	}
}

// TestUp_MaterializeFlagForces: --materialize forces the post-loop write even
// when the recipe policy is manual, and, like the policy, writes what the store
// holds rather than source fallback over the run's own output.
func TestUp_MaterializeFlagForces(t *testing.T) {
	a := processOnlyApp(t)
	recipe, root := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": gate.Threshold{Pct: 100}})

	out, err := runUp(t, a, recipe, "--materialize")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Up to date", out)
	body, rerr := os.ReadFile(filepath.Join(root, "src/locales/nb-NO", "a.json"))
	require.NoError(t, rerr)
	assert.NotContains(t, string(body), "Hello, world.")
}

// TestUp_MaterializeSkipsParkedLocale: a locale short of its gate (parked)
// does not materialize: its content isn't at the bar yet.
//
// The assertion that matters is the second one. Reading the run's own report
// only asks whether the gate was consulted; #1936 is that it was consulted after
// the pass had already written the files, so the report said withheld while the
// unreviewed draft sat in the tree a site build globs. What a consumer sees is
// the filesystem, so that is what this asks.
func TestUp_MaterializeSkipsParkedLocale(t *testing.T) {
	a := processOnlyApp(t)
	recipe, root := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"established": gate.Threshold{Pct: 100}})

	out, err := runUp(t, a, recipe, "--materialize")
	require.NoError(t, err, out)
	assert.Contains(t, out, "waiting for review", out)
	assert.NotContains(t, out, "Materialized", "a parked locale must not materialize")

	for _, f := range []string{"a.json", "b.json"} {
		_, serr := os.Stat(filepath.Join(root, "src/locales/nb-NO", f))
		assert.True(t, os.IsNotExist(serr),
			"%s: the gate says withheld, so nothing that reads target files may find one", f)
	}
}

// TestRun_BareRunErrors: `kapi run` takes a flow name only; the bare form
// errors and points at `kapi up` (hard cutover; run never converges).
func TestRun_BareRunErrors(t *testing.T) {
	a := processOnlyApp(t)
	recipe, _ := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": {Pct: 100}})

	cmd := NewRunCmd(a)
	cmd.SetArgs([]string{"--project", recipe})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	err := cmd.Execute()
	require.Error(t, err, "bare run must not converge")
	assert.Contains(t, err.Error(), "kapi up")
}

// TestUp_FirstRunInlineWizard: a provider-less `kapi up` on a TTY runs the
// compact provider wizard inline, persists the choice, and then continues the
// original command to convergence.
func TestUp_FirstRunInlineWizard(t *testing.T) {
	a := demoProviderApp(t)
	a.Config.Set(config.KeyAIProvider, "")
	det := AIDetection{}
	wiz, _, saved, _ := fakeSetupIO("", det)
	wiz.Prompter = &scriptedPrompter{pick: indexOfProvider(t, BuildAISetupChoices(det), "demo")}
	a.AISetupIOOverride = &wiz
	recipe, root := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": {Pct: 100}})

	proj, err := project.Load(recipe)
	require.NoError(t, err)
	proj.Defaults.Flow = ""
	require.NoError(t, project.Save(recipe, proj))

	out, err := runUp(t, a, recipe)
	require.NoError(t, err, out)

	// The wizard persisted the pick…
	assert.Equal(t, "demo", saved[config.KeyAIProvider])
	// …and the original command continued to run the loop.
	_, rerr := os.Stat(filepath.Join(root, "src/locales/nb-NO", "a.json"))
	require.NoError(t, rerr, "up must continue after the inline wizard")
	assert.Contains(t, out, "Up to date")
}

// TestUp_ConfiguredSkipsWizard: with a provider already configured the wizard
// never engages (no prompts in output).
func TestUp_ConfiguredSkipsWizard(t *testing.T) {
	a := demoProviderApp(t)
	wiz := AISetupIO{
		IsTTY:  func() bool { return true },
		Detect: func(context.Context) AIDetection { return AIDetection{DefaultProvider: "demo"} },
	}
	a.AISetupIOOverride = &wiz
	recipe, _ := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": {Pct: 100}})

	proj, err := project.Load(recipe)
	require.NoError(t, err)
	proj.Defaults.Flow = ""
	require.NoError(t, project.Save(recipe, proj))

	out, err := runUp(t, a, recipe)
	require.NoError(t, err, out)
	assert.NotContains(t, out, "No AI provider is configured")
}

// isolateAI removes provider keys and AI defaults from the environment
// (clearAIEnv, context_suggest_test.go) and isolates the credential store, so
// nothing on the developer's machine resolves a key.
func isolateAI(t *testing.T) {
	t.Helper()
	clearAIEnv(t)
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
}

// namedProviderApp is an app with a stored default for another provider, on
// a terminal or off one. The wizard must never open: the stored default
// never overrides a provider the recipe names.
func namedProviderApp(t *testing.T, tty bool) *App {
	t.Helper()
	a := processOnlyApp(t)
	a.Config = config.NewAppConfig()
	a.Config.Set(config.KeyAIProvider, "ollama")
	a.Config.Set(config.KeyAIModel, "llama3.2:3b")
	a.AISetupIOOverride = &AISetupIO{IsTTY: func() bool { return tty }, Detect: func(context.Context) AIDetection {
		t.Fatal("the wizard opened for a provider the recipe names")
		return AIDetection{}
	}}
	// Credentials resolve as in the kapi binary, from an empty store, so a
	// step whose key is missing fails to resolve and never reaches a provider.
	a.Credentials = credentials.NewStore(filepath.Join(t.TempDir(), "credentials.json"))
	a.ToolReg.SetConfigPreprocessor(func(toolName string, requires []string, cfg map[string]any) (map[string]any, error) {
		cfg = ApplyAIDefaults(a.Config, toolName, requires, cfg)
		return credentials.ResolveCredentials(a.Credentials, toolName, requires, cfg)
	})
	return a
}

func nameProvider(t *testing.T, recipe, provider string) {
	t.Helper()
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	proj.Defaults.Flow = ""
	proj.Defaults.Tools = map[string]map[string]any{"translate": {"provider": provider}}
	require.NoError(t, project.Save(recipe, proj))
}

// TestUp_NamedProviderWithoutKey: a recipe that names a provider with no key
// refuses before the run starts when the run has work for it, and runs when
// it has none, on a terminal and off one alike.
func TestUp_NamedProviderWithoutKey(t *testing.T) {
	for _, tty := range []bool{true, false} {
		mode := map[bool]string{true: "terminal", false: "no terminal"}[tty]

		t.Run(mode+": work to translate refuses before the run", func(t *testing.T) {
			isolateAI(t)
			recipe, root := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": {Pct: 100}})
			nameProvider(t, recipe, "anthropic")

			out, err := runUp(t, namedProviderApp(t, tty), recipe)
			require.Error(t, err, out)
			assert.Contains(t, err.Error(), `no saved credentials found for provider "anthropic"`)
			assert.Contains(t, err.Error(), "ANTHROPIC_API_KEY")
			assert.Contains(t, AdviseAPIKey(NewUpCmd(processOnlyApp(t)), err).Error(), "or pass --api-key",
				"kapi up reads --api-key, so its advice names it")
			_, statErr := os.Stat(filepath.Join(root, "src/locales/nb-NO", "a.json"))
			assert.True(t, os.IsNotExist(statErr), "the run must not start")
		})

		t.Run(mode+": up to date runs without the key", func(t *testing.T) {
			isolateAI(t)
			recipe, _ := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": {Pct: 100}})
			nameProvider(t, recipe, "demo")
			out, err := runUp(t, demoProviderApp(t), recipe)
			require.NoError(t, err, out)

			// A teammate's recipe now names a provider this person has no
			// key for; nothing is left to translate.
			nameProvider(t, recipe, "anthropic")
			out, err = runUp(t, namedProviderApp(t, tty), recipe)
			require.NoError(t, err, out)
			assert.Contains(t, out, "Up to date")
		})
	}
}

// TestUp_NoProviderOffATerminal: with no provider set up anywhere, nobody can
// choose one off a terminal, so the run stops with the advice once and writes
// nothing. A project that is up to date runs.
func TestUp_NoProviderOffATerminal(t *testing.T) {
	app := func(t *testing.T) *App {
		a := namedProviderApp(t, false)
		a.Config = config.NewAppConfig()
		return a
	}
	isolateAI(t)
	recipe, root := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": {Pct: 100}})
	nameProvider(t, recipe, "")

	out, err := runUp(t, app(t), recipe)
	require.Error(t, err, out)
	require.EqualError(t, err, `no saved credentials found for provider "anthropic" (the default); save one with 'kapi credentials add' or set ANTHROPIC_API_KEY, or choose another with 'kapi models default'`)
	assert.NotContains(t, out, "pass 1")
	_, statErr := os.Stat(filepath.Join(root, "src/locales/nb-NO", "a.json"))
	assert.True(t, os.IsNotExist(statErr), "the run must not start")

	out, err = runUp(t, demoProviderApp(t), recipe)
	require.NoError(t, err, out)
	out, err = runUp(t, app(t), recipe)
	require.NoError(t, err, out)
	assert.Contains(t, out, "Up to date")
}

// The browser build gives every AI step the demo provider in the tool-config preprocessor,
// so a run needs no provider and no key there, whatever the project names.
func TestUp_KeylessAIRunsWithoutAProvider(t *testing.T) {
	for _, provider := range []string{"", "anthropic"} {
		t.Run("provider "+strconv.Quote(provider), func(t *testing.T) {
			isolateAI(t)
			recipe, root := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": {Pct: 100}})
			nameProvider(t, recipe, provider)
			a := namedProviderApp(t, false)
			a.Config = config.NewAppConfig()
			a.KeylessAI = true
			a.ToolReg.SetConfigPreprocessor(func(_ string, _ []string, cfg map[string]any) (map[string]any, error) {
				cfg = maps.Clone(cfg)
				if cfg == nil {
					cfg = map[string]any{}
				}
				cfg["provider"] = "demo"
				return cfg, nil
			})

			out, err := runUp(t, a, recipe)
			require.NoError(t, err, out)
			assert.FileExists(t, filepath.Join(root, "src/locales/nb-NO", "a.json"))
		})
	}
}

func TestUp_ProviderIndependentRunsSkipSetup(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*project.KapiProject)
		flags  []string
	}{
		{name: "local flow"},
		{name: "no target paths", change: func(p *project.KapiProject) {
			p.Defaults.Flow = ""
			p.Collections[0].Target = ""
		}},
		{name: "recycle only", flags: []string{"--recycle-only"}, change: func(p *project.KapiProject) { p.Defaults.Flow = "" }},
		{name: "rules mode", change: func(p *project.KapiProject) {
			p.Flows[p.Defaults.Flow].Steps = append(p.Flows[p.Defaults.Flow].Steps, flow.FlowStep{Tool: "qa", Config: map[string]any{"mode": "rules"}})
		}},
		{name: "recipe provider", change: func(p *project.KapiProject) {
			p.Defaults.Flow = ""
			p.Defaults.Tools = map[string]map[string]any{"translate": {"provider": "demo"}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := processOnlyApp(t)
			a.AISetupIOOverride = &AISetupIO{IsTTY: func() bool { return true }, Detect: func(context.Context) AIDetection {
				t.Fatal("run requested model setup")
				return AIDetection{}
			}}
			recipe, _ := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": {Pct: 100}})
			if tc.change != nil {
				proj, err := project.Load(recipe)
				require.NoError(t, err)
				tc.change(proj)
				require.NoError(t, project.Save(recipe, proj))
			}
			out, err := runUp(t, a, recipe, tc.flags...)
			require.NoError(t, err, out)
		})
	}
}

// TestUp_RecycledOnlyRunNeedsNoKey: a run the content memory answers
// completely builds its translate step without the missing key and never
// calls the provider, so it writes the target and exits 0, on a terminal and
// off one. The plan's "0 AI" and the run agree.
func TestUp_RecycledOnlyRunNeedsNoKey(t *testing.T) {
	for _, tty := range []bool{true, false} {
		mode := map[bool]string{true: "terminal", false: "no terminal"}[tty]
		t.Run(mode, func(t *testing.T) {
			isolateAI(t)
			recipe, root := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": {Pct: 100}})
			target := writeCommittedTargets(t, root)
			want, err := os.ReadFile(target)
			require.NoError(t, err)
			// The first run reads the committed targets into the content
			// memory; then one target goes missing.
			nameProvider(t, recipe, "demo")
			out, err := runUp(t, demoProviderApp(t), recipe)
			require.NoError(t, err, out)
			require.NoError(t, os.Remove(target))

			nameProvider(t, recipe, "anthropic")
			out, err = runUp(t, namedProviderApp(t, tty), recipe)
			require.NoError(t, err, out)
			got, err := os.ReadFile(target)
			require.NoError(t, err, "the recycled target is written")
			assert.Equal(t, string(want), string(got))
		})
	}
}

// TestUp_KeyAlwaysNeededStepRefusesBeforeThePass: an AI check that names a
// provider with no key calls that provider for every unit of a pass, recycled
// or not, so a run with any pass refuses before pass 1 writes anything.
func TestUp_KeyAlwaysNeededStepRefusesBeforeThePass(t *testing.T) {
	for _, tty := range []bool{true, false} {
		mode := map[bool]string{true: "terminal", false: "no terminal"}[tty]
		t.Run(mode, func(t *testing.T) {
			isolateAI(t)
			recipe, root := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": {Pct: 100}})
			target := writeCommittedTargets(t, root)
			nameProvider(t, recipe, "demo")
			out, err := runUp(t, demoProviderApp(t), recipe)
			require.NoError(t, err, out)
			require.NoError(t, os.Remove(target))

			proj, err := project.Load(recipe)
			require.NoError(t, err)
			proj.Defaults.Flow = "checked"
			proj.Flows["checked"] = &flow.StepsSpec{Steps: []flow.FlowStep{
				{Tool: "recycle"},
				{Tool: "translate", Config: map[string]any{"provider": "demo", "skip_matched": true}},
				{Tool: "qa", Config: map[string]any{"mode": "ai", "provider": "anthropic"}},
			}}
			require.NoError(t, project.Save(recipe, proj))

			out, err = runUp(t, namedProviderApp(t, tty), recipe)
			require.Error(t, err, out)
			assert.Contains(t, err.Error(), `no saved credentials found for provider "anthropic"`)
			_, statErr := os.Stat(target)
			assert.True(t, os.IsNotExist(statErr), "pass 1 writes nothing")
		})
	}
}

// writeCommittedTargets writes Norwegian targets for the fixture's two
// source files, as a project that already holds its translations, and
// returns the path of one of them.
func writeCommittedTargets(t *testing.T, root string) string {
	t.Helper()
	dir := filepath.Join(root, "src/locales/nb-NO")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.json"), []byte(`{"greeting":"Hei, verden."}`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "b.json"), []byte(`{"farewell":"Ha det."}`), 0o644))
	return filepath.Join(dir, "a.json")
}

// TestUp_ProviderFlagOverAPresetWithoutKey: `kapi up --provider demo` in a
// project whose preset names a provider with no key needs nothing, on a
// terminal and off one. A step that names its own provider keeps it, so its
// missing key still refuses.
func TestUp_ProviderFlagOverAPresetWithoutKey(t *testing.T) {
	for _, tty := range []bool{true, false} {
		mode := map[bool]string{true: "terminal", false: "no terminal"}[tty]

		t.Run(mode+": the flag wins over the preset", func(t *testing.T) {
			isolateAI(t)
			recipe, root := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": {Pct: 100}})
			nameProvider(t, recipe, "anthropic")
			out, err := runUp(t, namedProviderApp(t, tty), recipe, "--provider", "demo")
			require.NoError(t, err, out)
			_, statErr := os.Stat(filepath.Join(root, "src/locales/nb-NO", "a.json"))
			require.NoError(t, statErr, "the run translated with the demo provider")
		})

		t.Run(mode+": a step's own provider keeps its missing key", func(t *testing.T) {
			isolateAI(t)
			recipe, root := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": {Pct: 100}})
			proj, err := project.Load(recipe)
			require.NoError(t, err)
			proj.Defaults.Flow = "own"
			proj.Flows["own"] = &flow.StepsSpec{Steps: []flow.FlowStep{
				{Tool: "translate", Config: map[string]any{"provider": "anthropic"}},
			}}
			require.NoError(t, project.Save(recipe, proj))

			out, err := runUp(t, namedProviderApp(t, tty), recipe, "--provider", "demo")
			require.Error(t, err, out)
			assert.Contains(t, err.Error(), `no saved credentials found for provider "anthropic"`)
			_, statErr := os.Stat(filepath.Join(root, "src/locales/nb-NO", "a.json"))
			assert.True(t, os.IsNotExist(statErr), "the run must not start")
		})
	}
}

// recycledProject is a converged project whose content memory answers both
// source files, with its targets removed and a recipe flow `draft` that
// recycles, then translates on a provider with no key. It returns the recipe,
// the target directory and the source directory.
func recycledProject(t *testing.T) (recipe, targetDir, srcDir string) {
	t.Helper()
	isolateAI(t)
	recipe, root := convergeFixture(t, []model.LocaleID{"nb-NO"}, gate.Gate{"translated": {Pct: 100}})
	writeCommittedTargets(t, root)
	nameProvider(t, recipe, "demo")
	out, err := runUp(t, demoProviderApp(t), recipe)
	require.NoError(t, err, out)
	targetDir = filepath.Join(root, "src/locales/nb-NO")
	require.NoError(t, os.RemoveAll(targetDir))

	proj, err := project.Load(recipe)
	require.NoError(t, err)
	proj.Flows["draft"] = &flow.StepsSpec{Steps: []flow.FlowStep{
		{Tool: "recycle"},
		{Tool: "translate", Config: map[string]any{"provider": "anthropic", "skip_matched": true}},
	}}
	require.NoError(t, project.Save(recipe, proj))
	return recipe, targetDir, filepath.Join(root, "src/locales/en")
}

// TestRun_MissingKeyRefusesBeforeAnyFileIsWritten: `kapi run` writes each
// file as it finishes it, so a provider the run calls with no key refuses
// before the first file, never after some are done.
func TestRun_MissingKeyRefusesBeforeAnyFileIsWritten(t *testing.T) {
	recipe, targetDir, srcDir := recycledProject(t)
	// b.json now holds a sentence the content memory has never seen.
	require.NoError(t, os.WriteFile(filepath.Join(srcDir, "b.json"), []byte(`{"farewell":"See you tomorrow."}`), 0o644))

	out, err := runRunCmd(t, namedProviderApp(t, false), recipe, "draft")
	require.Error(t, err, out)
	assert.Contains(t, err.Error(), `no saved credentials found for provider "anthropic"`)
	_, statErr := os.Stat(filepath.Join(targetDir, "a.json"))
	assert.True(t, os.IsNotExist(statErr), "a.json was written before the run refused")
}

// TestRun_RecycledOnlyRunNeedsNoKey: when the content memory answers every
// unit, the translate step is never called, so the run needs no key.
func TestRun_RecycledOnlyRunNeedsNoKey(t *testing.T) {
	recipe, targetDir, _ := recycledProject(t)
	out, err := runRunCmd(t, namedProviderApp(t, false), recipe, "draft")
	require.NoError(t, err, out)
	for _, f := range []string{"a.json", "b.json"} {
		_, statErr := os.Stat(filepath.Join(targetDir, f))
		require.NoError(t, statErr, f)
	}
}

// TestTranslate_MissingKeyRefusesBeforeAnyFileIsWritten: `kapi translate`
// over named files cannot be planned, so a missing key refuses before the
// first file.
func TestTranslate_MissingKeyRefusesBeforeAnyFileIsWritten(t *testing.T) {
	recipe, _, srcDir := recycledProject(t)
	// b.json now holds a sentence nothing has translated.
	require.NoError(t, os.WriteFile(filepath.Join(srcDir, "b.json"), []byte(`{"farewell":"See you tomorrow."}`), 0o644))
	outDir := t.TempDir()
	cmd := NewTranslateCmd(namedProviderApp(t, false))
	cmd.SetArgs([]string{
		filepath.Join(srcDir, "a.json"), filepath.Join(srcDir, "b.json"),
		"--project", recipe, "--target-lang", "nb-NO", "--provider", "anthropic",
		"-o", filepath.Join(outDir, "{name}_{lang}.{ext}"),
	})
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	err := cmd.Execute()
	require.Error(t, err, buf.String())
	assert.Contains(t, err.Error(), `no saved credentials found for provider "anthropic"`)
	entries, rerr := os.ReadDir(outDir)
	require.NoError(t, rerr)
	assert.Empty(t, entries, "a file was written before the run refused")
}
