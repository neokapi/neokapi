package formats_test

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The kept-edge cells hold a format's ContentKeeper to more kinds of block
// and more white space than the kept-content cells of the operations matrix.
// Every block of a document that holds the format's kinds of block is given a
// space, a tab and each spelling of a line break at each end. Each block must read
// back as given, or as the writer's KeptRuns gives it, and the document must
// read back as the same blocks.

// keptEdgeFixture is one document of a format, with the edges it is given.
type keptEdgeFixture struct {
	fx opsFixture
	// file is the document under testdata/kept, or "" for the matrix fixture.
	file string
	// refusesStartBreaks says the writer refuses a block given a line break
	// at its start, naming the block. The SRT and WebVTT writers do: the
	// blank line it would make ends the cue. They declare that a cue keeps
	// no line break there.
	refusesStartBreaks bool
}

func keptEdgeFixtures() []keptEdgeFixture {
	paragraphs := map[string]any{"paragraphs": true}
	spliced := map[string]any{"splice_lines": true}
	return []keptEdgeFixture{
		{fx: opsFixture{format: "html"}, file: "edges.html"},
		{fx: opsFixture{format: "html"}, file: "edges-crlf.html"},
		{fx: opsFixture{format: "html", template: "html.html.tmpl"}},
		{fx: opsFixture{format: "epub", template: "epub.tmpl"}},
		{fx: opsFixture{format: "plaintext"}, file: "edges.txt"},
		{fx: opsFixture{format: "plaintext", config: paragraphs}, file: "edges.txt"},
		{fx: opsFixture{format: "plaintext", config: spliced}, file: "edges-spliced.txt"},
		{fx: opsFixture{format: "srt", template: "srt.srt.tmpl"}, refusesStartBreaks: true},
		{fx: opsFixture{format: "srt"}, file: "edges.srt", refusesStartBreaks: true},
		{fx: opsFixture{format: "vtt", template: "vtt.vtt.tmpl"}, refusesStartBreaks: true},
		{fx: opsFixture{format: "vtt"}, file: "edges.vtt", refusesStartBreaks: true},
		{fx: opsFixture{format: "eml", template: "eml.eml.tmpl"}},
		{fx: opsFixture{format: "eml"}, file: "edges.eml"},
	}
}

// keptEdges are the white space a cell adds at one end of a block.
var keptEdges = []contentEdge{
	{name: "space_after", after: " "},
	{name: "tab_after", after: "\t"},
	{name: "line_break_after", after: "\n"},
	{name: "crlf_after", after: "\r\n"},
	{name: "cr_after", after: "\r"},
	{name: "space_line_break_after", after: " \n"},
	{name: "line_break_space_after", after: "\n "},
	{name: "two_line_breaks_after", after: "\n\n"},
	{name: "space_before", before: " "},
	{name: "tab_before", before: "\t"},
	{name: "line_break_before", before: "\n"},
	{name: "crlf_before", before: "\r\n"},
	{name: "line_break_space_before", before: "\n "},
	{name: "space_line_break_before", before: " \n"},
}

func (kf keptEdgeFixture) input(t *testing.T) []byte {
	t.Helper()
	if kf.file == "" {
		return kf.fx.render(t, nil).input
	}
	data, err := os.ReadFile(filepath.Join("testdata", "kept", kf.file))
	require.NoError(t, err)
	return data
}

func (kf keptEdgeFixture) id() string {
	id := kf.fx.id()
	if kf.file != "" {
		id += "/" + kf.file
	}
	if len(kf.fx.config) > 0 {
		id += "/" + strings.Join(slices.Sorted(maps.Keys(kf.fx.config)), "/")
	}
	return id
}

// TestKeptEdgesReadBackAsTheWriterKeepsThem runs the kept-edge cells.
func TestKeptEdgesReadBackAsTheWriterKeepsThem(t *testing.T) {
	for _, kf := range keptEdgeFixtures() {
		t.Run(kf.id(), func(t *testing.T) {
			fx := kf.fx
			input := kf.input(t)
			before := fx.readEditable(t, input, "")
			_, writer := fx.newPair(t)
			keeper, ok := writer.(format.ContentKeeper)
			require.True(t, ok, "%s declares what it keeps", fx.format)

			for _, b := range before {
				if runs := b.SourceRuns(); len(runs) > 0 {
					assert.Equal(t, editionContent(runs), editionContent(keeper.KeptRuns(b, runs)),
						"block %s (%s) is content the reader gave", b.ID, b.Type)
				}
			}

			for _, edge := range keptEdges {
				t.Run(edge.name, func(t *testing.T) {
					for at, read := range before {
						runs := read.SourceRuns()
						if !read.Translatable || len(runs) == 0 || model.HasStructuredRuns(runs) {
							continue
						}
						given := slices.Clone(runs)
						if edge.before != "" {
							given = append([]model.Run{model.TextR(edge.before)}, given...)
						}
						if edge.after != "" {
							given = append(given, model.TextR(edge.after))
						}
						kept := editionContent(keeper.KeptRuns(read, given))
						// The edit is set on the block whole, past the change
						// service, which leaves unchanged an edit the writer
						// keeps as the content the file holds: the cell is
						// about what the writer writes.
						i := -1
						out, err := fx.editDocument(t, input, "", "", func(b *model.Block, _ change.BlockEnv) {
							if i++; i == at {
								b.EditSourceRuns(slices.Clone(given))
							}
						})
						if kf.refusesStartBreaks && strings.ContainsAny(edge.before, "\r\n") {
							var refused *format.BlockRefusedError
							require.ErrorAs(t, err, &refused, "block %s (%s) given %q", read.ID, read.Type, editionContent(given))
							assert.Equal(t, read.ID, refused.BlockID)
							continue
						}
						require.NoError(t, err, "block %s (%s): the writer refuses %q", read.ID, read.Type, editionContent(given))
						back, err := fx.tryRead(t, out, "")
						require.NoError(t, err, "block %s (%s)", read.ID, read.Type)
						require.Len(t, back, len(before), "block %s (%s) given %q: the document reads as other blocks", read.ID, read.Type, editionContent(given))
						got := editionContent(back[at].SourceRuns())
						assert.Contains(t, []string{editionContent(given), kept}, got,
							"block %s (%s) given %q reads back %q; the writer keeps %q", read.ID, read.Type, editionContent(given), got, kept)
					}
				})
			}
		})
	}
}
