package html

import (
	"fmt"
	"strings"
	"testing"
	"time"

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

// An element with tens of thousands of attributes is read in linear time.
func TestManyAttributesOnOneElement(t *testing.T) {
	const n = 50000
	attrs := make([]html.Attribute, 0, n+1)
	var b strings.Builder
	b.WriteString("<html><body><p")
	for i := range n {
		fmt.Fprintf(&b, " a%d=\"v\"", i)
		attrs = append(attrs, html.Attribute{Key: fmt.Sprintf("a%d", i), Val: "v"})
	}
	attrs = append(attrs, html.Attribute{Key: "a0", Val: "dup"})
	b.WriteString(` title="Tip">Text</p></body></html>`)

	names := tokenAttrNames(attrs)
	require.Len(t, names, n, "a repeated name is kept once")
	assert.Equal(t, "a0", names[0])
	assert.Equal(t, fmt.Sprintf("a%d", n-1), names[n-1])

	start := time.Now()
	readBoth(t, &Config{}, b.String())
	// Linear reading takes about 0.1 s here (1 s under -race); the quadratic
	// lookups it replaces took over 4 s.
	assert.Less(t, time.Since(start), 3*time.Second, "reading %d attributes", n)
}

func TestUniqueAttrNames(t *testing.T) {
	small := []html.Attribute{{Key: "b"}, {Key: "a"}, {Key: "b"}, {Namespace: "xlink", Key: "href"}}
	assert.Equal(t, []string{"b", "a", "href"}, uniqueAttrNames(small, false))
	assert.Equal(t, []string{"b", "a"}, uniqueAttrNames(small, true))

	var large []html.Attribute
	var want []string
	for i := range smallAttrCount + 5 {
		k := fmt.Sprintf("k%d", i)
		large = append(large, html.Attribute{Key: k}, html.Attribute{Key: k})
		want = append(want, k)
	}
	assert.Equal(t, want, uniqueAttrNames(large, true))
}
