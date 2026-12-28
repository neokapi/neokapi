package profile

import (
	"html"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// A block's text (model.RunsText) gives every inline code zero width, which is
// what a reader sees of `<b>`. Some readers also keep a character reference
// (`&amp;`, `&nbsp;`) as an inline code, and the page shows it as a character.
// A line break and a tab are codes as well. In the zero-width text
// `utilize&amp;more` and `utilize<br>more` both read as "utilizemore".
//
// SearchText is the text a term is looked for in: each character reference
// stands for the character it spells, a line break, a tab and a no-break hyphen
// for theirs (model.SeparatorText), and every other code keeps its zero width.
// A hit is mapped back to offsets of the block's text, so its anchor and fix
// span come from the block's own runs.

// codeText returns the text that an inline code stands for in a search, and
// whether it stands for any: the characters of a character reference, or the
// character of a line break, a tab or a no-break hyphen. A reference the decoder
// does not know still ends a word on the page, so it stands for a space. The code
// type does not mark a reference: each reader gives one a type of its own.
func codeText(r model.Run) (string, bool) {
	if r.Ph != nil {
		if _, ok := model.ReferenceText(r.Ph); ok {
			if spelled := html.UnescapeString(r.Ph.Data); spelled != r.Ph.Data {
				return spelled, true
			}
			return " ", true
		}
	}
	return model.SeparatorText(r)
}

// SearchText is the text a term is looked for in, for a block's text and the
// runs it flattens from.
type SearchText struct {
	// Text is the text searched.
	Text string
	// back maps each byte offset of Text, its end included, to the offset in
	// the block's text it stands for; nil when Text is the block's text.
	back []int
	// ref marks the bytes of Text an inline code stands for.
	ref []bool
}

// NewSearchText returns the search text for text, which runs flatten to. When
// no inline code of the runs stands for text, or the runs do not flatten to
// text, the search text is text itself.
func NewSearchText(text string, runs []model.Run) SearchText {
	if !hasCodeText(runs) {
		return SearchText{Text: text}
	}
	s := SearchText{}
	var b strings.Builder
	b.Grow(len(text) + 8)
	s.write(&b, runs)
	if model.RunsText(runs) != text {
		return SearchText{Text: text}
	}
	s.back = append(s.back, len(text))
	s.Text = b.String()
	return s
}

// SearchTextOf returns the search text of the text that runs flatten to
// (model.RunsText), for a caller that has the runs of a block.
func SearchTextOf(runs []model.Run) SearchText {
	return NewSearchText(model.RunsText(runs), runs)
}

// ToText maps an offset of the search text to the offset in the block's text
// it stands for.
func (s SearchText) ToText(i int) int {
	if s.back == nil {
		return i
	}
	if i < 0 {
		return 0
	}
	if i >= len(s.back) {
		return s.back[len(s.back)-1]
	}
	return s.back[i]
}

// SpelledAtEdge reports whether a character reference spells the first or the
// last byte of the hit [start, end) of the search text. Such a hit has no span
// of the block's text that holds all of it: the block's text holds the words
// beside the reference, and the reference is a code.
func (s SearchText) SpelledAtEdge(start, end int) bool {
	if s.ref == nil || end <= start {
		return false
	}
	return s.ref[start] || s.ref[end-1]
}

// write writes the search text of runs to b, recording for each byte written
// the offset in the block's text it stands for and whether a reference spells
// it. A plural or a select is read in its default branch, as model.RunsText
// reads it.
func (s *SearchText) write(b *strings.Builder, runs []model.Run) {
	textAt := 0
	var walk func(runs []model.Run)
	walk = func(runs []model.Run) {
		for _, r := range runs {
			switch r.Kind() {
			case model.RunKindText:
				for i := range len(r.Text.Text) {
					s.back = append(s.back, textAt+i)
					s.ref = append(s.ref, false)
				}
				b.WriteString(r.Text.Text)
				textAt += len(r.Text.Text)
			case model.RunKindPh, model.RunKindPcOpen:
				spelled, ok := codeText(r)
				if !ok {
					continue
				}
				for range len(spelled) {
					s.back = append(s.back, textAt)
					s.ref = append(s.ref, true)
				}
				b.WriteString(spelled)
			case model.RunKindPlural:
				walk(r.Plural.DefaultForm())
			case model.RunKindSelect:
				walk(r.Select.DefaultCase())
			case model.RunKindPcClose, model.RunKindSub:
				// No text to search: codeText is false for both.
			}
		}
	}
	walk(runs)
}

// hasCodeText reports whether runs have an inline code that stands for text.
func hasCodeText(runs []model.Run) bool {
	for _, r := range runs {
		switch r.Kind() {
		case model.RunKindPh, model.RunKindPcOpen:
			if _, ok := codeText(r); ok {
				return true
			}
		case model.RunKindPlural:
			for _, form := range r.Plural.Forms {
				if hasCodeText(form) {
					return true
				}
			}
		case model.RunKindSelect:
			for _, form := range r.Select.Cases {
				if hasCodeText(form) {
					return true
				}
			}
		case model.RunKindText, model.RunKindPcClose, model.RunKindSub:
			// codeText is false for each.
		}
	}
	return false
}

// MatchTermRulesInRuns returns every hit under the rule sets in a block's text
// and the runs it flattens from. A term is looked for in the SearchText, so a
// character reference, a line break or a tab beside a word ends it as the page
// shows, and each hit's offsets index text. A hit whose first or last character a reference spells
// carries Spelled, the words as the page shows them. A rule's scope reads the
// inline code spans the runs declare (ScopedText).
//
// It and [MatchTermRulesInText] are the one definition of what it means for
// content to use a term rule. Every surface that matches term rules reaches
// one of them: `kapi check`, the overlays, the scoring and rewrite tools, the
// blast radius, so a word is a hit for every such gate or for none.
func MatchTermRulesInRuns(sets []TermRuleSet, text string, runs []model.Run) []VocabHit {
	return matchSearchText(sets, NewSearchText(text, runs), NewScopedText(text, runs))
}

// MatchTermRulesInText is [MatchTermRulesInRuns] for a caller that holds text
// and no runs: a text a person or an agent submits, a model's output. The text
// is read as `kapi check` reads a block of one text run, so `&amp;` written in
// it is five characters and no character reference spells a word.
func MatchTermRulesInText(sets []TermRuleSet, text string) []VocabHit {
	return matchSearchText(sets, SearchText{Text: text}, NewScopedText(text, nil))
}

// matchSearchText matches the rule sets in the search text and maps each hit
// back to the text it was built from. scoped reads the text the search text
// was built from, so a position is mapped back before it is asked about.
func matchSearchText(sets []TermRuleSet, search SearchText, scoped *ScopedText) []VocabHit {
	hits := matchTermRules(sets, search.Text, func(scope string, pos int) bool {
		return scoped.Applies(scope, search.ToText(pos))
	})
	if search.back == nil {
		return hits
	}
	for i, h := range hits {
		if search.SpelledAtEdge(h.Start, h.End) {
			hits[i].Spelled = search.Text[h.Start:h.End]
		}
		hits[i].Start, hits[i].End = search.ToText(h.Start), search.ToText(h.End)
	}
	return hits
}
