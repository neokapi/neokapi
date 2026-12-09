package html_test

import (
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Inline markup that declares a language or a role becomes span facts on the
// block, over the words it wraps.
func TestReader_RecordsSpanFactsFromInlineMarkup(t *testing.T) {
	parts := readHTML(t, `<html lang="en"><body><p>He said <span lang="fr">je ne sais quoi</span>, <q>hello</q>, <cite>Moby-Dick</cite> and <code>x=1</code> <i lang="la">ad hoc</i>.</p></body></html>`)
	var block *model.Block
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok && p.Type == model.PartBlock {
			block = b
		}
	}
	require.NotNil(t, block)
	runs := block.SourceRuns()
	languages := map[string]string{}
	roles := map[string]model.SpanRole{}
	for _, f := range block.SpanFacts() {
		if f.Language != "" {
			languages[f.Text(runs)] = f.Language
		} else {
			roles[f.Text(runs)] = f.Role
		}
	}
	assert.Equal(t, map[string]string{"je ne sais quoi": "fr", "ad hoc": "la"}, languages)
	assert.Equal(t, map[string]model.SpanRole{
		"hello": model.SpanRoleQuotation, "Moby-Dick": model.SpanRoleCitation, "x=1": model.SpanRoleCode,
	}, roles)
}

// A block whose markup declares nothing carries no span facts.
func TestReader_NoSpanFactsWithoutMarkup(t *testing.T) {
	for _, p := range readHTML(t, `<p>Plain <b>bold</b> text.</p>`) {
		if b, ok := p.Resource.(*model.Block); ok {
			assert.Empty(t, b.SpanFacts())
		}
	}
}
