package html_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	htmlfmt "github.com/neokapi/neokapi/core/formats/html"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
)

// lossRead reads input on the tokenizer path (with a skeleton store) or the
// DOM path, and returns the parts and the store.
func lossRead(t *testing.T, input string, skeleton bool) ([]*model.Part, *format.SkeletonStore) {
	t.Helper()
	reader := htmlfmt.NewReader()
	var store *format.SkeletonStore
	if skeleton {
		store = format.NewMemorySkeletonStore()
		reader.SetSkeletonStore(store)
	}
	require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(input, model.LocaleEnglish)))
	parts := testutil.CollectParts(t, reader.Read(t.Context()))
	require.NoError(t, reader.Close())
	return parts, store
}

// lossWrite writes parts with every text run upper-cased as the French
// target, through the skeleton when store is set and otherwise by reparsing
// input.
func lossWrite(t *testing.T, input string, parts []*model.Part, store *format.SkeletonStore, translate bool) string {
	t.Helper()
	if translate {
		for _, p := range parts {
			b, ok := p.Resource.(*model.Block)
			if !ok || !b.Translatable {
				continue
			}
			runs := b.SourceRuns()
			target := make([]model.Run, len(runs))
			for i, r := range runs {
				target[i] = r
				if r.Text != nil {
					target[i].Text = &model.TextRun{Text: strings.ToUpper(r.Text.Text)}
				}
			}
			b.SetTargetRuns(model.LocaleFrench, target)
		}
	}
	writer := htmlfmt.NewWriter()
	if store != nil {
		writer.SetSkeletonStore(store)
	} else {
		writer.SetOriginalContent([]byte(input))
	}
	if translate {
		writer.SetLocale(model.LocaleFrench)
	}
	var out bytes.Buffer
	require.NoError(t, writer.SetOutputWriter(&out))
	require.NoError(t, writer.Write(t.Context(), testutil.PartsToChannel(parts)))
	require.NoError(t, writer.Close())
	return out.String()
}

// renderedBlocks returns each block's content with its codes' data.
func renderedBlocks(parts []*model.Part) []string {
	var out []string
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok && b.Translatable {
			out = append(out, model.RenderRunsWithData(b.SourceRuns()))
		}
	}
	return out
}

// A block element inside an element that holds text, which does not close
// it (div in h1, a nested h1, ruby in p, video in p), stays in the block as
// codes, and the block ends at the enclosing element's own end tag.
func TestTokenizerKeepsBlockElementsInsideALeaf(t *testing.T) {
	for _, tc := range []struct {
		name   string
		input  string
		blocks []string
		output string
	}{
		{
			name:   "div in h1",
			input:  "<html><body><h1>A<div>B</div>C</h1><p>Next</p></body></html>",
			blocks: []string{"A<div>B</div>C", "Next"},
			output: "<h1>A<div>B</div>C</h1><p>NEXT</p>",
		},
		{
			name:   "h1 in h1",
			input:  "<html><body><h1>A<h1>B</h1>C</h1><p>Next</p></body></html>",
			blocks: []string{"A", "B", "C", "Next"}, // A heading ends the one before it.
			output: "<h1>A<h1>B</h1>C</h1><p>NEXT</p>",
		},
		{
			name:   "ruby in p",
			input:  "<html><body><p><ruby><rb>Kanji</rb><rt>kana</rt></ruby> text</p></body></html>",
			blocks: []string{"<ruby><rb>Kanji</rb><rt>kana</rt></ruby> text"},
			output: "<p><ruby><rb>KANJI</rb><rt>KANA</rt></ruby> TEXT</p>",
		},
		{
			name:   "video in p",
			input:  "<html><body><p id=\"1\"><video src=\"v.mp4\">No <code>video</code> here.</video></p>\n</body></html>",
			blocks: []string{"<video src=\"v.mp4\">No <code>video</code> here.</video>"},
			output: "<p id=\"1\"><video src=\"v.mp4\">NO <code>VIDEO</code> HERE.</video></p>\n</body></html>",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parts, store := lossRead(t, tc.input, true)
			assert.Equal(t, tc.blocks, renderedBlocks(parts), "extraction")

			unedited, store2 := lossRead(t, tc.input, true)
			assert.Equal(t, tc.input, lossWrite(t, tc.input, unedited, store2, false), "round trip")

			assert.Contains(t, lossWrite(t, tc.input, parts, store, true), tc.output, "translated")
		})
	}
}

// The DOM reader keeps the tags of the inline elements in a run of text
// beside block elements as codes, as it does inside a paragraph, and the
// writer puts them back.
func TestDOMKeepsInlineCodesInMixedRuns(t *testing.T) {
	for _, tc := range []struct {
		name   string
		input  string
		blocks []string
		output string
	}{
		{
			name:   "bold before a paragraph",
			input:  "<html><body><div>Lead <b>bold</b> tail<p>Para</p></div></body></html>",
			blocks: []string{"Lead <b>bold</b> tail", "Para"},
			output: "<div>LEAD <b>BOLD</b> TAIL<p>PARA</p></div>",
		},
		{
			name:   "nested codes and a link",
			input:  "<html><body><div>See <a href=\"x\">the <i>guide</i></a> first<p>P</p>after <b>b</b></div></body></html>",
			blocks: []string{"See <a href=\"x\">the <i>guide</i></a> first", "P", "after <b>b</b>"},
			output: "<div>SEE <a href=\"x\">THE <i>GUIDE</i></a> FIRST<p>P</p>AFTER <b>B</b></div>",
		},
		{
			name:   "line break",
			input:  "<html><body><div>One<br>two<p>P</p></div></body></html>",
			blocks: []string{"One<br/>two", "P"},
			output: "<div>ONE<br/>TWO<p>P</p></div>",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parts, _ := lossRead(t, tc.input, false)
			assert.Equal(t, tc.blocks, renderedBlocks(parts), "extraction")
			assert.Contains(t, lossWrite(t, tc.input, parts, nil, true), tc.output, "translated")

			// The tokenizer reader agrees on the text, and round-trips.
			tokenParts, store := lossRead(t, tc.input, true)
			assert.Equal(t, plainText(parts), plainText(tokenParts), "tokenizer text")
			assert.Equal(t, tc.input, lossWrite(t, tc.input, tokenParts, store, false), "round trip")
		})
	}
}

// plainText joins the text of every block, without codes.
func plainText(parts []*model.Part) string {
	var b strings.Builder
	for _, p := range parts {
		if blk, ok := p.Resource.(*model.Block); ok && blk.Translatable {
			b.WriteString(model.RunsText(blk.SourceRuns()))
		}
	}
	return b.String()
}
