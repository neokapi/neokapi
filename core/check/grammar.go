package check

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/comment"
	"github.com/neokapi/neokapi/core/model"
)

// The grammar rule finds what the plain-wording check looks for, a thing with a
// verb that fits only a person, in the parse of an English text: the part of
// speech of each word and the word that it depends on. A parser outside this
// package supplies the parse (the kapi-check plugin). Each finding only reports.

// GrammarID is the id of the grammar check, and FamilyGrammar the family of its
// findings.
const (
	GrammarID     = "grammar-check"
	FamilyGrammar = "grammar"
)

// CategoryThingSubject is a thing as the subject of a verb that fits only a
// person, or of a verb that the project does not use for a thing, reported as
// `grammar.thing-as-person`. The verbs are those of the plain-wording check,
// which finds the subject without a parser.
const CategoryThingSubject = "thing-as-person"

// CategoryUnlistedForm is a form of a word to avoid that its rule does not list,
// reported as `grammar.unlisted-form` (profile.UnlistedForms).
const CategoryUnlistedForm = "unlisted-form"

// GrammarWord is one word of a parse: a word, a number or a punctuation mark.
// The tags and the relations are those of Universal Dependencies.
type GrammarWord struct {
	// Start and End are byte offsets into [GrammarText.Text], End exclusive.
	Start int `json:"start"`
	End   int `json:"end"`
	// Lemma is the base form, such as "read" for "reads".
	Lemma string `json:"lemma"`
	// Tag is the part of speech, such as "VERB".
	Tag string `json:"tag"`
	// Head is the index of the word that this one depends on, or -1 for the
	// root of a sentence.
	Head int `json:"head"`
	// Relation is the relation to the head, such as "nsubj".
	Relation string `json:"relation"`
}

// codeWord stands for a code span or a placeholder in the text that the parser
// receives. The parser takes a word in capitals for a name.
const codeWord = "CODE"

// GrammarText is the text of a block as the parser receives it, with the way
// back to the runs. The marks of emphasis and links are left out, and a code
// span or a placeholder is one word.
type GrammarText struct {
	// Text is what the parser receives.
	Text string

	view  *model.HygieneView
	parts []grammarPart
}

// grammarPart is a part of the text with the bytes of the hygiene text that it
// stands for.
type grammarPart struct {
	start, end         int
	viewStart, viewEnd int
	kind               partKind
}

type partKind int

const (
	partText partKind = iota
	partCode
	partPlaceholder
	partBreak
)

// NewGrammarText builds the text of a run sequence for the parser.
func NewGrammarText(runs []model.Run) *GrammarText {
	t := &GrammarText{view: model.NewHygieneView(runs)}
	var buf strings.Builder
	add := func(text string, kind partKind, from, to int) {
		if from == to {
			return
		}
		start := buf.Len()
		buf.WriteString(text)
		t.parts = append(t.parts, grammarPart{start, buf.Len(), from, to, kind})
	}
	text, from := t.view.Text(), 0
	found := newPlaceholders(text)
	for i := 0; i < len(text); {
		// A mark inside the text is a code span too, in a text without markup.
		if text[i] == '`' {
			end := strings.IndexByte(text[i+1:], '`')
			if end > 0 {
				add(text[from:i], partText, from, i)
				from = i + end + 2
				add(codeWord, partCode, i, from)
				i = from
				continue
			}
		}
		if end := found.end(i); end > 0 {
			add(text[from:i], partText, from, i)
			from = end
			add(codeWord, partPlaceholder, i, from)
			i = from
			continue
		}
		if !strings.HasPrefix(text[i:], string(model.ObjectReplacement)) {
			i++
			continue
		}
		add(text[from:i], partText, from, i)
		from = i + len(string(model.ObjectReplacement))
		run, _ := t.view.Code(i)
		switch {
		case run.PcOpen != nil && run.PcOpen.Type == model.TypeInlineCode:
			add(codeWord, partCode, i, from)
		case run.PcOpen != nil || run.PcClose != nil:
		case run.Ph != nil && strings.HasPrefix(run.Ph.Type, "struct:"):
			add(" ", partBreak, i, from)
		default:
			add(codeWord, partPlaceholder, i, from)
		}
		i = from
	}
	add(text[from:], partText, from, len(text))
	t.Text = buf.String()
	return t
}

// placeholders finds the placeholders of a text: "{name}", or "{count, plural,
// one {# file} other {# files}}".
type placeholders struct {
	text string
	// closed has the end of each opening brace with a closing one. One pass over
	// the text finds them all, so openings without an end cost nothing more.
	closed map[int]int
	// steps is the number of bytes read.
	steps int
}

func newPlaceholders(text string) *placeholders {
	p := &placeholders{text: text, closed: map[int]int{}}
	var open []int
	for i := range len(text) {
		p.steps++
		switch text[i] {
		case '{':
			open = append(open, i)
		case '}':
			if last := len(open) - 1; last >= 0 {
				p.closed[open[last]] = i + 1
				open = open[:last]
			}
		}
	}
	return p
}

// end returns the end of the placeholder that starts at byte i, or 0.
func (p *placeholders) end(i int) int {
	if p.text[i] != '{' || p.closed[i] == 0 {
		return 0
	}
	name := strings.IndexFunc(p.text[i+1:], func(r rune) bool {
		p.steps++
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '.'
	})
	if after := p.text[i+1+name]; name < 1 || after != '}' && after != ',' {
		return 0
	}
	return p.closed[i]
}

// part returns the part with the byte at off.
func (t *GrammarText) part(off int) grammarPart {
	i, found := slices.BinarySearchFunc(t.parts, off, func(p grammarPart, off int) int {
		switch {
		case p.end <= off:
			return -1
		case p.start > off:
			return 1
		}
		return 0
	})
	if !found {
		return grammarPart{}
	}
	return t.parts[i]
}

// Range maps the bytes from start to end of the text to a range of the runs. A
// code span and a placeholder are in the range as a whole.
func (t *GrammarText) Range(start, end int) model.Anchor {
	if start >= end || end > len(t.Text) {
		return model.Anchor{}
	}
	first, last := t.part(start), t.part(end-1)
	from, to := first.viewStart, last.viewEnd
	if first.kind == partText {
		from += start - first.start
	}
	if last.kind == partText {
		to = last.viewStart + end - last.start
	}
	return t.view.Range(from, to)
}

// phrase is the source text from start to end, on one line.
func (t *GrammarText) phrase(start, end int) string {
	return strings.Join(strings.Fields(t.Range(start, end).TextIn(t.view.Runs())), " ")
}

// Check reports a parse that does not fit the text: a word outside it or out of
// order, or a head that leads to no root.
func (t *GrammarText) Check(words []GrammarWord) error {
	end := 0
	for i, w := range words {
		if w.Start < end || w.End <= w.Start || w.End > len(t.Text) {
			return fmt.Errorf("word %d is at bytes %d to %d of a text of %d bytes", i, w.Start, w.End, len(t.Text))
		}
		if w.Head < -1 || w.Head >= len(words) {
			return fmt.Errorf("word %d has the head %d of %d words", i, w.Head, len(words))
		}
		end = w.End
	}
	for i := range words {
		head := i
		for steps := 0; head >= 0; steps++ {
			if steps == len(words) {
				return fmt.Errorf("word %d leads to no root", i)
			}
			head = words[head].Head
		}
	}
	return nil
}

// GrammarBlock reports whether the grammar rule applies to a block. The comments
// in source files are left out.
func GrammarBlock(b *model.Block) bool {
	return b.Translatable && model.RunsHaveContent(b.SourceRuns()) &&
		(b.Type != comment.BlockType || b.Properties[comment.PropLanguage] == "")
}

// GrammarRule finds a thing with a verb that fits only a person in a parsed
// text.
type GrammarRule struct{ lists wordingLists }

// NewGrammarRule returns the rule with a project's settings for the
// plain-wording check: its things, its persons and its verbs.
func NewGrammarRule(o WordingOptions) GrammarRule {
	return GrammarRule{lists: newWordingLists(o)}
}

// Applies reports whether the text has a form of one of the verbs. In any other
// text the rule finds nothing, so it needs no parse.
func (r GrammarRule) Applies(t *GrammarText) bool {
	for word := range strings.FieldsFuncSeq(strings.ToLower(t.Text), func(c rune) bool { return !unicode.IsLetter(c) }) {
		if _, listed := r.lists.verbs[word]; listed || r.lists.verbs[presentOf[word]].verb != nil {
			return true
		}
		stem, ok := strings.CutSuffix(word, "ing")
		if !ok || len(stem) < 2 {
			continue
		}
		// "asking", "deciding" and "forgetting".
		for _, base := range []string{stem, stem + "e", stem[:len(stem)-1]} {
			if use, listed := r.lists.verbs[base]; listed && use.verb.base == base {
				return true
			}
		}
	}
	return false
}

// presentOf has the base form of each past tense that is not the participle too.
var presentOf = map[string]string{
	"became": "become", "began": "begin", "broke": "break", "came": "come", "chose": "choose", "did": "do", "drew": "draw",
	"drove": "drive", "fell": "fall", "forgot": "forget", "gave": "give", "grew": "grow", "knew": "know", "ran": "run",
	"rose": "rise", "saw": "see", "spoke": "speak", "threw": "throw", "took": "take", "went": "go", "wore": "wear", "wrote": "write",
}

// Findings returns the findings in one text. The words fit the text
// ([GrammarText.Check]).
func (r GrammarRule) Findings(t *GrammarText, words []GrammarWord) []Finding {
	return newParsed(t, words).thingSubjects(r.lists)
}

// parsed is a text with its parse.
type parsed struct {
	text  *GrammarText
	words []GrammarWord
	// children are the words that depend on each word, in the order of the
	// text.
	children [][]int
	// sentences has the number of the sentence of each word.
	sentences []int
}

func newParsed(t *GrammarText, words []GrammarWord) parsed {
	p := parsed{text: t, words: words, children: make([][]int, len(words))}
	for i, w := range words {
		if w.Head >= 0 {
			p.children[w.Head] = append(p.children[w.Head], i)
		}
	}
	p.sentences = make([]int, len(words))
	last, n := -1, -1
	for i := range words {
		if root := p.root(i); root != last {
			last, n = root, n+1
		}
		p.sentences[i] = n
	}
	return p
}

// form is the word as it stands in the text, in lower case.
func (p parsed) form(i int) string {
	w := p.words[i]
	return strings.ToLower(strings.ReplaceAll(p.text.Text[w.Start:w.End], "’", "'"))
}

// child returns the first word that depends on word i with one of the
// relations.
func (p parsed) child(i int, relations ...string) (int, bool) {
	for _, c := range p.children[i] {
		if slices.Contains(relations, p.words[c].Relation) {
			return c, true
		}
	}
	return 0, false
}

// sentence is the sentence that word i is in.
func (p parsed) sentence(i int) string {
	from, to := i, i
	for from > 0 && p.sentences[from-1] == p.sentences[i] {
		from--
	}
	for to < len(p.words)-1 && p.sentences[to+1] == p.sentences[i] {
		to++
	}
	return p.text.phrase(p.words[from].Start, p.words[to].End)
}

// root is the root of the sentence that word i is in.
func (p parsed) root(i int) int {
	for p.words[i].Head >= 0 {
		i = p.words[i].Head
	}
	return i
}

// nounPhrase returns the first and the last word of the noun phrase at word i,
// without its preposition and without the clauses that follow it.
func (p parsed) nounPhrase(i int) (from, to int) {
	from, to = i, i
	for _, c := range p.children[i] {
		switch p.words[c].Relation {
		case "det", "amod", "compound", "nummod", "nmod:poss", "flat", "det:predet":
			f, t := p.nounPhrase(c)
			from, to = min(from, f), max(to, t)
		}
	}
	return from, to
}

// thingSubjects reports each verb of the plain-wording lists that has a thing
// as its subject, or after "by" in the passive voice.
func (p parsed) thingSubjects(lists wordingLists) []Finding {
	var out []Finding
	for i, w := range p.words {
		use, ok := lists.verbs[strings.ToLower(w.Lemma)]
		if !ok || !p.verb(i) || p.inName(i) || p.otherVerb(i) || use.verb.withPerson && !p.withPerson(lists, i) {
			continue
		}
		use.form = formBase
		switch p.form(i) {
		case use.verb.third:
			use.form = formThird
		case use.verb.past:
			use.form = formPast
		}
		subject, via, ok := p.subject(i)
		if !ok {
			// "named by the file": the thing is after the verb.
			if subject, ok = p.agent(i); !ok || use.verb.withPerson {
				continue
			}
			via = "agent"
			use.form = formPast
		}
		if !p.thing(lists, subject) {
			continue
		}
		from, to := p.nounPhrase(subject)
		if via == "agent" {
			from = i
		} else {
			to = max(to, i)
		}
		_, message, suggestion := use.finding(p.text.phrase(p.words[from].Start, p.words[to].End))
		out = append(out, Finding{
			Category: CategoryThingSubject, Message: message, Suggestion: suggestion,
			OriginalText: p.text.phrase(w.Start, w.End), Position: p.text.Range(w.Start, w.End),
			Metadata: map[string]string{
				"verb": w.Lemma, "subject": p.text.phrase(p.words[subject].Start, p.words[subject].End), "via": via,
				"sentence": p.sentence(i),
			},
		})
	}
	return out
}

// verb reports whether word i is a verb. The parser takes some verbs whose form
// is also a noun for a noun, as in "the rows name the owner", and gives them a
// subject and an object all the same.
func (p parsed) verb(i int) bool {
	if p.words[i].Tag == "VERB" {
		return true
	}
	if p.words[i].Tag != "NOUN" {
		return false
	}
	_, subject := p.child(i, "nsubj")
	_, object := p.child(i, "obj", "ccomp")
	return subject && object
}

// inName reports a verb with a capital inside a sentence, as in "Choose a
// provider describes it", which is a part of a title or a name.
func (p parsed) inName(i int) bool {
	first, _ := utf8.DecodeRuneInString(p.text.Text[p.words[i].Start:])
	if !unicode.IsUpper(first) {
		return false
	}
	for j := i - 1; j >= 0 && p.sentences[j] == p.sentences[i]; j-- {
		if p.words[j].Tag != "PUNCT" {
			return true
		}
	}
	return false
}

// phrasalVerbs are the words that turn a verb into another one: "hold back",
// "carry out", "tell apart".
var phrasalVerbs = map[string]map[string]bool{
	"ask":   wordSet(`around out over`),
	"carry": wordSet(`away forward off on out over through`),
	"hold":  wordSet(`back down off on out over together up`),
	"see":   wordSet(`off out through`),
	"sit":   wordSet(`back down out up`),
	"speak": wordSet(`out up`),
	"stand": wordSet(`down out up`),
	"talk":  wordSet(`down over through`),
	"tell":  wordSet(`apart off`),
	"think": wordSet(`over through up`),
}

// otherVerb reports a verb that means something else with the words after it.
func (p parsed) otherVerb(i int) bool {
	lemma := strings.ToLower(p.words[i].Lemma)
	for _, c := range p.children[i] {
		relation := p.words[c].Relation
		if c > i && (relation == "compound:prt" || relation == "advmod" && phrasalVerbs[lemma][p.form(c)]) {
			return true
		}
		// "The result speaks for itself."
		if lemma == "speak" && (p.form(c) == "itself" || p.form(c) == "themselves") {
			return true
		}
	}
	// "The placeholder stands for a name", "stands in for" and "what it stands
	// for".
	next := i + 1
	if next < len(p.words) && p.form(next) == "in" {
		next++
	}
	return lemma == "stand" && next < len(p.words) && p.form(next) == "for"
}

// agent returns the word after "by" in the passive voice, when it does what the
// verb describes. In "named by its path", "named by hand" and "judged by the
// score" it is the criterion or the means.
func (p parsed) agent(i int) (int, bool) {
	agent, ok := p.child(i, "obl:agent")
	if !ok {
		return 0, false
	}
	if by, ok := p.child(agent, "case"); !ok || p.form(by) != "by" {
		return 0, false
	}
	if owner, ok := p.child(agent, "nmod:poss"); ok && p.words[owner].Tag == "PRON" {
		return 0, false
	}
	if criterionNouns[strings.ToLower(p.words[agent].Lemma)] {
		return 0, false
	}
	_, determined := p.child(agent, "det", "nmod:poss", "nummod")
	bare := p.words[agent].Tag == "NOUN" && p.text.part(p.words[agent].Start).kind == partText && !p.plural(agent)
	return agent, determined || !bare
}

// plural reports a noun in the plural.
func (p parsed) plural(i int) bool {
	return p.words[i].Tag == "NOUN" && p.form(i) != strings.ToLower(p.words[i].Lemma)
}

// subject returns the word that is the subject of the verb at word i in the
// active voice, and how the sentence gives it: "subject", "shared" for a verb
// after "and", "relative" for "a file that says" and "participle" for "a file
// saying".
func (p parsed) subject(i int) (subject int, via string, ok bool) {
	if _, ok := p.child(i, "aux:pass"); ok {
		return 0, "", false
	}
	via = "subject"
	verb := i
	subject, ok = p.own(verb)
	for !ok && p.words[verb].Relation == "conj" {
		if _, own := p.child(verb, "nsubj:pass", "csubj", "expl"); own {
			return 0, "", false
		}
		first := p.words[verb].Head
		if !p.agree(i, first) {
			return 0, "", false
		}
		verb, via = first, "shared"
		if subject, ok = p.own(verb); !ok && !p.past(i) {
			// "is read and named" is passive throughout, while "is stored here
			// and says" is not.
			subject, ok = p.child(verb, "nsubj:pass")
		}
	}
	if !ok && p.words[verb].Relation == "xcomp" {
		// "The output has to name the batch."
		head := p.words[verb].Head
		if _, object := p.child(head, "obj"); !object && sharingVerbs[strings.ToLower(p.words[head].Lemma)] {
			if subject, ok = p.own(head); ok {
				return subject, "shared", p.words[subject].Tag != "PRON" || p.form(subject) == "it" || p.form(subject) == "this"
			}
		}
	}
	if !ok {
		// "a report naming the owner", and not "a way of naming the owner".
		_, marked := p.child(verb, "mark", "case")
		if p.words[verb].Relation == "acl" && strings.HasSuffix(p.form(verb), "ing") && !marked {
			return p.words[verb].Head, "participle", true
		}
		return 0, "", false
	}
	if p.words[subject].Tag == "PRON" {
		switch p.form(subject) {
		case "that", "which":
			if p.words[verb].Relation != "acl:relcl" {
				return 0, "", false
			}
			return p.words[verb].Head, "relative", true
		}
	}
	if via == "subject" && p.participle(i) || !p.auxiliary(verb) && !p.numberFits(i, subject) {
		return 0, "", false
	}
	return subject, via, true
}

// sharingVerbs give their subject to the verb after "to".
var sharingVerbs = wordSet(`appear begin cease continue fail happen have need seem start stop tend try want`)

// own returns the subject that depends on word i. The parser can give a verb
// two: in "how many entries you may keep" the one next to the verb is right.
func (p parsed) own(i int) (subject int, ok bool) {
	for _, c := range p.children[i] {
		if p.words[c].Relation == "nsubj" && (c < i || !ok) {
			subject, ok = c, true
		}
	}
	return subject, ok
}

// auxiliary reports whether word i has an auxiliary verb, or a copula with one:
// "must name", "must be absolute".
func (p parsed) auxiliary(i int) bool {
	_, ok := p.child(i, "aux")
	return ok
}

// agree reports whether the verb at word i can share the subject of the word
// that it is joined to with "and". "The response counts the rows by state and
// hold reason" has two forms that do not fit together, and in "the id is short
// and named by a person" the participle has no subject of its own.
func (p parsed) agree(i, first int) bool {
	if p.auxiliary(i) || p.auxiliary(first) {
		return true
	}
	if p.past(i) && !p.past(first) {
		return false
	}
	if p.words[first].Tag != "VERB" || p.past(first) {
		return true
	}
	return p.base(i) == p.base(first)
}

// base reports a verb in its base form.
func (p parsed) base(i int) bool { return p.form(i) == strings.ToLower(p.words[i].Lemma) }

// participle reports a past form that describes the noun before it, as in "each
// entry learned from the record" and "a module named after it": it has no
// auxiliary verb and no object.
func (p parsed) participle(i int) bool {
	if !p.past(i) || p.auxiliary(i) {
		return false
	}
	switch p.words[i].Relation {
	case "root", "conj", "parataxis":
		_, object := p.child(i, "obj", "ccomp", "xcomp")
		return !object || strings.ToLower(p.words[i].Lemma) == "name"
	}
	return false // "the text that an open proposal asked for"
}

// numberFits reports whether a verb in the base form without an auxiliary verb
// has a subject in the plural.
func (p parsed) numberFits(i, subject int) bool {
	if !p.base(i) || p.auxiliary(i) || p.text.part(p.words[subject].Start).kind == partCode {
		return true
	}
	if _, more := p.child(subject, "conj"); more {
		return true
	}
	return p.words[subject].Tag != "PRON" && p.plural(subject)
}

// past reports whether word i is a verb in the past tense or a past participle.
func (p parsed) past(i int) bool {
	form, lemma := p.form(i), strings.ToLower(p.words[i].Lemma)
	return p.words[i].Tag == "VERB" && form != lemma && form != thirdPerson(lemma) && !strings.HasSuffix(form, "ing")
}

// thing reports whether word i is a thing: a code span, a noun that is no
// person, a name on the lists of things, "this", or "it" after a thing.
func (p parsed) thing(lists wordingLists, i int) bool {
	w := p.words[i]
	switch p.text.part(w.Start).kind {
	case partCode:
		return true
	case partPlaceholder:
		return false
	}
	lemma := strings.ToLower(w.Lemma)
	for _, c := range p.children[i] {
		if p.words[c].Relation == "conj" && lists.openNoun(p.form(c), strings.ToLower(p.words[c].Lemma)) {
			return false
		}
	}
	if quantityNouns[lemma] || containerNouns[lemma] {
		for _, c := range p.children[i] {
			if of, ok := p.child(c, "case"); ok && p.words[c].Relation == "nmod" && p.form(of) == "of" {
				return p.thing(lists, c)
			}
		}
		if quantityNouns[lemma] {
			return false
		}
	}
	switch w.Tag {
	case "NOUN":
		return !lists.openNoun(p.form(i), lemma)
	case "PROPN":
		return lists.things[p.form(i)] || lists.things[lemma]
	case "PRON", "DET":
		// "This tells you" is about what the text before it describes.
		return p.form(i) == "this" || p.form(i) == "it" && p.thingBefore(lists, i)
	}
	return false
}

// thingBefore reports whether "it" at word i can only stand for a thing: this
// sentence or the one before it has a thing ahead of the word, and no agent,
// team or organization.
func (p parsed) thingBefore(lists wordingLists, i int) bool {
	found := false
	for j := i - 1; j >= 0 && p.sentences[j] >= p.sentences[i]-1; j-- {
		w := p.words[j]
		form, lemma := p.form(j), strings.ToLower(w.Lemma)
		switch {
		case p.text.part(w.Start).kind == partCode:
			found = true
		case lists.people[form] || lists.people[lemma] || itNouns[lemma]:
			return false
		case w.Tag == "PROPN":
			found = found || lists.things[form] || lists.things[lemma]
		case w.Tag == "NOUN" && !quantityNouns[lemma] && !personNouns[lemma]:
			if lists.openNoun(form, lemma) {
				return false
			}
			found = true
		}
	}
	return found
}

// withPerson reports whether a person stands after "with" in the clause of the
// verb at word i.
func (p parsed) withPerson(lists wordingLists, i int) bool {
	for _, c := range p.children[i] {
		if !strings.HasPrefix(p.words[c].Relation, "obl") {
			continue
		}
		if with, ok := p.child(c, "case"); ok && p.form(with) == "with" && lists.person(p.form(c)) {
			return true
		}
	}
	return false
}

// GrammarCanaries are known-bad inputs for the grammar rule.
func GrammarCanaries() []Canary {
	return []Canary{{Name: "a thing described as a person", Block: CanaryBlock("`kapi.yaml` says which language it is in."), Expect: CategoryThingSubject}}
}
