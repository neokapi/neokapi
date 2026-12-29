package docling_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/formats/docling"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
)

// A text item with the label code is code from end to end.
func TestReader_RecordsCodeItems(t *testing.T) {
	r := docling.NewReader()
	require.NoError(t, r.Open(t.Context(), testutil.RawDocFromString(`{
		"schema_name": "DoclingDocument", "version": "1.0.0", "name": "a",
		"body": {"self_ref": "#/body", "children": [{"$ref": "#/texts/0"}, {"$ref": "#/texts/1"}]},
		"texts": [
			{"self_ref": "#/texts/0", "label": "text", "text": "Run it:"},
			{"self_ref": "#/texts/1", "label": "code", "text": "print(\"é\")"}
		]
	}`, model.LocaleEnglish)))
	defer r.Close()
	blocks := testutil.CollectBlocks(t, r.Read(t.Context()))
	require.Len(t, blocks, 2)
	assert.Empty(t, testutil.SpanFacts(blocks[0]))
	assert.Equal(t, []string{`print("é"): code`}, testutil.SpanFacts(blocks[1]))
}
