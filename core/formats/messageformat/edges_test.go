package messageformat_test

import (
	"slices"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/messageformat"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// White space in message text is content. The ICU MessageFormat syntax
// ignores pattern white space between syntax elements "except between the
// {curly braces} and their sub-message", so a space at an end of a message or
// of a plural or select branch is formatted with it.

// edgesDocument is a message on a line of its own, a plural and a select.
// Every block has a branch path of its own.
const edgesDocument = "We use the finest ingredients.\n" +
	"You have {count, plural, one {# item} other {# items}} in your cart.\n" +
	"{gender, select, male {He} female {She} other {They}} will use it.\n"

// edgePaths lists the blocks of edgesDocument the edge tests edit, by branch
// path: the message, and a first and a last branch of each picker.
var edgePaths = []string{"", "count.one", "count.other", "gender.male", "gender.other"}

// pathName names a branch path in a subtest name.
func pathName(path string) string {
	if path == "" {
		return "message"
	}
	return path
}

// writeEdge gives the block of edgesDocument at path the white space before
// and after its content, and writes the document. It returns the document,
// the block as it was edited and the runs it was given.
func writeEdge(t *testing.T, streaming bool, path, before, after string) (string, *model.Block, []model.Run, error) {
	t.Helper()
	var given []model.Run
	var edited *model.Block
	got, err := writeBack(t, edgesDocument, streaming, "", func(block *model.Block) {
		if !block.Translatable || block.Properties["path"] != path {
			return
		}
		given = slices.Clone(block.SourceRuns())
		if before != "" {
			given = append([]model.Run{model.TextR(before)}, given...)
		}
		if after != "" {
			given = append(given, model.TextR(after))
		}
		block.SetSourceRuns(given)
		edited = block
	})
	require.NotNil(t, edited, "the document holds a block at %q", path)
	return got, edited, given, err
}

// TestWritebackKeepsWhiteSpaceAtTheEnds gives one block at a time white space
// at an end, writes the document and reads it back: the block reads back as
// it was given, and every other block as it was.
func TestWritebackKeepsWhiteSpaceAtTheEnds(t *testing.T) {
	edges := []struct{ name, before, after string }{
		{name: "a space after", after: " "},
		{name: "a space before", before: " "},
		{name: "a tab on both sides", before: "\t", after: "\t"},
	}
	source := blocksByPath(t, edgesDocument)
	for _, edge := range edges {
		for _, path := range edgePaths {
			t.Run(edge.name+"/"+pathName(path), func(t *testing.T) {
				eachMode(t, func(t *testing.T, streaming bool) {
					got, _, given, err := writeEdge(t, streaming, path, edge.before, edge.after)
					require.NoError(t, err)

					reread := blocksByPath(t, got)
					require.Len(t, reread, len(source), "the written document has the blocks the source has")
					for p, block := range source {
						want := block.SourceRuns()
						if p == path {
							want = given
						}
						require.Contains(t, reread, p)
						assert.Equal(t, spell(want), spell(reread[p].SourceRuns()), "branch %q", p)
					}
				})
			})
		}
	}
}

// TestWritebackLeavesOutALineBreakAtAnEnd covers what a file of one message
// per line cannot hold. The writer declares that a line break at an end of a
// block is not kept, and leaves it out. The written document reads, and the
// block reads back as the writer said.
func TestWritebackLeavesOutALineBreakAtAnEnd(t *testing.T) {
	keeper, ok := any(messageformat.NewWriter()).(format.ContentKeeper)
	require.True(t, ok, "the writer declares what the format keeps")

	edges := []struct{ name, before, after string }{
		{name: "after", after: "\n"},
		{name: "before", before: "\r\n"},
		{name: "after a space", after: " \n"},
	}
	source := blocksByPath(t, edgesDocument)
	for _, edge := range edges {
		for _, path := range edgePaths {
			t.Run(edge.name+"/"+pathName(path), func(t *testing.T) {
				eachMode(t, func(t *testing.T, streaming bool) {
					got, edited, given, err := writeEdge(t, streaming, path, edge.before, edge.after)
					require.NoError(t, err)

					kept := keeper.KeptRuns(edited, given)
					want := slices.Clone(source[path].SourceRuns())
					if edge.after == " \n" {
						want = append(want, model.TextR(" "))
					}
					assert.Equal(t, spell(want), spell(kept), "only the line break is left out")

					reread := blocksByPath(t, got)
					require.Len(t, reread, len(source), "the written document has the blocks the source has")
					for p, block := range source {
						wantRuns := block.SourceRuns()
						if p == path {
							wantRuns = kept
						}
						require.Contains(t, reread, p)
						assert.Equal(t, spell(wantRuns), spell(reread[p].SourceRuns()), "branch %q", p)
					}
				})
			})
		}
	}
}

// TestWritebackRefusesALineBreakInsideAMessage covers a line break between
// two words. Leaving it out would join them, and writing it would end the
// message there, so the writer refuses the document.
func TestWritebackRefusesALineBreakInsideAMessage(t *testing.T) {
	for _, path := range edgePaths {
		t.Run(pathName(path), func(t *testing.T) {
			eachMode(t, func(t *testing.T, streaming bool) {
				_, err := writeBack(t, edgesDocument, streaming, "", func(block *model.Block) {
					if block.Translatable && block.Properties["path"] == path {
						block.SetSourceRuns([]model.Run{model.TextR("one\ntwo")})
					}
				})
				require.Error(t, err)
				assert.Contains(t, err.Error(), "contains a line break")
			})
		})
	}
}

// TestKeptRunsReturnsWhatTheReaderGave holds the declaration to its other
// half: content the reader gave is content the format keeps.
func TestKeptRunsReturnsWhatTheReaderGave(t *testing.T) {
	keeper, ok := any(messageformat.NewWriter()).(format.ContentKeeper)
	require.True(t, ok, "the writer declares what the format keeps")
	for _, input := range []string{
		edgesDocument,
		"  Hello  \r\n\t{n, plural, one { # } other {\t#\t}}\r\n",
		"Line1\rLine2\r",
	} {
		for _, block := range readBlocks(t, input) {
			assert.Equal(t, spell(block.SourceRuns()), spell(keeper.KeptRuns(block, block.SourceRuns())),
				"block %s of %q", block.ID, input)
		}
	}
}
