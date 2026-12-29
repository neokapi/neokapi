package check

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

// MetaSpelled is the metadata key that marks a finding whose words a
// character reference spells an edge of. Its words are quoted as the page shows
// them and no span of the block's text holds them, so it gets no fix: a
// replacement found by its text could land on another use of the words, or be
// refused as ambiguous with the rest of the change set.
const MetaSpelled = "spelled"

// MetaAsWritten is the metadata key that marks a finding whose words are in
// capitals and whose replacement is written as the rule has it all the same:
// the rule lists the words in capitals, as an acronym ("TM"), or the
// replacement is a name to keep as it is.
const MetaAsWritten = "as_written"

// Fix is the replace_text that applies a finding's replacement
// (Metadata["replacement"]) to the edition at names, guarded by rev, the
// revision the check read. runs are the edition's runs as the check read them.
//
// The finding's run range names the words when at is the block's own edition.
// Otherwise the quoted text does, which the change service refuses as
// ambiguous when it occurs more than once.
//
// A replacement is plain text, so it keeps an inline code only at either end
// of the words. Fix returns nil where a replacement would delete a link, a
// bold span or a placeholder among the words, for words in a code span
// (model.TypeInlineCode) or a URL (URLSpans), for a finding with no
// replacement, for words nothing locates, and for a finding marked
// MetaSpelled. A lower-case replacement takes the capitals of the words
// (KeepCapitals), in the language of the edition. source is the language of
// the block's own edition.
func Fix(f Finding, runs []model.Run, at change.Ref, rev string, source model.LocaleID) *change.Op {
	replacement := ""
	if f.Metadata != nil {
		replacement = f.Metadata["replacement"]
	}
	if replacement == "" || rev == "" || f.Metadata[MetaSpelled] != "" || f.Metadata[MetaPartOfSpeechUnchecked] != "" {
		return nil
	}
	lang := source
	if !at.Edition.IsZero() {
		lang = at.Edition.Locale
	}
	asWritten := f.Metadata[MetaAsWritten] != ""
	var sel change.Selection
	switch {
	case at.Edition.IsZero() && f.Position.Kind == model.AnchorRange && f.Position.Start != f.Position.End:
		seq, ok := model.ResolveRunPath(runs, f.Position.Path)
		if !ok || !f.Position.InBounds(seq) {
			return nil
		}
		start, end := ownOffset(seq, f.Position.Start), ownOffset(seq, f.Position.End)
		if codeInside(seq, start, end) || inInlineCode(seq, start, end) {
			return nil
		}
		text := model.SequenceText(seq)
		from, to := byteOffset(text, start), byteOffset(text, end)
		if InURL(text, from, to) {
			return nil
		}
		replacement = KeepCapitals(text[from:to], replacement, lang, SentenceStart(text, from), asWritten)
		sel = change.Selection{Path: f.Position.Path, Range: &change.Span{Start: f.Position.Start, End: f.Position.End}}
	case f.OriginalText != "":
		if !foundInTextAlone(runs, f.OriginalText) {
			return nil
		}
		find := f.OriginalText
		replacement = KeepCapitals(find, replacement, lang, false, asWritten)
		sel = change.Selection{Find: &find}
	default:
		return nil
	}
	return &change.Op{
		Kind:    change.KindReplaceText,
		At:      at,
		IfMatch: rev,
		Body:    &change.ReplaceText{Edits: []change.TextEdit{{Selection: sel, Text: replacement}}},
	}
}

// MessageWithAdvice is message for a surface with no room for a suggestion of
// its own. It adds the suggestion of a finding whose metadata holds a term and
// no replacement: a use of a form the rule gives no matching form for
// (profile.TermRule.ReplacementFor). A replacement is shown by itself.
func MessageWithAdvice(message, suggestion string, metadata map[string]string) string {
	if suggestion == "" || metadata["term"] == "" || metadata["replacement"] != "" {
		return message
	}
	return message + ". " + suggestion
}

// KeepCapitals is replacement as it replaces words in a text written in lang.
//
// Words in capitals give a lower-case replacement in capitals, so "UTILIZE"
// with "use" becomes "USE" (AllCapitals). asWritten is set for words that the
// rule itself lists in capitals, and for a replacement that is a name to keep
// (MetaAsWritten): these get the replacement in its own letters.
//
// A lower-case replacement takes an initial capital when the words begin a
// sentence (atSentence) or their first word is Title-case, so "E-mail" with
// "email" becomes "Email".
//
// Otherwise the replacement lands as written: a replacement with a capital of
// its own ("iPhone", "macOS"), and words that differ from it only in case
// ("Kapi" for "kapi"). So do words that start with an acronym ("URL address")
// or have a capital in a later word ("Kapi CLI"), whose capitals belong to a
// name rather than to the sentence.
func KeepCapitals(words, replacement string, lang model.LocaleID, atSentence, asWritten bool) string {
	r, size := utf8.DecodeRuneInString(replacement)
	w, _ := utf8.DecodeRuneInString(words)
	switch {
	case !unicode.IsLower(r), !unicode.IsUpper(w),
		hasUpper(replacement[size:]), strings.EqualFold(words, replacement):
		return replacement
	}
	if AllCapitals(words) && !asWritten {
		return upper(replacement, lang)
	}
	first, rest, _ := strings.Cut(words, " ")
	if isAcronym(first) || hasUpper(rest) || !atSentence && !titleCase(first) {
		return replacement
	}
	return upper(string(r), lang) + replacement[size:]
}

// upper is s in capitals by the rules of lang: "STRASSE" for "straße", and
// "İ" for "i" in Turkish. A language nobody has given has the rules most
// languages share.
func upper(s string, lang model.LocaleID) string {
	return cases.Upper(language.Make(string(lang))).String(s)
}

// AllCapitals reports whether words are written in capitals: two letters or
// more, and none in lower case. "ß" counts as a capital, because words in
// capitals keep it ("STRAßE").
func AllCapitals(words string) bool {
	capitals := 0
	for _, r := range words {
		switch {
		case unicode.IsUpper(r), r == 'ß':
			capitals++
		case unicode.IsLower(r):
			return false
		}
	}
	return capitals > 1
}

// SentenceStart reports whether byte offset pos of text begins a sentence:
// nothing but space before it, or a full stop, question mark, exclamation
// mark, colon or line break before the space.
func SentenceStart(text string, pos int) bool {
	before := strings.TrimRight(text[:pos], " \t")
	if before == "" {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(before)
	return strings.ContainsRune(".!?:\n", r)
}

// titleCase reports whether word is one capital followed by no other.
func titleCase(word string) bool {
	r, size := utf8.DecodeRuneInString(word)
	return unicode.IsUpper(r) && !hasUpper(word[size:])
}

// isAcronym reports whether word holds two letters or more, every one a
// capital, such as "URL".
func isAcronym(word string) bool {
	letters := 0
	for _, r := range word {
		if !unicode.IsLetter(r) {
			continue
		}
		if !unicode.IsUpper(r) {
			return false
		}
		letters++
	}
	return letters > 1
}

// hasUpper reports whether s holds a capital.
func hasUpper(s string) bool { return strings.ContainsFunc(s, unicode.IsUpper) }

// byteOffset is the byte offset of the code point at index n of text.
func byteOffset(text string, n int) int {
	for i := range text {
		if n == 0 {
			return i
		}
		n--
	}
	return len(text)
}

// ownOffset is the code-point offset of p into the text seq holds itself
// (model.SequenceText), in which every run but a text run has zero width.
func ownOffset(seq []model.Run, p model.RunPos) int {
	n := 0
	for i := 0; i < p.Run && i < len(seq); i++ {
		if seq[i].Text != nil {
			n += utf8.RuneCountInString(seq[i].Text.Text)
		}
	}
	if p.Run < len(seq) && seq[p.Run].Text != nil {
		n += p.Offset
	}
	return n
}

// codeInside reports whether a run with no text of its own (an inline code, a
// plural or a select) sits strictly inside [start, end) of seq's own text,
// where a replacement of that text deletes it. One at either end stays beside
// the replacement.
func codeInside(seq []model.Run, start, end int) bool {
	at := 0
	for _, r := range seq {
		if r.Text != nil {
			at += utf8.RuneCountInString(r.Text.Text)
			continue
		}
		if at > start && at < end {
			return true
		}
	}
	return false
}

// inInlineCode reports whether [start, end) of seq's own text lies inside an
// inline code span: a paired code of type model.TypeInlineCode that opens at
// or before start and closes at or after end.
func inInlineCode(seq []model.Run, start, end int) bool {
	at := 0
	open := map[string]int{}
	for _, r := range seq {
		switch {
		case r.Text != nil:
			at += utf8.RuneCountInString(r.Text.Text)
		case r.PcOpen != nil && r.PcOpen.Type == model.TypeInlineCode:
			open[r.PcOpen.ID] = at
		case r.PcClose != nil && r.PcClose.Type == model.TypeInlineCode:
			if from, ok := open[r.PcClose.ID]; ok && from <= start && end <= at {
				return true
			}
			delete(open, r.PcClose.ID)
		}
	}
	return false
}

// foundInTextAlone reports whether words occur in the text runs hold
// themselves, and no occurrence has an inline code inside it or sits in a URL,
// as the change service finds them.
func foundInTextAlone(runs []model.Run, words string) bool {
	text := model.SequenceText(runs)
	n := utf8.RuneCountInString(words)
	found := false
	for i := 0; i < len(text); {
		j := strings.Index(text[i:], words)
		if j < 0 {
			break
		}
		start := utf8.RuneCountInString(text[:i+j])
		if codeInside(runs, start, start+n) || inInlineCode(runs, start, start+n) || InURL(text, i+j, i+j+len(words)) {
			return false
		}
		found = true
		i += j + len(words)
	}
	return found
}

// SourceRevision is the revision of b's own edition as the change service
// reads it, for a fix's if_match. A block read for a check may carry no
// language of its own, and the service's read names the edition by the
// language the document is written in, so source names it here.
func SourceRevision(b *model.Block, source model.LocaleID) string {
	if b.SourceLocale == "" && source != "" {
		return model.RunsRevision(model.EditionKey{Locale: source}, b.SourceRuns())
	}
	return model.EditionRevision(b, model.EditionKey{})
}
