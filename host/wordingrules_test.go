package host

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/neokapi/neokapi/terms/ktb"
	"github.com/neokapi/neokapi/terms/termtypes"
)

const wordedSource = `{
  "greeting": "Hello world",
  "account": "Log in at the account page.",
  "simply": "Simply open the page.",
  "wizard": "Open the wizard."
}`

// newWordedProject is newTranslateAfterProjectWith over wordedSource, with a term
// that forbids "account", an advisory one that forbids "wizard", and a voice whose
// pattern fails on "simply".
func newWordedProject(t *testing.T, level string) (*App, *EnvCommand, string) {
	t.Helper()
	isolateCheckExecution(t)
	a, cmd, recipe := newTranslateAfterProjectWith(t, level, wordedSource)
	cmd.Flags().String(projectFlagName, recipe, "")
	root := filepath.Dir(recipe)
	forbidden := func(id, text string, advisory bool) termtypes.Concept {
		return termtypes.Concept{ID: id, Advisory: advisory, Terms: []termtypes.Term{
			{Text: text, Locale: model.LocaleEnglish, Status: model.TermForbidden},
		}}
	}
	writeConceptsBundle(t, filepath.Join(root, project.RelStatePath(ktb.ConventionalName)), []termtypes.Concept{
		forbidden("c-account", "account", false), forbidden("c-wizard", "wizard", true),
	})
	writeVoiceProfile(t, root, "name: Plain\nstyle:\n  prohibited_patterns:\n    - regex: '(?i)\\bsimply\\b'\n      fails: true\n")
	readProjectContext(t, root)
	return a, cmd, recipe
}

// heldKeys is the texts the source queue holds, with what holds them.
func heldKeys(t *testing.T, a *App, recipe string) []string {
	t.Helper()
	queue, err := a.SourceQueue(t.Context(), recipe, "en")
	require.NoError(t, err)
	var keys []string
	for _, it := range queue {
		assert.True(t, it.Failing, it.Key)
		keys = append(keys, it.Key)
	}
	return keys
}

// `kapi up` drafts no text that `kapi check` fails, and the queue lists the same
// ones. A finding that only reports holds nothing. Once the words are corrected,
// the next run drafts the texts, and nobody has to release them.
func TestConverge_HoldsTheTextsTheCheckFails(t *testing.T) {
	a, cmd, recipe := newWordedProject(t, "")
	root := filepath.Dir(recipe)
	source := filepath.Join(root, "src", "en.json")

	checkCmd := executionCommand(t)
	checkCmd.Flags().String(projectFlagName, recipe, "")
	report, err := (&App{SourceLang: "en"}).ComputeCheck(checkCmd, []string{source})
	require.NoError(t, err)
	var failed []string
	for _, d := range report.Findings {
		if d.Fails {
			failed = append(failed, d.Location.Block)
		}
	}
	require.ElementsMatch(t, []string{"account", "simply"}, failed)
	require.Greater(t, len(report.Findings), len(failed), "the advisory term reports")

	out, events := runConverge(t, a, cmd, recipe)
	var log []string
	for _, ev := range events {
		log = append(log, ev.Message)
	}
	assert.Contains(t, strings.Join(log, "\n"), `src/en.json account (`)
	assert.Contains(t, strings.Join(log, "\n"), `src/en.json simply (`)
	assert.Equal(t, 2, out.BlockedOnSource)
	assert.Equal(t, 2, frTranslated(t, recipe))
	assert.ElementsMatch(t, failed, heldKeys(t, a, recipe))

	require.NoError(t, os.WriteFile(source, []byte(`{
  "greeting": "Hello world",
  "account": "Log in at the profile page.",
  "simply": "Open the page.",
  "wizard": "Open the wizard."
}`), 0o644))
	out, _ = runConverge(t, a, cmd, recipe)
	assert.Zero(t, out.BlockedOnSource)
	assert.Equal(t, 4, frTranslated(t, recipe))
	assert.Empty(t, heldKeys(t, a, recipe))
}

// recorder is a provider that keeps every request it is given and translates as
// the demo provider does.
type recorder struct {
	aiprovider.LLMProvider
	mu   *sync.Mutex
	sent *[]string
}

const recorderProvider aiprovider.ProviderID = "wording-recorder"

var (
	recorderOnce sync.Once
	recorderMu   sync.Mutex
	recorderSent []string
)

func (r recorder) keep(req any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	*r.sent = append(*r.sent, fmt.Sprintf("%v", req))
}

func (r recorder) Name() aiprovider.ProviderID { return recorderProvider }

func (r recorder) Translate(ctx context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
	r.keep(req)
	return r.LLMProvider.Translate(ctx, req)
}

func (r recorder) Chat(ctx context.Context, messages []aiprovider.Message) (*aiprovider.ChatResponse, error) {
	r.keep(messages)
	return r.LLMProvider.Chat(ctx, messages)
}

func (r recorder) ChatStructured(ctx context.Context, messages []aiprovider.Message, schema aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
	r.keep(messages)
	return r.LLMProvider.ChatStructured(ctx, messages, schema)
}

// recordingProject is a project whose provider keeps what it is sent, with the named files
// under src/, each with the two texts "<file> greets you." and "The account of
// <file>.", where "account" is a forbidden word. The flow holds texts back itself,
// so it does under kapi run what the converge loop's stage does under kapi up.
func recordingProject(t *testing.T, files ...string) (recipe string, write func(file, second string), sent func() string) {
	t.Helper()
	recorderOnce.Do(func() {
		aiprovider.RegisterProvider(aiprovider.ProviderInfo{Name: recorderProvider, Label: "Recorder", Local: true},
			func(cfg aiprovider.Config) aiprovider.LLMProvider {
				return recorder{LLMProvider: aiprovider.NewDemoProvider(cfg), mu: &recorderMu, sent: &recorderSent}
			})
	})
	isolateCheckExecution(t)
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "src"), 0o755))
	write = func(file, second string) {
		require.NoError(t, os.WriteFile(filepath.Join(root, "src", file+".json"),
			fmt.Appendf(nil, `{"%[1]s.first": "%[1]s greets you.", "%[1]s.second": "%[2]s"}`, file, second), 0o644))
	}
	for _, f := range files {
		write(f, "The account of "+f+".")
	}
	recipe = filepath.Join(root, project.RecipeFileName)
	translate := flow.FlowStep{Tool: "translate", Config: map[string]any{"provider": string(recorderProvider), "api_key": "unused"}}
	require.NoError(t, project.Save(recipe, &project.KapiProject{
		Version: project.CurrentVersion, Name: "Recorded",
		Defaults:    project.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}, Flow: "draft"},
		Collections: []project.Collection{{Name: "docs", Path: "src/*.json", Target: "out/{lang}/{name}.json"}},
		Flows: map[string]*flow.StepsSpec{
			"draft": {Steps: []flow.FlowStep{translate}},
			"ready": {Steps: []flow.FlowStep{{Tool: "translate-after"}, translate}},
		},
	}))
	writeConceptsBundle(t, filepath.Join(root, project.RelStatePath(ktb.ConventionalName)), []termtypes.Concept{
		{ID: "c-account", Terms: []termtypes.Term{{Text: "account", Locale: model.LocaleEnglish, Status: model.TermForbidden}}},
	})
	readProjectContext(t, root)
	t.Chdir(root)
	return recipe, write, func() string {
		recorderMu.Lock()
		defer recorderMu.Unlock()
		all := strings.Join(recorderSent, "\n")
		recorderSent = nil
		return all
	}
}

// The text with the forbidden word never reaches the provider, on either way a
// project's flow runs, over one file and over several read at once. The other text
// of the same file does. The corrected text goes with the next run.
func TestForbiddenWord_NeverReachesTheAI(t *testing.T) {
	ways := map[string]func(t *testing.T, recipe string) error{
		"kapi up": func(t *testing.T, recipe string) error {
			a := &App{SourceLang: "en"}
			a.InitRegistries()
			cmd := NewEnvCommand(t.Context(), "up")
			a.AddFlowRunFlags(cmd)
			cmd.Flags().String(projectFlagName, recipe, "")
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			return a.RunDefaultFlowConverge(cmd, loadRecipe(t, recipe), recipe, ConvergeOptions{MaxPasses: 1, noChecks: true})
		},
		"kapi run": func(t *testing.T, recipe string) error {
			a := &App{SourceLang: "en", Quiet: true}
			a.InitRegistries()
			return runProjectFlowCmd(t, a, "ready", recipe, "", "fr")
		},
		"kapi run, every language": func(t *testing.T, recipe string) error {
			a := &App{SourceLang: "en", Quiet: true}
			a.InitRegistries()
			return runProjectFlowCmd(t, a, "ready", recipe, "", "")
		},
		"a run of every language at once": func(t *testing.T, recipe string) error {
			a := &App{SourceLang: "en"}
			inputs, err := filepath.Glob(filepath.Join(filepath.Dir(recipe), "src", "*.json"))
			require.NoError(t, err)
			_, err = a.RunFlowAllLocales(t.Context(), FlowRunOptions{FlowName: "ready", ProjectPath: recipe, InputPaths: inputs}, nil)
			return err
		},
	}
	for name, run := range ways {
		for _, files := range [][]string{{"alpha"}, {"alpha", "bravo", "charlie", "delta"}} {
			t.Run(fmt.Sprintf("%s over %d", name, len(files)), func(t *testing.T) {
				recipe, write, sent := recordingProject(t, files...)
				require.NoError(t, run(t, recipe))
				first := sent()
				for _, f := range files {
					assert.Contains(t, first, f+" greets you.")
					assert.NotContains(t, first, "The account of "+f)
				}

				write("alpha", "The profile of alpha.")
				require.NoError(t, run(t, recipe))
				second := sent()
				assert.Contains(t, second, "The profile of alpha.")
				assert.NotContains(t, second, "The account of")
			})
		}
	}
}

// A project that waits for nothing drafts every text, whatever its words.
func TestConverge_AProjectThatWaitsForNothingHoldsNoWord(t *testing.T) {
	a, cmd, recipe := newWordedProject(t, string(model.TranslateAfterNone))
	out, _ := runConverge(t, a, cmd, recipe)
	assert.Zero(t, out.BlockedOnSource)
	assert.NotEqual(t, convergence.StallSourceNotReady, out.StallReason)
	assert.Equal(t, 4, frTranslated(t, recipe))
}

// A text whose rules cannot be read is held, and a run without the stage that
// holds texts reads no rules.
func TestSourceHoldHook_RulesThatCannotBeReadHold(t *testing.T) {
	a, _, recipe := newWordedProject(t, "")
	root := filepath.Dir(recipe)
	holds := prependTranslateAfter(&flow.StepsSpec{}, model.TranslateAfterWritten)
	ctx, cancel := context.WithCancel(t.Context())
	hook, release, err := a.sourceHoldHook(ctx, holds, loadRecipe(t, recipe), root, "en")
	require.NoError(t, err)
	defer release()
	settled := func() bool {
		b := model.NewBlock("greeting", "Hello world")
		hook(filepath.Join(root, "src", "en.json"), b)
		check.SettleSourceStatus(t.Context(), b)
		return b.SourceFailing()
	}
	assert.False(t, settled())
	cancel()
	assert.True(t, settled())

	for _, spec := range []*flow.StepsSpec{{}, prependTranslateAfter(nil, model.TranslateAfterNone)} {
		hook, release, err := a.sourceHoldHook(t.Context(), spec, loadRecipe(t, recipe), root, "en")
		require.NoError(t, err)
		release()
		assert.Nil(t, hook)
	}
}
