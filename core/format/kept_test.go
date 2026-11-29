package format_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

func TestTrimRunEdges(t *testing.T) {
	bold := func(text string) []model.Run {
		return []model.Run{model.PcOpenR(model.PcOpenRun{ID: "1"}), model.TextR(text), model.PcCloseR(model.PcCloseRun{ID: "1"})}
	}
	for _, tc := range []struct {
		name       string
		runs, want []model.Run
	}{
		{"nothing at the ends", []model.Run{model.TextR("Hello there")}, []model.Run{model.TextR("Hello there")}},
		{"both ends of one run", []model.Run{model.TextR(" \nHello there\n ")}, []model.Run{model.TextR("Hello there")}},
		{"the space inside stays", []model.Run{model.TextR("Hello  there ")}, []model.Run{model.TextR("Hello  there")}},
		{"a run of white space at each end is left out",
			[]model.Run{model.TextR(" "), model.TextR("Hello"), model.TextR("\n")}, []model.Run{model.TextR("Hello")}},
		{"the trim stops at an inline code",
			append(append([]model.Run{model.TextR(" ")}, bold(" Hello ")...), model.TextR(" ")), bold(" Hello ")},
		{"only white space", []model.Run{model.TextR(" \n")}, []model.Run{}},
		{"no runs", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			given := model.RunsEditText(tc.runs)
			got := format.TrimRunEdges(tc.runs, " \n")
			assert.Equal(t, model.RunsEditText(tc.want), model.RunsEditText(got))
			assert.Len(t, got, len(tc.want))
			assert.Equal(t, given, model.RunsEditText(tc.runs), "the runs given are left as they were")
			assert.Equal(t, model.RunsEditText(got), model.RunsEditText(format.TrimRunEdges(got, " \n")), "a second trim changes nothing")
		})
	}
}

// TestTrimRunStartAndEnd pins the one-sided trims: each leaves the other end
// of the content as it is.
func TestTrimRunStartAndEnd(t *testing.T) {
	runs := []model.Run{model.TextR("\t"), model.TextR(" \nHello\t\n"), model.TextR("\n")}
	given := model.RunsEditText(runs)

	start := format.TrimRunStart(runs, "\t\n")
	assert.Equal(t, " \nHello\t\n\n", model.RunsEditText(start), "the trim stops at the first character outside the set")
	assert.Len(t, start, 2)

	end := format.TrimRunEnd(runs, "\n")
	assert.Equal(t, "\t \nHello\t", model.RunsEditText(end))
	assert.Len(t, end, 2)

	assert.Equal(t, given, model.RunsEditText(runs), "the runs given are left as they were")
	assert.Empty(t, format.TrimRunStart([]model.Run{model.TextR("\n\n")}, "\n"))
	assert.Empty(t, format.TrimRunEnd([]model.Run{model.TextR("\n\n")}, "\n"))
}

// TestTrimEdgeLines pins the trim for a format that ends a block at its line:
// the content is cut at a line break in the white space at an end, and white
// space that reaches no line break stays.
func TestTrimEdgeLines(t *testing.T) {
	bold := []model.Run{model.PcOpenR(model.PcOpenRun{ID: "1"}), model.TextR("Hi\n"), model.PcCloseR(model.PcCloseRun{ID: "1"})}
	for _, tc := range []struct {
		name string
		runs []model.Run
		want string
	}{
		{"nothing at the ends", []model.Run{model.TextR(" Hello\tthere ")}, " Hello\tthere "},
		{"a line break at the end", []model.Run{model.TextR("Hello\n")}, "Hello"},
		{"a space before the line break stays", []model.Run{model.TextR("Hello \r\n")}, "Hello "},
		{"white space after the line break goes", []model.Run{model.TextR("Hello"), model.TextR("\n "), model.TextR("\t")}, "Hello"},
		{"a line break at the start", []model.Run{model.TextR("\nHello")}, "Hello"},
		{"a space after the last line break stays", []model.Run{model.TextR(" \n"), model.TextR("\n Hello")}, " Hello"},
		{"a line break inside stays", []model.Run{model.TextR("Hello\nthere")}, "Hello\nthere"},
		{"the trim stops at an inline code", append(slices.Clone(bold), model.TextR("\n")), `<x id="1"/>Hi` + "\n" + `<x id="/1"/>`},
		{"only white space keeps what follows the last line break", []model.Run{model.TextR(" \n ")}, " "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			given := model.RunsEditText(tc.runs)
			got := format.TrimEdgeLines(tc.runs, " \t")
			assert.Equal(t, tc.want, model.RunsEditText(got))
			assert.Equal(t, given, model.RunsEditText(tc.runs), "the runs given are left as they were")
			assert.Equal(t, tc.want, model.RunsEditText(format.TrimEdgeLines(got, " \t")), "a second trim changes nothing")
		})
	}
}

// TestTrimEdgesWithLineBreaks pins the trim for a format that drops white
// space at an end whole when it holds a line break.
func TestTrimEdgesWithLineBreaks(t *testing.T) {
	for _, tc := range []struct {
		name string
		runs []model.Run
		want string
	}{
		{"a space at each end stays", []model.Run{model.TextR(" Hello ")}, " Hello "},
		{"white space with a line break at the end goes", []model.Run{model.TextR("Hello \n"), model.TextR(" ")}, "Hello"},
		{"white space with a line break at the start goes", []model.Run{model.TextR(" "), model.TextR("\r Hello")}, "Hello"},
		{"a line break inside stays", []model.Run{model.TextR("Hello \n there")}, "Hello \n there"},
		{"only white space", []model.Run{model.TextR(" \n ")}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			given := model.RunsEditText(tc.runs)
			got := format.TrimEdgesWithLineBreaks(tc.runs, " \t\f")
			assert.Equal(t, tc.want, model.RunsEditText(got))
			assert.Equal(t, given, model.RunsEditText(tc.runs), "the runs given are left as they were")
			assert.Equal(t, tc.want, model.RunsEditText(format.TrimEdgesWithLineBreaks(got, " \t\f")), "a second trim changes nothing")
		})
	}
}
