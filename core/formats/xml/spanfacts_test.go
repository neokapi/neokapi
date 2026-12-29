package xml

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
)

// readSpanFacts reads src with the named elements inline and lists the span
// facts of each block that has any. The two ways of reading, with a skeleton
// and without, record the same.
func readSpanFacts(t *testing.T, src string, inline ...string) [][]string {
	t.Helper()
	read := func(store *format.SkeletonStore) [][]string {
		r := NewReader()
		cfg := &Config{}
		cfg.Reset()
		cfg.InlineElements = inline
		require.NoError(t, r.SetConfig(cfg))
		if store != nil {
			r.SetSkeletonStore(store)
		}
		require.NoError(t, r.Open(t.Context(), testutil.RawDocFromString(src, model.LocaleEnglish)))
		defer r.Close()
		var out [][]string
		for _, b := range testutil.CollectBlocks(t, r.Read(t.Context())) {
			if facts := testutil.SpanFacts(b); facts != nil {
				out = append(out, facts)
			}
		}
		return out
	}
	store, err := format.NewSkeletonStore()
	require.NoError(t, err)
	defer store.Close()
	facts := read(nil)
	assert.Equal(t, facts, read(store))
	return facts
}

func TestReader_RecordsSpanFacts(t *testing.T) {
	tests := []struct {
		name, src string
		inline    []string
		want      [][]string
	}{
		{
			name:   "xml:lang on an inline element",
			src:    `<doc><p>He said <t xml:lang="fr">bonjour <b>toi</b></t>, <b>twice</b>.</p><p xml:lang="de">Alles.</p></doc>`,
			inline: []string{"t", "b"},
			want:   [][]string{{"bonjour toi: fr"}},
		},
		{
			name:   "an element of no known vocabulary has no role",
			src:    `<faq><item><q>Why?</q> <code>42</code></item></faq>`,
			inline: []string{"q", "code"},
		},
		{
			name:   "DocBook 5 by its namespace",
			src:    `<para xmlns="http://docbook.org/ns/docbook">The <quote>best</quote> of <citetitle xml:lang="fr">Candide</citetitle>: <filename>a.txt</filename> <emphasis>now</emphasis>.</para>`,
			inline: []string{"quote", "citetitle", "filename", "emphasis"},
			want:   [][]string{{"Candide: fr", "best: quotation", "Candide: citation", "a.txt: code"}},
		},
		{
			name: "DocBook 4 by its document type",
			src: `<!DOCTYPE para PUBLIC "-//OASIS//DTD DocBook XML V4.5//EN" "docbookx.dtd">
<para>Press <userinput>q</userinput>.</para>`,
			inline: []string{"userinput"},
			want:   [][]string{{"q: code"}},
		},
		{
			name: "DITA by its document type",
			src: `<!DOCTYPE topic PUBLIC "-//OASIS//DTD DITA Topic//EN" "topic.dtd">
<topic><p>He said <q>go</q> in <cite>Emma</cite> with <codeph>x=1</codeph> and a <term>word</term>.</p></topic>`,
			inline: []string{"q", "cite", "codeph", "term"},
			want:   [][]string{{"go: quotation", "Emma: citation", "x=1: code"}},
		},
		{
			name:   "DITA by the version on its root",
			src:    `<topic xmlns:ditaarch="http://dita.oasis-open.org/architecture/2005/" ditaarch:DITAArchVersion="1.3"><p>Run <cmdname>ls</cmdname>.</p></topic>`,
			inline: []string{"cmdname"},
			want:   [][]string{{"ls: code"}},
		},
		{
			name: "an element that no setting lists, read as part of the text around it",
			src: `<!DOCTYPE topic PUBLIC "-//OASIS//DTD DITA Topic//EN" "topic.dtd">
<topic><p>He said <q>go</q>.</p></topic>`,
			want: [][]string{{"go: quotation"}},
		},
		{
			name:   "HTML elements by their namespace",
			src:    `<entry xmlns:h="http://www.w3.org/1999/xhtml"><p>Say <h:q>hi</h:q> or <h:kbd>x</h:kbd>, <q>not this</q>.</p></entry>`,
			inline: []string{"q", "kbd"},
			want:   [][]string{{"hi: quotation", "x: code"}},
		},
		{
			name:   "each part of a text that a block divides",
			src:    `<doc><p>One <t xml:lang="fr">deux</t><list><item>N</item></list> three <t xml:lang="la">quattuor</t></p></doc>`,
			inline: []string{"t"},
			want:   [][]string{{"deux: fr"}, {"quattuor: la"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, readSpanFacts(t, tt.src, tt.inline...))
		})
	}
}
