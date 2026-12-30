package host

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// catalogFormat is a format that has the translations of a text beside its
// original, in one file.
type catalogFormat struct {
	name, file string
	// before and after are what stands around an original in the file.
	before, after string
	// text is the file with two texts, and entry a further one.
	text, entry, end string
	// fleet is what follows the original "Fleet" in text, and translated the
	// same with a translation.
	fleet, translated string
}

var catalogFormats = []catalogFormat{
	{
		name: "xcstrings", file: "App.xcstrings", before: `"value":"`, after: `"`,
		text: `{"sourceLanguage":"en-GB","version":"1.0","strings":{
  "fleet":{"localizations":{"en-GB":{"stringUnit":{"state":"translated","value":"Fleet"}}}},
  "save":{"localizations":{"en-GB":{"stringUnit":{"state":"translated","value":"Save"}}}}}}`,
		entry: `"again":{"localizations":{"en-GB":{"stringUnit":{"state":"translated","value":"Our fleet"}}}},
  `,
		end:        `"save"`,
		fleet:      `"value":"Fleet"}}`,
		translated: `"value":"Fleet"}},"nb":{"stringUnit":{"state":"translated","value":"Skogen"}}`,
	},
	{
		name: "xliff", file: "app.xlf", before: `<source>`, after: `</source>`,
		text: `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="app" source-language="en-GB" target-language="nb" datatype="plaintext">
    <body>
      <trans-unit id="fleet"><source>Fleet</source></trans-unit>
      <trans-unit id="save"><source>Save</source></trans-unit>
    </body>
  </file>
</xliff>
`,
		entry: `<trans-unit id="again"><source>Our fleet</source></trans-unit>
      `,
		end:        `<trans-unit id="save">`,
		fleet:      `<source>Fleet</source>`,
		translated: `<source>Fleet</source><target>Skogen</target>`,
	},
}

// catalogLoop is a project with one file that has the original texts and their
// Norwegian translations.
type catalogLoop struct {
	*editedLoop
	format catalogFormat
	calls  *atomic.Int64
}

func newCatalogLoop(t *testing.T, f catalogFormat) *catalogLoop {
	t.Helper()
	p := &catalogLoop{editedLoop: newUntranslatedLoop(t), format: f, calls: &atomic.Int64{}}
	require.NoError(t, os.Remove(filepath.Join(p.dir, "src", "app.json")))
	p.project(func(proj *project.KapiProject) {
		proj.Collections = []project.Collection{{Name: "app", Path: "src/" + f.file, Target: "src/" + f.file}}
	})
	p.writes(f.text)
	t.Cleanup(aiprovider.AddRecorder(func(context.Context, aiprovider.Exchange) { p.calls.Add(1) }))
	return p
}

func (p *catalogLoop) path() string { return filepath.Join(p.dir, "src", p.format.file) }

func (p *catalogLoop) content() string {
	p.t.Helper()
	data, err := os.ReadFile(p.path())
	require.NoError(p.t, err)
	return string(data)
}

func (p *catalogLoop) writes(text string) {
	p.t.Helper()
	require.NoError(p.t, os.WriteFile(p.path(), []byte(text), 0o644))
}

// changes replaces an original in the file.
func (p *catalogLoop) changes(from, to string) {
	p.t.Helper()
	text := strings.ReplaceAll(p.content(), `"value" : "`, `"value":"`)
	from, to = p.format.before+from+p.format.after, p.format.before+to+p.format.after
	require.Equal(p.t, 1, strings.Count(text, from), text)
	p.writes(strings.Replace(text, from, to, 1))
}

// repeats adds a text with the original "Our fleet".
func (p *catalogLoop) repeats() {
	p.t.Helper()
	text := p.content()
	require.Equal(p.t, 1, strings.Count(text, p.format.end), text)
	p.writes(strings.Replace(text, p.format.end, p.format.entry+p.format.end, 1))
}

func (p *catalogLoop) unit() VerifyUnit {
	p.t.Helper()
	proj, err := project.Load(p.recipe)
	require.NoError(p.t, err)
	units, err := p.a.deliveredUnits(proj, p.dir)
	require.NoError(p.t, err)
	require.NotEmpty(p.t, units)
	return units[0]
}

// translations are the Norwegian texts of the file.
func (p *catalogLoop) translations() map[string]string { p.t.Helper(); return p.inLanguage("nb") }

func (p *catalogLoop) inLanguage(locale string) map[string]string {
	p.t.Helper()
	u := p.unit()
	u.Locale = locale
	blocks, missing, _, err := p.a.readBilingual(p.t.Context(), u, false)
	require.NoError(p.t, err)
	require.False(p.t, missing)
	out := map[string]string{}
	for _, b := range blocks {
		out[p.nameOf(b)] = b.TargetText(model.LocaleID(locale))
	}
	return out
}

func (p *catalogLoop) nameOf(b *model.Block) string {
	for _, name := range []string{"fleet", "save", "again"} {
		if strings.Contains(blockKey(b), name) || strings.Contains(b.ID, name) || strings.Contains(b.Name, name) {
			return name
		}
	}
	p.t.Fatalf("no text is named %q %q %q", blockKey(b), b.ID, b.Name)
	return ""
}

// stale is how many translations `kapi status` counts as stale.
func (p *catalogLoop) stale() int {
	p.t.Helper()
	proj, err := project.Load(p.recipe)
	require.NoError(p.t, err)
	units, err := p.a.deliveredUnits(proj, p.dir)
	require.NoError(p.t, err)
	coverage, err := p.a.ComputeShipCoverage(p.t.Context(), proj, p.dir, units, nil)
	require.NoError(p.t, err)
	n := 0
	for _, c := range coverage {
		n += c.Stale
	}
	return n
}

// remembered are the translations that the content memory has of an original.
func (p *catalogLoop) remembered(original string) []string {
	p.t.Helper()
	db, err := p.a.ProjectDB(p.t.Context(), p.dir)
	require.NoError(p.t, err)
	entries, err := db.Memory().FullScoreEntries(p.t.Context(), []model.Run{{Text: &model.TextRun{Text: original}}}, "en-GB")
	require.NoError(p.t, err)
	var out []string
	for _, e := range entries {
		if e.HasLocale("nb") {
			out = append(out, e.VariantText("nb"))
		}
	}
	return out
}

// runs is `kapi up`, and returns how many requests it sent to the model.
func (p *catalogLoop) runs() int64 {
	p.t.Helper()
	before := p.calls.Load()
	p.up()
	return p.calls.Load() - before
}

// decides records the decision of a person on the translation of "fleet".
func (p *catalogLoop) decides(d *change.Decide) {
	p.t.Helper()
	p.records(change.KindDecide, d, changePerson)
}

// records applies a change to the translation of "fleet".
func (p *catalogLoop) records(kind change.Kind, body change.Body, who change.Actor) {
	p.t.Helper()
	svc, err := p.a.ChangeService(p.t.Context(), ChangeServiceOptions{Project: p.recipe, Origin: "desktop"})
	require.NoError(p.t, err)
	page, err := svc.Read(p.t.Context(), change.ReadRequest{Doc: "src/" + p.format.file, Editions: []model.EditionKey{{Locale: "nb"}}})
	require.NoError(p.t, err)
	for _, b := range page.Blocks {
		if !strings.Contains(b.Ref.Block, "fleet") {
			continue
		}
		ref := b.Ref
		ref.Edition = model.EditionKey{Locale: "nb"}
		res, err := svc.Apply(p.t.Context(), change.Set{Ops: []change.Op{{Kind: kind, At: ref,
			IfMatch: b.Editions["nb"].Rev, Basis: b.Rev, Body: body}}}, who)
		require.NoError(p.t, err)
		require.Equal(p.t, change.SetApplied, res.Status, "%+v", res.Ops)
		return
	}
	p.t.Fatalf("no text is named fleet: %+v", page.Blocks)
}

func eachCatalog(t *testing.T, test func(t *testing.T, p *catalogLoop)) {
	t.Helper()
	for _, f := range catalogFormats {
		for _, materialize := range []string{project.MaterializeOnConverge, project.MaterializeManual} {
			t.Run(f.name+"/"+materialize, func(t *testing.T) {
				p := newCatalogLoop(t, f)
				p.project(func(proj *project.KapiProject) { proj.Defaults.Materialize = materialize })
				test(t, p)
			})
		}
	}
}

// The original of a text changes in a file that has its translations beside it.
// The next run translates the text again, once.
func TestUp_TranslatesAChangedTextOfACatalogAgain(t *testing.T) {
	eachCatalog(t, func(t *testing.T, p *catalogLoop) {
		require.Positive(t, p.runs())
		p.merge()
		first := p.translations()
		require.NotEmpty(t, first["fleet"])
		require.Zero(t, p.stale())

		p.changes("Fleet", "Our fleet")
		require.Equal(t, 1, p.stale())
		plan, err := p.a.UpPlan(t.Context(), p.recipe, "en-GB")
		require.NoError(t, err)
		assert.Equal(t, 1, plan.Totals.AIRemaining)

		assert.Equal(t, int64(1), p.runs(), "one text needs a translation")
		p.merge()
		second := p.translations()
		assert.NotEmpty(t, second["fleet"])
		assert.NotEqual(t, first["fleet"], second["fleet"])
		assert.Equal(t, first["save"], second["save"])
		assert.Zero(t, p.stale())
		assert.Zero(t, p.runs(), "the text is translated")

		assert.NotContains(t, p.remembered("Our fleet"), first["fleet"])
		p.repeats()
		assert.Zero(t, p.runs(), "the content memory has the text")
		p.merge()
		assert.Equal(t, second["fleet"], p.translations()["again"])
	})
}

// The languages of a run share one file, and only the first of them to read it
// writes the parse cache. The run translates the text again in the others too.
func TestUp_TranslatesAChangedTextOfACatalogWithoutTheParseCache(t *testing.T) {
	eachCatalog(t, func(t *testing.T, p *catalogLoop) {
		p.up()
		p.merge()
		first := p.translations()["fleet"]
		p.withoutParseCache()
		p.changes("Fleet", "Our fleet")

		assert.Equal(t, int64(1), p.runs(), "one text needs a translation")
		p.merge()
		assert.NotEqual(t, first, p.translations()["fleet"])
		assert.Zero(t, p.stale())
	})
}

// withoutParseCache puts a file where the parse cache has its directory.
func (p *catalogLoop) withoutParseCache() {
	p.t.Helper()
	layout, err := project.ResolveLayout(p.dir)
	require.NoError(p.t, err)
	dir, err := ParseCacheDir(layout)
	require.NoError(p.t, err)
	require.NoError(p.t, os.RemoveAll(dir))
	require.NoError(p.t, os.WriteFile(dir, nil, 0o600))
}

// A run that makes no translation leaves the one that the file has. That one
// stays stale, and is not on record as a translation of the new original.
func TestUp_ACatalogKeepsAStaleTranslationThatIsNotReplaced(t *testing.T) {
	noDraft := map[string]func(*project.KapiProject){
		"no step drafts": func(proj *project.KapiProject) {
			proj.Flows["translate"] = &flow.StepsSpec{Steps: []flow.FlowStep{{Tool: "recycle"}}}
		},
		"the original waits for approval": func(proj *project.KapiProject) {
			proj.Defaults.TranslateAfter = string(model.TranslateAfterEstablished)
		},
	}
	for name, change := range noDraft {
		t.Run(name, func(t *testing.T) {
			eachCatalog(t, func(t *testing.T, p *catalogLoop) {
				p.up()
				p.merge()
				first := p.translations()
				require.NotEmpty(t, first["fleet"])
				p.project(change)
				p.changes("Fleet", "Our fleet")
				edited := p.content()

				for range 2 {
					assert.Zero(t, p.runs())
					p.merge()
					assert.Equal(t, first, p.translations())
					assert.Equal(t, 1, p.stale())
					assert.Empty(t, p.remembered("Our fleet"))
				}
				assert.Equal(t, edited, p.content())
			})
		})
	}
}

// A run that fails leaves the file as it is.
func TestUp_ACatalogIsUnchangedWhenTheModelFails(t *testing.T) {
	eachCatalog(t, func(t *testing.T, p *catalogLoop) {
		p.up()
		p.merge()
		p.changes("Fleet", "Our fleet")
		edited := p.content()
		p.project(func(proj *project.KapiProject) {
			proj.Flows["translate"].Steps[1].Config["provider"] = "no-such-provider"
		})
		proj, err := project.Load(p.recipe)
		require.NoError(t, err)
		require.Error(t, p.a.RunDefaultFlowConverge(p.cmd, proj, p.recipe, ConvergeOptions{noChecks: true}))
		assert.Equal(t, edited, p.content())
		assert.Equal(t, 1, p.stale())
		p.merge()
		assert.Empty(t, p.remembered("Our fleet"))
	})
}

// A translation that a reviewer rejected is drafted again in such a file too.
func TestUp_TranslatesARejectedTextOfACatalogAgain(t *testing.T) {
	eachCatalog(t, func(t *testing.T, p *catalogLoop) {
		p.up()
		p.merge()
		drafted := p.translations()["fleet"]
		require.Equal(t, 1, strings.Count(p.content(), drafted), p.content())
		p.writes(strings.Replace(p.content(), drafted, "Hele skogen", 1))
		require.Equal(t, "Hele skogen", p.translations()["fleet"])
		p.decides(&change.Decide{Outcome: change.OutcomeReject, Reasons: []string{"meaning"}})

		p.up()
		p.merge()
		assert.Equal(t, drafted, p.translations()["fleet"])
	})
}

// It is drafted again also when kapi wrote none of the translations in the file.
func TestUp_TranslatesARejectedTextOfACatalogThatKapiDidNotWrite(t *testing.T) {
	eachCatalog(t, func(t *testing.T, p *catalogLoop) {
		p.writes(strings.Replace(p.format.text, p.format.fleet, p.format.translated, 1))
		require.Equal(t, "Skogen", p.translations()["fleet"])
		p.decides(&change.Decide{Outcome: change.OutcomeReject, Reasons: []string{"meaning"}})

		p.up()
		p.merge()
		assert.NotEqual(t, "Skogen", p.translations()["fleet"])
	})
}

// A translation that somebody wrote after the original changed is current, and
// a run leaves it.
func TestUp_ACatalogKeepsATranslationOfTheNewOriginal(t *testing.T) {
	eachCatalog(t, func(t *testing.T, p *catalogLoop) {
		p.up()
		p.merge()
		drafted := p.translations()["fleet"]
		p.changes("Fleet", "Our fleet")
		require.Equal(t, 1, p.stale())
		p.writes(strings.Replace(p.content(), drafted, "Hele flåten", 1))
		p.decides(&change.Decide{Outcome: change.OutcomeEstablish})
		require.Zero(t, p.stale())
		assert.Zero(t, p.runs())
		p.merge()
		assert.Equal(t, "Hele flåten", p.translations()["fleet"])
	})
}

// A run leaves the wording that somebody edited, also when its original changed
// after the edit. The text stays stale until a person looks at it.
func TestUp_ACatalogKeepsAnEditedTranslationWhoseOriginalChanged(t *testing.T) {
	for name, who := range map[string]change.Actor{"a person": changePerson, "an agent": {Kind: change.ActorAgent, Name: "claude"}} {
		t.Run(name, func(t *testing.T) {
			eachCatalog(t, func(t *testing.T, p *catalogLoop) {
				p.up()
				p.merge()
				p.records(change.KindSetContent, &change.SetContent{Text: new("Hele flåten")}, who)
				require.Equal(t, "Hele flåten", p.translations()["fleet"])
				p.changes("Fleet", "Our fleet")
				for range 2 {
					require.Equal(t, 1, p.stale())
					assert.Zero(t, p.runs())
					p.merge()
					assert.Equal(t, "Hele flåten", p.translations()["fleet"])
				}
			})
		})
	}
}

// An earlier kapi stored the old translation for the new original. A run does
// not reuse that copy, and the plan does not count it.
func TestUp_DoesNotReuseTheCopyOfAStaleTranslation(t *testing.T) {
	eachCatalog(t, func(t *testing.T, p *catalogLoop) {
		p.up()
		p.merge()
		first := p.translations()["fleet"]
		p.copiesForOriginal("Our fleet")
		p.changes("Fleet", "Our fleet")

		plan, err := p.a.UpPlan(t.Context(), p.recipe, "en-GB")
		require.NoError(t, err)
		assert.Equal(t, 1, plan.Totals.AIRemaining)
		assert.Zero(t, plan.Totals.Drafts)
		assert.Equal(t, int64(1), p.runs())
		p.merge()
		assert.NotEqual(t, first, p.translations()["fleet"])
		assert.NotContains(t, p.remembered("Our fleet"), first)
	})
}

// copiesForOriginal stamps the stored translation of "fleet" with another
// original.
func (p *catalogLoop) copiesForOriginal(original string) {
	p.t.Helper()
	db, err := p.a.ProjectDB(p.t.Context(), p.dir)
	require.NoError(p.t, err)
	sess, err := db.BlocksAutocommit().Begin(p.t.Context())
	require.NoError(p.t, err)
	defer sess.Close()
	kind, copied := blockstore.TargetOverlayKind("nb"), 0
	var stored []blockstore.Overlay
	for o, err := range sess.ListOverlays(kind) {
		require.NoError(p.t, err)
		stored = append(stored, o)
	}
	for _, o := range stored {
		var t blockstore.TargetOverlay
		require.NoError(p.t, json.Unmarshal(o.Payload, &t))
		if t.Source != blockstore.SourceStamp("Fleet") {
			continue
		}
		t.Source = blockstore.SourceStamp(original)
		o.Payload, err = json.Marshal(t)
		require.NoError(p.t, err)
		require.NoError(p.t, sess.PutOverlay(o))
		copied++
	}
	require.Equal(p.t, 1, copied)
}

// A flow of checks reads each translation as the file has it.
func TestChainFeedback_AFlowOfChecksReplacesNothing(t *testing.T) {
	p := newCatalogLoop(t, catalogFormats[0])
	p.up()
	p.changes("Fleet", "Our fleet")
	proj, err := project.Load(p.recipe)
	require.NoError(t, err)
	inputs := []string{p.path()}
	translate, err := p.a.chainFeedback(t.Context(), proj.Flows["translate"], proj, p.dir, "nb", inputs)
	require.NoError(t, err)
	assert.Len(t, translate.Owed, 1)
	checks, err := p.a.chainFeedback(t.Context(), &flow.StepsSpec{Steps: []flow.FlowStep{{Tool: "qa-check"}}}, proj, p.dir, "nb", inputs)
	require.NoError(t, err)
	assert.Empty(t, checks.Owed)
}

// A text that three drafts were rejected for waits for a person, and keeps the
// wording that the file has.
func TestUp_ACatalogKeepsATextThatIsLeftForAPerson(t *testing.T) {
	eachCatalog(t, func(t *testing.T, p *catalogLoop) {
		p.up()
		p.merge()
		wording := p.translations()["fleet"]
		for _, rejected := range []string{"Skogen", "Hele skogen", "Skogen vår"} {
			p.writes(strings.Replace(p.content(), wording, rejected, 1))
			p.decides(&change.Decide{Outcome: change.OutcomeReject, Reasons: []string{"meaning"}})
			wording = rejected
		}
		assert.Zero(t, p.runs())
		p.merge()
		assert.Equal(t, wording, p.translations()["fleet"])
	})
}

// kapi up --print-ops prints the new translation as a change to the one the
// file has, and prints nothing for a text it does not translate.
func TestUp_PrintsTheReplacementOfAStaleTranslationInACatalog(t *testing.T) {
	eachCatalog(t, func(t *testing.T, p *catalogLoop) {
		p.up()
		p.merge()
		first := p.translations()["fleet"]
		p.changes("Fleet", "Our fleet")
		set := printRun(t, p.a, p.cmd, func() error { return p.a.ExecuteUp(p.cmd, p.recipe) })
		require.Len(t, set.Ops, 1)
		assert.Equal(t, p.revisionOf(first), set.Ops[0].IfMatch)
		assert.Equal(t, first, p.translations()["fleet"])
		applyPrinted(t, p.a, p.recipe, set)
		assert.NotEqual(t, first, p.translations()["fleet"])
		assert.Zero(t, p.stale())

		p.changes("Save", "Save it")
		p.project(func(proj *project.KapiProject) {
			proj.Flows["translate"] = &flow.StepsSpec{Steps: []flow.FlowStep{{Tool: "recycle"}}}
		})
		assert.Empty(t, printRun(t, p.a, p.cmd, func() error { return p.a.ExecuteUp(p.cmd, p.recipe) }).Ops)
	})
}

// A person asks for a new draft of one text. The run leaves every other one, and
// does not store its stale translation for the new original.
func TestRedraft_LeavesAStaleTextOfACatalog(t *testing.T) {
	eachCatalog(t, func(t *testing.T, p *catalogLoop) {
		p.up()
		p.merge()
		first := p.translations()
		p.changes("Fleet", "Our fleet")
		save := ""
		blocks, _, err := p.a.bilingualBlocks(t.Context(), p.unit())
		require.NoError(t, err)
		for _, b := range blocks {
			if p.nameOf(b) == "save" {
				save = blockKey(b)
			}
		}
		_, err = p.a.Redraft(t.Context(), p.recipe, RedraftRequest{Decision: "src/" + p.format.file + "|" + save + "|nb"})
		require.NoError(t, err)
		assert.Equal(t, first["fleet"], p.translations()["fleet"])
		assert.Equal(t, 1, p.stale())
		p.merge()
		assert.Equal(t, 1, p.stale())
		assert.Empty(t, p.remembered("Our fleet"))
	})
}

// Two languages of one catalog: the run replaces the stale translation of one,
// and leaves the one that somebody wrote for the new original in the other.
func TestUp_ReplacesAStaleTranslationInOneLanguageOfACatalog(t *testing.T) {
	p := newCatalogLoop(t, catalogFormats[0])
	p.project(func(proj *project.KapiProject) { proj.Defaults.TargetLanguages = []model.LocaleID{"nb", "de"} })
	p.up()
	drafted := p.inLanguage("nb")["fleet"]
	german := p.inLanguage("de")["fleet"]
	require.NotEqual(t, drafted, german)
	p.changes("Fleet", "Our fleet")
	require.Equal(t, 2, p.stale())
	p.writes(strings.Replace(p.content(), drafted, "Hele flåten", 1))
	p.decides(&change.Decide{Outcome: change.OutcomeEstablish})
	require.Equal(t, 1, p.stale())

	assert.Equal(t, int64(1), p.runs())
	assert.Equal(t, "Hele flåten", p.inLanguage("nb")["fleet"])
	assert.NotEqual(t, german, p.inLanguage("de")["fleet"])
	assert.NotEmpty(t, p.inLanguage("de")["fleet"])
	assert.Zero(t, p.stale())
}

// The original of an approved translation changes. A catalog has the outcome
// that a project with one file for each language has.
func TestUp_AnApprovedTranslationOfACatalogIsReplacedAsInAFileOfItsOwn(t *testing.T) {
	for _, materialize := range []string{project.MaterializeOnConverge, project.MaterializeManual} {
		t.Run(materialize, func(t *testing.T) {
			own := newEditedLoop(t)
			own.project(func(proj *project.KapiProject) { proj.Defaults.Materialize = materialize })
			own.approves()
			first := own.file()["fleet"]
			own.source("Our fleet", "Save")
			own.up()
			afterUp := own.file()["fleet"]
			own.merge()
			afterMerge := own.file()["fleet"]

			p := newCatalogLoop(t, catalogFormats[0])
			p.project(func(proj *project.KapiProject) { proj.Defaults.Materialize = materialize })
			p.up()
			p.merge()
			p.decides(&change.Decide{Outcome: change.OutcomeEstablish})
			require.Equal(t, first, p.translations()["fleet"])
			p.changes("Fleet", "Our fleet")
			p.up()
			assert.Equal(t, afterUp, p.translations()["fleet"])
			p.merge()
			assert.Equal(t, afterMerge, p.translations()["fleet"])
			t.Logf("%s: %q, after the run %q, after the merge %q", materialize, first, afterUp, afterMerge)
		})
	}
}
