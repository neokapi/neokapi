package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A model is shown each inline code by a plain id, and a reply that carries
// those ids reads back as the source's codes, metadata included.
func TestRunsModelText_RoundTrip(t *testing.T) {
	src := []Run{
		TextR("Open "),
		{PcOpen: &PcOpenRun{ID: "a\"1", Type: "link", Data: "<a href=\"/x\">"}},
		TextR("the file"),
		{PcClose: &PcCloseRun{ID: "a\"1", Data: "</a>"}},
		TextR(" in "),
		{Ph: &PlaceholderRun{ID: "1/", Type: "var", Equiv: "{dir}"}},
		TextR(" now "),
		{Sub: &SubRun{ID: "fn<2>"}},
	}
	text, codes := RunsModelText(src)
	assert.Equal(t, `Open <x id="b1"/>the file<x id="e1"/> in <x id="p2"/> now <x id="s3"/>`, text)
	for _, tag := range runPlaceholderTagRe.FindAllStringSubmatch(text, -1) {
		assert.Regexp(t, `^[a-z][0-9]+$`, tag[1], "no id shown to a model holds a slash or another XML character")
	}

	reply := `I <x id="p2"/> <x id="b1"/>fila<x id="e1"/> åpner <x id="s3"/>`
	got := codes.ParseRuns(reply, src)
	assert.True(t, DiffRunCodes(src, got).Balanced())
	require.Len(t, got, 8)
	assert.Equal(t, src[5], got[1], "the placeholder comes back with its own id and metadata")
	assert.Equal(t, src[1], got[3])
	assert.Equal(t, src[3], got[5])
	assert.Equal(t, src[7], got[7])
}

// A reply naming an id the model was not shown, the source's own id among
// them, matches no code of the source.
func TestRunsModelText_AnUnshownIDMatchesNoCode(t *testing.T) {
	src := []Run{TextR("Hi "), {Ph: &PlaceholderRun{ID: "1"}}, {PcOpen: &PcOpenRun{ID: "1"}}, TextR("x"), {PcClose: &PcCloseRun{ID: "1"}}}
	_, codes := RunsModelText(src)
	for _, reply := range []string{
		`Hei <x id="1/"/><x id="b2"/>x<x id="e2"/>`,
		`Hei <x id="p1/"/><x id="b2"/>x<x id="e2"/>`,
		`Hei <x id="1"/><x id="b2"/>x<x id="e2"/>`,
	} {
		d := DiffRunCodes(src, codes.ParseRuns(reply, src))
		assert.False(t, d.Balanced(), reply)
	}
	assert.True(t, DiffRunCodes(src, codes.ParseRuns(`Hei <x id="p1"/><x id="b2"/>x<x id="e2"/>`, src)).Balanced())
}

// The same code appearing twice is one id; a plural's codes are named in the
// branch RunsPlaceholderText draws.
func TestRunsModelText_RepeatedCodeKeepsItsID(t *testing.T) {
	ph := Run{Ph: &PlaceholderRun{ID: "n"}}
	text, _ := RunsModelText([]Run{ph, TextR(" and "), ph})
	assert.Equal(t, `<x id="p1"/> and <x id="p1"/>`, text)
}
