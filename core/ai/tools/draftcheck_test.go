package tools

import (
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
const listCapRowLeak = "Viser de første <x id=\"p1\"/> av <x id=\"p2\"/> <x id=\"p3\"/>. <x id=\"p4\"/>\n\n" +
	"Wait, let me re-check the tags carefully.\n\n" +
	"Viser de første <x id=\"p1\"/> av <x id=\"p2\"/> <x id=\"p3\"/>. <x id=\"p4\"/>"

func TestValidateDraft_Coded(t *testing.T) {
	src := listCapRow()
	source, codes := model.RunsModelText(src)
	require.Equal(t, "Showing first <x id=\"p1\"/> of <x id=\"p2\"/> <x id=\"p3\"/>. <x id=\"p4\"/>", source,
		"the model is shown plain ids")
	check := func(reply string) error {
		return validateDraft("nb", source, reply, src, codes.ParseRuns(reply, src), codes)
	}

	assert.NoError(t, check("Viser de første <x id=\"p1\"/> av <x id=\"p2\"/> <x id=\"p3\"/>. <x id=\"p4\"/>"))
	assert.NoError(t, check("<x id=\"p3\"/>: viser <x id=\"p1\"/> av <x id=\"p2\"/>. <x id=\"p4\"/>"),
		"a translation may reorder the placeholders")

	for name, reply := range map[string]string{
		"the stored leak":                 listCapRowLeak,
		"duplicated on one line":          "Viser de første <x id=\"p1\"/> av <x id=\"p2\"/> <x id=\"p3\"/>. <x id=\"p4\"/> <x id=\"p4\"/>",
		"dropped placeholder":             "Viser de første <x id=\"p1\"/> av <x id=\"p2\"/>. <x id=\"p4\"/>",
		"invented tag":                    "Viser de første <x id=\"p1\"/> av <x id=\"p2\"/> <x id=\"p3\"/>. <x id=\"p4\"/> <x id=\"p9\"/>",
		"the source's own ids":            "Viser de første <x id=\"1/\"/> av <x id=\"2/\"/> <x id=\"3/\"/>. <x id=\"4/\"/>",
		"remark on one line, tags intact": "Viser de første <x id=\"p1\"/> av <x id=\"p2\"/> <x id=\"p3\"/>. <x id=\"p4\"/> (I need to keep the tags)",
	} {
		require.Error(t, check(reply), name)
	}

	err := check("Viser de første <x id=\"p1\"/> av <x id=\"p2\"/>. <x id=\"p4\"/> <x id=\"p9\"/>")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `<x id="p3"/> dropped 1×`, "the reason names codes as the model was shown them")
	assert.Contains(t, err.Error(), `<x id="p9"/> added 1×`)
	assert.NotContains(t, err.Error(), `3/`)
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
			err := validateDraft(model.LocaleID(tc.locale), tc.source, tc.reply, nil, nil, model.ModelCodes{})
			if tc.ok {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

// Tag syntax the source holds as text may be carried by the reply; tag syntax
// the source does not hold as text is refused.
func TestValidateDraft_LiteralTags(t *testing.T) {
	src := []model.Run{
		model.TextR(`Write `),
		model.PcOpenR(model.PcOpenRun{ID: "1", Type: "fmt:code"}),
		model.TextR(`<x id="1"/>`),
		model.PcCloseR(model.PcCloseRun{ID: "1", Type: "fmt:code"}),
		model.TextR(`.`),
	}
	source, codes := model.RunsModelText(src)
	check := func(reply string) error {
		return validateDraft("nb", source, reply, src, codes.ParseRuns(reply, src), codes)
	}

	require.NoError(t, check(source), "the literal the source holds")
	require.NoError(t, check(`Skriv <x id="b1"/>&lt;x id="1"/><x id="e1"/>.`))

	err := check(`Skriv <x id="b1"/>&lt;x id="1"/><x id="e1"/> &lt;x id="1"/>.`)
	require.Error(t, err, "the literal twice")
	assert.Contains(t, err.Error(), `a tag the source does not have: <x id="1"`)
	require.Error(t, check(`Skriv <x id="b1"/>&lt;x id="2"/><x id="e1"/>.`), "another literal")
	require.Error(t, check(`Skriv <x id="b1"/>&lt;x id="1"/><x id="e1"/> <x id="b1">.`), "a tag cut short")
	require.Error(t, check(`Skriv <x id="b1"/><x id="1"/><x id="e1"/>.`), "the literal read as a code")
	require.Error(t, check(`Skriv <x id="b1"/>&lt;x id="1"/>.`), "a dropped code")
}
