package rulesview

import (
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/passage"
)

// MaxPlaces is how many of the blocks a check would report are listed with
// their address. The count beside them is of every one.
const MaxPlaces = 10

// Reported is what a check reports once a rule is kept: the blocks that write
// a wording it avoids, and the first MaxPlaces of them, each addressed at the
// first such wording in it: the one the suggestion was seen in, and the others
// in reading order.
type Reported struct {
	Blocks int               `json:"blocks"`
	Places []passage.Address `json:"places,omitempty"`
}

// Lost says why the place a suggestion was seen in cannot be shown.
type Lost string

const (
	// LostDocument: the project's source has no file of that name.
	LostDocument Lost = "document"
	// LostText: the file does not hold the text as it was quoted.
	LostText Lost = "text"
	// LostSeveral: the file holds the quoted text more than once, and nothing
	// recorded says which one was meant.
	LostSeveral Lost = "several"
)

// Wanted is the part of a project's source that Counter.Fill and
// Counter.Consequence read for some questions.
type Wanted struct {
	// Files are the paths of the files the suggestions were seen in. Every
	// block of one is read, to find the place or say why there is none.
	Files []string
	// Words are the wordings whose uses are counted. A block of another file
	// is read only when it writes one of them.
	Words []string
}

// Covers reports whether a Source for w answers the questions that read more. A
// wording counts in the spelling it was asked in and no other: which spellings
// are one wording is for a FormMatcher to say.
func (w Wanted) Covers(more Wanted) bool {
	return holdsAll(w.Files, more.Files) && holdsAll(w.Words, more.Words)
}

// With is what w and more read together.
func (w Wanted) With(more Wanted) Wanted {
	both := func(a, b []string) []string { return slices.Compact(slices.Sorted(slices.Values(slices.Concat(a, b)))) }
	return Wanted{Files: both(w.Files, more.Files), Words: both(w.Words, more.Words)}
}

// holdsAll reports whether every one of these is in set.
func holdsAll(set, these []string) bool {
	in := make(map[string]bool, len(set))
	for _, s := range set {
		in[s] = true
	}
	return !slices.ContainsFunc(these, func(s string) bool { return !in[s] })
}

// WantedBy is what the questions read. The regular forms of each word are among
// the wordings: some are offered only when the project uses them (Counter.Fill),
// and an accepted one is counted.
func WantedBy(decisions []Decision) Wanted {
	files, words := map[string]bool{}, map[string]bool{}
	add := func(subject optypes.Subject) {
		if rule, ok := subject.Rule(); ok {
			for _, w := range append([]string{rule.Term, rule.Replacement}, rule.Forms...) {
				words[w] = true
				for _, f := range check.RegularForms(w) {
					words[f.Form] = true
				}
			}
		}
	}
	for _, d := range decisions {
		add(d.Subject)
		for _, o := range d.Options {
			add(o.Subject)
			words[o.Form] = true
		}
		if e := d.Seen; e != nil && e.Path != "" && (e.Quote != "" || e.Unit != "") {
			files[e.Path] = true
		}
	}
	maps.DeleteFunc(words, func(w string, _ bool) bool { return strings.TrimSpace(w) == "" })
	return Wanted{Files: slices.Sorted(maps.Keys(files)), Words: slices.Sorted(maps.Keys(words))}
}

// Empty reports that the questions read nothing.
func (w Wanted) Empty() bool { return len(w.Files) == 0 && len(w.Words) == 0 }

// BlocksWanted says which files' blocks the questions need, for a caller that
// reads whole files: every file for a question that counts uses of a wording,
// and otherwise the files the suggestions were seen in. It is nil when no
// question needs any.
func BlocksWanted(decisions []Decision) func(path string) bool {
	w := WantedBy(decisions)
	switch {
	case len(w.Words) > 0:
		return func(string) bool { return true }
	case len(w.Files) == 0:
		return nil
	}
	return func(path string) bool { return slices.Contains(w.Files, path) }
}

// PlaceOf is the address of a use of re's wording in b, the first one, and b
// alone when re is nil or matches nothing in it. re is a FormMatcher.
//
// The occurrence is counted the way passage.FindWords counts it. That reads
// the default form of a plural first, which is the form b.Text has, so a use
// found here is the one found there.
func PlaceOf(b Block, re *regexp.Regexp) passage.Address {
	at := passage.Address{Doc: b.Doc, Block: b.Key}
	if re == nil {
		return at
	}
	m := re.FindStringSubmatchIndex(b.Text)
	if m == nil {
		return at
	}
	return withWords(at, b.Text, m[2], m[3])
}

// withWords is at with the words of text from start to end, and which
// occurrence of them they are where text says them more than once.
func withWords(at passage.Address, text string, start, end int) passage.Address {
	at.Words = text[start:end]
	before := strings.Count(text[:start], at.Words)
	if before > 0 || strings.Contains(text[end:], at.Words) {
		at.Occurrence = before + 1
	}
	return at
}

// seenAt finds the block a suggestion was seen in, or says why it cannot.
//
// The block recorded with the quote is the place while it still holds the
// quote. The quote finds the place otherwise: a suggestion recorded before
// blocks were, one whose block has another key in this copy of the project,
// and one whose text has moved. A quote the file holds more than once finds
// none, because nothing says which was meant.
func seenAt(source *Source, d Decision) (*passage.Address, Lost) {
	e := d.Seen
	if e == nil || e.Path == "" || (e.Quote == "" && e.Unit == "") {
		return nil, ""
	}
	var held bool
	var named, quoting []Block
	for b := range source.inFile(e.Path) {
		held = true
		quotes := Quotes(b.Text, e.Quote)
		if quotes {
			quoting = append(quoting, b)
		}
		if e.Unit != "" && (e.Unit == b.Key || e.Unit == b.Name) && (quotes || e.Quote == "") {
			named = append(named, b)
		}
	}
	found := quoting
	if len(named) == 1 {
		found = named
	}
	switch {
	case !held:
		return nil, LostDocument
	case len(found) == 0:
		return nil, LostText
	case len(found) > 1:
		return nil, LostSeveral
	}
	at := wordsSeen(found[0], d)
	return &at, ""
}

// wordsSeen is the place of a suggestion in the block it was seen in: at a
// wording its rule avoids, or one it says to use, and otherwise at the words
// quoted where they are part of the block.
func wordsSeen(b Block, d Decision) passage.Address {
	if rule, ok := d.Subject.Rule(); ok {
		avoided := slices.DeleteFunc(append([]string{rule.Term}, rule.Forms...), func(f string) bool { return f == rule.Replacement })
		for _, forms := range [][]string{avoided, {rule.Replacement}} {
			if re := FormMatcher(forms, rule.MatchesCase()); re != nil {
				if at := PlaceOf(b, re); at.Words != "" {
					return at
				}
			}
		}
	}
	at := PlaceOf(b, nil)
	quote := d.Seen.Quote
	if quote != "" && len(quote) < len(strings.TrimSpace(b.Text)) && strings.Count(b.Text, quote) == 1 {
		start := strings.Index(b.Text, quote)
		return withWords(at, b.Text, start, start+len(quote))
	}
	return at
}

// Quotes reports whether text holds quote. Runs of white space count as one
// space, which is how a quote is recorded. No text holds an empty quote.
func Quotes(text, quote string) bool {
	quote = oneSpaced(quote)
	return quote != "" && strings.Contains(oneSpaced(text), quote)
}

// oneSpaced is text with each run of white space as one space.
func oneSpaced(text string) string {
	return strings.Join(strings.Fields(text), " ")
}
