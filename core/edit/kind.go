package edit

import "iter"

// Kind says how a source has changed against the source an answer was
// approved for. It is what a match score was always a proxy for, and a bad one.
//
// A percentage measures how many characters moved. What decides whether an
// approved translation still stands is whether the WORDS moved, and the two
// come apart exactly where it matters most:
//
//	"Click the button below when you're ready …"  →  the same with "not"   95%
//	"Get started"                                 →  "Get started."        91%
//
// The first inverts an instruction and the second adds a full stop.
//
// Ranked by score, the inversion looks like the better match, and a fill floor
// between them fills the dangerous one and refuses the harmless one. A period
// is 8% of a button label and under 2% of a sentence.
//
// Adding "not" is substantive in a two-word string and in a paragraph; a full
// stop is cosmetic in both.
type Kind string

const (
	// None: the sources are identical.
	None Kind = "none"
	// Cosmetic: the same words in the same order, differing only in
	// punctuation, case, spacing or the shape of a quote or dash. An approved
	// translation still stands; at most it needs the same cosmetic touch.
	Cosmetic Kind = "cosmetic"
	// Substantive: a word was added, removed, or changed. An approved
	// translation may no longer be a translation of this, and nothing about the
	// size of the change makes that safer.
	Substantive Kind = "substantive"
)

// SafeToFill reports whether an answer approved for the prior source can be
// written as this source's target.
//
// Only when the words have not moved. This is the whole point of classifying
// rather than scoring: it does not soften with length.
func (k Kind) SafeToFill() bool { return k == None || k == Cosmetic }

// Classify compares the source an answer was approved for against the
// source in hand. For an answer a decision blessed, that source is the text
// of the authoritative edition at the basis revision the decision and the
// translation's derivation name (model.Derivation.Rev). The record absorber
// recovers that text by the revision and pairs the answer with it in the
// content memory, so it is the prior a content-memory lookup hands here.
func Classify(prior, current string) Kind {
	if prior == current {
		return None
	}
	if wordsEqual(prior, current) {
		return Cosmetic
	}
	return Substantive
}

// wordsEqual reports whether two texts carry the same words in the same order.
//
// A word is a maximal run of letters and digits, with hyphens and apostrophes
// dropped INSIDE it so "set-up" and "setup" are one word either way and
// "don't" and "don’t" are the same word. Everything between words is a
// separator and is not compared: spaces, punctuation, quote marks of any shape.
//
// The word boundary is what keeps this honest. Stripping punctuation without it
// would make "not able" and "notable" the same text, which is a meaning change
// wearing a cosmetic disguise, the exact failure this function exists to catch.
func wordsEqual(a, b string) bool {
	wa, wb := words(a), words(b)
	if len(wa) != len(wb) {
		return false
	}
	for i := range wa {
		if wa[i] != wb[i] {
			return false
		}
	}
	return true
}

// Words yields the comparable words of a text: NFC-normalised, case-folded,
// with intra-word hyphens and apostrophes removed. A placeholder (see
// Placeholders) is not a word and is not yielded.
//
// Exported so a caller deciding whether a rule applies to a text uses the same
// notion of "word" the classifier does. A second tokenizer would eventually
// disagree with this one, and the disagreement would be a term rule silently
// dropped from a prompt.
func Words(s string) iter.Seq[string] {
	return func(yield func(string) bool) {
		for _, t := range tokenize(s) {
			if t.word && !t.placeholder && !yield(t.key) {
				return
			}
		}
	}
}
