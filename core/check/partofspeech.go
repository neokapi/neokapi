package check

import (
	"slices"
	"sort"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// A word rule can have a part of speech: a rule on the verb "leverage" is not
// about the noun. The grammar check compares it with the parse. Where the grammar
// check is on, such a rule only reports, with or without a parse, so that a check
// has the same verdict on every computer.

// The values of a part of speech that the grammar check compares. Any other one,
// such as "properNoun" from a TBX file, is information.
const (
	PartOfSpeechNoun      = "noun"
	PartOfSpeechVerb      = "verb"
	PartOfSpeechAdjective = "adjective"
	PartOfSpeechAdverb    = "adverb"
)

// PartsOfSpeech lists the values that the grammar check compares.
var PartsOfSpeech = []string{PartOfSpeechNoun, PartOfSpeechVerb, PartOfSpeechAdjective, PartOfSpeechAdverb}

const (
	// MetaPartOfSpeech is the metadata key for the part of speech of the rule. A
	// finding has it only where the grammar check is on.
	MetaPartOfSpeech = "part_of_speech"
	// MetaPartOfSpeechUnchecked marks a finding whose part of speech was not
	// compared, because there is no parse of its words. No fix is built from it.
	MetaPartOfSpeechUnchecked = "part_of_speech_unchecked"
)

// ComparedPartOfSpeech returns pos as the grammar check compares it, or empty for a
// value that it does not compare.
func ComparedPartOfSpeech(pos string) string {
	pos = strings.ToLower(strings.TrimSpace(pos))
	if slices.Contains(PartsOfSpeech, pos) {
		return pos
	}
	return ""
}

// WordRuleFails reports whether a use of a word to avoid fails a check. An advisory
// rule only reports. So does a rule with a part of speech where the grammar check is
// on, whatever the parse gives. The checks and the writing guidance both use it, so that
// the guidance permits no use that a check fails.
func WordRuleFails(advisory bool, partOfSpeech string, grammar bool) bool {
	return !advisory && !(grammar && ComparedPartOfSpeech(partOfSpeech) != "")
}

// GuidedPartOfSpeech returns the part of speech that the writing guidance gives with a
// word to avoid, or empty when it leaves it out. The other uses of a word are fine to
// write only where none of them fails a check.
func GuidedPartOfSpeech(advisory bool, partOfSpeech string, grammar bool) string {
	if WordRuleFails(advisory, partOfSpeech, grammar) {
		return ""
	}
	return ComparedPartOfSpeech(partOfSpeech)
}

// WithPartOfSpeech writes a word to avoid with its part of speech: `"leverage" as a verb`.
func WithPartOfSpeech(word, partOfSpeech string) string {
	if partOfSpeech == "" {
		return word
	}
	return word + " as " + withArticle(partOfSpeech)
}

// withArticle returns "a verb" or "an adjective".
func withArticle(pos string) string {
	if pos == PartOfSpeechAdjective || pos == PartOfSpeechAdverb {
		return "an " + pos
	}
	return "a " + pos
}

// hasPartOfSpeech reports whether a word with this tag of the parser has the part of
// speech. The parser gives a noun in capitals the tag of a name.
func hasPartOfSpeech(tag, pos string) bool {
	switch pos {
	case PartOfSpeechNoun:
		return tag == "NOUN" || tag == "PROPN"
	case PartOfSpeechVerb:
		return tag == "VERB" || tag == "AUX"
	case PartOfSpeechAdjective:
		return tag == "ADJ"
	case PartOfSpeechAdverb:
		return tag == "ADV"
	}
	return false
}

// ReportByPartOfSpeech makes f the finding of a rule with a part of speech, before
// its words are compared: it reports, and its suggestion has the condition.
func ReportByPartOfSpeech(f *Finding, pos string) {
	f.Fails = WordRuleFails(!f.Fails, pos, true)
	if f.Metadata == nil {
		f.Metadata = map[string]string{}
	}
	f.Metadata[MetaPartOfSpeech] = pos
	f.Metadata[MetaPartOfSpeechUnchecked] = "true"
	if f.Suggestion == "" {
		f.Suggestion = changeIt
	}
	f.Suggestion += ifPartOfSpeech(pos)
}

// changeIt is what the condition is added to when the rule has no suggestion.
const changeIt = "Change it"

// ifPartOfSpeech is the condition in the suggestion of a finding that was not
// compared.
func ifPartOfSpeech(pos string) string { return " if it is " + withArticle(pos) + " here" }

// ComparePartOfSpeech compares the part of speech of a finding with the parse of its
// text, and reports whether the finding stays. Without a word of the parse at its
// place, as in a code span, it stays unchecked. The words fit the text
// ([GrammarText.Check]).
func (t *GrammarText) ComparePartOfSpeech(f *Finding, words []GrammarWord) bool {
	pos := f.Metadata[MetaPartOfSpeech]
	if pos == "" || f.Metadata[MetaPartOfSpeechUnchecked] == "" {
		return true
	}
	tags := t.tagsAt(f.Position, words)
	if len(tags) == 0 {
		return true
	}
	if !slices.ContainsFunc(tags, func(tag string) bool { return hasPartOfSpeech(tag, pos) }) {
		return false
	}
	delete(f.Metadata, MetaPartOfSpeechUnchecked)
	if f.Suggestion = strings.TrimSuffix(f.Suggestion, ifPartOfSpeech(pos)); f.Suggestion == changeIt {
		f.Suggestion = ""
	}
	return true
}

// tagsAt returns the tags of the words at a range of the runs, or none when a part
// of it is no text.
func (t *GrammarText) tagsAt(at model.Anchor, words []GrammarWord) []string {
	if at.Kind != model.AnchorRange || len(at.Path) > 0 {
		return nil
	}
	runs := t.view.Runs()
	start, end := at.ByteSpan(runs)
	if start >= end {
		return nil
	}
	span := func(i int) (int, int) { return t.Range(words[i].Start, words[i].End).ByteSpan(runs) }
	var tags []string
	for i := sort.Search(len(words), func(i int) bool { _, e := span(i); return e > start }); i < len(words); i++ {
		if s, _ := span(i); s >= end {
			break
		}
		if t.part(words[i].Start).kind != partText {
			return nil
		}
		tags = append(tags, words[i].Tag)
	}
	return tags
}
