package docling_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/formats/docling"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
)

func TestListNumbers(t *testing.T) {
	const doc = `{"schema_name": "DoclingDocument", "version": "1.0.0", "name": "a",
		"body": {"self_ref": "#/body", "children": [{"$ref": "#/texts/0"}, {"$ref": "#/texts/1"}]},
		"texts": [
			{"self_ref": "#/texts/0", "label": "list_item", "text": "Boil", "enumerated": true, "marker": "1."},
			{"self_ref": "#/texts/1", "label": "list_item", "text": "Tea", "enumerated": false, "marker": "-"}]}`
	r := docling.NewReader()
	require.NoError(t, r.Open(t.Context(), testutil.RawDocFromString(doc, model.LocaleEnglish)))
	defer r.Close()
	blocks := testutil.CollectBlocks(t, r.Read(t.Context()))
	require.Len(t, blocks, 2)
	assert.Equal(t, "1.", blocks[0].ListMarker())
	assert.Empty(t, blocks[1].ListMarker(), "a bullet is no number")
}
