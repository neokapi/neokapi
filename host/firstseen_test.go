package host

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/state"
)

// Translations that somebody made by hand, before kapi or beside it (#5678). kapi
// has no write and no decision on record for them.

// newHandMade is the project of newUntranslatedLoop with a Norwegian file that
// somebody wrote. kapi has never run in it.
func newHandMade(t *testing.T) *editedLoop {
	t.Helper()
	p := newUntranslatedLoop(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(p.target()), 0o755))
	p.byHand(map[string]string{"fleet": "Flåten", "save": "Lagre"})
	return p
}

// byHand writes the whole Norwegian file.
func (p *editedLoop) byHand(texts map[string]string) {
	p.t.Helper()
	data, err := json.Marshal(texts)
	require.NoError(p.t, err)
	require.NoError(p.t, os.WriteFile(p.target(), data, 0o644))
}

// byHandMarks lists the blocks that Review marks, and how many of them status, a
// plan and a run count. They all have to agree.
func (p *editedLoop) byHandMarks() []string {
	p.t.Helper()
	got := p.stands()
	assert.Equal(p.t, got.review, got.left, "each of them waits for a person")
	assert.Zero(p.t, got.status, "the coverage has them at their rung")
	assert.Zero(p.t, got.plan, "they are no work for a run")
	assert.Equal(p.t, len(got.review), got.waits, "the plan states them")
	assert.Equal(p.t, len(got.review), p.counted(), "status counts them")
	return got.review
}

func (p *editedLoop) counted() int {
	p.t.Helper()
	proj, err := project.Load(p.recipe)
	require.NoError(p.t, err)
	units, err := p.a.deliveredUnits(proj, p.dir)
	require.NoError(p.t, err)
	coverage, err := p.a.ComputeShipCoverage(p.t.Context(), proj, p.dir, units, nil)
	require.NoError(p.t, err)
	n := 0
	for _, c := range coverage {
		n += c.OriginalChanged
	}
	return n
}

func TestByHand_AChangedOriginalWaitsForAPerson(t *testing.T) {
	for name, ship := range shipGates {
		t.Run(name, func(t *testing.T) {
			p := newHandMade(t)
			p.project(func(proj *project.KapiProject) { proj.ShipGate = ship })
			sent := p.prompts()
			p.up()
			assert.Empty(t, p.byHandMarks(), "a first run marks nothing")
			shipped := p.stands().ships

			p.source("Our fleet", "Save")
			assert.Equal(t, []string{"fleet"}, p.byHandMarks(), "before a run")
			for range 2 {
				out := p.up()
				assert.Equal(t, 1, out.OriginalChangedUnits())
				assert.Zero(t, out.StaleUnits())
				assert.Equal(t, []string{"fleet"}, p.byHandMarks())
				assert.Equal(t, []string{"fleet"}, p.marks(), "the document view")
				assert.Equal(t, shipped, p.stands().ships, "no ship gate fails for it")
			}

			// Another block of the file changes, so the run writes the file again.
			p.source("Our fleet", "Save the plan")
			p.up()
			assert.Equal(t, []string{"fleet", "save"}, p.byHandMarks())
			assert.Equal(t, map[string]string{"fleet": "Flåten", "save": "Lagre"}, p.file())
			assert.Empty(t, p.memory("Our fleet"), "the content memory has no wrong pair")
			assert.Empty(t, p.memory("Save the plan"))
			assert.Equal(t, []string{"Flåten"}, p.memory("Fleet"))
			assert.Empty(t, sent(), "nothing goes to a model")

			p.source("Fleet", "Save the plan")
			assert.Equal(t, []string{"save"}, p.byHandMarks(), "the original changed back")
			p.byHand(map[string]string{"fleet": "Flåten", "save": "Lagre planen"})
			assert.Empty(t, p.byHandMarks(), "somebody edited the translation")
			p.up()
			assert.Empty(t, p.byHandMarks())
			assert.Equal(t, []string{"Lagre planen"}, p.memory("Save the plan"))
		})
	}
}

// The content memory has each finished translation, so a run that drafts another
// block of the file recycles them. They stay the work of whoever made them.
func TestByHand_ARunThatRecyclesTheTranslation(t *testing.T) {
	puts := func(p *editedLoop, texts string) {
		p.t.Helper()
		require.NoError(p.t, os.WriteFile(filepath.Join(p.dir, "src", "app.json"), []byte(texts), 0o644))
	}
	for _, forgotten := range []bool{false, true} {
		t.Run(fmt.Sprintf("an older kapi ran before %t", forgotten), func(t *testing.T) {
			p := newHandMade(t)
			puts(p, `{"fleet":"Fleet","save":"Save","port":"Port"}`)
			p.up()
			p.merge()
			require.Contains(t, p.file()["port"], "Port")
			require.Empty(t, p.byHandMarks())
			if forgotten {
				p.forgetFirst()
			}

			puts(p, `{"fleet":"Our fleet","save":"Save","port":"Port","crew":"Crew"}`)
			sent := p.prompts()
			for range 2 {
				assert.Equal(t, []string{"fleet"}, p.byHandMarks())
				p.up()
				p.merge()
				assert.Equal(t, "Flåten", p.file()["fleet"])
				assert.Contains(t, p.file()["crew"], "Crew")
			}
			assert.Empty(t, p.memory("Our fleet"))
			for _, prompt := range sent() {
				assert.NotContains(t, prompt, "Our fleet")
			}

			// The draft of the run is not the work of a person.
			puts(p, `{"fleet":"Fleet","save":"Save","port":"Our port","crew":"Crew"}`)
			assert.Equal(t, 1, p.stands().plan)
			p.up()
			p.merge()
			assert.Contains(t, p.file()["port"], "Our")
			assert.Empty(t, p.byHandMarks())
		})
	}
}

// comesTo records a run that came to the translation the file has for a text, as the
// translation of the original it has now.
func (p *editedLoop) comesTo(producer model.Origin) {
	p.t.Helper()
	ctx, nb := p.t.Context(), model.EditionKey{Locale: "nb"}
	proj, err := project.Load(p.recipe)
	require.NoError(p.t, err)
	units, err := p.a.deliveredUnits(proj, p.dir)
	require.NoError(p.t, err)
	require.Len(p.t, units, 1)
	blocks, _, err := p.a.bilingualBlocks(ctx, units[0])
	require.NoError(p.t, err)
	b := blocks[slices.IndexFunc(blocks, func(b *model.Block) bool { return blockKey(b) == "fleet" })]
	ed, _ := b.Edition(nb)
	ed.Origin = producer
	b.SetEdition(nb, ed)
	at, rev := change.Ref{Doc: "src/app.json", Block: "fleet", Edition: nb}, model.EditionRevision(b, nb)
	rec, err := p.a.EditRecorder(ctx, p.dir)
	require.NoError(p.t, err)
	_, err = rec.Record(ctx, change.Record{
		Actor: flowActor("translate"), Origin: flowOrigin("translate"),
		Docs: []change.DocResult{{Doc: at.Doc, Home: "file", Written: true}},
		Transitions: []change.Transition{{Ref: at, Role: change.RoleDerived, BeforeRev: rev, AfterRev: rev,
			Basis: model.RunsRevision(model.EditionKey{Locale: "en-GB"}, b.SourceRuns()), ContentHash: state.SourceHash("Our fleet"), Block: b, Ops: []change.Kind{change.KindSetContent}}},
	})
	require.NoError(p.t, err)
}

// An older kapi takes a changed original with its old translation into the content
// memory and recycles the pair. That shows nothing new. A model that comes to the
// words by itself made a translation of the present original.
func TestByHand_ARunThatComesToTheSameWords(t *testing.T) {
	for _, tc := range []struct {
		producer model.Origin
		marked   []string
	}{
		{model.Origin{Kind: model.OriginMemory, Tool: "recycle"}, []string{"fleet"}},
		{model.Origin{Kind: model.OriginAI, Engine: "demo"}, nil},
	} {
		t.Run(tc.producer.Kind, func(t *testing.T) {
			p := newHandMade(t)
			p.up()
			p.source("Our fleet", "Save")
			p.up()
			p.comesTo(tc.producer)
			for range 2 {
				assert.Equal(t, tc.marked, p.byHandMarks())
				p.up()
			}
			p.source("The whole fleet", "Save")
			assert.Equal(t, []string{"fleet"}, p.byHandMarks(), "it is still not the draft of a run")
		})
	}
}

// A run that drafts another block writes the whole file. The translation made by
// hand stays in it.
func TestByHand_ARunForAnotherBlockLeavesTheTranslation(t *testing.T) {
	p := newHandMade(t)
	p.up()
	p.source("Our fleet", "Save")
	p.up()
	require.NoError(t, os.WriteFile(filepath.Join(p.dir, "src", "app.json"), []byte(`{"fleet":"Our fleet","save":"Save","port":"Port"}`), 0o644))
	sent := p.prompts()
	p.up()
	p.merge()
	assert.Equal(t, "Flåten", p.file()["fleet"])
	assert.Equal(t, "Lagre", p.file()["save"])
	assert.Contains(t, p.file()["port"], "Port")
	for _, prompt := range sent() {
		assert.NotContains(t, prompt, `"fleet"`)
	}
	assert.Equal(t, []string{"fleet"}, p.byHandMarks())
	assert.Empty(t, p.memory("Our fleet"))
}

func TestByHand_AnApprovalEndsTheMark(t *testing.T) {
	p := newHandMade(t)
	p.up()
	p.source("Our fleet", "Save")
	p.up()
	p.approves()
	assert.Empty(t, p.byHandMarks())
	p.up()
	assert.Empty(t, p.byHandMarks())
	assert.Equal(t, "Flåten", p.file()["fleet"])
	p.source("Our fleet", "Save the plan")
	p.up()
	assert.Equal(t, []string{"save"}, p.byHandMarks())
	assert.Equal(t, []string{"Flåten"}, p.memory("Our fleet"), "a person said that the two belong together")
}

func TestByHand_ANewDraftOnRequest(t *testing.T) {
	p := newHandMade(t)
	p.up()
	p.source("Our fleet", "Save")
	p.up()
	p.asks()
	p.up()
	p.merge()
	assert.Contains(t, p.file()["fleet"], "Our")
	assert.Equal(t, "Lagre", p.file()["save"])
	assert.Empty(t, p.byHandMarks())
}

// The output of status, a run, a plan and the ship check state the number, and the
// check does not fail for it.
func TestByHand_WhatThePersonReads(t *testing.T) {
	p := newHandMade(t)
	p.project(func(proj *project.KapiProject) { proj.ShipGate = gate.Gate{"translated": {Pct: 100}} })
	p.up()
	p.source("Our fleet", "Save")
	out := p.up()
	var text bytes.Buffer
	require.NoError(t, out.FormatText(&text))
	assert.Contains(t, text.String(), "1 block(s) have a translation that was made by hand, and their source changed after kapi first read it.")
	assert.True(t, out.Converged)
}

// A finished project with many translations starts with no mark and no prompt.
func TestByHand_AFinishedProject(t *testing.T) {
	const blocks = 5000
	p := newHandMade(t)
	texts, translations := map[string]string{}, map[string]string{}
	for i := range blocks {
		texts[fmt.Sprintf("t%04d", i)] = fmt.Sprintf("Text number %d", i)
		translations[fmt.Sprintf("t%04d", i)] = fmt.Sprintf("Tekst nummer %d", i)
	}
	write := func() {
		data, err := json.Marshal(texts)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(p.dir, "src", "app.json"), data, 0o644))
	}
	write()
	p.byHand(translations)
	sent := p.prompts()
	p.up()
	assert.Zero(t, p.counted())
	texts["t0042"] = "Text number forty-two"
	write()
	assert.Equal(t, []string{"t0042"}, p.byHandMarks())
	p.up()
	assert.Equal(t, []string{"t0042"}, p.byHandMarks())
	assert.Empty(t, sent())
}

// newHandMadePage is a project with one Markdown page, whose blocks are named by
// their place, and a Norwegian page that somebody wrote. kapi has run in it once.
func newHandMadePage(t *testing.T, source, translation string) *editedLoop {
	t.Helper()
	p := newUntranslatedLoop(t)
	require.NoError(t, os.Remove(filepath.Join(p.dir, "src", "app.json")))
	p.project(func(proj *project.KapiProject) {
		proj.Collections = []project.Collection{{Name: "pages", Path: "src/*.md", Target: "out/{lang}/{path}.md"}}
	})
	p.page("src", source)
	p.page(filepath.Join("out", "nb"), translation)
	p.up()
	require.Empty(t, p.byHandMarks())
	return p
}

func (p *editedLoop) page(dir, text string) {
	p.t.Helper()
	require.NoError(p.t, os.MkdirAll(filepath.Join(p.dir, dir), 0o755))
	require.NoError(p.t, os.WriteFile(filepath.Join(p.dir, dir, "page.md"), []byte(text), 0o644))
}

func (p *editedLoop) translatedPage() string {
	p.t.Helper()
	data, err := os.ReadFile(filepath.Join(p.dir, "out", "nb", "page.md"))
	require.NoError(p.t, err)
	return string(data)
}

// markedTexts lists the originals that Review marks.
func (p *editedLoop) markedTexts() []string {
	p.t.Helper()
	proj, err := project.Load(p.recipe)
	require.NoError(p.t, err)
	units, err := p.a.deliveredUnits(proj, p.dir)
	require.NoError(p.t, err)
	queue, err := p.a.computeReviewQueue(p.t.Context(), proj, p.dir, units, nil, nil)
	require.NoError(p.t, err)
	var out []string
	for _, item := range queue {
		if item.Stale {
			out = append(out, item.Source)
		}
	}
	return out
}

// A block of a page takes the name of its neighbor once a paragraph is added above
// it. The mark stays with the text.
func TestByHand_ABlockNamedByItsPlace(t *testing.T) {
	const source, translation = "Fleet\n\nCrew\n\nHarbour\n", "Flåten\n\nMannskap\n\nHavn\n"
	added, addedToo := "Welcome\n\n", "Velkommen\n\n"
	for name, c := range map[string]struct {
		source, translation string
		marked              []string
	}{
		"nothing but the names changed":      {added + source, addedToo + translation, nil},
		"an original changed":                {strings.Replace(source, "Crew", "The crew", 1), translation, []string{"The crew"}},
		"an original changed and moved":      {added + strings.Replace(source, "Crew", "The crew", 1), addedToo + translation, []string{"The crew"}},
		"two originals changed and moved":    {added + "Our fleet\n\nThe crew\n\nHarbour\n", addedToo + translation, []string{"Our fleet", "The crew"}},
		"two blocks changed places":          {"Crew\n\nFleet\n\nHarbour\n", "Mannskap\n\nFlåten\n\nHavn\n", nil},
		"the original and the translation":   {strings.Replace(source, "Crew", "The crew", 1), strings.Replace(translation, "Mannskap", "Mannskapet", 1), nil},
		"a paragraph only in the original":   {added + source, translation, nil},
		"a paragraph less in both documents": {"Crew\n\nHarbour\n", "Mannskap\n\nHavn\n", nil},
	} {
		t.Run(name, func(t *testing.T) {
			p := newHandMadePage(t, source, translation)
			p.page("src", c.source)
			p.page(filepath.Join("out", "nb"), c.translation)
			assert.Equal(t, c.marked, p.markedTexts(), "before a run")
			p.up()
			assert.Equal(t, c.marked, p.markedTexts())
			p.up()
			assert.Equal(t, c.marked, p.markedTexts())
			for _, text := range c.marked {
				assert.Empty(t, p.memory(text))
			}
			for words := range strings.FieldsSeq(c.translation) {
				assert.Contains(t, p.translatedPage(), words)
			}
		})
	}
}

// Two blocks of a page have one original and one translation.
func TestByHand_EqualBlocks(t *testing.T) {
	const translation = "Avbryt\n\nLagre\n\nAvbryt\n"
	for name, c := range map[string]struct {
		source string
		marked []string
	}{
		"both changed": {"Stop\n\nSave\n\nStop\n", []string{"Stop", "Stop"}},
		"one changed":  {"Cancel\n\nSave\n\nStop\n", []string{"Stop"}},
		"neither":      {"Cancel\n\nSave the plan\n\nCancel\n", []string{"Save the plan"}},
	} {
		t.Run(name, func(t *testing.T) {
			p := newHandMadePage(t, "Cancel\n\nSave\n\nCancel\n", translation)
			p.page("src", c.source)
			assert.Equal(t, c.marked, p.markedTexts(), "before a run")
			p.up()
			assert.Equal(t, c.marked, p.markedTexts())
			assert.Empty(t, p.memory("Stop"))
		})
	}
}

// forgetFirst takes the first records away, as in a store that only an older kapi
// has written.
func (p *editedLoop) forgetFirst() {
	p.t.Helper()
	db, err := p.a.ProjectDB(p.t.Context(), p.dir)
	require.NoError(p.t, err)
	for _, table := range []string{"first_seen", "first_seen_file"} {
		_, err := db.Projection().ExecContext(p.t.Context(), "DELETE FROM "+table)
		require.NoError(p.t, err)
	}
}

// The first run after an update marks the originals that changed since the last run
// of the older kapi, and nothing else.
func TestByHand_TheFirstRunAfterAnUpdate(t *testing.T) {
	t.Run("nothing changed", func(t *testing.T) {
		p := newHandMade(t)
		p.up()
		p.forgetFirst()
		p.up()
		assert.Empty(t, p.byHandMarks())
		p.source("Our fleet", "Save")
		p.up()
		assert.Equal(t, []string{"fleet"}, p.byHandMarks(), "the run after the update read the files, although nothing had changed")
	})
	t.Run("an original changed", func(t *testing.T) {
		p := newHandMade(t)
		p.up()
		p.forgetFirst()
		p.source("Our fleet", "Save")
		assert.Empty(t, p.byHandMarks(), "no record shows it before a run")
		p.up()
		assert.Equal(t, []string{"fleet"}, p.byHandMarks())
		assert.Empty(t, p.memory("Our fleet"))
	})
}

// A run that stopped before it stored what it read leaves nothing behind that a
// later run takes for a finished reading.
func TestByHand_ARunThatStops(t *testing.T) {
	p := newHandMade(t)
	p.up()
	p.source("Our fleet", "Save")
	proj, err := project.Load(p.recipe)
	require.NoError(t, err)
	// The run reads the translations and stops before it extracts the source.
	_, err = p.a.absorbProjectRecord(t.Context(), proj, p.recipe)
	require.NoError(t, err)
	assert.Equal(t, []string{"fleet"}, p.byHandMarks())
	p.up()
	assert.Equal(t, []string{"fleet"}, p.byHandMarks())
	assert.Empty(t, p.memory("Our fleet"))
}

// Review shows the original that the translation was written beside.
func TestByHand_ReviewShowsTheEarlierOriginal(t *testing.T) {
	p := newHandMade(t)
	p.up()
	p.source("Our fleet", "Save")
	for _, run := range []bool{false, true} {
		if run {
			p.up()
		}
		versions := p.a.newTextVersions(p.recipe, p.a.ReviewMemory(t.Context(), p.dir))
		got, err := versions.of(t.Context(), "src/app.json", "fleet", "nb")
		require.NoError(t, err)
		require.Len(t, got, 1, "after a run %t", run)
		assert.Equal(t, "Fleet", got[0].Entry.VariantText("en-GB"))
		assert.Equal(t, "Flåten", got[0].Entry.VariantText("nb"))
	}
}

// `kapi check --ship` reports the number and does not fail for it.
func TestByHand_TheShipCheckReports(t *testing.T) {
	for name, ship := range map[string]gate.Gate{"no gate": nil, "translated: 100": {"translated": {Pct: 100}}} {
		t.Run(name, func(t *testing.T) {
			p := newHandMade(t)
			p.project(func(proj *project.KapiProject) { proj.ShipGate = ship })
			p.up()
			p.source("Our fleet", "Save")
			g, ran := findGate(p.checks(true), gateShip)
			require.True(t, ran)
			assert.True(t, g.Pass)
			require.Len(t, g.Findings, 1)
			assert.False(t, g.Findings[0].Fails)
			assert.Equal(t, "nb/app: 1 block(s) have a translation that was made by hand, and their source changed after kapi first read it", g.Findings[0].Message)
		})
	}
}

// A plan reads the first records and stores none.
func TestByHand_APlanStoresNothing(t *testing.T) {
	p := newHandMade(t)
	p.up()
	p.byHand(map[string]string{"fleet": "Flåten vår", "save": "Lagre"})
	_, err := p.a.UpPlan(t.Context(), p.recipe, "en-GB")
	require.NoError(t, err)
	p.source("Our fleet", "Save")
	assert.Empty(t, p.byHandMarks(), "no run read the translation beside its original, so no record shows the pair")
	p.byHand(map[string]string{"fleet": "Flåten", "save": "Lagre"})
	assert.Equal(t, []string{"fleet"}, p.byHandMarks(), "the plan left the record of the run")
}

// A string catalog has the original and every translation in one file.
func TestByHand_ACatalogWithAllLanguages(t *testing.T) {
	for _, pseudo := range []bool{false, true} {
		t.Run(fmt.Sprintf("pseudo-translate %t", pseudo), func(t *testing.T) {
			p := newUntranslatedLoop(t)
			require.NoError(t, os.Remove(filepath.Join(p.dir, "src", "app.json")))
			catalog := filepath.Join(p.dir, "src", "App.xcstrings")
			p.project(func(proj *project.KapiProject) {
				proj.Collections = []project.Collection{{Name: "app", Path: "src/App.xcstrings", Target: "src/App.xcstrings"}}
				if pseudo {
					proj.Flows["translate"].Steps = []flow.FlowStep{{Tool: "pseudo-translate"}}
				}
			})
			unit := func(value string) string {
				return `{"stringUnit":{"state":"translated","value":"` + value + `"}}`
			}
			writes := func(fleet, save string) {
				t.Helper()
				require.NoError(t, os.WriteFile(catalog, []byte(`{"sourceLanguage":"en-GB","version":"1.0","strings":{
  "fleet":{"localizations":{"en-GB":`+unit(fleet)+`,"nb":`+unit("Flåten")+`}},
  "save":{"localizations":{"en-GB":`+unit(save)+`,"nb":`+unit("Lagre")+`}},
  "port":{"localizations":{"en-GB":`+unit("Port")+`}}}}`), 0o644))
			}
			writes("Fleet", "Save")
			// The run writes the block without a translation, and the two others beside it.
			sent := p.prompts()
			p.up()
			if pseudo {
				return
			}
			assert.Empty(t, p.markedTexts())
			data, err := os.ReadFile(catalog)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(catalog, bytes.Replace(data, []byte(`"Fleet"`), []byte(`"Our fleet"`), 1), 0o644))
			for range 2 {
				assert.Equal(t, []string{"Our fleet"}, p.markedTexts())
				p.up()
				data, err := os.ReadFile(catalog)
				require.NoError(t, err)
				assert.Contains(t, string(data), `"Flåten"`)
			}
			assert.Empty(t, p.memory("Our fleet"))
			for _, prompt := range sent() {
				assert.NotContains(t, prompt, "Our fleet")
			}
		})
	}
}

// A document that gets another path keeps its first records, because it keeps its
// key.
func TestByHand_ARenamedFile(t *testing.T) {
	p := newHandMade(t)
	p.up()
	require.NoError(t, os.Rename(filepath.Join(p.dir, "src", "app.json"), filepath.Join(p.dir, "src", "main.json")))
	require.NoError(t, os.Rename(p.target(), filepath.Join(p.dir, "out", "nb", "main.json")))
	p.up()
	assert.Empty(t, p.markedTexts())
	require.NoError(t, os.WriteFile(filepath.Join(p.dir, "src", "main.json"), []byte(`{"fleet":"Our fleet","save":"Save"}`), 0o644))
	assert.Equal(t, []string{"Our fleet"}, p.markedTexts())
	p.up()
	assert.Equal(t, []string{"Our fleet"}, p.markedTexts())
	assert.Equal(t, "Flåten", p.fileOf("main.json")["fleet"])
}

// A paragraph is added above a block whose original changed as well. The translation
// of that block has the place of the new paragraph now, and no record shows more. It
// stays in the page beside that paragraph, and Review shows the original it had.
func TestByHand_AParagraphAboveAChangedOriginal(t *testing.T) {
	p := newHandMadePage(t, "Harbour\n\nBook a berth.\n\nAsk for a pilot.\n", "Havn\n\nReserver en kaiplass.\n\nSpør etter en los.\n")
	p.page("src", "Harbour\n\nWelcome.\n\nBook a berth online.\n\nAsk for a pilot.\n")
	for range 2 {
		assert.Equal(t, []string{"Welcome."}, p.markedTexts())
		p.up()
		page := p.translatedPage()
		assert.Contains(t, page, "Reserver en kaiplass.")
		assert.Contains(t, page, "Spør etter en los.")
		assert.Contains(t, page, "online")
	}
	assert.Empty(t, p.memory("Welcome."))
}
