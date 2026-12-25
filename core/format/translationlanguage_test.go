package format

import (
	"encoding/xml"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/safeio"
)

// languageStub names the language of each <file>.
type languageStub struct{ stubReader }

func (*languageStub) TranslationLanguages(in io.Reader) ([]model.LocaleID, error) {
	return XMLTranslationLanguages(in, func(e xml.StartElement) (string, bool) {
		if len(e.Attr) == 0 {
			return "", true
		}
		return e.Attr[0].Value, true
	})
}

// The languages of a file are read with the budget of a read. One over it names
// languages nobody has seen, so it is an error with the first ones left out.
func TestNamedTranslationLanguages_ReadsWithinTheBudget(t *testing.T) {
	body := `<x><file to="de"/>` + strings.Repeat("<u/>", 4096) + `<file to="fr"/></x>`
	read := func(limit int64) ([]model.LocaleID, error) {
		doc := &model.RawDocument{URI: "app.xlf", Reader: io.NopCloser(strings.NewReader(body))}
		return namedTranslationLanguages(&languageStub{}, doc, safeio.DefaultBudget().WithMaxBytes(limit))
	}
	named, err := read(int64(len(body)))
	require.NoError(t, err)
	assert.Equal(t, []model.LocaleID{"de", "fr"}, named)

	named, err = read(int64(len(body)) / 2)
	require.ErrorIs(t, err, safeio.ErrByteBudget)
	require.ErrorContains(t, err, "app.xlf")
	assert.Empty(t, named)
}
