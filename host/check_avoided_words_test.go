package host

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/terms/ktb"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// cartConcept is the concept of a store that uses "panier" and never "panier
// d'achat" in French, and never "basket" in English.
func cartConcept(advisory bool) termtypes.Concept {
	return termtypes.Concept{ID: "cart", Advisory: advisory, Terms: []termtypes.Term{
		{Text: "cart", Locale: "en", Status: model.TermPreferred},
		{Text: "basket", Locale: "en", Status: model.TermForbidden},
		{Text: "panier", Locale: "fr", Status: model.TermPreferred},
		{Text: "panier d'achat", Locale: "fr", Status: model.TermForbidden},
	}}
}

// writeCartProject is a project with one English text and its French
// translation, governed by concept.
func writeCartProject(t *testing.T, concept termtypes.Concept, source, target string) string {
	t.Helper()
	isolateCheckExecution(t)
	root := t.TempDir()
	writeFixtureFile(t, root, "kapi.yaml", "version: v1\nname: store\ndefaults:\n  source_language: en\n  target_languages: [fr]\n"+
		"collections:\n  - name: app\n    path: en/app.json\n    target: \"{lang}/app.json\"\n")
	writeFixtureFile(t, root, "en/app.json", `{"empty": "`+source+`"}`)
	writeFixtureFile(t, root, "fr/app.json", `{"empty": "`+target+`"}`)
	writeConceptsBundle(t, filepath.Join(root, project.RelStatePath(ktb.ConventionalName)), []termtypes.Concept{concept})
	readProjectContext(t, root)
	return root
}

// wordFound is a word-rule finding as each surface reports it.
type wordFound struct {
	message, suggestion string
	fails               bool
}

// wordsOn is what each surface that checks a translation reports on the
// translation of the project at root.
func wordsOn(t *testing.T, root string) map[string][]wordFound {
	t.Helper()
	recipe := filepath.Join(root, "kapi.yaml")
	out := map[string][]wordFound{}
	diagnostics := func(ds []check.Diagnostic) (found []wordFound) {
		for _, d := range ds {
			assert.Equal(t, "terms.vocabulary", d.Rule)
			assert.Equal(t, "empty", d.Location.Block)
			assert.Nil(t, d.Location.Anchor, "an anchor is over the original")
			assert.Nil(t, d.Fix, "a fix edits the original")
			found = append(found, wordFound{d.Message, d.Suggestion, d.Fails})
		}
		return found
	}

	run := projectCheckOf(t, root)
	require.Len(t, run.Files, 1)
	require.Len(t, run.Files[0].Targets, 1)
	out["project check"] = diagnostics(run.Files[0].Targets[0].Findings)

	cmd := executionCommand(t)
	AddProjectFlag(cmd)
	cmd.Flags().String("target", "", "")
	cmd.Flags().String("target-lang", "", "")
	for flag, value := range map[string]string{"project": recipe, "target": filepath.Join(root, "fr", "app.json"), "target-lang": "fr"} {
		require.NoError(t, cmd.Flags().Set(flag, value))
	}
	report, err := (&App{}).ComputeCheck(cmd, []string{filepath.Join(root, "en", "app.json")})
	require.NoError(t, err)
	var onTranslation []check.Diagnostic
	for _, d := range report.Findings {
		if d.Metadata["language"] == "fr" {
			onTranslation = append(onTranslation, d)
		}
	}
	out["kapi check --target"] = diagnostics(onTranslation)

	gate, governed := gateByName(shipCheck(t, root, nil), gateTerms)
	require.True(t, governed)
	for _, f := range gate.Findings {
		assert.Equal(t, "terms.vocabulary", f.Rule)
		assert.Equal(t, "fr/app.json", f.File)
		assert.Equal(t, "fr", f.Locale)
		out["ship gate"] = append(out["ship gate"], wordFound{f.Message, f.Suggestion, f.Fails})
	}

	a := &App{}
	defer a.Shutdown()
	proj, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
	require.NoError(t, err)
	units, err := a.UnitsFromProject(proj, root, "")
	require.NoError(t, err)
	require.Len(t, units, 1)
	blocks, _, err := a.bilingualBlocks(t.Context(), units[0])
	require.NoError(t, err)
	for _, f := range a.NewReviewPointResolver(bindingsCmd(t, recipe), root).
		DocumentChecks(t.Context(), units[0].Collection, units[0].SourcePath, "en", "fr", blocks).Findings(t.Context(), blocks[0]) {
		if f.Target {
			out["review"] = append(out["review"], wordFound{f.Message, f.Suggestion, f.Fails})
		}
	}
	for surface, found := range out {
		if len(found) == 0 {
			delete(out, surface)
		}
	}
	return out
}

// failingUnits is how many units the loop checks behind `kapi status` and
// `kapi up` count as failing.
func failingUnits(t *testing.T, root string) int {
	t.Helper()
	a := &App{}
	defer a.Shutdown()
	recipe := filepath.Join(root, "kapi.yaml")
	proj, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
	require.NoError(t, err)
	units, err := a.UnitsFromProject(proj, root, "")
	require.NoError(t, err)
	excl, err := a.computeLoopCheckExclusions(t.Context(), bindingsCmd(t, recipe), proj, root, units)
	require.NoError(t, err)
	return excl.totalFailing()
}

// queueMarks is whether the review queue marks the French row as having
// findings.
func queueMarks(t *testing.T, root string) bool {
	t.Helper()
	queue, err := (&App{}).ReviewQueue(t.Context(), filepath.Join(root, "kapi.yaml"), "", ReviewQueueOptions{Languages: []string{"fr"}, MarkFindings: true})
	require.NoError(t, err)
	require.Len(t, queue.Pending, 1)
	require.NotNil(t, queue.Pending[0].HasFindings)
	return *queue.Pending[0].HasFindings
}

// A word the translation's own language avoids has one finding on the
// translation, the same one on every surface, and none once it is corrected.
func TestAvoidedWordInATranslation(t *testing.T) {
	for _, tt := range []struct {
		name           string
		advisory       bool
		source, target string
		want           []wordFound
		// failing is how many units fail, and marked whether Review marks the
		// row, which "Approve all that pass" leaves out.
		failing int
		marked  bool
	}{
		{
			"found", false, "Your cart is empty", "Votre panier d'achat est vide",
			[]wordFound{{`Forbidden term "panier d'achat" found (fr)`, `Use "panier" instead`, true}}, 1, true,
		},
		{"corrected", false, "Your cart is empty", "Votre panier est vide", nil, 0, false},
		{
			"advisory", true, "Your cart is empty", "Votre panier d'achat est vide",
			[]wordFound{{`Forbidden term "panier d'achat" found (fr)`, `Use "panier" instead`, false}}, 0, true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := writeCartProject(t, cartConcept(tt.advisory), tt.source, tt.target)
			want := map[string][]wordFound{}
			if tt.want != nil {
				for _, surface := range []string{"project check", "kapi check --target", "ship gate", "review"} {
					want[surface] = tt.want
				}
			}
			assert.Equal(t, want, wordsOn(t, root))
			assert.Equal(t, tt.failing, failingUnits(t, root))
			assert.Equal(t, tt.marked, queueMarks(t, root))
		})
	}
}

// A word to avoid in the original is a finding on the original. Its
// translation has none.
func TestAvoidedWordInTheOriginalIsReportedOnce(t *testing.T) {
	root := writeCartProject(t, cartConcept(false), "Your basket is empty", "Votre panier est vide")

	assert.Empty(t, wordsOn(t, root), "nothing on the translation")
	assert.Zero(t, failingUnits(t, root))
	run := projectCheckOf(t, root)
	require.Len(t, run.Files[0].Findings, 1)
	assert.Equal(t, `Forbidden term "basket" found`, run.Files[0].Findings[0].Message)
	assert.Equal(t, 1, run.Report.Summary.Failing)
}

// A concept with no rendering for the language still has its words to avoid
// checked there.
func TestAvoidedWordWithNoRequiredRendering(t *testing.T) {
	concept := termtypes.Concept{ID: "caddie", Terms: []termtypes.Term{{Text: "caddie", Locale: "fr", Status: model.TermForbidden}}}
	root := writeCartProject(t, concept, "Your cart is empty", "Votre caddie est vide")

	want := []wordFound{{`Forbidden term "caddie" found (fr)`, "", true}}
	assert.Equal(t, map[string][]wordFound{"project check": want, "kapi check --target": want, "ship gate": want, "review": want}, wordsOn(t, root))
	assert.Equal(t, 1, failingUnits(t, root))
}

// No mark on a word to avoid has the state of a term used as required: the word
// has the mark of a word to avoid, and the term in the original is missing in
// the translation.
func TestPassageMarksAWordToAvoidInATranslation(t *testing.T) {
	type mark struct {
		edition, words, state, title, suggestion string
		fails                                    bool
	}
	marks := func(t *testing.T, target string) (out []mark) {
		root := writeCartProject(t, cartConcept(false), "Your cart is empty", target)
		p := readPassage(t, root, passage.Request{Ref: passage.At("en/app.json", "empty", model.Variant("fr"))})
		for _, m := range p.Marks {
			out = append(out, mark{string(m.Ref.Edition.Locale), m.Ref.Words, m.State, m.Title, m.Suggestion, m.Fails})
		}
		return out
	}

	assert.ElementsMatch(t, []mark{
		{"", "cart", "missed", "cart: panier", "panier", false},
		{"fr", "panier d'achat", "avoid", `Forbidden term "panier d'achat" found (fr)`, `Use "panier" instead`, true},
	}, marks(t, "Votre panier d'achat est vide"))
	assert.ElementsMatch(t, []mark{
		{"", "cart", "used", "cart: panier", "", false},
		{"fr", "panier", "used", "cart: panier", "", false},
	}, marks(t, "Votre panier est vide"))
}

// An edit that puts a word to avoid into a translation introduces a failing
// finding, and one that takes it out introduces none.
func TestCommitCheck_AWordToAvoidInATranslation(t *testing.T) {
	root := writeCartProject(t, cartConcept(false), "Your cart is empty", "Votre panier est vide")
	recipe := filepath.Join(root, "kapi.yaml")
	a := &App{SourceLang: "en"}
	defer a.Shutdown()
	a.InitRegistries()
	for _, tt := range []struct {
		name, before, after string
		rules               []string
	}{
		{"adds it", "Votre panier est vide", "Votre panier d'achat est vide", []string{"terms.vocabulary"}},
		{"removes it", "Votre panier d'achat est vide", "Votre panier est vide", []string{}},
		{"leaves it", "Votre panier d'achat est vide", "Votre panier d'achat est encore vide", []string{"terms.vocabulary"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			blocks, err := a.ReadBlocksForCheck(t.Context(), filepath.Join(root, "en", "app.json"), "", nil, "en")
			require.NoError(t, err)
			b := blocks[0]
			b.SetTargetText("fr", tt.before)
			c := editIn(t, b, "en/app.json", "fr", tt.after)
			got, _, err := (&commitCheck{app: a, cmd: commitCommand(t, recipe)}).Check(t.Context(), []change.EditionChange{c})
			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Equal(t, tt.rules, rules(got[0].After))
		})
	}
}
