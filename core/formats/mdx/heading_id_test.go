package mdx

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// A heading's explicit id is its anchor. The block holds the words a reader
// sees, and every translation writes the id as the source spells it, so a
// link to the heading reaches it in every language.
func TestHeadingIDStaysInTheSkeleton(t *testing.T) {
	src := []byte("# Title\n\n" +
		"## Parity is not conformance {#parity-is-not-conformance}\n\n" +
		"### The `--force` flag   {#force}\n\n" +
		"## No id here\n\n" +
		"## {#only-an-id}\n\n" +
		"Text with {#not-a-heading} braces.\n")
	parts, store := readParts(t, src)

	texts := map[string]*model.Block{}
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok && p.Type == model.PartBlock {
			texts[b.SourceText()] = b
		}
	}
	require.Contains(t, texts, "Parity is not conformance")
	require.Contains(t, texts, "No id here")
	var flag *model.Block
	for text, b := range texts {
		assert.NotContains(t, text, "{#parity", "the id is no part of the heading's text")
		if b.Type == "heading" && b.Properties["level"] == "3" {
			flag = b
		}
	}
	require.NotNil(t, flag)
	assert.NotContains(t, flag.SourceText(), "{#force}")

	assert.Equal(t, string(src), string(writeParts(t, parts, store, "")), "the source writes back byte for byte")

	parts, store = readParts(t, src)
	texts = map[string]*model.Block{}
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok && p.Type == model.PartBlock {
			texts[b.SourceText()] = b
		}
	}
	fr := model.LocaleID("fr")
	texts["Parity is not conformance"].SetTargetText(fr, "La parité n'est pas la conformité")
	texts["No id here"].SetTargetText(fr, "Aucun identifiant")
	out := string(writeParts(t, parts, store, fr))
	assert.Contains(t, out, "## La parité n'est pas la conformité {#parity-is-not-conformance}\n")
	assert.Contains(t, out, "## Aucun identifiant\n")
	assert.Contains(t, out, "{#force}\n")
	assert.Contains(t, out, "## {#only-an-id}\n")
}
