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
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/core/workspace"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// standing is what the readers show for the texts of a project: how many
// `kapi status` counts as outdated, how many of these the plan translates again
// and how many it leaves for a person, which ones Review marks and which of
// those it leaves for a person, and whether every language ships.
type standing struct {
	status, plan, waits int
	review, left        []string
	ships               bool
}

// marked is the standing of a project with one outdated text that somebody
// translated.
func marked(key string) standing {
	return standing{status: 1, waits: 1, review: []string{key}, left: []string{key}}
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
		if item.LeftForPerson {
			s.left = append(s.left, item.Key)
		}
	}
	plan, err := p.a.UpPlan(p.t.Context(), p.recipe, "en-GB")
	require.NoError(p.t, err)
	s.plan, s.waits = plan.Totals.Stale, plan.Totals.LeftForPerson
	return s
}

// marks lists the texts that a read of the document shows as outdated, as the
// document view of Kapi Desktop, `kapi inspect` and an agent get it.
func (p *editedLoop) marks() []string {
	p.t.Helper()
	svc, err := p.a.ChangeService(p.t.Context(), ChangeServiceOptions{Project: p.recipe})
	require.NoError(p.t, err)
	var out []string
	for _, blocks := range [][]string{nil, {"fleet"}} { // the document, and one text of it
		page, err := svc.Read(p.t.Context(), change.ReadRequest{Doc: "src/app.json", Blocks: blocks, Editions: []model.EditionKey{{Locale: "nb"}}})
		require.NoError(p.t, err)
		var stale []string
		for _, b := range page.Blocks {
			if b.Editions["nb"].Stale {
				stale = append(stale, b.Ref.Block)
			}
		}
		if blocks != nil {
			require.Equal(p.t, out, stale)
		}
		out = stale
	}
	return out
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
	p.t.Cleanup(aiprovider.AddRecorder(func(ctx context.Context, ex aiprovider.Exchange) {
		if ofAnotherProject(ctx, p.dir) {
			return
		}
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

// asks requests a new draft of the text, as `kapi context redraft` and Review do.
func (p *editedLoop) asks() *RedraftResult {
	p.t.Helper()
	p.a.SourceLang = "" // the request is a command of its own
	res, err := p.a.Redraft(projectContext(p.t.Context(), p.dir), p.recipe, RedraftRequest{Decision: "decision:src/app.json|fleet|nb"})
	require.NoError(p.t, err)
	return res
}

// corrections are the ways in which somebody can write a translation. kapi has
// each of them on record beside its original, or the approval of it.
var corrections = map[string]func(p *editedLoop, text string){
	"typed, and a run read it":   func(p *editedLoop, text string) { p.types(text); p.up() },
	"typed, and inspect read it": func(p *editedLoop, text string) { p.types(text); p.reads() },
	"typed, and a run that writes no files read it": func(p *editedLoop, text string) {
		proj, err := project.Load(p.recipe)
		require.NoError(p.t, err)
		p.project(func(proj *project.KapiProject) { proj.Defaults.Materialize = project.MaterializeManual })
		p.types(text)
		p.up()
		p.project(func(now *project.KapiProject) { now.Defaults.Materialize = proj.Defaults.Materialize })
	},
	"typed after an approval of other wording": func(p *editedLoop, text string) {
		p.types("Flåten")
		p.approvedEarlier()
		p.types(text)
		p.up()
	},
	"typed and approved": func(p *editedLoop, text string) { p.types(text); p.approves() },
	"typed and approved, and never read": func(p *editedLoop, text string) {
		original := p.original()
		p.types(text)
		p.approvesWording(text, original)
		require.False(p.t, p.onRecord(text), "the wording has no record of its own")
	},
	"applied by a person":              func(p *editedLoop, text string) { p.applies(changePerson, text) },
	"applied by a person and approved": func(p *editedLoop, text string) { p.applies(changePerson, text); p.approves() },
	"applied by an agent": func(p *editedLoop, text string) {
		p.applies(change.Actor{Kind: change.ActorAgent, Name: "helper"}, text)
	},
	"written by a person on the server": func(p *editedLoop, text string) { p.pulls(model.Origin{Kind: model.OriginHuman}, text) },
	"written by an agent on the server": func(p *editedLoop, text string) { p.pulls(model.Origin{Kind: model.OriginAgent}, text) },
}

// writesFiles are the settings for when a run writes the translated files.
var writesFiles = map[string]string{"after each run": "", "on-converge": project.MaterializeOnConverge}

// Somebody writes a translation, and its original changes afterwards. Every
// reader then marks the text and leaves it for a person, and no run and no merge
// writes over it, whoever wrote it and however. No run sends it to the model,
// and the content memory gets no pair of it with the new original.
func TestUp_KeepsACorrectionOnceItsOriginalChanges(t *testing.T) {
	parallelProjects(t)
	const correction = "Hele flåten"
	for gateName, ship := range shipGates {
		for files, materialize := range writesFiles {
			for how, corrects := range corrections {
				t.Run(gateName+", "+files+", "+how, func(t *testing.T) {
					t.Parallel()
					p := newEditedLoop(t)
					p.project(func(proj *project.KapiProject) {
						proj.ShipGate, proj.Defaults.Materialize = ship, materialize
					})
					corrects(p, correction)
					require.Equal(t, correction, p.file()["fleet"])
					before := p.stands()
					assert.Zero(t, before.status)
					assert.Zero(t, before.waits)
					assert.Empty(t, before.review)

					p.source("Our fleet", "Save")
					assert.Equal(t, marked("fleet"), p.stands(), "before a run")
					assert.Equal(t, []string{"fleet"}, p.marks())
					sent := p.prompts()
					for range 2 {
						out := p.up()
						assert.Zero(t, out.ReplacedEdits)
						assert.Zero(t, out.RedraftedUnits())
						assert.Equal(t, 1, out.StaleUnits())
						if ship == nil {
							assert.Zero(t, out.Passes, "there is nothing to draft")
						}
						require.Len(t, out.Locales, 1)
						assert.True(t, out.Locales[0].Parked)
						assert.Contains(t, shows(t, out), "1 wait for a person, and a run leaves them as they are")
					}
					assert.Zero(t, p.merge().ReplacedEdits)
					assert.Empty(t, sent(), "nothing goes to the model")
					assert.Equal(t, correction, p.file()["fleet"])
					assert.Equal(t, marked("fleet"), p.stands(), "after two runs and a merge")
					assert.Equal(t, []string{"fleet"}, p.marks())
					assert.Equal(t, check.VerdictFailed, p.checks(true).Verdict)
					assert.Equal(t, []string{correction}, p.memory("Fleet"))
					assert.Empty(t, p.memory("Our fleet"))

					p.approves()
					after := p.stands()
					assert.Empty(t, p.marks())
					assert.Zero(t, after.status, "a person looked at both")
					assert.Zero(t, after.waits)
					assert.Empty(t, after.review)
				})
			}
		}
	}
}

// shows is the report of a run as the command prints it.
func shows(t *testing.T, out ConvergeOutput) string {
	t.Helper()
	var text bytes.Buffer
	require.NoError(t, out.FormatText(&text))
	return text.String()
}

// A person can ask for a new draft of a correction whose original changed. The
// draft takes its place, with one call to the model, and waits for a review.
func TestUp_ARequestedDraftReplacesAnOutdatedCorrection(t *testing.T) {
	parallelProjects(t)
	const correction = "Hele flåten"
	for gateName, ship := range shipGates {
		for files, materialize := range writesFiles {
			for how, corrects := range corrections {
				t.Run(gateName+", "+files+", "+how, func(t *testing.T) {
					t.Parallel()
					p := newEditedLoop(t)
					p.project(func(proj *project.KapiProject) {
						proj.ShipGate, proj.Defaults.Materialize = ship, materialize
					})
					corrects(p, correction)
					p.source("Our fleet", "Save")
					p.up()

					sent := p.prompts()
					drafted := p.asks().Target
					require.Contains(t, drafted, "Our")
					require.Len(t, sent(), 1)
					for range 2 {
						p.up()
						assert.Zero(t, p.merge().ReplacedEdits, "somebody asked for it")
						assert.Equal(t, drafted, p.file()["fleet"])
					}
					assert.Len(t, sent(), 1, "the later runs draft nothing")
					after := p.stands()
					assert.Zero(t, after.waits)
					assert.Empty(t, after.left)
					assert.NotContains(t, p.memory("Our fleet"), correction)
				})
			}
		}
	}
}

// A step of a flow can write a translation without the content memory and
// without the model. The correction stays all the same.
func TestUp_KeepsACorrectionWhateverTheStepsAre(t *testing.T) {
	parallelProjects(t)
	const correction = "Hele flåten"
	for name, steps := range map[string][]string{
		"pseudo-translate":                        {"pseudo-translate"},
		"translate":                               {"translate"},
		"recycle, pseudo-translate":               {"recycle", "pseudo-translate"},
		"pseudo-translate, recycle and translate": {"pseudo-translate", "recycle", "translate"},
	} {
		for how, corrects := range corrections {
			t.Run(name+", "+how, func(t *testing.T) {
				t.Parallel()
				p := newEditedLoop(t)
				corrects(p, correction)
				p.project(func(proj *project.KapiProject) {
					configured := map[string]flow.FlowStep{}
					for _, step := range proj.Flows["translate"].Steps {
						configured[step.Tool] = step
					}
					proj.Flows["translate"].Steps = nil
					for _, tool := range steps {
						step := configured[tool]
						step.Tool = tool
						proj.Flows["translate"].Steps = append(proj.Flows["translate"].Steps, step)
					}
				})
				p.source("Our fleet", "Save the plan")
				saved := p.file()["save"]
				for range 2 {
					p.up()
					p.merge()
					assert.Equal(t, correction, p.file()["fleet"])
					assert.NotEqual(t, saved, p.file()["save"], "the other text has a new draft")
					assert.Equal(t, 1, p.stands().waits)
				}
			})
		}
	}
}

// A language that does not ship yet has no file, and kapi keeps its
// translations in the workspace. A correction there is kept and marked too, and
// `kapi merge` writes it to the file.
func TestUp_KeepsACorrectionThatHasNoFileYet(t *testing.T) {
	parallelProjects(t)
	const correction = "Hele flåten"
	for how, who := range map[string]change.Actor{
		"a person": changePerson, "an agent": {Kind: change.ActorAgent, Name: "helper"},
	} {
		for _, approved := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, approved %t", how, approved), func(t *testing.T) {
				t.Parallel()
				p := newUntranslatedLoop(t)
				p.project(func(proj *project.KapiProject) { proj.ShipGate = shipGates["established: 100"] })
				p.up()
				p.applies(who, correction)
				if approved {
					p.approves()
				}
				p.source("Our fleet", "Save")
				for range 2 {
					assert.Equal(t, marked("fleet"), p.stands())
					p.up()
					require.NoFileExists(t, p.target())
				}
				p.merge()
				assert.Equal(t, correction, p.file()["fleet"])
				assert.Equal(t, marked("fleet"), p.stands())
				p.up()
				assert.Equal(t, correction, p.file()["fleet"])
				assert.Empty(t, p.memory("Our fleet"))
			})
		}
	}
}

// Wording that somebody writes for the new original ends the mark. So does the
// earlier original once it is back.
func TestUp_TheMarkOfACorrectionEnds(t *testing.T) {
	parallelProjects(t)
	const correction = "Hele flåten"
	for how, ends := range map[string]func(p *editedLoop){
		"another correction in the file": func(p *editedLoop) { p.types("Flåten vår") },
		"another correction in kapi":     func(p *editedLoop) { p.applies(changePerson, "Flåten vår") },
		"the original is back":           func(p *editedLoop) { p.source("Fleet", "Save") },
	} {
		for made, corrects := range corrections {
			t.Run(how+", "+made, func(t *testing.T) {
				t.Parallel()
				p := newEditedLoop(t)
				corrects(p, correction)
				p.source("Our fleet", "Save")
				p.up()
				require.Equal(t, 1, p.stands().waits)
				ends(p)
				want := p.file()["fleet"]
				sent := p.prompts()
				for range 2 {
					got := p.stands()
					assert.Zero(t, got.waits)
					assert.Empty(t, got.left)
					p.up()
					p.merge()
					assert.Equal(t, want, p.file()["fleet"])
				}
				assert.Empty(t, sent())
			})
		}
	}
}

// The words of a run are nobody's correction. Once their original changes, a run
// drafts the text again, also where a person approved the draft or a reviewer
// rejected the correction in the file.
func TestUp_DraftsAgainWhatNobodyWroteOrSomebodyRejected(t *testing.T) {
	parallelProjects(t)
	for how, before := range map[string]func(p *editedLoop){
		"a draft":                func(*editedLoop) {},
		"an approved draft":      (*editedLoop).approves,
		"a draft that kapi read": (*editedLoop).reads,
		"a rejected correction": func(p *editedLoop) {
			p.applies(changePerson, "Hele flåten")
			p.decides(change.OutcomeReject)
		},
		"a rejected correction in the file": func(p *editedLoop) {
			p.types("Hele flåten")
			p.reads()
			p.decides(change.OutcomeReject)
		},
	} {
		for gateName, ship := range shipGates {
			t.Run(how+", "+gateName, func(t *testing.T) {
				t.Parallel()
				p := newEditedLoop(t)
				p.project(func(proj *project.KapiProject) { proj.ShipGate = ship })
				before(p)
				p.source("Our fleet", "Save")
				got := p.stands()
				assert.Zero(t, got.waits)
				assert.Empty(t, got.left)
				assert.Equal(t, 1, got.plan)
				p.up()
				p.merge()
				assert.Contains(t, p.file()["fleet"], "Our")
			})
		}
	}
}

// A text that waits for a person is no work for a run. In a project with no gate,
// a language with no other work gets no pass, and the plan states what waits.
func TestUp_WhatWaitsForAPersonStartsNoPass(t *testing.T) {
	plans := func(p *editedLoop) (UpPlanOutput, string) {
		p.t.Helper()
		proj, err := project.Load(p.recipe)
		require.NoError(p.t, err)
		p.a.SourceLang = "en-GB"
		plan, err := p.a.computeProjectPlan(p.t.Context(), proj, p.recipe, planRun{})
		require.NoError(p.t, err)
		var out bytes.Buffer
		require.NoError(p.t, plan.FormatText(&out))
		return plan, out.String()
	}
	leaves := func(p *editedLoop) {
		p.t.Helper()
		before, sent := p.file(), p.prompts()
		for range 2 {
			out := p.up()
			assert.Zero(p.t, out.Passes)
			assert.Equal(p.t, 1, out.StaleUnits())
			assert.False(p.t, out.Converged)
			assert.Equal(p.t, before, p.file())
		}
		assert.Empty(p.t, sent())
	}
	t.Run("a correction", func(t *testing.T) {
		p := newEditedLoop(t)
		p.project(func(proj *project.KapiProject) { proj.ShipGate = nil })
		p.types("Hele flåten")
		p.up()
		p.source("Our fleet", "Save")
		plan, text := plans(p)
		assert.Equal(t, 1, plan.Totals.LeftForPerson)
		assert.Zero(t, plan.Totals.Unanswered)
		assert.Zero(t, plan.Totals.AIRemaining)
		assert.Contains(t, text, "Nothing to translate. 1 block(s) wait for a person: their source changed after somebody wrote the translation")
		assert.Contains(t, formatPlanLine(plan), "plan: nothing to translate · 1 wait for a person")
		leaves(p)
	})
	t.Run("a new draft in place of an approved one", func(t *testing.T) {
		p := newEditedLoop(t)
		p.project(func(proj *project.KapiProject) { proj.ShipGate = nil })
		p.approves()
		p.source("Our fleet", "Save")
		p.up()
		p.merge()
		require.Contains(t, p.file()["fleet"], "Our")
		plan, text := plans(p)
		assert.Zero(t, plan.Totals.LeftForPerson)
		assert.Zero(t, plan.Totals.AIRemaining)
		assert.Contains(t, text, "Nothing to translate. 1 block(s) have a new translation since their source changed")
		assert.Contains(t, formatPlanLine(plan), "1 have a new translation since their source changed, and wait for a person")
		leaves(p)
	})
	t.Run("one of each", func(t *testing.T) {
		p := newEditedLoop(t)
		p.project(func(proj *project.KapiProject) { proj.ShipGate = nil })
		p.approves()
		p.source("Our fleet", "Save")
		p.up()
		p.merge()
		texts := p.file()
		texts["save"] = "Ta vare på"
		data, err := json.Marshal(texts)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(p.target(), data, 0o644))
		p.up()
		p.source("Our fleet", "Save it")
		plan, text := plans(p)
		assert.Equal(t, 1, plan.Totals.LeftForPerson)
		assert.Equal(t, 1, plan.waiting)
		assert.Contains(t, text, "Nothing to translate. 1 block(s) wait for a person: their source changed after somebody wrote the translation")
		assert.Contains(t, text, "1 block(s) have a new translation since their source changed")
		line := formatPlanLine(plan)
		assert.Contains(t, line, "1 have a new translation since their source changed, and wait for a person")
		assert.Contains(t, line, "1 wait for a person: their source changed after somebody wrote the translation")
	})
}

// A person approves a draft, its original changes, and a run drafts the text
// again. The approval is then of neither the wording nor the original. The next
// change of the original counts for whoever wrote the wording there is: a run
// drafts its own again, and leaves what somebody wrote.
func TestUp_AThirdOriginalCountsForTheWordingOfNow(t *testing.T) {
	parallelProjects(t)
	const correction = "Hele flåten"
	for gateName, ship := range shipGates {
		for _, written := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, written by somebody %t", gateName, written), func(t *testing.T) {
				t.Parallel()
				p := newEditedLoop(t)
				p.project(func(proj *project.KapiProject) { proj.ShipGate = ship })
				p.approves()
				p.source("Our fleet", "Save")
				p.up()
				p.merge()
				require.Contains(t, p.file()["fleet"], "Our")
				if written {
					p.types(correction)
					p.up()
				}

				p.source("Your fleet", "Save")
				for range 2 {
					p.up()
					p.merge()
					if written {
						assert.Equal(t, correction, p.file()["fleet"])
						assert.Equal(t, marked("fleet"), p.stands())
					} else {
						assert.Contains(t, p.file()["fleet"], "Your")
						assert.Zero(t, p.stands().waits)
					}
				}
			})
		}
	}
}

// Review shows the correction with its original once that original changed. A
// run sends nothing. When a person asks for a new draft, the model gets both, in
// a project whose rules are the same as when kapi read the correction. The draft
// that the correction replaced is not sent.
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
			asked := func() (sent []string) {
				for _, prompt := range p.prompts {
					if strings.Contains(prompt, offlineAfter) {
						sent = append(sent, prompt)
					}
				}
				return sent
			}
			p.up()
			require.Empty(t, asked())
			p.a.SourceLang = "" // the request is a command of its own
			_, err = p.a.Redraft(t.Context(), p.recipe, RedraftRequest{Decision: "decision:src/app.json|offline|nb"})
			require.NoError(t, err)
			sent := asked()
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
	parallelProjects(t)
	const texts = 20
	for name, ship := range shipGates {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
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
				assert.Empty(t, p.marks(), "day %d", day)
			}
			assert.Empty(t, sent(), "the run translates none of them again")
		})
	}
}

// Without a write on record, nothing shows which original a translation is for.
// The run leaves it, and it withholds nothing. The original was another one when a
// run first read the two, so the block is marked for a person
// (TestByHand_AChangedOriginalWaitsForAPerson).
func TestUp_ATranslationWithoutARecordIsNotOutdated(t *testing.T) {
	p := newUntranslatedLoop(t)
	p.puts(`{"fleet":"Hele flåten","save":"Lagre"}`)
	p.up()
	p.source("Our fleet", "Save")
	assert.Zero(t, p.stands().status)
	p.up()
	assert.Equal(t, "Hele flåten", p.file()["fleet"])
	assert.False(t, p.a.newLoopWrites(t.Context(), p.dir).recorded(), "the run records no first version")
	assert.Equal(t, []string{"fleet"}, p.marks())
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
	p.types("Flåten vår")
	p.up()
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
	assert.Equal(t, marked("save"), p.stands())
	p.up()
	assert.Equal(t, map[string]string{"fleet": "Lagre", "save": "Lagre"}, p.file())
	assert.Equal(t, marked("save"), p.stands())
	assert.Empty(t, p.memory("Save the plan"))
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
		assert.Empty(t, p.marks())
		assert.Equal(t, "Hele flåten", p.file()["fleet"])
		p.source("Our fleet", "Save")
		p.puts(string(branch))
		p.up()
		assert.Equal(t, standing{ships: true}, p.stands())
		assert.Empty(t, p.marks())
		assert.Equal(t, "Flåten vår", p.file()["fleet"])
	}
}

// Markdown names a paragraph by its place, so a paragraph added above gives
// each one below another name. The correction stays with its paragraph, and goes
// outdated with the original of that paragraph.
func TestUp_ACorrectionStaysWithItsParagraph(t *testing.T) {
	parallelProjects(t)
	const correction, added = "Betal i kassen.", "Bring your papers."
	guide := func(paragraphs ...string) string { return strings.Join(paragraphs, "\n\n") + "\n" }
	source := func(p *editedLoop, paragraphs ...string) {
		p.t.Helper()
		require.NoError(p.t, os.MkdirAll(filepath.Join(p.dir, "docs"), 0o755))
		require.NoError(p.t, os.WriteFile(filepath.Join(p.dir, "docs", "guide.md"), []byte(guide(paragraphs...)), 0o644))
	}
	target := func(p *editedLoop) string { return filepath.Join(p.dir, "out", "nb", "guide.md") }
	translated := func(p *editedLoop) []string {
		p.t.Helper()
		data, err := os.ReadFile(target(p))
		require.NoError(p.t, err)
		return strings.Split(strings.TrimSpace(string(data)), "\n\n")
	}
	applies := func(who change.Actor) func(p *editedLoop) {
		return func(p *editedLoop) {
			svc, err := p.a.ChangeService(p.t.Context(), ChangeServiceOptions{Project: p.recipe, Origin: "apply"})
			require.NoError(p.t, err)
			nb := model.EditionKey{Locale: "nb"}
			page, err := svc.Read(p.t.Context(), change.ReadRequest{Doc: "docs/guide.md", Editions: []model.EditionKey{nb}})
			require.NoError(p.t, err)
			at := page.Blocks[1].Ref
			at.Edition = nb
			res, err := svc.Apply(p.t.Context(), change.Set{Ops: []change.Op{setTo(at, page.Blocks[1].Editions["nb"].Rev, correction)}}, who)
			require.NoError(p.t, err)
			require.Equal(p.t, change.SetApplied, res.Status, "%+v", res.Ops)
		}
	}
	for how, corrects := range map[string]func(p *editedLoop){
		"typed": func(p *editedLoop) {
			was := translated(p)
			was[1] = correction
			require.NoError(p.t, os.WriteFile(target(p), []byte(guide(was...)), 0o644))
			p.up()
		},
		"applied by a person": applies(changePerson),
		"applied by an agent": applies(change.Actor{Kind: change.ActorAgent, Name: "helper"}),
	} {
		for when, adds := range map[string]func(p *editedLoop){
			"added in an earlier commit": func(p *editedLoop) {
				source(p, "# Harbor", added, "Pay at the desk.", "Leave the key.")
				for range 2 {
					p.up()
					assert.Zero(p.t, p.stands().status, "the paragraph only moved")
					require.Contains(p.t, translated(p), correction)
				}
			},
			"added to both files with the change of the original": func(p *editedLoop) {
				was := translated(p)
				require.NoError(p.t, os.WriteFile(target(p), []byte(guide(was[0], "Ta med papirene.", correction, was[2])), 0o644))
			},
			"added with the change of the original": nil,
		} {
			t.Run(how+", "+when, func(t *testing.T) {
				t.Parallel()
				p := newUntranslatedLoop(t)
				p.project(func(proj *project.KapiProject) {
					proj.Collections = append(proj.Collections, project.Collection{Name: "docs", Path: "docs/*.md", Target: "out/{lang}/{path}.md"})
				})
				source(p, "# Harbor", "Pay at the desk.", "Leave the key.")
				p.up()
				corrects(p)
				require.Len(t, translated(p), 3)
				require.Equal(t, correction, translated(p)[1])

				if adds == nil {
					// The original of the correction is gone, and two paragraphs are
					// new in its place. Nothing on record shows which one the
					// correction belongs to. It stays, and the language does not ship.
					source(p, "# Harbor", added, "Pay at the gate.", "Leave the key.")
					for range 2 {
						p.up()
						assert.Contains(t, translated(p), correction)
						assert.False(t, p.stands().ships)
						assert.NotContains(t, append(p.memory(added), p.memory("Pay at the gate.")...), correction)
					}
					return
				}
				adds(p)
				source(p, "# Harbor", added, "Pay at the gate.", "Leave the key.")
				for range 2 {
					got := p.stands()
					assert.Equal(t, 1, got.status)
					assert.Equal(t, 1, got.waits)
					p.up()
					p.merge()
					assert.Contains(t, translated(p), correction)
					assert.Empty(t, p.memory("Pay at the gate."))
				}
			})
		}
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
// correction in it is kept and marked as well once its original changes.
func TestUp_KeepsACorrectionInACatalogOnceItsOriginalChanges(t *testing.T) {
	const correction = "Hele flåten"
	applies := func(p *editedLoop, who change.Actor, text string) {
		p.t.Helper()
		svc, err := p.a.ChangeService(p.t.Context(), ChangeServiceOptions{Project: p.recipe, Origin: "apply"})
		require.NoError(p.t, err)
		nb := model.EditionKey{Locale: "nb"}
		page, err := svc.Read(p.t.Context(), change.ReadRequest{Doc: "src/App.xcstrings", Editions: []model.EditionKey{nb}})
		require.NoError(p.t, err)
		at := page.Blocks[0].Ref
		at.Edition = nb
		res, err := svc.Apply(p.t.Context(), change.Set{Ops: []change.Op{setTo(at, page.Blocks[0].Editions["nb"].Rev, text)}}, who)
		require.NoError(p.t, err)
		require.Equal(p.t, change.SetApplied, res.Status, "%+v", res.Ops)
	}
	for how, applied := range map[string]*change.Actor{
		"typed":               nil,
		"applied by a person": &changePerson,
		"applied by an agent": {Kind: change.ActorAgent, Name: "helper"},
	} {
		for _, pseudo := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, pseudo-translate %t", how, pseudo), func(t *testing.T) {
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
				if applied == nil {
					replaces(`"`+drafted[0]+`"`, `"`+correction+`"`)
				} else {
					applies(p, *applied, correction)
				}
				p.up()
				assert.Zero(t, p.stands().status)
				if pseudo {
					p.project(func(proj *project.KapiProject) {
						proj.Flows["translate"].Steps = []flow.FlowStep{{Tool: "pseudo-translate"}}
					})
				}

				replaces(`"Fleet"`, `"Our fleet"`)
				sent := p.prompts()
				for range 2 {
					got := p.stands()
					assert.Equal(t, 1, got.status)
					assert.Equal(t, 1, got.waits)
					assert.Zero(t, got.plan)
					assert.Equal(t, check.VerdictFailed, p.checks(true).Verdict)
					p.up()
					assert.Contains(t, read(), `"`+correction+`"`)
				}
				assert.Empty(t, sent())
				assert.Equal(t, []string{correction}, p.memory("Fleet"))
				assert.Empty(t, p.memory("Our fleet"), "the correction is not learned for the new original")

				replaces(`"`+correction+`"`, `"Flåten vår"`)
				p.up()
				assert.Zero(t, p.stands().status, "a person wrote the translation of the new original")
				assert.Equal(t, check.VerdictPassed, p.checks(true).Verdict)
				assert.Contains(t, p.memory("Our fleet"), "Flåten vår")
			})
		}
	}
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
