package xliff_test

import (
	"bytes"
	"testing"

	"github.com/neokapi/neokapi/core/formats/xliff"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// candidateLanguages holds one candidate for each way a document says which
// language a candidate is in, and one that does not say.
var candidateLanguages = wrapXLIFF(`      <trans-unit id="1">
        <source>Hello</source>
        <target>Bonjour</target>
        <alt-trans origin="on the target">
          <target xml:lang="fr-CA">Allo</target>
        </alt-trans>
        <alt-trans origin="on the candidate" xml:lang="de">
          <target>Hallo</target>
        </alt-trans>
        <alt-trans origin="on both" xml:lang="fr">
          <target xml:lang="nb">Hei</target>
        </alt-trans>
        <alt-trans origin="not said">
          <target>Salut</target>
        </alt-trans>
      </trans-unit>`)

func TestReader_ACandidateHasTheLanguageTheDocumentSays(t *testing.T) {
	t.Parallel()
	blocks := readXLIFFBlocks(t, candidateLanguages)
	require.Len(t, blocks, 1)
	got := map[string]model.LocaleID{}
	for _, a := range blocks[0].AltTranslations() {
		got[a.Origin] = a.Locale
	}
	assert.Equal(t, map[string]model.LocaleID{
		"on the target": "fr-CA", "on the candidate": "de", "on both": "nb", "not said": "",
	}, got)
}

// A document built from its blocks labels each candidate with the language
// the candidate is in. The file is a French one, and one that holds German
// or does not say is not labelled French.
func TestWriter_ACandidateIsLabelledWithItsOwnLanguage(t *testing.T) {
	t.Parallel()
	block := model.NewBlock("1", "Hello")
	block.SourceLocale = model.LocaleEnglish
	block.SetTargetText("fr", "Bonjour")
	for _, a := range []*model.AltTranslation{
		{Locale: "fr", Target: []model.Run{model.TextR("Salut")}},
		{Locale: "de", Target: []model.Run{model.TextR("Hallo")}},
		{Target: []model.Run{model.TextR("Hei")}},
	} {
		block.AddAltTranslation(a)
	}

	var buf bytes.Buffer
	writer := xliff.NewWriter()
	require.NoError(t, writer.SetOutputWriter(&buf))
	writer.SetLocale("fr")
	require.NoError(t, writer.Write(t.Context(), testutil.PartsToChannel([]*model.Part{{Type: model.PartBlock, Resource: block}})))
	require.NoError(t, writer.Close())

	out := buf.String()
	assert.Contains(t, out, `<target xml:lang="fr">Salut</target>`)
	assert.Contains(t, out, `<target xml:lang="de">Hallo</target>`)
	assert.Contains(t, out, `<target>Hei</target>`)
}

// A document read and built again says of each candidate what it said before.
func TestRoundTrip_CandidateLanguagesWithoutASkeleton(t *testing.T) {
	t.Parallel()
	languages := func(doc string) map[string]model.LocaleID {
		out := map[string]model.LocaleID{}
		for _, a := range readXLIFFBlocks(t, doc)[0].AltTranslations() {
			out[a.Origin] = a.Locale
		}
		return out
	}
	assert.Equal(t, languages(candidateLanguages), languages(snippetRoundtripNoSkeleton(t, candidateLanguages)))
}
