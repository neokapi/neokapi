package host

import (
	"bytes"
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

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// parsedTexts are parses of the kniv-v8-small-en model, a word per
// form/lemma/tag/head/relation, by the text that the plugin receives.
var parsedTexts = map[string]string{
	"CODE says which language it is in.":     "CODE/code/NOUN/1/nsubj says/say/VERB/-1/root which/which/DET/3/det language/language/NOUN/1/ccomp it/it/PRON/3/nsubj is/be/AUX/3/cop in/in/ADP/3/case ././PUNCT/1/punct",
	"The rule reads the text and decides.":   "The/the/DET/1/det rule/rule/NOUN/2/nsubj reads/read/VERB/-1/root the/the/DET/4/det text/text/NOUN/2/obj and/and/CCONJ/6/cc decides/decide/VERB/2/conj ././PUNCT/2/punct",
	"The reviewer says it.":                  "The/the/DET/1/det reviewer/reviewer/NOUN/2/nsubj says/say/VERB/-1/root it/it/PRON/2/obj ././PUNCT/2/punct",
	"The file says it, and the page agrees.": "The/the/DET/1/det file/file/NOUN/2/nsubj says/say/VERB/-1/root it/it/PRON/2/obj ,/,/PUNCT/8/punct and/and/CCONJ/8/cc the/the/DET/7/det page/page/NOUN/8/nsubj agrees/agree/VERB/2/conj ././PUNCT/2/punct",
	"The clients pay.":                       "The/the/DET/1/det clients/client/NOUN/2/nsubj pay/pay/VERB/-1/root ././PUNCT/2/punct",
	"We leverage the data.":                  "We/we/PRON/1/nsubj leverage/leverage/VERB/-1/root the/the/DET/3/det data/data/NOUN/1/obj ././PUNCT/1/punct",
	"This gives us leverage.":                "This/this/PRON/1/nsubj gives/give/VERB/-1/root us/we/PRON/1/iobj leverage/leverage/NOUN/1/obj ././PUNCT/1/punct",
	"Our patrons pay.":                       "Our/our/PRON/1/nmod:poss patrons/patron/NOUN/2/nsubj pay/pay/VERB/-1/root ././PUNCT/2/punct",
}

// fakeGrammar is the plugin with fixed parses. Like the plugin process, it takes
// one request at a time, because the files of a run are checked in parallel.
type fakeGrammar struct {
	mu sync.Mutex
	// started, stopped and texts count the starts, the stops and the texts that
	// the plugin received.
	started, stopped int
	texts            []string
	// missing is why the plugin cannot run, and err the error of each parse.
	missing string
	err     error
	key     string
}

func (f *fakeGrammar) parse(texts []string, model string) ([][]check.GrammarWord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.texts = append(f.texts, texts...)
	if f.err != nil {
		return nil, f.err
	}
	if model != "parser" {
		return nil, fmt.Errorf("unknown model %q", model)
	}
	out := make([][]check.GrammarWord, len(texts))
	for i, text := range texts {
		parse, ok := parsedTexts[text]
		if !ok {
			return nil, fmt.Errorf("no parse for %q", text)
		}
		at := 0
		for token := range strings.FieldsSeq(parse) {
			w := strings.Split(token, "/")
			head, err := strconv.Atoi(w[3])
			if err != nil {
				return nil, err
			}
			start := at + strings.Index(text[at:], w[0])
			at = start + len(w[0])
			out[i] = append(out[i], check.GrammarWord{Start: start, End: at, Lemma: w[1], Tag: w[2], Head: head, Relation: w[4]})
		}
	}
	return out, nil
}

// useFakeGrammar replaces the installed plugin.
func useFakeGrammar(t *testing.T) *fakeGrammar {
	t.Helper()
	f := &fakeGrammar{key: "1"}
	real := findGrammarParser
	t.Cleanup(func() { findGrammarParser = real })
	findGrammarParser = func() grammarParser {
		return grammarParser{version: "1", model: "parser", key: f.key, missing: f.missing, start: func(context.Context) (grammarTransport, func(), error) {
			f.started++
			return f, func() { f.stopped++ }, nil
		}}
	}
	return f
}

const grammarOn = "  wording:\n    grammar: true\n"

// checkGrammarProject checks a project, with `--grammar` when asked is set.
func checkGrammarProject(t *testing.T, root string, asked bool) (check.Report, error) {
	t.Helper()
	cmd := executionCommand(t)
	cmd.Flags().String(projectFlagName, filepath.Join(root, "kapi.yaml"), "")
	cmd.Flags().Bool("grammar", asked, "")
	return (&App{}).ComputeCheck(cmd, nil)
}

func familyFindings(report check.Report, family string) []check.Diagnostic {
	var out []check.Diagnostic
	for _, d := range report.Findings {
		if d.Check == family {
			out = append(out, d)
		}
	}
	return out
}

func TestGrammarCheckIsOffByDefault(t *testing.T) {
	f := useFakeGrammar(t)
	report, err := checkGrammarProject(t, wordingProject(t, "en", "", "The rule reads the text and decides.\n"), false)
	require.NoError(t, err)
	assert.Zero(t, f.started)
	assert.Empty(t, familyFindings(report, check.FamilyGrammar))
	assert.NotContains(t, fmt.Sprint(report.Execution.Analyzers), check.FamilyGrammar)
}

func TestGrammarCheckReportsAndNeverFails(t *testing.T) {
	for name, tc := range map[string]struct {
		settings string
		asked    bool
	}{
		"the flag":                             {"", true},
		"the flag, with the wording check off": {"  wording:\n    off: true\n    grammar: true\n", true},
		"the key":                              {grammarOn, false},
		"the key, with wording findings that fail": {"  wording:\n    grammar: true\n    fails: true\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			f := useFakeGrammar(t)
			report, err := checkGrammarProject(t, wordingProject(t, "en", tc.settings, "The rule reads the text and decides.\n\nThe reviewer says it.\n\nOther text.\n"), tc.asked)
			require.NoError(t, err)
			findings := familyFindings(report, check.FamilyGrammar)
			require.Len(t, findings, 1)
			assert.Equal(t, "grammar.thing-as-person", findings[0].Rule)
			assert.Equal(t, `"The rule reads the text and decides" describes a thing as a person`, findings[0].Message)
			assert.Equal(t, "decides", findings[0].Location.Snippet)
			assert.False(t, findings[0].Fails)
			assert.Equal(t, check.VerdictPassed, report.Verdict)
			run := analyzerRun(t, report, check.FamilyGrammar)
			assert.Equal(t, check.AnalyzerFindings, run.Status)
			assert.Equal(t, check.CanaryCaught, run.Canary.Status)
			assert.Equal(t, 1, f.started)
			assert.Equal(t, 1, f.stopped)
			assert.NotContains(t, f.texts, "Other text.", "a text without one of the verbs needs no parse")
		})
	}
}

// The length counts before a placeholder becomes one word, so the long text is
// left out before the rule looks for the placeholders in it.
func TestGrammarCheckLeavesOutALongText(t *testing.T) {
	f := useFakeGrammar(t)
	long := "The rule reads {" + strings.Repeat("a", maxGrammarText) + "} and decides."
	report, err := checkGrammarProject(t, wordingProject(t, "en", grammarOn, long+"\n\nThe rule reads the text and decides.\n"), false)
	require.NoError(t, err)
	assert.NotContains(t, f.texts, "The rule reads CODE and decides.")
	assert.Contains(t, f.texts, "The rule reads the text and decides.")
	assert.Len(t, familyFindings(report, check.FamilyGrammar), 1)
}

func TestGrammarCheckIsOffWithTheWordingCheck(t *testing.T) {
	f := useFakeGrammar(t)
	_, err := checkGrammarProject(t, wordingProject(t, "en", "  wording:\n    off: true\n    grammar: true\n", "The rule reads the text and decides.\n"), false)
	require.NoError(t, err)
	assert.Zero(t, f.started)
}

func TestGrammarCheckLeavesOneFindingForOnePlace(t *testing.T) {
	useFakeGrammar(t)
	report, err := checkGrammarProject(t, wordingProject(t, "en", grammarOn, "The file says it, and the page agrees.\n\nThe rule reads the text and decides.\n"), false)
	require.NoError(t, err)
	wording := familyFindings(report, check.FamilyWording)
	require.Len(t, wording, 1)
	assert.Equal(t, "says", wording[0].Location.Snippet)
	grammar := familyFindings(report, check.FamilyGrammar)
	require.Len(t, grammar, 1)
	assert.Equal(t, "decides", grammar[0].Location.Snippet)
	assert.Equal(t, 1, analyzerRun(t, report, check.FamilyGrammar).Findings)
}

func TestGrammarCheckThatCannotRun(t *testing.T) {
	const page = "The rule reads the text and decides.\n"
	for name, tc := range map[string]struct {
		missing string
		err     error
		reason  string
	}{
		"not installed":          {"its model is not installed; download it with `kapi models pull check/parser`", nil, "download it with `kapi models pull check/parser`"},
		"an error of the plugin": {"", errors.New("no such file"), "no such file"},
	} {
		t.Run(name, func(t *testing.T) {
			f := useFakeGrammar(t)
			f.missing, f.err = tc.missing, tc.err

			_, err := checkGrammarProject(t, wordingProject(t, "en", grammarOn, page), true)
			require.ErrorContains(t, err, tc.reason, "a run that asks for the check fails")

			root := wordingProject(t, "en", grammarOn, page)
			plain, err := checkGrammarProject(t, wordingProject(t, "en", "", page), false)
			require.NoError(t, err)
			for range 2 {
				report, err := checkGrammarProject(t, root, false)
				require.NoError(t, err)
				assert.Equal(t, plain.Verdict, report.Verdict)
				assert.Empty(t, familyFindings(report, check.FamilyGrammar))
				run := analyzerRun(t, report, check.FamilyGrammar)
				assert.Equal(t, check.AnalyzerDidNotRun, run.Status)
				assert.False(t, run.Required)
				assert.Contains(t, run.Reason, tc.reason)
				var text bytes.Buffer
				writeCoverage(&text, report.Execution.Analyzers)
				assert.Contains(t, text.String(), "requested and not run: grammar (")
			}

			f.missing, f.err, f.key = "", nil, "2"
			if tc.missing == "" {
				f.key = "1"
			}
			report, err := checkGrammarProject(t, root, false)
			require.NoError(t, err)
			assert.Len(t, familyFindings(report, check.FamilyGrammar), 1, "the next run has no stale result")
		})
	}
}

func TestGrammarCheckReadsEnglishOnly(t *testing.T) {
	f := useFakeGrammar(t)
	report, err := checkGrammarProject(t, wordingProject(t, "nb", grammarOn, "The rule reads the text and decides.\n"), false)
	require.NoError(t, err)
	assert.Zero(t, f.started)
	assert.Equal(t, check.AnalyzerUnsupported, analyzerRun(t, report, check.FamilyGrammar).Status)
	assert.Equal(t, check.VerdictPassed, report.Verdict)
}

func TestGrammarCheckKeepsParses(t *testing.T) {
	f := useFakeGrammar(t)
	page := "The rule reads the text and decides.\n\nThe reviewer says it.\n"
	root := wordingProject(t, "en", grammarOn, page)
	run := func() []check.Diagnostic {
		f.started, f.texts = 0, nil
		report, err := checkGrammarProject(t, root, false)
		require.NoError(t, err)
		return familyFindings(report, check.FamilyGrammar)
	}
	first := run()
	assert.Equal(t, 1, f.started)
	assert.Len(t, f.texts, 3, "two texts and the canary")

	assert.Equal(t, first, run())
	assert.Zero(t, f.started, "nothing changed")

	guide := filepath.Join(root, "docs", "guide.md")
	require.NoError(t, os.WriteFile(guide, []byte(page+"\nMore text.\n"), 0o600))
	assert.Len(t, run(), 1)
	assert.Zero(t, f.started, "each text with a verb has a parse")

	require.NoError(t, os.WriteFile(guide, []byte(page+"\nThe file says it, and the page agrees.\n"), 0o600))
	run()
	assert.Equal(t, []string{"The file says it, and the page agrees."}, f.texts)

	cmd := executionCommand(t)
	cmd.Flags().String(projectFlagName, filepath.Join(root, "kapi.yaml"), "")
	f.started = 0
	_, err := (&App{}).ComputeCheck(cmd, []string{guide})
	require.NoError(t, err)
	assert.Zero(t, f.started, "a check of one file reads the same parses")

	f.key = "2"
	run()
	assert.Len(t, f.texts, 4, "another version of the parser parses each text again")
}

func TestGrammarParsesOutsideAProject(t *testing.T) {
	f := useFakeGrammar(t)
	g, err := newGrammarCheck(t.Context(), true, project.WordingDefaults{}, "", "en")
	require.NoError(t, err)
	b := &model.Block{ID: "b", Translatable: true}
	b.SetSourceText("The rule reads the text and decides.")
	found, canary, reason, err := g.check([]*model.Block{b}, check.WordingOptions{}, nil, fileParses{})
	require.NoError(t, err)
	assert.Empty(t, reason)
	assert.Equal(t, check.CanaryCaught, canary.Status)
	assert.Len(t, found[0], 1)
	g.close()
	assert.Equal(t, 1, f.stopped)
}

// The Overview and a check of the whole project are served from a snapshot. The
// snapshot depends on the plugin and its model, and never has the result of a
// run that the plugin stopped.
func TestGrammarCheckInTheProjectSnapshot(t *testing.T) {
	f := useFakeGrammar(t)
	f.missing = "not installed"
	root, newApp := lookCacheProject(t)
	writeRel(t, root, "docs/berths.json", `{"title":"Berths","intro":"The rule reads the text and decides."}`)
	recipe := strings.Replace(lookCacheRecipe, "defaults:\n", "defaults:\n"+grammarOn, 1)
	require.Contains(t, recipe, grammarOn)
	writeRel(t, root, "kapi.yaml", recipe)
	findings := func() (n int, served bool) {
		ageTree(t)
		before := projectSnapshotServed.Load()
		look, _, _, _ := lookOnce(t, newApp, root, true)
		return look.Findings, projectSnapshotServed.Load() > before
	}
	findings() // makes the stores, which are an input of the snapshot
	without, _ := findings()
	n, served := findings()
	assert.Equal(t, without, n)
	assert.True(t, served)

	f.missing, f.err = "", errors.New("no such file")
	for range 2 {
		n, served = findings()
		assert.Equal(t, without, n)
		assert.False(t, served, "a run that the plugin stopped is not kept")
	}

	f.err = nil
	n, served = findings()
	assert.Equal(t, without+1, n)
	assert.False(t, served)
	n, served = findings()
	assert.Equal(t, without+1, n)
	assert.True(t, served)
}

// `kapi check --ship` runs the rule for a project that turns it on, and what the
// rule finds, or a plugin that is not installed, leaves the gate as it is.
func TestGrammarCheckAtTheGates(t *testing.T) {
	f := useFakeGrammar(t)
	root, path := sourceShipFixture(t)
	require.NoError(t, os.WriteFile(path, []byte(`{"title":"The rule reads the text and decides.","body":"Contact our team for help."}`), 0o600))
	recipe, err := os.ReadFile(filepath.Join(root, "kapi.yaml"))
	require.NoError(t, err)
	require.Contains(t, string(recipe), "defaults:\n")
	gate := func() verifyGateResult {
		out, err := (&App{}).computeVerify(sourceShipCommand(t, root), nil)
		require.NoError(t, err)
		assert.True(t, out.Pass, "%+v", out)
		qa, ok := gateByName(out, gateChecks)
		require.True(t, ok)
		return qa
	}
	assert.NotContains(t, fmt.Sprintf("%+v", gate().Findings), "grammar.")
	assert.Zero(t, f.started)

	writeRel(t, root, "kapi.yaml", strings.Replace(string(recipe), "defaults:\n", "defaults:\n"+grammarOn, 1))
	assert.Contains(t, fmt.Sprintf("%+v", gate().Findings), "grammar.")
	assert.Equal(t, 1, f.started)
	assert.Equal(t, 1, f.stopped)

	f.missing = "not installed"
	assert.NotContains(t, fmt.Sprintf("%+v", gate().Findings), "grammar.")
}

// unlistedForms are the unlisted forms in a report with their points.
func unlistedForms(report check.Report) []string {
	var out []string
	for _, d := range familyFindings(report, check.FamilyGrammar) {
		at := ""
		if d.Point != nil && d.Point.Profile != "" {
			at = " at " + d.Point.Profile
		}
		out = append(out, d.Rule+" "+d.Location.Snippet+at)
	}
	return out
}

// clientsProject is a project whose terms forbid "client", and "patron" with its
// plural.
func clientsProject(t *testing.T, settings string) string {
	t.Helper()
	root := wordingProject(t, "en", settings, "The clients pay.\n\nOur patrons pay.\n")
	writeConceptsBundle(t, filepath.Join(root, ".kapi", "terms.json"), []termtypes.Concept{{ID: "customer", Terms: []termtypes.Term{
		{Text: "customer", Locale: "en", Status: model.TermPreferred},
		{Text: "client", Locale: "en", Status: model.TermForbidden},
		{Text: "patron", Forms: []string{"patrons"}, Locale: "en", Status: model.TermForbidden},
	}}})
	readProjectContext(t, root)
	return root
}

func TestGrammarCheckReportsUnlistedForms(t *testing.T) {
	f := useFakeGrammar(t)
	plain, err := checkGrammarProject(t, clientsProject(t, ""), false)
	require.NoError(t, err)
	assert.Empty(t, unlistedForms(plain))
	assert.Zero(t, f.started)

	root := clientsProject(t, grammarOn)
	report, err := checkGrammarProject(t, root, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"grammar.unlisted-form clients"}, unlistedForms(report))
	assert.False(t, familyFindings(report, check.FamilyGrammar)[0].Fails)
	assert.Len(t, familyFindings(report, "terms"), 1)
	assert.Len(t, familyFindings(plain, "terms"), 1)
	assert.Equal(t, plain.Verdict, report.Verdict)
	assert.NotContains(t, f.texts, "Our patrons pay.", "a text with listed forms only needs no parse")

	f.started = 0
	require.NoError(t, os.WriteFile(filepath.Join(root, "docs", "new.md"), []byte("The clients pay.\n"), 0o600))
	report, err = checkGrammarProject(t, root, false)
	require.NoError(t, err)
	assert.Len(t, unlistedForms(report), 2)
	assert.Zero(t, f.started, "the parse of the text is kept")

	f.missing, f.key = "not installed", "2"
	report, err = checkGrammarProject(t, root, false)
	require.NoError(t, err)
	assert.Empty(t, unlistedForms(report))
	assert.Equal(t, plain.Verdict, report.Verdict)
}

// The words of each point are looked for in the blocks at that point.
func TestGrammarCheckReportsUnlistedFormsAtEachPoint(t *testing.T) {
	useFakeGrammar(t)
	root := commentPointProject(t, onItem)
	recipe, err := os.ReadFile(filepath.Join(root, "kapi.yaml"))
	require.NoError(t, err)
	writeRel(t, root, "kapi.yaml", strings.Replace(string(recipe), "defaults:\n", "defaults:\n"+grammarOn, 1))
	writeRel(t, root, "config/app.yaml", "greeting: The clients pay.\nfarewell: Our patrons pay.\n")
	add := func(store, term string) {
		s, err := terms.NewSQLiteStore(namedTermStorePath(t, store))
		require.NoError(t, err)
		require.NoError(t, s.AddConcept(t.Context(), termtypes.Concept{ID: term, Terms: []termtypes.Term{{Text: term, Locale: "en", Status: model.TermForbidden}}}))
		require.NoError(t, s.Close())
	}
	add("site", "client")
	add("source", "patron")
	report, err := checkGrammarProject(t, root, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"grammar.unlisted-form clients at site"}, unlistedForms(report))
}
