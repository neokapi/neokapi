package redaction_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/redaction"
)

func token(id, disp string) model.Run {
	return model.Run{Ph: &model.PlaceholderRun{ID: id, Type: redaction.PlaceholderType(redaction.CategoryPerson), Disp: disp}}
}

func plural(one, other []model.Run) model.Run {
	return model.Run{Plural: &model.PluralRun{Pivot: "n", Forms: map[model.PluralForm][]model.Run{
		model.PluralOne: one, model.PluralOther: other,
	}}}
}

// What stands beside a token in a name is a name too. Signs and an ending are
// none, and neither is a token.
func TestBesideTokens(t *testing.T) {
	jane := token("rdx1", "[REDACTED:Person]")
	for name, tc := range map[string]struct {
		runs []model.Run
		want []string
	}{
		"before a token":         {[]model.Run{model.TextR("Ada "), jane}, []string{"Ada"}},
		"a small word before":    {[]model.Run{model.TextR("von "), jane}, []string{"von"}},
		"after a token":          {[]model.Run{jane, model.TextR(" Lovelace")}, []string{"Lovelace"}},
		"on both sides":          {[]model.Run{model.TextR("Dr. "), jane, model.TextR(" (Lovelace)")}, []string{"Dr", "Lovelace"}},
		"across runs":            {[]model.Run{model.TextR("Ada "), model.TextR("King "), jane}, []string{"Ada King"}},
		"joined to a token":      {[]model.Run{jane, model.TextR("-Lovelace")}, []string{"Lovelace"}},
		"a joined name":          {[]model.Run{jane, model.TextR("-Li")}, []string{"Li"}},
		"a stop between":         {[]model.Run{jane, model.TextR(".li")}, []string{"li"}},
		"a name right after":     {[]model.Run{jane, model.TextR("Li")}, []string{"Li"}},
		"a digit":                {[]model.Run{jane, model.TextR("7")}, []string{"7"}},
		"a genitive":             {[]model.Run{jane, model.TextR("’s")}, nil},
		"a plain genitive":       {[]model.Run{jane, model.TextR("'s")}, nil},
		"two after a sign":       {[]model.Run{jane, model.TextR("'il")}, nil},
		"three after a sign":     {[]model.Run{jane, model.TextR("'lar")}, []string{"lar"}},
		"one letter":             {[]model.Run{jane, model.TextR("s")}, nil},
		"an ending":              {[]model.Run{jane, model.TextR("ens ")}, nil},
		"a longer ending":        {[]model.Run{jane, model.TextR("ernes")}, []string{"ernes"}},
		"a Cyrillic ending":      {[]model.Run{jane, model.TextR("ом")}, nil},
		"an ending with a mark":  {[]model.Run{jane, model.TextR("a\u0308n")}, nil},
		"a mark no letter takes": {[]model.Run{jane, model.TextR("s\u20dd")}, []string{"s\u20dd"}},
		"Han":                    {[]model.Run{jane, model.TextR("太郎")}, []string{"太郎"}},
		"Hangul":                 {[]model.Run{jane, model.TextR("씨")}, []string{"씨"}},
		"Hebrew":                 {[]model.Run{jane, model.TextR("דן")}, []string{"דן"}},
		"Thai":                   {[]model.Run{jane, model.TextR("มานี")}, []string{"มานี"}},
		"Georgian":               {[]model.Run{jane, model.TextR("ია")}, []string{"ია"}},
		"an ending and a name":   {[]model.Run{jane, model.TextR("s-Li")}, []string{"s-Li"}},
		"a short name":           {[]model.Run{jane, model.TextR(" Li")}, []string{"Li"}},
		"a sign":                 {[]model.Run{jane, model.TextR("™ ...")}, nil},
		"tokens that begin alike": {
			[]model.Run{token("rdx1", "[REDACTED:Person]#1"), token("rdx2", "[REDACTED:Person]#10"), model.TextR(" Ada")}, []string{"Ada"},
		},
		"in a plural form": {[]model.Run{plural([]model.Run{model.TextR("No one")}, []model.Run{model.TextR("Ada "), jane})}, []string{"Ada"}},
	} {
		t.Run(name, func(t *testing.T) {
			text, _ := redaction.VisibleSource(tc.runs)
			var got []string
			for _, p := range redaction.BesideTokens(tc.runs, 0, len(text)) {
				got = append(got, text[p[0]:p[1]])
			}
			assert.Equal(t, tc.want, got)
		})
	}

	text := []model.Run{model.TextR("Ask Ada "), jane, model.TextR(" now")}
	assert.Equal(t, [][2]int{{4, 7}}, redaction.BesideTokens(text, 4, 20), "a part of the text")
	assert.Empty(t, redaction.BesideTokens(text, 40, 90), "a place the text does not have")
}

// A reader of names sees each plural form and select case, once.
func TestVisibleForms(t *testing.T) {
	jane := token("rdx1", "[REDACTED:Person]")
	for name, tc := range map[string]struct {
		runs []model.Run
		want string
	}{
		"plain":           {[]model.Run{model.TextR("Ask "), jane}, "Ask [REDACTED:Person]"},
		"another form":    {[]model.Run{plural([]model.Run{model.TextR("Ada waits.")}, []model.Run{model.TextR("They wait.")})}, "They wait.\nAda waits."},
		"a form it shows": {[]model.Run{plural([]model.Run{model.TextR("Go on.")}, []model.Run{model.TextR("Go on.")})}, "Go on."},
		"a form in a case": {[]model.Run{{Select: &model.SelectRun{Pivot: "g", Cases: map[string][]model.Run{
			"other": {model.TextR("They")}, "f": {plural([]model.Run{model.TextR("Ada"), jane}, []model.Run{model.TextR("She")})},
		}}}}, "They\nShe\nAda[REDACTED:Person]"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, redaction.VisibleForms(tc.runs))
		})
	}
}
