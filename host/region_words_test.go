//go:build !js

package host

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/neokapi/neokapi/terms/ktb"
	"github.com/neokapi/neokapi/terms/termtypes"
)

func regionTerm(locale model.LocaleID, text string) termtypes.Term {
	return termtypes.Term{Locale: locale, Text: text, Status: model.TermPreferred}
}

// A word of fr applies in a translation into fr-CA, and one of en in a text of
// en-US, on every surface of kapi. Of several concepts for one source word, the
// one with a word of the region itself applies alone.
func TestRegionWordsInACheck(t *testing.T) {
	forbidden := func(locale model.LocaleID, text string) termtypes.Term {
		return termtypes.Term{Locale: locale, Text: text, Status: model.TermForbidden}
	}
	requires := func(target string) string { return `required translation "` + target + `" missing` }
	store := termtypes.Concept{ID: "store", Terms: []termtypes.Term{regionTerm("en", "basket"), regionTerm("fr", "panier")}}
	quebec := termtypes.Concept{ID: "quebec", Terms: []termtypes.Term{regionTerm("en", "basket"), regionTerm("fr-CA", "chariot")}}
	british := termtypes.Concept{ID: "british", Terms: []termtypes.Term{regionTerm("en", "basket"), regionTerm("en-US", "cart")}}

	for _, tt := range []struct {
		name           string
		concepts       []termtypes.Concept
		source, target string
		text, in       string
		// want is a part of the message of the one finding, empty for none.
		want string
	}{
		{"a word of the language is missing", []termtypes.Concept{store}, "en", "fr-CA", "Your basket is empty", "Votre chariot est vide", requires("panier")},
		{"a word of the language is there", []termtypes.Concept{store}, "en", "fr-CA", "Your basket is empty", "Votre panier est vide", ""},
		{"a source text of a region", []termtypes.Concept{store}, "en-US", "fr", "Your basket is empty", "Votre chariot est vide", requires("panier")},

		{"two concepts for one source word, with the word of the region", []termtypes.Concept{store, quebec}, "en", "fr-CA", "Your basket is empty", "Votre chariot est vide", ""},
		{"two concepts for one source word, with the word of the language", []termtypes.Concept{store, quebec}, "en", "fr-CA", "Your basket is empty", "Votre panier est vide", requires("chariot")},
		{"two concepts for one source word, in the language", []termtypes.Concept{store, quebec}, "en", "fr", "Your basket is empty", "Votre panier est vide", ""},

		{"from en into en-US, a word of en-US is missing", []termtypes.Concept{british}, "en", "en-US", "Your basket is empty", "Your basket has nothing in it", requires("cart")},
		{"from en into en-US, a word of en-US is there", []termtypes.Concept{british}, "en", "en-US", "Your basket is empty", "Your cart is empty", ""},
		{"from en into en-GB, a word of en is not required", []termtypes.Concept{british}, "en", "en-GB", "Your basket is empty", "Your trolley is empty", ""},
		{"from en-US into en-GB, a word of en is not required", []termtypes.Concept{store}, "en-US", "en-GB", "Your basket is empty", "Your trolley is empty", ""},

		{
			"a word of the script to avoid", []termtypes.Concept{{ID: "basket", Terms: []termtypes.Term{regionTerm("en", "basket"), forbidden("zh-Hant", "籃子")}}},
			"en", "zh-Hant-TW", "Your basket is empty", "您的籃子是空的", `Forbidden term "籃子" found`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			isolateCheckExecution(t)
			root := t.TempDir()
			writeFixtureFile(t, root, "kapi.yaml", "version: v1\nname: store\ndefaults:\n  source_language: "+tt.source+"\n  target_languages: ["+tt.target+"]\n"+
				"collections:\n  - name: app\n    path: src/app.json\n    target: \"{lang}/app.json\"\n")
			writeFixtureFile(t, root, "src/app.json", `{"empty": "`+tt.text+`"}`)
			writeFixtureFile(t, root, tt.target+"/app.json", `{"empty": "`+tt.in+`"}`)
			writeConceptsBundle(t, filepath.Join(root, project.RelStatePath(ktb.ConventionalName)), tt.concepts)
			readProjectContext(t, root)

			for surface, found := range wordFindings(t, root, tt.source, tt.target) {
				if tt.want == "" {
					assert.Empty(t, found, surface)
				} else if assert.Len(t, found, 1, surface) {
					assert.Contains(t, found[0], tt.want, surface)
				}
			}
			assert.Equal(t, tt.want != "", failingUnits(t, root) == 1)
		})
	}
}

// wordFindings are the messages of the findings on the translation of
// src/app.json, by the surface that reports them.
func wordFindings(t *testing.T, root, source, target string) map[string][]string {
	t.Helper()
	recipe, from, to := filepath.Join(root, "kapi.yaml"), filepath.Join(root, "src", "app.json"), filepath.Join(root, target, "app.json")
	out := map[string][]string{"project check": nil, "kapi check --target": nil, "ship gate": nil, "review": nil}
	add := func(surface, message string, fails bool) {
		assert.True(t, fails, "%s: %s", surface, message)
		out[surface] = append(out[surface], message)
	}
	run, err := (&App{}).ComputeProjectCheck(t.Context(), ProjectCheckRequest{
		Recipe: recipe,
		Files:  []ProjectCheckFileRef{{Path: from, Targets: []ProjectCheckTargetRef{{Locale: target, Path: to}}}},
	})
	require.NoError(t, err)
	for _, d := range run.Files[0].Targets[0].Findings {
		add("project check", d.Message, d.Fails)
	}

	cmd := executionCommand(t)
	AddProjectFlag(cmd)
	cmd.Flags().String("target", "", "")
	cmd.Flags().String("target-lang", "", "")
	for flag, value := range map[string]string{"project": recipe, "target": to, "target-lang": target} {
		require.NoError(t, cmd.Flags().Set(flag, value))
	}
	report, err := (&App{}).ComputeCheck(cmd, []string{from})
	require.NoError(t, err)
	for _, d := range report.Findings {
		add("kapi check --target", d.Message, d.Fails)
	}

	// The gate has no row when no term rule applies to the two languages.
	gate, _ := gateByName(shipCheck(t, root, nil), gateTerms)
	for _, f := range gate.Findings {
		add("ship gate", f.Message, f.Fails)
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
		DocumentChecks(t.Context(), units[0].Collection, units[0].SourcePath, source, target, blocks).Findings(t.Context(), blocks[0]) {
		add("review", f.Message, f.Fails)
	}
	return out
}

// regionLoop is a project that translates into fr-CA with recycle and the demo
// provider, and the count of the requests its runs made.
type regionLoop struct {
	t        *testing.T
	root     string
	requests atomic.Int64
}

func newRegionLoop(t *testing.T, concepts ...termtypes.Concept) *regionLoop {
	t.Helper()
	isolateCheckExecution(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	p := &regionLoop{t: t, root: root}
	writeFixtureFile(t, root, "src/app.json", `{"open": "Open your basket", "full": "Your basket is full", "pay": "Pay the invoice"}`)
	require.NoError(t, project.Save(filepath.Join(root, "kapi.yaml"), &project.KapiProject{
		Version:     project.CurrentVersion,
		Name:        "Regions",
		Defaults:    project.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr-CA"}, Flow: "converge"},
		Collections: []project.Collection{{Name: "app", Path: "src/app.json", Target: "{lang}/app.json"}},
		Flows: map[string]*flow.StepsSpec{"converge": {Steps: []flow.FlowStep{
			{Tool: "recycle"},
			{Tool: "translate", Config: map[string]any{"provider": "demo", "skip_matched": true}},
		}}},
	}))
	t.Chdir(root)
	p.concepts(concepts...)
	t.Cleanup(aiprovider.AddRecorder(func(context.Context, aiprovider.Exchange) { p.requests.Add(1) }))
	return p
}

func (p *regionLoop) concepts(concepts ...termtypes.Concept) {
	p.t.Helper()
	writeConceptsBundle(p.t, filepath.Join(p.root, project.RelStatePath(ktb.ConventionalName)), concepts)
	readProjectContext(p.t, p.root)
}

// up runs `kapi up` as a new process would, and returns the requests it made
// and the texts of the translated file.
func (p *regionLoop) up() (requests int64, texts map[string]string) {
	p.t.Helper()
	before := p.requests.Load()
	a, _ := feedbackApp(p.t, p.root)
	defer a.Shutdown()
	_, err := a.RunUp(p.t.Context(), filepath.Join(p.root, "kapi.yaml"), "", UpOptions{UntilGate: true, MaxPasses: 3})
	require.NoError(p.t, err)
	require.NoError(p.t, json.Unmarshal([]byte(readDocs(p.t, p.root, "fr-CA/app.json")["fr-CA/app.json"]), &texts))
	return p.requests.Load() - before, texts
}

// stale is whether the staleness gate fails, and how many drafts the next run
// owes for it.
func (p *regionLoop) stale() (fails bool, owed map[string]int) {
	p.t.Helper()
	recipe := filepath.Join(p.root, "kapi.yaml")
	a, cmd, proj, units := freshStalenessCheck(p.t, recipe, p.root)
	defer a.Shutdown()
	gate, judged, err := a.verifyStaleness(cmd, proj, p.root, units, nil)
	require.NoError(p.t, err)
	require.True(p.t, judged)
	owed, err = a.supersededWork(cmd, proj, p.root, nil)
	require.NoError(p.t, err)
	return !gate.Pass, owed
}

// A project has drafts and an approval in fr-CA that were made without the word
// of fr. When that word applies, `kapi up` makes no request and changes no
// text. The check reports each translation that lacks the word, the approved one
// included. For a word of fr-CA itself the next run drafts again. The staleness
// gate fails too, except in a project that had no word at all: its translations
// have no stamp, and the gate only reports those.
func TestRegionWords_ProjectWithDraftsFromBefore(t *testing.T) {
	invoice := termtypes.Concept{ID: "invoice", Terms: []termtypes.Term{regionTerm("en", "invoice"), regionTerm("fr-CA", "invoice")}}
	for _, tt := range []struct {
		name       string
		other      []termtypes.Concept
		superseded map[string]int
	}{
		{"with a word of the region", []termtypes.Concept{invoice}, map[string]int{"fr-CA": 2}},
		{"with no other word", nil, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			withBasket := func(words ...termtypes.Term) []termtypes.Concept {
				return append(slices.Clip(tt.other), termtypes.Concept{ID: "basket", Terms: append([]termtypes.Term{regionTerm("en", "basket")}, words...)})
			}
			p := newRegionLoop(t, withBasket()...)
			requests, before := p.up()
			require.Positive(t, requests)
			a, _ := feedbackApp(t, p.root)
			_, err := decideUnit(t.Context(), a, filepath.Join(p.root, "kapi.yaml"), ReviewUnitRef{File: "fr-CA/app.json", Key: "full", Locale: "fr-CA"}, ReviewDecisionApproved, "")
			require.NoError(t, err)
			a.Shutdown()
			require.Zero(t, failingUnits(t, p.root))

			p.concepts(withBasket(regionTerm("fr", "panier"))...)

			for range 2 {
				fails, owed := p.stale()
				assert.False(t, fails, "the translations are current")
				assert.Empty(t, owed)
				requests, texts := p.up()
				assert.Zero(t, requests, "the run makes no request")
				assert.Equal(t, before, texts, "and changes no text")
				assert.Equal(t, 2, failingUnits(t, p.root), "the draft and the approved translation without the word")
			}
			gate, _ := gateByName(shipCheck(t, p.root, nil), gateTerms)
			assert.False(t, gate.Pass)
			assert.Len(t, gate.Findings, 2)

			p.concepts(withBasket(regionTerm("fr", "panier"), regionTerm("fr-CA", "chariot"))...)
			fails, owed := p.stale()
			assert.Equal(t, tt.superseded != nil, fails)
			assert.Equal(t, tt.superseded, owed)
			requests, _ = p.up()
			assert.Positive(t, requests)
		})
	}
}
