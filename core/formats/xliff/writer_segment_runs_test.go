package xliff_test

import (
	"fmt"
	"math/rand/v2"
	"strconv"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// threeSegments is a unit whose source and target are each written as three
// <mrk mtype="seg"> segments with a space between each two, read as three
// segment spans and two ignorable spans.
const threeSegments = `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="three.txt" source-language="en" target-language="fr" datatype="plaintext">
    <body>
      <trans-unit id="1">
        <source>One. Two <ph id="1">{x}</ph>. Three.</source>
        <seg-source><mrk mtype="seg" mid="1">One.</mrk> <mrk mtype="seg" mid="2">Two <ph id="1">{x}</ph>.</mrk> <mrk mtype="seg" mid="3">Three.</mrk></seg-source>
        <target><mrk mtype="seg" mid="1">Un.</mrk> <mrk mtype="seg" mid="2">Deux <ph id="1">{x}</ph>.</mrk> <mrk mtype="seg" mid="3">Trois.</mrk></target>
      </trans-unit>
    </body>
  </file>
</xliff>`

// readTargetSegments reads input and returns the French target of unit "1"
// as edit text, whole and by segment mid.
func readTargetSegments(t *testing.T, input string) (string, map[string]string) {
	t.Helper()
	var unit *model.Block
	for _, b := range readXLIFFBlocks(t, input) {
		if b.ID == "1" {
			unit = b
		}
	}
	require.NotNil(t, unit, "unit 1 is read")
	runs := unit.TargetRuns("fr")
	segs := map[string]string{}
	if ov := unit.TargetSegmentation("fr"); ov != nil {
		for _, s := range ov.Spans {
			if !s.Ignorable() {
				segs[s.ID] = model.RunsEditText(s.Range.ExtractRuns(runs))
			}
		}
	}
	return model.RunsEditText(runs), segs
}

// targetCode returns the <ph> of threeSegments's target as the reader gives
// it.
func targetCode(t *testing.T) model.Run {
	t.Helper()
	for _, b := range readXLIFFBlocks(t, threeSegments) {
		for _, r := range b.TargetRuns("fr") {
			if r.Ph != nil {
				return r
			}
		}
	}
	require.FailNow(t, "the target holds a <ph>")
	return model.Run{}
}

// spansAt divides runs into segments mid 1, 2, 3, ... at the given rune
// offsets of their flattened text.
func spansAt(runs []model.Run, cuts ...int) []model.Span {
	total := len([]rune(model.RunsText(runs)))
	bounds := append(append([]int{0}, cuts...), total)
	spans := make([]model.Span, len(bounds)-1)
	for i := range spans {
		spans[i] = model.Span{ID: strconv.Itoa(i + 1), Range: model.RangeAnchor(runs, bounds[i], bounds[i+1])}
	}
	return spans
}

// gapSpans divides runs at the given rune offsets as threeSegments is
// divided: segment, the space between, segment, and so on. Every second span
// is ignorable; the others are segments mid 1, 2, 3, ...
func gapSpans(runs []model.Run, cuts ...int) []model.Span {
	spans := spansAt(runs, cuts...)
	mid := 0
	for i := range spans {
		if i%2 == 1 {
			spans[i].ID = ""
			spans[i].Props = map[string]string{model.SpanPropIgnorable: "true"}
			continue
		}
		mid++
		spans[i].ID = strconv.Itoa(mid)
	}
	return spans
}

// requireRefused asserts that the writer refused unit "1" by name and wrote
// nothing.
func requireRefused(t *testing.T, out string, err error) {
	t.Helper()
	require.Error(t, err)
	refusal, ok := format.AsBlockRefusal(err)
	require.True(t, ok, "the error names the unit: %v", err)
	assert.Equal(t, "1", refusal.BlockID)
	assert.Equal(t, model.LocaleID("fr"), refusal.Locale)
	assert.Empty(t, out, "nothing is written")
}

// TestWriter_AnEditThatLeavesTheSegmentsBehindIsRefused covers edits that
// change the target's runs and leave the spans where the reader put them.
// The runs do not say where each segment begins, and written by the old
// spans the unit would lose the words outside them: an added run after the
// last span, the last segment of a unit that lost a run. The writer refuses
// the unit by name.
func TestWriter_AnEditThatLeavesTheSegmentsBehindIsRefused(t *testing.T) {
	ph := targetCode(t)
	edits := map[string][]model.Run{
		"a run added":       {model.TextR("Un."), model.TextR("Deux "), ph, model.TextR("."), model.TextR("Trois."), model.TextR("Quatre.")},
		"a run removed":     {model.TextR("Un."), model.TextR("Deux "), ph, model.TextR(". Trois!")},
		"a text run split":  {model.TextR("U"), model.TextR("n!"), model.TextR("Deux "), ph, model.TextR("."), model.TextR("Trois.")},
		"two runs merged":   {model.TextR("Un.Deux "), ph, model.TextR("."), model.TextR("Trois!")},
		"the code removed":  {model.TextR("Un."), model.TextR("Deux ."), model.TextR("Trois.")},
		"every run as text": {model.TextR("Un. Deux. Trois.")},
	}
	for name, runs := range edits {
		t.Run(name, func(t *testing.T) {
			out, err := tryWriteEdited(t, threeSegments, "fr", func(b *model.Block) {
				require.NotNil(t, b.TargetSegmentation("fr"))
				b.SetTargetRuns("fr", runs)
			})
			requireRefused(t, out, err)
			assert.Contains(t, err.Error(), "its segments no longer divide its content")
		})
	}
}

// TestWriter_AnEditThatCarriesItsSegmentsIsWritten is the same set of edits
// with spans that divide the new runs as the file is divided: three segments
// and the space between each two. The writer places each segment's runs in
// the <mrk> of its mid, whatever the run count, and the file reads back as
// given.
func TestWriter_AnEditThatCarriesItsSegmentsIsWritten(t *testing.T) {
	ph := targetCode(t)
	code := model.RunsEditText([]model.Run{ph})
	edits := []struct {
		name string
		runs []model.Run
		cuts []int
		want map[string]string
	}{
		{
			name: "a run added to the last segment",
			runs: []model.Run{model.TextR("Un."), model.TextR(" "), model.TextR("Deux "), ph, model.TextR("."), model.TextR(" "), model.TextR("Trois."), model.TextR(" Quatre.")},
			cuts: []int{3, 4, 10, 11},
			want: map[string]string{"1": "Un.", "2": "Deux " + code + ".", "3": "Trois. Quatre."},
		},
		{
			name: "runs merged across a boundary",
			runs: []model.Run{model.TextR("Un! Deux "), ph, model.TextR(". Trois!")},
			cuts: []int{3, 4, 10, 11},
			want: map[string]string{"1": "Un!", "2": "Deux " + code + ".", "3": "Trois!"},
		},
		{
			name: "a text run split",
			runs: []model.Run{model.TextR("U"), model.TextR("n!"), model.TextR(" "), model.TextR("Deux "), ph, model.TextR("."), model.TextR(" "), model.TextR("Trois.")},
			cuts: []int{3, 4, 10, 11},
			want: map[string]string{"1": "Un!", "2": "Deux " + code + ".", "3": "Trois."},
		},
		{
			name: "a boundary moved",
			runs: []model.Run{model.TextR("Un. Deux "), ph, model.TextR(". Trois.")},
			cuts: []int{8, 9, 10, 11},
			want: map[string]string{"1": "Un. Deux", "2": code + ".", "3": "Trois."},
		},
	}
	for _, tc := range edits {
		t.Run(tc.name, func(t *testing.T) {
			got := writeEdited(t, threeSegments, "fr", func(b *model.Block) {
				b.SetTargetRuns("fr", tc.runs)
				b.SetTargetSegmentation("fr", gapSpans(tc.runs, tc.cuts...))
			})
			whole, segs := readTargetSegments(t, got)
			assert.Equal(t, model.RunsEditText(tc.runs), whole)
			assert.Equal(t, tc.want, segs)
		})
	}
}

// TestWriter_SegmentsThatLeaveOutTheSpaceBetweenAreRefused covers spans that
// divide the runs into the file's three segments with nothing between them.
// Written, the file would read back with the spaces it holds between its
// segments, which the edit does not hold. The writer refuses the unit by name.
func TestWriter_SegmentsThatLeaveOutTheSpaceBetweenAreRefused(t *testing.T) {
	ph := targetCode(t)
	runs := []model.Run{model.TextR("Un."), model.TextR("Deux "), ph, model.TextR("."), model.TextR("Trois.")}
	out, err := tryWriteEdited(t, threeSegments, "fr", func(b *model.Block) {
		b.SetTargetRuns("fr", runs)
		b.SetTargetSegmentation("fr", spansAt(runs, 3, 9))
	})
	requireRefused(t, out, err)
	assert.Contains(t, err.Error(), "not divided into the segments the file holds for it")
}

// TestWriter_AnySegmentedTargetEditReadsBackOrIsRefused edits the target of a
// unit of three segments at random: runs split, merged, added, removed and
// reworded, with the spans left behind, rebuilt over the new runs, or rebuilt
// with a segment too many or too few. For every edit the file reads back as
// given, segment by segment where the edit gave segments, or the writer
// refuses the unit by name and writes nothing.
func TestWriter_AnySegmentedTargetEditReadsBackOrIsRefused(t *testing.T) {
	words := []string{"Un.", "Deux", " ", "Trois!", "quatre", "é", "&", "<b>"}
	rng := rand.New(rand.NewPCG(3951, 1))
	written, refused := 0, 0
	for i := range 400 {
		var (
			runs  []model.Run
			spans []model.Span
			stale bool
		)
		out, err := tryWriteEdited(t, threeSegments, "fr", func(b *model.Block) {
			switch rng.IntN(4) {
			case 0:
				stale = true // the spans the reader put
				runs = editRuns(rng, b.TargetRuns("fr"), words)
			case 1, 2:
				// Each segment edited on its own, and now and then the
				// space between two.
				runs, spans = editSegments(rng, b, words)
			default:
				// Divided otherwise: 2 or 4 segments, or 3 with nothing
				// between them.
				runs = editRuns(rng, b.TargetRuns("fr"), words)
				spans = randomSpans(rng, runs, 2+rng.IntN(3))
			}
			b.SetTargetRuns("fr", runs)
			if !stale {
				b.SetTargetSegmentation("fr", spans)
			}
		})
		desc := fmt.Sprintf("edit %d: runs %q, spans %v, stale %v", i, model.RunsEditText(runs), spans, stale)
		if err != nil {
			refusal, ok := format.AsBlockRefusal(err)
			require.True(t, ok, "%s: the error names the unit: %v", desc, err)
			require.Equal(t, "1", refusal.BlockID, desc)
			require.Empty(t, out, "%s: nothing is written", desc)
			refused++
			continue
		}
		written++
		whole, segs := readTargetSegments(t, out)
		require.Equal(t, model.RunsEditText(runs), whole, "%s: the target reads back as given\n%s", desc, out)
		if !stale {
			want := map[string]string{}
			for _, s := range spans {
				if !s.Ignorable() {
					want[s.ID] = model.RunsEditText(s.Range.ExtractRuns(runs))
				}
			}
			require.Equal(t, want, segs, "%s: each segment reads back as given\n%s", desc, out)
		}
	}
	t.Logf("%d written, %d refused", written, refused)
	assert.Positive(t, written, "some edits are written")
	assert.Positive(t, refused, "some edits are refused")
}

// editSegments edits each span of the translation as the reader gave it:
// every segment, and the space between two segments one time in five. It
// returns the new runs and spans that divide them as the edit left them.
func editSegments(rng *rand.Rand, b *model.Block, words []string) ([]model.Run, []model.Span) {
	read := b.TargetRuns("fr")
	var runs []model.Run
	var spans []model.Span
	for _, s := range b.TargetSegmentation("fr").Spans {
		part := s.Range.ExtractRuns(read)
		if !s.Ignorable() || rng.IntN(5) == 0 {
			part = editRuns(rng, part, words)
		}
		start := len(runs)
		runs = append(runs, part...)
		spans = append(spans, model.Span{ID: s.ID, Props: s.Props, Range: model.SpanAnchor(model.RunPos{Run: start}, model.RunPos{Run: len(runs)})})
	}
	return runs, spans
}

// editRuns applies one to three random edits to a copy of runs.
func editRuns(rng *rand.Rand, runs []model.Run, words []string) []model.Run {
	out := append([]model.Run(nil), runs...)
	for range 1 + rng.IntN(3) {
		i := rng.IntN(len(out) + 1)
		switch rng.IntN(5) {
		case 0: // add a run
			out = append(out[:i], append([]model.Run{model.TextR(words[rng.IntN(len(words))])}, out[i:]...)...)
		case 1: // remove a run
			if len(out) > 1 && i < len(out) {
				out = append(out[:i], out[i+1:]...)
			}
		case 2: // split a text run
			if i < len(out) && out[i].Text != nil {
				rs := []rune(out[i].Text.Text)
				if len(rs) > 1 {
					k := 1 + rng.IntN(len(rs)-1)
					out = append(out[:i], append([]model.Run{model.TextR(string(rs[:k])), model.TextR(string(rs[k:]))}, out[i+1:]...)...)
				}
			}
		case 3: // merge two text runs
			if i+1 < len(out) && out[i].Text != nil && out[i+1].Text != nil {
				merged := model.TextR(out[i].Text.Text + out[i+1].Text.Text)
				out = append(out[:i], append([]model.Run{merged}, out[i+2:]...)...)
			}
		default: // reword a text run
			if i < len(out) && out[i].Text != nil {
				out[i] = model.TextR(out[i].Text.Text + words[rng.IntN(len(words))])
			}
		}
	}
	return out
}

// randomSpans divides runs into n segments at random rune offsets.
func randomSpans(rng *rand.Rand, runs []model.Run, n int) []model.Span {
	total := len([]rune(model.RunsText(runs)))
	cuts := make([]int, n-1)
	for i := range cuts {
		cuts[i] = rng.IntN(total + 1)
	}
	for i := 1; i < len(cuts); i++ {
		for j := i; j > 0 && cuts[j] < cuts[j-1]; j-- {
			cuts[j], cuts[j-1] = cuts[j-1], cuts[j]
		}
	}
	return spansAt(runs, cuts...)
}

// TestWriter_ANewTargetTakesTheMidsOfItsSourceSegments covers a translation
// added to a unit that has a <seg-source> and no <target>. Each <mrk> of the
// new target pairs with the source segment at its place, so it carries that
// segment's mid.
func TestWriter_ANewTargetTakesTheMidsOfItsSourceSegments(t *testing.T) {
	const one = `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="one.txt" source-language="en" target-language="fr" datatype="plaintext">
    <body>
      <trans-unit id="1">
        <source>First.</source>
        <seg-source><mrk mtype="seg" mid="7">First.</mrk></seg-source>
      </trans-unit>
    </body>
  </file>
</xliff>`
	got := writeEdited(t, one, "fr", func(b *model.Block) {
		b.SetTargetText("fr", "Premier.")
	})
	assert.Contains(t, got, `<target xml:lang="fr"><mrk mid="7" mtype="seg">Premier.</mrk></target>`)
	_, segs := readTargetSegments(t, got)
	assert.Equal(t, map[string]string{"7": "Premier."}, segs)
}
