package check

import (
	"slices"
	"strings"
	"unicode"
)

// A rule on a word finds the forms it lists. The parse of an English text also
// finds a form that nobody listed: a word with the same base form. ParsedForms
// finds them for many words at once.

// ParsedForms finds the forms of words and phrases in the parse of a text.
type ParsedForms struct {
	phrases [][]string
	// byStem has each piece of a phrase that can take another form, by the letters
	// that its forms begin with.
	byStem map[string][]phrasePiece
}

// phrasePiece is a piece of a phrase, by their numbers.
type phrasePiece struct{ phrase, piece int }

// ParsedForm is a place in a text with a form of a phrase.
type ParsedForm struct {
	// Phrase is the number of the phrase.
	Phrase int
	// Start and End are byte offsets into [GrammarText.Text], End exclusive.
	Start, End int
	// Ending is the regular ending of the form, or empty for another one, such as
	// "children".
	Ending EnglishEnding
	// tag is the parser's tag of the word that has the form.
	tag string
}

// HasPartOfSpeech reports whether the form has a part of speech in the text
// ([ComparedPartOfSpeech]).
func (f ParsedForm) HasPartOfSpeech(pos string) bool { return hasPartOfSpeech(f.tag, pos) }

const (
	// shortestStem is the length of the shortest beginning of a word whose forms are
	// looked for: "us" for "use".
	shortestStem = 2
	// longestEnding is the number of letters that a form can have more than the
	// word: "stopping" for "stop".
	longestEnding = 4
	// changedLetters are the last letters that a form can have in another way:
	// "using", "companies", "built", "leaves".
	changedLetters = "eydf"
)

// NewParsedForms returns the search for the forms of phrases. In a phrase of
// several words, one word takes the form: "signs up", "content engines".
//
// A form begins as the word does, so "companies" is found for "company", and
// "bought" is not found for "buy".
func NewParsedForms(phrases []string) *ParsedForms {
	x := &ParsedForms{byStem: map[string][]phrasePiece{}}
	for n, phrase := range phrases {
		pieces := slices.Collect(textPieces(strings.ToLower(phrase)))
		x.phrases = append(x.phrases, pieces)
		for i, piece := range pieces {
			stem := piece
			if strings.ContainsAny(piece[len(piece)-1:], changedLetters) {
				stem = piece[:len(piece)-1]
			}
			if len(stem) >= shortestStem && !strings.ContainsFunc(piece, func(r rune) bool { return !unicode.IsLetter(r) }) {
				x.byStem[stem] = append(x.byStem[stem], phrasePiece{n, i})
			}
		}
	}
	return x
}

// textPiece is a piece of a text (textPieces) with the word of the parse that it
// is in.
type textPiece struct {
	text, lemma string
	start, end  int
	tag         string
}

// Candidates returns each place whose spelling fits a form of a phrase. A text
// with none needs no parse, because Find looks only at these places.
func (x *ParsedForms) Candidates(t *GrammarText) []ParsedForm {
	return x.find(piecesOf(t.Text, 0), func(textPiece, string) bool { return true })
}

// Find returns each place with a form of a phrase, in the order of the text. A
// place with the phrase itself is not one of them. The words fit the text
// ([GrammarText.Check]).
func (x *ParsedForms) Find(t *GrammarText, words []GrammarWord) []ParsedForm {
	var pieces []textPiece
	for _, w := range words {
		own := piecesOf(t.Text[w.Start:w.End], w.Start)
		lemmas := slices.Collect(textPieces(strings.ToLower(w.Lemma)))
		for i := range own {
			own[i].tag, own[i].lemma = w.Tag, own[i].text
			switch {
			case len(lemmas) == len(own):
				own[i].lemma = lemmas[i]
			case i == len(own)-1 && len(lemmas) > 0:
				own[i].lemma = lemmas[len(lemmas)-1]
			}
		}
		pieces = append(pieces, own...)
	}
	return x.find(pieces, isFormOf)
}

// isFormOf reports whether a word of a parse is a form of base. A name is none.
//
// The parser gives a few verbs a wrong base form, such as "implemente" for
// "implementing", so a verb with a regular ending of base is a form too.
func isFormOf(p textPiece, base string) bool {
	switch p.tag {
	case "NOUN", "VERB", "ADJ", "ADV":
		return p.lemma == base || p.tag == "VERB" && regularEnding(p.text, base) != ""
	}
	return false
}

// regularEnding is the ending of form when it is a regular form of the word base.
func regularEnding(form, base string) EnglishEnding {
	for _, f := range RegularForms(base) {
		if f.Form == form {
			return f.Ending
		}
	}
	return ""
}

func (x *ParsedForms) find(pieces []textPiece, isForm func(p textPiece, base string) bool) []ParsedForm {
	var out []ParsedForm
	for i, p := range pieces {
		for end := range p.text {
			if end < shortestStem || len(p.text)-end > longestEnding+1 {
				continue
			}
			for _, at := range x.byStem[p.text[:end]] {
				phrase := x.phrases[at.phrase]
				from := i - at.piece
				if from < 0 || from+len(phrase) > len(pieces) || p.text == phrase[at.piece] || len(p.text) > len(phrase[at.piece])+longestEnding {
					continue
				}
				same := true
				for k, piece := range phrase {
					same = same && (k == at.piece || pieces[from+k].text == piece)
				}
				if same && isForm(p, phrase[at.piece]) {
					out = append(out, ParsedForm{
						Phrase: at.phrase, Start: pieces[from].start, End: pieces[from+len(phrase)-1].end,
						Ending: regularEnding(p.text, phrase[at.piece]), tag: p.tag,
					})
				}
			}
		}
	}
	return out
}

// piecesOf splits text into its pieces, in lower case. offset is where the text
// starts.
func piecesOf(text string, offset int) []textPiece {
	var out []textPiece
	at := 0
	for piece := range textPieces(text) {
		start := at + strings.Index(text[at:], piece)
		at = start + len(piece)
		out = append(out, textPiece{text: strings.ToLower(piece), start: offset + start, end: offset + at})
	}
	return out
}
