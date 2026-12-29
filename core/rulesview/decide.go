package rulesview

import (
	"iter"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/core/axis"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/profile"
)

// The questions `kapi rules` asks a person.
//
// Each suggestion is one question with the evidence as its options: each form
// of a name, with the blocks and files that write it, or each side of a
// disagreement. Beside each option is what keeping it does: the blocks a check
// then reports, and where the rule applies. Questions builds the questions
// from a digest; a Counter fills in the counts from the blocks of the
// project's source, matched with FormMatcher, the matcher a check's usage
// count uses.

// The kinds of decision a person is asked about.
const (
	DecisionName         = "name"
	DecisionWord         = "word"
	DecisionNote         = "note"
	DecisionMemory       = "memory"
	DecisionVoice        = "voice"
	DecisionDisagreement = "disagreement"
)

// The questions a decision asks.
const (
	questionWhichForm = "Which spelling should the project use?"
	questionKeep      = "Keep this as a rule?"
	questionWhichSide = "Which one applies?"
)

// Decision is one question.
type Decision struct {
	// ID names the suggestion, and Short is the form a person types. A
	// disagreement has no id of its own: each option carries its side's.
	ID    string `json:"id,omitempty"`
	Short string `json:"short,omitempty"`
	Kind  string `json:"kind"`
	// Question is what the person is asked.
	Question string `json:"question"`
	// Reason says what a disagreement is about.
	Reason string `json:"reason,omitempty"`
	// Sentence is the suggestion as a sentence.
	Sentence string `json:"sentence"`
	// Options are the forms of a name, or the sides of a disagreement.
	// Chosen is the option a keep takes unless the person picks another: the
	// form the suggestion names, or the side the files use most.
	Options []Option `json:"options,omitempty"`
	Chosen  int      `json:"chosen"`
	// Uncounted marks a question the project's source has not been read for
	// (Counter.Place): the counts, what a keep does, and the side the files use
	// most are to come.
	Uncounted bool `json:"uncounted,omitempty"`
	// Consequence says what keeping it does, for a decision with no options,
	// and Reported where a check then reports it.
	Consequence string   `json:"consequence,omitempty"`
	Reported    Reported `json:"reported"`
	// Also is the other forms of the words the rule avoids, for a decision with
	// no options.
	Also *Offer `json:"also,omitempty"`
	// Seen is where the suggestion was seen. SeenAt is its place in the
	// project's source as it is now, and SeenLost why there is none.
	Seen     *optypes.Evidence `json:"seen,omitempty"`
	SeenAt   *passage.Address  `json:"seen_at,omitempty"`
	SeenLost Lost              `json:"seen_lost,omitempty"`
	// Applies is where a kept rule holds.
	Applies string `json:"applies"`
	// SuggestedBy names who suggested it.
	SuggestedBy string `json:"suggested_by,omitempty"`
	// Times is how often its author suggested it and LastAt when last, for a
	// suggestion said more than once. One answer settles all of them.
	Times  int       `json:"times,omitempty"`
	LastAt time.Time `json:"last_at,omitzero"`
	// Voice is what accepting a suggested edit of a voice changes.
	Voice *VoiceQuestion `json:"voice,omitempty"`

	// Others are the records that suggest the same again, which an answer
	// settles too.
	Others []string `json:"-"`
	// Subject is what the question is about, Scope where the suggestion
	// holds, and RecordedBy who suggested it: the first side's, for a
	// disagreement.
	Subject    optypes.Subject `json:"-"`
	Scope      contextop.Scope `json:"-"`
	RecordedBy optypes.Actor   `json:"-"`
}

// Option is one answer to a question.
type Option struct {
	// Form is one wording of a name; ID and Short name one side of a
	// disagreement, and Sentence states it.
	Form     string `json:"form,omitempty"`
	ID       string `json:"id,omitempty"`
	Short    string `json:"short,omitempty"`
	Sentence string `json:"sentence,omitempty"`
	// Blocks and Files count where the project's source writes the form, or
	// the wording the side says to use.
	Blocks int `json:"blocks"`
	Files  int `json:"files"`
	// Consequence says what keeping this option does, and Reported where a
	// check then reports it.
	Consequence string   `json:"consequence"`
	Reported    Reported `json:"reported"`
	// Also is the other forms of the words this option avoids.
	Also *Offer `json:"also,omitempty"`

	// Others are the records that suggest the side again.
	Others []string `json:"-"`
	// Subject, Scope and RecordedBy are the side's, for a disagreement. An
	// option that is a form of a name carries the question's scope alone.
	Subject    optypes.Subject `json:"-"`
	Scope      contextop.Scope `json:"-"`
	RecordedBy optypes.Actor   `json:"-"`
}

// Block is one block of the project's source as a count reads it: the file it
// sits in, the coordinates of that file's point, and its source text. Doc and
// Key address it, where Path is what a person knows its file by. Name is the
// name its format gives it, which a record made in another copy of the project
// can hold instead of the key.
type Block struct {
	Path        string
	Coordinates map[string]string
	Text        string
	Doc         string
	Key         string
	Name        string
}

// Questions reads the suggestions waiting in a digest as questions, without
// counts: each disagreement between two or more rules first, then every other
// suggestion a person can keep or drop. records are the log's records as the
// reader sees them, which give each suggestion its scope.
func Questions(d Digest, records []contextop.Record) []Decision {
	byID := make(map[string]contextop.Record, len(records))
	for _, r := range records {
		byID[r.ID] = r
	}
	out := []Decision{}
	seen := map[string]bool{}
	var items []Item
	for _, c := range d.Conflicts {
		for _, side := range c.Sides {
			seen[side.ID] = true
		}
		if len(c.Sides) > 1 {
			out = append(out, disagreement(c, byID))
			continue
		}
		items = append(items, c.Sides...)
	}
	for _, t := range d.Suggested {
		for _, g := range t.Groups {
			for _, it := range g.Items {
				if !seen[it.ID] && (it.Keepable || it.Droppable) {
					items = append(items, it)
					seen[it.ID] = true
				}
			}
		}
	}
	for _, it := range items {
		out = append(out, suggestion(it, byID[it.ID].Scope))
	}
	return out
}

// disagreement asks which side of a disagreement holds.
func disagreement(c Conflict, byID map[string]contextop.Record) Decision {
	d := Decision{Kind: DecisionDisagreement, Question: questionWhichSide, Reason: c.Reason}
	names := true
	for _, side := range c.Sides {
		r := byID[side.ID]
		if ThemeOf(side.Subject) != ThemeNames {
			names = false
		}
		d.Options = append(d.Options, Option{
			ID: side.ID, Short: side.Short, Sentence: side.Sentence,
			Subject: side.Subject, Scope: r.Scope, RecordedBy: side.RecordedBy, Others: side.Others,
		})
		if d.Seen == nil && side.Quote != nil {
			d.Seen = side.Quote
		}
		if d.Scope.Level == "" {
			d.Scope, d.Subject, d.RecordedBy = r.Scope, side.Subject, side.RecordedBy
		}
	}
	if names {
		d.Question = questionWhichForm
	}
	return d
}

// suggestion asks about one suggestion at scope: which of its forms the files
// use, for a name, and whether to keep it otherwise.
func suggestion(it Item, scope contextop.Scope) Decision {
	d := Decision{
		ID: it.ID, Short: it.Short, Sentence: it.Sentence, Seen: it.Quote,
		Question: questionKeep, SuggestedBy: ActorPhrase(it.RecordedBy, false),
		Subject: it.Subject, Scope: scope, RecordedBy: it.RecordedBy,
		LastAt: it.LastAt, Voice: it.Voice, Others: it.Others,
	}
	if len(it.Others) > 0 {
		d.Times = 1 + len(it.Others)
	}
	switch {
	case it.Voice != nil:
		d.Kind, d.Question = DecisionVoice, it.Voice.ask()
	case it.Subject.Kind == optypes.SubjectMemory:
		d.Kind = DecisionMemory
	case it.Subject.Kind == optypes.SubjectNote || it.Subject.Kind == optypes.SubjectNone:
		d.Kind = DecisionNote
	case ThemeOf(it.Subject) == ThemeNames:
		d.Kind, d.Question = DecisionName, questionWhichForm
		rule, _ := it.Subject.Rule()
		for _, form := range ruleForms(rule) {
			d.Options = append(d.Options, Option{Form: form, Scope: scope})
		}
	default:
		d.Kind = DecisionWord
	}
	return d
}

// ruleForms are a name's forms: the one the rule says to write first, then
// the ones it avoids, each once.
func ruleForms(rule profile.TermRule) []string {
	var out []string
	for _, f := range append([]string{rule.Replacement, rule.Term}, rule.Forms...) {
		if f = strings.TrimSpace(f); f != "" && !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}

// Label is the wording a question is about, for a list that shows each
// question on one line. For a name it is the form the suggestion says to
// write, and for a word rule the wording it avoids, which both sides of a
// disagreement share, or the word to write where it avoids none. A
// content-memory pair gives its source, an edit of a voice says which, and a
// note gives its prose.
func (d Decision) Label() string {
	if rule, ok := d.Subject.Rule(); ok {
		if d.Kind == DecisionName || rule.Term == "" {
			return rule.Replacement
		}
		return rule.Term
	}
	if m := d.Subject.Memory; m != nil {
		return m.Source
	}
	if d.Voice != nil {
		return d.Sentence
	}
	return d.Subject.Text
}

// Avoided counts the wordings a word rule's check reports: the term and its
// other forms. A question about anything else counts none.
func (d Decision) Avoided() int {
	rule, ok := d.Subject.Rule()
	if !ok || d.Kind == DecisionName {
		return 0
	}
	n := 0
	for _, f := range append([]string{rule.Term}, rule.Forms...) {
		if strings.TrimSpace(f) != "" && f != rule.Replacement {
			n++
		}
	}
	return n
}

// Counter counts uses of a wording in the blocks of a project's source and
// states what keeping a rule does.
type Counter struct {
	// Space is the project's axis space, which says whether a scope covers a
	// block's coordinates.
	Space axis.Space
	// Applies says where a rule at a scope holds, in a person's words ("the
	// whole project", "docs, guides"), and whether that is less than the
	// whole project.
	Applies func(contextop.Scope) (string, bool)
	// Source is the project's source as far as the questions counted want it
	// (WantedBy). Nil counts no use.
	Source *Source
	// Language is the language the project is written in, which applies to a rule
	// that sets none. Forms are offered for English alone.
	Language model.LocaleID
	// Known are the words of the project's terms and of the questions, which
	// limit the forms that are offered.
	Known KnownWords
}

// Place says where the rule applies, and finds the place the suggestion was seen
// in, for which it reads the blocks of that file alone. A question about no
// wording has nothing to count, so it is filled whole; the others are marked
// Uncounted.
func (c Counter) Place(d *Decision) {
	if len(WantedBy([]Decision{*d}).Words) == 0 {
		c.Fill(d)
		return
	}
	c.place(d)
	d.Uncounted = true
}

func (c Counter) place(d *Decision) {
	d.Applies = c.applies(d.Scope)
	if c.Source != nil {
		d.SeenAt, d.SeenLost = seenAt(c.Source, *d)
	}
}

// Fill counts each option's uses, states what keeping it does, and finds the
// place the suggestion was seen in.
func (c Counter) Fill(d *Decision) {
	c.place(d)
	d.Uncounted = false
	switch d.Kind {
	case DecisionName:
		rule, _ := d.Subject.Rule()
		caseSensitive := rule.MatchesCase()
		for i := range d.Options {
			o := &d.Options[i]
			o.Blocks, o.Files = c.Uses(d.Scope, []string{o.Form}, caseSensitive)
			kept := c.keep(named(*d, o.Form), nil)
			o.Consequence, o.Reported, o.Also = kept.Consequence, kept.Reported, kept.Also
		}
	case DecisionDisagreement:
		best := -1
		for i := range d.Options {
			o := &d.Options[i]
			if rule, ok := o.Subject.Rule(); ok && rule.Replacement != "" {
				o.Blocks, o.Files = c.Uses(o.Scope, []string{rule.Replacement}, rule.MatchesCase())
			}
			kept := c.keep(sideOf(*d, i), nil)
			o.Consequence, o.Reported, o.Also = kept.Consequence, kept.Reported, kept.Also
			if best < 0 || o.Blocks > d.Options[best].Blocks {
				best = i
			}
		}
		d.Chosen = max(best, 0)
	case DecisionVoice:
		// A voice holds where the recipe binds it, whatever the scope says.
		d.Applies, d.Consequence = "", d.Voice.consequence()
	default:
		kept := c.keep(answer{subject: d.Subject, scope: d.Scope, seen: d.SeenAt}, nil)
		d.Consequence, d.Reported, d.Also = kept.Consequence, kept.Reported, kept.Also
	}
}

// Kept is what keeping a rule does: the sentence, where a check then reports it,
// and the forms offered with it.
type Kept struct {
	Consequence string
	Reported    Reported
	Also        *Offer
}

// Consequence states what a keep does that the question does not state itself.
// form is the form to write, when the person changes it: one of the options of a
// name, or one the person typed. option is the side of a disagreement, and -1 for another question.
// With forms nil, the answer is for the words of the rule alone, with the offer
// beside it. Otherwise it is for the rule with those of them that belong to it,
// for a person who left some out.
func (c Counter) Consequence(d Decision, option int, form string, forms []profile.FormOffer) Kept {
	c.place(&d)
	a := named(d, form)
	switch {
	case d.Kind == DecisionDisagreement && option >= 0 && option < len(d.Options):
		if a = sideOf(d, option); form != "" {
			a.subject, _ = EditSubject(a.subject, form, nil)
			a.label = form
		}
	case d.Kind != DecisionName:
		a.name = false
	}
	return c.keep(a, forms)
}

// answer is one way to keep what a question is about. label is the wording the
// kept rule writes, empty to call it "it"; name counts the avoided wordings as
// the other forms of one name rather than listing them. seen is the place the
// suggestion was seen in, nil for none.
type answer struct {
	subject optypes.Subject
	scope   contextop.Scope
	label   string
	name    bool
	seen    *passage.Address
}

// named keeps the name d asks about with form as the one to write.
func named(d Decision, form string) answer {
	subject := d.Subject
	if form != "" {
		subject, _ = EditSubject(subject, form, nil)
	}
	return answer{subject: subject, scope: d.Scope, label: form, name: true, seen: d.SeenAt}
}

// sideOf keeps one side of the disagreement d.
func sideOf(d Decision, option int) answer {
	o := d.Options[option]
	out := answer{subject: o.Subject, scope: o.Scope, name: ThemeOf(o.Subject) == ThemeNames, seen: d.SeenAt}
	if rule, ok := o.Subject.Rule(); ok {
		out.label = rule.Replacement
	}
	return out
}

// keep works out what an answer does. See Consequence for forms.
func (c Counter) keep(a answer, forms []profile.FormOffer) (out Kept) {
	if forms != nil {
		a.subject, _ = WithForms(wordsAlone(a.subject), c.Language, FormAnswer{Forms: forms})
		out.Consequence, out.Reported = c.keepConsequence(a)
		return out
	}
	offered := c.offered(a)
	if len(offered) > 0 {
		a.subject = wordsAlone(a.subject)
	}
	out.Consequence, out.Reported = c.keepConsequence(a)
	if len(offered) > 0 {
		a.subject, _ = WithForms(a.subject, c.Language, FormAnswer{Forms: offered})
		out.Also = &Offer{Forms: offered}
		out.Also.Consequence, out.Also.Reported = c.keepConsequence(a)
	}
	return out
}

// applies is where a rule at scope holds, empty when the counter has no way
// to say.
func (c Counter) applies(scope contextop.Scope) string {
	if c.Applies == nil {
		return ""
	}
	where, _ := c.Applies(scope)
	return where
}

// keepConsequence is the sentence about what an answer does: the blocks a check then reports,
// with their places, and where the rule applies.
func (c Counter) keepConsequence(a answer) (string, Reported) {
	subject, scope, label, name := a.subject, a.scope, a.label, a.name
	where := " Applies to " + c.applies(scope) + "."
	switch subject.Kind {
	case optypes.SubjectNote, optypes.SubjectNone:
		return "If you keep it: it is stated to writers and assistants where it applies. No check reads it." + where, Reported{}
	case optypes.SubjectMemory:
		return "If you keep it: the content memory contains this wording." + where, Reported{}
	}
	rule, _ := subject.Rule()
	avoided := slices.DeleteFunc(rule.Wordings(), func(f string) bool { return f == rule.Replacement })
	if len(avoided) == 0 {
		return "If you keep it: the project's terms contain this word. No check reports it." + where, Reported{}
	}
	if language := subject.Language(); language != "" {
		return "If you keep it: checks of text in " + string(language) + " report " + quotedAlternatives(avoided) + "." + where, Reported{}
	}
	reported := c.reported(scope, avoided, rule.MatchesCase(), a.seen)
	blocks := reported.Blocks
	lead := "If you keep it: "
	if label != "" {
		lead = "If you keep " + strconv.Quote(label) + ": "
	}
	var what string
	switch {
	case name && blocks == 0:
		what = "no block uses " + otherForms(len(avoided)) + "."
	case name:
		what = otherForms(len(avoided)) + " " + become(len(avoided)) + " in " + BlockCount(blocks) + "."
	case blocks == 0:
		what = "no block uses " + quotedAlternatives(avoided) + "."
	default:
		what = quotedAlternatives(avoided) + " " + become(1) + " in " + BlockCount(blocks) + "."
	}
	if rule.Advisory {
		what += " They report and fail nothing."
	}
	return lead + what + where, reported
}

// reported is every block at scope that writes one of forms. The block at seen
// is the first of its places when it is one of them.
func (c Counter) reported(scope contextop.Scope, forms []string, caseSensitive bool, seen *passage.Address) Reported {
	var out Reported
	var first []passage.Address
	for b, re := range c.usesOf(scope, forms, caseSensitive) {
		out.Blocks++
		switch {
		case seen != nil && b.Doc == seen.Doc && b.Key == seen.Block:
			first = append(first, PlaceOf(b, re))
		case len(out.Places) < MaxPlaces:
			out.Places = append(out.Places, PlaceOf(b, re))
		}
	}
	if len(first) > 0 {
		out.Places = append(first, out.Places[:min(len(out.Places), MaxPlaces-1)]...)
	}
	return out
}

// Uses counts the blocks at scope that write any of forms, and the files they
// sit in.
func (c Counter) Uses(scope contextop.Scope, forms []string, caseSensitive bool) (blocks, files int) {
	inFiles := map[string]bool{}
	for b := range c.usesOf(scope, forms, caseSensitive) {
		blocks++
		inFiles[b.Path] = true
	}
	return blocks, len(inFiles)
}

// usesOf yields the blocks at scope that write any of forms, in reading order,
// with the matcher that finds the wording in each.
func (c Counter) usesOf(scope contextop.Scope, forms []string, caseSensitive bool) iter.Seq2[Block, *regexp.Regexp] {
	return func(yield func(Block, *regexp.Regexp) bool) {
		re := FormMatcher(forms, caseSensitive)
		if re == nil || c.Source == nil {
			return
		}
		for b := range c.Source.Holding(forms) {
			if scope.CoversIn(c.Space, b.Coordinates) && re.MatchString(b.Text) && !yield(b, re) {
				return
			}
		}
	}
}

// otherForms names the forms a kept name avoids: "the other form", "the other
// 4 forms".
func otherForms(n int) string {
	if n == 1 {
		return "the other form"
	}
	return "the other " + strconv.Itoa(n) + " forms"
}

// become is the verb for n avoided forms turning into findings.
func become(n int) string {
	if n == 1 {
		return "becomes a finding"
	}
	return "become findings"
}

// BlockCount renders a count of blocks: "1 block", "3 blocks".
func BlockCount(n int) string {
	if n == 1 {
		return "1 block"
	}
	return strconv.Itoa(n) + " blocks"
}

// quotedAlternatives lists wordings in double quotes, the way a sentence
// lists alternatives: "a", "a" or "b".
func quotedAlternatives(forms []string) string {
	quoted := make([]string, len(forms))
	for i, f := range forms {
		quoted[i] = `"` + f + `"`
	}
	return OrList(quoted)
}
