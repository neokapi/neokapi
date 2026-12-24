package passage

import (
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// FindWords says where runs say words: the occurrence asked for, counting from
// 1, and the first for zero. Inline codes have no text, so words match across
// them. Each form of a plural or a select is searched, the default form first,
// and a span inside a form names it.
func FindWords(runs []model.Run, words string, occurrence int) Words {
	spans := wordSpans(runs, words)
	out := Words{Count: len(spans)}
	if n := max(occurrence, 1); n <= len(spans) {
		out.Found, out.Span = true, &spans[n-1]
	}
	return out
}

// WordsAt is the inverse of FindWords: the words span covers in runs, and
// which occurrence of them it is, zero when they are said once. It reports
// false for a span that covers no text of its own, such as a whole block or a
// whole form: the block is the address then.
func WordsAt(runs []model.Run, span model.Anchor) (words string, occurrence int, ok bool) {
	if span.Kind != model.AnchorRange {
		return "", 0, false
	}
	if words = span.TextIn(runs); words == "" {
		return "", 0, false
	}
	spans := wordSpans(runs, words)
	i := slices.IndexFunc(spans, func(s model.Anchor) bool { return sameText(runs, s, span) })
	if i < 0 {
		return "", 0, false
	}
	if len(spans) == 1 {
		return words, 0, true
	}
	return words, i + 1, true
}

// wordSpans is every place runs say words, in reading order.
func wordSpans(runs []model.Run, words string) []model.Anchor {
	if words == "" {
		return nil
	}
	var out []model.Anchor
	for _, r := range model.FormReadings(runs) {
		for from := 0; ; {
			i := strings.Index(r.Text[from:], words)
			if i < 0 {
				break
			}
			start := from + i
			from = start + len(words)
			a := r.Anchor(start, from)
			// The readings of the forms share the text around the plural.
			if !slices.ContainsFunc(out, func(o model.Anchor) bool { return sameText(runs, o, a) }) {
				out = append(out, a)
			}
		}
	}
	return out
}

// sameText reports whether two anchors cover the same text of runs. A position
// at the end of one run and one at the start of the next bound the same text.
func sameText(runs []model.Run, a, b model.Anchor) bool {
	if a.Kind != b.Kind || a.Key != b.Key || !slices.Equal(a.Path, b.Path) {
		return false
	}
	if a.Kind != model.AnchorRange {
		return true
	}
	seq, ok := model.ResolveRunPath(runs, a.Path)
	if !ok {
		return false
	}
	as, ae := a.ByteSpan(seq)
	bs, be := b.ByteSpan(seq)
	return as == bs && ae == be
}
