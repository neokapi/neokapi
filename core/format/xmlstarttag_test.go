package format

import (
	"encoding/xml"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetXMLLanguage(t *testing.T) {
	for name, tc := range map[string]struct {
		tag, want string
		ok        bool
	}{
		"another language":       {`<file original="a" target-language="fr">`, `<file original="a" target-language="de">`, true},
		"another spelling":       {`<file target-language="de-DE">`, `<file target-language="de">`, true},
		"in single quotes":       {`<file target-language='fr' x="1">`, `<file target-language='de' x="1">`, true},
		"spaces round the sign":  {"<file target-language = \n \"fr\">", "<file target-language = \n \"de\">", true},
		"an empty value":         {`<file target-language="">`, `<file target-language="de">`, true},
		"no such attribute":      {`<file original="a">`, `<file original="a">`, false},
		"in another's value":     {`<file original="x target-language='fr' >">`, `<file original="x target-language='fr' >">`, false},
		"a longer name":          {`<file my-target-language="fr">`, `<file my-target-language="fr">`, false},
		"after a value with a >": {`<file original="a>b" target-language="fr"/>`, `<file original="a>b" target-language="de"/>`, true},
		"no attributes":          {`<file>`, `<file>`, false},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := SetXMLLanguage([]byte(tc.tag), "target-language", "de")
			assert.Equal(t, tc.want, string(got))
			assert.Equal(t, tc.ok, ok)
		})
	}
}

// The value of an attribute stays inside the quotes the document has.
func TestSetXMLLanguage_StaysInItsQuotes(t *testing.T) {
	const name = `x-o'n"<e>&`
	for tag, want := range map[string]string{
		`<file target-language='fr' x="1">`: `<file target-language='x-o&apos;n&quot;&lt;e&gt;&amp;' x="1">`,
		`<file target-language="fr" x='1'>`: `<file target-language="x-o'n&quot;&lt;e&gt;&amp;" x='1'>`,
	} {
		got, ok := SetXMLLanguage([]byte(tag), "target-language", name)
		require.True(t, ok)
		assert.Equal(t, want, string(got))

		var e struct {
			Language string `xml:"target-language,attr"`
			X        string `xml:"x,attr"`
		}
		require.NoError(t, xml.Unmarshal(append(got, "</file>"...), &e))
		assert.Equal(t, name, e.Language)
		assert.Equal(t, "1", e.X)
	}
}

func TestXMLRootTag(t *testing.T) {
	for name, tc := range map[string]struct {
		head, want string
	}{
		"first in the document":  {`<TS version="2.1"><context>`, `<TS version="2.1">`},
		"after the declarations": {`<?xml version="1.0"?><!DOCTYPE TS [<!ENTITY a "]>">]><!-- <TS> --><TS a="x>y"><b>`, `<TS a="x>y">`},
		"with a prefix":          {`<x:xliff xmlns:x="u"><x:file>`, `<x:xliff xmlns:x="u">`},
		"cut short":              {`<?xml version="1.0"?><TS version="2.1"`, ``},
		"cut short in a comment": {`<!-- <TS version="2.1">`, ``},
		"no element":             {`text`, ``},
	} {
		t.Run(name, func(t *testing.T) {
			start, end, ok := XMLRootTag([]byte(tc.head))
			assert.Equal(t, tc.want != "", ok)
			assert.Equal(t, tc.want, tc.head[start:end])
		})
	}
}
