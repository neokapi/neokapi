package odf_test

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/odf"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// editODF reads a document, calls edit on each block and returns the document
// the writer writes for locale, through the pair that `kapi run` uses.
func editODF(t *testing.T, source []byte, locale model.LocaleID, edit func(*model.Block)) []byte {
	t.Helper()
	ctx := t.Context()
	reader, writer, _ := registryPair(t)
	require.NoError(t, reader.Open(ctx, testutil.RawDocFromReader(bytes.NewReader(source), "test.odt", model.LocaleEnglish)))
	parts := testutil.CollectParts(t, reader.Read(ctx))
	require.NoError(t, reader.Close())
	for _, b := range testutil.FilterBlocks(parts) {
		edit(b)
	}
	var out bytes.Buffer
	require.NoError(t, writer.SetOutputWriter(&out))
	writer.SetLocale(locale)
	writer.(format.OriginalContentSetter).SetOriginalContent(source)
	require.NoError(t, writer.Write(ctx, testutil.PartsToChannel(parts)))
	require.NoError(t, writer.Close())
	return out.Bytes()
}

// editTexts returns the text of each block with its codes.
func editTexts(t *testing.T, data []byte) []string {
	t.Helper()
	var out []string
	for _, b := range testutil.FilterBlocks(readParts(t, data)) {
		out = append(out, model.RunsEditText(b.SourceRuns()))
	}
	return out
}

func contentXML(t *testing.T, data []byte) string {
	t.Helper()
	entries, _, _ := zipEntries(t, data)
	return string(entries["content.xml"])
}

// An edit of a word changes only the word in a document that LibreOffice
// saved: the tab, the two spaces and the line break beside it stay the
// elements they are.
func TestEditKeepsWhiteSpaceOfALibreOfficeFile(t *testing.T) {
	for _, tc := range []struct {
		file string
		mime string
		// respelled is what the writer writes in another form with the same
		// meaning.
		respelled *strings.Replacer
	}{
		{file: "libreoffice-text.odt", mime: mimeODT},
		{file: "libreoffice-slides.odp", mime: mimeODP},
		{
			file: "libreoffice-sheet.ods", mime: mimeODS,
			// LibreOffice writes the spaces of a formatted cell as characters.
			respelled: strings.NewReplacer(`<text:p>  Bakers`, `<text:p><text:s text:c="2"/>Bakers`),
		},
	} {
		t.Run(tc.file, func(t *testing.T) {
			source, err := os.ReadFile(filepath.Join("testdata", tc.file))
			require.NoError(t, err)
			edited := 0
			out := editODF(t, source, "", func(b *model.Block) {
				runs := b.SourceRuns()
				for i, r := range runs {
					if r.Text != nil && strings.Contains(r.Text.Text, "utilize") {
						runs[i].Text.Text = strings.ReplaceAll(r.Text.Text, "utilize", "use")
						edited++
					}
				}
				b.SetSourceRuns(runs)
			})
			require.Positive(t, edited)
			requireODFPackage(t, out, tc.mime)

			want := strings.ReplaceAll(contentXML(t, source), "utilize", "use")
			if tc.respelled != nil {
				want = tc.respelled.Replace(want)
			}
			assert.Equal(t, want, contentXML(t, out))

			before := editTexts(t, source)
			for i := range before {
				before[i] = strings.ReplaceAll(before[i], "utilize", "use")
			}
			assert.Equal(t, before, editTexts(t, out), "the document reads back as it was edited")
		})
	}
}

// White space in an edited paragraph is written as OpenDocument keeps it, and
// a second pass changes nothing.
func TestWriteWhiteSpaceOfAParagraph(t *testing.T) {
	for _, tc := range []struct{ name, text, want, back string }{
		{name: "tab", text: "a\tb", want: `a<text:tab/>b`},
		{name: "two tabs", text: "a\t\tb", want: `a<text:tab/><text:tab/>b`},
		{name: "one space", text: "a b", want: `a b`},
		{name: "two spaces", text: "a  b", want: `a <text:s/>b`},
		{name: "four spaces", text: "a    b", want: `a <text:s text:c="3"/>b`},
		{name: "space at the start and the end", text: " a ", want: `<text:s/>a `},
		{name: "spaces at the start and the end", text: "  a  ", want: `<text:s text:c="2"/>a <text:s/>`},
		{name: "spaces around a tab", text: "a  \t  b", want: `a <text:s/><text:tab/> <text:s/>b`},
		{name: "line break", text: "a\nb", want: `a<text:line-break/>b`, back: `a<x id="s1/"/>b`},
		{name: "line break of two characters", text: "a\r\nb", want: `a<text:line-break/>b`, back: `a<x id="s1/"/>b`},
		{name: "characters with a meaning in XML", text: "<b>\t& c", want: `&lt;b&gt;<text:tab/>&amp; c`},
		{name: "no-break spaces", text: "a\u00a0\u00a0b", want: "a\u00a0\u00a0b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, mime := range []string{mimeODT, mimeODS, mimeODP} {
				source := makeODFZip(mime, odtBody(`<text:h>word</text:h><text:p text:style-name="P1">word</text:p>`))
				give := func(b *model.Block) { b.SetSourceText(tc.text) }
				out := editODF(t, source, "", give)
				assert.Contains(t, contentXML(t, out), `<text:h>`+tc.want+`</text:h><text:p text:style-name="P1">`+tc.want+`</text:p>`)

				back := tc.text
				if tc.back != "" {
					back = tc.back
				}
				assert.Equal(t, []string{back, back}, editTexts(t, out))

				// A translation is written in the same form.
				translated := editODF(t, source, "nb", func(b *model.Block) { b.SetTargetText("nb", tc.text) })
				assert.Equal(t, contentXML(t, out), contentXML(t, translated))
			}
		})
	}
}

// A space counts by what stands before it in the paragraph, across the codes
// between them.
func TestWriteSpacesBesideInlineMarkup(t *testing.T) {
	for _, tc := range []struct{ name, paragraph, want string }{
		{
			"space on both sides of a span",
			`a <text:span>X</text:span> b`,
			`a <text:span><text:s/>x </text:span><text:s/>b`,
		},
		{
			"space after a line break",
			`a X<text:line-break/> b`,
			`a <text:s/>x <text:line-break/> b`,
		},
		{
			"space after a field",
			`X <text:page-number>1</text:page-number> b`,
			`<text:s/>x <text:s/><text:page-number>1</text:page-number><text:s/>b`,
		},
		{
			"a field takes no element for white space",
			`X <text:date>1  2</text:date> b`,
			`<text:s/>x <text:s/><text:date>1  2</text:date><text:s/>b`,
		},
		{
			"the paragraph of a note starts anew",
			`X<text:note><text:note-citation>1</text:note-citation><text:note-body><text:p>X  </text:p></text:note-body></text:note> b`,
			`<text:s/>x <text:note><text:note-citation>1</text:note-citation><text:note-body><text:p><text:s/>x <text:s/></text:p></text:note-body></text:note><text:s/>b`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := makeODFZip(mimeODT, odtBody(`<text:p>`+tc.paragraph+`</text:p>`))
			var given string
			out := editODF(t, source, "", func(b *model.Block) {
				runs := b.SourceRuns()
				for i, r := range runs {
					if r.Text != nil {
						runs[i].Text.Text = strings.ReplaceAll(r.Text.Text, "X", " x ")
					}
				}
				b.SetSourceRuns(runs)
				given = model.RunsEditText(runs)
			})
			assert.Contains(t, contentXML(t, out), `<text:p>`+tc.want+`</text:p>`)
			assert.Equal(t, []string{given}, editTexts(t, out))
		})
	}
}

// Text outside a paragraph takes no element for its white space.
func TestWriteWhiteSpaceOutsideAParagraph(t *testing.T) {
	source := makeODFZip(mimeODS, odtBody(
		`<text:list-level-style-number style:num-prefix="word"/>`+
			`<text:index-title-template>word</text:index-title-template>`))
	out := editODF(t, source, "", func(b *model.Block) { b.SetSourceText("a\tb  c") })
	assert.Contains(t, contentXML(t, out),
		`<text:list-level-style-number style:num-prefix="a`+"\t"+`b  c"/>`+
			`<text:index-title-template>a`+"\t"+`b  c</text:index-title-template>`)
}

// The elements get the prefix the document uses for its text elements.
func TestWriteWhiteSpaceWithThePrefixOfTheDocument(t *testing.T) {
	source := makeODFZip(mimeODT, strings.NewReplacer("<text:", "<t:", "</text:", "</t:", "xmlns:text=", "xmlns:t=").
		Replace(odtBody(`<text:p>word</text:p>`)))
	out := editODF(t, source, "", func(b *model.Block) { b.SetSourceText("a\tb   c\nd") })
	assert.Contains(t, contentXML(t, out), `<t:p>a<t:tab/>b <t:s t:c="2"/>c<t:line-break/>d</t:p>`)
	assert.Equal(t, []string{"a\tb   c" + `<x id="s1/"/>d`}, editTexts(t, out))
}

// Character data is read as a program that opens the file reads it: a line
// break or a tab character is a space, several are one, and the paragraph
// does not start with one.
func TestReadWhiteSpaceCharacters(t *testing.T) {
	for _, tc := range []struct{ name, paragraph, want string }{
		{"lines of a file laid out by hand", "\n    a\n\tb\r\n  c\n", "a b c "},
		{"spaces", "a   b", "a b"},
		{"across a span", `a <text:span> b </text:span> c`, `a <x id="s1"/>b <x id="/s1"/>c`},
		{"across a bookmark", `a <text:bookmark text:name="m"/> b`, `a <x id="s1"/><x id="/s1"/>b`},
		{"after a tab", `a<text:tab/> b`, "a\t b"},
		{"after a space element", `<text:s/> a`, "  a"},
		{"after a line break", `a <text:line-break/> b`, `a <x id="s1/"/> b`},
		{"after a field", `a <text:page-number>1</text:page-number> b`, `a <x id="s1/"/> b`},
		{"after a date", `a <text:date>1</text:date> b`, `a <x id="s1"/>1<x id="/s1"/> b`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := odtBody(`<text:p>` + tc.paragraph + `</text:p>`)
			for _, mime := range []string{mimeODT, mimeODP} {
				assert.Equal(t, []string{tc.want}, editTexts(t, makeODFZip(mime, body)))
			}
		})
	}

	// Calc keeps the character data of a cell as it is written.
	assert.Equal(t, []string{"  a  b "}, editTexts(t, makeODFZip(mimeODS, odtBody(`<text:p>  a  b </text:p>`))))
}

// An edited paragraph keeps the spelling of its quotation marks: a character
// reference, as LibreOffice writes it, or the plain character.
func TestEditKeepsQuotationMarks(t *testing.T) {
	const link = `<text:a xlink:href="a.html" office:name="the &quot;big&quot; one">`
	for name, tc := range map[string]struct{ content, want string }{
		"plain characters":     {`The "client" can't pay.`, `The "guest" can't pay.`},
		"character references": {`The &quot;client&quot; can&apos;t pay.`, `The &quot;guest&quot; can&apos;t pay.`},
		"one of each":          {`The &quot;client&quot; can't pay.`, `The &quot;guest&quot; can't pay.`},
		"beside a tag": {
			`The client's ` + link + `"client" page</text:a>.`,
			`The guest's ` + link + `"guest" page</text:a>.`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			source := makeODFZip(mimeODT, odtBody(`<text:p>`+tc.content+`</text:p>`))
			out := editODF(t, source, "", func(b *model.Block) {
				runs := b.SourceRuns()
				for i, r := range runs {
					if r.Text != nil {
						runs[i].Text.Text = strings.ReplaceAll(r.Text.Text, "client", "guest")
					}
				}
				b.SetSourceRuns(runs)
			})
			assert.Contains(t, contentXML(t, out), `<text:p>`+tc.want+`</text:p>`)
		})
	}
}

// The mimetype entry is stored first with no extra field and no data
// descriptor, so the type of the package is at a fixed place (OpenDocument 1.3
// part 2, section 3.3).
func TestWriteMimetypeEntry(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("testdata", "libreoffice-text.odt"))
	require.NoError(t, err)
	out := source
	for range 2 {
		out = editODF(t, out, "", func(*model.Block) {})
		const nameAt = 30
		require.Equal(t, "PK\x03\x04", string(out[:4]))
		assert.Zero(t, binary.LittleEndian.Uint16(out[6:]), "flags")
		assert.Zero(t, binary.LittleEndian.Uint16(out[8:]), "compression method")
		assert.Zero(t, binary.LittleEndian.Uint16(out[28:]), "length of the extra field")
		assert.Equal(t, "mimetype"+mimeODT, string(out[nameAt:nameAt+len("mimetype"+mimeODT)]))
	}
}

// A line break given as a character comes back as a code, and KeptRuns gives
// the content in that form, so the same edit a second time changes nothing.
func TestKeptRunsOfALineBreak(t *testing.T) {
	source := makeODFZip(mimeODT, odtBody(`<text:p>a <text:span>b</text:span> c</text:p>`))
	var kept string
	out := editODF(t, source, "", func(b *model.Block) {
		runs := b.SourceRuns()
		given := append([]model.Run{model.TextR("one\r\ntwo\n")}, runs...)
		kept = model.RunsEditText(odf.NewWriter().KeptRuns(b, given))
		assert.Equal(t, "s1", runs[1].PcOpen.ID, "the runs given stay as they are")
		b.SetSourceRuns(given)
	})
	assert.Equal(t, `one<x id="s1/"/>two<x id="s2/"/>a <x id="s3"/>b<x id="/s3"/> c`, kept)
	assert.Equal(t, []string{kept}, editTexts(t, out))
}
