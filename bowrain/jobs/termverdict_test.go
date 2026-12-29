package jobs

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	fwterms "github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// The next draft of a text reads why the last one was refused. So the reason
// says which word to write, where the terms name one.
func TestBlockTermVerdict_SaysWhatToWrite(t *testing.T) {
	tests := []struct {
		name  string
		terms []termtypes.Term
		want  string
	}{
		{"the terms name a word", []termtypes.Term{
			{Text: "brikke", Locale: "nb", Status: model.TermPreferred},
			{Text: "dings", Locale: "nb", Status: model.TermForbidden},
		}, `"dings" is not to be used in nb; use "brikke"`},
		{"a note names it", []termtypes.Term{
			{Text: "dings", Locale: "nb", Status: model.TermForbidden, Note: fwterms.ReplacementNote("brikke")},
		}, `"dings" is not to be used in nb; use "brikke"`},
		{"nothing names one", []termtypes.Term{
			{Text: "dings", Locale: "nb", Status: model.TermForbidden},
		}, `"dings" is not to be used in nb`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tb := fwterms.NewInMemoryStore()
			require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: "c-chip", Terms: tc.terms}))
			b := model.NewBlock("b1", "The key is a chip.")
			b.SetTargetText("nb", "Nøkkelen er en dings.")
			got, tally, err := BlockTermVerdict(t.Context(), b, "en", "nb", tb, nil, nil)
			require.NoError(t, err)
			assert.Equal(t, store.TermComplianceViolation, got)
			assert.Equal(t, tc.want, tally.Message)
		})
	}
}

// A translation breaks the terms at its point where it breaks a rule that fails.
// A rule that only reports, an advisory concept or a voice rule that no person
// marked failing, is in the tally and leaves the translation compliant, as in
// `kapi check`. A rule that fails comes before one that reports.
func TestBlockTermVerdict_ARuleThatOnlyReports(t *testing.T) {
	avoid := func(id, text string, advisory bool) termtypes.Concept {
		return termtypes.Concept{ID: id, Advisory: advisory, Terms: []termtypes.Term{{Text: text, Locale: "nb", Status: model.TermForbidden}}}
	}
	rival := termtypes.Concept{ID: "c-rival", Advisory: true, Terms: []termtypes.Term{{Text: "Globex", Locale: "nb", CompetitorTerm: true}}}
	chip := termtypes.Concept{ID: "c-chip", Terms: []termtypes.Term{
		{Text: "chip", Locale: "en", Status: model.TermPreferred}, {Text: "brikke", Locale: "nb", Status: model.TermPreferred},
	}}
	advisoryChip := chip
	advisoryChip.Advisory = true
	pattern := func(fails bool) *coreprofile.VoiceProfile {
		return &coreprofile.VoiceProfile{ID: "v", Name: "V", Style: coreprofile.StyleRules{
			ProhibitedPatterns: []coreprofile.Pattern{{Regex: "dings", Fails: fails}},
		}}
	}
	carried := (&coreprofile.VoiceProfile{ID: "v", Name: "V"}).Carry("voice file", []coreprofile.TermRule{{Term: "dings", Advisory: true}})
	tests := []struct {
		name     string
		concepts []termtypes.Concept
		voice    *coreprofile.VoiceProfile
		target   string
		subject  string
		fails    bool
	}{
		{"a forbidden word", []termtypes.Concept{avoid("c-dings", "dings", false)}, nil, "Nøkkelen er en dings.", "dings", true},
		{"an advisory word", []termtypes.Concept{avoid("c-dings", "dings", true)}, nil, "Nøkkelen er en dings.", "dings", false},
		{"an advisory name of a rival", []termtypes.Concept{rival}, nil, "Nøkkelen er fra Globex.", "Globex", false},
		{"a voice rule that reports", nil, pattern(false), "Nøkkelen er en dings.", "dings", false},
		{"a voice rule that fails", nil, pattern(true), "Nøkkelen er en dings.", "dings", true},
		{"an advisory word of a voice file", nil, carried, "Nøkkelen er en dings.", "dings", false},
		{"an advisory word before a forbidden one", []termtypes.Concept{avoid("c-dings", "dings", true), avoid("c-greie", "greie", false)}, nil, "En dings er en greie.", "greie", true},
		{"an advisory word and a voice rule that fails", []termtypes.Concept{avoid("c-greie", "greie", true)}, pattern(true), "En greie er en dings.", "dings", true},
		{"an advisory word and a missing term", []termtypes.Concept{avoid("c-dings", "dings", true), chip}, nil, "Nøkkelen er en dings.", "chip", true},
		{"a missing term of an advisory concept", []termtypes.Concept{advisoryChip}, nil, "Nøkkelen er en ting.", "chip", true},
		{"nothing to report", []termtypes.Concept{avoid("c-dings", "dings", true)}, nil, "Nøkkelen er en brikke.", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var tb fwterms.Terminology
			if len(tc.concepts) > 0 {
				mem := fwterms.NewInMemoryStore()
				for _, c := range tc.concepts {
					require.NoError(t, mem.AddConcept(t.Context(), c))
				}
				tb = mem
			}
			b := model.NewBlock("b1", "The key is a chip.")
			b.Translatable = true
			b.SetTargetText("nb", tc.target)

			got, tally, err := BlockTermVerdict(t.Context(), b, "en", "nb", tb, tc.voice, nil)
			require.NoError(t, err)
			want := store.TermComplianceCompliant
			if tc.fails {
				want = store.TermComplianceViolation
			}
			assert.Equal(t, want, got)
			assert.Equal(t, tc.subject, tally.Subject)
			assert.Equal(t, tc.fails, tally.Fails)
			assert.Equal(t, tc.subject != "", tally.Count == 1)

			failing := CheckAtPoint(t.Context(), b, PointChecks{SourceLocale: "en", TargetLocale: "nb", Terms: tb, Voice: tc.voice}).Failing
			assert.Equal(t, tc.fails, failing != "", "the check at the point: %q", failing)
		})
	}
}

// A word beside a line break is a word of its own: a word to avoid in the
// translation, and a term of the original that the translation has to use.
func TestBlockTermVerdict_AWordBesideALineBreak(t *testing.T) {
	tb := fwterms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: "c-dings", Terms: []termtypes.Term{{Text: "dings", Locale: "nb", Status: model.TermForbidden}}}))
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: "c-chip", Terms: []termtypes.Term{
		{Text: "chip", Locale: "en", Status: model.TermPreferred}, {Text: "brikke", Locale: "nb", Status: model.TermPreferred},
	}}))
	br := model.PhR(model.PlaceholderRun{ID: "1", Type: "struct:break", Data: "<br>"})
	tests := []struct {
		name    string
		target  []model.Run
		subject string
	}{
		{"a word to avoid", []model.Run{model.TextR("Ny"), br, model.TextR("dings og brikke")}, "dings"},
		{"a term that is missing", []model.Run{model.TextR("Ny"), br, model.TextR("ting")}, "chip"},
		{"a term that is there", []model.Run{model.TextR("Ny"), br, model.TextR("brikke")}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := model.NewRunsBlock("b1", []model.Run{model.TextR("New"), br, model.TextR("chip")})
			b.SetTargetRuns("nb", tc.target)
			_, tally, err := BlockTermVerdict(t.Context(), b, "en", "nb", tb, nil, nil)
			require.NoError(t, err)
			assert.Equal(t, tc.subject, tally.Subject)
		})
	}
}

// brokenTerms is a terms store whose reads fail.
type brokenTerms struct{ *fwterms.InMemoryStore }

var errTermsDown = errors.New("the terms are down")

func (brokenTerms) Concepts(context.Context) ([]termtypes.Concept, error) { return nil, errTermsDown }

func (brokenTerms) LookupAll(context.Context, string, fwterms.LookupOptions) ([]fwterms.TermMatch, error) {
	return nil, errTermsDown
}

// Terms that cannot be read vouch for nothing. A translation they govern does
// not pass, with a voice bound and without one, and is not drafted again for
// it.
func TestCheckAtPoint_TermsThatCannotBeReadPassNothing(t *testing.T) {
	b := model.NewBlock("b1", "The key is a chip.")
	b.Translatable = true
	b.SetEdition(model.Variant("nb"), model.Edition{
		Runs: []model.Run{model.TextR("Nøkkelen er en brikke.")}, Origin: model.Origin{Kind: model.OriginAI},
	})
	for name, voice := range map[string]*coreprofile.VoiceProfile{"with a voice": {ID: "v", Name: "V"}, "without a voice": nil} {
		t.Run(name, func(t *testing.T) {
			checks := PointChecks{TargetLocale: "nb", SourceLocale: "en", Terms: brokenTerms{fwterms.NewInMemoryStore()}, Voice: voice}
			v := CheckAtPoint(t.Context(), b, checks)
			assert.Equal(t, "the project's term rules, which could not run", v.Failing)
			assert.Contains(t, v.Message, errTermsDown.Error())
			assert.Equal(t, store.TermComplianceUnchecked, v.Terms)
			_, owed, blocked := CheckRedraftOwed(t.Context(), b, checks, nil)
			assert.False(t, owed, "a new draft would answer nothing")
			assert.False(t, blocked)
		})
	}
}

// A translation is checked for the words `kapi check` reports in it
// (coretools.AvoidedWords): the retired ones, those of the language beneath a
// regional one, and those in each form of a plural. A word the original uses in
// a shared language is a finding on the original.
func TestBlockTermVerdict_WordsKapiCheckReports(t *testing.T) {
	cart := func(list ...termtypes.Term) termtypes.Concept {
		return termtypes.Concept{ID: "cart", Terms: append([]termtypes.Term{
			{Text: "cart", Locale: "en", Status: model.TermPreferred},
			{Text: "basket", Locale: "en", Status: model.TermForbidden},
			{Text: "panier", Locale: "fr", Status: model.TermPreferred},
		}, list...)}
	}
	forbidden := termtypes.Term{Text: "panier d'achat", Locale: "fr", Status: model.TermForbidden}
	retired := termtypes.Term{Text: "chariot", Locale: "fr", Status: model.TermDeprecated}
	inCode := cart(termtypes.Term{Text: "chariot", Locale: "fr", Status: model.TermForbidden})
	inCode.Properties = map[string]string{termtypes.PropTextScope: coreprofile.ScopeCode}
	text := func(s string) []model.Run { return []model.Run{model.TextR(s)} }
	tests := []struct {
		name    string
		concept termtypes.Concept
		source  string
		locale  model.LocaleID
		target  []model.Run
		want    string
		fails   bool
	}{
		{"a retired term", cart(retired), "Your cart is empty", "fr", text("Votre chariot (panier) est vide"), `"chariot" is retired in fr; use "panier"`, false},
		{"a word of the language beneath", cart(forbidden), "Your cart is empty", "fr-CA", text("Votre panier d'achat est vide"), `"panier d'achat" is not to be used in fr-CA; use "panier"`, true},
		{"a retired term of the language beneath", cart(retired), "Your cart is empty", "fr-CA", text("Votre chariot (panier) est vide"), `"chariot" is retired in fr-CA; use "panier"`, false},
		{"a retired term in the place of a word of the language beneath", cart(retired), "Your cart is empty", "fr-CA", text("Votre chariot est vide"), `"cart" is to be translated as "panier"`, true},
		{"a word of another region", cart(termtypes.Term{Text: "panier d'achat", Locale: "fr-CA", Status: model.TermForbidden}), "Your cart is empty", "fr-FR", text("Votre panier d'achat est vide"), "", false},
		{"a word the original uses too", cart(), "Your basket is empty", "en-GB", text("Your basket is empty"), "", false},
		{"a word only the translation uses", cart(), "Your cart is empty", "en-GB", text("Your basket is empty"), `"basket" is not to be used in en-GB; use "cart"`, true},
		{"a word in one form of a plural", cart(forbidden), "Your cart", "fr", []model.Run{{Plural: &model.PluralRun{Pivot: "count", Forms: map[model.PluralForm][]model.Run{
			model.PluralOne: text("Un panier d'achat"), model.PluralOther: text("Vos paniers"),
		}}}}, `"panier d'achat" is not to be used in fr; use "panier"`, true},
		{"a word that applies only in code", inCode, "Your cart is empty", "fr", text("Votre chariot (panier) est vide"), "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tb := fwterms.NewInMemoryStore()
			require.NoError(t, tb.AddConcept(t.Context(), tc.concept))
			b := model.NewBlock("b1", tc.source)
			b.SetTargetRuns(tc.locale, tc.target)
			got, tally, err := BlockTermVerdict(t.Context(), b, "en", tc.locale, tb, nil, nil)
			require.NoError(t, err)
			assert.Equal(t, tc.want, tally.Message)
			assert.Equal(t, tc.fails, tally.Fails)
			assert.Equal(t, tc.fails, got == store.TermComplianceViolation, "verdict %s", got)
		})
	}
}
