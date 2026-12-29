//go:build !js

package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/memory"
)

// typed are the ways a translation is written through kapi by somebody who is
// not a run.
var typed = []struct {
	name, actor string
	write       func(p *followProject, b change.BlockRead, text string)
}{
	{"a person", string(change.ActorPerson), func(p *followProject, b change.BlockRead, text string) {
		p.typeAs(b, text, change.Actor{Kind: change.ActorPerson, Name: "test"})
	}},
	{"an agent", string(change.ActorAgent), func(p *followProject, b change.BlockRead, text string) {
		p.typeAs(b, text, change.Actor{Kind: change.ActorAgent, Name: "test"})
	}},
	{"an agent over MCP", string(change.ActorAgent), func(p *followProject, b change.BlockRead, text string) {
		session := editSession(p.t, p.a, "test-agent")
		var page mcpPage
		isErr, body := callEditTool(p.t, session, "read_blocks", map[string]any{"doc": p.source(), "project": p.recipe}, &page)
		require.False(p.t, isErr, body)
		ref, _, _ := page.blockWith(p.t, b.Text)
		ref["edition"] = "fr"
		held := model.AbsentRevision
		if ed, ok := b.Editions["fr"]; ok {
			held = ed.Rev
		}
		var res change.Result
		isErr, body = callEditTool(p.t, session, "apply_edits", map[string]any{"project": p.recipe, "ops": []any{
			map[string]any{"op": "set_content", "at": ref, "if_match": held, "text": text},
		}}, &res)
		require.False(p.t, isErr, body)
		require.Equal(p.t, change.SetApplied, res.Status, body)
	}},
}

// typeAs writes the French beside b as actor sends it.
func (p *followProject) typeAs(b change.BlockRead, text string, actor change.Actor) {
	p.t.Helper()
	at := b.Ref
	at.Edition = model.Variant("fr")
	op := change.Op{Kind: change.KindSetContent, At: at, IfMatch: model.AbsentRevision, Body: &change.SetContent{Text: &text}}
	if ed, ok := b.Editions["fr"]; ok {
		op.IfMatch = ed.Rev
	}
	res, err := changeService(p.t, p.a, p.recipe).Apply(p.t.Context(), change.Set{Ops: []change.Op{op}}, actor)
	require.NoError(p.t, err)
	require.Equal(p.t, change.SetApplied, res.Status, "%+v", res)
}

// asks requests a new draft of the French of a text, as `kapi context redraft`
// and Review do.
func (p *followProject) asks(source string) {
	p.t.Helper()
	at := blockReading(p.t, p.read(), source).Ref
	_, err := p.a.Redraft(p.t.Context(), p.recipe, RedraftRequest{Decision: "decision:" + p.source() + "|" + at.Block + "|fr"})
	require.NoError(p.t, err)
}

// remembers lists the French the content memory holds for a source text.
func (p *followProject) remembers(source string) []string {
	p.t.Helper()
	db, err := p.a.ProjectDB(p.t.Context(), filepath.Dir(p.recipe))
	require.NoError(p.t, err)
	found, err := db.Memory().LookupText(p.t.Context(), source, "en", "fr", memory.LookupOptions{MinScore: 1, MaxResults: 5})
	require.NoError(p.t, err)
	var out []string
	for _, m := range found {
		out = append(out, m.Entry.VariantText("fr"))
	}
	return out
}

// lastWrite is the latest recorded change to the French of a text.
func (p *followProject) lastWrite(source string) history.Row {
	p.t.Helper()
	b := blockReading(p.t, p.read(), source)
	_, scope := p.ledger()
	row, ok := p.a.newLoopWrites(p.t.Context(), filepath.Dir(p.recipe)).last(scope, b.Ref.Block, "fr")
	require.True(p.t, ok)
	return row
}

var recycleOnce = ConvergeOptions{MaxPasses: 1, noChecks: true, recycleOnly: true}

// A translation somebody wrote through kapi, and nobody decided, is outdated
// when its source changes: status counts it, a run that drafts nothing leaves
// it and says so, the content memory never learns it for the new source, and a
// run that drafts translates the text again.
func TestATypedTranslationIsOutdatedWhenItsSourceChanges(t *testing.T) {
	texts := []string{"Moor the boat.", "Unload the crates.", "Sign the list."}
	const changed = "Unload the heavy crates before noon."
	for _, f := range placeFormats {
		for _, by := range typed {
			t.Run(f.ext+"/"+by.name, func(t *testing.T) {
				p := newTranslatedProject(t, f, texts, nil)
				fr := french(texts)
				for i, text := range texts {
					by.write(p, blockReading(t, p.read(), text), fr[i])
				}
				p.converge(recycleOnce)
				require.Zero(t, p.standing().Stale)
				require.Equal(t, []string{fr[1]}, p.remembers(texts[1]))
				assert.Equal(t, by.actor, p.lastWrite(texts[1]).Actor, "a run that repeats the wording leaves it theirs")

				p.writeSource("Wear a vest.", texts[0], changed, texts[2])
				got := p.standing()
				assert.Equal(t, 1, got.Stale)
				assert.Zero(t, got.StaleAwaitingDraft)
				assert.Equal(t, 1, got.StaleAwaitingReview)
				assert.Equal(t, 2, got.AtLeast[string(model.TargetStatusTranslated)])

				for _, opts := range []ConvergeOptions{recycleOnce, {MaxPasses: 1, noChecks: true}} {
					out := p.converge(opts)
					assert.Zero(t, out.RedraftedUnits(), "the run drafted nothing in its place")
					assert.Equal(t, 1, out.StaleUnits())
					assert.Equal(t, fr, p.held()[1:], "the file keeps every translation")
					assert.Empty(t, p.remembers(changed))
				}
				assert.NotEmpty(t, p.held()[0], "the run drafted the new text")

				p.asks(changed)
				assert.Zero(t, p.standing().Stale)
				held := p.held()
				assert.NotEqual(t, fr[1], held[2])
				assert.Equal(t, []string{fr[0], fr[2]}, []string{held[1], held[3]})
			})
		}
	}
}

// A correction typed into a file that names its texts by their place is kept as
// well, also once another paragraph is added above it.
func TestACorrectionTypedIntoTheFileIsKeptWhenItsSourceChanges(t *testing.T) {
	texts := []string{"Moor the boat.", "Unload the crates.", "Sign the list."}
	const changed, correction = "Unload the heavy crates before noon.", "Videz toutes les caisses."
	for _, f := range placeFormats {
		t.Run(f.ext, func(t *testing.T) {
			p := newTranslatedProject(t, f, texts, french(texts))
			p.run()
			writePairingFile(t, p.recipe, p.target(), f.write([]string{french(texts)[0], correction, french(texts)[2]}))
			p.run()
			require.Equal(t, history.ActorExternal, p.lastWrite(texts[1]).Actor)

			keeps := func(waits int) {
				t.Helper()
				for range 2 {
					got := p.standing()
					assert.Equal(t, waits, got.Stale)
					assert.Equal(t, waits, got.StaleAwaitingReview)
					p.run()
					assert.Contains(t, p.held(), correction)
					assert.Empty(t, p.remembers(changed))
				}
			}
			p.writeSource(append([]string{"Wear a vest."}, texts...)...)
			keeps(0)
			p.writeSource("Wear a vest.", texts[0], changed, texts[2])
			keeps(1)
			require.Equal(t, correction, blockReading(t, p.read(), changed).Editions["fr"].Text)

			p.asks(changed)
			assert.Zero(t, p.standing().Stale)
			assert.NotContains(t, p.held(), correction)
		})
	}
}

// The draft that replaces a translation somebody wrote is told their wording
// and the source it was for, as it is for an approved one.
func TestADraftIsToldTheTypedTranslationItReplaces(t *testing.T) {
	texts := []string{"Moor the boat.", "Unload the crates."}
	for _, by := range typed {
		t.Run(by.name, func(t *testing.T) {
			p := newTranslatedProject(t, followFormats[0], texts, nil)
			p.bindVoice("technical-docs")
			for i, text := range texts {
				by.write(p, blockReading(t, p.read(), text), french(texts)[i])
			}
			p.converge(recycleOnce)
			p.writeSource(texts[0], "Unload the heavy crates before noon.")

			sent := providerSaw(t)
			p.run()
			assert.Empty(t, sent(), "a run leaves the text for a person")
			p.asks("Unload the heavy crates before noon.")
			assert.Contains(t, sent(), "previous source: "+texts[1])
			assert.Contains(t, sent(), "previous translation: "+french(texts)[1])
		})
	}
}

// bindVoice binds a starter voice to the project.
func (p *followProject) bindVoice(pack string) {
	p.t.Helper()
	proj, err := project.Load(p.recipe)
	require.NoError(p.t, err)
	proj.Defaults.Voice = &project.VoiceBinding{Pack: pack}
	require.NoError(p.t, project.Save(p.recipe, proj))
}

// The context a typed translation was checked under says what its wording
// answered to. It does not put the translation among those a run drafts again
// when the rules change.
func TestATypedTranslationIsNotRedraftedForAnotherVoice(t *testing.T) {
	texts := []string{"Moor the boat.", "Unload the crates."}
	p := newTranslatedProject(t, followFormats[0], texts, nil)
	p.bindVoice("technical-docs")
	for i, text := range texts {
		p.typeAs(blockReading(t, p.read(), text), french(texts)[i], change.Actor{Kind: change.ActorPerson, Name: "test"})
	}
	assert.NotEmpty(t, p.lastWrite(texts[0]).Producer.ContextFingerprint)

	p.bindVoice("marketing-blog")
	proj, err := project.Load(p.recipe)
	require.NoError(t, err)
	root := filepath.Dir(p.recipe)
	units, err := p.a.UnitsFromProject(proj, root, "")
	require.NoError(t, err)
	cmd := NewEnvCommand(t.Context(), "up")
	AddProjectFlag(cmd)
	require.NoError(t, cmd.Flags().Set(projectFlagName, p.recipe))
	owed, err := p.a.supersededTargets(cmd, proj, root, units, nil)
	require.NoError(t, err)
	assert.Empty(t, owed)
}

// A draft of the new source that comes back in the wording somebody wrote for
// the old one is a translation of the new source, so no later run drafts it.
func TestADraftThatRepeatsATypedTranslationIsCurrent(t *testing.T) {
	const changed = "Unload the heavy crates before noon."
	q := newTranslatedProject(t, followFormats[0], []string{changed}, nil)
	q.run()
	draft := q.held()[0]
	devenvtest.AnotherDataRoot(t)

	p := newTranslatedProject(t, followFormats[0], []string{"Unload the crates."}, nil)
	p.typeAs(p.read()[0], draft, change.Actor{Kind: change.ActorPerson, Name: "test"})
	p.converge(recycleOnce)
	p.writeSource(changed)
	require.Equal(t, 1, p.standing().Stale)

	p.asks(changed)
	assert.Equal(t, []string{draft}, p.held())
	assert.Zero(t, p.standing().Stale)
	assert.Equal(t, string(change.ActorTool), p.lastWrite(changed).Actor)

	sent := providerSaw(t)
	p.run()
	assert.Empty(t, sent())
}

// A reviewer who turns an outdated translation down judges the translation of
// the earlier source, so the record names that source.
func TestARejectionOfATypedTranslationNamesItsSource(t *testing.T) {
	p := newTranslatedProject(t, followFormats[0], []string{"Unload the crates."}, nil)
	p.typeAs(p.read()[0], "Déchargez les caisses.", change.Actor{Kind: change.ActorAgent, Name: "test"})
	made := p.lastWrite("Unload the crates.")
	p.writeSource("Unload the heavy crates before noon.")
	p.decide(p.texts()[0].key, ReviewDecisionRejected)

	records := p.records()
	require.Len(t, records, 1)
	assert.Equal(t, made.Basis, records[0].Basis)
	assert.Equal(t, model.Origin{}, records[0].Origin)
	assert.Equal(t, 1, p.standing().Stale)
}

// inside are the edits that change part of a translation and name no source.
var inside = []struct {
	name string
	body func(text string) (change.Kind, change.Body)
}{
	{"replace_text", func(text string) (change.Kind, change.Body) {
		return change.KindReplaceText, &change.ReplaceText{Edits: []change.TextEdit{
			{Selection: firstWord(text), Text: "Hop"},
		}}
	}},
	{"mark", func(text string) (change.Kind, change.Body) {
		return change.KindMark, &change.Mark{Range: firstWord(text), Type: "fmt:bold"}
	}},
}

// firstWord selects the first word of text.
func firstWord(text string) change.Selection {
	word, _, _ := strings.Cut(text, " ")
	return change.Selection{Find: &word}
}

// editInside changes part of the French of the text at place i, as a person
// who lets the checks report.
func (p *followProject) editInside(i int, body func(string) (change.Kind, change.Body)) {
	p.t.Helper()
	b := p.read()[i]
	ed := b.Editions["fr"]
	at := b.Ref
	at.Edition = model.Variant("fr")
	kind, of := body(ed.Text)
	res, err := changeService(p.t, p.a, p.recipe).Apply(p.t.Context(), change.Set{Gate: change.GateReport,
		Ops: []change.Op{{Kind: kind, At: at, IfMatch: ed.Rev, Body: of}}}, change.Actor{Kind: change.ActorPerson, Name: "test"})
	require.NoError(p.t, err)
	require.Equal(p.t, change.SetApplied, res.Status, "%+v", res)
}

// An edit inside a translation leaves it made from the source it was made
// from. One made before that source changes does not hide the change, and one
// made after it does not make the translation current.
func TestAnEditInsideATranslationKeepsItsSource(t *testing.T) {
	const text, changed = "Unload the crates.", "Unload the heavy crates before noon."
	person := change.Actor{Kind: change.ActorPerson, Name: "test"}
	made := map[string]func(p *followProject){
		"typed":   func(p *followProject) { p.typeAs(p.read()[1], "Déchargez les caisses.", person) },
		"drafted": func(p *followProject) { p.run() },
		"approved": func(p *followProject) {
			p.typeAs(p.read()[1], "Déchargez les caisses.", person)
			p.decide(p.texts()[1].key, ReviewDecisionApproved)
		},
	}
	for how, make := range made {
		for _, edit := range inside {
			for _, first := range []string{"source", "edit"} {
				t.Run(how+"/"+edit.name+"/"+first+" first", func(t *testing.T) {
					p := newTranslatedProject(t, followFormats[0], []string{"Moor the boat.", text}, nil)
					make(p)
					basis := p.lastWrite(text).Basis
					require.NotEmpty(t, basis)
					if first == "source" {
						p.writeSource("Moor the boat.", changed)
						p.editInside(1, edit.body)
					} else {
						p.editInside(1, edit.body)
						p.writeSource("Moor the boat.", changed)
					}
					assert.Equal(t, basis, p.lastWrite(changed).Basis)
					assert.Equal(t, 1, p.standing().StaleAwaitingReview, "somebody edited it")

					out := p.converge(recycleOnce)
					assert.Equal(t, 1, out.StaleUnits())
					assert.Empty(t, p.remembers(changed))
				})
			}
		}
	}
}

// Writing the whole translation again is a translation of the source in front
// of the writer, and an edit inside wording nobody recorded names no source.
func TestAnEditNamesNoSourceItDoesNotKnow(t *testing.T) {
	const text, changed = "Unload the crates.", "Unload the heavy crates before noon."
	person := change.Actor{Kind: change.ActorPerson, Name: "test"}
	p := newTranslatedProject(t, followFormats[0], []string{text}, nil)
	p.typeAs(p.read()[0], "Déchargez les caisses.", person)
	p.writeSource(changed)
	require.Equal(t, 1, p.standing().Stale)
	p.typeAs(p.read()[0], "Déchargez les lourdes caisses avant midi.", person)
	assert.Zero(t, p.standing().Stale)

	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(p.recipe), filepath.FromSlash(p.target())), []byte("Videz les caisses.\n"), 0o644))
	p.editInside(0, inside[0].body)
	assert.Equal(t, []string{"Hop les caisses."}, p.held())
	assert.Empty(t, p.lastWrite(changed).Basis)
	assert.Zero(t, p.standing().Stale)
}

// A new draft of an approved text waits for a review, until its own source
// changes: then it is outdated too, and a run drafts it.
func TestADraftOfAnApprovedTextIsOutdatedInItsTurn(t *testing.T) {
	p := newTranslatedProject(t, followFormats[0], []string{"Unload the crates."}, nil)
	p.run()
	p.decide(p.texts()[0].key, ReviewDecisionApproved)
	p.writeSource("Unload the heavy crates.")
	p.run()
	require.Equal(t, 1, p.standing().StaleAwaitingReview)

	p.writeSource("Unload the heavy crates before noon.")
	assert.Equal(t, 1, p.standing().StaleAwaitingDraft)
	assert.Equal(t, 1, p.converge(ConvergeOptions{MaxPasses: 1, noChecks: true}).RedraftedUnits())
	assert.Equal(t, 1, p.standing().StaleAwaitingReview)
}

// An approval that names no translation approves none, so the translation is
// graded by its own write. It is outdated once its source moves, and drafted
// again once.
func TestAnApprovalThatNamesNoTranslation_LeavesItToTheWrite(t *testing.T) {
	const source = "Unload the crates."
	for name, hash := range map[string]string{"nor its source": "", "but its source": state.SourceHash(source)} {
		t.Run(name, func(t *testing.T) {
			p := newTranslatedProject(t, followFormats[0], []string{source}, nil)
			p.run()
			st, scope := p.ledger()
			at := time.Now().UTC().Format(time.RFC3339)
			require.NoError(t, st.Put(t.Context(), state.UnitState{
				Scope: scope, Unit: p.texts()[0].key, Variant: model.Variant("fr"), Status: model.TargetStatusEstablished,
				Decision: state.Decision{ReviewState: ReviewDecisionApproved, By: "ada", At: at}, ContentHash: hash, Updated: at,
			}))
			assert.Zero(t, p.standing().AtLeast[string(model.TargetStatusEstablished)])

			p.writeSource("Unload the heavy crates.")
			assert.Equal(t, 1, p.standing().StaleAwaitingDraft)
			assert.Equal(t, 1, p.converge(ConvergeOptions{MaxPasses: 1, noChecks: true}).RedraftedUnits())
			assert.Zero(t, p.standing().Stale)
		})
	}
}
