package host

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// A rule stated in English is held elsewhere for a question in British English
// too, as it is for a check of British English text. It is none for German.
func TestRulesElsewhere_TakesTheBroaderLanguage(t *testing.T) {
	proj := &project.KapiProject{}
	proj.Defaults.SourceLanguage = "en"
	places := []placePoint{{place: rulePlace{Dir: "help"}, profile: "help"}}
	all := []termtypes.Concept{{
		ID:         "c-1",
		Properties: map[string]string{termtypes.PropProfile: "help"},
		Terms: []termtypes.Term{
			{Text: "Space", Locale: "en", Status: model.TermPreferred},
			{Text: "Workspace", Locale: "en", Status: model.TermForbidden},
		},
	}}
	for locale, want := range map[model.LocaleID]int{"": 1, "en": 1, "en-GB": 1, "de": 0} {
		got := rulesElsewhere(proj, places, "", all, nil, locale, time.Time{})
		if assert.Len(t, got, want, "locale %q", locale) && want > 0 {
			assert.Equal(t, []string{"Workspace"}, got[0].Keep)
			assert.Equal(t, "Space", got[0].Instead)
		}
	}
}
