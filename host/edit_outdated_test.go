package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/core/workspace"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// standing is what the readers show for the texts of a project: how many
// `kapi status` and the plan count as outdated, which ones Review marks, and
// whether every language ships.
type standing struct {
	status, plan int
	review       []string
	ships        bool
}

func (p *editedLoop) stands() standing {
	p.t.Helper()
	proj, err := project.Load(p.recipe)
	require.NoError(p.t, err)
	units, err := p.a.deliveredUnits(proj, p.dir)
	require.NoError(p.t, err)
	s := standing{ships: true}
	coverage, err := p.a.ComputeShipCoverage(p.t.Context(), proj, p.dir, units, nil)
	require.NoError(p.t, err)
	for _, c := range coverage {
		s.status += c.Stale
		s.ships = s.ships && c.Shippable
	}
	queue, err := p.a.computeReviewQueue(p.t.Context(), proj, p.dir, units, nil, nil)
	require.NoError(p.t, err)
	for _, item := range queue {
		if item.Stale {
			s.review = append(s.review, item.Key)
		}
	}
	plan, err := p.a.UpPlan(p.t.Context(), p.recipe, "en-GB")
	require.NoError(p.t, err)
	s.plan = plan.Totals.Stale
	return s
}

// memory lists the Norwegian translations that the content memory has for an
// original.
func (p *editedLoop) memory(original string) []string {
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

// prompts collects what the run sends to the model from now on.
func (p *editedLoop) prompts() func() []string {
	var mu sync.Mutex
	var sent []string
	p.t.Cleanup(aiprovider.AddRecorder(func(_ context.Context, ex aiprovider.Exchange) {
		mu.Lock()
		defer mu.Unlock()
		var text strings.Builder
		for _, m := range ex.Messages {
			text.WriteString(m.Text() + "\n")
		}
		sent = append(sent, text.String())
	}))
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), sent...)
	}
}

var shipGates = map[string]gate.Gate{
	"no gate":          nil,
	"translated: 100":  {"translated": {Pct: 100}},
	"established: 100": {"established": {Pct: 100}},
}

// A correction that somebody typed into the translated file is for the original
// that kapi found beside it. Once that original changes, every reader shows the
// text as outdated, and the next run drafts it again with one call to the model.
// The content memory keeps the correction with its own original.
func TestUp_ACorrectionInTheFileIsOutdatedOnceItsOriginalChanges(t *testing.T) {
	const correction = "Hele flåten"
	reads := map[string]func(p *editedLoop){
		"a run read it":   func(p *editedLoop) { p.up() },
		"inspect read it": (*editedLoop).reads,
		"a run that writes no files read it": func(p *editedLoop) {
			p.project(func(proj *project.KapiProject) { proj.Defaults.Materialize = project.MaterializeManual })
			p.up()
			p.project(func(proj *project.KapiProject) { proj.Defaults.Materialize = project.MaterializeOnConverge })
		},
		"approved, then corrected again": func(p *editedLoop) {
			p.types("Flåten")
			p.approvedEarlier()
			p.types(correction)
			p.up()
		},
	}
	for name, ship := range shipGates {
		for how, read := range reads {
			t.Run(name+", "+how, func(t *testing.T) {
				p := newEditedLoop(t)
				p.project(func(proj *project.KapiProject) { proj.ShipGate = ship })
				p.types(correction)
				read(p)
				require.Equal(t, correction, p.file()["fleet"])
				before := p.stands()
				assert.Zero(t, before.status)
				assert.Empty(t, before.review)

				p.source("Our fleet", "Save")
				assert.Equal(t, standing{status: 1, plan: 1, review: []string{"fleet"}}, p.stands())

				sent := p.prompts()
				p.up()
				p.up()
				require.Len(t, sent(), 1, "one call for the text, also while a gate withholds the language")
				p.merge()
				drafted := p.file()["fleet"]
				assert.Contains(t, drafted, "Our", "the draft of the new original")
				after := p.stands()
				assert.Empty(t, after.review)
				if how != "approved, then corrected again" {
					// The approval of the earlier wording waits for a person.
					assert.Zero(t, after.status)
				}

				p.up()
				assert.Equal(t, []string{correction}, p.memory("Fleet"))
				assert.Equal(t, []string{drafted}, p.memory("Our fleet"))
			})
		}
	}
}

// Review shows the correction with its original once that original changed, and
// the model gets both, in a project whose rules are the same as when kapi read
// the correction. The draft that the correction replaced is not sent.
func TestUp_TheCorrectionIsThePreviousVersion(t *testing.T) {
	const correction = "Kompass når ikke Tidewatch."
	for name, rules := range map[string]bool{"the rules are the same": true, "the rules changed": false} {
		t.Run(name, func(t *testing.T) {
			p := newWithheldLanguage(t, true, "", change.OutcomeEstablish)
			loop := &editedLoop{t: t, a: p.a, cmd: p.cmd, recipe: p.recipe, dir: p.dir}
			drafted := loop.file()["offline"]
			data, err := json.Marshal(map[string]string{"offline": correction, "save": loop.file()["save"]})
			require.NoError(t, err)
			loop.puts(string(data))
			p.up()
			require.Empty(t, p.prompts)

			p.source(offlineAfter)
			versions, err := p.a.newTextVersions(p.recipe, p.a.ReviewMemory(t.Context(), p.dir)).of(t.Context(), "src/app.json", "offline", "nb")
			require.NoError(t, err)
			require.NotEmpty(t, versions)
			assert.Equal(t, offlineBefore, versions[0].Entry.VariantText("en"))
			assert.Equal(t, correction, versions[0].Entry.VariantText("nb"))

			if !rules {
				writeVoiceProfile(t, p.dir, "name: Plain\nstyle:\n  prohibited_patterns:\n    - regex: '(?i)\\bjust\\b'\n")
				readProjectContext(t, p.dir)
			}
			p.up()
			var sent []string
			for _, prompt := range p.prompts {
				if strings.Contains(prompt, offlineAfter) {
					sent = append(sent, prompt)
				}
			}
			require.Len(t, sent, 1, "%s", strings.Join(p.prompts, "\n=====\n"))
			assert.Equal(t, rules, strings.Contains(sent[0], offlineBefore), sent[0])
			assert.Equal(t, rules, strings.Contains(sent[0], correction), sent[0])
			assert.NotContains(t, sent[0], drafted)

			loop.merge()
			versionsOf := p.a.newTextVersions(p.recipe, p.a.ReviewMemory(t.Context(), p.dir))
			doc, err := versionsOf.file(t.Context(), "src/app.json", "nb")
			require.NoError(t, err)
			said := doc.said(doc.named["offline"])
			require.NotEmpty(t, said, "the record has the correction before the new draft")
			assert.Equal(t, loop.revisionOf(correction), said[0].revision)
		})
	}
}

// Texts that arrive with their new originals are no corrections of an earlier
// one. No reader marks them, on any day.
func TestUp_APulledPairIsNeverOutdated(t *testing.T) {
	const texts = 20
	for name, ship := range shipGates {
		t.Run(name, func(t *testing.T) {
			p := newUntranslatedLoop(t)
			p.project(func(proj *project.KapiProject) { proj.ShipGate = ship })
			arrives := func(day int) {
				source, target := map[string]string{}, map[string]string{}
				for i := range texts {
					key, version := fmt.Sprintf("t%02d", i), 0
					if i < day*5 {
						version = day
					}
					source[key] = fmt.Sprintf("Text %d, version %d", i, version)
					target[key] = fmt.Sprintf("Tekst %d, versjon %d", i, version)
				}
				for path, content := range map[string]map[string]string{filepath.Join(p.dir, "src", "app.json"): source, p.target(): target} {
					data, err := json.Marshal(content)
					require.NoError(t, err)
					require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
					require.NoError(t, os.WriteFile(path, data, 0o644))
				}
			}
			// kapi has a draft of each text on record first.
			arrives(0)
			require.NoError(t, os.Remove(p.target()))
			p.project(func(proj *project.KapiProject) { proj.ShipGate = nil })
			p.up()
			p.project(func(proj *project.KapiProject) { proj.ShipGate = ship })
			sent := p.prompts()
			for day := range 4 {
				arrives(day)
				for _, at := range []string{"before the run", "after the run"} {
					s := p.stands()
					assert.Zero(t, s.status, "day %d, %s", day, at)
					assert.Zero(t, s.plan, "day %d, %s", day, at)
					assert.Empty(t, s.review, "day %d, %s", day, at)
					p.up()
				}
			}
			assert.Empty(t, sent(), "the run translates none of them again")
		})
	}
}

// Without a record of the text, nothing shows which original a translation is
// for. The run leaves it, and no reader marks it.
func TestUp_ATranslationWithoutARecordIsNotOutdated(t *testing.T) {
	p := newUntranslatedLoop(t)
	p.puts(`{"fleet":"Hele flåten","save":"Lagre"}`)
	p.up()
	p.source("Our fleet", "Save")
	assert.Zero(t, p.stands().status)
	p.up()
	assert.Equal(t, "Hele flåten", p.file()["fleet"])
	assert.False(t, p.a.newLoopWrites(t.Context(), p.dir).recorded(), "the run records no first version")
}

// The original can change back, and somebody can put a correction back beside
// the new original. The text is not outdated then.
func TestUp_ACorrectionThatFitsAgainIsNotOutdated(t *testing.T) {
	const correction = "Hele flåten"
	p := newEditedLoop(t)
	p.types(correction)
	p.up()
	p.source("Our fleet", "Save")
	require.Equal(t, 1, p.stands().status)
	p.source("Fleet", "Save")
	assert.Zero(t, p.stands().status, "the original changed back")

	p.source("Our fleet", "Save")
	p.up()
	require.Contains(t, p.file()["fleet"], "Our")
	p.types(correction)
	for range 2 {
		assert.Zero(t, p.stands().status, "somebody put the correction back")
		p.up()
		assert.Equal(t, correction, p.file()["fleet"])
	}
	p.source("The fleet", "Save")
	assert.Equal(t, 1, p.stands().status, "a later change of the original")
}

// A file can have a copy of the original where a translation is missing. The
// copy is no translation of an earlier original, and the memory gets no pair of
// the two.
func TestUp_ACopyOfTheOriginalIsNoCorrection(t *testing.T) {
	p := newEditedLoop(t)
	p.project(func(proj *project.KapiProject) { proj.ShipGate = gate.Gate{"established": {Pct: 100}} })
	p.puts(`{"fleet":"Fleet","save":"Save"}`)
	p.up()
	require.True(t, p.onRecord("Fleet"), "the run read the copy")
	p.source("Our fleet", "Save")
	assert.Zero(t, p.stands().status)
	p.up()
	assert.NotContains(t, p.memory("Fleet"), "Fleet")
}

// Two texts can have one original. Each correction is for its own text.
func TestUp_OnlyTheCorrectionWhoseOriginalChangedIsOutdated(t *testing.T) {
	p := newUntranslatedLoop(t)
	p.source("Save", "Save")
	p.up()
	p.puts(`{"fleet":"Lagre","save":"Lagre"}`)
	p.up()
	p.source("Save", "Save the plan")
	assert.Equal(t, standing{status: 1, plan: 1, review: []string{"save"}}, p.stands())
	p.up()
	assert.Equal(t, "Lagre", p.file()["fleet"])
	assert.Contains(t, p.file()["save"], "plan")
}

// Another branch brings back its own original and translation. A run on either
// branch marks nothing, and a correction of one branch keeps its original.
func TestUp_ABranchSwitchMarksNoCorrection(t *testing.T) {
	p := newEditedLoop(t)
	p.types("Hele flåten")
	p.up()
	main, err := os.ReadFile(p.target())
	require.NoError(t, err)
	p.source("Our fleet", "Save")
	p.up()
	p.types("Flåten vår")
	p.up()
	branch, err := os.ReadFile(p.target())
	require.NoError(t, err)

	for range 2 {
		p.source("Fleet", "Save")
		p.puts(string(main))
		p.up()
		assert.Equal(t, standing{ships: true}, p.stands())
		assert.Equal(t, "Hele flåten", p.file()["fleet"])
		p.source("Our fleet", "Save")
		p.puts(string(branch))
		p.up()
		assert.Equal(t, standing{ships: true}, p.stands())
		assert.Equal(t, "Flåten vår", p.file()["fleet"])
	}
}

// Markdown names a paragraph by its place, so a paragraph added above gives
// each one below another name. The correction stays with its paragraph, and goes
// outdated with the original of that paragraph.
func TestUp_ACorrectionStaysWithItsParagraph(t *testing.T) {
	const correction = "Betal i kassen."
	guide := func(paragraphs ...string) string { return strings.Join(paragraphs, "\n\n") + "\n" }
	for name, together := range map[string]bool{"added in an earlier commit": false, "added with the change of the original": true} {
		t.Run(name, func(t *testing.T) {
			p := newUntranslatedLoop(t)
			p.project(func(proj *project.KapiProject) {
				proj.Collections = append(proj.Collections, project.Collection{Name: "docs", Path: "docs/*.md", Target: "out/{lang}/{path}.md"})
			})
			source, target := filepath.Join(p.dir, "docs", "guide.md"), filepath.Join(p.dir, "out", "nb", "guide.md")
			writes := func(path, text string) {
				t.Helper()
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.WriteFile(path, []byte(text), 0o644))
			}
			writes(source, guide("# Harbor", "Pay at the desk.", "Leave the key."))
			p.up()
			data, err := os.ReadFile(target)
			require.NoError(t, err)
			translated := strings.Split(strings.TrimSpace(string(data)), "\n\n")
			require.Len(t, translated, 3, string(data))
			translated[1] = correction
			writes(target, guide(translated...))
			p.up()

			added := "Bring your papers."
			if !together {
				writes(source, guide("# Harbor", added, "Pay at the desk.", "Leave the key."))
				p.up()
				assert.Zero(t, p.stands().status, "the paragraph only moved")
				got, err := os.ReadFile(target)
				require.NoError(t, err)
				require.Contains(t, string(got), correction)
			} else {
				// Somebody adds the paragraph to both files.
				writes(target, guide(translated[0], "Ta med papirene.", correction, translated[2]))
			}
			writes(source, guide("# Harbor", added, "Pay at the gate.", "Leave the key."))
			assert.Equal(t, 1, p.stands().status)
			p.up()
			got, err := os.ReadFile(target)
			require.NoError(t, err)
			assert.NotContains(t, string(got), correction, "the run drafts it again")
			assert.NotContains(t, p.memory("Pay at the gate."), correction)
			assert.Zero(t, p.stands().status)
		})
	}
}

// An earlier kapi recorded approvals with the original alone. Such an approval
// goes on showing that the original changed, also after a read found a
// correction beside the new original.
func TestUp_ACorrectionBesideALaterOriginalLeavesAnEarlierRecord(t *testing.T) {
	const correction = "Hele flåten"
	p := newEditedLoop(t)
	db, err := p.a.ProjectDB(t.Context(), p.dir)
	require.NoError(t, err)
	require.NoError(t, db.Work().Put(t.Context(), state.UnitState{
		Unit: "fleet", Variant: model.EditionKey{Locale: "nb"}, Status: model.TargetStatusEstablished,
		Scope: p.a.documentIndexOrEmpty(t.Context(), p.dir).Key("src/app.json"), Basis: p.original(),
		Decision: state.Decision{ReviewState: "approved", At: time.Now().UTC().Format(time.RFC3339)},
	}))
	p.source("Our fleet", "Save")
	p.types(correction)
	assert.Equal(t, 1, p.stands().status)
	p.reads()
	require.True(t, p.onRecord(correction))
	assert.Equal(t, 1, p.stands().status)
}

// In a format that names a text by its place, a text that somebody adds can get
// the name and the wording of a correction. Neither of them is outdated then.
func TestUp_ANewTextWithTheWordingOfACorrectionIsNotOutdated(t *testing.T) {
	const correction = "Betal her."
	p := newUntranslatedLoop(t)
	p.project(func(proj *project.KapiProject) {
		proj.Collections = append(proj.Collections, project.Collection{Name: "docs", Path: "docs/*.md", Target: "out/{lang}/{path}.md"})
	})
	writes := func(original, translation []string) {
		t.Helper()
		for path, paragraphs := range map[string][]string{filepath.Join("docs", "guide.md"): original, filepath.Join("out", "nb", "guide.md"): translation} {
			if paragraphs == nil {
				continue
			}
			path = filepath.Join(p.dir, path)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
			require.NoError(t, os.WriteFile(path, []byte(strings.Join(paragraphs, "\n\n")+"\n"), 0o644))
		}
	}
	writes([]string{"# Harbor", "Pay at the desk."}, nil)
	p.up()
	writes([]string{"# Harbor", "Pay at the desk."}, []string{"# Havn", correction})
	p.up()
	for _, original := range [][]string{
		{"# Harbor", "Pay here.", "Pay at the desk."},
		{"# Harbor", "Pay at the desk.", "Pay here."},
		{"# Harbor", "Pay here.", "Pay at the counter."},
	} {
		writes(original, []string{"# Havn", correction, correction})
		assert.Zero(t, p.stands().status, "%v", original)
	}
	versions := p.a.newTextVersions(p.recipe, p.a.ReviewMemory(t.Context(), p.dir))
	doc, err := versions.file(t.Context(), "docs/guide.md", "nb")
	require.NoError(t, err)
	last, ok := doc.write(doc.blocks[2])
	assert.False(t, ok && last.After == p.revisionOf(correction), "the record does not show whose correction it is")
	p.up()
	assert.Zero(t, p.stands().status)
}

// A translated file that lacks a text can show a translation beside the original
// of its neighbor, and kapi records it there. The translation is not outdated
// once the file is complete.
func TestUp_AFileThatLackedATextIsNotOutdated(t *testing.T) {
	for how, read := range map[string]func(p *editedLoop){
		"a run read it": func(p *editedLoop) { p.up() },
		"inspect read it": func(p *editedLoop) {
			svc, err := p.a.ChangeService(p.t.Context(), ChangeServiceOptions{Project: p.recipe})
			require.NoError(p.t, err)
			_, err = svc.Read(p.t.Context(), change.ReadRequest{Doc: "docs/guide.md", Editions: []model.EditionKey{{Locale: "nb"}}})
			require.NoError(p.t, err)
		},
	} {
		t.Run(how, func(t *testing.T) {
			p := newUntranslatedLoop(t)
			p.project(func(proj *project.KapiProject) {
				proj.Defaults.Materialize = project.MaterializeManual
				proj.Collections = []project.Collection{{Name: "docs", Path: "docs/*.md", Target: "out/{lang}/{path}.md"}}
			})
			source, target := filepath.Join(p.dir, "docs", "guide.md"), filepath.Join(p.dir, "out", "nb", "guide.md")
			require.NoError(t, os.MkdirAll(filepath.Dir(source), 0o755))
			require.NoError(t, os.WriteFile(source, []byte("Bring your papers.\n\nPay at the desk.\n\nLeave the key.\n"), 0o644))
			p.up()
			p.merge()
			require.NoError(t, os.WriteFile(target, []byte("Betal i kassen.\n\nLegg igjen nøkkelen.\n"), 0o644))
			read(p)
			require.NoError(t, os.WriteFile(target, []byte("Ta med papirene.\n\nBetal i kassen.\n\nLegg igjen nøkkelen.\n"), 0o644))
			for range 2 {
				assert.Equal(t, standing{ships: true}, p.stands())
				p.up()
			}
		})
	}
}

// A string catalog has the original and every translation in one file. A
// correction in it goes outdated with its original as well.
func TestUp_ACorrectionInACatalogIsOutdatedOnceItsOriginalChanges(t *testing.T) {
	p := newUntranslatedLoop(t)
	require.NoError(t, os.Remove(filepath.Join(p.dir, "src", "app.json")))
	catalog := filepath.Join(p.dir, "src", "App.xcstrings")
	p.project(func(proj *project.KapiProject) {
		proj.Collections = []project.Collection{{Name: "app", Path: "src/App.xcstrings", Target: "src/App.xcstrings"}}
	})
	require.NoError(t, os.WriteFile(catalog, []byte(`{"sourceLanguage":"en-GB","version":"1.0","strings":{
  "fleet":{"localizations":{"en-GB":{"stringUnit":{"state":"translated","value":"Fleet"}}}},
  "save":{"localizations":{"en-GB":{"stringUnit":{"state":"translated","value":"Save"}}}}}}`), 0o644))
	read := func() string {
		t.Helper()
		data, err := os.ReadFile(catalog)
		require.NoError(t, err)
		return string(data)
	}
	replaces := func(old, new string) {
		t.Helper()
		require.Equal(t, 1, strings.Count(read(), old), read())
		require.NoError(t, os.WriteFile(catalog, []byte(strings.Replace(read(), old, new, 1)), 0o644))
	}
	p.up()
	drafted := p.memory("Fleet")
	if len(drafted) == 0 {
		p.up()
		drafted = p.memory("Fleet")
	}
	require.Len(t, drafted, 1, read())
	replaces(`"`+drafted[0]+`"`, `"Hele flåten"`)
	p.up()
	assert.Zero(t, p.stands().status)
	replaces(`"Fleet"`, `"Our fleet"`)
	assert.Equal(t, 1, p.stands().status)
	assert.Equal(t, check.VerdictFailed, p.checks(true).Verdict)
	p.up()
	assert.Equal(t, []string{"Hele flåten"}, p.memory("Fleet"))
	assert.Empty(t, p.memory("Our fleet"), "the correction is not learned for the new original")

	replaces(`"Hele flåten"`, `"Flåten vår"`)
	p.up()
	assert.Zero(t, p.stands().status, "a person wrote the translation of the new original")
	assert.Equal(t, check.VerdictPassed, p.checks(true).Verdict)
	assert.Contains(t, p.memory("Our fleet"), "Flåten vår")
}

// A run that cannot put an edit on record stops. It would otherwise mark the
// file as read, and the edit would never go outdated. The next run records it.
func TestUp_AnEditThatIsNotOnRecordStopsTheRun(t *testing.T) {
	p := newEditedLoop(t)
	p.types("Hele flåten")
	db, err := storage.Open(filepath.Join(p.a.workspaceDir(), workspace.RegistryFileName))
	require.NoError(t, err)
	defer db.Close()
	_, err = db.ExecContext(t.Context(), `CREATE TRIGGER no_record BEFORE INSERT ON workspace_ops BEGIN SELECT RAISE(ABORT, 'no record today'); END`)
	require.NoError(t, err)
	proj, err := project.Load(p.recipe)
	require.NoError(t, err)
	err = p.a.RunDefaultFlowConverge(p.cmd, proj, p.recipe, ConvergeOptions{noChecks: true})
	require.ErrorContains(t, err, "record the edits of src/app.json")
	require.ErrorContains(t, err, "no record today")

	_, err = db.ExecContext(t.Context(), `DROP TRIGGER no_record`)
	require.NoError(t, err)
	p.up()
	p.source("Our fleet", "Save")
	assert.Equal(t, 1, p.stands().status)
}

// A draft that a run replaced can come back into the file, as a branch switch
// or `git checkout` does. A run made it, so it is no correction: the newer draft
// is written again, and the earlier one stays out of the content memory.
func TestMerge_AnEarlierDraftThatCameBackIsNoCorrection(t *testing.T) {
	for _, run := range []bool{false, true} {
		for _, read := range []bool{false, true} {
			t.Run(fmt.Sprintf("kapi up %v, inspected %v", run, read), func(t *testing.T) {
				p := newEditedLoop(t)
				first := p.file()["fleet"]
				p.stores("fleet", "Flåten vår")
				p.merge()
				require.Equal(t, "Flåten vår", p.file()["fleet"])

				p.types(first)
				if read {
					p.reads()
				}
				if run {
					p.up()
				}
				assert.Zero(t, p.merge().LeftAsWritten)
				assert.Equal(t, "Flåten vår", p.file()["fleet"])
				assert.Equal(t, []string{"Flåten vår"}, p.memory("Fleet"))
			})
		}
	}
}

// A plan counts what a run would do and records nothing.
func TestPlan_RecordsNoCorrection(t *testing.T) {
	p := newEditedLoop(t)
	p.types("Hele flåten")
	p.stands()
	assert.False(t, p.onRecord("Hele flåten"))
	p.up()
	assert.True(t, p.onRecord("Hele flåten"))
}

// checks runs the project's gates as `kapi check --ship` does, or without --ship
// as the Stop hook does, and returns the report.
func (p *editedLoop) checks(ship bool, gates ...string) verifyOutput {
	p.t.Helper()
	cmd := NewEnvCommand(p.t.Context(), "check")
	AddProjectFlag(cmd)
	AddVerifyFlags(cmd)
	for name, value := range map[string]string{"project": p.recipe, "json": "true", "ship": strconv.FormatBool(ship)} {
		require.NoError(p.t, cmd.Flags().Set(name, value))
	}
	for _, name := range gates {
		require.NoError(p.t, cmd.Flags().Set("gate", name))
	}
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(io.Discard)
	err := p.a.RunVerify(cmd, nil)
	var out verifyOutput
	require.NoError(p.t, json.Unmarshal(stdout.Bytes(), &out), stdout.String())
	assert.Equal(p.t, out.Verdict == check.VerdictFailed, errors.Is(err, ErrQualityGate), "%v", err)
	return out
}

// `kapi check --ship` fails for a language that `kapi status` does not ship,
// also where the project declares no ship gate, and each reason has a finding.
// Without --ship, and where only other gates are named, a translation that is
// behind stops nothing.
func TestCheckShip_FailsForWhatStatusWithholds(t *testing.T) {
	reasons := map[string]struct {
		do   func(p *editedLoop)
		says string
	}{
		"outdated": {func(p *editedLoop) {
			p.types("Hele flåten")
			p.up()
			p.source("Our fleet", "Save")
		}, "stale"},
		"rejected": {func(p *editedLoop) { p.decides(change.OutcomeReject) }, "rejected in review"},
	}
	for name, ship := range map[string]gate.Gate{"no gate": nil, "translated: 100": {"translated": {Pct: 100}}} {
		for reason, r := range reasons {
			t.Run(name+", "+reason, func(t *testing.T) {
				p := newEditedLoop(t)
				p.project(func(proj *project.KapiProject) { proj.ShipGate = ship })
				passes := p.checks(true)
				g, ran := findGate(passes, gateShip)
				require.True(t, ran)
				assert.True(t, g.Pass, "%+v", g)
				require.Equal(t, check.VerdictPassed, passes.Verdict, "%+v", passes)

				r.do(p)
				require.False(t, p.stands().ships)
				fails := p.checks(true)
				g, ran = findGate(fails, gateShip)
				require.True(t, ran)
				assert.Equal(t, check.VerdictFailed, fails.Verdict)
				require.NotEmpty(t, g.Findings)
				if ship == nil {
					assert.Len(t, g.Findings, 1, "no gate has a coverage that is not met")
				}
				assert.Contains(t, g.Findings[0].Message, r.says)
				assert.Contains(t, g.Findings[0].Message, "1 block(s)")
				assert.True(t, g.Findings[0].Fails)

				without := p.checks(false)
				assert.False(t, hasGate(without, gateShip))
				assert.Equal(t, check.VerdictPassed, without.Verdict)
				assert.Equal(t, ship != nil, hasGate(p.checks(true, gateChecks), gateShip), "with --gate checks")
			})
		}
	}
}

// A run that names other gates leaves the ship gate out where the project
// declares none, also with a gate on the originals.
func TestCheckShip_AnotherGateAloneAddsNoShipGate(t *testing.T) {
	p := newEditedLoop(t)
	p.project(func(proj *project.KapiProject) {
		proj.ShipGate, proj.SourceGate = nil, gate.Gate{"written": {Pct: 100}}
	})
	named := p.checks(true, gateChecks)
	assert.True(t, hasGate(named, gateSource))
	assert.False(t, hasGate(named, gateShip))
	assert.True(t, hasGate(p.checks(true), gateShip))
}

// A project no longer drafts a frozen language, so its translations fall behind.
// They never fail the check.
func TestCheckShip_AFrozenLanguageNeverFails(t *testing.T) {
	for name, ship := range map[string]gate.Gate{"no gate": nil, "translated: 100": {"translated": {Pct: 100}}} {
		t.Run(name, func(t *testing.T) {
			p := newUntranslatedLoop(t)
			languages := func(target, frozen []model.LocaleID) {
				p.project(func(proj *project.KapiProject) {
					proj.ShipGate = ship
					proj.Defaults.TargetLanguages, proj.Defaults.FrozenLanguages = target, frozen
				})
			}
			languages([]model.LocaleID{"nb", "de"}, nil)
			p.up()
			p.types("Hele flåten")
			p.up()
			languages([]model.LocaleID{"de"}, []model.LocaleID{"nb"})
			p.source("Our fleet", "Save")
			assert.Equal(t, check.VerdictFailed, p.checks(true).Verdict, "the other language is behind as well")
			p.up()
			require.Equal(t, "Hele flåten", p.file()["fleet"])
			assert.Equal(t, check.VerdictPassed, p.checks(true).Verdict)
		})
	}
}

// The Stop hook leaves out what only a release needs, so an outdated translation
// never keeps a session open, with a ship gate or without one. A text that
// fails a check does.
func TestHookStop_AnOutdatedTranslationDoesNotBlock(t *testing.T) {
	for name, ship := range shipGates {
		t.Run(name, func(t *testing.T) {
			p := newEditedLoop(t)
			p.project(func(proj *project.KapiProject) { proj.ShipGate = ship })
			p.types("Hele flåten")
			p.up()
			p.source("Our fleet", "Save")
			require.Equal(t, 1, p.stands().status)
			t.Setenv("KAPI_NO_PROJECT", "")
			t.Setenv("KAPI_PROJECT", p.recipe)
			stops := func() StopHookDecision {
				t.Helper()
				cmd := NewEnvCommand(t.Context(), "stop")
				var stdout, stderr bytes.Buffer
				cmd.SetIn(strings.NewReader(`{"hook_event_name":"Stop"}`))
				cmd.SetOut(&stdout)
				cmd.SetErr(&stderr)
				require.NoError(t, p.a.RunHookStop(cmd))
				assert.Empty(t, stderr.String())
				var decision StopHookDecision
				if stdout.Len() > 0 {
					require.NoError(t, json.Unmarshal(stdout.Bytes(), &decision), stdout.String())
				}
				return decision
			}
			assert.Empty(t, stops().Decision)

			p.puts(`{"fleet":"Hele flåten","save":"Save"}`)
			blocked := stops()
			assert.Equal(t, "block", blocked.Decision, "a text without a translation")
			assert.NotContains(t, blocked.Reason, "stale")
			assert.NotContains(t, blocked.Reason, "--ship has not passed")
		})
	}
}
