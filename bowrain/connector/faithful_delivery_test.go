package connector

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/core/edit"
	"github.com/neokapi/neokapi/core/model"
)

// androidSource is a strings.xml whose frame no text of it holds: the XML
// prolog, a comment, the order of the entries, and one that is not translated.
const androidSource = `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <!-- Greetings section -->
    <string name="hello">Hello</string>
    <string name="bye">Goodbye</string>
    <string name="app_name" translatable="false">MyApp</string>
</resources>
`

func TestPublishKeepsTheDocumentAroundTheTexts(t *testing.T) {
	base := t.TempDir()
	c := setupFileConnector(t, base)
	writeFile(t, base, "values/strings.xml", androidSource)
	writeFile(t, base, "locales/en.json", "{\n  \"greeting\": \"Hello\",\n  \"farewell\": \"Goodbye\"\n}\n")
	fr := map[string]string{"Hello": "Bonjour", "Goodbye": "Au revoir"}

	docs := []platconn.DocumentTranslation{
		translated(t, c, "values/strings.xml", "values-fr/strings.xml", fr),
		translated(t, c, "locales/en.json", "locales/fr.json", fr),
	}
	report, err := c.Publish(t.Context(), docs, platconn.PublishOptions{})
	require.NoError(t, err)
	assert.Equal(t, platconn.PublishReport{Outcome: platconn.PublishUpdated, Files: 2}, report)
	inFrench := strings.NewReplacer("Hello", "Bonjour", "Goodbye", "Au revoir")
	assert.Equal(t, inFrench.Replace(androidSource), readFile(t, base, "values-fr/strings.xml"))
	assert.Equal(t, "{\n  \"greeting\": \"Bonjour\",\n  \"farewell\": \"Au revoir\"\n}\n", readFile(t, base, "locales/fr.json"))

	report, err = c.Publish(t.Context(), docs, platconn.PublishOptions{})
	require.NoError(t, err)
	assert.Equal(t, platconn.PublishReport{Outcome: platconn.PublishUnchanged}, report, "the files are there")
}

// A document that takes none of the translations is left out and named. It
// gives neither a file in the source language nor one built from the texts.
func TestPublishLeavesOutWhatDoesNotFit(t *testing.T) {
	base := t.TempDir()
	c := setupFileConnector(t, base)
	writeFile(t, base, "values/strings.xml", androidSource)
	writeFile(t, base, "locales/en.json", "{\"greeting\": \"Hello\"}\n")
	fr := map[string]string{"Hello": "Bonjour", "Goodbye": "Au revoir"}
	entries := translated(t, c, "values/strings.xml", "values-fr/strings.xml", fr)
	catalog := translated(t, c, "locales/en.json", "locales/fr.json", fr)
	unknown := catalog
	unknown.Format, unknown.Path = "no-such-format", "locales/fr2.json"
	writeFile(t, base, "values/strings.xml", strings.NewReplacer("Hello", "Welcome", "Goodbye", "So long").Replace(androidSource))
	writeFile(t, base, "locales/en.json", "{\"greeting\": \"Hello\"\n")

	report, err := c.Publish(t.Context(), []platconn.DocumentTranslation{entries, catalog, unknown}, platconn.PublishOptions{})
	require.NoError(t, err)
	assert.Equal(t, platconn.PublishReport{
		Outcome: platconn.PublishUnchanged,
		LeftOut: []platconn.LeftOut{
			{Path: "locales/fr.json", Reason: platconn.LeftOutUnreadable},
			{Path: "locales/fr2.json", Reason: platconn.LeftOutUnreadable},
			{Path: "values-fr/strings.xml", Reason: platconn.LeftOutOtherText},
		},
	}, report)
	for _, path := range []string{"locales/fr.json", "locales/fr2.json", "values-fr"} {
		_, err := os.Lstat(filepath.Join(base, filepath.FromSlash(path)))
		assert.ErrorIs(t, err, os.ErrNotExist, path)
	}
}

// A text is translated in the document as it was when it was translated: one
// that holds another number of its codes would lose one.
func TestPublishLeavesATextWhoseCodesDiffer(t *testing.T) {
	base := t.TempDir()
	c := setupFileConnector(t, base)
	writeFile(t, base, "page.md", "Hello\n\nGoodbye\n")
	doc := translated(t, c, "page.md", "page.fr.md", map[string]string{"Hello": "Bonjour", "Goodbye": "Au revoir"})
	doc.Texts[0].Codes = []model.Run{
		model.PcOpenR(model.PcOpenRun{ID: "1", Type: "fmt:bold", Data: "**"}), model.PcCloseR(model.PcCloseRun{ID: "1", Type: "fmt:bold", Data: "**"}),
	}

	_, err := c.Publish(t.Context(), []platconn.DocumentTranslation{doc}, platconn.PublishOptions{})
	require.NoError(t, err)
	assert.Equal(t, "Hello\n\nAu revoir\n", readFile(t, base, "page.fr.md"))
}

// An entry that names its source text has the codes of that text, and the
// translation of its key takes them over. An entry of any other catalog holds
// the earlier translation, whose codes say nothing about the present text.
func TestATranslationByKeyTakesTheCodesOfTheEntrysText(t *testing.T) {
	linked := func(before, words, address string) []model.Run {
		link := `<a href="` + address + `">`
		return []model.Run{
			model.TextR(before),
			model.PcOpenR(model.PcOpenRun{ID: "1", Type: "link:hyperlink", Data: link, Attrs: map[string]string{model.AttrHref: address}}),
			model.TextR(words), model.PcCloseR(model.PcCloseRun{ID: "1", Type: "link:hyperlink", Data: "</a>"}),
		}
	}
	made := linked("Read ", "the guide", "/v1")
	doc := platconn.DocumentTranslation{Locale: "fr", Texts: []platconn.TranslatedText{{
		Name: "guide", ContentHash: model.ComputeContentHash("Read the guide"), Codes: edit.CodesOnly(made),
		Translation: linked("Lisez ", "le guide", "/v1"), Current: true,
	}}}
	entry := func(runs []model.Run) *model.Block {
		b := model.NewRunsBlock("b1", runs)
		b.Name = "guide"
		return b
	}

	for _, tc := range []struct {
		name      string
		entry     []model.Run
		bilingual bool
		want      []model.Run
	}{
		{"the text leads elsewhere", linked("Read ", "the guide", "/v2"), true, linked("Lisez ", "le guide", "/v2")},
		{"the text has no link", []model.Run{model.TextR("Read the guide")}, true, nil},
		{"the entry holds the earlier translation", linked("Lire ", "le guide", "/v0"), false, linked("Lisez ", "le guide", "/v1")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := entry(tc.entry)
			written, missed := translateByKey(doc, []*model.Block{b}, tc.bilingual)
			assert.Equal(t, 1, written+missed)
			assert.Equal(t, tc.want != nil, written == 1)
			assert.Equal(t, tc.want, b.TargetRuns("fr"))
		})
	}
}
