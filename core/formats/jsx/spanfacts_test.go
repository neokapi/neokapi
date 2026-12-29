package jsx_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/internal/testutil"
)

// The HTML elements inside a component's text record what they declare. A
// component, and a language that is an expression, record nothing.
func TestReader_RecordsSpanFactsOfHTMLElements(t *testing.T) {
	code := func(id, element, tag, words string) string {
		return `{"pcOpen": {"id": "` + id + `", "type": "jsx:element", "subType": "` + element + `", "data": "` + tag + `", "equiv": ""}},
			{"text": "` + words + `"},
			{"pcClose": {"id": "` + id + `", "type": "jsx:element", "subType": "` + element + `", "data": "</` + element + `>", "equiv": ""}},`
	}
	blocks := readBlocks(t, `{"schemaVersion": "1.0", "kind": "kapi-localization-format",
		"generator": {"id": "@neokapi/kapi-react", "version": "1.0.0"},
		"project": {"id": "p", "sourceLocale": "en"},
		"documents": [{"id": "d", "documentType": "jsx", "path": "A.tsx", "blocks": [{
			"id": "b", "hash": "h", "translatable": true, "type": "jsx:element", "source": [`+
		code("1", "code", "<code>", "npm test")+
		code("2", "span", `<span lang=\"fr\">`, "bonjour")+
		code("3", "Code", "<Code>", "component")+
		code("4", "span", `<span lang={locale}>`, "expression")+
		`{"text": "."}], "placeholders": [], "properties": {}}]}]}`)
	require.Len(t, blocks, 1)
	assert.Equal(t, []string{"bonjour: fr", "npm test: code"}, testutil.SpanFacts(blocks[0]))
}
