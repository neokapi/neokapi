package testutil

import "github.com/neokapi/neokapi/core/model"

// SpanFacts lists the span facts of a block as "words: fr" for a language and
// "words: code" for a role, in the order model.Block.SpanFacts gives them.
func SpanFacts(b *model.Block) []string {
	var out []string
	for _, f := range b.SpanFacts() {
		value := f.Language
		if value == "" {
			value = string(f.Role)
		}
		out = append(out, f.Text(b.SourceRuns())+": "+value)
	}
	return out
}
