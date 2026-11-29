package xliff_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

// segSourceUnit is the unit of issue #3900: a source in two segments with a
// space between them, in <source> and in <seg-source>, and a translation in
// the same two segments.
const segSourceUnit = `      <trans-unit id="1">
        <source>First. Second.</source>
        <seg-source><mrk mtype="seg" mid="s1">First.</mrk> <mrk mtype="seg" mid="s2">Second.</mrk></seg-source>
        <target><mrk mtype="seg" mid="s1">Premier.</mrk> <mrk mtype="seg" mid="s2">Deuxieme.</mrk></target>
      </trans-unit>`

// replaceInRun returns runs with old replaced by repl in the first text run
// that holds it. The runs keep their number, so the spans over them still
// divide them.
func replaceInRun(t *testing.T, runs []model.Run, old, repl string) []model.Run {
	t.Helper()
	out := slices.Clone(runs)
	for i, r := range out {
		if r.Text != nil && strings.Contains(r.Text.Text, old) {
			out[i] = model.TextR(strings.Replace(r.Text.Text, old, repl, 1))
			return out
		}
	}
	require.FailNow(t, "no text run holds "+old)
	return nil
}

// segmentShape gives each span of a segmentation as "mid:text", or "~text"
// for an ignorable span.
func segmentShape(seg *model.Overlay, runs []model.Run) []string {
	if seg == nil {
		return nil
	}
	out := make([]string, len(seg.Spans))
	for i, s := range seg.Spans {
		text := model.RunsEditText(s.Range.ExtractRuns(runs))
		if s.Ignorable() {
			out[i] = "~" + text
			continue
		}
		out[i] = s.ID + ":" + text
	}
	return out
}

// TestRead_SegSourceGivesTheTextBetweenSegments covers the reader: the space
// between two segments is content, held by an ignorable span, so the source
// reads as <source> does and the translation as its <target> does.
func TestRead_SegSourceGivesTheTextBetweenSegments(t *testing.T) {
	blocks := readXLIFFBlocks(t, wrapXLIFF(segSourceUnit))
	require.Len(t, blocks, 1)
	b := blocks[0]
	assert.Equal(t, "First. Second.", b.SourceText())
	assert.Equal(t, []string{"s1:First.", "~ ", "s2:Second."}, segmentShape(b.SourceSegmentation(), b.SourceRuns()))
	assert.Equal(t, "Premier. Deuxieme.", model.RunsText(b.TargetRuns("fr")))
	assert.Equal(t, []string{"s1:Premier.", "~ ", "s2:Deuxieme."}, segmentShape(b.TargetSegmentation("fr"), b.TargetRuns("fr")))
}

// TestWriter_ASourceEditIsWrittenToSourceAndSegSource covers a word edit in
// one segment. It is written to <source> and to that segment's <mrk> in
// <seg-source>, which keeps its mid and attribute order; the space between
// the segments stays. The translation's words are kept, and its state says
// it needs review. The file reads back as edited.
func TestWriter_ASourceEditIsWrittenToSourceAndSegSource(t *testing.T) {
	input := wrapXLIFF(segSourceUnit)
	got := writeEdited(t, input, "fr", func(b *model.Block) {
		b.SetSourceRuns(replaceInRun(t, b.SourceRuns(), "First", "Opening"))
	})
	want := strings.NewReplacer(
		`<source>First. Second.</source>`, `<source>Opening. Second.</source>`,
		`<mrk mtype="seg" mid="s1">First.</mrk>`, `<mrk mtype="seg" mid="s1">Opening.</mrk>`,
		`<target>`, `<target state="needs-review-translation">`,
	).Replace(input)
	assert.Equal(t, want, got)

	blocks := readXLIFFBlocks(t, got)
	require.Len(t, blocks, 1)
	b := blocks[0]
	assert.Equal(t, "Opening. Second.", b.SourceText())
	assert.Equal(t, []string{"s1:Opening.", "~ ", "s2:Second."}, segmentShape(b.SourceSegmentation(), b.SourceRuns()))
	assert.Equal(t, "Premier. Deuxieme.", model.RunsText(b.TargetRuns("fr")))
}

// TestWriter_ASourceEditMarksTheTranslationOnlyWhereItStillApplies covers the
// translation's state. It is set when a source segment changed and the
// translation paired with it by mid did not, replacing a state that says the
// translation is done and keeping one that says it is still to be made. A
// translation edited with its source keeps its state, as does a unit whose
// source is as read.
func TestWriter_ASourceEditMarksTheTranslationOnlyWhereItStillApplies(t *testing.T) {
	withState := func(state string) string {
		return strings.Replace(segSourceUnit, `<target>`, `<target state="`+state+`">`, 1)
	}
	editSource := func(t *testing.T) func(*model.Block) {
		return func(b *model.Block) {
			b.SetSourceRuns(replaceInRun(t, b.SourceRuns(), "Second", "Last"))
		}
	}
	cases := []struct {
		name, unit string
		edit       func(t *testing.T) func(*model.Block)
		wantTarget string
	}{
		{"a done translation", withState("translated"), editSource, `<target state="needs-review-translation">`},
		{"a translation still to be made", withState("needs-translation"), editSource, `<target state="needs-translation">`},
		{"a source as read", withState("translated"), func(*testing.T) func(*model.Block) { return func(*model.Block) {} }, `<target state="translated">`},
		{"a translation edited with its source", withState("translated"), func(t *testing.T) func(*model.Block) {
			return func(b *model.Block) {
				b.SetSourceRuns(replaceInRun(t, b.SourceRuns(), "Second", "Last"))
				b.SetTargetRuns("fr", replaceInRun(t, b.TargetRuns("fr"), "Deuxieme", "Dernier"))
			}
		}, `<target state="translated">`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := writeEdited(t, wrapXLIFF(tc.unit), "fr", tc.edit(t))
			assert.Contains(t, got, tc.wantTarget)
			assert.Equal(t, 1, strings.Count(got, "state="), "the target has one state")
		})
	}
}

// TestWriter_ASegSourceEditThatChangesTheSegmentsIsRefused covers source and
// target edits whose segments no longer divide the content as the file does:
// a segment removed or added, runs changed under the spans the reader put,
// and the space between segments edited. The writer keeps the segments it
// read and never re-segments, so each is refused by name and nothing is
// written.
func TestWriter_ASegSourceEditThatChangesTheSegmentsIsRefused(t *testing.T) {
	ignorable := map[string]string{model.SpanPropIgnorable: "true"}
	at := func(start, end int) model.Anchor {
		return model.SpanAnchor(model.RunPos{Run: start}, model.RunPos{Run: end})
	}
	// Each edit takes the runs as read (segment, space, segment) and gives
	// new runs and, unless nil, the spans over them.
	edits := []struct {
		name   string
		edit   func(runs []model.Run) ([]model.Run, []model.Span)
		reason string
	}{
		{
			name: "a segment removed",
			edit: func(runs []model.Run) ([]model.Run, []model.Span) {
				return runs[:1], []model.Span{{ID: "s1", Range: at(0, 1)}}
			},
			reason: "not divided into the segments the file holds for it",
		},
		{
			name: "a segment added",
			edit: func(runs []model.Run) ([]model.Run, []model.Span) {
				runs = append(slices.Clone(runs), model.TextR(" "), model.TextR("Third."))
				return runs, []model.Span{
					{ID: "s1", Range: at(0, 1)}, {Props: ignorable, Range: at(1, 2)}, {ID: "s2", Range: at(2, 3)},
					{Props: ignorable, Range: at(3, 4)}, {ID: "s3", Range: at(4, 5)},
				}
			},
			reason: "not divided into the segments the file holds for it",
		},
		{
			name: "a run added under the spans as read",
			edit: func(runs []model.Run) ([]model.Run, []model.Span) {
				return append(slices.Clone(runs), model.TextR(" Third.")), nil
			},
			reason: "its segments no longer divide its content",
		},
		{
			name: "the space between the segments edited",
			edit: func(runs []model.Run) ([]model.Run, []model.Span) {
				runs = slices.Clone(runs)
				runs[1] = model.TextR(" - ")
				return runs, nil
			},
			reason: "the content between its segments",
		},
	}
	for _, tc := range edits {
		for _, side := range []string{"source", "target"} {
			t.Run(tc.name+"/"+side, func(t *testing.T) {
				var locale model.LocaleID
				out, err := tryWriteEdited(t, wrapXLIFF(segSourceUnit), "fr", func(b *model.Block) {
					if side == "source" {
						runs, spans := tc.edit(b.SourceRuns())
						b.SetSourceRuns(runs)
						if spans != nil {
							b.SetSegmentation(model.EditionKey{}, spans)
						}
						return
					}
					locale = "fr"
					runs, spans := tc.edit(b.TargetRuns("fr"))
					b.SetTargetRuns("fr", runs)
					if spans != nil {
						b.SetTargetSegmentation("fr", spans)
					}
				})
				require.Error(t, err)
				refusal, ok := format.AsBlockRefusal(err)
				require.True(t, ok, "the error names the unit: %v", err)
				assert.Equal(t, format.BlockRefusal{BlockID: "1", Locale: locale, Reason: refusal.Reason}, refusal)
				assert.Contains(t, err.Error(), tc.reason)
				assert.Empty(t, out, "nothing is written")
			})
		}
	}
}

// TestWriter_ASourceEditAroundSegmentsIsWritten covers a unit whose source
// segments stand inside a <g>. The pair and the space between the segments
// are content between segments, so an edit of the words is written to
// <source> and <seg-source> with both kept, and reads back as edited.
func TestWriter_ASourceEditAroundSegmentsIsWritten(t *testing.T) {
	const around = `      <trans-unit id="around">
        <source><g id="7">One. Two.</g></source>
        <seg-source><g id="7"><mrk mtype="seg" mid="0">One.</mrk> <mrk mtype="seg" mid="1">Two.</mrk></g></seg-source>
        <target><g id="7"><mrk mtype="seg" mid="0">Un.</mrk> <mrk mtype="seg" mid="1">Deux.</mrk></g></target>
      </trans-unit>`
	input := wrapXLIFF(around)
	blocks := readXLIFFBlocks(t, input)
	require.Len(t, blocks, 1)
	read := blocks[0]
	code := func(r model.Run) string { return model.RunsEditText([]model.Run{r}) }
	open, end := code(read.SourceRuns()[0]), code(read.SourceRuns()[len(read.SourceRuns())-1])
	assert.Equal(t, []string{"~" + open, "0:One.", "~ ", "1:Two.", "~" + end}, segmentShape(read.SourceSegmentation(), read.SourceRuns()))

	got := writeEdited(t, input, "fr", func(b *model.Block) {
		b.SetSourceRuns(replaceInRun(t, b.SourceRuns(), "One.", "So. One."))
	})
	want := strings.NewReplacer(
		`<source><g id="7">One. Two.</g></source>`, `<source><g id="7">So. One. Two.</g></source>`,
		`<mrk mtype="seg" mid="0">One.</mrk>`, `<mrk mtype="seg" mid="0">So. One.</mrk>`,
		`<target>`, `<target state="needs-review-translation">`,
	).Replace(input)
	assert.Equal(t, want, got)

	back := readXLIFFBlocks(t, got)
	require.Len(t, back, 1)
	assert.Equal(t, model.RunsEditText(replaceInRun(t, read.SourceRuns(), "One.", "So. One.")), model.RunsEditText(back[0].SourceRuns()))
}

// TestWriter_ASourceThatDiffersFromItsSegSourceIsRefusedEdited covers a unit
// whose <source> holds other content between its sentences than <seg-source>
// holds between its segments: here a line break and indent around each
// segment. The source is read from <seg-source>, so <source> cannot be written
// from it without losing what only <source> holds. Unedited, the unit is
// written as read. Edited, it is refused by name.
func TestWriter_ASourceThatDiffersFromItsSegSourceIsRefusedEdited(t *testing.T) {
	const unit = `      <trans-unit id="1">
        <source>First. Second.</source>
        <seg-source>
          <mrk mtype="seg" mid="s1">First.</mrk>
          <mrk mtype="seg" mid="s2">Second.</mrk>
        </seg-source>
      </trans-unit>`
	input := wrapXLIFF(unit)
	assert.Equal(t, input, writeEdited(t, input, "fr", func(*model.Block) {}))

	out, err := tryWriteEdited(t, input, "fr", func(b *model.Block) {
		b.SetSourceRuns(replaceInRun(t, b.SourceRuns(), "First", "Opening"))
	})
	require.Error(t, err)
	refusal, ok := format.AsBlockRefusal(err)
	require.True(t, ok, "the error names the unit: %v", err)
	assert.Equal(t, "1", refusal.BlockID)
	assert.Contains(t, err.Error(), "the file holds more for it than the content it was read as")
	assert.Empty(t, out, "nothing is written")
}
