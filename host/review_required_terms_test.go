package host

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	coretools "github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/terms/ktb"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// termFound is a finding of the terms as a surface reports it.
type termFound struct {
	message string
	fails   bool
}

// checkedTerms is what the project check reports of the terms on the
// translation of the project at root.
func checkedTerms(t *testing.T, root string) []termFound {
	t.Helper()
	run := projectCheckOf(t, root)
	require.Len(t, run.Files, 1)
	require.Len(t, run.Files[0].Targets, 1)
	var out []termFound
	for _, d := range run.Files[0].Targets[0].Findings {
		if strings.HasPrefix(d.Rule, "terms.") {
			out = append(out, termFound{d.Message, d.Fails})
		}
	}
	return out
}

// reviewed is Review's view of the one text of the project at root: the
// findings in the queue's checks, and in the review context that a client opens.
func reviewed(t *testing.T, root string) (queue, opened []termFound) {
	t.Helper()
	a := &App{}
	defer a.Shutdown()
	recipe := filepath.Join(root, "kapi.yaml")
	proj, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
	require.NoError(t, err)
	units, err := a.UnitsFromProject(proj, root, "")
	require.NoError(t, err)
	require.Len(t, units, 1)
	blocks, _, err := a.bilingualBlocks(t.Context(), units[0])
	require.NoError(t, err)
	cmd := bindingsCmd(t, recipe)
	for _, f := range a.NewReviewPointResolver(cmd, root).
		DocumentChecks(t.Context(), units[0].Collection, units[0].SourcePath, "en", "fr", blocks).Findings(t.Context(), blocks[0]) {
		queue = append(queue, termFound{f.Message, f.Fails})
	}
	rc := a.AssembleReviewContext(t.Context(), ReviewContextRequest{
		Cmd: cmd, Root: root, Collection: units[0].Collection, SourcePath: units[0].SourcePath,
		Key: blockKey(blocks[0]), Locale: "fr", SourceLang: "en", Blocks: blocks,
	})
	require.NotNil(t, rc)
	for _, f := range rc.Judgement.Findings {
		opened = append(opened, termFound{f.Message, f.Fails})
	}
	return queue, opened
}

// Review reports a term that the translation has to render and does not, with
// the finding of `kapi check`.
func TestReviewReportsAMissingRequiredTerm(t *testing.T) {
	kept := termtypes.Concept{ID: "brand", DoNotTranslate: true, Terms: []termtypes.Term{{Text: "Northsea", Locale: "en", Status: model.TermPreferred}}}
	missing := `term "cart" found in source but required translation "panier" missing in target (concept cart, no forms declared in fr)`
	for _, tt := range []struct {
		name           string
		concept        termtypes.Concept
		source, target string
		want           []termFound
	}{
		{"missing", cartConcept(false), "Your cart is empty", "Votre chariot est vide", []termFound{{missing, true}}},
		{"rendered", cartConcept(false), "Your cart is empty", "Votre panier est vide", nil},
		{"missing, where only the words to avoid are advisory", cartConcept(true), "Your cart is empty", "Votre chariot est vide", []termFound{{missing, true}}},
		{"not in the original", cartConcept(false), "Nothing here", "Rien ici", nil},
		{
			"a protected term, once", kept, "Welcome to Northsea", "Bienvenue à Mer du Nord",
			[]termFound{{`do-not-translate term "Northsea" found in source but missing verbatim in target (concept brand)`, true}},
		},
		{
			"a word to avoid in its place, once", cartConcept(false), "Your cart is empty", "Votre panier d'achat est vide",
			[]termFound{{`Forbidden term "panier d'achat" found (fr)`, true}},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := writeCartProject(t, tt.concept, tt.source, tt.target)
			queue, opened := reviewed(t, root)
			assert.Equal(t, tt.want, checkedTerms(t, root), "kapi check")
			assert.Equal(t, tt.want, queue, "the queue")
			assert.Equal(t, tt.want, opened, "the opened text")
			assert.Equal(t, tt.want != nil, queueMarks(t, root))
		})
	}
}

// A term rule of kapi.yaml applies in Review, and an advisory one only reports.
func TestReviewReportsAMissingAdvisoryTerm(t *testing.T) {
	root := writeCartProject(t, cartConcept(false), "Open the dashboard", "Ouvrez le panneau")
	writeFixtureFile(t, root, "kapi.yaml", "version: v1\nname: store\ndefaults:\n  source_language: en\n  target_languages: [fr]\n  flow: converge\n"+
		"collections:\n  - name: app\n    path: en/app.json\n    target: \"{lang}/app.json\"\n"+
		"flows:\n  converge:\n    steps:\n      - tool: translate\n        config:\n          provider: demo\n          term_rules:\n"+
		"            - term: dashboard\n              replacement: tableau de bord\n              advisory: true\n")

	want := []termFound{{`term "dashboard" found in source but required translation "tableau de bord" missing in target (no forms declared in fr)`, false}}
	queue, opened := reviewed(t, root)
	assert.Equal(t, want, checkedTerms(t, root), "kapi check")
	assert.Equal(t, want, queue, "the queue")
	assert.Equal(t, want, opened, "the opened text")
}

// The check leaves the block as it was read, with the results that a flow stored
// on it.
func TestRequiredTermFindingsKeepsTheStoredProperties(t *testing.T) {
	b := model.NewBlock("b1", "Your cart is empty")
	b.SetTargetText("fr", "Votre chariot est vide")
	b.Properties = map[string]string{coretools.PropTermCheckErrors: "stored", "note": "kept"}
	tc := coretools.NewTermCheckTool(&coretools.TermCheckConfig{
		TermRules: []coreprofile.TermRule{{Term: "cart", Replacement: "panier"}}, SourceLocale: "en", TargetLocale: "fr",
	})

	found, err := requiredTermFindings(t.Context(), tc, b)
	require.NoError(t, err)
	assert.Len(t, found, 1)
	assert.Equal(t, map[string]string{coretools.PropTermCheckErrors: "stored", "note": "kept"}, b.Properties)
}

// A text with no translation yet has nothing to judge.
func TestReviewReportsNoMissingTermWithoutATranslation(t *testing.T) {
	queue, opened := reviewed(t, writeCartProject(t, cartConcept(false), "Your cart is empty", ""))
	assert.Empty(t, queue)
	assert.Empty(t, opened)
}

// The review context shows a part of a long list of term rules. The checks read
// all of them.
func TestReviewChecksEveryTermRule(t *testing.T) {
	var words []string
	var concepts []termtypes.Concept
	for i := range 40 {
		en, fr := fmt.Sprintf("part%02d", i), fmt.Sprintf("piece%02d", i)
		words = append(words, en)
		concepts = append(concepts, termtypes.Concept{ID: en, Terms: []termtypes.Term{
			{Text: en, Locale: "en", Status: model.TermPreferred}, {Text: fr, Locale: "fr", Status: model.TermPreferred},
		}})
	}
	root := writeCartProject(t, cartConcept(false), strings.Join(words, " "), "rien")
	writeConceptsBundle(t, filepath.Join(root, project.RelStatePath(ktb.ConventionalName)), concepts)
	readProjectContext(t, root)

	queue, opened := reviewed(t, root)
	assert.Len(t, queue, 40)
	assert.Equal(t, queue, opened)
}

// A text whose terms cannot be read is not shown as clean.
func TestReviewReportsTermsItCannotRead(t *testing.T) {
	root := writeCartProject(t, cartConcept(false), "Your cart is empty", "Votre panier est vide")
	writeFixtureFile(t, root, "kapi.yaml", "version: v1\nname: store\ndefaults:\n  source_language: en\n  target_languages: [fr]\n"+
		"profiles:\n  shop:\n    channels: [web]\n    termstore: damaged\n"+
		"collections:\n  - name: app\n    channel: shop/web\n    path: en/app.json\n    target: \"{lang}/app.json\"\n")
	writeFixtureFile(t, filepath.Dir(namedTermStorePath(t, "damaged")), filepath.Base(namedTermStorePath(t, "damaged")), "not a database")

	queue, opened := reviewed(t, root)
	require.Len(t, queue, 1, "%+v", queue)
	assert.Contains(t, queue[0].message, "checks did not complete: terms: ")
	assert.True(t, queue[0].fails)
	assert.Equal(t, queue, opened)
}
