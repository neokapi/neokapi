package model

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHumanCodeName(t *testing.T) {
	for in, want := range map[string]string{
		"{{name}}":     "name",
		"{{.Name}}":    "Name",
		"{count}":      "count",
		"${value}":     "value",
		"%(user)s":     "user",
		"[B]":          "B",
		"=m0":          "",
		"<=m0>":        "",
		"{=m0}":        "",
		"%1$s":         "",
		"<b>":          "",
		`<a href="x">`: "",
		"":             "",
	} {
		assert.Equal(t, want, HumanCodeName(in), in)
	}
	assert.Equal(t, "label", HumanCodeName("=m3", "label"))
}

func TestCodeKindOf(t *testing.T) {
	assert.Equal(t, CodeKindBold, CodeKindOf("jsx:element", "strong"))
	assert.Equal(t, CodeKindContent, CodeKindOf("jsx:node", ""))
	assert.Equal(t, CodeKindVariable, CodeKindOf("jsx:var", ""))
	assert.Equal(t, CodeKindBreak, CodeKindOf("struct:break", ""))
	assert.Equal(t, CodeKindElement, CodeKindOf("x-link", ""))
	assert.Equal(t, CodeKindLink, CodeKindOf("md:link", ""))
}

func TestPlaceholderWordReadsATagAsItsKind(t *testing.T) {
	assert.Equal(t, "line break", PlaceholderWord(&PlaceholderRun{Type: "html:br", SubType: "br", Data: "<br/>", Equiv: "br"}))
}

// packages/kapi-format reads the same cases, so a page and the server agree.
func TestPlaceholderWordWritesACharacterReferenceAsItsCharacter(t *testing.T) {
	var cases []struct {
		Name, Type, Data, Word string
		SubType                string `json:"sub_type"`
	}
	readTestdata(t, "character-references.json", &cases)
	require.NotEmpty(t, cases)
	for _, c := range cases {
		ph := &PlaceholderRun{ID: "1", Type: c.Type, SubType: c.SubType, Data: c.Data}
		assert.Equal(t, c.Word, PlaceholderWord(ph), c.Name)
	}
	assert.Equal(t, "Fast \u2014 and safe.", RunsDisplayText([]Run{
		{Text: &TextRun{Text: "Fast "}},
		{Ph: &PlaceholderRun{ID: "1", Type: "code:entity", SubType: "html:entity", Data: "&mdash;"}},
		{Text: &TextRun{Text: " and safe."}},
	}))
}

// The HTML standard fixes the list of names. packages/kapi-format decodes them
// with another table, and reads this file as well.
func TestCharacterReferenceKnowsTheHTMLNames(t *testing.T) {
	var names map[string]string
	readTestdata(t, "html-character-names.json", &names)
	require.Len(t, names, 2125)
	for name, want := range names {
		got, ok := CharacterReference(&PlaceholderRun{Data: "&" + name + ";"})
		if name == "nLt" || name == "nGt" {
			assert.False(t, ok, "the Go library leaves %s out", name)
			continue
		}
		assert.True(t, ok, name)
		assert.Equal(t, want, got, name)
	}
}

func readTestdata(t *testing.T, name string, into any) {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, into))
}
