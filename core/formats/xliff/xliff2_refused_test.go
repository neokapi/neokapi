package xliff_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/formats/xliff"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
)

// An XLIFF 2 document handed to the XLIFF 1.2 reader is refused. The reader
// looks for <trans-unit>, which XLIFF 2 does not have, so a read would report
// a document with no content and every check of it would check nothing.
func TestReadRefusesAnXLIFF2Document(t *testing.T) {
	for name, root := range map[string]string{
		"by namespace":         `<xliff xmlns="urn:oasis:names:tc:xliff:document:2.0" srcLang="en" trgLang="fr">`,
		"by version":           `<xliff version="2.1" srcLang="en" trgLang="fr">`,
		"by 2.2 namespace":     `<xliff xmlns="urn:oasis:names:tc:xliff:document:2.2" version="2.2" srcLang="en">`,
		"namespace and prefix": `<x:xliff xmlns:x="urn:oasis:names:tc:xliff:document:2.0" version="2.0" srcLang="en">`,
	} {
		t.Run(name, func(t *testing.T) {
			closing := "</xliff>"
			if name == "namespace and prefix" {
				closing = "</x:xliff>"
			}
			doc := `<?xml version="1.0" encoding="UTF-8"?>` + "\n" + root + `<file id="f1"><unit id="u1"><segment><source>Hello</source></segment></unit></file>` + closing
			reader := xliff.NewReader()
			require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(doc, model.LocaleEnglish)))
			defer reader.Close()
			var err error
			for r := range reader.Read(t.Context()) {
				if r.Error != nil {
					err = r.Error
				}
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), "read it as xliff2")
		})
	}
}

// An XLIFF 1.2 document still reads.
func TestReadKeepsAnXLIFF12Document(t *testing.T) {
	doc := `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="a" source-language="en" target-language="fr" datatype="plaintext"><body>
    <trans-unit id="u1"><source>Hello</source><target>Bonjour</target></trans-unit>
  </body></file>
</xliff>`
	reader := xliff.NewReader()
	require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(doc, model.LocaleEnglish)))
	defer reader.Close()
	blocks := testutil.CollectBlocks(t, reader.Read(t.Context()))
	require.Len(t, blocks, 1)
	assert.Equal(t, "Bonjour", blocks[0].TargetText(model.LocaleFrench))
}
