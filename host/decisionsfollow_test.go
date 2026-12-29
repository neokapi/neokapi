package host

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/memory"
)

// harbor is the document of these tests: five texts a format without keys
// names by their place. Two say the same.
var harbor = []string{"Moor the boat.", "Unload the crates.", "Sign the list.", "Close the gate.", "Close the gate."}

// harborFR is the French of each text. The two equal texts read differently,
// so each decision has a text of its own.
var harborFR = map[string][]string{
	"Moor the boat.":     {"Amarrez le bateau."},
	"Unload the crates.": {"Déchargez les caisses."},
	"Sign the list.":     {"Signez la liste."},
	"Close the gate.":    {"Fermez la porte.", "Fermez le portail."},
	"Wear a vest.":       {"Portez un gilet."},
}

func french(texts []string) []string {
	seen := map[string]int{}
	out := make([]string, len(texts))
	for i, s := range texts {
		out[i] = harborFR[s][seen[s]]
		seen[s]++
	}
	return out
}

// followFormat writes a document of paragraphs in a format that names them by
// their place.
type followFormat struct {
	ext   string
	write func(paragraphs []string) string
}

var followFormats = []followFormat{
	{"md", func(p []string) string { return strings.Join(p, "\n\n") + "\n" }},
	{"html", func(p []string) string { return "<body>\n<p>" + strings.Join(p, "</p>\n<p>") + "</p>\n</body>\n" }},
	{"txt", func(p []string) string { return strings.Join(p, "\n\n") + "\n" }},
	// A list in a file whose other texts have keys.
	{"json", func(p []string) string {
		return `{"steps": [{"text": "` + strings.Join(p, `"}, {"text": "`) + `"}]}` + "\n"
	}},
}

// followProject is a project with one document that is translated into French
// through kapi.
type followProject struct {
	t      *testing.T
	a      *App
	recipe string
	f      followFormat
}

// asks requests a new draft of the French of a text, as `kapi context redraft`
// and Review do.
func (p *followProject) asks(source string) {
	p.t.Helper()
	at := blockReading(p.t, p.read(), source).Ref
	_, err := p.a.Redraft(p.t.Context(), p.recipe, RedraftRequest{Decision: "decision:" + p.source() + "|" + at.Block + "|fr"})
	require.NoError(p.t, err)
}

// newFollowProject is the project of harbor with its texts decided: the first
// approved, the second rejected, the third waiting, the fourth approved and its
// double rejected.
func newFollowProject(t *testing.T, f followFormat) *followProject {
	t.Helper()
	p := newTranslatedProject(t, f, harbor, french(harbor))
	for i, decision := range []string{ReviewDecisionApproved, ReviewDecisionRejected, "", ReviewDecisionApproved, ReviewDecisionRejected} {
		if decision != "" {
			p.decide(p.texts()[i].key, decision)
		}
	}
	return p
}

// newTranslatedProject is a project of a document with the given texts, each
// translated as want says.
func newTranslatedProject(t *testing.T, f followFormat, texts, want []string) *followProject {
	t.Helper()
	if !inParallelProjects() {
		t.Setenv("KAPI_NO_PROJECT", "1")
		t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	}
	a, recipe := changeProject(t, project.ContentItem{Path: "docs/*." + f.ext, Target: "i18n/{lang}/*." + f.ext},
		map[string]string{"docs/harbor." + f.ext: f.write(texts)},
		func(p *project.KapiProject) {
			p.Defaults.TargetLanguages = []model.LocaleID{"fr"}
			p.Defaults.Flow = "converge"
			p.Flows = map[string]*flow.StepsSpec{"converge": {Steps: []flow.FlowStep{
				{Tool: "recycle"}, {Tool: "translate", Config: map[string]any{"provider": "demo", "skip_matched": true}},
			}}}
		})
	t.Cleanup(a.Shutdown)
	p := &followProject{t: t, a: a, recipe: recipe, f: f}

	svc := changeService(t, a, recipe)
	page, err := svc.Read(t.Context(), change.ReadRequest{Doc: p.source()})
	require.NoError(t, err)
	var ops []change.Op
	for _, b := range page.Blocks {
		if len(ops) == len(want) {
			break
		}
		text := want[len(ops)]
		at := b.Ref
		at.Edition = model.Variant("fr")
		ops = append(ops, change.Op{Kind: change.KindSetContent, At: at, IfMatch: model.AbsentRevision, Body: &change.SetContent{Text: &text}})
	}
	require.Len(t, ops, len(want))
	res, err := svc.Apply(t.Context(), change.Set{Ops: ops}, change.Actor{Kind: change.ActorTool, Name: "translate"})
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res)
	return p
}

func (p *followProject) source() string { return "docs/harbor." + p.f.ext }
func (p *followProject) target() string { return "i18n/fr/harbor." + p.f.ext }

func (p *followProject) writeSource(paragraphs ...string) {
	writePairingFile(p.t, p.recipe, p.source(), p.f.write(paragraphs))
}

// byHand writes the French of the texts into its file as somebody does without
// kapi.
func (p *followProject) byHand(texts []string, french ...string) {
	p.t.Helper()
	body := p.f.write(texts)
	for i, text := range texts {
		body = strings.Replace(body, text, french[i], 1)
	}
	path := filepath.Join(filepath.Dir(p.recipe), filepath.FromSlash(p.target()))
	require.NoError(p.t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(p.t, os.WriteFile(path, []byte(body), 0o644))
}

func (p *followProject) decide(key, decision string) {
	p.t.Helper()
	changed, err := decideUnit(p.t.Context(), p.a, p.recipe, ReviewUnitRef{File: p.source(), Key: key, Locale: "fr"}, decision, "")
	require.NoError(p.t, err)
	require.True(p.t, changed)
}

// translate writes the translation of the text under key as a tool does.
func (p *followProject) translate(key, text string) {
	p.t.Helper()
	at := change.Ref{Doc: p.source(), Block: key, Edition: model.Variant("fr")}
	svc := changeService(p.t, p.a, p.recipe)
	page, err := svc.Read(p.t.Context(), change.ReadRequest{Doc: p.source(), Editions: []model.EditionKey{at.Edition}})
	require.NoError(p.t, err)
	op := change.Op{Kind: change.KindSetContent, At: at, Body: &change.SetContent{Text: &text}}
	for _, b := range page.Blocks {
		if b.Ref.Block == key {
			op.IfMatch = b.Editions["fr"].Rev
		}
	}
	res, err := svc.Apply(p.t.Context(), change.Set{Ops: []change.Op{op}}, change.Actor{Kind: change.ActorTool, Name: "translate"})
	require.NoError(p.t, err)
	require.Equal(p.t, change.SetApplied, res.Status, "%+v", res)
}

type followText struct{ key, source, target string }

// texts is the document with its translation, as status and check read it.
func (p *followProject) texts() []followText {
	p.t.Helper()
	var out []followText
	for _, b := range pairingBlocks(p.t, p.a, p.recipe) {
		out = append(out, followText{blockKey(b), b.SourceText(), b.TargetText("fr")})
	}
	return out
}

// standing is the coverage of the French translation.
func (p *followProject) standing() convergence.LocaleCoverage {
	p.t.Helper()
	proj, err := project.Load(p.recipe)
	require.NoError(p.t, err)
	units, err := p.a.UnitsFromProject(proj, filepath.Dir(p.recipe), "")
	require.NoError(p.t, err)
	tally, err := p.a.ProjectCoverageTally(p.t.Context(), proj, filepath.Dir(p.recipe), units, nil)
	require.NoError(p.t, err)
	rows := tally.Rollup(gate.RuleSet{})
	require.Len(p.t, rows, 1)
	return rows[0]
}

// waiting lists the translations the review queue holds.
func (p *followProject) waiting() []string {
	p.t.Helper()
	proj, err := project.Load(p.recipe)
	require.NoError(p.t, err)
	units, err := p.a.UnitsFromProject(proj, filepath.Dir(p.recipe), "")
	require.NoError(p.t, err)
	queue, err := p.a.computeReviewQueue(p.t.Context(), proj, filepath.Dir(p.recipe), units, nil, nil)
	require.NoError(p.t, err)
	var out []string
	for _, item := range queue {
		out = append(out, item.Target)
	}
	return out
}

func (p *followProject) ledger() (*state.WorkStore, string) {
	p.t.Helper()
	root := filepath.Dir(p.recipe)
	st, err := p.a.OpenProjectState(p.t.Context(), root)
	require.NoError(p.t, err)
	return st, p.a.DocumentScope(p.t.Context(), root, filepath.Join(root, filepath.FromSlash(p.source())))
}

// records lists what this checkout's ledger holds on the document.
func (p *followProject) records() []state.UnitState {
	p.t.Helper()
	st, scope := p.ledger()
	out, err := st.Priors(p.t.Context(), scope)
	require.NoError(p.t, err)
	return out
}

func (p *followProject) entries() int {
	p.t.Helper()
	st, scope := p.ledger()
	out, err := st.EntriesInScope(p.t.Context(), scope)
	require.NoError(p.t, err)
	return len(out)
}

// A translation and the decision on it stay with their text when a paragraph
// is added above it: before a run writes the translated file again, and after.
func TestDecisionsFollowTheirText(t *testing.T) {
	parallelProjects(t)
	for _, f := range followFormats {
		t.Run(f.ext, func(t *testing.T) {
			t.Parallel()
			p := newFollowProject(t, f)
			before := p.standing()
			require.Equal(t, 2, before.AtLeast[string(model.TargetStatusEstablished)])
			require.Equal(t, 2, before.RejectedAwaitingDraft)
			require.Equal(t, []string{"Signez la liste."}, p.waiting())
			held, records := p.entries(), p.records()

			added := append([]string{"Wear a vest."}, harbor...)
			check := func(when, first string) {
				t.Helper()
				got := p.standing()
				assert.Equal(t, 6, got.Total, when)
				assert.Equal(t, 2, got.AtLeast[string(model.TargetStatusEstablished)], "%s: approved", when)
				assert.Equal(t, 2, got.RejectedAwaitingDraft, "%s: rejected", when)
				assert.Zero(t, got.Stale, "%s: out of date", when)
				var pairs []string
				for _, x := range p.texts() {
					pairs = append(pairs, x.source+" = "+x.target)
				}
				want := []string{"Wear a vest. = " + first}
				for i, s := range harbor {
					want = append(want, s+" = "+french(harbor)[i])
				}
				assert.Equal(t, want, pairs, when)
			}

			p.writeSource(added...)
			check("before the file is written again", "")
			assert.Equal(t, []string{"Signez la liste."}, p.waiting())
			assert.Equal(t, held, p.entries(), "reading records nothing")
			assert.Equal(t, records, p.records(), "reading records nothing")

			writePairingFile(t, p.recipe, p.target(), f.write(french(added)))
			check("after the file is written again", "Portez un gilet.")
			assert.Equal(t, []string{"Portez un gilet.", "Signez la liste."}, p.waiting())
			assert.Equal(t, held, p.entries(), "reading records nothing")

			// A decision made now files the others under the names their texts
			// have, each with who made it and when.
			when := map[string]string{}
			for _, u := range records {
				when[u.TargetHash] = u.Decision.At
			}
			p.decide(p.texts()[3].key, ReviewDecisionApproved)
			got := p.standing()
			assert.Equal(t, 3, got.AtLeast[string(model.TargetStatusEstablished)])
			assert.Equal(t, 2, got.RejectedAwaitingDraft)
			assert.Zero(t, got.Stale)
			keys := map[string]string{}
			for _, x := range p.texts() {
				keys[x.key] = state.TargetHash(x.target)
			}
			filed := p.records()
			assert.Len(t, filed, 5)
			for _, u := range filed {
				assert.Equal(t, keys[u.Unit], u.TargetHash, "%s is filed under the name of its text", u.Unit)
				if at, decided := when[u.TargetHash]; decided {
					assert.Equal(t, at, u.Decision.At, "%s keeps the time of its decision", u.Unit)
				}
			}
			held = p.entries()
			require.NoError(t, p.a.RefileDecisions(t.Context(), p.recipe))
			assert.Equal(t, held, p.entries(), "filing twice records nothing more")
		})
	}
}

// Each decision goes to one text. Where two texts and their translations are
// equal and one is approved, the order in the document says which.
func TestDecisionsFollow_OneTextEach(t *testing.T) {
	p := newFollowProject(t, followFormats[0])
	twice := []string{"Sign the list.", "Sign the list."}
	p.writeSource(twice...)
	writePairingFile(t, p.recipe, p.target(), p.f.write([]string{"Signez la liste.", "Signez la liste."}))
	p.decide(p.texts()[1].key, ReviewDecisionApproved)
	require.Equal(t, 1, p.standing().AtLeast[string(model.TargetStatusEstablished)])

	p.writeSource("Wear a vest.", twice[0], twice[1])
	writePairingFile(t, p.recipe, p.target(), p.f.write([]string{"Portez un gilet.", "Signez la liste.", "Signez la liste."}))
	assert.Equal(t, 1, p.standing().AtLeast[string(model.TargetStatusEstablished)], "one approval approves one text")
	assert.Equal(t, []string{"Portez un gilet.", "Signez la liste."}, p.waiting())
}

// A text whose source or translation changed is out of date below a new
// paragraph as it is anywhere else.
func TestDecisionsFollow_AChangedTextIsStillOutOfDate(t *testing.T) {
	p := newFollowProject(t, followFormats[0])
	p.writeSource("Wear a vest.", "Moor the small boat.", harbor[1], harbor[2], harbor[3], harbor[4])
	got := p.standing()
	assert.Equal(t, 1, got.AtLeast[string(model.TargetStatusEstablished)])
	assert.Equal(t, 1, got.Stale)
	assert.Equal(t, 2, got.RejectedAwaitingDraft)
}

// The translations a project learns from its files are the ones the texts were
// given, and a rejected one is never learned.
func TestDecisionsFollow_TheContentMemoryLearnsWhatWasTranslated(t *testing.T) {
	parallelProjects(t)
	for _, f := range followFormats {
		t.Run(f.ext, func(t *testing.T) {
			t.Parallel()
			p := newFollowProject(t, f)
			p.writeSource(append([]string{"Wear a vest."}, harbor...)...)
			res, err := p.a.AbsorbProjectRecord(t.Context(), p.recipe)
			require.NoError(t, err)
			assert.Equal(t, 2, res.Rejected)

			db, err := p.a.ProjectDB(t.Context(), filepath.Dir(p.recipe))
			require.NoError(t, err)
			learned := map[string][]string{}
			for _, source := range append([]string{"Wear a vest."}, harbor...) {
				if _, asked := learned[source]; asked {
					continue
				}
				found, err := db.Memory().LookupText(t.Context(), source, "en", "fr", memory.LookupOptions{MinScore: 1, MaxResults: 5})
				require.NoError(t, err)
				learned[source] = nil
				for _, m := range found {
					learned[source] = append(learned[source], m.Entry.VariantText("fr"))
				}
			}
			assert.Equal(t, map[string][]string{
				"Wear a vest.":       nil,
				"Moor the boat.":     {"Amarrez le bateau."},
				"Unload the crates.": nil,
				"Sign the list.":     {"Signez la liste."},
				"Close the gate.":    {"Fermez la porte."},
			}, learned)
		})
	}
}

// A redraft is told of the rejection of its own text.
func TestDecisionsFollow_TheRejectionReachesTheNextDraft(t *testing.T) {
	p := newFollowProject(t, followFormats[0])
	p.writeSource(append([]string{"Wear a vest."}, harbor...)...)
	proj, err := project.Load(p.recipe)
	require.NoError(t, err)
	root := filepath.Dir(p.recipe)
	feedback, err := p.a.newReviewFeedbackIndex(proj, root).forInputs(t.Context(), "fr", []string{filepath.Join(root, filepath.FromSlash(p.source()))})
	require.NoError(t, err)
	var told []string
	for _, x := range p.texts() {
		if _, rejected := feedback[tool.FeedbackUnitKey(p.source(), x.key)]; rejected {
			told = append(told, x.target)
		}
	}
	assert.Equal(t, []string{"Déchargez les caisses.", "Fermez le portail."}, told)
}

// Each rejection of a text counts for the next draft, also when its name changed
// between them.
func TestDecisionsFollow_EveryRejectionOfATextCounts(t *testing.T) {
	texts := []string{"Moor the boat.", "Unload the crates."}
	p := newTranslatedProject(t, followFormats[0], texts, []string{"Amarrez.", "Déchargez."})
	proj, err := project.Load(p.recipe)
	require.NoError(t, err)
	root := filepath.Dir(p.recipe)
	for round := range tool.MaxRejections {
		at := p.texts()[len(texts)-1]
		require.Equal(t, "Unload the crates.", at.source)
		p.decide(at.key, ReviewDecisionRejected)
		texts = append([]string{fmt.Sprintf("Wear vest number %d.", round)}, texts...)
		p.writeSource(texts...)
		p.run()
		at = p.texts()[len(texts)-1]
		require.Equal(t, "Unload the crates.", at.source)

		feedback, err := p.a.newReviewFeedbackIndex(proj, root).forInputs(t.Context(), "fr", []string{filepath.Join(root, filepath.FromSlash(p.source()))})
		require.NoError(t, err)
		require.Len(t, feedback, 1)
		assert.Equal(t, round+1 == tool.MaxRejections, feedback[tool.FeedbackUnitKey(p.source(), at.key)].Held, "round %d", round)
		p.translate(at.key, fmt.Sprintf("Déchargez %d.", round))
	}
}

// An approval of the source stays with its text as well.
func TestDecisionsFollow_ASourceApproval(t *testing.T) {
	p := newFollowProject(t, followFormats[0])
	changed, err := approveSource(t.Context(), p.a, p.recipe, SourceUnitRef{File: p.source(), Key: p.texts()[2].key})
	require.NoError(t, err)
	require.True(t, changed)
	p.writeSource(append([]string{"Wear a vest."}, harbor...)...)

	proj, err := project.Load(p.recipe)
	require.NoError(t, err)
	seed, err := p.a.SourceStateSeeder(t.Context(), proj, filepath.Dir(p.recipe), "en")
	require.NoError(t, err)
	var approved []string
	for _, b := range pairingBlocks(t, p.a, p.recipe) {
		seed(filepath.Join(filepath.Dir(p.recipe), filepath.FromSlash(p.source())), b)
		if sourceStatusOf(b) == model.SourceStatusEstablished {
			approved = append(approved, b.SourceText())
		}
	}
	assert.Equal(t, []string{"Sign the list."}, approved)
}

// kapi has no record of a file somebody translated without it, and pairs it by
// place.
func TestOverlay_AFileWithNoRecordPairsByPlace(t *testing.T) {
	a, recipe := changeProject(t, project.ContentItem{Path: "docs/*.md", Target: "i18n/{lang}/*.md"}, map[string]string{
		"docs/harbor.md":    "Wear a vest.\n\nMoor the boat.\n",
		"i18n/fr/harbor.md": "Amarrez le bateau.\n",
	}, func(p *project.KapiProject) { p.Defaults.TargetLanguages = []model.LocaleID{"fr"} })
	t.Cleanup(a.Shutdown)
	blocks := pairingBlocks(t, a, recipe)
	require.Len(t, blocks, 2)
	assert.Equal(t, "Amarrez le bateau.", blocks[0].TargetText("fr"))
	assert.Empty(t, blocks[1].TargetText("fr"))
}

// Two equal sentences with the same translation, one approved and one rejected,
// and one of them deleted: the one that is left waits for a person. What the
// person decides then stands, and a run leaves it alone.
func TestDecisionsFollow_EqualTextsWithDifferentVerdicts(t *testing.T) {
	for _, verdict := range []string{ReviewDecisionApproved, ReviewDecisionRejected} {
		t.Run(verdict, func(t *testing.T) {
			p := newFollowProject(t, followFormats[0])
			vest, translated := "Wear a vest.", "Portez un gilet."
			p.writeSource("Moor the boat.", vest, vest)
			writePairingFile(t, p.recipe, p.target(), p.f.write([]string{"Amarrez le bateau.", translated, translated}))
			texts := p.texts()
			p.decide(texts[1].key, ReviewDecisionApproved)
			p.decide(texts[2].key, ReviewDecisionRejected)
			require.Equal(t, 2, p.standing().AtLeast[string(model.TargetStatusEstablished)])

			p.writeSource("Moor the boat.", vest)
			writePairingFile(t, p.recipe, p.target(), p.f.write([]string{"Amarrez le bateau.", translated}))
			got := p.standing()
			assert.Equal(t, 1, got.AtLeast[string(model.TargetStatusEstablished)])
			assert.Zero(t, got.RejectedAwaitingDraft)
			assert.Equal(t, []string{translated}, p.waiting())

			p.decide(p.texts()[1].key, verdict)
			// An approval stays. A rejection asks for one draft, which waits for a
			// person in its turn.
			decided := func(when string, drafted bool) {
				t.Helper()
				got := p.standing()
				approved, rejected, waiting := 2, 0, 0
				if verdict == ReviewDecisionRejected {
					approved, rejected = 1, 1
					if drafted {
						rejected, waiting = 0, 1
					}
				}
				assert.Equal(t, approved, got.AtLeast[string(model.TargetStatusEstablished)], when)
				assert.Equal(t, rejected, got.RejectedAwaitingDraft, when)
				assert.Len(t, p.waiting(), waiting, when)
				assert.Zero(t, got.Stale, when)
			}
			decided("once a person decided", false)

			p.run()
			decided("after a run", true)

			// Another machine reads the record this one wrote out.
			st, _ := p.ledger()
			require.NoError(t, st.PersistRecords(t.Context()))
			p = p.elsewhere()
			decided("after an export and an import", true)
			p.run()
			decided("after another run", true)
		})
	}
}

// Two neighbors with one wording and one translation have different verdicts,
// and a paragraph is added above, so the first takes the name the second had.
// Each keeps its own verdict, whoever files them: a run, or a new decision.
func TestDecisionsFollow_NeighborsWithDifferentVerdicts(t *testing.T) {
	const vest, translated = "Wear a vest.", "Portez un gilet."
	counts := func(p *followProject) map[string]int {
		return map[string]int{
			ReviewDecisionApproved: p.standing().AtLeast[string(model.TargetStatusEstablished)],
			ReviewDecisionRejected: p.standing().RejectedAwaitingDraft,
		}
	}
	for _, order := range [][]string{{ReviewDecisionRejected, ReviewDecisionApproved}, {ReviewDecisionApproved, ReviewDecisionRejected}} {
		for _, how := range []string{"a run", "a new decision"} {
			t.Run(order[0]+" first/"+how, func(t *testing.T) {
				said := captureLog(t)

				p := newTranslatedProject(t, followFormats[0],
					[]string{"Moor the boat.", vest, vest, "Sign the list."}, []string{"Amarrez le bateau.", translated, translated, "Signez la liste."})
				texts := p.texts()
				p.decide(texts[1].key, order[0])
				p.decide(texts[2].key, order[1])
				p.writeSource("Close the gate.", "Moor the boat.", vest, vest, "Sign the list.")
				require.Equal(t, map[string]int{order[0]: 1, order[1]: 1}, counts(p), "each verdict is on its own text")
				require.Empty(t, said.String())

				want := map[string]int{order[0]: 1, order[1]: 1}
				if how == "a run" {
					require.NoError(t, p.a.RefileDecisions(t.Context(), p.recipe))
				} else {
					p.decide(p.texts()[4].key, ReviewDecisionApproved)
					want[ReviewDecisionApproved]++
				}
				assert.Equal(t, want, counts(p))
				inOrder := map[string]string{ReviewDecisionApproved: "AR", ReviewDecisionRejected: "RA"}[order[0]]
				assert.Equal(t, inOrder, p.verdicts(vest))

				entries := p.entries()
				require.NoError(t, p.a.RefileDecisions(t.Context(), p.recipe))
				assert.Equal(t, want, counts(p))
				assert.Equal(t, entries, p.entries(), "a second filing writes nothing")
				assert.Empty(t, said.String(), "and says nothing")

				p.decide(p.texts()[2].key, order[1])
				want[order[0]]--
				want[order[1]]++
				assert.Equal(t, want, counts(p), "once a person decided the first again")
				require.NoError(t, p.a.RefileDecisions(t.Context(), p.recipe))
				assert.Equal(t, want, counts(p))
				assert.Empty(t, said.String())
			})
		}
	}
}

// captureLog returns what the test logs from here on, warnings and errors only.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var said bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&said, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(before) })
	return &said
}

// verdicts is what the ledger answers for each text equal to words, in document
// order: A for approved, R for rejected, - for none. A decision that is out of
// date is in lower case.
func (p *followProject) verdicts(words string) string {
	p.t.Helper()
	blocks := pairingBlocks(p.t, p.a, p.recipe)
	_, scope := p.ledger()
	records, err := p.a.DocumentRecords(p.t.Context(), filepath.Dir(p.recipe), scope, blocks, "fr")
	require.NoError(p.t, err)
	var out strings.Builder
	for _, b := range blocks {
		if b.SourceText() != words {
			continue
		}
		u, _ := records.Of(blockKey(b))
		is := map[string]string{ReviewDecisionApproved: "A", ReviewDecisionRejected: "R"}[u.Decision.ReviewState]
		if !u.Fresh(state.ReadTarget(b, "fr", model.LocaleID(p.a.SourceLocale()))) {
			is = strings.ToLower(is)
		}
		out.WriteString(cmp.Or(is, "-"))
	}
	return out.String()
}

// One of two equal texts gets another translation, and then a paragraph is added above
// them. A translation written through kapi leaves each verdict on its text. One that
// somebody typed into the file is paired by place, which says nothing about equal
// texts, so verdicts that differ are named and answer for neither.
func TestDecisionsFollow_AnEqualTextIsTranslatedAgain(t *testing.T) {
	const vest, translated, other = "Wear a vest.", "Portez un gilet.", "Mettez un gilet."
	is := map[rune]string{'A': ReviewDecisionApproved, 'R': ReviewDecisionRejected}
	for how, again := range map[string]func(*followProject, int){
		"by a run":  func(p *followProject, _ int) { p.run() },
		"by a tool": func(p *followProject, i int) { p.translate(p.texts()[1+i].key, other) },
		"by hand": func(p *followProject, i int) {
			french := []string{"Amarrez le bateau.", translated, translated}
			french[1+i] = other
			p.byHand([]string{"Moor the boat.", vest, vest}, french...)
		},
	} {
		for _, had := range []string{"AR", "RA", "-R", "R-", "AA", "-A", "A-"} {
			for i, which := range []string{"the first", "the second"} {
				t.Run(which+" of "+had+" "+how, func(t *testing.T) {
					p := newTranslatedProject(t, followFormats[0],
						[]string{"Moor the boat.", vest, vest}, []string{"Amarrez le bateau.", translated, translated})
					for i, verdict := range had {
						if decision := is[verdict]; decision != "" {
							p.decide(p.texts()[1+i].key, decision)
						}
					}
					require.Equal(t, had, p.verdicts(vest))
					again(p, i)
					want, dropped := p.verdicts(vest), 0
					if how == "by hand" {
						if had == "AA" {
							want = "Aa"
						} else {
							want, dropped = "--", len(strings.ReplaceAll(had, "-", ""))
						}
					}
					p.writeSource("Close the gate.", "Moor the boat.", vest, vest)
					assert.Equal(t, want, p.verdicts(vest), "before a run files them")
					said := captureLog(t)
					require.NoError(t, p.a.RefileDecisions(t.Context(), p.recipe))
					assert.Equal(t, want, p.verdicts(vest))
					assert.Equal(t, dropped, strings.Count(said.String(), "a decision was dropped"), said.String())
				})
			}
		}
	}
}

// The first of two equal texts has the name the second had, and its own decision
// stands by its entry in the ledger. When another checkout decides the second text
// again under that name, or the entry is gone, the first text has no decision, and
// a run names the one it lost.
func TestDecisionsFollow_ALostDecisionIsNamed(t *testing.T) {
	const vest, translated = "Wear a vest.", "Portez un gilet."
	for _, tc := range []struct {
		name string
		do   func(t *testing.T, p *followProject)
		said string
	}{
		{"decided again in another checkout", func(t *testing.T, p *followProject) {
			st, scope := p.ledger()
			records, err := st.Priors(t.Context(), scope)
			require.NoError(t, err)
			i := slices.IndexFunc(records, func(u state.UnitState) bool { return u.Decision.ReviewState == ReviewDecisionRejected })
			require.GreaterOrEqual(t, i, 0)
			again := records[i]
			again.Unit = p.texts()[2].key
			again.Decision.At, again.Updated = "2099-01-02T10:00:00Z", "2099-01-02T10:00:00Z"
			db, err := p.a.ProjectDB(t.Context(), filepath.Dir(p.recipe))
			require.NoError(t, err)
			other, err := state.OpenWorkFromDB(t.Context(), db.Raw(), filepath.Join(t.TempDir(), ".kapi", "state"))
			require.NoError(t, err)
			require.NoError(t, other.Put(t.Context(), again))
		}, "another checkout has since replaced or withdrawn a decision on the same words and translation"},
		{"its entry is gone", func(t *testing.T, p *followProject) {
			db, err := p.a.ProjectDB(t.Context(), filepath.Dir(p.recipe))
			require.NoError(t, err)
			_, err = db.Raw().ExecContext(t.Context(), `DELETE FROM unit_decision WHERE json_extract(payload, '$.decision.reviewState') = 'approved'`)
			require.NoError(t, err)
		}, "the workspace no longer has its record"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			said := captureLog(t)
			p := newTranslatedProject(t, followFormats[0],
				[]string{"Moor the boat.", vest, vest}, []string{"Amarrez le bateau.", translated, translated})
			p.decide(p.texts()[1].key, ReviewDecisionApproved)
			p.decide(p.texts()[2].key, ReviewDecisionRejected)
			p.writeSource("Close the gate.", "Moor the boat.", vest, vest)
			require.NoError(t, p.a.RefileDecisions(t.Context(), p.recipe))
			require.Equal(t, "AR", p.verdicts(vest))
			require.Empty(t, said.String())

			tc.do(t, p)
			assert.Equal(t, "-R", p.verdicts(vest))
			require.NoError(t, p.a.RefileDecisions(t.Context(), p.recipe))
			assert.Equal(t, "-R", p.verdicts(vest))
			assert.Equal(t, 1, strings.Count(said.String(), "a decision was dropped"), said.String())
			assert.Contains(t, said.String(), tc.said)
			assert.Contains(t, said.String(), "file=docs/harbor.md language=fr block="+p.texts()[2].key)

			said.Reset()
			require.NoError(t, p.a.RefileDecisions(t.Context(), p.recipe))
			assert.Empty(t, said.String(), "it is named once")
		})
	}
}

// Equal texts with equal translations stand next to each other, some decided and
// some not, and the document changes around them or among them. A filing before
// the run keeps each verdict with its own text while there are as many of them as
// before. One more or one fewer leaves verdicts that agree on as many texts as had
// one, and drops those that differ, each with a warning.
func TestDecisionsFollow_EqualNeighbors(t *testing.T) {
	const moor, vest, sign, gate, translated = "Moor the boat.", "Wear a vest.", "Sign the list.", "Close the gate.", "Portez un gilet."
	tests := []struct {
		name, had string
		after     []string
		want      string
		// dropped is the number of verdicts a warning names.
		dropped int
	}{
		{"above, the second approved", "-A", []string{gate, moor, vest, vest, sign}, "-A", 0},
		{"above, the first approved", "A-", []string{gate, moor, vest, vest, sign}, "A-", 0},
		{"above, the second rejected", "-R", []string{gate, moor, vest, vest, sign}, "-R", 0},
		{"above, the last two approved", "-AA", []string{gate, moor, vest, vest, vest, sign}, "-AA", 0},
		{"one more in front, different", "RA", []string{moor, vest, vest, vest, sign}, "---", 2},
		{"one more behind, different", "AR", []string{moor, vest, vest, vest, sign}, "---", 2},
		{"one more, one undecided", "-A", []string{moor, vest, vest, vest, sign}, "---", 1},
		{"one more, both approved", "AA", []string{moor, vest, vest, vest, sign}, "AA-", 0},
		{"one more, both rejected", "RR", []string{moor, vest, vest, vest, sign}, "RR-", 0},
		{"one more elsewhere", "RA", []string{moor, vest, vest, sign, gate, vest}, "RA-", 0},
		{"one fewer, different", "RAA", []string{moor, vest, vest, sign}, "--", 3},
		{"one fewer, all approved", "AAA", []string{moor, vest, vest, sign}, "AA", 0},
		{"one fewer, one undecided", "A-", []string{moor, vest, sign}, "-", 1},
		{"one more above, both approved", "AA", []string{vest, moor, vest, vest, sign}, "-AA", 0},
		{"one more above, different", "RA", []string{vest, moor, vest, vest, sign}, "-RA", 0},
		{"nothing", "R-A", []string{moor, vest, vest, vest, sign}, "R-A", 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			said := captureLog(t)

			texts, french := []string{moor}, []string{"Amarrez le bateau."}
			for range tc.had {
				texts, french = append(texts, vest), append(french, translated)
			}
			p := newTranslatedProject(t, followFormats[0], append(texts, sign), append(french, "Signez la liste."))
			for i, verdict := range tc.had {
				if is := map[rune]string{'A': ReviewDecisionApproved, 'R': ReviewDecisionRejected}[verdict]; is != "" {
					p.decide(p.texts()[1+i].key, is)
				}
			}
			require.Equal(t, tc.had, p.verdicts(vest))

			p.writeSource(tc.after...)
			require.NoError(t, p.a.RefileDecisions(t.Context(), p.recipe))
			assert.Equal(t, tc.want, p.verdicts(vest), "before the run writes")
			assert.Equal(t, tc.dropped, strings.Count(said.String(), "a decision was dropped"), said.String())

			p.run()
			if !strings.Contains(tc.want, "R") {
				assert.Equal(t, tc.want, p.verdicts(vest), "after the run")
			}
			entries := p.entries()
			require.NoError(t, p.a.RefileDecisions(t.Context(), p.recipe))
			assert.Equal(t, entries, p.entries(), "a second filing writes nothing")
		})
	}
}

// A run drafts the rejected one of two equal texts again. The decision still names
// the translation it turned down, and the approval of the other text stays there
// when a paragraph is added above both.
func TestDecisionsFollow_ARedraftedEqualNeighbor(t *testing.T) {
	const moor, vest, sign, translated = "Moor the boat.", "Wear a vest.", "Sign the list.", "Portez un gilet."
	p := newTranslatedProject(t, followFormats[0], []string{moor, vest, vest, sign}, []string{"Amarrez le bateau.", translated, translated, "Signez la liste."})
	p.decide(p.texts()[1].key, ReviewDecisionRejected)
	p.decide(p.texts()[2].key, ReviewDecisionApproved)
	p.run()
	texts := p.texts()
	require.NotEqual(t, translated, texts[1].target, "drafted again")
	require.Equal(t, translated, texts[2].target)
	require.Equal(t, "rA", p.verdicts(vest))

	p.writeSource("Close the gate.", moor, vest, vest, sign)
	assert.Equal(t, "rA", p.verdicts(vest), "before the run writes")
	p.run()
	assert.Equal(t, "A", p.verdicts(vest)[1:], "after the run")
}

// run converges the project once, with the demo provider.
func (p *followProject) run() {
	p.t.Helper()
	proj, err := project.Load(p.recipe)
	require.NoError(p.t, err)
	cmd := NewEnvCommand(p.t.Context(), "up")
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	AddProjectFlag(cmd)
	require.NoError(p.t, cmd.Flags().Set(projectFlagName, p.recipe))
	require.NoError(p.t, p.a.RunDefaultFlowConverge(cmd, proj, p.recipe, ConvergeOptions{MaxPasses: 1, noChecks: true}))
}

// elsewhere is the project's files on another machine, with the committed
// record read in there.
func (p *followProject) elsewhere() *followProject {
	p.t.Helper()
	root := p.t.TempDir()
	require.NoError(p.t, os.CopyFS(root, os.DirFS(filepath.Dir(p.recipe))))
	devenvtest.AnotherDataRoot(p.t)
	q := &followProject{t: p.t, a: &App{}, recipe: filepath.Join(root, filepath.Base(p.recipe)), f: p.f}
	q.a.InitRegistries()
	p.t.Cleanup(q.a.Shutdown)
	st, _ := q.ledger()
	recorded, _, err := importDecisionRecord(p.t.Context(), st, project.LayoutAt(root).Export().UnitStateDir())
	require.NoError(p.t, err)
	require.Positive(p.t, recorded)
	return q
}
