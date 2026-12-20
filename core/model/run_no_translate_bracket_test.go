package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Protected text that a code encloses by itself is left as it is; any other
// stretch of protected text gets a code of its own, which the restore finds
// it by, and unbracketing gives the sequence back.
func TestBracketNoTranslate(t *testing.T) {
	dnt := func(s string) Run { return Run{Text: &TextRun{Text: s, NoTranslate: true}} }
	runs := []Run{
		dnt("[ ] "),
		TextR("Run "),
		{PcOpen: &PcOpenRun{ID: "1", Type: TypeInlineCode}},
		dnt("kapi doctor"),
		{PcClose: &PcCloseRun{ID: "1", Type: TypeInlineCode}},
		TextR(" or "),
		dnt("`kapi up`"),
	}

	bracketed := BracketNoTranslate(runs)
	require.Len(t, bracketed, len(runs)+4, "two stretches get a code each; the enclosed one does not")
	assert.NotNil(t, bracketed[0].PcOpen)
	assert.NotNil(t, bracketed[2].PcClose)
	assert.Equal(t, runs, UnbracketNoTranslate(bracketed))

	// A reply that rewrote every protected byte gets the source's back.
	reply := []Run{
		bracketed[0], TextR("[X] "), bracketed[2],
		TextR("KJØR "),
		bracketed[4], TextR("KAPI DOCTOR"), bracketed[6],
		TextR(" ELLER "),
		bracketed[8], TextR("`KAPI UP`"), bracketed[10],
	}
	got := UnbracketNoTranslate(RestoreNonTranslatable(reply, bracketed))
	assert.Equal(t, "[ ] KJØR kapi doctor ELLER `kapi up`", RunsText(got))

	plain := []Run{TextR("nothing protected")}
	assert.Equal(t, plain, BracketNoTranslate(plain))
}
