package model

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// literalTagBlocks are 17 blocks of this repository's documentation whose
// text describes the inline-code tag syntax, as the Markdown reader reads
// them.
func literalTagBlocks(t *testing.T) []struct {
	ID       string `json:"id"`
	Document string `json:"document"`
	Runs     []Run  `json:"runs"`
} {
	t.Helper()
	raw, err := os.ReadFile("testdata/literal_tag_blocks.json")
	require.NoError(t, err)
	var blocks []struct {
		ID       string `json:"id"`
		Document string `json:"document"`
		Runs     []Run  `json:"runs"`
	}
	require.NoError(t, json.Unmarshal(raw, &blocks))
	require.Len(t, blocks, 17)
	return blocks
}

func runsJSON(t *testing.T, runs []Run) string {
	t.Helper()
	b, err := json.Marshal(runs)
	require.NoError(t, err)
	return string(b)
}

// Each block reads back from its edit text and its placeholder text as the
// runs it was, byte for byte: a literal tag in its text stays text.
func TestEditText_LiteralTagsRoundTrip(t *testing.T) {
	for _, b := range literalTagBlocks(t) {
		t.Run(b.ID, func(t *testing.T) {
			want := runsJSON(t, b.Runs)
			edit := RunsEditText(b.Runs)
			assert.Empty(t, unshownTags(edit, b.Runs), "every tag in the edit text names a code of the block")
			assert.Equal(t, want, runsJSON(t, ParseRunsEditText(edit, b.Runs)), "edit text")
			assert.Equal(t, want, runsJSON(t, ParseRunsPlaceholderText(RunsPlaceholderText(b.Runs), b.Runs)), "placeholder text")
		})
	}
}

// unshownTags lists the tags of text that name no code of runs.
func unshownTags(text string, runs []Run) []string {
	lookup := map[runLookupKey]Run{}
	indexRunsForLookup(lookup, runs)
	var out []string
	for _, m := range runPlaceholderTagRe.FindAllStringSubmatch(text, -1) {
		r := runFromPlaceholderID(m[1], lookup)
		if _, ok := lookup[runLookupKey{codeID(r), r.Kind()}]; !ok {
			out = append(out, m[0])
		}
	}
	return out
}

func codeID(r Run) string {
	switch {
	case r.Ph != nil:
		return r.Ph.ID
	case r.PcOpen != nil:
		return r.PcOpen.ID
	case r.PcClose != nil:
		return r.PcClose.ID
	case r.Sub != nil:
		return r.Sub.ID
	}
	return ""
}

// A character reference whose character opens tag syntax is text to a reader,
// so it is escaped with the text after it, and an edit that keeps it keeps
// the reference.
func TestEditText_CharacterReferenceOpensALiteral(t *testing.T) {
	src := []Run{
		txt("Write "), entityRun("1", "&lt;"), txt(`x id="2"/> for `),
		{PcOpen: &PcOpenRun{ID: "2", Type: "fmt:strong"}}, txt("a code"), {PcClose: &PcCloseRun{ID: "2", Type: "fmt:strong"}},
		txt("."),
	}
	edit := RunsEditText(src)
	assert.Equal(t, `Write &lt;x id="2"/> for <x id="2"/>a code<x id="/2"/>.`, edit)
	assert.Equal(t, runsJSON(t, src), runsJSON(t, ParseRunsEditText(edit, src)))

	edited := `Skriv &lt;x id="2"/> for <x id="2"/>en kode<x id="/2"/>.`
	got := ParseRunsEditText(edited, src)
	assert.True(t, DiffRunCodes(src, got).Balanced(), "the reference is kept and no code is added")
	assert.Equal(t, edited, RunsEditText(got))

	assert.Equal(t, `Write <x id="2"/> for <x id="2"/>a code<x id="/2"/>.`, RunsWitnessText(src),
		"the witness form is the stored form, unescaped")
}

// An edit text an older client wrote, with the literal unescaped, reads as it
// always did: the tag is a code.
func TestEditText_AnUnescapedTagIsACode(t *testing.T) {
	src := []Run{txt("Use "), {Ph: &PlaceholderRun{ID: "1", Type: "var"}}, txt(".")}
	got := ParseRunsEditText(`Use <x id="1/"/>.`, src)
	assert.Equal(t, runsJSON(t, src), runsJSON(t, got))
}
