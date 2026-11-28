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
		{File: "site/nb.json", Block: "title", Language: "nb", Reason: "the file still holds the edition as it was"},
	})

	assert.Equal(t, "2 translations were not written. Every other translation was written, and the next pull tries these again:\n"+
		"  site/fr.json (fr), block body: unsupported: the block is marked as code\n"+
		"  site/nb.json (nb), block title: the file still holds the edition as it was\n", out.String())
}

func TestWriteUnwritten_WritesNothingForNone(t *testing.T) {
	var out bytes.Buffer
	connector.WriteUnwritten(&out, nil)
	assert.Empty(t, out.String())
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
