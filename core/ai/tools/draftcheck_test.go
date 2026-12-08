package tools

import (
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
)

// listCapRow is the source of the ListCapRow component as the JSX reader
// lifts it: four expressions, each a placeholder run.
func listCapRow() []model.Run {
	ph := func(id, equiv string) model.Run {
		return model.PhR(model.PlaceholderRun{ID: id, Type: "jsx:var", Equiv: equiv})
	}
	return []model.Run{
		model.TextR("Showing first "), ph("1", "shown.toLocaleString"),
		model.TextR(" of "), ph("2", "total.toLocaleString"),
		model.TextR(" "), ph("3", "noun"),
		model.TextR(". "), ph("4", "hint"),
	}
}

// listCapRowLeak is the reply that was stored for ListCapRow in Norwegian: the
// translation, the model checking its tags aloud, and the translation again.
const listCapRowLeak = "Viser de første <x id=\"1/\"/> av <x id=\"2/\"/> <x id=\"3/\"/>. <x id=\"4/\"/>\n\n" +
	"Wait, let me re-check the tags carefully.\n\n" +
	"Viser de første <x id=\"1/\"/> av <x id=\"2/\"/> <x id=\"3/\"/>. <x id=\"4/\"/>"

func TestValidateDraft_Coded(t *testing.T) {
	src := listCapRow()
	source := model.RunsPlaceholderText(src)
	check := func(reply string) error {
		return validateDraft("nb", source, reply, src, model.ParseRunsPlaceholderText(reply, src))
	}

	assert.NoError(t, check("Viser de første <x id=\"1/\"/> av <x id=\"2/\"/> <x id=\"3/\"/>. <x id=\"4/\"/>"))
	assert.NoError(t, check("<x id=\"3/\"/>: viser <x id=\"1/\"/> av <x id=\"2/\"/>. <x id=\"4/\"/>"),
		"a translation may reorder the placeholders")

	for name, reply := range map[string]string{
		"the stored leak":                 listCapRowLeak,
		"duplicated on one line":          "Viser de første <x id=\"1/\"/> av <x id=\"2/\"/> <x id=\"3/\"/>. <x id=\"4/\"/> <x id=\"4/\"/>",
		"dropped placeholder":             "Viser de første <x id=\"1/\"/> av <x id=\"2/\"/>. <x id=\"4/\"/>",
		"invented tag":                    "Viser de første <x id=\"1/\"/> av <x id=\"2/\"/> <x id=\"3/\"/>. <x id=\"4/\"/> <x id=\"9/\"/>",
		"remark on one line, tags intact": "Viser de første <x id=\"1/\"/> av <x id=\"2/\"/> <x id=\"3/\"/>. <x id=\"4/\"/> (I need to keep the tags)",
	} {
		assert.Error(t, check(reply), name)
	}
}

func TestValidateDraft_Plain(t *testing.T) {
	for _, tc := range []struct {
		name, locale, source, reply string
		ok                          bool
	}{
		{"plain translation", "nb", "Save changes", "Lagre endringer", true},
		{"long German expansion", "de", "Settings", "Einstellungsmöglichkeiten", true},
		{"Norwegian preposition i is not self-talk", "nb", "Files in the project", "Filer i prosjektet", true},
		{"placeholders kept", "nb", "Hello {name}, you have {count} messages", "Hei {name}, du har {count} meldinger", true},
		{"a source line break kept", "nb", "First line\nSecond line", "Første linje\nAndre linje", true},
		{"English target may say let me", "en-GB", "Let me know", "Let me know", true},
		{"a phrase the source holds is not self-talk", "nb", "Open the Let me know panel", "Åpne panelet Let me know", true},

		{"empty", "nb", "Save", "  ", false},
		{"duplicated placeholder", "nb", "Hello {name}", "Hei {name}. Hei {name}", false},
		{"dropped placeholder", "nb", "Hello {name}", "Hei", false},
		{"second attempt on a new line", "nb", "Save changes", "Lagre endringer\nLagre endringene", false},
		{"self-talk on the same line", "nb", "Save changes", "Lagre endringer. Wait, let me re-check", false},
		{"I need to", "fr", "Delete the file", "Supprimer le fichier — I need to keep it short", false},
		{"double-check", "de", "Open", "Öffnen (double-check)", false},
		{"far too long", "nb", "OK", "OK, dette er en mye lengre tekst enn kilden noen gang var", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateDraft(model.LocaleID(tc.locale), tc.source, tc.reply, nil, nil)
			if tc.ok {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}
