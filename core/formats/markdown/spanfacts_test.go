package markdown_test

import (
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
)

func spanFactsOf(t *testing.T, input string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, p := range readParts(t, input) {
		b, ok := p.Resource.(*model.Block)
		if !ok || p.Type != model.PartBlock {
			continue
		}
		runs := b.SourceRuns()
		for _, f := range b.SpanFacts() {
			v := f.Language
			if v == "" {
				v = string(f.Role)
			}
			out[f.Text(runs)] = v
		}
	}
	return out
}

// Inline code plays the role of code, and inline HTML records the language
// and the role it records in an HTML file.
func TestReader_RecordsSpanFacts(t *testing.T) {
	got := spanFactsOf(t, "Run `kapi check`, read <span lang=\"fr\">je ne sais quoi</span> and <cite>Moby-Dick</cite>.\n")
	assert.Equal(t, map[string]string{"kapi check": "code", "je ne sais quoi": "fr", "Moby-Dick": "citation"}, got)
}

func TestReader_NoSpanFactsWithoutMarkup(t *testing.T) {
	assert.Empty(t, spanFactsOf(t, "Plain *emphasis* and **strong** text.\n"))
}
