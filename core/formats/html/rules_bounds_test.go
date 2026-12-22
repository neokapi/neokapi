package html

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
)

// readBoth reads input on the tokenizer path and the DOM path under cfg.
func readBoth(t *testing.T, cfg *Config, input string) {
	t.Helper()
	for _, skeleton := range []bool{true, false} {
		reader := NewReader()
		require.NoError(t, reader.SetConfig(cfg))
		if skeleton {
			reader.SetSkeletonStore(format.NewMemorySkeletonStore())
		}
		require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(input, model.LocaleEnglish)))
		testutil.CollectParts(t, reader.Read(t.Context()))
		require.NoError(t, reader.Close())
	}
}

// cachedNames returns the keys of a rule lookup memo.
func cachedNames(rs *ruleSet) (tags, attrs []string) {
	rs.byTag.Range(func(k, _ any) bool { tags = append(tags, k.(string)); return true })
	rs.byAttr.Range(func(k, _ any) bool { attrs = append(attrs, k.(string)); return true })
	return tags, attrs
}

// A document's made-up element and attribute names must not grow the rule
// set's memo, which lives as long as the rule set (the defaults: the
// process).
func TestRuleLookupMemoIgnoresDocumentNames(t *testing.T) {
	const n = 2000
	madeUp := func(prefix string) string {
		var b strings.Builder
		b.WriteString("<html><body>")
		for i := range n {
			fmt.Fprintf(&b, "<p title=\"t\">Text <x-%s%d data-%s%d=\"v\">in</x-%s%d></p>", prefix, i, prefix, i, prefix, i)
		}
		b.WriteString("</body></html>")
		return b.String()
	}

	recipe := &Config{}
	require.NoError(t, recipe.ApplyMap(map[string]any{
		"elements":   map[string]any{"'x-.*'": map[string]any{"rule_types": []any{"INLINE"}}},
		"attributes": map[string]any{"'data-.*'": map[string]any{"rule_types": []any{"ATTRIBUTE_TRANS"}}},
	}))

	for name, cfg := range map[string]*Config{"defaults": {}, "recipe": recipe} {
		t.Run(name, func(t *testing.T) {
			readBoth(t, cfg, madeUp("first"))
			rs := cfg.rules()
			tags, attrs := cachedNames(rs)

			// A second document of other made-up names leaves the memo as it was.
			readBoth(t, cfg, madeUp("second"))
			tags2, attrs2 := cachedNames(rs)
			assert.ElementsMatch(t, tags, tags2, "element memo changed")
			assert.ElementsMatch(t, attrs, attrs2, "attribute memo changed")

			for _, tag := range tags {
				assert.True(t, cacheable(tag, rs.elements), "memoized element %q", tag)
			}
			for _, attr := range attrs {
				assert.True(t, cacheable(attr, rs.attributes), "memoized attribute %q", attr)
			}
			assert.Less(t, len(tags)+len(attrs), n, "the memo grew with the document")
		})
	}
}

// Past smallAttrCount attributes, lookups go through an index built in one
// pass, so an element with tens of thousands of attributes is read in time
// linear in their count. Both paths give the same answers.
func TestAttrIndex(t *testing.T) {
	build := func(n int) []html.Attribute {
		var attrs []html.Attribute
		for i := range n {
			attrs = append(attrs, html.Attribute{Key: fmt.Sprintf("a%d", i), Val: fmt.Sprintf("v%d", i)})
		}
		// A repeated name and a namespaced attribute.
		return append(attrs,
			html.Attribute{Key: "a0", Val: "later"},
			html.Attribute{Namespace: "xlink", Key: "href", Val: "x"})
	}
	for _, tc := range []struct {
		name    string
		n       int
		indexed bool
	}{
		{"small", smallAttrCount - 2, false},
		{"large", 50000, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attrs := build(tc.n)
			for _, noNamespace := range []bool{false, true} {
				x := newAttrIndex(attrs, noNamespace)
				assert.Equal(t, tc.indexed, x.first != nil, "index built")

				names := x.names()
				want := tc.n
				if !noNamespace {
					want++
				}
				require.Len(t, names, want, "each name once")
				assert.Equal(t, "a0", names[0])
				assert.Equal(t, fmt.Sprintf("a%d", tc.n-1), names[tc.n-1])

				v, ok := x.get("a0")
				assert.True(t, ok)
				assert.Equal(t, "v0", v, "the first attribute of a name wins")
				_, ok = x.get("href")
				assert.Equal(t, !noNamespace, ok, "namespaced attribute")
				_, ok = x.get("absent")
				assert.False(t, ok)
			}
		})
	}
}

// An element with tens of thousands of attributes reads, and keeps its
// translatable attribute.
func TestManyAttributesOnOneElement(t *testing.T) {
	var b strings.Builder
	b.WriteString("<html><body><p")
	for i := range 50000 {
		fmt.Fprintf(&b, " a%d=\"v\"", i)
	}
	b.WriteString(` title="Tip">Text</p></body></html>`)
	readBoth(t, &Config{}, b.String())
}
