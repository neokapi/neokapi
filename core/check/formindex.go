package check

import (
	"cmp"
	"hash/maphash"
	"iter"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// FormIndex tells which of many terms can occur in a text, so that a caller
// scanning many texts for the same terms runs FindTermFormsIn for those alone.
//
// It holds one anchor of each surface form (anchorsOf), a piece that every text the
// form occurs in has. That is the anchor the fewest forms of the index share: terms
// often begin with the same word. Anchors are compared by their hash. Two pieces
// with one hash name a term too many, which FindTermFormsIn then does not find.
type FormIndex struct {
	// anchors is in order of hash. It takes eight bytes a form.
	anchors []formAnchor
	// unanchored lists the terms that can occur in any text.
	unanchored []int32
}

type formAnchor struct {
	hash uint32
	term int32
}

var anchorSeed = maphash.MakeSeed()

func anchorHash(piece string) uint32 { return uint32(maphash.String(anchorSeed, piece)) }

// NewFormIndex indexes terms, each given as its surface forms.
func NewFormIndex(terms iter.Seq[[]string]) *FormIndex {
	type form struct {
		term    int32
		anchors []uint32
	}
	x := &FormIndex{}
	var forms []form
	shared := map[uint32]int{}
	term := int32(0)
	for surfaces := range terms {
		for _, surface := range surfaces {
			if strings.TrimSpace(surface) == "" {
				continue
			}
			anchors := anchorsOf(surface)
			if len(anchors) == 0 {
				x.unanchored = append(x.unanchored, term)
				continue
			}
			f := form{term: term}
			for _, piece := range anchors {
				hash := anchorHash(piece)
				f.anchors = append(f.anchors, hash)
				shared[hash]++
			}
			forms = append(forms, f)
		}
		term++
	}
	x.anchors = make([]formAnchor, len(forms))
	for i, f := range forms {
		rarest := slices.MinFunc(f.anchors, func(a, b uint32) int { return cmp.Compare(shared[a], shared[b]) })
		x.anchors[i] = formAnchor{rarest, f.term}
	}
	slices.SortFunc(x.anchors, func(a, b formAnchor) int {
		return cmp.Or(cmp.Compare(a.hash, b.hash), cmp.Compare(a.term, b.term))
	})
	return x
}

// Candidates returns the terms that can occur in p, in either casing, by their
// position in the index and in that order. FindTermFormsIn finds no other.
func (x *FormIndex) Candidates(p *PreparedText) []int {
	if p == nil {
		return nil
	}
	var possible []int
	for _, term := range x.unanchored {
		possible = append(possible, int(term))
	}
	for piece := range textPieces(p.folded) {
		hash := anchorHash(piece)
		at, _ := slices.BinarySearchFunc(x.anchors, hash, func(a formAnchor, hash uint32) int { return cmp.Compare(a.hash, hash) })
		for ; at < len(x.anchors) && x.anchors[at].hash == hash; at++ {
			possible = append(possible, int(x.anchors[at].term))
		}
	}
	slices.Sort(possible)
	return slices.Compact(possible)
}

// anchorsOf lists pieces (textPieces) that every folded text has in which form
// occurs: of each word of the form, the leading run of word characters, or the first
// character when that is no word character.
//
// A word of a match that starts with a word character starts where a word of the
// text does: the form's first word by TermMatcher.boundariesHold, the others because
// white space comes before them. That word of the text is the leading run exactly,
// since what follows the run in a match is a character of the form that is no word
// character, the white space before the next word, or a boundary. A match in the
// form's own casing is a match in the folded text too, because folding goes
// character by character and leaves word characters and white space what they are.
//
// A form that is not valid UTF-8 has none: its bytes can be a part of one character
// of the text.
func anchorsOf(form string) []string {
	if !utf8.ValidString(form) {
		return nil
	}
	var anchors []string
	for word := range strings.FieldsSeq(strings.ToLower(form)) {
		for piece := range textPieces(word) {
			anchors = append(anchors, piece)
			break
		}
	}
	return anchors
}

// textPieces yields each run of word characters in text, and each other character
// that is no white space.
func textPieces(text string) iter.Seq[string] {
	return func(yield func(string) bool) {
		run := -1
		for i := 0; i < len(text); {
			r, size := utf8.DecodeRuneInString(text[i:])
			if wordRune(r) {
				if run < 0 {
					run = i
				}
				i += size
				continue
			}
			if run >= 0 && !yield(text[run:i]) {
				return
			}
			run = -1
			if !unicode.IsSpace(r) && !yield(text[i:i+size]) {
				return
			}
			i += size
		}
		if run >= 0 {
			yield(text[run:])
		}
	}
}
