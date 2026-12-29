package host

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
)

const leveragePage = "We leverage the data.\n\nThis gives us leverage.\n"

// leverageConcepts forbid the verb "leverage" in a language.
func leverageConcepts(language model.LocaleID) []termtypes.Concept {
	return []termtypes.Concept{{ID: "use", Terms: []termtypes.Term{
		{Text: "use", Locale: language, Status: model.TermPreferred},
		{Text: "leverage", Locale: language, Status: model.TermForbidden, PartOfSpeech: "verb"},
	}}}
}

func leverageProject(t *testing.T, language, settings string) string {
	t.Helper()
	root := wordingProject(t, language, settings, leveragePage)
	writeConceptsBundle(t, filepath.Join(root, ".kapi", "terms.json"), leverageConcepts(model.LocaleID(language)))
	readProjectContext(t, root)
	return root
}

// usesOf are the places of a word rule in a report, with what a reader sees.
func usesOf(report check.Report) []string {
	var out []string
	for _, d := range familyFindings(report, "terms") {
		line := d.Suggestion
		if d.Fails {
			line += ", fails"
		}
		if d.Fix != nil {
			line += ", with a fix"
		}
		out = append(out, line)
	}
	return out
}

func partOfSpeechLine(report check.Report) string {
	var text bytes.Buffer
	writePartOfSpeech(&text, report.Execution.PartOfSpeech)
	return strings.TrimSpace(text.String())
}

func TestPartOfSpeechIsInformationWithoutTheGrammarCheck(t *testing.T) {
	f := useFakeGrammar(t)
	for language, settings := range map[string]string{"en": "", "nb": grammarOn} {
		report, err := checkGrammarProject(t, leverageProject(t, language, settings), false)
		require.NoError(t, err)
		assert.Equal(t, []string{`Use "use" instead, fails, with a fix`, `Use "use" instead, fails, with a fix`}, usesOf(report), language)
		assert.Equal(t, check.VerdictFailed, report.Verdict)
		assert.Nil(t, report.Execution.PartOfSpeech)
		assert.Empty(t, partOfSpeechLine(report))
	}
	assert.Zero(t, f.started)
}

func TestPartOfSpeechIsCompared(t *testing.T) {
	f := useFakeGrammar(t)
	root := leverageProject(t, "en", grammarOn)
	for range 2 { // the second run has the files from the cache
		report, err := checkGrammarProject(t, root, false)
		require.NoError(t, err)
		assert.Equal(t, []string{`Use "use" instead, with a fix`}, usesOf(report))
		assert.Equal(t, check.VerdictPassed, report.Verdict)
		assert.Equal(t, &check.PartOfSpeechRules{ReportOnly: 1, Checked: true}, report.Execution.PartOfSpeech)
		assert.Equal(t, "1 word rule has a part of speech, so it reports and never fails.", partOfSpeechLine(report))
		assert.Equal(t, 1, analyzerRun(t, report, "terms").Findings)
	}
	assert.Equal(t, 1, f.started)
	assert.Equal(t, 1, strings.Count(strings.Join(f.texts, "\n"), "We leverage the data."), "the check parses a text once")

	// Files are checked in parallel, and the count is that of the run.
	for _, name := range []string{"guide.md", "more.md", "other.md"} {
		require.NoError(t, os.WriteFile(filepath.Join(root, "docs", name), []byte(leveragePage+"\nOther text.\n"), 0o600))
	}
	f.started = 0
	report, err := checkGrammarProject(t, root, false)
	require.NoError(t, err)
	assert.Len(t, usesOf(report), 3)
	assert.Equal(t, &check.PartOfSpeechRules{ReportOnly: 1, Checked: true}, report.Execution.PartOfSpeech)
	assert.Zero(t, f.started, "the parse of a text is kept")
}

// Without the parser, a check reports each use and has the same verdict.
func TestPartOfSpeechWithoutTheParser(t *testing.T) {
	for name, broken := range map[string]func(*fakeGrammar){
		"not installed":          func(f *fakeGrammar) { f.missing = "not installed" },
		"an error of the plugin": func(f *fakeGrammar) { f.err = errors.New("no such file") },
	} {
		t.Run(name, func(t *testing.T) {
			f := useFakeGrammar(t)
			broken(f)
			root := leverageProject(t, "en", grammarOn)
			report, err := checkGrammarProject(t, root, false)
			require.NoError(t, err)
			assert.Equal(t, []string{`Use "use" instead if it is a verb here`, `Use "use" instead if it is a verb here`}, usesOf(report))
			assert.Equal(t, check.VerdictPassed, report.Verdict)
			assert.Equal(t, &check.PartOfSpeechRules{ReportOnly: 1}, report.Execution.PartOfSpeech)
			assert.Equal(t, "1 word rule has a part of speech, so it reports and never fails. The part of speech was not checked, so each use is reported.", partOfSpeechLine(report))

			_, err = checkGrammarProject(t, root, true)
			require.Error(t, err, "a run that asks for the check fails")
		})
	}
}

// The gates of `kapi check --ship`, the texts that are held back from translation and
// Review apply the rule in the same way.
func TestPartOfSpeechAtTheGates(t *testing.T) {
	useFakeGrammar(t)
	for settings, passes := range map[string]bool{"": false, grammarOn: true} {
		root, path := sourceShipFixture(t)
		require.NoError(t, os.WriteFile(path, []byte(`{"title":"We leverage the data.","body":"This gives us leverage."}`), 0o600))
		recipe, err := os.ReadFile(filepath.Join(root, "kapi.yaml"))
		require.NoError(t, err)
		writeRel(t, root, "kapi.yaml", strings.Replace(string(recipe), "defaults:\n", "defaults:\n"+settings, 1))
		writeConceptsBundle(t, filepath.Join(root, ".kapi", "terms.json"), leverageConcepts("en"))
		readProjectContext(t, root)

		out, err := (&App{}).computeVerify(sourceShipCommand(t, root), nil)
		require.NoError(t, err)
		assert.Equal(t, passes, out.Pass, "%+v", out)
		uses := 0
		for _, gate := range out.Gates {
			assert.Equal(t, passes, gate.Pass, gate.Gate)
			for _, finding := range gate.Findings {
				if strings.Contains(finding.Message, "leverage") {
					uses++
				}
			}
			if passes {
				require.NotNil(t, gate.Execution, gate.Gate)
				assert.Equal(t, &check.PartOfSpeechRules{ReportOnly: 1, Checked: true}, gate.Execution.PartOfSpeech, gate.Gate)
			}
		}
		perGate := 2
		if passes {
			perGate = 1
		}
		assert.Equal(t, perGate*len(out.Gates), uses, "%+v", out)
		var text bytes.Buffer
		require.NoError(t, out.FormatText(&text))
		assert.Equal(t, passes, strings.Contains(text.String(), "1 word rule has a part of speech"))

		rules, err := (&App{}).newWordingRules(t.Context(), filepath.Join(root, "kapi.yaml"), "en")
		require.NoError(t, err)
		b := &model.Block{ID: "b", Translatable: true}
		b.SetSourceText("We leverage the data.")
		held, err := rules.findings(t.Context(), path, b)
		rules.close()
		require.NoError(t, err)
		require.Len(t, held, 1)
		assert.Equal(t, passes, !held[0].Fails)

		a := &App{}
		b.SetTargetText("fr", "Nous exploitons les données.")
		reviewed := a.NewReviewPointResolver(bindingsCmd(t, filepath.Join(root, "kapi.yaml")), root).
			DocumentChecks(t.Context(), "content", path, "en", "fr", []*model.Block{b}).Findings(t.Context(), b)
		a.Shutdown()
		require.Len(t, reviewed, 1)
		assert.Equal(t, passes, !reviewed[0].Fails)
	}
}

// The guidance has the part of speech of a word only where no other use of the word
// fails a check: for an advisory rule, and with the grammar check on.
func TestTheGuidanceOfAPartOfSpeechFollowsTheCheck(t *testing.T) {
	useFakeGrammar(t)
	registerVenue(t)
	const asVerb, eachUse = `- use, not "leverage" as a verb`, `- use, not "leverage"`
	for _, tc := range []struct {
		name, settings string
		advisory       bool
		line           string
		fails          bool
	}{
		{name: "a rule that fails", line: eachUse, fails: true},
		{name: "a rule that fails, with the grammar check", settings: grammarOn, line: asVerb},
		{name: "an advisory rule", advisory: true, line: asVerb},
		{name: "an advisory rule, with the grammar check", advisory: true, settings: grammarOn, line: asVerb},
		{name: "a project that translates to English", settings: grammarOn + "  target_languages: [en-GB]\n", line: eachUse},
		{name: "a project on a server", settings: grammarOn + "server:\n  url: https://example.com/acme/words\n", line: eachUse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := wordingProject(t, "en", tc.settings, "This gives us leverage.\n")
			concepts := leverageConcepts("en")
			concepts[0].Advisory = tc.advisory
			writeConceptsBundle(t, filepath.Join(root, ".kapi", "terms.json"), concepts)
			readProjectContext(t, root)

			report, err := checkGrammarProject(t, root, false)
			require.NoError(t, err)
			failed := report.Verdict == check.VerdictFailed
			assert.Equal(t, tc.fails, failed, "%+v", report.Findings)

			app := &App{}
			t.Cleanup(app.Shutdown)
			answer := answerAt(t, app, root, "docs/guide.md")
			require.Len(t, answer.Rules, 1)
			line := ruleLine(answer.Rules[0], false)
			assert.Equal(t, tc.line, line)
			assert.False(t, failed && line == asVerb, "a use that fails is in no guidance")

			_, err = app.WriteRulesFiles(t.Context(), recipeOf(root))
			require.NoError(t, err)
			assert.Contains(t, rulesFilesIn(t, root)[rulesPath("")], tc.line+"\n")

			listing, err := app.ListRules(t.Context(), RulesRequest{Project: recipeOf(root)})
			require.NoError(t, err)
			for _, group := range listing.Groups {
				for _, rule := range group.Rules {
					if strings.Contains(rule.Sentence, "leverage") {
						assert.Equal(t, line == asVerb, strings.Contains(rule.Sentence, "as a verb"), rule.Sentence)
						assert.Equal(t, line == eachUse, rule.Fails)
					}
				}
			}
		})
	}
}
