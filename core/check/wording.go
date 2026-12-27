package check

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/comment"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
)

// PlainWordingID is the source-side checker that finds things described as
// people: "the file says", "each finding names its place".
const PlainWordingID = "plain-wording"

// CategoryThingAsPerson is a thing with a verb that fits only a person. `kapi
// check` reports it under [FamilyWording], as `wording.thing-as-person`.
const CategoryThingAsPerson = "thing-as-person"

// CategoryProjectVerb is a thing with a verb from the project's own list
// ([WordingOptions.Verbs]), reported as `wording.project-verb`.
const CategoryProjectVerb = "project-verb"

// WordingRule states the plain-wording rule in one paragraph, for the places
// that give a writer the rules before the text exists.
const WordingRule = "Things do not act like people. Only people and agents say, name, know, think, understand, decide, ask, " +
	"answer, refuse, want, learn or remember, or share something with others. For a file, a rule, a page or a program, use the verb for what happens: " +
	"\"the file sets the language\", not \"the file says which language it is in\"."

// WordingOptions are a project's settings for the plain-wording checker.
type WordingOptions struct {
	// Fails makes a finding fail a check. Unset, findings are reported only.
	Fails bool
	// People are words that mean a person in this project, although the
	// checker lists them as things: "server" in a restaurant's content.
	People []string
	// Things are words the checker treats as things in addition to its own
	// list, such as the names of a project's products.
	Things []string
	// Verbs are verbs the project does not use for a thing, in their base
	// form, each with the verbs to use instead.
	Verbs map[string][]string
}

// WordingRuleWith is [WordingRule] with the project's own verbs.
func WordingRuleWith(verbs map[string][]string) string {
	if len(verbs) == 0 {
		return WordingRule
	}
	var own []string
	for _, verb := range slices.Sorted(maps.Keys(verbs)) {
		if instead := verbs[verb]; len(instead) > 0 {
			verb += " (use " + orList(instead) + ")"
		}
		own = append(own, verb)
	}
	return WordingRule + " In this project, do not use these verbs for a thing either: " + strings.Join(own, ", ") + "."
}

// personVerb is one verb that fits only a person, in the forms it can take
// after a subject, with verbs that fit a thing.
type personVerb struct {
	base, third, past string
	// instead are fitting verbs in their base form.
	instead []string
	// noun reports that a form is also a noun ("file names", "the answers"),
	// so the checker needs an object after it.
	noun bool
	// withPerson reports that the verb fits a thing too, unless a person
	// follows after "with": two programs share a cache, but only a person
	// shares a file with a colleague.
	withPerson bool
	// project reports a verb of the project's own list.
	project bool
}

var personVerbs = []personVerb{
	{base: "say", third: "says", past: "said", instead: []string{"show", "state", "set"}},
	{base: "tell", third: "tells", past: "told", instead: []string{"show", "describe"}},
	{base: "name", third: "names", past: "named", instead: []string{"list", "contain", "set"}, noun: true},
	{base: "know", third: "knows", past: "known", instead: []string{"have", "read", "store"}},
	{base: "decide", third: "decides", past: "decided", instead: []string{"determine", "set", "control"}},
	{base: "ask", third: "asks", past: "asked", instead: []string{"require", "prompt for", "request"}, noun: true},
	{base: "answer", third: "answers", past: "answered", instead: []string{"return", "give"}, noun: true},
	{base: "refuse", third: "refuses", past: "refused", instead: []string{"reject", "block"}},
	{base: "want", third: "wants", past: "wanted", instead: []string{"need", "require", "expect"}, noun: true},
	{base: "learn", third: "learns", past: "learned", instead: []string{"read", "receive", "detect"}},
	{base: "remember", third: "remembers", past: "remembered", instead: []string{"store", "keep"}},
	{base: "forget", third: "forgets", past: "forgotten", instead: []string{"delete", "drop"}},
	{base: "think", third: "thinks", past: "thought", instead: []string{"treat it as", "expect"}},
	{base: "believe", third: "believes", past: "believed", instead: []string{"treat it as", "expect"}},
	{base: "understand", third: "understands", past: "understood", instead: []string{"support", "read", "accept"}},
	{base: "guess", third: "guesses", past: "guessed", instead: []string{"estimate", "detect"}, noun: true},
	{base: "notice", third: "notices", past: "noticed", instead: []string{"detect", "find"}, noun: true},
	{base: "judge", third: "judges", past: "judged", instead: []string{"check", "compare", "rate"}, noun: true},
	{base: "insist", third: "insists", past: "insisted", instead: []string{"require"}},
	{base: "complain", third: "complains", past: "complained", instead: []string{"report an error", "fail"}},
	{base: "promise", third: "promises", past: "promised", instead: []string{"guarantee", "provide"}, noun: true},
	{base: "owe", third: "owes", past: "owed", instead: []string{"need", "require"}},
	{base: "speak", third: "speaks", past: "spoken", instead: []string{"use", "support"}},
	{base: "talk", third: "talks", past: "talked", instead: []string{"connect", "send requests"}},
	{base: "share", third: "shares", past: "shared", instead: []string{"send", "store", "provide"}, withPerson: true},
}

type verbForm int

const (
	formThird verbForm = iota
	formBase
	formPast
)

type verbUse struct {
	verb *personVerb
	form verbForm
}

// verbForms maps each form of each verb to its use.
var verbForms = formsOf(personVerbs)

func formsOf(verbs []personVerb) map[string]verbUse {
	m := map[string]verbUse{}
	for i := range verbs {
		v := &verbs[i]
		m[v.base], m[v.third], m[v.past] = verbUse{v, formBase}, verbUse{v, formThird}, verbUse{v, formPast}
	}
	return m
}

// projectVerbForms are the built-in verbs with the project's own. A verb of the
// project replaces a built-in one.
func projectVerbForms(verbs map[string][]string) map[string]verbUse {
	if len(verbs) == 0 {
		return verbForms
	}
	own := make([]personVerb, 0, len(verbs))
	for base, instead := range verbs {
		own = append(own, personVerb{
			base: base, third: conjugate(base, formThird), past: conjugate(base, formPast), instead: instead, project: true,
		})
	}
	m := maps.Clone(verbForms)
	maps.Copy(m, formsOf(own))
	return m
}

func wordSet(words string) map[string]bool {
	m := map[string]bool{}
	for w := range strings.FieldsSeq(words) {
		m[w] = true
	}
	return m
}

// thingNouns are words for the parts of software and documents, in the
// singular. A word that often means a person, a team or an organization is
// left out ("client", "editor", "company", "model"), so a text about people
// gets no finding.
var thingNouns = wordSet(`
	api app application archive argument array attribute badge banner binary block body boolean branch browser
	bucket buffer build bundle button byte cache catalog cell changelog chart check checkbox class cli code column
	command commit compiler component computer config configuration constant container cookie counter database
	dataset default definition dependency device diagram dialog diff directory docs document documentation
	element endpoint engine entry environment error event example exception expression extension field file filter
	finding flag folder footer form format formatter framework function graph guide header heading hook icon id
	identifier image index input installer interface job key label language layout library line link linter list
	log manifest manual map memory menu merge message metadata method migration module name namespace node
	notification object operator option output package page panel paragraph parameter parser patch path payload
	pattern phone pipeline placeholder plugin popup preset preview process profile program prompt property
	protocol query queue readme record registry release report repository repo request resource response result
	route router row rule runtime schema screen script sdk section selector sentence server service session
	setting shell sidebar site snapshot snippet software source specification spec state statement status step
	store string subcommand suite summary switch symbol system tab table tag task template terminal test text
	theme thread timeout title toggle token toolbar tool tooltip transaction tree trigger type unit update url
	validator value variable version view warning webhook website widget window workflow wrapper
`)

// personNouns are words for people, agents and groups of people, in the
// singular, for the clause before a verb.
var personNouns = wordSet(`
	i you we they he she who someone somebody anyone anybody everyone everybody nobody no-one
	person people user reader reviewer translator author owner developer team member admin administrator agent
	assistant editor writer maintainer contributor customer visitor colleague engineer manager proposer approver
	operator employee expert speaker participant student teacher company organization
`)

// itNouns are the person nouns that a later "it" can stand for.
var itNouns = wordSet(`agent assistant team company organization`)

// clauseWords open a clause of their own, so the subject of a verb after one
// starts behind it.
var clauseWords = wordSet(`
	that which who whom whose when where while if because and but so or until unless before after as whether what
	how why since though although than then once whatever whichever wherever whenever
`)

var prepositions = wordSet(`
	of in on at for from with without by to into onto about under over between through during against per via
	inside outside behind beside beneath above below across along around within upon
`)

// adverbs may stand between a subject and its verb.
var adverbs = wordSet(`
	also then only always never still now already itself themselves just often usually sometimes first later both
	simply explicitly automatically directly not
`)

// openers may stand before the subject of a sentence.
var openers = wordSet(`
	otherwise then here there now today instead also still only first second third next finally again afterwards
	usually often sometimes normally
`)

var auxiliaries = wordSet(`
	does do did can cannot will would must may might should could
	doesn't don't didn't can't won't wouldn't mustn't shouldn't couldn't
`)

var determiners = wordSet(`the a an this these that those each every any all some no one two both its their your our his her my another`)

// objectWords can start the object of a verb whose form is also a noun, which
// separates "the page names the file" from "the file names in the list".
var objectWords = wordSet(`
	the a an this these its their your our each every any one two both no another it them itself what which whether
	how where when why who
`)

type wordToken struct {
	// text is the lower-case word, "`" for a code span, or the character of a
	// mark that ends a clause.
	text       string
	start, end int
	kind       tokenKind
}

type tokenKind int

const (
	tokenWord tokenKind = iota
	// tokenCode is an inline code span, which is always a thing.
	tokenCode
	// tokenOpaque is a placeholder, whose content the checker cannot read.
	tokenOpaque
	// tokenBreak ends a clause.
	tokenBreak
)

// wordingTokens divides the hygiene text of runs into words, code spans and
// marks. The marks of emphasis and links are left out.
func wordingTokens(view *model.HygieneView) []wordToken {
	text := view.Text()
	var out []wordToken
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		switch {
		case r == model.ObjectReplacement:
			run, ok := view.Code(i)
			switch {
			case ok && run.PcOpen != nil && run.PcOpen.Type == model.TypeInlineCode:
				out = append(out, wordToken{"`", i, i + size, tokenCode})
			case ok && (run.PcOpen != nil || run.PcClose != nil):
			default:
				out = append(out, wordToken{"", i, i + size, tokenOpaque})
			}
			i += size
		case r == '`':
			end := strings.IndexByte(text[i+size:], '`')
			if end < 0 {
				i += size
				continue
			}
			stop := i + size + end + 1
			out = append(out, wordToken{"`", i, stop, tokenCode})
			i = stop
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			j := i + size
			for j < len(text) {
				n, s := utf8.DecodeRuneInString(text[j:])
				inner := n == '\'' || n == '’' || n == '-' || n == '_' || n == '.' || n == '/'
				if inner {
					next, _ := utf8.DecodeRuneInString(text[j+s:])
					inner = unicode.IsLetter(next) || unicode.IsDigit(next)
				}
				if !unicode.IsLetter(n) && !unicode.IsDigit(n) && !inner {
					break
				}
				j += s
			}
			out = append(out, wordToken{strings.ToLower(strings.ReplaceAll(text[i:j], "’", "'")), i, j, tokenWord})
			i = j
		case r == '–' || r == '—' || strings.ContainsRune(".,;:!?()[]{}|<>=\"“”\n", r):
			out = append(out, wordToken{string(r), i, i + size, tokenBreak})
			i += size
		default:
			i += size
		}
	}
	return out
}

// singular is the singular of a noun, as far as the word lists need it.
func singular(w string) string {
	switch {
	case strings.HasSuffix(w, "ies") && len(w) > 4:
		return w[:len(w)-3] + "y"
	case strings.HasSuffix(w, "sses"), strings.HasSuffix(w, "xes"), strings.HasSuffix(w, "ches"), strings.HasSuffix(w, "shes"):
		return w[:len(w)-2]
	case strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") && !strings.HasSuffix(w, "us") && len(w) > 2:
		return w[:len(w)-1]
	}
	return w
}

// wordingLists are the word lists of one checker: the built-in ones with the
// project's own.
type wordingLists struct {
	people, things map[string]bool
	verbs          map[string]verbUse
}

func newWordingLists(o WordingOptions) wordingLists {
	set := func(words []string) map[string]bool {
		m := map[string]bool{}
		for _, w := range words {
			m[strings.ToLower(strings.TrimSpace(w))] = true
		}
		return m
	}
	return wordingLists{people: set(o.People), things: set(o.Things), verbs: projectVerbForms(o.Verbs)}
}

func (l wordingLists) person(w string) bool {
	s := singular(w)
	return l.people[w] || l.people[s] || (!l.things[w] && (personNouns[w] || personNouns[s]))
}

// thing reports a word that is a thing, and whether it is a plural.
func (l wordingLists) thing(t wordToken) (thing, plural bool) {
	if t.kind == tokenCode {
		return true, false
	}
	if t.kind != tokenWord || l.person(t.text) {
		return false, false
	}
	if l.things[t.text] || thingNouns[t.text] {
		return true, false
	}
	s := singular(t.text)
	return l.things[s] || thingNouns[s], true
}

// personVerbUse is one place where a thing has a verb that fits only a person.
type personVerbUse struct {
	verb       verbUse
	start, end int
	// from and to bound the phrase a reader is shown: the subject with its
	// verb, or the verb with the thing after "by".
	from, to int
}

// personVerbUses finds the places in the tokens of one text.
//
// The checker reads no grammar. It reports a verb only when the clause before
// it holds a noun phrase it can recognize as a thing, so it misses uses rather
// than reporting a sentence about a person.
func (l wordingLists) personVerbUses(tokens []wordToken) []personVerbUse {
	var out []personVerbUse
	for i, t := range tokens {
		if t.kind != tokenWord {
			continue
		}
		use, ok := l.verbs[t.text]
		if !ok {
			continue
		}
		if use.form == formPast {
			if last, ok := l.passiveByThing(tokens, i); ok && !use.verb.withPerson {
				out = append(out, personVerbUse{use, t.start, t.end, t.start, tokens[last].end})
			}
			continue
		}
		at, aux := i, false
		for at > 0 && tokens[at-1].kind == tokenWord && (adverbs[tokens[at-1].text] || auxiliaries[tokens[at-1].text]) {
			at--
			aux = aux || auxiliaries[tokens[at].text]
		}
		// "a guide to learn from" has no subject before its verb.
		if at > 0 && tokens[at-1].text == "to" {
			continue
		}
		subject, plural, ok := l.thingSubject(tokens[:at])
		if !ok {
			subject, ok = l.thingBeforeInsertion(tokens[:at])
		}
		if !ok {
			continue
		}
		// "the file names" needs a third person, "the files name" a plural and
		// "the file must name" an auxiliary verb.
		if use.form == formBase && !plural && !aux || use.form == formThird && (plural || aux) {
			continue
		}
		if use.verb.noun && !objectFollows(tokens, i) || use.verb.withPerson && !l.withPersonFollows(tokens, i) {
			continue
		}
		out = append(out, personVerbUse{use, t.start, t.end, tokens[subject].start, t.end})
	}
	return out
}

// thingSubject reports whether the clause that ends the tokens has a thing as
// its subject, whether that subject is a plural, and the token it opens with.
func (l wordingLists) thingSubject(tokens []wordToken) (from int, plural, ok bool) {
	end := len(tokens)
	// "the file, which names" and "a file that names" take the noun before.
	relative := false
	if end > 0 && tokens[end-1].kind == tokenWord && (tokens[end-1].text == "which" || tokens[end-1].text == "that") {
		relative = true
		end--
		if end > 0 && tokens[end-1].text == "," {
			end--
		}
	}
	start := end
	for start > 0 {
		p := tokens[start-1]
		if p.kind == tokenBreak || p.kind == tokenWord && clauseWords[p.text] {
			break
		}
		start--
	}
	clause := tokens[start:end]
	if len(clause) == 0 {
		return 0, false, false
	}
	if clause[len(clause)-1].text == "it" && !relative {
		// "The assistant rewrites the text. It asks you first." is about an agent.
		return start, false, len(clause) == 1 && !slices.ContainsFunc(tokens[:start], func(t wordToken) bool {
			return t.kind == tokenWord && (l.people[t.text] || itNouns[singular(t.text)])
		})
	}
	if slices.ContainsFunc(clause, func(t wordToken) bool {
		return t.kind == tokenOpaque || t.kind == tokenWord && l.person(t.text)
	}) {
		return 0, false, false
	}
	if relative {
		thing, plural := l.thing(clause[len(clause)-1])
		return end - 1, plural, thing
	}
	// The head of "the rule for a file" stands before the preposition. A
	// clause that opens with a preposition has its subject at the end.
	head := len(clause) - 1
	if p := slices.IndexFunc(clause, func(t wordToken) bool { return t.kind == tokenWord && prepositions[t.text] }); p > 0 {
		head = p - 1
	} else if p == 0 {
		d := head
		for d > 0 && !determiners[clause[d].text] {
			d--
		}
		if d == 0 {
			return 0, false, false
		}
		clause, start = clause[d:], start+d
		head = len(clause) - 1
	}
	for head > 0 && openers[clause[0].text] {
		clause, start, head = clause[1:], start+1, head-1
	}
	thing, plural := l.thing(clause[head])
	if !thing {
		return 0, false, false
	}
	// A subject opens with a determiner or is a bare plural, a code span or a
	// name of the project's own. A determiner further in opens a second noun
	// phrase, as in "the table lists the file names", whose verb comes before.
	first := clause[0]
	if !determiners[first.text] && first.kind != tokenCode && !(plural && head == 0) && !l.things[clause[head].text] {
		return 0, false, false
	}
	for i := 1; i <= head; i++ {
		if determiners[clause[i].text] && !determiners[clause[i-1].text] {
			return 0, false, false
		}
	}
	return start, plural, true
}

// maxInsertion is the longest insertion between commas, in words, that
// thingBeforeInsertion steps over.
const maxInsertion = 8

// thingBeforeInsertion reports a singular thing whose verb follows an insertion
// between commas, as in "the server, built for teams, shares", and the token it
// opens with. A plural is left out: "in the files, for example, name the
// language" tells the reader what to do.
func (l wordingLists) thingBeforeInsertion(tokens []wordToken) (from int, ok bool) {
	comma := func(t wordToken) bool { return t.kind == tokenBreak && t.text == "," }
	end := len(tokens) - 1
	if end < 0 || !comma(tokens[end]) {
		return 0, false
	}
	open := end - 1
	for open >= 0 && tokens[open].kind != tokenBreak {
		open--
	}
	if open < 1 || !comma(tokens[open]) || end-open-1 > maxInsertion || tokens[open-1].text == "it" {
		return 0, false
	}
	from, plural, ok := l.thingSubject(tokens[:open])
	return from, ok && !plural
}

// passiveByThing reports "named by the file" at tokens[i], and the token the
// thing ends with.
func (l wordingLists) passiveByThing(tokens []wordToken, i int) (last int, ok bool) {
	if i+2 >= len(tokens) || tokens[i+1].text != "by" {
		return 0, false
	}
	j := i + 2
	if tokens[j].kind == tokenCode {
		return j, true
	}
	if !determiners[tokens[j].text] {
		return 0, false
	}
	// The head of the noun phrase is its last word before a break, a
	// preposition or a clause.
	last = -1
	for j++; j < len(tokens); j++ {
		t := tokens[j]
		if t.kind == tokenBreak || t.kind == tokenOpaque || t.kind == tokenWord && (prepositions[t.text] || clauseWords[t.text]) {
			break
		}
		if t.kind == tokenWord && l.person(t.text) {
			return 0, false
		}
		if thing, _ := l.thing(t); !thing {
			if last >= 0 {
				break
			}
			continue
		}
		last = j
	}
	return last, last >= 0
}

// objectFollows reports whether an object can follow the verb at tokens[i].
func objectFollows(tokens []wordToken, i int) bool {
	if i+1 >= len(tokens) {
		return false
	}
	n := tokens[i+1]
	return n.kind == tokenCode || n.kind == tokenOpaque || n.kind == tokenWord && (objectWords[n.text] || n.text == "for" && tokens[i].text != "names" && tokens[i].text != "answers")
}

// withPersonFollows reports whether the clause after the verb at tokens[i] has
// a person after "with": "shares the terms with your team".
func (l wordingLists) withPersonFollows(tokens []wordToken, i int) bool {
	with := false
	for _, t := range tokens[i+1:] {
		if t.kind == tokenBreak && t.text != "," || t.kind == tokenWord && clauseWords[t.text] && t.text != "and" && t.text != "or" {
			return false
		}
		// "the cells that share an edge with cell i" has a variable, not a person.
		if with && t.kind == tokenWord && t.text != "i" && l.person(t.text) {
			return true
		}
		with = with || t.kind == tokenWord && t.text == "with"
	}
	return false
}

// instead renders the fitting verbs in the form of the one they replace.
func (u verbUse) instead() string {
	words := make([]string, len(u.verb.instead))
	for i, w := range u.verb.instead {
		words[i] = strconv.Quote(conjugate(w, u.form))
	}
	return orList(words)
}

// orList joins words as in "a, b or c".
func orList(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " or " + words[len(words)-1]
}

// finding returns the category, the message and the suggestion for the phrase
// with the verb.
func (u verbUse) finding(phrase string) (category, message, suggestion string) {
	if !u.verb.project {
		return CategoryThingAsPerson, fmt.Sprintf("%q describes a thing as a person", phrase),
			"Use the verb for what happens, such as " + u.instead()
	}
	message = fmt.Sprintf("%q: this project does not use %q for a thing", phrase, u.verb.base)
	if len(u.verb.instead) == 0 {
		return CategoryProjectVerb, message, "Use the verb for what happens"
	}
	return CategoryProjectVerb, message, "Use " + u.instead()
}

// conjugate puts a verb of the suggestion lists in a form.
func conjugate(verb string, form verbForm) string {
	first, rest, _ := strings.Cut(verb, " ")
	if rest != "" {
		rest = " " + rest
	}
	switch form {
	case formThird:
		return thirdPerson(first) + rest
	case formPast:
		return pastParticiple(first) + rest
	}
	return verb
}

func thirdPerson(verb string) string {
	switch {
	case verb == "have":
		return "has"
	case verb == "be":
		return "is"
	case endsInConsonantY(verb):
		return verb[:len(verb)-1] + "ies"
	}
	for _, end := range []string{"s", "x", "z", "ch", "sh", "o"} {
		if strings.HasSuffix(verb, end) {
			return verb + "es"
		}
	}
	return verb + "s"
}

func pastParticiple(verb string) string {
	if past, ok := irregularPast[verb]; ok {
		return past
	}
	switch {
	case endsInConsonantY(verb):
		return verb[:len(verb)-1] + "ied"
	case strings.HasSuffix(verb, "e"):
		return verb + "d"
	}
	return verb + "ed"
}

func endsInConsonantY(verb string) bool {
	return len(verb) > 1 && verb[len(verb)-1] == 'y' && !strings.ContainsRune("aeiou", rune(verb[len(verb)-2]))
}

var irregularPast = map[string]string{
	"show": "shown", "set": "set", "have": "had", "read": "read", "control": "controlled", "keep": "kept", "give": "given",
	"drop": "dropped", "find": "found", "send": "sent", "be": "been", "hold": "held", "sit": "sat", "stand": "stood",
	"see": "seen", "choose": "chosen", "take": "taken", "bring": "brought", "get": "got", "go": "gone", "come": "come",
	"write": "written", "make": "made", "speak": "spoken", "tell": "told", "let": "let", "put": "put", "lose": "lost",
}

// NewPlainWordingTool creates the checker that finds things described as
// people in English text. The caller decides whether the text is English. The
// comments in source files are left out.
func NewPlainWordingTool(o WordingOptions) *tool.BaseTool {
	lists := newWordingLists(o)
	t := &tool.BaseTool{
		ToolName:        PlainWordingID,
		ToolDescription: "Finds things described as people in English source content (\"the file says\")",
	}
	t.Annotate = func(v tool.BlockView) error {
		if !v.Translatable() || v.Type() == comment.BlockType && v.Property(comment.PropLanguage) != "" {
			return nil
		}
		view := model.NewHygieneView(v.SourceRuns())
		var findings []Finding
		for _, use := range lists.personVerbUses(wordingTokens(view)) {
			word := view.Text()[use.start:use.end]
			// A code span stands in the text as one mark, so the phrase is
			// read from the runs.
			phrase := strings.Join(strings.Fields(view.Range(use.from, use.to).TextIn(v.SourceRuns())), " ")
			category, message, suggestion := use.verb.finding(phrase)
			findings = append(findings, Finding{
				Category:     category,
				Fails:        o.Fails,
				Message:      message,
				Suggestion:   suggestion,
				OriginalText: word,
				Position:     view.Range(use.start, use.end),
			})
		}
		Annotate(v, PlainWordingID, findings)
		return nil
	}
	return t
}

// WordingCanaries are known-bad inputs for the plain-wording checker. A
// project's settings can make a listed thing a person, so each canary has a
// code span as its subject.
func WordingCanaries() []Canary {
	return []Canary{{Name: "a thing described as a person", Block: CanaryBlock("`kapi.yaml` says which language it is in."), Expect: CategoryThingAsPerson}}
}
