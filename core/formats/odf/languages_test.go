package odf_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
)

const odfNamespaces = ` xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"` +
	` xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"` +
	` xmlns:style="urn:oasis:names:tc:opendocument:xmlns:style:1.0"` +
	` xmlns:fo="urn:oasis:names:tc:opendocument:xmlns:xsl-fo-compatible:1.0"`

// languageStyle is a style:style that sets the language in attrs.
func languageStyle(family, name, parent, attrs string) string {
	if parent != "" {
		parent = ` style:parent-style-name="` + parent + `"`
	}
	return `<style:style style:name="` + name + `" style:family="` + family + `"` + parent + `>` +
		`<style:text-properties fo:color="#000000" ` + attrs + `/></style:style>`
}

func languageContent(automatic, body string) string {
	return `<office:document-content` + odfNamespaces + `><office:automatic-styles>` + automatic +
		`</office:automatic-styles><office:body><office:text>` + body + `</office:text></office:body></office:document-content>`
}

func languageStyles(named, automatic, footer string) string {
	return `<office:document-styles` + odfNamespaces + `><office:styles>` + named + `</office:styles><office:automatic-styles>` +
		automatic + `</office:automatic-styles><office:master-styles><style:master-page style:name="Standard"><style:footer>` +
		footer + `</style:footer></style:master-page></office:master-styles></office:document-styles>`
}

// The language that a style sets becomes a language span over the words in
// that style.
func TestReader_RecordsLanguagesOfStyles(t *testing.T) {
	named := strings.Join([]string{
		languageStyle("paragraph", "Standard", "", `fo:language="en" fo:country="US"`),
		languageStyle("paragraph", "Zitat", "Standard", `fo:language="de" fo:country="DE"`),
		languageStyle("text", "Foreign", "", `fo:language="fr" fo:country="none"`),
		languageStyle("text", "A", "B", ``),
		languageStyle("text", "B", "A", ``),
	}, "")
	automatic := strings.Join([]string{
		languageStyle("text", "T1", "", `fo:language="fr" fo:country="CA"`),
		languageStyle("text", "T2", "Foreign", ``),
		languageStyle("text", "T3", "", `fo:language="none" fo:country="none"`),
		languageStyle("text", "T4", "", `fo:language="en" fo:country="GB"`),
		languageStyle("text", "T5", "", `fo:language="zh" fo:script="Hant" fo:country="TW"`),
		languageStyle("text", "T6", "", `fo:language="qtz" style:rfc-language-tag="de-CH-1901"`),
		languageStyle("text", "T7", "A", ``),
		languageStyle("paragraph", "P1", "Zitat", ``),
	}, "")
	span := func(style, words string) string {
		return `<text:span text:style-name="` + style + `">` + words + `</text:span>`
	}
	tests := []struct {
		name, body string
		want       []string
	}{
		{"words in an automatic style", `<text:p>They said ` + span("T1", "bonjour") + `.</text:p>`, []string{"bonjour: fr-CA"}},
		{"neighbours in one language are one span", `<text:p>` + span("T1", "bon") + span("T1", "jour") + ` hello</text:p>`, []string{"bonjour: fr-CA"}},
		{"an inherited language", `<text:p>A ` + span("T2", "mot") + `</text:p>`, []string{"mot: fr"}},
		{"a named style", `<text:p>A ` + span("Foreign", "mot") + `</text:p>`, []string{"mot: fr"}},
		{"a paragraph and the words inside it in another language", `<text:p text:style-name="P1">Er sagte ` + span("T4", "hello") + ` und ging</text:p>`, []string{"Er sagte : de-DE", " und ging: de-DE"}},
		{"words without a language in a German paragraph", `<text:p text:style-name="P1">Siehe ` + span("T3", "X-41") + `</text:p>`, []string{"Siehe : de-DE"}},
		{"a span in a span takes the inner language", `<text:p>` + span("T1", "un "+span("T5", "字")+span("T9", " mot")) + `</text:p>`, []string{"un : fr-CA", "字: zh-Hant-TW", " mot: fr-CA"}},
		{"a tag that the parts cannot express", `<text:p>` + span("T6", "Strasse") + `</text:p>`, []string{"Strasse: de-CH-1901"}},
		{"the document's own language and a form of it", `<text:p text:style-name="Standard">All ` + span("T4", "English") + `</text:p>`, nil},
		{"styles that inherit in a circle", `<text:p>` + span("T7", "round") + `</text:p>`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := makeODFZipWithStyles(mimeODT, languageContent(automatic, tt.body), languageStyles(named, "", ""))
			blocks := testutil.FilterBlocks(readParts(t, data))
			require.Len(t, blocks, 1)
			assert.Equal(t, tt.want, testutil.SpanFacts(blocks[0]))
		})
	}
}

// The automatic styles of the content and of the page styles are apart: T1 is
// French in the text and German in the footer.
func TestReader_KeepsAutomaticStylesOfPartsApart(t *testing.T) {
	const body = `<text:p><text:span text:style-name="T1">mot</text:span></text:p>`
	data := makeODFZipWithStyles(mimeODT,
		languageContent(languageStyle("text", "T1", "", `fo:language="fr"`), body),
		languageStyles("", languageStyle("text", "T1", "", `fo:language="de"`), body))
	var got [][]string
	for _, b := range testutil.FilterBlocks(readParts(t, data)) {
		got = append(got, testutil.SpanFacts(b))
	}
	assert.Equal(t, [][]string{{"mot: fr"}, {"mot: de"}}, got)
}

// The language a file is read as decides what is another language.
func TestReader_LanguageOfTheDocumentRecordsNothing(t *testing.T) {
	data := makeODFZip(mimeODT, languageContent(languageStyle("text", "T1", "", `fo:language="fr"`),
		`<text:p><text:span text:style-name="T1">mot</text:span></text:p>`))
	reader := openReaderAs(t, data, model.LocaleID("fr-CA"))
	defer reader.Close()
	blocks := testutil.FilterBlocks(testutil.CollectParts(t, reader.Read(t.Context())))
	require.Len(t, blocks, 1)
	assert.Empty(t, testutil.SpanFacts(blocks[0]))
}
