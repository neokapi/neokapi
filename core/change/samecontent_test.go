package change

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
)

// Text split across adjacent runs says what the same text in one run says. A
// file records no split, so a change that only splits or joins text is the
// edition as it was. unredact puts each withheld value back as a run of its
// own, and the reader of the file returns one.
func TestSameContent_JoinsAdjacentTextRuns(t *testing.T) {
	split := []model.Run{model.TextR("Hello "), model.TextR("Mr Bean"), model.TextR("!")}
	whole := []model.Run{model.TextR("Hello Mr Bean!")}
	assert.True(t, sameContent(split, whole))
	assert.True(t, sameContent(whole, split))

	// A code between two texts keeps them apart.
	coded := []model.Run{model.TextR("Hello "), {Ph: &model.PlaceholderRun{ID: "1"}}, model.TextR("Mr Bean!")}
	assert.False(t, sameContent(coded, whole))
	assert.False(t, sameContent([]model.Run{model.TextR("Hello Mr Bean")}, whole))

	// The runs given are left as they were.
	assert.Equal(t, "Hello ", split[0].Text.Text)

	// Runs that differ in a field besides their text stay apart: a split
	// between text and a do-not-translate span is a change.
	marked := []model.Run{model.TextR("run "), {Text: &model.TextRun{Text: "kapi check", NoTranslate: true}}}
	assert.False(t, sameContent(marked, []model.Run{model.TextR("run kapi check")}))
	assert.True(t, sameContent(marked, marked))
}

// A file records the characters of a do-not-translate span, not where the
// span starts. A reader marks an inline code in prose as a run of its own, so
// a translation pulled as one run reads back from the file it was written to
// as several, and the check that a change reached the file takes the two as
// the same content. Different characters across that boundary are still a
// change, and sameContent, which an edit is checked by, still tells the
// marked span from plain text.
func TestSameFileContent_IgnoresNoTranslateBoundaries(t *testing.T) {
	read := []model.Run{
		model.TextR("Exit "),
		{Text: &model.TextRun{Text: "`0`", NoTranslate: true}},
		model.TextR(" is a pass"),
	}
	pulled := []model.Run{model.TextR("Exit `0` is a pass")}
	assert.True(t, SameFileContent(read, pulled))
	assert.True(t, SameFileContent(pulled, read))
	assert.False(t, sameContent(read, pulled), "an edit that marks a span is still a change")

	// The same boundary with other characters on either side is a change.
	assert.False(t, SameFileContent(read, []model.Run{model.TextR("Exit `1` is a pass")}))
	assert.False(t, SameFileContent(read, []model.Run{model.TextR("Exit `0` is a fail")}))

	// A code between the texts still keeps them apart.
	coded := []model.Run{model.TextR("Exit "), {Ph: &model.PlaceholderRun{ID: "1"}}, model.TextR("`0` is a pass")}
	assert.False(t, SameFileContent(coded, pulled))

	// Inside a plural form too.
	plural := func(runs ...model.Run) []model.Run {
		return []model.Run{{Plural: &model.PluralRun{Pivot: "n", Forms: map[model.PluralForm][]model.Run{model.PluralOther: runs}}}}
	}
	assert.True(t, SameFileContent(plural(read...), plural(pulled...)))
	assert.False(t, SameFileContent(plural(read...), plural(model.TextR("Exit `1` is a pass"))))

	// The runs given are left as they were.
	assert.True(t, read[1].Text.NoTranslate)
}
