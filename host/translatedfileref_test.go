//go:build !js

package host

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

// A translated file keeps the shape its source had when kapi wrote it. After
// the source gained a paragraph, one key names two blocks: one in the source,
// and another in the translated file. The review list prints that file beside
// the source's key, so a reference with the two together is refused with both
// blocks named, and never lands on the neighbor.
func TestAKeyThatNamesTwoBlocksThroughATranslatedFileIsRefused(t *testing.T) {
	harbor := []string{"Moor the boat.", "Unload the crates.", "Sign the list."}
	for _, f := range placeFormats {
		t.Run("different texts/"+f.ext, func(t *testing.T) { refusesTheKeyOfTwoBlocks(t, f, harbor, french(harbor)) })
		// The revision of one is the revision of the other, so if_match does not
		// tell them apart.
		t.Run("equal texts/"+f.ext, func(t *testing.T) {
			refusesTheKeyOfTwoBlocks(t, f, []string{"Open", "Open", "Sign the list."}, []string{"Ouvrir", "Ouvrir", "Signez la liste."})
		})
	}
}

func refusesTheKeyOfTwoBlocks(t *testing.T, f followFormat, texts, fr []string) {
	p := newTranslatedProject(t, f, texts, fr)
	p.writeSource(append([]string{"Wear a vest."}, texts...)...)
	svc := changeService(t, p.a, p.recipe)
	blocks := p.read()
	meant, next := blocks[1], blocks[2]
	require.Equal(t, texts[0], meant.Text)
	require.Equal(t, texts[1], next.Text)
	file := p.targetBytes()

	refused := func(e *change.Error, field string) {
		t.Helper()
		require.NotNil(t, e)
		assert.Equal(t, change.CodeAmbiguous, e.Code)
		assert.Equal(t, field, e.Field)
		assert.Contains(t, e.Message, "address the block in "+p.source()+", by its key there")
		require.Len(t, e.Candidates, 2)
		for i, b := range []change.BlockRead{meant, next} {
			assert.Equal(t, b.Ref.Block, e.Candidates[i].Key)
			assert.Equal(t, b.Text, e.Candidates[i].Text)
		}
	}
	through := change.Ref{Doc: p.target(), Block: meant.Ref.Block, Edition: model.Variant("fr")}
	text := "Amarrez bien le bateau."
	for _, op := range []change.Op{
		{Kind: change.KindDecide, Body: &change.Decide{Outcome: change.OutcomeEstablish}},
		{Kind: change.KindSetContent, Body: &change.SetContent{Text: &text}},
	} {
		op.At, op.IfMatch = through, meant.Editions["fr"].Rev
		res, err := svc.Apply(t.Context(), change.Set{Ops: []change.Op{op}}, change.Actor{Kind: change.ActorPerson})
		require.NoError(t, err)
		require.Equal(t, change.SetRefused, res.Status, "%+v", res)
		refused(res.Ops[0].Error, "at/block")
	}
	_, err := svc.Read(t.Context(), change.ReadRequest{Doc: p.target(), Blocks: []string{meant.Ref.Block}})
	var e *change.Error
	require.ErrorAs(t, err, &e)
	refused(e, "blocks/0")
	_, err = svc.History(t.Context(), change.HistoryRequest{Ref: change.Ref{Doc: p.target(), Block: meant.Ref.Block}})
	require.ErrorAs(t, err, &e)
	refused(e, "ref/block")

	assert.Equal(t, file, p.targetBytes())
	assert.Equal(t, fr, p.waiting(), "nothing was decided")

	// The reference a read reports, and the one of the review list.
	res, err := svc.Apply(t.Context(), change.Set{Ops: []change.Op{decisionOn(meant, change.OutcomeEstablish)}}, change.Actor{Kind: change.ActorPerson})
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res)
	assert.Equal(t, fr[1:], p.waiting())
}

// The source lost the first text, which the translated file still has.
func TestAKeyOfALostTextThroughATranslatedFileIsRefused(t *testing.T) {
	texts := []string{"Moor the boat.", "Unload the crates.", "Sign the list."}
	for _, f := range placeFormats {
		t.Run(f.ext, func(t *testing.T) {
			p := newTranslatedProject(t, f, texts, french(texts))
			p.writeSource(texts[1:]...)
			svc := changeService(t, p.a, p.recipe)
			for i, b := range p.read() {
				_, err := svc.Read(t.Context(), change.ReadRequest{Doc: p.target(), Blocks: []string{b.Ref.Block}})
				var e *change.Error
				require.ErrorAs(t, err, &e)
				assert.Equal(t, change.CodeAmbiguous, e.Code)
				// The first key is the lost text's in the file, and the others name
				// the text above.
				require.Len(t, e.Candidates, min(i, 1)+1)
				assert.Equal(t, b.Text, e.Candidates[0].Text)
			}
		})
	}
}

// A decision says which translation its sender read, and beside which
// original. A text that has another one of the two is not decided, whatever key
// the decision names.
func TestADecisionForAnotherTextIsRefused(t *testing.T) {
	parallelProjects(t)
	texts := []string{"Moor the boat.", "Unload the crates.", "Sign the list."}
	cases := map[string]struct {
		texts, french, now []string
	}{
		"the source gained a text": {texts, french(texts), append([]string{"Wear a vest."}, texts...)},
		"the source lost a text":   {texts, french(texts), texts[1:]},
		"one translation of two originals": {
			[]string{"Open the gate.", "Open the lid."}, []string{"Ouvrez.", "Ouvrez."},
			[]string{"Wear a vest.", "Open the gate.", "Open the lid."},
		},
	}
	for name, tt := range cases {
		for _, f := range placeFormats {
			t.Run(name+"/"+f.ext, func(t *testing.T) {
				t.Parallel()
				p := newTranslatedProject(t, f, tt.texts, tt.french)
				read := p.read()
				p.writeSource(tt.now...)
				waiting := p.waiting()
				for _, b := range read {
					op := decisionOn(b, change.OutcomeEstablish)
					res, err := changeService(t, p.a, p.recipe).Apply(t.Context(), change.Set{RequireBasis: true, Ops: []change.Op{op}}, change.Actor{Kind: change.ActorPerson})
					require.NoError(t, err)
					require.Equal(t, change.SetRefused, res.Status, "%s: %+v", b.Ref, res)
				}
				assert.Equal(t, waiting, p.waiting(), "nothing was decided")
			})
		}
	}
}

// An approval holds the original and the translation it was made for. One that
// landed on the text below counts for that text while it has these words, and
// never for the text of the row it was meant for.
func TestAnApprovalCountsForItsOwnWords(t *testing.T) {
	texts := []string{"Moor the boat.", "Unload the crates.", "Sign the list."}
	fr := french(texts)
	for _, f := range placeFormats {
		t.Run(f.ext, func(t *testing.T) {
			p := newTranslatedProject(t, f, texts, fr)
			p.writeSource("Wear a vest.", texts[0], texts[1], texts[2])
			below := blockReading(t, p.read(), texts[1])
			res, err := changeService(t, p.a, p.recipe).Apply(t.Context(), change.Set{RequireBasis: true, Ops: []change.Op{decisionOn(below, change.OutcomeEstablish)}}, change.Actor{Kind: change.ActorPerson})
			require.NoError(t, err)
			require.Equal(t, change.SetApplied, res.Status, "%+v", res)
			assert.Equal(t, []string{fr[0], fr[2]}, p.waiting())

			// The key of the approval has the text above it now.
			p.writeSource("Wear a vest.", "Close the gate.", texts[0], texts[1], texts[2])
			assert.Equal(t, []string{fr[0], fr[2]}, p.waiting())
			// The text has another translation.
			b := blockReading(t, p.read(), texts[1])
			p.translate(b.Ref.Block, "Videz les caisses.")
			assert.Equal(t, []string{fr[0], "Videz les caisses.", fr[2]}, p.waiting())
		})
	}
}

// decisionOn is a person's decision on the French translation as b reads it.
func decisionOn(b change.BlockRead, outcome change.Outcome) change.Op {
	op := change.Op{Kind: change.KindDecide, At: b.Ref, IfMatch: b.Editions["fr"].Rev, Basis: b.Rev, Body: &change.Decide{Outcome: outcome}}
	op.At.Edition = model.Variant("fr")
	return op
}

// A surface that shows the translated file has the file's own keys, and says so.
func TestAReadByTheKeysOfATranslatedFile(t *testing.T) {
	texts := []string{"Moor the boat.", "Unload the crates.", "Sign the list."}
	fr := french(texts)
	for _, f := range placeFormats {
		t.Run(f.ext, func(t *testing.T) {
			p := newTranslatedProject(t, f, texts, fr)
			var own []string
			for _, b := range p.read() {
				own = append(own, b.Ref.Block)
			}
			read := func(key string) (*change.Page, error) {
				return changeService(t, p.a, p.recipe).Read(t.Context(), change.ReadRequest{Doc: p.target(), Blocks: []string{key}, FileKeys: true})
			}

			p.writeSource("Wear a vest.", texts[0], texts[1], texts[2])
			blocks := p.read()
			for i, key := range own {
				page, err := read(key)
				require.NoError(t, err)
				require.Len(t, page.Blocks, 1)
				assert.Equal(t, fr[i], page.Blocks[0].Text)
				assert.Equal(t, blocks[i+1].Ref.Block, page.Blocks[0].Ref.Block, "the key an operation names")
			}

			// The source lost the text that the file still translates, and has
			// another text under its key.
			p.writeSource(texts[1], texts[2])
			_, err := read(own[0])
			var e *change.Error
			require.ErrorAs(t, err, &e)
			assert.Equal(t, change.CodeNotFound, e.Code)
			assert.Equal(t, "blocks/0", e.Field)
		})
	}
}

// Where the source and the translated file have the same shape, a key names one
// block in both, and a reference to either file is about that one.
func TestAReferenceToATranslatedFileNamesItsBlock(t *testing.T) {
	parallelProjects(t)
	texts := []string{"Moor the boat.", "Unload the crates.", "Sign the list."}
	fr := french(texts)
	for _, f := range placeFormats {
		t.Run(f.ext, func(t *testing.T) {
			t.Parallel()
			p := newTranslatedProject(t, f, texts, fr)
			b := blockReading(t, p.read(), texts[1])
			res, err := changeService(t, p.a, p.recipe).Apply(t.Context(), change.Set{Ops: []change.Op{{
				Kind: change.KindDecide, At: change.Ref{Doc: p.target(), Block: b.Ref.Block, Edition: model.Variant("fr")},
				IfMatch: b.Editions["fr"].Rev, Body: &change.Decide{Outcome: change.OutcomeEstablish},
			}}}, change.Actor{Kind: change.ActorPerson})
			require.NoError(t, err)
			require.Equal(t, change.SetApplied, res.Status, "%+v", res)
			assert.Equal(t, []string{fr[0], fr[2]}, p.waiting())
		})
	}
}
