package html_test

import (
	"testing"

	htmlfmt "github.com/neokapi/neokapi/core/formats/html"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Inline markup that declares a language or a role becomes span facts on the
// block, over the words it wraps.
func TestReader_RecordsSpanFactsFromInlineMarkup(t *testing.T) {
	parts := readHTML(t, `<html lang="en"><body><p>He said <span lang="fr">je ne sais quoi</span>, <q>hello</q>, <cite>Moby-Dick</cite> and <code>x=1</code> <i lang="la">ad hoc</i>.</p></body></html>`)
	var block *model.Block
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok && p.Type == model.PartBlock {
			block = b
		}
	}
	require.NotNil(t, block)
	runs := block.SourceRuns()
	languages := map[string]string{}
	roles := map[string]model.SpanRole{}
	for _, f := range block.SpanFacts() {
		if f.Language != "" {
			languages[f.Text(runs)] = f.Language
		} else {
			roles[f.Text(runs)] = f.Role
		}
	}
	assert.Equal(t, map[string]string{"je ne sais quoi": "fr", "ad hoc": "la"}, languages)
	assert.Equal(t, map[string]model.SpanRole{
		"hello": model.SpanRoleQuotation, "Moby-Dick": model.SpanRoleCitation, "x=1": model.SpanRoleCode,
	}, roles)
}

// A block whose markup declares nothing carries no span facts.
func TestReader_NoSpanFactsWithoutMarkup(t *testing.T) {
	for _, p := range readHTML(t, `<p>Plain <b>bold</b> text.</p>`) {
		if b, ok := p.Resource.(*model.Block); ok {
			assert.Empty(t, b.SpanFacts())
		}
	}
}

func TestLanguageOfStartTag(t *testing.T) {
	for _, tt := range []struct{ tag, want string }{
		{`<span lang="fr">`, "fr"},
		{`<i lang='la' class="x">`, "la"},
		{`<span xml:lang="de-CH">`, "de-CH"},
		{`<span lang="en" xml:lang="de-CH">`, "de-CH"},
		{`<span LANG=nb>`, "nb"},
		{`<a hreflang="fr" href="/x">`, ""},
		{`<span data-lang="fr">`, ""},
		{`<span>`, ""},
		{`</span>`, ""},
		{``, ""},
		// Characters whose lower case has another byte length.
		{`<span title="İİİİİİİİ" lang="tr">`, "tr"},
		{`<span İİİİİİİİİİİİ lang="tr">`, "tr"},
		{`<span ẞẞẞẞ="x" lang="de">`, "de"},
		{`<span lang="İ`, ""},
		{`<İİİİ lang="x">`, ""}, // not a start tag: a tag name begins with an ASCII letter
	} {
		assert.NotPanics(t, func() {
			assert.Equal(t, tt.want, htmlfmt.LanguageOfStartTag(tt.tag), tt.tag)
		}, tt.tag)
	}
}

func FuzzLanguageOfStartTag(f *testing.F) {
	for _, seed := range []string{`<span lang="fr">`, `<span İ lang="tr">`, `<b ẞ=1 xml:lang=de>`, `<q lang='`} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, tag string) {
		_ = htmlfmt.LanguageOfStartTag(tag)
	})
}
