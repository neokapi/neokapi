package check

import "strings"

// The nouns that the grammar rule leaves alone. A noun on none of these lists
// is a thing, so the lists cover the common words for people of general English
// as well as those of software texts. A project adds its own under
// `defaults.wording.people` and `things`.

// peopleNouns are words for a person, a group of people, an organization, a
// place that acts through people, or an animal, in the singular.
var peopleNouns = wordSet(`
	man woman child kid baby boy girl adult teenager youth guy lady gentleman human individual
	mother father mom mum dad parent son daughter brother sister sibling wife husband spouse uncle aunt cousin
	nephew niece grandmother grandfather grandparent grandchild relative ancestor widow
	friend neighbor neighbour buddy mate fellow pal roommate classmate teammate companion ally enemy rival peer
	stranger guest host hostess tourist resident citizen immigrant migrant refugee native civilian human
	client patient tenant applicant candidate nominee recipient beneficiary respondent correspondent opponent
	proponent adolescent agent president vice-president chief boss executive ceo cto cfo chair
	secretary minister senator governor mayor official officer delegate representative ambassador diplomat
	politician democrat republican conservative liberal activist advocate lawyer attorney judge jury witness
	defendant plaintiff prosecutor cop police detective sheriff soldier marine sailor pilot captain colonel
	major general sergeant lieutenant commander veteran troop guard spy hostage prisoner criminal thief suspect
	victim terrorist militant rebel insurgent extremist
	doctor nurse surgeon dentist therapist physician vet veterinarian pharmacist professor scholar pupil
	graduate undergraduate intern trainee mentor coach tutor instructor principal dean faculty
	staff crew personnel workforce attendee trustee nominee committee employee franchisee licensee
	scientist researcher analyst consultant accountant assistant attendant merchant immigrant servant sergeant
	architect mechanic plumber electrician carpenter chef cook clerk receptionist librarian janitor
	journalist columnist critic poet artist actor actress musician singer celebrity star hero heroine athlete
	champion fan follower audience spectator crowd viewer listener subscriber consumer shopper buyer seller
	owner holder donor sponsor investor shareholder stakeholder partner contractor supplier vendor competitor
	expert specialist professional novice beginner newbie amateur volunteer hacker attacker coder dev programmer
	king queen prince princess lord emperor god goddess saint priest pastor bishop pope monk nun rabbi imam
	cleric prophet christian muslim jew hindu buddhist atheist believer angel devil witch ghost
	idiot fool jerk liar moron genius loser winner nobody somebody
	folk people public society community population majority minority generation nation country
	tribe family household couple gang mob team squad party group circle camp
	government administration ministry department agency authority bureau commission council board committee
	court congress parliament senate cabinet army navy military force regime
	company corporation opposition organization organisation association institution institute foundation union federation
	league club band orchestra choir firm startup business enterprise manufacturer retailer publisher bank
	insurer airline hospital clinic university college school academy church mosque temple embassy hotel
	restaurant shop media press newspaper management leadership marketing finance legal hr engineering sales
	procurement support helpdesk
	city town village county province district neighborhood neighbourhood world
	dog cat puppy kitten bird horse parrot parakeet cow pig rat animal pet creature monster alien
	heart mind soul brain gut time caller sender receiver requester issuer signer verifier other
	model bot chatbot player speaker presenter narrator
`)

// machineNouns are words in "-er" and "-or" for parts of software and
// documents. Any other word with these endings can be a person.
var machineNouns = wordSet(`
	answer adapter allocator accessor analyzer analyser balancer bootloader builder bundler calculator calendar
	checker chapter classifier cluster collector comparator connector constructor 
	container controller converter corner counter coordinator crawler cursor debugger decoder decorator
	descriptor detector disclaimer dispatcher divider emulator encoder enumerator error executor explorer
	exporter extractor factor fetcher finder folder formatter generator handler header helper highlighter hypervisor
	importer indexer indicator inspector installer interceptor interpreter iterator launcher layer ledger letter
	lexer linker loader locator logger marker matcher matter merger minifier mirror modifier monitor newsletter
	number observer offer optimizer order organizer paper parameter picker placeholder planner plotter pointer poster
	preprocessor printer processor profiler punctuator recorder reducer register renderer
	reporter resolver responder runner sampler scanner scheduler scraper segmenter selector sensor
	separator serializer simulator sitter slider solver sorter spinner splitter stemmer sticker 
	swapper syncer tagger ticker timer tokenizer tracer tracker transformer transpiler trigger tuner updater
	uploader vector walker watcher wrapper character
`)

// quantityNouns and containerNouns stand for the noun after "of": "one of those
// emails", "a list of the users". A quantity without one can stand for people.
var (
	quantityNouns = wordSet(`
		one each either neither none all any some both most many few several half third quarter majority minority lot
		bunch handful dozen hundred thousand percent percentage pair couple rest remainder
	`)
	containerNouns = wordSet(`collection group kind list number part portion range series set sort type variety`)
)

// criterionNouns are words for what identifies or measures something. After
// "named by", "known by" and "judged by" they give the criterion: "a file named
// by its path".
var criterionNouns = wordSet(`
	name id identifier number title path key date order size length weight score hash index position prefix suffix
	appearance cover merit result outcome word
`)

// openNoun reports a noun that can stand for people, so the rule reports
// nothing about it. The project's own lists come first.
func (l wordingLists) openNoun(form, lemma string) bool {
	for _, w := range []string{form, lemma} {
		if l.things[w] {
			return false
		}
	}
	if l.person(form) || l.person(lemma) {
		return true
	}
	// "co-author" and "sub-agent" take the last part.
	if i := strings.LastIndexByte(lemma, '-'); i >= 0 {
		lemma = lemma[i+1:]
		if l.person(lemma) {
			return true
		}
	}
	if peopleNouns[lemma] {
		return true
	}
	if thingNouns[lemma] || strings.HasSuffix(lemma, "list") {
		return false
	}
	// "autolinker" is a linker.
	for i := range len(lemma) - 4 {
		if machineNouns[lemma[i:]] {
			return false
		}
	}
	for _, end := range []string{"er", "or", "ist", "ian", "man", "men", "woman", "women", "person", "people"} {
		if len(lemma) > len(end)+1 && strings.HasSuffix(lemma, end) {
			return true
		}
	}
	return false
}
