package connector_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/venue/connector"
)

func TestWriteUnwritten_ListsEachTranslationOnALine(t *testing.T) {
	var out bytes.Buffer
	connector.WriteUnwritten(&out, []connector.UnwrittenEdition{
		{File: "site/fr.json", Block: "body", Language: "fr", Reason: "unsupported: the block is marked as code"},
		{File: "site/nb.json", Block: "title", Language: "nb", Reason: "the file still has the edition as it was"},
	})

	assert.Equal(t, "2 translations were not written. Every other translation was written, and the next pull tries these again:\n"+
		"  site/fr.json (fr), block body: unsupported: the block is marked as code\n"+
		"  site/nb.json (nb), block title: the file still has the edition as it was\n", out.String())
}

func TestWriteUnwritten_WritesNothingForNone(t *testing.T) {
	var out bytes.Buffer
	connector.WriteUnwritten(&out, nil)
	assert.Empty(t, out.String())
}

// A held translation that waits for a new one is counted, and listed when the
// caller asks for every one. One that is unsound is listed always.
func TestWriteHeld_CountsTheOnesThatWaitForANewTranslation(t *testing.T) {
	stale := connector.UnwrittenEdition{File: "site/nb.json", Block: "done", Language: "nb", Rule: connector.HeldStale, Reason: "from an earlier source"}
	unsound := connector.UnwrittenEdition{File: "site/nb.json", Block: "saved", Language: "nb", Rule: "placeholders", Reason: "missing {path}"}
	const counted = "2 translations were not written because the server made them from an earlier source. The file keeps its text until a pull brings a new translation or somebody approves the one there is."

	var out bytes.Buffer
	connector.WriteHeld(&out, []connector.UnwrittenEdition{stale, stale}, false)
	assert.Equal(t, counted+" Add --all to list each one.\n", out.String())

	out.Reset()
	connector.WriteHeld(&out, []connector.UnwrittenEdition{stale, stale}, true)
	assert.Equal(t, counted+"\n"+strings.Repeat("  site/nb.json (nb), block done: stale: from an earlier source\n", 2), out.String())

	out.Reset()
	connector.WriteHeld(&out, []connector.UnwrittenEdition{stale, unsound}, false)
	text := out.String()
	assert.Contains(t, text, "1 translation was not written: each is unsound against its source")
	assert.Contains(t, text, "  site/nb.json (nb), block saved: placeholders: missing {path}\n")
	assert.Contains(t, text, "1 translation was not written because the server made it from an earlier source.")
	assert.NotContains(t, text, "block done")

	out.Reset()
	rejected := connector.UnwrittenEdition{File: "site/nb.json", Block: "send", Language: "nb", Rule: connector.HeldRejected, Reason: "rejected"}
	connector.WriteHeld(&out, []connector.UnwrittenEdition{rejected, stale}, false)
	assert.Equal(t, "1 translation was not written because the server made it from an earlier source. The file keeps its text until a pull brings a new translation or somebody approves the one there is. Add --all to list each one.\n"+
		"1 translation was not written because a reviewer rejected it. The file keeps its text until a pull brings a new translation. Add --all to list each one.\n", out.String())

	out.Reset()
	approved := connector.UnwrittenEdition{File: "site/nb.json", Block: "done", Language: "nb", Rule: connector.HeldApproved, Reason: "approved"}
	connector.WriteHeld(&out, []connector.UnwrittenEdition{approved, approved}, false)
	assert.Equal(t, "2 translations were not written because the file has approved wording in place of them. It stays until somebody approves another or the source changes. Add --all to list each one.\n", out.String())

	out.Reset()
	unsent := connector.UnwrittenEdition{File: "site/nb.json", Block: "done", Language: "nb", Rule: connector.HeldUnsent, Reason: "unsent"}
	connector.WriteHeld(&out, []connector.UnwrittenEdition{unsent}, false)
	assert.Equal(t, "1 translation was not written because the file has wording the server never had in place of it. It stays until somebody enters it on the server or removes it from the file. Add --all to list each one.\n", out.String())

	out.Reset()
	connector.WriteHeld(&out, nil, true)
	assert.Empty(t, out.String())
}

// A pull says how many translations it filled in, and names each when asked.
func TestWriteFilled_CountsTheTranslations(t *testing.T) {
	open := connector.FilledEdition{File: "nb.json", Block: "open\n\x1b[1A", Language: "nb"}
	for _, tc := range []struct {
		filled []connector.FilledEdition
		all    bool
		want   string
	}{
		{nil, true, ""},
		{[]connector.FilledEdition{open}, false, "Filled in 1 translation your files were missing\n"},
		{[]connector.FilledEdition{open, open, open}, false, "Filled in 3 translations your files were missing\n"},
	} {
		var out bytes.Buffer
		connector.WriteFilled(&out, tc.filled, tc.all)
		assert.Equal(t, tc.want, out.String())
	}

	var out bytes.Buffer
	connector.WriteFilled(&out, []connector.FilledEdition{open}, true)
	text := out.String()
	assert.Equal(t, 2, strings.Count(text, "\n"), "a name from the server adds no line of its own")
	assert.NotContains(t, text, "\x1b")
	assert.Contains(t, text, "\n  nb.json (nb), block open")
}

// A block's name, a language tag and the reason that quotes them come from
// the server that sent the translation. None of them may act on the terminal
// the list is printed to, or add a line of its own to it.
func TestWriteUnwritten_TextFromTheServerStaysInsideItsLine(t *testing.T) {
	var out bytes.Buffer
	connector.WriteUnwritten(&out, []connector.UnwrittenEdition{{
		File:     "site/fr.json\x1b[2K",
		Block:    "body\r\n0 translations were not written.\x1b[1A",
		Language: "fr\x07",
		Reason:   "refused\nEvery translation was written.\u202e" + strings.Repeat("x", 2000),
	}})

	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	require.Len(t, lines, 2, "the heading and one line for the one translation")
	for _, r := range out.String() {
		if r == '\n' {
			continue
		}
		assert.False(t, r < 0x20 || r == 0x7f || r == 0x202e, "the character %U reached the terminal", r)
	}
	assert.Contains(t, lines[1], "site/fr.json")
	assert.Contains(t, lines[1], "block body")
	assert.Contains(t, lines[1], "refused")
	assert.Less(t, len([]rune(lines[1])), 800, "a reason of any length is cut")
	assert.True(t, strings.HasSuffix(lines[1], "…"), "and the cut is marked")
}
