package format

import (
	"testing"

	"github.com/stretchr/testify/assert"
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
