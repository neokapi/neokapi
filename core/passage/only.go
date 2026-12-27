package passage

import (
	"cmp"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

// Only narrows a document to some of its units.
type Only struct {
	// Text keeps the units that say these words, in the document's own edition
	// or in the one asked for (Says).
	Text string `json:"text,omitempty"`
	// Standing keeps the units whose edition asked for stands so.
	Standing Standing `json:"standing,omitempty"`
}

// Standing is where a translation stands for the people who work on it.
type Standing string

const (
	// StandingUntranslated: nobody has written the edition, or it is a copy of
	// the document's own with no status recorded.
	StandingUntranslated Standing = "untranslated"
	// StandingWaiting: the edition waits for a reviewer (Text.Waiting).
	StandingWaiting Standing = "waiting"
	// StandingRejected: a reviewer rejected the wording (Text.Rejected).
	StandingRejected Standing = "rejected"
	// StandingFailing: the edition fails a check, by the verdict its host keeps
	// of it. A host that keeps no verdicts says it of no edition.
	StandingFailing Standing = "failing"
)

// Standings returns every standing a document can be narrowed to.
func Standings() []Standing {
	return []Standing{StandingUntranslated, StandingWaiting, StandingRejected, StandingFailing}
}

// Counts are how many units of a document stand how. A unit can count for more
// than one, and an approved one counts for All alone.
type Counts struct {
	All          int `json:"all"`
	Untranslated int `json:"untranslated"`
	Waiting      int `json:"waiting"`
	Rejected     int `json:"rejected"`
	Failing      int `json:"failing"`
}

// canonical is o as an answer names it, and nil where it narrows nothing.
func (o *Only) canonical() *Only {
	if o == nil {
		return nil
	}
	c := Only{Text: strings.TrimSpace(o.Text), Standing: o.Standing}
	if AsSeen(c.Text) == "" {
		c.Text = ""
	}
	if c == (Only{}) {
		return nil
	}
	return &c
}

// validate refuses a question that has no answer. The refusal never quotes the
// words, which are content.
func (o *Only) validate(q Request) error {
	switch {
	case o == nil:
		return nil
	case strings.ContainsRune(o.Text, 0):
		return invalid("only/text", "a text cannot contain a NUL character")
	case o.Standing != "" && !slices.Contains(Standings(), o.Standing):
		return invalid("only/standing", "the standing of a translation is untranslated, waiting, rejected or failing, not "+string(o.Standing))
	case o.Standing != "" && q.Ref.Edition.IsZero():
		return noStanding()
	case q.Cursor == "" && q.Extent != ExtentDocument:
		return invalid("only", "a document is narrowed, and a container is read whole")
	}
	return nil
}

// noStanding is the refusal of a standing asked of a document's own edition.
func noStanding() *change.Error {
	return invalid("only/standing", "standing applies to a translation; give an edition")
}

// Keeps reports whether o keeps b, shown in edition. A nil Only keeps every
// block.
func (o *Only) Keeps(b Block, edition model.EditionKey) bool {
	if o == nil {
		return true
	}
	return o.says(b, edition) && (o.Standing == "" || standsSo(b, edition, o.Standing))
}

// says reports whether b says the words of o in one of the two editions shown.
func (o *Only) says(b Block, edition model.EditionKey) bool {
	if o == nil || o.Text == "" {
		return true
	}
	return Says(b.SourceRuns(), o.Text) || !edition.IsZero() && Says(runsOf(b, edition), o.Text)
}

// Says reports whether a reader of runs sees the words of text there, in any
// form of a plural or a select, however the two are written (AsSeen). A
// character reference says its characters. Any other inline code has no text,
// so words match across it.
func Says(runs []model.Run, text string) bool {
	text = AsSeen(text)
	return slices.ContainsFunc(model.FormReadTexts(runs), func(said string) bool {
		return strings.Contains(AsSeen(said), text)
	})
}

// AsSeen is text without what a reader of a page cannot tell or does not type:
// in lower case, with one plain space for any white space between words, and
// without soft hyphens.
func AsSeen(text string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(strings.ToLower(text), "\u00ad", "")), " ")
}

// add counts b, shown in edition, where o's words keep it.
func (c *Counts) add(b Block, edition model.EditionKey, o *Only) {
	if !o.says(b, edition) {
		return
	}
	c.All++
	for s, n := range map[Standing]*int{
		StandingUntranslated: &c.Untranslated, StandingWaiting: &c.Waiting, StandingRejected: &c.Rejected,
	} {
		if standsSo(b, edition, s) {
			*n++
		}
	}
}

// standsSo reports whether the edition of b stands so. A text that is the same
// in every language stands nowhere, and nobody has to translate an empty one.
func standsSo(b Block, edition model.EditionKey, s Standing) bool {
	if edition.IsZero() || !b.Translatable {
		return false
	}
	t := editionText(b, edition)
	switch s {
	case StandingUntranslated:
		return b.AsksForTranslation() && (len(t.Runs) == 0 || t.Status == change.StatusUntranslated)
	case StandingWaiting:
		return t.Waiting
	case StandingRejected:
		return t.Rejected
	}
	return false
}

// editionText is an edition of b as an answer shows it.
func editionText(b Block, edition model.EditionKey) Text {
	e, _ := b.Edition(edition)
	t := Text{Rev: model.EditionRevision(b.Block, edition), Runs: held(e.Runs), Access: b.Access}
	if len(e.Runs) > 0 {
		t.Status = cmp.Or(b.Status, string(e.Status))
		t.Stale = b.Stale
		t.Rejected = b.Rejected
		t.Waiting = t.Status != string(model.TargetStatusEstablished) && t.Status != change.StatusUntranslated && !b.AwaitsDraft
	}
	return t
}
