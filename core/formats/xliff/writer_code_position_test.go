package xliff_test

import (
	"bytes"
	"slices"
	"strings"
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

// movedCodesFixture holds a unit for each thing a move of inline codes can
// meet: a pair and a placeholder, two pairs side by side, an element that
// forbids copies, a placeholder with native content, and a unit whose pair
// stands around its segments.
const movedCodesFixture = `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="menu.txt" source-language="en" target-language="fr" datatype="plaintext">
    <body>
      <trans-unit id="g">
        <source>We use the <g id="1" ctype="bold">finest</g> ingredients<x id="2"/></source>
        <target>Nous employons les <g id="1" ctype="bold">meilleurs</g> ingrédients<x id="2"/></target>
      </trans-unit>
      <trans-unit id="two">
        <source><g id="1">Soup</g> and <g id="2">bread</g></source>
        <target><g id="1">Soupe</g> et <g id="2">pain</g></target>
      </trans-unit>
      <trans-unit id="fixed">
        <source>Page <x id="5" clone="no"/> of <ph id="6">%d</ph></source>
        <target>Page <x id="5" clone="no"/> sur <ph id="6">%d</ph></target>
      </trans-unit>
      <trans-unit id="around">
        <source><g id="7">One. Two.</g></source>
        <seg-source><g id="7"><mrk mtype="seg" mid="0">One.</mrk> <mrk mtype="seg" mid="1">Two.</mrk></g></seg-source>
        <target><g id="7"><mrk mtype="seg" mid="0">Un.</mrk> <mrk mtype="seg" mid="1">Deux.</mrk></g></target>
      </trans-unit>
    </body>
  </file>
</xliff>`

// TestWriter_CodesAreWrittenWhereTheContentHasThem covers content whose
// inline codes are not where the unit was read with them: a code moved, a
// pair that takes more words in, a pair removed, a code written twice. The
// writer writes the content in its own order and takes each code's bytes
// from the file, so every attribute stays and the unit reads back as given.
func TestWriter_CodesAreWrittenWhereTheContentHasThem(t *testing.T) {
	// The runs of unit g are [text, begin, text, end, text, placeholder].
	edits := []struct {
		name           string
		edit           func(r []model.Run) []model.Run
		source, target string
	}{
		{
			name:   "the placeholder moved to the front",
			edit:   func(r []model.Run) []model.Run { return []model.Run{r[5], r[0], r[1], r[2], r[3], r[4]} },
			source: `<source><x id="2"/>We use the <g id="1" ctype="bold">finest</g> ingredients</source>`,
			target: `<target><x id="2"/>Nous employons les <g id="1" ctype="bold">meilleurs</g> ingrédients</target>`,
		},
		{
			name:   "the pair ended after the placeholder",
			edit:   func(r []model.Run) []model.Run { return []model.Run{r[0], r[1], r[2], r[4], r[5], r[3]} },
			source: `<source>We use the <g id="1" ctype="bold">finest ingredients<x id="2"/></g></source>`,
			target: `<target>Nous employons les <g id="1" ctype="bold">meilleurs ingrédients<x id="2"/></g></target>`,
		},
		{
			name:   "the pair removed",
			edit:   func(r []model.Run) []model.Run { return []model.Run{r[0], r[2], r[4], r[5]} },
			source: `<source>We use the finest ingredients<x id="2"/></source>`,
			target: `<target>Nous employons les meilleurs ingrédients<x id="2"/></target>`,
		},
		{
			name:   "the placeholder written twice",
			edit:   func(r []model.Run) []model.Run { return []model.Run{r[5], r[0], r[1], r[2], r[3], r[4], r[5]} },
			source: `<source><x id="2"/>We use the <g id="1" ctype="bold">finest</g> ingredients<x id="2"/></source>`,
			target: `<target><x id="2"/>Nous employons les <g id="1" ctype="bold">meilleurs</g> ingrédients<x id="2"/></target>`,
		},
	}
	for _, tc := range edits {
		t.Run(tc.name, func(t *testing.T) {
			var givenSource, givenTarget string
			got := writeEdited(t, movedCodesFixture, "fr", func(b *model.Block) {
				if b.ID != "g" {
					return
				}
				source, target := tc.edit(b.SourceRuns()), tc.edit(b.TargetRuns("fr"))
				givenSource, givenTarget = model.RunsEditText(source), model.RunsEditText(target)
				b.SetSourceRuns(source)
				b.SetTargetRuns("fr", target)
			})
			assert.Contains(t, got, tc.source)
			assert.Contains(t, got, tc.target)
			source, target := readEditions(t, got)
			assert.Equal(t, givenSource, source["g"], "the source reads back as it was given")
			assert.Equal(t, givenTarget, target["g"], "the translation reads back as it was given")
		})
	}
}

// TestWriter_CodesTheFileCannotHoldAreRefused covers what is left to refuse:
// content the file's elements cannot express, and a unit whose codes the
// reader did not give. The writer refuses the unit by name with the reason,
// and writes nothing.
func TestWriter_CodesTheFileCannotHoldAreRefused(t *testing.T) {
	edits := []struct {
		name, unit string
		edit       func(r []model.Run) []model.Run
		reason     string
		// sourceOnly says the case is about the source alone.
		sourceOnly bool
	}{
		{
			// [begin 1, text, end 1, text, begin 2, text, end 2]: pair 1
			// ends inside pair 2.
			name: "one pair ended inside the other", unit: "two",
			edit:   func(r []model.Run) []model.Run { return []model.Run{r[0], r[1], r[3], r[4], r[2], r[5], r[6]} },
			reason: "elements cannot overlap",
		},
		{
			name: "a pair ended before it began", unit: "two",
			edit:   func(r []model.Run) []model.Run { return []model.Run{r[2], r[1], r[0], r[3], r[4], r[5], r[6]} },
			reason: "elements cannot overlap",
		},
		{
			name: "a code the file does not hold", unit: "g",
			edit: func(r []model.Run) []model.Run {
				return append(slices.Clone(r), model.PhR(model.PlaceholderRun{ID: "9"}))
			},
			reason: "an inline code the file does not hold for it",
		},
		{
			// [text, x 5, text, ph 6]: x 5 says clone="no".
			name: "a code that forbids copies written twice", unit: "fixed",
			edit:   func(r []model.Run) []model.Run { return []model.Run{r[0], r[1], r[2], r[3], r[1]} },
			reason: "that code cannot be copied",
		},
		{
			name: "a placeholder with native content written twice", unit: "fixed",
			edit:   func(r []model.Run) []model.Run { return []model.Run{r[3], r[0], r[1], r[2], r[3]} },
			reason: "that code cannot be copied",
		},
		{
			// The reader gives this unit's source as its two segments. The
			// pair around them and the space between them are in the file
			// and in no run, so an edit of the words is not written without
			// them. The translation is read whole, and is written.
			name: "a source whose pair stands around its segments", unit: "around",
			edit: func(r []model.Run) []model.Run {
				return append([]model.Run{model.TextR("So. ")}, r...)
			},
			reason:     "the file holds more for it than the content it was read as",
			sourceOnly: true,
		},
	}
	for _, tc := range edits {
		for _, side := range []string{"source", "target"} {
			if tc.sourceOnly && side == "target" {
				continue
			}
			t.Run(tc.name+"/"+side, func(t *testing.T) {
				var locale model.LocaleID
				out, err := tryWriteEdited(t, movedCodesFixture, "fr", func(b *model.Block) {
					if b.ID != tc.unit {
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
				assert.Equal(t, format.BlockRefusal{BlockID: tc.unit, Locale: locale, Reason: refusal.Reason}, refusal)
				assert.Contains(t, err.Error(), "xliff writer: block "+tc.unit)
				assert.Contains(t, err.Error(), tc.reason)
				assert.Empty(t, out, "nothing is written")
			})
		}
	}
}

// TestWriter_AUnitReadShortIsKeptUneditedAndRefusedEdited covers a unit the
// reader gives less of than the file holds: here a translation with a
// comment marker nested in its segment, of which the reader gives the marked
// word alone. Written from its runs, the translation would lose the rest.
// Unedited, it is written as the bytes it was read from. Edited, the unit is
// refused by name.
func TestWriter_AUnitReadShortIsKeptUneditedAndRefusedEdited(t *testing.T) {
	const commented = `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="note.txt" source-language="en" target-language="fr" datatype="plaintext">
    <body>
      <trans-unit id="note">
        <source>This is one sentence.</source>
        <seg-source><mrk mtype="seg" mid="1">This is one sentence.</mrk></seg-source>
        <target><mrk mtype="seg" mid="1"><mrk mtype="x-comment" mid="c1">Ceci</mrk> est une phrase.</mrk></target>
      </trans-unit>
    </body>
  </file>
</xliff>`
	_, back := readEditions(t, commented)
	require.Equal(t, `<x id="c1"/>Ceci<x id="/c1"/>`, back["note"],
		"the reader gives the translation short; once it gives it whole, an edit can be written and this test changes")

	assert.Equal(t, commented, writeEdited(t, commented, "fr", func(*model.Block) {}),
		"a document nobody edited keeps the whole translation")

	out, err := tryWriteEdited(t, commented, "fr", func(b *model.Block) {
		b.SetTargetRuns("fr", append(b.TargetRuns("fr"), model.TextR(" !")))
	})
	require.Error(t, err)
	refusal, ok := format.AsBlockRefusal(err)
	require.True(t, ok, "the error names the unit: %v", err)
	assert.Equal(t, "note", refusal.BlockID)
	assert.Equal(t, model.LocaleID("fr"), refusal.Locale)
	assert.Contains(t, err.Error(), "the file holds more for it than the content it was read as")
	assert.Empty(t, out, "nothing is written")
}

// TestWriter_AMoveThatKeepsTheCodesInOrderIsWritten covers text that changes
// sides of a code. The codes stay in the file's order, so the writer places
// the text by them: the pair is written around the words the content has it
// around.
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

// An edit of the words of a unit whose codes take a shape the other tests do
// not hold is either written so that it reads back as given, or refused by
// name. It is never written short: a repeated code id, a code on one side
// only, and a marker that is not a segment.
func TestWriter_AnEditOfAnyCodeShapeReadsBackOrIsRefused(t *testing.T) {
	const shapes = `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="shapes.txt" source-language="en" target-language="fr" datatype="plaintext">
    <body>
      <trans-unit id="repeated">
        <source>Step <x id="1"/> then <x id="1"/> again</source>
        <target>Étape <x id="1"/> puis <x id="1"/> encore</target>
      </trans-unit>
      <trans-unit id="source-only">
        <source>Hello <ph id="2">%s</ph>, welcome</source>
        <target>Bonjour, bienvenue</target>
      </trans-unit>
      <trans-unit id="target-only">
        <source>Welcome back</source>
        <target>Bon retour <ph id="3">%s</ph></target>
      </trans-unit>
      <trans-unit id="marker">
        <source>Press <mrk mtype="protected">Ctrl</mrk> to copy</source>
        <target>Appuyez sur <mrk mtype="protected">Ctrl</mrk> pour copier</target>
      </trans-unit>
    </body>
  </file>
</xliff>`

	// upper edits every text run's words and keeps every code where it is.
	upper := func(r []model.Run) []model.Run {
		out := slices.Clone(r)
		for i, run := range out {
			if run.Text != nil {
				out[i] = model.TextR(strings.ToUpper(run.Text.Text))
			}
		}
		return out
	}

	// kept is an element of each unit's edited side the output still holds.
	kept := map[string]map[string]string{
		"repeated":    {"source": `<x id="1"/> THEN <x id="1"/>`, "target": `<x id="1"/> PUIS <x id="1"/>`},
		"source-only": {"source": `<ph id="2">%s</ph>`, "target": `<target>BONJOUR, BIENVENUE</target>`},
		"target-only": {"source": `<source>WELCOME BACK</source>`, "target": `<ph id="3">%s</ph>`},
		"marker":      {"source": `<mrk mtype="protected">CTRL</mrk>`, "target": `<mrk mtype="protected">CTRL</mrk>`},
	}

	for _, unit := range []string{"repeated", "source-only", "target-only", "marker"} {
		for _, side := range []string{"source", "target"} {
			t.Run(unit+"/"+side, func(t *testing.T) {
				var given string
				out, err := tryWriteEdited(t, shapes, "fr", func(b *model.Block) {
					if b.ID != unit {
						return
					}
					if side == "source" {
						runs := upper(b.SourceRuns())
						given = model.RunsEditText(runs)
						b.SetSourceRuns(runs)
						return
					}
					runs := upper(b.TargetRuns("fr"))
					given = model.RunsEditText(runs)
					b.SetTargetRuns("fr", runs)
				})
				if err != nil {
					refusal, ok := format.AsBlockRefusal(err)
					require.True(t, ok, "a refusal names the unit: %v", err)
					assert.Equal(t, unit, refusal.BlockID)
					assert.Empty(t, out, "nothing is written")
					t.Logf("refused: %v", err)
					return
				}
				assert.Contains(t, out, kept[unit][side])
				source, target := readEditions(t, out)
				read := source[unit]
				if side == "target" {
					read = target[unit]
				}
				assert.Equal(t, given, read, "the edit reads back as given")
			})
		}
	}
}
