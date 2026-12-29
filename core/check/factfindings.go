package check

import (
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/termtext"
)

// FamilyFacts is the family of the findings about a value that an edit changed.
// The rule of each is the family and the kind of the value, such as
// `facts.number`.
const FamilyFacts = "facts"

// AddFactFindings adds to outcomes the values that an edit changed: a number, a
// date, a time, a version or an address that another one replaced, that is gone
// or that is new. Each finding only reports.
//
// The edit of an agent or a tool is compared, and what a person types is not.
// The changes are those of one change set. A value that moved to another of its
// blocks is no change. A block that the change set adds or removes is not
// compared, and neither is a translation. An edition in the language of the
// original, source or the block's own, is.
func AddFactFindings(sender change.Actor, source model.LocaleID, changes []change.EditionChange, outcomes []change.CheckOutcome) {
	if sender.Kind == change.ActorPerson {
		return
	}
	type doc struct{ before, after []Fact }
	docs := map[string]*doc{}
	texts := make([]struct{ before, after []placedFact }, len(changes))
	for i, ch := range changes {
		language, compared := comparedLanguage(ch, source)
		if !compared {
			continue
		}
		t := &texts[i]
		t.before, t.after = placedFacts(ch.Before, language), placedFacts(ch.After, language)
		d := docs[ch.Ref.Doc]
		if d == nil {
			d = &doc{}
			docs[ch.Ref.Doc] = d
		}
		d.before = append(d.before, bareFacts(t.before)...)
		d.after = append(d.after, bareFacts(t.after)...)
	}
	for i, ch := range changes {
		t := texts[i]
		if len(t.before)+len(t.after) == 0 || !model.RunsHaveContent(ch.Before) || !model.RunsHaveContent(ch.After) {
			continue
		}
		language, _ := comparedLanguage(ch, source)
		d := docs[ch.Ref.Doc]
		// Most values are in the same block on both sides, so the rest of the
		// document is read only for the others.
		gone := missingPlaced(missingPlaced(t.before, bareFacts(t.after)), d.after)
		added := missingPlaced(missingPlaced(t.after, bareFacts(t.before)), d.before)
		for _, f := range factFindings(gone, added, factWordsOf(language) != nil) {
			at := ch.Ref
			f.At = &at
			outcomes[i].After = append(outcomes[i].After, f)
		}
	}
}

// comparedLanguage is the language of an edition, and whether its values are
// compared: only for the original and for an edition in its language.
func comparedLanguage(ch change.EditionChange, source model.LocaleID) (model.LocaleID, bool) {
	if ch.Block != nil && ch.Block.SourceLocale != "" {
		source = ch.Block.SourceLocale
	}
	source = model.NormalizeLocale(source)
	own := model.NormalizeLocale(ch.Ref.Edition.Locale)
	return source, ch.Role == change.RoleAuthoritative || own == "" || own == source
}

// placedFact is a value with the range of the runs that has it, nil for a value
// in a plural or a select.
type placedFact struct {
	Fact
	at *change.Resolved
}

// placedFacts are the values of a run sequence, in every form of its plurals and
// selects. Emphasis inside a value does not divide it, and a code span or a
// placeholder has none.
func placedFacts(runs []model.Run, language model.LocaleID) []placedFact {
	var out []placedFact
	readings := model.FormReadings(runs)
	for _, r := range readings {
		text := NewGrammarText(r.Runs())
		for _, f := range Facts(text.Text, language) {
			p := placedFact{Fact: f}
			if len(readings) == 1 && len(r.Choices) == 0 {
				at := text.Range(f.Start, f.End)
				p.at = change.FindingRange(&at)
			}
			out = append(out, p)
		}
	}
	return out
}

func bareFacts(placed []placedFact) []Fact {
	out := make([]Fact, len(placed))
	for i, p := range placed {
		out[i] = p.Fact
	}
	return out
}

// missingPlaced is MissingFacts with the place of each value.
func missingPlaced(facts []placedFact, other []Fact) []placedFact {
	var out []placedFact
	for _, f := range MissingFacts(bareFacts(facts), other) {
		i := slices.IndexFunc(facts, func(p placedFact) bool { return p.Kind == f.Kind && p.Text == f.Text })
		out = append(out, facts[i])
	}
	return out
}

// factFindings pairs each value that is gone with a new one: first the values
// that count the same unit, then the one value of a kind that is left on both
// sides. In a language without number words, a small number without a pair can
// be a word in the other version, so it is left out.
func factFindings(gone, added []placedFact, words bool) []change.Finding {
	replacedBy := make([]int, len(gone))
	for i := range replacedBy {
		replacedBy[i] = -1
	}
	taken := make([]bool, len(added))
	pair := func(i, j int) { replacedBy[i], taken[j] = j, true }
	for i, g := range gone {
		for j, a := range added {
			if !taken[j] && g.Kind == a.Kind && g.unitBase() == a.unitBase() {
				pair(i, j)
				break
			}
		}
	}
	for i, g := range gone {
		if replacedBy[i] >= 0 {
			continue
		}
		same := func(p placedFact) bool { return p.Kind == g.Kind }
		var left []int
		for j, a := range added {
			if !taken[j] && same(a) {
				left = append(left, j)
			}
		}
		alone := 0
		for k, other := range gone {
			if replacedBy[k] < 0 && same(other) {
				alone++
			}
		}
		if len(left) == 1 && alone == 1 {
			pair(i, left[0])
		}
	}
	var out []change.Finding
	report := func(f Fact, at *change.Resolved, message string) {
		out = append(out, change.Finding{Rule: FamilyFacts + "." + string(f.Kind), Message: message, Range: at})
	}
	for i, g := range gone {
		switch j := replacedBy[i]; {
		case j >= 0:
			report(g.Fact, added[j].at, fmt.Sprintf("%s is now %s", quoteFact(g.Fact), quoteFact(added[j].Fact)))
		case words || !g.canBeWord():
			report(g.Fact, nil, quoteFact(g.Fact)+" is gone")
		}
	}
	for j, a := range added {
		if !taken[j] && (words || !a.canBeWord()) {
			report(a.Fact, a.at, quoteFact(a.Fact)+" is new")
		}
	}
	return out
}

func (f Fact) unitBase() string {
	if f.unit == nil {
		return ""
	}
	return f.unit.base
}

// canBeWord reports whether the number can be written as a word: a whole
// number up to twelve without a unit.
func (f Fact) canBeWord() bool {
	return f.Kind == FactNumber && f.unit == nil && f.n >= 0 && f.n <= 12 && !strings.ContainsAny(f.id, "./")
}

// quoteFact is a value in quotes, short enough for one line of output.
func quoteFact(f Fact) string {
	const limit = 80
	return termtext.Quoted(f.Text, limit)
}
