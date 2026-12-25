//go:build !js

package host

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/storage"
)

// catalog writes the texts of a document under a key each.
var catalog = followFormat{"json", func(p []string) string {
	keys := map[string]string{"Moor": "moor", "Close": "close", "Shut": "shut", "Wear": "wear"}
	var fields []string
	for _, text := range p {
		first, _, _ := strings.Cut(text, " ")
		fields = append(fields, `"`+keys[first]+`": "`+text+`"`)
	}
	return "{" + strings.Join(fields, ", ") + "}\n"
}}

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

// outdated lists the texts whose translation a read of the document calls
// outdated, as inspect and an agent see it.
func (p *followProject) outdated() []string {
	p.t.Helper()
	var out []string
	for _, b := range p.read() {
		if b.Editions["fr"].Stale {
			out = append(out, b.Text)
		}
	}
	return out
}

const closeFR = "Fermez la porte."

// Somebody writes a translation into the file without kapi, in the words
// another text of the file was translated in through kapi. The write is of the
// other text: the one written by hand is not outdated, and no run drafts it.
func TestAHandWrittenTranslationIsNotAnotherTextsWrite(t *testing.T) {
	for _, f := range []followFormat{followFormats[0], catalog} {
		for _, way := range typed {
			for _, order := range []struct {
				name        string
				texts       []string
				kapi, other int
			}{
				{"below", []string{"Close the gate.", "Shut the gate."}, 0, 1},
				{"above", []string{"Shut the gate.", "Close the gate."}, 1, 0},
			} {
				t.Run(f.ext+"/"+way.name+"/"+order.name, func(t *testing.T) {
					p := newTranslatedProject(t, f, order.texts, nil)
					way.write(p, p.read()[order.kapi], closeFR)
					p.byHand(order.texts, closeFR, closeFR)
					check := func(outdated ...string) {
						t.Helper()
						assert.Equal(t, len(outdated), p.standing().Stale)
						assert.ElementsMatch(t, outdated, p.outdated())
					}
					check()
					p.converge(recycleOnce)
					check()
					p.run()
					assert.Equal(t, []string{closeFR, closeFR}, p.held())

					// The other text changes. Its translation is outdated, and it alone
					// is drafted again.
					texts := append([]string(nil), order.texts...)
					texts[order.kapi] = "Close the big gate."
					p.writeSource(texts...)
					check(texts[order.kapi])
					p.run()
					held := p.held()
					assert.Equal(t, closeFR, held[order.other])
					assert.NotEqual(t, closeFR, held[order.kapi])
					check()

					// And after that write replaced the words they shared.
					p.run()
					assert.Equal(t, held, p.held())
				})
			}
		}
	}
}

// In a file that names its texts by key, the text whose words the hand-written
// translation has goes away. The hand-written one stays as it is.
func TestAHandWrittenTranslationOutlivesTheTextWithItsWords(t *testing.T) {
	p := newTranslatedProject(t, catalog, []string{"Close the gate.", "Shut the gate."}, nil)
	p.typeAs(p.read()[0], closeFR, change.Actor{Kind: change.ActorPerson, Name: "test"})
	p.byHand([]string{"Close the gate.", "Shut the gate."}, closeFR, closeFR)
	p.writeSource("Shut the gate.")
	assert.Zero(t, p.standing().Stale)
	assert.Empty(t, p.outdated())
	p.run()
	assert.Equal(t, []string{closeFR}, p.held())
}

// The file changed by hand holds words a text above it had before.
func TestAHandWrittenTranslationInWordsNobodyHasNow(t *testing.T) {
	for _, f := range []followFormat{followFormats[0], catalog} {
		t.Run(f.ext, func(t *testing.T) {
			texts := []string{"Close the gate.", "Shut the gate."}
			p := newTranslatedProject(t, f, texts, nil)
			person := change.Actor{Kind: change.ActorPerson, Name: "test"}
			p.typeAs(p.read()[0], closeFR, person)
			p.typeAs(p.read()[1], "Fermez-la.", person)
			p.typeAs(p.read()[0], "Fermez le portail.", person)
			p.byHand(texts, "Fermez le portail.", closeFR)
			assert.Zero(t, p.standing().Stale)
			assert.Empty(t, p.outdated())
			p.run()
			assert.Equal(t, []string{"Fermez le portail.", closeFR}, p.held())
		})
	}
}

// Two texts were translated through kapi in the same words. A text added above
// them gives one the name the other had, and each still has the write that was
// made from its source.
func TestTextsWithOneTranslationKeepTheirOwnWrites(t *testing.T) {
	texts := []string{"Moor the boat.", "Close the gate.", "Shut the gate.", "Close the gate."}
	french := []string{"Amarrez le bateau.", closeFR, closeFR, closeFR}
	person := change.Actor{Kind: change.ActorPerson, Name: "test"}
	for _, f := range placeFormats {
		t.Run(f.ext, func(t *testing.T) {
			p := newTranslatedProject(t, f, texts, nil)
			for i, text := range french {
				p.typeAs(p.read()[i], text, person)
			}
			p.writeSource(append([]string{"Wear a vest."}, texts...)...)
			assert.Zero(t, p.standing().Stale)
			assert.Empty(t, p.outdated())
			p.run()
			assert.Equal(t, french, p.held()[1:])
			assert.Zero(t, p.standing().Stale)
			assert.Empty(t, p.outdated())

			// The last text changes. The translations it shares stay.
			p.writeSource("Wear a vest.", "Moor the boat.", "Close the gate.", "Shut the gate.", "Close the big gate.")
			assert.Equal(t, 1, p.standing().Stale)
			assert.Equal(t, []string{"Close the big gate."}, p.outdated())
			p.run()
			assert.Equal(t, french[:3], p.held()[1:4])
			assert.NotEqual(t, closeFR, p.held()[4])
		})
	}
}

// An edit inside a translation written by hand records no source, also when
// one change set edits it with the text whose words it has.
func TestAnEditInsideAHandWrittenTranslationNamesNoSource(t *testing.T) {
	texts := []string{"Close the gate.", "Shut the gate."}
	p := newTranslatedProject(t, catalog, texts, nil)
	p.typeAs(p.read()[0], closeFR, change.Actor{Kind: change.ActorPerson, Name: "test"})
	p.byHand(texts, closeFR, closeFR)
	var ops []change.Op
	for _, b := range p.read() {
		at := b.Ref
		at.Edition = model.Variant("fr")
		ops = append(ops, change.Op{Kind: change.KindReplaceText, At: at, IfMatch: b.Editions["fr"].Rev,
			Body: &change.ReplaceText{Edits: []change.TextEdit{{Selection: firstWord(closeFR), Text: "Verrouillez"}}}})
	}
	res, err := changeService(t, p.a, p.recipe).Apply(t.Context(), change.Set{Ops: ops}, change.Actor{Kind: change.ActorAgent, Name: "test"})
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res)
	assert.Equal(t, []string{"Verrouillez la porte.", "Verrouillez la porte."}, p.held())
	assert.Zero(t, p.standing().Stale)
	assert.Empty(t, p.outdated())
	assert.NotEmpty(t, p.lastWrite("Close the gate.").Basis)
	assert.Empty(t, p.lastWrite("Shut the gate.").Basis)
}

// An outdated translation whose text took another name stays outdated when a
// word of it is changed. The file holds the new wording by the time its history
// is read, so the text is looked up by the wording it had.
func TestAnEditInsideAMovedTranslationKeepsItsSource(t *testing.T) {
	p := newTranslatedProject(t, followFormats[0], []string{"Mind the step.", "Close the gate.", "Lock the shed."}, nil)
	p.run()
	p.typeAs(p.read()[1], closeFR, change.Actor{Kind: change.ActorPerson, Name: "test"})
	made := p.lastWrite("Close the gate.")
	p.writeSource("Ring the bell.", "Mind the step.", "Close the big gate.", "Lock the shed.")
	require.Equal(t, []string{"Close the big gate."}, p.outdated())
	p.editInside(2, func(string) (change.Kind, change.Body) {
		return change.KindReplaceText, &change.ReplaceText{Edits: []change.TextEdit{{Selection: firstWord(closeFR), Text: "Verrouillez"}}}
	})
	assert.Equal(t, made.Basis, p.lastWrite("Close the big gate.").Basis)
	assert.Equal(t, []string{"Close the big gate."}, p.outdated())
	assert.Equal(t, 1, p.standing().Stale)
}

// A translation somebody approved, or corrected by hand through kapi, is
// outdated when its source changes, whatever else in the file has its words.
func TestAnApprovedTranslationIsOutdatedBesideAHandWrittenDouble(t *testing.T) {
	for _, f := range []followFormat{followFormats[0], catalog} {
		for _, approve := range []bool{true, false} {
			t.Run(f.ext+"/"+map[bool]string{true: "approved", false: "corrected"}[approve], func(t *testing.T) {
				texts := []string{"Close the gate.", "Shut the gate."}
				p := newTranslatedProject(t, f, texts, nil)
				p.run()
				p.typeAs(p.read()[0], closeFR, change.Actor{Kind: change.ActorPerson, Name: "test"})
				if approve {
					p.decide(p.texts()[0].key, ReviewDecisionApproved)
				}
				p.byHand(texts, closeFR, closeFR)
				p.writeSource("Close the big gate.", "Shut the gate.")
				assert.Equal(t, 1, p.standing().Stale)
				assert.Equal(t, []string{"Close the big gate."}, p.outdated())
				p.converge(recycleOnce)
				assert.Equal(t, []string{closeFR, closeFR}, p.held())
				assert.Equal(t, 1, p.standing().Stale)
			})
		}
	}
}

// What the history says of the texts that have one translation, and which of
// them each text of the document answers to.
func TestWhoseWriteATranslationIs(t *testing.T) {
	made := func(block, before, after, basis string) history.Row {
		return history.Row{Block: block, Before: before, After: after, Basis: basis, ContentHash: "h:" + basis, Origin: "apply"}
	}
	seen := func(block, before, after, source string) history.Row {
		return history.Row{Block: block, Before: before, After: after, ContentHash: "h:" + source, Origin: history.OriginObserved}
	}
	text := func(unit, source string) heldText {
		return heldText{unit: unit, read: state.Reading{Revision: "T", Basis: source}}
	}
	tests := []struct {
		name string
		rows []history.Row
		// texts have the translation T now, and ask is the one asked about.
		texts []heldText
		ask   string
		want  string
	}{
		{"a changed text under another name", []history.Row{made("p", "absent", "T", "one")}, []heldText{text("p#2", "one!")}, "p#2", "p one"},
		{"beside the text that was translated", []history.Row{made("p", "absent", "T", "one")}, []heldText{text("p", "one"), text("p#2", "two")}, "p#2", ""},
		{"beside the text that was translated, which changed", []history.Row{made("p", "absent", "T", "one")}, []heldText{text("p", "one!"), text("p#2", "two")}, "p#2", ""},
		{"beside the text that was translated, which moved", []history.Row{made("p", "absent", "T", "one")}, []heldText{text("p#2", "one"), text("p#3", "two")}, "p#3", ""},
		{"one that changed and one that did not", []history.Row{made("p", "absent", "T", "one"), made("p#2", "absent", "T", "one")}, []heldText{text("p#2", "one"), text("p#3", "one!")}, "p#3", "p one"},
		{"nothing says which of two moved", []history.Row{made("p", "absent", "T", "one")}, []heldText{text("p#2", "one!"), text("p#3", "two")}, "p#2", ""},
		{"after a run filed it under its new name", []history.Row{made("p", "absent", "T", "one"), made("p#2", "T", "T", "one")}, []heldText{text("p#3", "one!")}, "p#3", "p#2 one"},
		{"another translation replaced it", []history.Row{made("p", "absent", "T", "one"), made("p", "T", "U", "one!")}, []heldText{text("p#2", "two")}, "p#2", ""},
		{"somebody replaced it in the file", []history.Row{made("p", "absent", "T", "one"), seen("p", "T", "U", "one")}, []heldText{text("p#2", "two")}, "p#2", ""},
		{"a read filed another text under its name", []history.Row{made("p", "absent", "T", "one"), seen("p", "T", "U", "new")}, []heldText{text("p#2", "one!")}, "p#2", "p one"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			row, ok := unclaimed(holdersOf(tt.rows, "T"), tt.texts)[tt.ask]
			got := ""
			if ok {
				got = row.Block + " " + row.Basis
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

// A table can hold one text in thousands of cells, with one translation. Every
// cell asks whose write its translation is, and four times the cells may cost
// about four times as much. A document's texts and changes are read once, and
// each write is looked at a few times however many cells there are.
func TestWhoseWriteATranslationIs_GrowsWithTheTexts(t *testing.T) {
	db, err := storage.OpenWith(filepath.Join(t.TempDir(), "context.db"), storage.ProjectOptions())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	hist, err := history.Open(db)
	require.NoError(t, err)

	// Each case writes the history of n cells, and says from which source the
	// cell i was translated and what it reads now, under which name.
	cases := []struct {
		name   string
		source func(i int) string
		now    func(i int) (name, source string)
		// moved writes every cell again under the name it has now, and replaced
		// translates it into other words and back.
		moved, replaced bool
		// each gives every cell a translation of its own.
		each bool
	}{
		{name: "one source, which changed", source: func(int) string { return "N/A" },
			now: func(i int) (string, string) { return fmt.Sprintf("c%d", i+1), "n.a." }},
		{name: "a source each, which changed", source: strconv.Itoa,
			now: func(i int) (string, string) { return fmt.Sprintf("c%d", i+1), fmt.Sprintf("%d!", i) }},
		{name: "a source each, none changed", source: strconv.Itoa,
			now: func(i int) (string, string) { return fmt.Sprintf("c%d", i+1), strconv.Itoa(i) }},
		{name: "a translation each, whose source changed", source: strconv.Itoa, each: true,
			now: func(i int) (string, string) { return fmt.Sprintf("c%d", i+1), fmt.Sprintf("%d!", i) }},
		{name: "written by hand", source: func(int) string { return "N/A" },
			now: func(i int) (string, string) { return fmt.Sprintf("d%d", i), "n.a." }},
		{name: "written again under another name", source: strconv.Itoa, moved: true,
			now: func(i int) (string, string) { return fmt.Sprintf("c%d", i+2), fmt.Sprintf("%d!", i) }},
		{name: "replaced and written again", source: func(int) string { return "N/A" }, replaced: true,
			now: func(i int) (string, string) { return fmt.Sprintf("c%d", i+1), "n.a." }},
	}
	for c, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			work := func(n int) (allocs, asked float64) {
				doc := fmt.Sprintf("d-%d-%d", c, n)
				words := func(i int) string {
					if tt.each {
						return fmt.Sprintf("N/A %d", i)
					}
					return "N/A"
				}
				var rows []history.Row
				write := func(op, i int, name, before, after string) {
					src := gradeBlock(tt.source(i), "")
					id := fmt.Sprintf("op-%d-%d-%d", c, n, op)
					rows = append(rows, history.Row{Op: id, Address: "a" + id, Doc: doc, Block: name, Edition: "fr", Before: before, After: after,
						Basis: state.ReadSource(src, "").Basis, ContentHash: state.SourceHash(tt.source(i)), Actor: "tool", Origin: "apply"})
				}
				for i := range n {
					na := model.RunsRevision(model.Variant("fr"), []model.Run{{Text: &model.TextRun{Text: words(i)}}})
					write(1, i, fmt.Sprintf("c%d", i), model.AbsentRevision, na)
					if tt.moved {
						write(2, i, fmt.Sprintf("c%d", i+1), na, na)
					}
					if tt.replaced {
						write(2, i, fmt.Sprintf("c%d", i), na, "r:other")
						write(3, i, fmt.Sprintf("c%d", i), "r:other", na)
					}
				}
				require.NoError(t, hist.Put(t.Context(), rows))
				blocks := make([]*model.Block, n)
				for i := range blocks {
					name, source := tt.now(i)
					b := gradeBlock(source, "")
					b.ID, b.Name = name, name
					b.SetTargetText("fr", words(i))
					blocks[i] = b
				}
				var loop *loopWrites
				allocs = testing.AllocsPerRun(1, func() {
					loop = (&App{}).newLoopWrites(t.Context(), t.TempDir())
					loop.once.Do(func() { loop.hist = hist })
					loop.placed = map[string]bool{doc: true}
					d := reviewedIndex{loop: loop}.document(doc, blocks, "fr")
					for _, b := range blocks {
						d.write(b)
					}
				})
				held := textsIn(blocks, func(b *model.Block) state.Reading { return state.ReadTarget(b, "fr", "") })
				for rev, texts := range held.byRev {
					h := holdersOf(loop.touching(doc, "fr", rev), rev)
					require.NotEmpty(t, h.rows)
					unclaimed(h, texts)
					asked += float64(h.asked)
				}
				return allocs, asked
			}
			allocs, asked := work(500)
			manyAllocs, manyAsked := work(2000)
			t.Logf("500 cells: %.0f allocations, %.0f writes looked at; 2,000 cells: %.0f, %.0f", allocs, asked, manyAllocs, manyAsked)
			assert.Less(t, manyAllocs, 6*allocs, "allocations")
			assert.LessOrEqual(t, manyAsked, 6*asked, "writes looked at")
		})
	}
}

// A document nobody can place in the project keeps to the names its texts have.
func TestAWriteUnderAnotherNameNeedsTheProject(t *testing.T) {
	db, err := storage.OpenWith(filepath.Join(t.TempDir(), "context.db"), storage.ProjectOptions())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	hist, err := history.Open(db)
	require.NoError(t, err)
	b := gradeBlock("n.a.", "")
	b.ID, b.Name = "c1", "c1"
	b.SetTargetText("fr", "N/A")
	rev := state.ReadTarget(b, "fr", "").Revision
	require.NoError(t, hist.Put(t.Context(), []history.Row{{Op: "op-1", Address: "a1", Doc: "d", Block: "c0", Edition: "fr",
		Before: model.AbsentRevision, After: rev, Basis: "r:old", ContentHash: "h", Actor: "tool", Origin: "apply"}}))

	for _, placed := range []bool{true, false} {
		loop := (&App{}).newLoopWrites(t.Context(), t.TempDir())
		loop.once.Do(func() { loop.hist = hist })
		if placed {
			loop.placed = map[string]bool{"d": true}
		}
		_, found := reviewedIndex{loop: loop}.document("d", []*model.Block{b}, "fr").write(b)
		assert.Equal(t, placed, found)
	}
}
