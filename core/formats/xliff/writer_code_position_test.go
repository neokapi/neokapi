package xliff_test

import (
	"bytes"
	"slices"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/xliff"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An inline element marks the text it stands beside or contains (XLIFF 1.2,
// section 2.4, Inline Elements). The writer takes each code's bytes from the
// body it read and the text from the block's runs, so the text between two
// codes of the runs must be written between the same two codes of the body,
// however many text runs hold it.

const codePositionFixture = `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="menu.txt" source-language="en" target-language="fr" datatype="plaintext">
    <body>
      <trans-unit id="g">
        <source>We use the <g id="1" ctype="bold">finest</g> ingredients<x id="2"/></source>
        <target>Nous employons les <g id="1" ctype="bold">meilleurs</g> ingrédients<x id="2"/></target>
      </trans-unit>
      <trans-unit id="paired">
        <source>Spices we <bpt id="3">&lt;b></bpt>use<ept id="3">&lt;/b></ept> <ph id="4">%s</ph></source>
        <target>Épices que nous <bpt id="3">&lt;b></bpt>employons<ept id="3">&lt;/b></ept> <ph id="4">%s</ph></target>
      </trans-unit>
      <trans-unit id="leading">
        <source><x id="5"/>Read the <g id="6">guide</g></source>
        <target><x id="5"/>Lisez le <g id="6">guide</g></target>
      </trans-unit>
    </body>
  </file>
</xliff>`

// writeEdited reads input with the target locale attached, hands every block
// to edit and writes the document through the reader's skeleton.
func writeEdited(t *testing.T, input string, locale model.LocaleID, edit func(*model.Block)) string {
	t.Helper()
	out, err := tryWriteEdited(t, input, locale, edit)
	require.NoError(t, err)
	return out
}

// tryWriteEdited is writeEdited for a document the writer may refuse: it
// returns what the writer wrote and the error of its Write.
func tryWriteEdited(t *testing.T, input string, locale model.LocaleID, edit func(*model.Block)) (string, error) {
	t.Helper()
	ctx := t.Context()

	reader := xliff.NewReader()
	writer := xliff.NewWriter()
	store, err := format.NewSkeletonStore()
	require.NoError(t, err)
	defer store.Close()
	reader.SetSkeletonStore(store)
	writer.SetSkeletonStore(store)

	doc := testutil.RawDocFromString(input, model.LocaleEnglish)
	doc.TargetLocale = locale
	require.NoError(t, reader.Open(ctx, doc))
	parts := testutil.CollectParts(t, reader.Read(ctx))
	require.NoError(t, reader.Close())
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok {
			edit(b)
		}
	}

	var buf bytes.Buffer
	require.NoError(t, writer.SetOutputWriter(&buf))
	writer.SetLocale(locale)
	werr := writer.Write(ctx, testutil.PartsToChannel(parts))
	require.NoError(t, writer.Close())
	return buf.String(), werr
}

// readEditions reads input and returns each block's source and French target
// as edit text, by trans-unit id.
func readEditions(t *testing.T, input string) (source, target map[string]string) {
	t.Helper()
	ctx := t.Context()
	reader := xliff.NewReader()
	doc := testutil.RawDocFromString(input, model.LocaleEnglish)
	doc.TargetLocale = "fr"
	require.NoError(t, reader.Open(ctx, doc))
	source, target = map[string]string{}, map[string]string{}
	for _, p := range testutil.CollectParts(t, reader.Read(ctx)) {
		if b, ok := p.Resource.(*model.Block); ok {
			source[b.ID] = model.RunsEditText(b.SourceRuns())
			target[b.ID] = model.RunsEditText(b.TargetRuns("fr"))
		}
	}
	require.NoError(t, reader.Close())
	return source, target
}

func TestWriter_TextRunsAtAnEndKeepTheCodesInPlace(t *testing.T) {
	space := model.TextR(" ")
	edits := []struct {
		name string
		edit func(runs []model.Run) []model.Run
		// source and target are the bodies the writer must write, by
		// trans-unit id.
		source, target map[string]string
	}{
		{
			name: "a text run before the first",
			edit: func(runs []model.Run) []model.Run { return append([]model.Run{space}, runs...) },
			source: map[string]string{
				"g":       `<source> We use the <g id="1" ctype="bold">finest</g> ingredients<x id="2"/></source>`,
				"paired":  `<source> Spices we <bpt id="3">&lt;b></bpt>use<ept id="3">&lt;/b></ept> <ph id="4">%s</ph></source>`,
				"leading": `<source> <x id="5"/>Read the <g id="6">guide</g></source>`,
			},
			target: map[string]string{
				"g":       `<target> Nous employons les <g id="1" ctype="bold">meilleurs</g> ingrédients<x id="2"/></target>`,
				"paired":  `<target> Épices que nous <bpt id="3">&lt;b></bpt>employons<ept id="3">&lt;/b></ept> <ph id="4">%s</ph></target>`,
				"leading": `<target> <x id="5"/>Lisez le <g id="6">guide</g></target>`,
			},
		},
		{
			name: "a text run after the last",
			edit: func(runs []model.Run) []model.Run { return append(slices.Clone(runs), space) },
			source: map[string]string{
				"g":       `<source>We use the <g id="1" ctype="bold">finest</g> ingredients<x id="2"/> </source>`,
				"paired":  `<source>Spices we <bpt id="3">&lt;b></bpt>use<ept id="3">&lt;/b></ept> <ph id="4">%s</ph> </source>`,
				"leading": `<source><x id="5"/>Read the <g id="6">guide</g> </source>`,
			},
			target: map[string]string{
				"g":       `<target>Nous employons les <g id="1" ctype="bold">meilleurs</g> ingrédients<x id="2"/> </target>`,
				"paired":  `<target>Épices que nous <bpt id="3">&lt;b></bpt>employons<ept id="3">&lt;/b></ept> <ph id="4">%s</ph> </target>`,
				"leading": `<target><x id="5"/>Lisez le <g id="6">guide</g> </target>`,
			},
		},
		{
			name: "the first text run split in two",
			edit: func(runs []model.Run) []model.Run {
				at := slices.IndexFunc(runs, func(r model.Run) bool { return r.Text != nil })
				text := []rune(runs[at].Text.Text)
				return slices.Concat(runs[:at:at],
					[]model.Run{model.TextR(string(text[:2])), model.TextR(string(text[2:]))}, runs[at+1:])
			},
			source: map[string]string{
				"g":       `<source>We use the <g id="1" ctype="bold">finest</g> ingredients<x id="2"/></source>`,
				"paired":  `<source>Spices we <bpt id="3">&lt;b></bpt>use<ept id="3">&lt;/b></ept> <ph id="4">%s</ph></source>`,
				"leading": `<source><x id="5"/>Read the <g id="6">guide</g></source>`,
			},
			target: map[string]string{
				"g":       `<target>Nous employons les <g id="1" ctype="bold">meilleurs</g> ingrédients<x id="2"/></target>`,
				"paired":  `<target>Épices que nous <bpt id="3">&lt;b></bpt>employons<ept id="3">&lt;/b></ept> <ph id="4">%s</ph></target>`,
				"leading": `<target><x id="5"/>Lisez le <g id="6">guide</g></target>`,
			},
		},
		{
			name: "the first text run removed",
			edit: func(runs []model.Run) []model.Run {
				at := slices.IndexFunc(runs, func(r model.Run) bool { return r.Text != nil })
				return slices.Concat(runs[:at:at], runs[at+1:])
			},
			source: map[string]string{
				"g":       `<source><g id="1" ctype="bold">finest</g> ingredients<x id="2"/></source>`,
				"paired":  `<source><bpt id="3">&lt;b></bpt>use<ept id="3">&lt;/b></ept> <ph id="4">%s</ph></source>`,
				"leading": `<source><x id="5"/><g id="6">guide</g></source>`,
			},
			target: map[string]string{
				"g":       `<target><g id="1" ctype="bold">meilleurs</g> ingrédients<x id="2"/></target>`,
				"paired":  `<target><bpt id="3">&lt;b></bpt>employons<ept id="3">&lt;/b></ept> <ph id="4">%s</ph></target>`,
				"leading": `<target><x id="5"/><g id="6">guide</g></target>`,
			},
		},
	}
	for _, tc := range edits {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("source", func(t *testing.T) {
				given := map[string]string{}
				got := writeEdited(t, codePositionFixture, "fr", func(b *model.Block) {
					runs := tc.edit(b.SourceRuns())
					given[b.ID] = model.RunsEditText(runs)
					b.SetSourceRuns(runs)
				})
				for id, body := range tc.source {
					assert.Contains(t, got, body, "trans-unit %s", id)
				}
				back, _ := readEditions(t, got)
				assert.Equal(t, given, back, "the source reads back as it was given")
			})
			t.Run("target", func(t *testing.T) {
				given := map[string]string{}
				got := writeEdited(t, codePositionFixture, "fr", func(b *model.Block) {
					runs := tc.edit(b.TargetRuns("fr"))
					given[b.ID] = model.RunsEditText(runs)
					b.SetTargetRuns("fr", runs)
				})
				for id, body := range tc.target {
					assert.Contains(t, got, body, "trans-unit %s", id)
				}
				_, back := readEditions(t, got)
				assert.Equal(t, given, back, "the target reads back as it was given")
			})
		})
	}
}

// TestWriter_CodesThatDifferAreRefused covers content whose inline codes are
// not the ones the unit was read with, in the same order: a code moved, a
// code removed. The writer takes each code's place from the body it read, so
// it has no place for such content. It refuses the unit by name and writes
// nothing, where it once dealt the text out to the body's text nodes in order
// and left markup around other words.
func TestWriter_CodesThatDifferAreRefused(t *testing.T) {
	edits := []struct {
		name string
		edit func(runs []model.Run) []model.Run
	}{
		{
			// [text, open, text, close, text, placeholder]: the placeholder
			// goes to the front.
			name: "the placeholder moved to the front",
			edit: func(r []model.Run) []model.Run { return []model.Run{r[5], r[0], r[1], r[2], r[3], r[4]} },
		},
		{
			// The pair ends before the placeholder in the file, and after
			// it here.
			name: "the pair closed after the placeholder",
			edit: func(r []model.Run) []model.Run { return []model.Run{r[0], r[1], r[2], r[4], r[5], r[3]} },
		},
		{
			name: "the pair removed",
			edit: func(r []model.Run) []model.Run { return []model.Run{r[0], r[2], r[4], r[5]} },
		},
	}
	for _, tc := range edits {
		for _, side := range []string{"source", "target"} {
			t.Run(tc.name+"/"+side, func(t *testing.T) {
				var locale model.LocaleID
				out, err := tryWriteEdited(t, codePositionFixture, "fr", func(b *model.Block) {
					if b.ID != "g" {
						return
					}
					if side == "source" {
						b.SetSourceRuns(tc.edit(b.SourceRuns()))
						return
					}
					locale = "fr"
					b.SetTargetRuns("fr", tc.edit(b.TargetRuns("fr")))
				})
				require.Error(t, err)
				refusal, ok := format.AsBlockRefusal(err)
				require.True(t, ok, "the error names the unit: %v", err)
				assert.Equal(t, format.BlockRefusal{BlockID: "g", Locale: locale, Reason: refusal.Reason}, refusal)
				assert.Contains(t, err.Error(), "xliff writer: block g")
				assert.Contains(t, err.Error(), "its inline codes are not the ones the file holds for it")
				assert.Empty(t, out, "nothing is written")
			})
		}
	}
}

// TestWriter_AMoveThatKeepsTheCodesInOrderIsWritten pins the limit of that
// refusal: text that changes sides of a code leaves the codes in the file's
// order, so the writer places it. The pair is written around the words the
// content has it around.
func TestWriter_AMoveThatKeepsTheCodesInOrderIsWritten(t *testing.T) {
	// The words before the pair go inside it, and the words inside it go
	// after it: the first two runs change places, and the next two.
	move := func(r []model.Run) []model.Run { return []model.Run{r[1], r[0], r[3], r[2], r[4], r[5]} }
	got := writeEdited(t, codePositionFixture, "fr", func(b *model.Block) {
		if b.ID == "g" {
			b.SetSourceRuns(move(b.SourceRuns()))
			b.SetTargetRuns("fr", move(b.TargetRuns("fr")))
		}
	})
	assert.Contains(t, got, `<source><g id="1" ctype="bold">We use the </g>finest ingredients<x id="2"/></source>`)
	assert.Contains(t, got, `<target><g id="1" ctype="bold">Nous employons les </g>meilleurs ingrédients<x id="2"/></target>`)
}
