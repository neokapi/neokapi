package markdown_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/formats/markdown"
	"github.com/neokapi/neokapi/core/model"
)

const headingIDs = "# Title\n\n" +
	"## Parity is not conformance {#parity-is-not-conformance}\n\n" +
	"### The `--force` flag   {#force}  ##\n\n" +
	"Setext heading {#setext}\n---\n\n" +
	"## No id here\n\n" +
	"## {#only-an-id}\n\n" +
	"## `{#in-a-code-span}`\n\n" +
	"## Two words {#two words}\n\n" +
	"Text with {#not-a-heading} braces, and at the end {#not-one}\n"

// A heading's explicit id is its anchor. The block holds the words a reader
// sees, and every translation writes the id as the source spells it, so a
// link to the heading reaches it in every language.
func TestHeadingID(t *testing.T) {
	assert.Equal(t, headingIDs, roundtripWithSkeleton(t, headingIDs), "the source writes back byte for byte")

	var headings []string
	for _, b := range readBlocks(t, headingIDs) {
		if b.Type == "heading" {
			headings = append(headings, b.SourceText())
		} else {
			assert.Equal(t, "Text with {#not-a-heading} braces, and at the end {#not-one}", b.SourceText())
		}
	}
	assert.Equal(t, []string{
		"Title", "Parity is not conformance", "The --force flag", "Setext heading", "No id here",
		"{#only-an-id}", "{#in-a-code-span}", "Two words {#two words}",
	}, headings)

	fr := model.LocaleID("fr")
	out := roundtripTranslated(t, headingIDs, fr, func(blocks []*model.Block) {
		for _, b := range blocks {
			switch b.SourceText() {
			case "Parity is not conformance":
				b.SetTargetText(fr, "La parité n'est pas la conformité")
			case "Setext heading":
				b.SetTargetText(fr, "Titre souligné")
			case "No id here":
				b.SetTargetText(fr, "Aucun identifiant")
			}
		}
	})
	assert.Contains(t, out, "## La parité n'est pas la conformité {#parity-is-not-conformance}\n")
	assert.Contains(t, out, "Titre souligné {#setext}\n---\n")
	assert.Contains(t, out, "## Aucun identifiant\n")
}

// The names under a heading are built from its words, without the id.
func TestHeadingIDIsNotInANameUnderIt(t *testing.T) {
	names := func(src string) (out []string) {
		for _, b := range readBlocks(t, src) {
			out = append(out, b.Name)
		}
		return out
	}
	assert.Equal(t, names("## Install\n\nRun it.\n"), names("## Install {#install}\n\nRun it.\n"))
}

func TestHeadingIDsOff(t *testing.T) {
	off := func(c *markdown.Config) {
		require.NoError(t, c.ApplyMap(map[string]any{"heading_ids": false}))
	}
	blocks := readBlocksWithConfig(t, headingIDs, off)
	assert.Equal(t, "Parity is not conformance {#parity-is-not-conformance}", blocks[1].SourceText())
	assert.Equal(t, headingIDs, roundtripWithSkeletonConfig(t, headingIDs, off))
}

// A write without the original file, such as a conversion, has no skeleton and
// keeps the id too.
func TestHeadingIDWithoutTheOriginal(t *testing.T) {
	const src = "## Install {#install}\n\nRun it.\n"
	assert.Equal(t, src, roundtrip(t, src))
}
