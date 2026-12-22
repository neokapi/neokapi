package html

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"golang.org/x/net/html"
)

// Open Graph is RDFa and spells its key `property="og:title"`, not `name=`.
// A lookup that read only `name` could never match the og: entries of the meta
// rule: a landing page's tab title and social card went out in the source
// language in every locale.
func TestMetaKeyReadsPropertyForOpenGraph(t *testing.T) {
	cases := []struct {
		name     string
		attrName string
		property string
		want     string
	}{
		{"open graph uses property", "", "og:title", "og:title"},
		{"twitter cards use name", "twitter:title", "", "twitter:title"},
		{"og spelled with name is accepted too", "og:description", "", "og:description"},
		{"an ordinary meta name", "description", "", "description"},
		{"name wins when both are present", "description", "og:title", "description"},
		{"case is folded", "", "OG:Title", "og:title"},
		{"neither is a key at all", "", "", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, metaKey(tc.attrName, tc.property))
		})
	}
}

// And the point of the key: the meta rule's names are reachable through
// property= as well as name=.
func TestOpenGraphContentIsTranslatable(t *testing.T) {
	translatable := func(attr, val string) bool {
		return defaultRules().translatable("meta", "content", tokenAttr([]html.Attribute{{Key: attr, Val: val}}))
	}
	for _, key := range []string{"og:title", "og:description", "og:site_name",
		"twitter:title", "twitter:description"} {
		assert.True(t, translatable("property", key),
			"%s is listed as translatable and must be reachable through property=", key)
		assert.True(t, translatable("name", key))
	}
	assert.True(t, translatable("property", "OG:Title"), "case is folded")
	assert.False(t, translatable("property", "og:url"), "a URL is not prose")
	assert.False(t, translatable("property", "og:image"))
}
