package doclang

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
)

func TestListNumbers(t *testing.T) {
	const doc = `<doclang version="0.6"><list class="ordered">
		<ldiv/><text>Boil</text><text>Slowly</text>
		<ldiv/><list class="unordered"><ldiv><marker>-</marker></ldiv><text>Tea</text></list>
		<ldiv><marker>c)</marker></ldiv><text>Pour</text>
	</list></doclang>`
	r := NewReader()
	require.NoError(t, r.Open(t.Context(), testutil.RawDocFromString(doc, model.LocaleEnglish)))
	defer r.Close()
	var got []string
	for _, b := range testutil.CollectBlocks(t, r.Read(t.Context())) {
		got = append(got, strings.TrimSpace(b.ListMarker()+" "+b.SourceText()))
	}
	assert.Equal(t, []string{"1. Boil", "Slowly", "Tea", "c) Pour"}, got)
}
