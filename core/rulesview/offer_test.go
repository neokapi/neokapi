package rulesview

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// clientBlocks is a project's source about clients.
func clientBlocks(questions ...Decision) *Source {
	var blocks []Block
	for _, text := range []string{"Ask the client.", "Two clients wait.", "The client portal", "He purchased it.", "Nothing here."} {
		blocks = append(blocks, Block{Path: "a.md", Doc: "a.md", Key: text, Text: text})
	}
	return SourceOf(WantedBy(questions), blocks)
}

func offers(forms []profile.FormOffer) []string {
	out := []string{}
	for _, f := range forms {
		out = append(out, f.String())
	}
	return out
}

// A question shows the regular forms its rule leaves out. Its own consequence is
// for the word alone, and the offer has the one for the word with the forms.
func TestCounterFill_OffersForms(t *testing.T) {
	d := suggestion(Item{ID: "w", Subject: term("guest", "client")}, contextop.Scope{})
	c := Counter{Source: clientBlocks(d), Language: "en-US"}
	c.Fill(&d)
	assert.Equal(t, `If you keep it: "client" becomes a finding in 2 blocks. Applies to .`, d.Consequence)
	require.NotNil(t, d.Also)
	assert.Equal(t, "clients → guests", d.Also.String())
	assert.Equal(t, `If you keep it: "client" or "clients" becomes a finding in 3 blocks. Applies to .`, d.Also.Consequence)
	assert.Equal(t, 2, d.Reported.Blocks)
	assert.Equal(t, 3, d.Also.Reported.Blocks)

	// A person who left the form out reads what the rest does.
	kept := c.Consequence(d, -1, "", []profile.FormOffer{})
	assert.Equal(t, d.Consequence, kept.Consequence)
	assert.Nil(t, kept.Also)
	kept = c.Consequence(d, -1, "", d.Also.Forms)
	assert.Equal(t, d.Also.Consequence, kept.Consequence)
	kept = c.Consequence(d, -1, "", []profile.FormOffer{{Word: "client", Form: "customers", Replacement: "guests"}})
	assert.Equal(t, d.Consequence, kept.Consequence, "a form of another word is no part of the rule")

	kept = c.Consequence(d, -1, "visitor", nil)
	assert.Equal(t, `If you keep "visitor": "client" becomes a finding in 2 blocks. Applies to .`, kept.Consequence)
	assert.Equal(t, "clients → visitors", kept.Also.String())

	again := suggestion(Item{ID: "w", Subject: term("guest", "client")}, contextop.Scope{})
	c.Place(&again)
	assert.Nil(t, again.Also, "nothing is offered before the source is read")
}

func TestCounterFill_OffersFormsOfWhom(t *testing.T) {
	inLanguage := func(s optypes.Subject, language model.LocaleID) optypes.Subject {
		s.Entry = &optypes.TermEntry{Locale: language}
		return s
	}
	exact := term("guest", "client")
	exact.Term.Exact = true
	for _, tc := range []struct {
		name     string
		subject  optypes.Subject
		language model.LocaleID
		taken    []termtypes.Concept
		want     []string
	}{
		{name: "a project in English", subject: term("guest", "client"), language: "en", want: []string{"clients → guests"}},
		{name: "a project in German", subject: term("Gast", "Kunde"), language: "de", want: []string{}},
		{name: "a project with no language", subject: term("guest", "client"), want: []string{}},
		{name: "an English word in a German project", subject: inLanguage(term("guest", "client"), "en-GB"), language: "de", want: []string{"clients → guests"}},
		{name: "a German word in an English project", subject: inLanguage(term("Gast", "client"), "de"), language: "en", want: []string{}},
		{name: "a name", subject: term("Beacon", "Lighthouse"), language: "en", want: []string{}},
		{name: "a rule marked exact", subject: exact, language: "en", want: []string{}},
		{name: "a past form that the texts write", subject: term("buy", "purchase"), language: "en", want: []string{"purchases → buys", "purchased", "purchasing → buying"}},
		{
			name: "a form that is a term", subject: term("guest", "client"), language: "en", want: []string{},
			taken: []termtypes.Concept{{Terms: []termtypes.Term{{Text: "Clients", Locale: "en-US"}}}},
		},
		{
			name: "a form of another term", subject: term("guest", "client"), language: "en", want: []string{},
			taken: []termtypes.Concept{{Terms: []termtypes.Term{{Text: "client", Locale: "en", Forms: []string{"clients"}}}}},
		},
		{
			name: "a term in another language", subject: term("guest", "client"), language: "en", want: []string{"clients → guests"},
			taken: []termtypes.Concept{{Terms: []termtypes.Term{{Text: "clients", Locale: "fr"}}}},
		},
		{
			name: "a name to keep as the word to write", subject: term("guest", "client"), language: "en", want: []string{},
			taken: []termtypes.Concept{{DoNotTranslate: true, Terms: []termtypes.Term{{Text: "guest", Locale: "en", Status: model.TermPreferred}}}},
		},
		{
			name: "a name to keep as the word to avoid", subject: term("guest", "client"), language: "en", want: []string{},
			taken: []termtypes.Concept{{DoNotTranslate: true, Terms: []termtypes.Term{{Text: "client", Locale: "en", Status: model.TermPreferred}}}},
		},
		{
			name: "a name to keep with a capital", subject: term("guest", "client"), language: "en", want: []string{"clients → guests"},
			taken: []termtypes.Concept{{DoNotTranslate: true, Terms: []termtypes.Term{{Text: "Guest", Locale: "en", Status: model.TermPreferred}}}},
		},
		{
			name: "a word to avoid in the concept of a name", subject: term("guest", "client"), language: "en", want: []string{"clients → guests"},
			taken: []termtypes.Concept{{DoNotTranslate: true, Terms: []termtypes.Term{
				{Text: "Beacon", Locale: "en", Status: model.TermPreferred}, {Text: "client", Locale: "en", Status: model.TermForbidden},
			}}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := suggestion(Item{ID: "w", Subject: tc.subject}, contextop.Scope{})
			Counter{Source: clientBlocks(d), Language: tc.language, Known: Known(tc.taken, []Decision{d})}.Fill(&d)
			got := []string{}
			if d.Also != nil {
				got = offers(d.Also.Forms)
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestPossibleForms(t *testing.T) {
	about := func(rule profile.TermRule) Decision {
		return Decision{Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &rule}}
	}
	client := about(profile.TermRule{Term: "client", Replacement: "guest"})
	name := about(profile.TermRule{Term: "KapiMart", Replacement: "Kapi Mart"})
	forms := []string{"cliented", "clienting", "clients", "guested", "guesting", "guests"}
	assert.Equal(t, forms, PossibleForms([]Decision{name, client, client}, "en"))
	assert.Empty(t, PossibleForms([]Decision{name}, "en"))
	assert.Empty(t, PossibleForms([]Decision{client}, "nb"), "the spelling rules are for English")
	assert.Empty(t, PossibleForms(nil, "en"))
	assert.Equal(t, forms, PossibleForms([]Decision{{Options: []Option{{Subject: client.Subject}}}}, "en"), "a side of a disagreement")
	assert.Contains(t, PossibleForms([]Decision{about(profile.TermRule{Term: "Client", Replacement: "client"})}, "en"), "clients",
		"a person can write another word than the suggested one")

	assert.Equal(t, []string{"client", "cliented", "clienting", "clients", "guest", "guested", "guesting", "guests", "kapi mart", "kapimart"},
		WordsToLookUp([]Decision{name, client}, "en"), "the words of the questions can be names to keep")
	assert.Empty(t, WordsToLookUp([]Decision{name}, "en"), "no form can be offered")

	// Everything that is offered is one of them.
	for _, rule := range []profile.TermRule{
		{Term: "utilize", Replacement: "use"},
		{Term: "client", Forms: []string{"client portal", "company"}, Replacement: "guest"},
		{Term: "purchase", Replacement: "buy"},
	} {
		d := about(rule)
		possible := PossibleForms([]Decision{d}, "en")
		offered := OfferedForms(d.Subject, "en", func(string) bool { return true }, KnownWords{})
		require.NotEmpty(t, offered)
		for _, o := range offered {
			assert.Contains(t, possible, o.Form)
		}
	}
}

// Two words that are asked about together get each form once, and a form that is
// a question of its own is asked about there.
func TestCounterFill_OffersAFormOnce(t *testing.T) {
	both := term("guest", "client", "client portal")
	d := suggestion(Item{ID: "w", Subject: both}, contextop.Scope{})
	d.Kind, d.Options = DecisionWord, nil
	Counter{Source: clientBlocks(d), Language: "en"}.Fill(&d)
	require.NotNil(t, d.Also)
	assert.Equal(t, []string{"clients → guests", "client portals → guests"}, offers(d.Also.Forms))

	one := suggestion(Item{ID: "a", Subject: term("guest", "client")}, contextop.Scope{})
	other := suggestion(Item{ID: "b", Subject: term("visitors", "clients")}, contextop.Scope{})
	Counter{Source: clientBlocks(one, other), Language: "en", Known: Known(nil, []Decision{one, other})}.Fill(&one)
	assert.Nil(t, one.Also)
}

// Each option of a name and each side of a disagreement has its own forms.
func TestCounterFill_OffersFormsOfEachOption(t *testing.T) {
	name := suggestion(Item{ID: "n", Subject: term("e-mail", "email")}, contextop.Scope{})
	c := Counter{Source: clientBlocks(name), Language: "en"}
	c.Fill(&name)
	require.Len(t, name.Options, 2)
	assert.Equal(t, "emails → e-mails", name.Options[0].Also.String())
	assert.Equal(t, "e-mails → emails", name.Options[1].Also.String())
	assert.Equal(t, name.Options[1].Also, c.Consequence(name, -1, "email", nil).Also)
	assert.Contains(t, name.Options[0].Also.Consequence, "the other 2 forms")

	sides := Decision{Kind: DecisionDisagreement, Options: []Option{
		{ID: "a", Subject: term("guest", "client")}, {ID: "b", Subject: term("customer", "client")},
	}}
	c = Counter{Source: clientBlocks(sides), Language: "en"}
	c.Fill(&sides)
	assert.Equal(t, "clients → guests", sides.Options[0].Also.String())
	assert.Equal(t, "clients → customers", sides.Options[1].Also.String())
	assert.Equal(t, sides.Options[1].Consequence, c.Consequence(sides, 1, "", []profile.FormOffer{}).Consequence)
	assert.Equal(t, "clients → visitors", c.Consequence(sides, 1, "visitor", nil).Also.String())
}

func TestWithForms(t *testing.T) {
	subject := term("guest", "client")
	shown := []profile.FormOffer{{Word: "client", Form: "clients", Replacement: "guests"}}

	with, changed := WithForms(subject, "en", FormAnswer{Forms: shown})
	require.True(t, changed)
	assert.Equal(t, shown, with.Term.WordForms)
	assert.False(t, with.Term.Exact)
	assert.Nil(t, subject.Term.WordForms, "the subject it is given stays as it is")

	alone, changed := WithForms(subject, "en", FormAnswer{Exact: true})
	require.True(t, changed)
	assert.Empty(t, alone.Term.WordForms)
	assert.True(t, alone.Term.Exact)

	for name, tc := range map[string]struct {
		subject  optypes.Subject
		language model.LocaleID
		forms    []profile.FormOffer
	}{
		"nothing accepted":               {subject, "en", nil},
		"a form of no word of the rule":  {subject, "en", []profile.FormOffer{{Word: "client", Form: "customers", Replacement: "guests"}}},
		"a form shown with another word": {subject, "en", []profile.FormOffer{{Word: "client", Form: "clients", Replacement: "visitors"}}},
		"a rule about a word in German":  {subject, "de", shown},
		"a rule that avoids no word":     {term("guest", ""), "en", shown},
		"a note":                         {optypes.Subject{Kind: optypes.SubjectNote, Text: "x"}, "en", shown},
	} {
		t.Run(name, func(t *testing.T) {
			got, changed := WithForms(tc.subject, tc.language, FormAnswer{Forms: tc.forms})
			assert.False(t, changed)
			assert.Equal(t, tc.subject, got)
		})
	}

	// Another word to write gets its own forms, and a word that is no longer
	// avoided takes its forms with it.
	other, _ := EditSubject(with, "visitor", nil)
	assert.Equal(t, []profile.FormOffer{{Word: "client", Form: "clients", Replacement: "visitors"}}, other.Term.WordForms)
	other, _ = EditSubject(with, "client", nil)
	assert.Empty(t, other.Term.WordForms)
}

// A suggestion of a rule that is in force with accepted forms says nothing new.
func TestWaitingIn_ARuleWithForms(t *testing.T) {
	rule := suggested("r", term("guest", "client"), you, -5)
	rule.Subject, _ = WithForms(rule.Subject, "en", FormAnswer{Forms: []profile.FormOffer{{Word: "client", Form: "clients", Replacement: "guests"}}, Exact: true})
	rule.Status, rule.Established = optypes.StatusEstablished, true
	again := suggested("s", term("guest", "client"), claude, -1)
	waiting := WaitingIn([]contextop.Record{again, rule}, key, Voices{})
	assert.Zero(t, waiting.Count())
	assert.True(t, waiting.Hides("s"))
}

// A suggestion that lists a word and its plural as two words to avoid is asked
// about as one word, and the plural is offered.
func TestAsAsked(t *testing.T) {
	both := term("guest", "clients")
	both.Term.Forms = []string{"client"}
	r := suggested("s", both, claude, -1)
	asked, changed := AsAsked(r, "en-GB")
	require.True(t, changed)
	assert.Equal(t, "Write guest, not client.", Sentence(asked.Subject))
	assert.Equal(t, []string{"clients → guests"}, offers(OfferedForms(asked.Subject, "en-GB", nil, KnownWords{})))
	assert.Equal(t, []string{"clients", "client"}, r.Subject.Term.AllForms(), "the record stays as it is")

	clients, clientele := profile.FormOffer{Word: "client", Form: "clients", Replacement: "guests"}, profile.FormOffer{Word: "client", Form: "clientele", Replacement: "guests"}
	for name, tc := range map[string]struct {
		answer FormAnswer
		forms  []profile.FormOffer
	}{
		"an answer without the forms":  {FormAnswer{}, []profile.FormOffer{clients}},
		"with the form that was shown": {FormAnswer{Forms: []profile.FormOffer{clients}}, []profile.FormOffer{clients}},
		"with another form alone":      {FormAnswer{Forms: []profile.FormOffer{clientele}}, []profile.FormOffer{clients}},
		"with the form declined":       {FormAnswer{Exact: true}, nil},
	} {
		kept, _ := WithForms(asked.Subject, "en-GB", tc.answer)
		assert.Equal(t, tc.forms, kept.Term.WordForms, name)
		assert.Equal(t, tc.answer.Exact, kept.Term.Exact, name)
	}

	// The same rule was suggested for the word alone first, and the keep of that one
	// settles both.
	first := suggested("f", term("guest", "client"), claude, -3)
	kept, changed := AsKept(first, []contextop.Record{r}, "en-GB")
	require.True(t, changed)
	assert.Equal(t, []profile.FormOffer{clients}, kept.Subject.Term.WordForms)
	assert.Empty(t, first.Subject.Term.WordForms)
	_, changed = AsKept(first, nil, "en-GB")
	assert.False(t, changed)

	// A rule in force with both words answers the suggestion of the word with its plural.
	rule, repeat := r, asked
	rule.ID, rule.Established, rule.Status = "rule", true, optypes.StatusEstablished
	repeat.ID = "repeat"
	assert.Zero(t, WaitingIn([]contextop.Record{repeat, rule}, key, Voices{}).Count())

	records := []contextop.Record{r, suggested("t", term("visitor", "customer"), claude, -2)}
	got := AllAsAsked(records, "en")
	assert.Equal(t, []string{"client"}, got[0].Subject.Term.AllForms())
	assert.Equal(t, records[1], got[1])

	established, correction, inFrench := r, r, r
	established.Established = true
	correction.Kind = contextop.KindCorrect
	inFrench.Subject.Entry = &optypes.TermEntry{Locale: "fr"}
	for name, other := range map[string]contextop.Record{
		"a rule that somebody kept": established, "a correction": correction, "a rule in French": inFrench,
		"a note": suggested("n", optypes.Subject{Kind: optypes.SubjectNote, Text: "clients"}, claude, -1),
	} {
		got, changed := AsAsked(other, "en")
		assert.False(t, changed, name)
		assert.Equal(t, other, got, name)
	}
	_, changed = AsAsked(r, "de")
	assert.False(t, changed, "a project in German")
}
