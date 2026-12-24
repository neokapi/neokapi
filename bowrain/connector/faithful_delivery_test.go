package connector

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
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
	doc.Texts[0].Codes = map[string]int{"open:bold": 1}

	_, err := c.Publish(t.Context(), []platconn.DocumentTranslation{doc}, platconn.PublishOptions{})
	require.NoError(t, err)
	assert.Equal(t, "Hello\n\nAu revoir\n", readFile(t, base, "page.fr.md"))
}
