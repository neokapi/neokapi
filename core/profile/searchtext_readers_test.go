package profile_test

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/registry"
)

// Each reader that keeps a character reference as an inline code gives it a
// type of its own, or none. A word beside one is a word in all of them.
func TestATermBesideAReferenceIsFoundInEveryFormat(t *testing.T) {
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	rules := []profile.TermRuleSet{{Rules: []profile.TermRule{{Term: "login", Replacement: "sign-in"}}}}

	for name, doc := range map[registry.FormatID]string{
		"html":     "<p>Safe login&nbsp;page.</p>",
		"markdown": "Safe login&nbsp;page.\n",
		"mdx":      "Safe login&nbsp;page.\n",
		"vtt":      "WEBVTT\n\n00:01.000 --> 00:02.000\nSafe login&nbsp;page.\n",
		"xliff": `<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2"><file original="x.html" source-language="en" target-language="fr" datatype="html"><body>` +
			`<trans-unit id="1"><source>Safe login<ph id="1">&amp;nbsp;</ph>page.</source></trans-unit></body></file></xliff>`,
	} {
		t.Run(string(name), func(t *testing.T) {
			var found []string
			codes := 0
			for _, b := range readBlocks(t, reg, name, doc) {
				for _, r := range b.SourceRuns() {
					if r.Ph != nil {
						codes++
					}
				}
				text := b.SourceText()
				for _, h := range profile.MatchTermRulesInRuns(rules, text, b.SourceRuns()) {
					found = append(found, text[h.Start:h.End])
				}
			}
			assert.Equal(t, 1, codes, "the reader keeps the reference as a code")
			assert.Equal(t, []string{"login"}, found)
		})
	}
}

// Each reader keeps a line break or a tab in its own way: as a placeholder, as
// a pair of codes, or as a character. A word beside one is a word in all.
func TestATermBesideALineBreakIsFoundInEveryFormat(t *testing.T) {
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	rules := []profile.TermRuleSet{{Rules: []profile.TermRule{{Term: "login", Replacement: "sign-in"}}}}
	xliff := func(code string) string {
		return `<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2"><file original="x.html" source-language="en" target-language="fr" datatype="html"><body>` +
			`<trans-unit id="1"><source>Safe` + code + `login</source></trans-unit></body></file></xliff>`
	}
	cases := []struct {
		name registry.FormatID
		doc  string
	}{
		{"html", "<p>Safe<br>login<br/>page</p>"},
		{"markdown", "Safe<br>login<br />page\n"},
		{"markdown", "Safe\\\nlogin  \npage\n"},
		{"mdx", "Safe<br/>login<br />page\n"},
		{"androidxml", `<resources><string name="a">Safe<br/>login</string></resources>`},
		{"xliff", xliff(`<x id="1" ctype="lb"/>`)},
		{"xliff", xliff(`<ph id="1">&lt;br/&gt;</ph>`)},
		{"properties", "a=Safe\\nlogin\\tpage\n"},
	}
	for _, tc := range cases {
		t.Run(string(tc.name), func(t *testing.T) {
			var found []string
			for _, b := range readBlocks(t, reg, tc.name, tc.doc) {
				text := b.SourceText()
				for _, h := range profile.MatchTermRulesInRuns(rules, text, b.SourceRuns()) {
					found = append(found, text[h.Start:h.End])
				}
			}
			assert.Equal(t, []string{"login"}, found)
		})
	}
}

// readBlocks reads doc with the reader of a format.
func readBlocks(t *testing.T, reg *registry.FormatRegistry, name registry.FormatID, doc string) []*model.Block {
	t.Helper()
	reader, err := reg.NewReader(name)
	require.NoError(t, err)
	defer reader.Close()
	writer, err := reg.NewWriter(name)
	require.NoError(t, err)
	defer writer.Close()
	if store := format.NewWiredReadSkeleton(reader, writer); store != nil {
		defer store.Close()
	}
	require.NoError(t, reader.Open(t.Context(), &model.RawDocument{
		URI: "page", SourceLocale: "en", TargetLocale: "fr", Encoding: "UTF-8", Reader: io.NopCloser(strings.NewReader(doc)),
	}))
	var blocks []*model.Block
	for part := range reader.Read(t.Context()) {
		require.NoError(t, part.Error)
		if b, ok := part.Part.Resource.(*model.Block); ok {
			blocks = append(blocks, b)
		}
	}
	return blocks
}
