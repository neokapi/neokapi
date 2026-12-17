package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEscapeLiteralTags(t *testing.T) {
	for _, tc := range []struct{ text, escaped string }{
		{`plain text`, `plain text`},
		{`<xliff> and <x>`, `<xliff> and <x>`},
		{`<x id="1"/>`, `&lt;x id="1"/>`},
		{"<x\tid=\"b2\" />", "&lt;x\tid=\"b2\" />"},
		{`&lt;x id="1"/>`, `&amp;lt;x id="1"/>`},
		{`&amp;lt;x id="1"/>`, `&amp;amp;lt;x id="1"/>`},
		{`&lt;xliff> &amp; &lt;x`, `&lt;xliff> &amp; &lt;x`},
		{`<x id="<x id="/> foo "/>`, `&lt;x id="&lt;x id="/> foo "/>`},
	} {
		got := EscapeLiteralTags(tc.text)
		assert.Equal(t, tc.escaped, got, tc.text)
		assert.Equal(t, tc.text, UnescapeLiteralTags(got), tc.text)
		assert.Empty(t, runPlaceholderTagRe.FindAllString(got, -1), "no tag in %q", got)
	}
}

// Text that holds the tag syntax is shown escaped, and a reply that keeps it
// reads back as the same text, never as a code.
func TestRunsModelText_LiteralTagsAreText(t *testing.T) {
	src := []Run{
		TextR(`Write `),
		{PcOpen: &PcOpenRun{ID: "1", Type: "fmt:code", Data: "`"}},
		{Text: &TextRun{Text: `<x id="b1"/>`, NoTranslate: true}},
		{PcClose: &PcCloseRun{ID: "1", Type: "fmt:code", Data: "`"}},
		TextR(` or <x `),
		TextR(`id="e1"/>, escaped as &lt;x id="1"/>.`),
	}
	text, codes := RunsModelText(src)
	assert.Equal(t, "Write <x id=\"b1\"/>&lt;x id=\"b1\"/><x id=\"e1\"/> or &lt;x id=\"e1\"/>, escaped as &amp;lt;x id=\"1\"/>.", text,
		"a literal split across two text runs is escaped too")

	got := codes.ParseRuns(text, src)
	assert.True(t, DiffRunCodes(src, got).Balanced())
	assert.Equal(t, RunsText(src), RunsText(got))
}

// FuzzLiteralTags: escaping is reversed exactly, and escaped text holds no tag.
func FuzzLiteralTags(f *testing.F) {
	for _, s := range []string{
		`<x id="1"/>`, `&lt;x id="1"/>`, `&amp;amp;lt;x  id="p1" />`, "<x\n", `&<x &lt;&lt;x `,
		`<x id="<x id="/> foo "/>`, `&amp;lt;x`, "",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		esc := EscapeLiteralTags(s)
		require.Equal(t, s, UnescapeLiteralTags(esc))
		require.Empty(t, runPlaceholderTagRe.FindAllString(esc, -1))

		// Beside a real code, the text reads back as itself.
		src := []Run{TextR(s), {Ph: &PlaceholderRun{ID: "1"}}, TextR(s)}
		text, codes := RunsModelText(src)
		got := codes.ParseRuns(text, src)
		require.True(t, DiffRunCodes(src, got).Balanced(), "%q", text)
		require.Equal(t, strings.Repeat(s, 2), RunsText(got))
	})
}
